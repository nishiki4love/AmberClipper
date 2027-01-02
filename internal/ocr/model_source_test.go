package ocr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/** countingTransport 记录请求次数并拒绝一切联网，用于断言零网络请求。 */
type countingTransport struct{ calls int }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls++
	return nil, errors.New("network disabled in test")
}

/**
 * TestUnconfiguredModelNeverTouchesNetwork 验证占位地址、空摘要与空文件摘要都被识别为未配置，
 * 下载直接拒绝且零网络请求，磁盘上来路不明的同名文件也不会显示为就绪或被加载。
 */
func TestUnconfiguredModelNeverTouchesNetwork(t *testing.T) {
	realDigest := sha256Hex([]byte("weights"))
	specs := map[string]struct {
		spec ModelSpec
		want bool
	}{
		"默认清单":  {DefaultModelCatalog()[0], false},
		"占位域名":  {ModelSpec{DownloadURL: "https://models.amberclipper.local/m.onnx", SHA256: realDigest}, false},
		"保留域名":  {ModelSpec{DownloadURL: "https://cdn.example.com/m.onnx", SHA256: realDigest}, false},
		"空地址":   {ModelSpec{SHA256: realDigest}, false},
		"空摘要":   {ModelSpec{DownloadURL: "https://cdn.vendor.dev/m.onnx"}, false},
		"非法摘要":  {ModelSpec{DownloadURL: "https://cdn.vendor.dev/m.onnx", SHA256: "TODO"}, false},
		"空文件摘要": {ModelSpec{DownloadURL: "https://cdn.vendor.dev/m.onnx", SHA256: strings.ToUpper(sha256Hex(nil))}, false},
		"完整配置":  {ModelSpec{DownloadURL: "https://cdn.vendor.dev/m.onnx", SHA256: realDigest}, true},
	}
	for name, tc := range specs {
		if got := tc.spec.SourceConfigured(); got != tc.want {
			t.Errorf("%s: SourceConfigured=%v，期望 %v", name, got, tc.want)
		}
		if tc.want {
			continue
		}
		tc.spec.ID, tc.spec.FileName = "m", "m.onnx"
		dir := t.TempDir()
		transport := &countingTransport{}
		mgr := NewModelManager(ModelManagerOptions{DataDir: dir, Catalog: []ModelSpec{tc.spec}, HTTPClient: &http.Client{Transport: transport}})
		if _, err := mgr.Download(context.Background(), "m", nil); !errors.Is(err, ErrModelSourceUnconfigured) {
			t.Errorf("%s: Download 应返回 ErrModelSourceUnconfigured，实际 %v", name, err)
		}
		if transport.calls != 0 {
			t.Errorf("%s: 发起了 %d 次网络请求", name, transport.calls)
		}
		if _, err := os.Stat(filepath.Join(dir, "models", "ocr", "m")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: 拒绝下载时不应创建模型目录", name)
		}
	}

	for name, digest := range map[string]string{"空摘要": "", "空文件摘要": sha256Hex(nil)} {
		dir := t.TempDir()
		path := filepath.Join(dir, "models", "ocr", "m", "m.onnx")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("unknown origin"), 0o600); err != nil {
			t.Fatal(err)
		}
		mgr := NewModelManager(ModelManagerOptions{DataDir: dir, Catalog: []ModelSpec{{ID: "m", FileName: "m.onnx", SHA256: digest}}})
		if st, _ := mgr.Status("m"); st.State == ModelStateReady {
			t.Errorf("%s: 无法校验的文件不应显示为就绪", name)
		}
		if _, err := mgr.VerifyInstalledForLoad("m"); !errors.Is(err, ErrModelSourceUnconfigured) {
			t.Errorf("%s: 加载前校验应拒绝，实际 %v", name, err)
		}
	}
}

/** disguisedError 的文案与哨兵错误无关，只能通过错误链识别。 */
type disguisedError struct{ cause error }

