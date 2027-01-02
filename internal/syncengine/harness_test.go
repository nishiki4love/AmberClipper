package syncengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

/** testKDF 为允许范围内最低的派生参数，避免每个用例都花费数百毫秒。 */
var testKDF = vault.KDFParams{MemoryKiB: 8 << 10, Iterations: 1, Parallelism: 1}

const testPassphrase = "correct horse battery"

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ---------- 内存 WebDAV 服务器 ----------

/**
 * davServer 为只监听回环地址的内存 WebDAV 服务器，记录收到与发出的全部字节。
 */
type davServer struct {
	*httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	dirs  map[string]bool
	/** wire 为全部请求行、请求头与请求体，供零明文扫描。 */
	wire     bytes.Buffer
	requests int
	user     string
	pass     string
	noMove   bool
	/** fault 在处理请求前调用，返回非零状态码时直接以该状态结束；half 表示 PUT 只写入一半后断开。 */
	fault func(r *http.Request) (code int, half bool)
}

func newDAVServer(t testing.TB) *davServer {
	s := &davServer{files: map[string][]byte{}, dirs: map[string]bool{"/": true, "/dav": true}, user: "user", pass: "webdav-password"}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *davServer) url() string { return s.Server.URL + "/dav" }

func (s *davServer) handle(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	fmt.Fprintf(&s.wire, "%s %s\n", r.Method, r.URL)
	for k, v := range r.Header {
		if k != "Authorization" {
			fmt.Fprintf(&s.wire, "%s: %v\n", k, v)
		}
	}
	s.wire.Write(data)
	if u, p, ok := r.BasicAuth(); s.user != "" && (!ok || u != s.user || p != s.pass) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	name := strings.TrimRight(r.URL.Path, "/")
	if s.fault != nil {
		code, half := s.fault(r)
		if half && r.Method == http.MethodPut {
			s.files[name] = data[:len(data)/2]
		}
		if code != 0 {
			w.WriteHeader(code)
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		f, ok := s.files[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(f)
	case http.MethodPut:
		_, exists := s.files[name]
		switch {
		case !s.dirs[path.Dir(name)]:
			w.WriteHeader(http.StatusConflict)
		case exists && r.Header.Get("If-None-Match") == "*":
			w.WriteHeader(http.StatusPreconditionFailed)
		default:
			s.files[name] = data
			w.WriteHeader(http.StatusCreated)
		}
	case http.MethodDelete:
		found := false
		for f := range s.files {
			if f == name || strings.HasPrefix(f, name+"/") {
				delete(s.files, f)
				found = true
			}
		}
		for d := range s.dirs {
			if d == name || strings.HasPrefix(d, name+"/") {
				delete(s.dirs, d)
				found = true
			}
		}
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "MKCOL":
		switch {
		case s.dirs[name]:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case !s.dirs[path.Dir(name)]:
			w.WriteHeader(http.StatusConflict)
		default:
			s.dirs[name] = true
			w.WriteHeader(http.StatusCreated)
		}
	case "MOVE":
		if s.noMove {
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		dst, err := url.Parse(r.Header.Get("Destination"))
		f, ok := s.files[name]
		if err != nil || !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		target := strings.TrimRight(dst.Path, "/")
		if _, exists := s.files[target]; exists && r.Header.Get("Overwrite") == "F" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		s.files[target] = f
		delete(s.files, name)
		w.WriteHeader(http.StatusCreated)
	case "PROPFIND":
		if !s.dirs[name] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var out bytes.Buffer
		out.WriteString(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">`)
		entry := func(p string, dir bool) {
			kind, size := "", fmt.Sprint(len(s.files[p]))
			if dir {
				size = ""
				p, kind = p+"/", "<D:collection/>"
			}
			out.WriteString("<D:response><D:href>")
			_ = xml.EscapeText(&out, []byte(p))
			fmt.Fprintf(&out, "</D:href><D:propstat><D:prop><D:resourcetype>%s</D:resourcetype><D:getcontentlength>%s</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>", kind, size)
		}
		entry(name, true)
		for d := range s.dirs {
			if path.Dir(d) == name && d != name {
				entry(d, true)
			}
		}
		for f := range s.files {
			if path.Dir(f) == name {
				entry(f, false)
			}
		}
		out.WriteString("</D:multistatus>")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write(out.Bytes())
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

/** snapshot 与 restore 用于模拟服务器被恢复到旧备份。 */
func (s *davServer) snapshot() (map[string][]byte, map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, dirs := map[string][]byte{}, map[string]bool{}
	for k, v := range s.files {
		files[k] = v
	}
	for k := range s.dirs {
		dirs[k] = true
	}
	return files, dirs
}

func (s *davServer) restore(files map[string][]byte, dirs map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files, s.dirs = files, dirs
}

func (s *davServer) setFault(fn func(r *http.Request) (int, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = fn
}

// ---------- 时钟 ----------

/** instantClock 让退避等待立即结束，时间本身保持真实。 */
type instantClock struct{}

func (instantClock) Now() time.Time { return time.Now() }

func (instantClock) NewTimer(time.Duration) (<-chan time.Time, func()) {
	c := make(chan time.Time, 1)
	c <- time.Now()
	return c, func() {}
}

/** manualClock 只在 advance 时前进，用于配对窗口与自动同步循环。 */
type manualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
}

type manualTimer struct {
	at time.Time
	c  chan time.Time
}

func newManualClock() *manualClock { return &manualClock{now: time.Now()} }

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) NewTimer(d time.Duration) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &manualTimer{at: c.now.Add(d), c: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	return t.c, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.timers = slices.DeleteFunc(c.timers, func(o *manualTimer) bool { return o == t })
	}
}

func (c *manualClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.timers = slices.DeleteFunc(c.timers, func(t *manualTimer) bool {
		if t.at.After(c.now) {
			return false
		}
		t.c <- c.now
		return true
	})
}

// ---------- 设备 ----------

type device struct {
	t      testing.TB
	name   string
	dir    string
	store  *storage.Store
	images bool
	id     string
	/** compact 为触发快照压缩的批次数，零值使用正式参数。 */
	compact int64
	/** keepAfter 与 clock 模拟保留策略与偏离真实时间的系统时钟。 */
	keepAfter time.Time
	clock     Clock
}

var library struct {
	sync.Once
	data []byte
	err  error
}

/**
 * emptyLibrary 返回一份完成全部迁移的空资料库。迁移在 -race 下每次约需百毫秒，用例要创建上百台设备，
 * 因此只执行一次，之后复制文件并换上各自的设备标识。迁移自身由 storage 包的测试覆盖。
 */
func emptyLibrary(t testing.TB) []byte {
	t.Helper()
	library.Do(func() {
		dir, err := os.MkdirTemp("", "amberclipper-sync-test-*")
		if library.err = err; err != nil {
			return
		}
		defer os.RemoveAll(dir)
		store, err := storage.Open(dir)
		if library.err = err; err != nil {
			return
		}
		if library.err = store.Close(); library.err == nil {
			library.data, library.err = os.ReadFile(filepath.Join(dir, storage.DefaultDatabaseFileName))
		}
	})
	must(t, library.err)
	return library.data
}

func newDevice(t testing.TB, name string) *device {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, storage.DefaultDatabaseFileName), emptyLibrary(t), 0o600))
	store, err := storage.Open(dir)
	must(t, err)
	t.Cleanup(func() { _ = store.Close() })
	var id string
	must(t, store.Sync().ApplyRemoteVia(context.Background(), domain.SyncTransportWebDAV, func(tx *storage.SyncTx) (err error) {
		id, err = tx.RenewDeviceID()
		return err
	}))
	_, err = store.DB().Exec(`UPDATE pinboards SET sync_origin_device = ?`, id)
	must(t, err)
	return &device{t: t, name: name, dir: dir, store: store, images: true, id: id, clock: instantClock{}}
}

/** reopen 模拟进程崩溃后重启。 */
func (d *device) reopen() {
	d.t.Helper()
	must(d.t, d.store.Close())
	store, err := storage.Open(d.dir)
	must(d.t, err)
	d.store = store
	d.t.Cleanup(func() { _ = store.Close() })
}

func textItem(text string) *domain.ClipItem {
	return &domain.ClipItem{
		ContentType: domain.ContentTypeText, Title: text, ContentText: text,
		ContentHash: domain.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
		SourceApp:   "SourceAppName", SourceBundleID: "com.example.source",
	}
}

func (d *device) addText(text string) *domain.ClipItem {
	d.t.Helper()
	it := textItem(text)
	must(d.t, d.store.Clips().Create(context.Background(), it))
	return it
}

func testPNG(t testing.TB, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 16, 16))
	img.SetGray(2, 3, color.Gray{Y: shade})
	var buf bytes.Buffer
	must(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func (d *device) addImage(shade uint8, title string) *domain.ClipItem {
	d.t.Helper()
	data := testPNG(d.t, shade)
	saved, err := d.store.Media().SaveImage(data)
	must(d.t, err)
	it := &domain.ClipItem{
		ContentType: domain.ContentTypeImage, Title: title, ContentHash: domain.ComputeContentHash(domain.ContentTypeImage, "", "", data, nil),
		MediaOriginalPath: saved.OriginalPath, MediaThumbPath: saved.ThumbPath, ImageWidth: saved.Width, ImageHeight: saved.Height, ByteSize: saved.ByteSize,
	}
	must(d.t, d.store.Clips().Create(context.Background(), it))
	return it
}

func (d *device) editText(id int64, text string) {
	d.t.Helper()
	ctx := context.Background()
	it, err := d.store.Clips().GetByID(ctx, id)
	must(d.t, err)
	it.ContentText, it.Title = text, text
	it.ContentHash = domain.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil)
	must(d.t, d.store.Clips().Update(ctx, it))
}

