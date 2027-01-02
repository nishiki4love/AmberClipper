package syncengine

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	maxAttempts      = 4
	backoffBase      = 500 * time.Millisecond
	backoffMax       = 30 * time.Second
	maxListingBytes  = 32 << 20
	maxListedEntries = 200_000
	smallTimeout     = time.Minute
	largeTimeout     = 10 * time.Minute
	largeBody        = 1 << 20
)

var (
	errRemoteNotFound = errors.New("syncengine: remote file not found")
	errPrecondition   = errors.New("syncengine: remote file already exists")
	errRedirect       = errors.New("syncengine: refused webdav redirect")
)

/**
 * statusError 为服务器返回的其他错误状态。只含方法与状态码，不含地址。
 */
type statusError struct {
	method string
	code   int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("syncengine: webdav %s returned %d", e.method, e.code)
}

/**
 * davClient 为同步所需的最小 WebDAV 客户端。全部路径由本机生成，服务器返回的路径只取末段并按固定格式过滤。
 */
type davClient struct {
	base   *url.URL
	user   string
	pass   []byte
	http   *http.Client
	clock  Clock
	tmp    func() (string, error)
	noMove bool
}

/**
 * parseWebDAVURL 校验地址。明文 HTTP 会暴露账号密码，只允许用于本机回环地址。
 */
func parseWebDAVURL(raw string) (*url.URL, error) {
	normalized, err := domain.NormalizeWebDAVURL(raw)
	if err != nil {
		return nil, err
	}
	if normalized == "" {
		return nil, fmt.Errorf("%w: webdav url is empty", domain.ErrInvalidArgument)
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed webdav url", domain.ErrInvalidArgument)
	}
	if u.Scheme != "https" && !loopbackHost(u.Hostname()) {
		return nil, ErrInsecureURL
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawPath = ""
	return u, nil
}

func loopbackHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

func defaultTransport() http.RoundTripper {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: smallTimeout,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConnsPerHost:   2,
		ForceAttemptHTTP2:     true,
		// 图片与密文都不可压缩，自动解压还会绕过响应大小上限的直觉。
		DisableCompression: true,
	}
}

func newDAVClient(base *url.URL, user string, pass []byte, transport http.RoundTripper, clock Clock, tmp func() (string, error)) *davClient {
	return &davClient{
		base: base, user: user, pass: pass, clock: clock, tmp: tmp,
		http: &http.Client{Transport: transport, CheckRedirect: checkRedirect},
	}
}

/**
 * checkRedirect 只跟随同协议、同主机、同方法的重定向。
 * 标准库会把 PROPFIND 等方法的 301 改写为 GET，并可能把凭证带到子域名，这里一律拒绝。
 */
func checkRedirect(req *http.Request, via []*http.Request) error {
	first := via[0]
	if len(via) > 3 || req.URL.Scheme != first.URL.Scheme || !strings.EqualFold(req.URL.Host, first.URL.Host) || req.Method != first.Method {
		return errRedirect
	}
	return nil
}

func (c *davClient) url(rel string) string {
	u := *c.base
	u.Path += rel
	return u.String()
}

/**
 * do 执行请求并在网络错误与服务器暂时不可用时指数退避。使用的方法都可以安全重复执行。
 */
func (c *davClient) do(ctx context.Context, method, rel string, header map[string]string, payload []byte, limit int64) (int, []byte, error) {
	var lastErr error
	for attempt := range maxAttempts {
		code, data, retryAfter, err := c.once(ctx, method, rel, header, payload, limit)
		switch {
		case ctx.Err() != nil:
			return 0, nil, ctx.Err()
		case errors.Is(err, errRedirect), errors.Is(err, ErrTooLarge):
			return 0, nil, err
		case err != nil:
			lastErr = err
		case retryable(code):
			lastErr = &statusError{method, code}
		default:
			return code, data, nil
		}
		if attempt == maxAttempts-1 {
			break
		}
		delay := min(backoffMax, backoffBase<<attempt)
		// 抖动避免多台设备在服务器恢复时同时重试。
		delay += time.Duration(rand.Int64N(int64(delay)/2 + 1))
		if retryAfter > 0 {
			delay = min(backoffMax, retryAfter)
		}
		if err := sleep(ctx, c.clock, delay); err != nil {
			return 0, nil, err
		}
	}
	return 0, nil, lastErr
}