func (e disguisedError) Error() string { return "session failed" }
func (e disguisedError) Unwrap() error { return e.cause }

/**
 * TestRouterClassifiesErrorsByChain 验证路由按错误链给出回退原因，与错误文案无关。
 */
func TestRouterClassifiesErrorsByChain(t *testing.T) {
	payload := []byte("weights")
	dir := t.TempDir()
	path := filepath.Join(dir, "models", "ocr", DefaultONNXModelID, "m.onnx")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	session := NewFakeONNXSession()
	managed := NewManagedONNXSession(session, time.Minute)
	defer func() { _ = managed.Close() }()
	newRouter := func(digest string) *RouterRecognizer {
		return NewRouterRecognizer(RouterOptions{
			AppleVision:   macvision.NewFakeRecognizer(),
			ModelManager:  NewModelManager(ModelManagerOptions{DataDir: dir, Catalog: []ModelSpec{{ID: DefaultONNXModelID, FileName: "m.onnx", SHA256: digest}}}),
			ONNXSession:   managed,
			InitialEngine: EngineLocalONNX,
		})
	}

	router := newRouter(sha256Hex(payload))
	session.SetRecognizeError(disguisedError{ErrONNXRuntimeUnavailable})
	if _, err := router.RecognizeText(context.Background(), []byte("img"), nil); err != nil {
		t.Fatalf("应回退 Apple Vision: %v", err)
	}
	if reason := router.LastFallbackReason(); !strings.Contains(reason, "运行库未就绪") {
		t.Errorf("包装后的运行库错误未被识别: %q", reason)
	}
	// 文案恰好包含哨兵文字但错误链无关时，不得误判。
	session.SetRecognizeError(errors.New("prefix: " + ErrONNXRuntimeUnavailable.Error()))
	_, _ = router.RecognizeText(context.Background(), []byte("img"), nil)
	if reason := router.LastFallbackReason(); !strings.Contains(reason, "执行失败") {
		t.Errorf("无关错误被按文案误判: %q", reason)
	}

	unconfigured := newRouter("")
	_, _ = unconfigured.RecognizeText(context.Background(), []byte("img"), nil)
	if reason := unconfigured.LastFallbackReason(); !strings.Contains(reason, "发布源尚未配置") {
		t.Errorf("未配置发布源应给出明确原因: %q", reason)
	}
}

/**
 * TestEngineAndModelDefaultsAgree 验证 domain 默认设置、ocr 常量、原生模块与内置清单使用同一组标识。
 */
func TestEngineAndModelDefaultsAgree(t *testing.T) {
	defaults := domain.DefaultAppSettings()
	if string(defaults.OCREngine) != EngineAppleVision || EngineAppleVision != macvision.EngineAppleVision {
		t.Errorf("默认引擎不一致: %q / %q / %q", defaults.OCREngine, EngineAppleVision, macvision.EngineAppleVision)
	}
	if string(domain.OCREngineLocalONNX) != EngineLocalONNX {
		t.Errorf("增强引擎标识不一致")
	}
	router := NewRouterRecognizer(RouterOptions{})
	if router.ActiveEngine() != string(defaults.OCREngine) || router.ActiveModelID() != defaults.OCRModelID {
		t.Errorf("路由默认值与设置不一致: %q %q", router.ActiveEngine(), router.ActiveModelID())
	}
	if catalog := DefaultModelCatalog(); len(catalog) == 0 || catalog[0].ID != defaults.OCRModelID {
		t.Errorf("默认模型不在内置清单中")
	}
}

/**
 * TestModelDownloadRejectsDowngradeAndOversize 验证下载链路上任何一跳都不能降级为明文 HTTP，
 * 响应体超过清单体积时立即中止，两种情况都不留下文件。
 */