func (d *device) clips() []domain.SyncClip {
	d.t.Helper()
	list, err := d.store.Sync().ListClips(context.Background(), false, 0, 100_000)
	must(d.t, err)
	return list
}

func (d *device) find(text string) *domain.SyncClip {
	d.t.Helper()
	for _, c := range d.clips() {
		if c.Item.ContentText == text || c.Item.Title == text {
			return &c
		}
	}
	return nil
}

func (d *device) mustFind(text string) domain.SyncClip {
	d.t.Helper()
	c := d.find(text)
	if c == nil {
		d.t.Fatalf("%s 缺少条目 %q，现有 %v", d.name, text, d.texts())
	}
	return *c
}

func (d *device) texts() []string {
	var out []string
	for _, c := range d.clips() {
		out = append(out, c.Item.ContentText)
	}
	slices.Sort(out)
	return out
}

func (d *device) conflicts() []domain.SyncConflict {
	d.t.Helper()
	list, err := d.store.Sync().ListConflicts(context.Background(), 100_000)
	must(d.t, err)
	return list
}

func (d *device) trash() int64 {
	d.t.Helper()
	n, err := d.store.Clips().CountTrash(context.Background())
	must(d.t, err)
	return n
}

/**
 * state 返回用户可见内容的规范文本，两台设备完全一致即为收敛。不含本地主键与复制时间之外的本机信息。
 */