func retryable(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusLocked, http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (c *davClient) once(ctx context.Context, method, rel string, header map[string]string, payload []byte, limit int64) (int, []byte, time.Duration, error) {
	timeout := smallTimeout
	if len(payload) > largeBody || limit > largeBody {
		timeout = largeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(rel), reader)
	if err != nil {
		return 0, nil, 0, err
	}
	// 标准库接口只接受字符串，这里的副本无法清零，随请求结束由垃圾回收释放。
	if c.user != "" || len(c.pass) > 0 {
		req.SetBasicAuth(c.user, string(c.pass))
	}
	req.Header.Set("User-Agent", "AmberClipper-Sync/1")
	req.Header.Set("Cache-Control", "no-cache")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, errRedirect) {
			return 0, nil, 0, errRedirect
		}
		// url.Error 会带上完整地址，状态与日志中只保留底层原因。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, nil, 0, fmt.Errorf("syncengine: webdav %s: %w", method, err)
	}
	defer resp.Body.Close()
	var retryAfter time.Duration
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		retryAfter = time.Duration(min(s, 3600)) * time.Second
	}
	if resp.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
		return resp.StatusCode, nil, retryAfter, nil
	}
	if limit <= 0 {
		_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
		return resp.StatusCode, nil, 0, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, 0, fmt.Errorf("syncengine: read webdav response: %w", err)
	}
	if int64(len(data)) > limit {
		return 0, nil, 0, ErrTooLarge
	}
	return resp.StatusCode, data, 0, nil
}

func statusToError(method string, code int) error {
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrUnauthorized
	case code == http.StatusNotFound || code == http.StatusGone:
		return errRemoteNotFound
	case code == http.StatusPreconditionFailed:
		return errPrecondition
	case code == http.StatusInsufficientStorage || code == http.StatusRequestEntityTooLarge:
		return ErrRemoteQuota
	default:
		return &statusError{method, code}
	}
}

func (c *davClient) get(ctx context.Context, rel string, limit int64) ([]byte, error) {
	code, data, err := c.do(ctx, http.MethodGet, rel, nil, nil, limit)
	if err != nil {
		return nil, err
	}
	return data, statusToError(http.MethodGet, code)
}

/**
 * putDirect 直接写入目标文件名。create 为 true 时要求目标不存在。
 */
func (c *davClient) putDirect(ctx context.Context, rel string, data []byte, create bool) error {
	header := map[string]string{"Content-Type": "application/octet-stream"}
	if create {
		header["If-None-Match"] = "*"
	}
	code, _, err := c.do(ctx, http.MethodPut, rel, header, data, 0)
	if err != nil {
		return err
	}
	return statusToError(http.MethodPut, code)
}

/**
 * put 先写临时名再 MOVE 到目标名，其他设备不会读到写了一半的文件。
 * 服务器不支持 MOVE、或反向代理改写协议导致 Destination 被拒时，退回直接写入：
 * 读到一半的内容无法通过认证，读取方会在下一轮重试。
 */
func (c *davClient) put(ctx context.Context, rel string, data []byte) error {
	return c.putFile(ctx, rel, data, false)
}

/**
 * putNew 与 put 相同，但目标已存在时返回 errPrecondition，用于多台设备同时初始化。
 */
func (c *davClient) putNew(ctx context.Context, rel string, data []byte) error {
	return c.putFile(ctx, rel, data, true)
}

