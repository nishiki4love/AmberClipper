package ocr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

/**
 * TestModelManagerDownloadVerifyTamperAndDelete 验证：
 * 1. 非 HTTPS 清单地址默认被拒绝；
 * 2. 主动下载写入 .tmp、汇报进度、SHA-256 校验通过原子落盘；
 * 3. SHA-256 不匹配时立即删除损坏文件并返回 domain.ErrModelChecksumMismatch；
 * 4. 加载前二次校验可拦截磁盘篡改文件；
 * 5. DeleteModel 释放磁盘并重置为未安装状态。
 */
func TestModelManagerDownloadVerifyTamperAndDelete(t *testing.T) {
	payload := bytes.Repeat([]byte("AMBER-ONNX-WEIGHT-"), 4096)
	expectedSHA := sha256Hex(payload)

	var servedTampered atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if servedTampered.Load() {
			_, _ = w.Write([]byte("corrupted-model-bytes"))
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	// 1. 默认不允许非 HTTPS 下载地址（零放行）。
	strictMgr := NewModelManager(ModelManagerOptions{
		DataDir: t.TempDir(),
		Catalog: []ModelSpec{
			{
				ID:          "test-http",
				FileName:    "m.onnx",
				DownloadURL: srv.URL + "/m.onnx",
				SHA256:      expectedSHA,
				SizeBytes:   int64(len(payload)),
			},
		},
	})
	if _, err := strictMgr.Download(context.Background(), "test-http", nil); !errors.Is(err, ErrInsecureModelURL) {
		t.Fatalf("非 HTTPS 清单地址应返回 ErrInsecureModelURL，实际为 %v", err)
	}

	// 2. 下载校验成功路径。
	dataDir := t.TempDir()
	mgr := NewModelManager(ModelManagerOptions{
		DataDir:                  dataDir,
		AllowInsecureHTTPForTest: true,
		Catalog: []ModelSpec{
			{
				ID:          "test-model",
				Name:        "测试增强模型",
				FileName:    "model.onnx",
				DownloadURL: srv.URL + "/model.onnx",
				SHA256:      expectedSHA,
				SizeBytes:   int64(len(payload)),
			},
		},
	})

	if st, ok := mgr.Status("test-model"); !ok || st.State != ModelStateNotInstalled {
		t.Fatalf("初始状态应为 not_installed: ok=%v st=%+v", ok, st)
	}

	var mu sync.Mutex
	var states []ModelInstallState
	localPath, err := mgr.Download(context.Background(), "test-model", func(p ModelProgress) {
		mu.Lock()
		states = append(states, p.State)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("正常下载校验失败: %v", err)
	}
	wantPath := filepath.Join(dataDir, "models", "ocr", "test-model", "model.onnx")
	if localPath != wantPath {
		t.Fatalf("模型落盘路径异常: got=%q want=%q", localPath, wantPath)
	}
	mu.Lock()
	if !slices.Contains(states, ModelStateDownloading) || !slices.Contains(states, ModelStateVerifying) || !slices.Contains(states, ModelStateReady) {
		t.Fatalf("进度回调缺少必要状态阶段: %v", states)
	}
	mu.Unlock()

	// 加载前二次校验应通过。
	verifiedPath, err := mgr.VerifyInstalledForLoad("test-model")
	if err != nil || verifiedPath != wantPath {
		t.Fatalf("VerifyInstalledForLoad 失败: path=%q err=%v", verifiedPath, err)
	}

	// 3. 模拟磁盘文件被篡改，加载前强制 SHA-256 校验必须拒载并返回 ErrModelChecksumMismatch。
	if err := os.WriteFile(wantPath, []byte("tampered!"), 0o644); err != nil {
		t.Fatalf("篡改测试模型文件失败: %v", err)
	}
	if _, err := mgr.VerifyInstalledForLoad("test-model"); !errors.Is(err, domain.ErrModelChecksumMismatch) {
		t.Fatalf("篡改文件应被拒绝加载并返回 ErrModelChecksumMismatch，实际为 %v", err)
	}
	if st, _ := mgr.Status("test-model"); st.State != ModelStateError {
		t.Fatalf("篡改拒载后状态应切为 error，实际 %s", st.State)
	}

	// 4. 删除释放磁盘。
	if err := mgr.DeleteModel("test-model"); err != nil {
		t.Fatalf("DeleteModel 失败: %v", err)
	}
	if st, _ := mgr.Status("test-model"); st.State != ModelStateNotInstalled {
		t.Fatalf("DeleteModel 后状态应重置为 not_installed，实际 %s", st.State)
	}
	if _, err := os.Stat(wantPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DeleteModel 后模型文件应已删除")
	}

	// 5. 下载内容 SHA-256 不匹配时应立即删除临时文件并报 ErrModelChecksumMismatch。
	servedTampered.Store(true)
	if _, err := mgr.Download(context.Background(), "test-model", nil); !errors.Is(err, domain.ErrModelChecksumMismatch) {
		t.Fatalf("损坏下载应返回 ErrModelChecksumMismatch，实际为 %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(dataDir, "models", "ocr", "test-model"))
	if len(entries) != 0 {
		t.Fatalf("校验失败后不应残留任何 .tmp 或模型文件，实际: %+v", entries)
	}
}

/**
 * TestManagedONNXSessionLazyLoadAndIdleRelease 验证懒加载与空闲自动卸载模型权重机制。
 */
func TestManagedONNXSessionLazyLoadAndIdleRelease(t *testing.T) {
	fake := NewFakeONNXSession()
	fake.SetResult(macvision.RecognizeResult{
		FullText: "你好世界",
		Engine:   EngineLocalONNX,
	})
	managed := NewManagedONNXSession(fake, 40*time.Millisecond)
	defer func() { _ = managed.Close() }()

	if managed.IsLoaded() || fake.LoadCount() != 0 {
		t.Fatalf("启动阶段严禁预加载模型权重")
	}

	// 首次调用按需加载。
	res, err := managed.Recognize(context.Background(), "/tmp/m1.onnx", []byte("img"), nil)
	if err != nil || res.FullText != "你好世界" || !managed.IsLoaded() || fake.LoadCount() != 1 {
		t.Fatalf("首次推理懒加载异常: res=%+v loaded=%v loads=%d err=%v", res, managed.IsLoaded(), fake.LoadCount(), err)
	}

	// 同模型二次调用复用会话，不重复加载。
	_, err = managed.Recognize(context.Background(), "/tmp/m1.onnx", []byte("img"), nil)
	if err != nil || fake.LoadCount() != 1 {
		t.Fatalf("同模型连续推理应复用会话: loads=%d err=%v", fake.LoadCount(), err)
	}

	// 超过空闲超时后必须自动调用 Release 卸载模型权重。
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !managed.IsLoaded() && fake.ReleaseCount() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if managed.IsLoaded() || fake.ReleaseCount() < 1 {
		t.Fatalf("空闲超时后未自动卸载模型权重: loaded=%v releases=%d", managed.IsLoaded(), fake.ReleaseCount())
	}

	// 卸载后再次调用仍可平滑重新懒加载。
	_, err = managed.Recognize(context.Background(), "/tmp/m1.onnx", []byte("img"), nil)
	if err != nil || fake.LoadCount() != 2 || !managed.IsLoaded() {
		t.Fatalf("卸载后重新按需懒加载失败: loads=%d loaded=%v err=%v", fake.LoadCount(), managed.IsLoaded(), err)
	}
}

/**
 * TestRouterRecognizerHotSwitchAndFallback 验证：
 * 1. 默认走 Apple Vision；
 * 2. 模型就绪并校验通过时热切换至 local_onnx 生效；
 * 3. 切回 Apple Vision 立即释放模型权重；
 * 4. 模型未安装、被篡改、运行时不可用或推理出错时自动平滑回退 Apple Vision 并记录中文原因；
 * 5. 二维码检测始终复用 Apple Vision。
 */
func TestRouterRecognizerHotSwitchAndFallback(t *testing.T) {
	payload := []byte("valid-onnx-model-bytes")
	expectedSHA := sha256Hex(payload)
	dataDir := t.TempDir()
	modelDir := filepath.Join(dataDir, "models", "ocr", DefaultONNXModelID)
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatalf("创建模型目录失败: %v", err)
	}
	modelPath := filepath.Join(modelDir, "pp-ocr-v5-cjk-en.onnx")

	modelMgr := NewModelManager(ModelManagerOptions{
		DataDir: dataDir,
		Catalog: []ModelSpec{
			{
				ID:        DefaultONNXModelID,
				Name:      "PP-OCRv5",
				FileName:  "pp-ocr-v5-cjk-en.onnx",
				SHA256:    expectedSHA,
				SizeBytes: int64(len(payload)),
			},
		},
	})

	visionFake := macvision.NewFakeRecognizer()
	visionFake.SetRecognizeResult(macvision.RecognizeResult{
		FullText: "vision-text",
		Engine:   macvision.EngineAppleVision,
	})
	visionFake.SetBarcodes([]macvision.BarcodeItem{
		{Payload: "https://example.com", Symbology: "qr"},
	})

	onnxFake := NewFakeONNXSession()
	onnxFake.SetResult(macvision.RecognizeResult{
		FullText: "onnx-text",
		Engine:   EngineLocalONNX,
	})
	managed := NewManagedONNXSession(onnxFake, 10*time.Second)
	defer func() { _ = managed.Close() }()

	var fallbacks []string
	router := NewRouterRecognizer(RouterOptions{
		AppleVision:  visionFake,
		ModelManager: modelMgr,
		ONNXSession:  managed,
		OnFallback: func(reason string) {
			fallbacks = append(fallbacks, reason)
		},
	})

	// 1. 默认走系统 Apple Vision。
	res1, err := router.RecognizeText(context.Background(), []byte("img"), nil)
	if err != nil || res1.Engine != macvision.EngineAppleVision || res1.FullText != "vision-text" {
		t.Fatalf("默认应走 Apple Vision: res=%+v err=%v", res1, err)
	}

	// 2. 模型尚未安装时切换 local_onnx，应平滑回退 Apple Vision 并记录原因。
	router.SetEngine(EngineLocalONNX, DefaultONNXModelID)
	res2, err := router.RecognizeText(context.Background(), []byte("img"), nil)
	if err != nil || res2.Engine != macvision.EngineAppleVision || router.LastFallbackReason() == "" {
		t.Fatalf("未安装模型时应回退 Apple Vision 并记录原因: res=%+v reason=%q err=%v", res2, router.LastFallbackReason(), err)
	}

	// 3. 写入合法 SHA-256 模型文件后无需重启即热切换至 local_onnx。
	if err := os.WriteFile(modelPath, payload, 0o644); err != nil {
		t.Fatalf("写入测试模型失败: %v", err)
	}
	res3, err := router.RecognizeText(context.Background(), []byte("img"), nil)
	if err != nil || res3.Engine != EngineLocalONNX || res3.FullText != "onnx-text" || router.LastFallbackReason() != "" {
		t.Fatalf("合法模型就绪后应热切换走 local_onnx: res=%+v reason=%q err=%v", res3, router.LastFallbackReason(), err)
	}

	// 二维码检测始终走 Apple Vision。
	codes, err := router.DetectBarcodes(context.Background(), []byte("img"))
	if err != nil || len(codes) != 1 || codes[0].Payload != "https://example.com" {
		t.Fatalf("二维码检测应始终复用 Apple Vision: codes=%+v err=%v", codes, err)
	}

	// 4. 磁盘篡改后再次识别必须拒载并回退 Apple Vision。
	if err := os.WriteFile(modelPath, []byte("evil-tampered"), 0o644); err != nil {
		t.Fatalf("篡改测试模型失败: %v", err)
	}
	res4, err := router.RecognizeText(context.Background(), []byte("img"), nil)
	if err != nil || res4.Engine != macvision.EngineAppleVision || router.LastFallbackReason() == "" {
		t.Fatalf("篡改模型后应拒载并回退 Apple Vision: res=%+v reason=%q err=%v", res4, router.LastFallbackReason(), err)
	}

	// 5. 切回 Apple Vision 立即释放驻留权重。
	prevReleases := onnxFake.ReleaseCount()
	router.SetEngine(macvision.EngineAppleVision, "")
	if managed.IsLoaded() || onnxFake.ReleaseCount() <= prevReleases {
		t.Fatalf("切回 Apple Vision 应立即卸载 ONNX 模型权重")
	}

	// 6. PuregoONNXSession 在不存在候选动态库时应安全返回 ErrONNXRuntimeUnavailable。
	puregoSess := NewPuregoONNXSession([]string{"/non-existent/libonnxruntime.dylib"})
	if err := puregoSess.Load(modelPath); !errors.Is(err, ErrONNXRuntimeUnavailable) {
		t.Fatalf("缺少动态库时 PuregoONNXSession.Load 应返回 ErrONNXRuntimeUnavailable，实际为 %v", err)
	}
	if len(fallbacks) < 2 {
		t.Fatalf("期望至少收到 2 次回退回调，实际 %d", len(fallbacks))
	}
}