func TestModelDownloadRejectsDowngradeAndOversize(t *testing.T) {
	body := []byte("model weights")
	var plainHits, served atomic.Int64
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainHits.Add(1)
		_, _ = w.Write(body)
	}))
	defer plain.Close()
	mux := http.NewServeMux()
	secure := httptest.NewTLSServer(mux)
	defer secure.Close()
	mux.Handle("/downgrade", http.RedirectHandler(plain.URL+"/m", http.StatusFound))
	mux.Handle("/moved", http.RedirectHandler("/model", http.StatusFound))
	mux.HandleFunc("/model", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	mux.HandleFunc("/endless", func(w http.ResponseWriter, _ *http.Request) {
		// 分块传输没有 Content-Length，只能靠客户端自己计数。
		chunk := make([]byte, 64<<10)
		for range 1024 {
			n, err := w.Write(chunk)
			served.Add(int64(n))
			if err != nil {
				return
			}
		}
	})

	dir := t.TempDir()
	client := secure.Client()
	download := func(path string) (string, error) {
		m := NewModelManager(ModelManagerOptions{DataDir: dir, HTTPClient: client, Catalog: []ModelSpec{{
			ID: "m", FileName: "m.onnx", DownloadURL: secure.URL + path, SHA256: sha256Hex(body), SizeBytes: int64(len(body)),
		}}})
		return m.Download(context.Background(), "m", nil)
	}
	noFiles := func(stage string) {
		t.Helper()
		if entries, _ := os.ReadDir(filepath.Join(dir, "models", "ocr", "m")); len(entries) != 0 {
			t.Fatalf("%s后不应留下文件: %v", stage, entries)
		}
	}

	if _, err := download("/downgrade"); !errors.Is(err, ErrInsecureModelURL) || plainHits.Load() != 0 {
		t.Fatalf("重定向到 HTTP 应在发出请求前拒绝: hits=%d err=%v", plainHits.Load(), err)
	}
	noFiles("拒绝降级")
	if _, err := download("/endless"); !errors.Is(err, ErrModelDownloadFailed) {
		t.Fatalf("超出体积应失败: %v", err)
	}
	if got := served.Load(); got > 32<<20 {
		t.Fatalf("超出体积后仍继续接收了 %d 字节", got)
	}
	noFiles("超出体积")
	if p, err := download("/moved"); err != nil || p == "" {
		t.Fatalf("HTTPS 内部重定向应正常完成: %v", err)
	}
	if client.CheckRedirect != nil {
		t.Fatal("不应修改调用方传入的客户端")
	}
}

/**
 * TestModelManagerFollowsDataDir 验证资料库换位置后，模型状态与路径按新目录重新判断，旧目录中的模型不再算作已安装。
 */
func TestModelManagerFollowsDataDir(t *testing.T) {
	oldDir, newDir := t.TempDir(), t.TempDir()
	payload := []byte("amber-model")
	spec := ModelSpec{ID: "m", FileName: "m.onnx", DownloadURL: "https://models.invalid/m.onnx", SHA256: sha256Hex(payload), SizeBytes: int64(len(payload))}
	install := func(dir string) string {
		path := filepath.Join(dir, "models", "ocr", "m", "m.onnx")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, payload, 0o600)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	install(oldDir)
	m := NewModelManager(ModelManagerOptions{DataDir: oldDir, Catalog: []ModelSpec{spec}})
	if st, _ := m.Status("m"); st.State != ModelStateReady {
		t.Fatalf("旧目录中的模型应就绪: %+v", st)
	}
	m.SetDataDir(newDir)
	if st, _ := m.Status("m"); st.State != ModelStateNotInstalled || st.LocalPath != "" {
		t.Fatalf("新目录没有模型时应为未安装: %+v", st)
	}
	want := install(newDir)
	m.SetDataDir(newDir)
	if got, err := m.VerifyInstalledForLoad("m"); err != nil || got != want {
		t.Fatalf("应从新目录加载: %s %v", got, err)
	}
}