func (c *davClient) putFile(ctx context.Context, rel string, data []byte, create bool) error {
	if c.noMove {
		return c.putDirect(ctx, rel, data, create)
	}
	name, err := c.tmp()
	if err != nil {
		return err
	}
	tmp := path.Join(path.Dir(rel), name)
	if err := c.putDirect(ctx, tmp, data, false); err != nil {
		return err
	}
	overwrite := "T"
	if create {
		overwrite = "F"
	}
	code, _, err := c.do(ctx, "MOVE", tmp, map[string]string{"Destination": c.url(rel), "Overwrite": overwrite}, nil, 0)
	if err == nil {
		err = statusToError("MOVE", code)
	}
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errPrecondition) {
		_ = c.delete(ctx, tmp)
		return err
	}
	moveErr := err
	if err := c.putDirect(ctx, rel, data, create); err != nil {
		return err
	}
	// 服务器明确拒绝 MOVE 且直接写入成功，才认定它不支持；偶发的网络错误不降级。
	var refused *statusError
	c.noMove = errors.As(moveErr, &refused)
	_ = c.delete(ctx, tmp)
	return nil
}

func (c *davClient) delete(ctx context.Context, rel string) error {
	code, _, err := c.do(ctx, http.MethodDelete, rel, nil, nil, 0)
	if err != nil {
		return err
	}
	if err := statusToError(http.MethodDelete, code); !errors.Is(err, errRemoteNotFound) {
		return err
	}
	return nil
}

/**
 * mkdir 创建目录，已存在时视为成功。
 */
func (c *davClient) mkdir(ctx context.Context, rel string) error {
	// 空路径表示用户填写的目录本身，基础地址已经以斜杠结尾。
	if rel = strings.TrimRight(rel, "/"); rel != "" {
		rel += "/"
	}
	code, _, err := c.do(ctx, "MKCOL", rel, nil, nil, 0)
	if err != nil {
		return err
	}
	if code == http.StatusMethodNotAllowed {
		return nil
	}
	if code == http.StatusConflict {
		return errRemoteNotFound
	}
	return statusToError("MKCOL", code)
}

type davEntry struct {
	name string
	dir  bool
	/** size 为文件字节数，服务器没有给出时为负值。 */
	size int64
}

type multistatus struct {
	XMLName   xml.Name `xml:"DAV: multistatus"`
	Responses []struct {
		Href     string `xml:"DAV: href"`
		Propstat []struct {
			Prop struct {
				Length       string `xml:"DAV: getcontentlength"`
				ResourceType struct {
					Collection *struct{} `xml:"DAV: collection"`
				} `xml:"DAV: resourcetype"`
			} `xml:"DAV: prop"`
		} `xml:"DAV: propstat"`
	} `xml:"DAV: response"`
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/><D:getcontentlength/></D:prop></D:propfind>`

/**
 * list 列出目录的直接子项，只返回由本应用生成的十六进制名称。
 */
func (c *davClient) list(ctx context.Context, rel string) ([]davEntry, error) {
	code, data, err := c.do(ctx, "PROPFIND", strings.TrimRight(rel, "/")+"/",
		map[string]string{"Depth": "1", "Content-Type": "application/xml; charset=utf-8"}, []byte(propfindBody), maxListingBytes)
	if err != nil {
		return nil, err
	}
	if err := statusToError("PROPFIND", code); err != nil {
		return nil, err
	}
	var ms multistatus
	if err := xml.Unmarshal(data, &ms); err != nil {
		return nil, fmt.Errorf("%w: malformed webdav listing", ErrTampered)
	}
	if len(ms.Responses) > maxListedEntries {
		return nil, ErrTooLarge
	}
	self := path.Base(strings.TrimRight(rel, "/"))
	out := make([]davEntry, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		u, err := url.Parse(strings.TrimSpace(r.Href))
		if err != nil {
			continue
		}
		e := davEntry{name: path.Base(strings.TrimRight(u.Path, "/")), size: -1}
		if !hexName(e.name) || e.name == self {
			continue
		}
		for _, p := range r.Propstat {
			e.dir = e.dir || p.Prop.ResourceType.Collection != nil
			if n, err := strconv.ParseInt(strings.TrimSpace(p.Prop.Length), 10, 64); err == nil && n >= 0 {
				e.size = n
			}
		}
		out = append(out, e)
	}
	return out, nil
}