func (d *device) state() string {
	d.t.Helper()
	var lines []string
	for _, c := range d.clips() {
		w := convertClip(c)
		lines = append(lines, fmt.Sprintf("clip %s %s title=%q text=%q media=%s pinned=%t board=%s copied=%d stamp=%v",
			w.UUID, w.Type, w.Title, w.Text, w.Media, w.Pinned, w.Board, w.Copied, w.Stamp))
	}
	boards, err := d.store.Sync().ListPinboards(context.Background(), false)
	must(d.t, err)
	for _, b := range boards {
		if b.Meta.Version > 0 {
			lines = append(lines, fmt.Sprintf("board %s %q %q stamp=%v", b.Meta.UUID, b.Board.Name, b.Board.SmartRuleJSON, stampOf(b.Meta)))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

/** space 为若干设备共用的同步空间。 */
type space struct {
	server *davServer
	keys   *groupKeys
}

func newSpace(t testing.TB) *space {
	t.Helper()
	keys, err := generateGroupKeys(rand.Reader)
	must(t, err)
	return &space{server: newDAVServer(t), keys: keys}
}

func (s *space) client(t testing.TB) *davClient {
	t.Helper()
	base, err := parseWebDAVURL(s.server.url())
	must(t, err)
	d := &davSync{random: rand.Reader}
	return newDAVClient(base, s.server.user, []byte(s.server.pass), http.DefaultTransport, instantClock{}, d.randomName)
}

func (s *space) sync(d *device) (Summary, error) {
	d.t.Helper()
	return s.syncCtx(context.Background(), d)
}

func (s *space) syncCtx(ctx context.Context, d *device) (Summary, error) {
	d.t.Helper()
	round := &davSync{
		dav: s.client(d.t), keys: s.keys, store: d.store, clock: d.clock, random: rand.Reader,
		device: d.id, name: d.name, includeImages: d.images, keepAfter: d.keepAfter, compact: d.compact,
	}
	sum, err := round.run(ctx)
	d.id = round.device
	return sum, err
}

func (s *space) mustSync(devices ...*device) Summary {
	var total Summary
	for _, d := range devices {
		d.t.Helper()
		sum, err := s.sync(d)
		if err != nil {
			d.t.Fatalf("%s 同步失败: %v", d.name, err)
		}
		total.add(sum)
	}
	return total
}

func (d *device) own() ownStream {
	d.t.Helper()
	var own ownStream
	_, err := loadJSON(context.Background(), d.store.Sync(), stateOwn, &own)
	must(d.t, err)
	return own
}

/** filesContaining 返回目录中含有指定字节的文件。 */
func filesContaining(t testing.TB, dir, needle string) []string {
	t.Helper()
	var hits []string
	must(t, filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err == nil && bytes.Contains(raw, []byte(needle)) {
			hits = append(hits, strings.TrimPrefix(p, dir))
		}
		return err
	}))
	return hits
}

func wantErr(t testing.TB, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("错误为 %v，期望 %v", err, target)
	}
}

/** newTestEngine 创建使用测试设备资料库的引擎，随用例结束停止。 */
func newTestEngine(t testing.TB, d *device, cfg Config) *Engine {
	t.Helper()
	cfg.Store = d.store
	if cfg.Settings == nil {
		cfg.Settings = domain.DefaultAppSettings
	}
	cfg.KDFParams = testKDF
	e, err := New(cfg)
	must(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		must(t, e.Stop(ctx))
	})
	return e
}

/** diff 返回两份状态中只出现在一侧的行。 */
func diff(a, b string) string {
	left, right := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for _, l := range left {
		if !slices.Contains(right, l) {
			out = append(out, "- "+l)
		}
	}
	for _, r := range right {
		if !slices.Contains(left, r) {
			out = append(out, "+ "+r)
		}
	}
	return strings.Join(out, "\n")
}
