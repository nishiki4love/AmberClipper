package ocr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * TestFormatBlocksLayout 验证多栏与表格排版整理器在中英文混排、多栏制表符与空行分段场景下的输出准确性。
 */
func TestFormatBlocksLayout(t *testing.T) {
	t.Run("中文块拼接不插多余空格且英文词间保留空格", func(t *testing.T) {
		blocks := []macvision.TextBlock{
			// 刻意打乱输入顺序，验证行内 X 排序与行间 Y 排序。
			{
				Text:        "Clipper",
				PixelBounds: macvision.PixelRect{X: 86, Y: 48, Width: 72, Height: 20},
			},
			{
				Text:        "剪贴板",
				PixelBounds: macvision.PixelRect{X: 54, Y: 10, Width: 60, Height: 20},
			},
			{
				Text:        "Amber",
				PixelBounds: macvision.PixelRect{X: 10, Y: 48, Width: 68, Height: 20},
			},
			{
				Text:        "琥珀",
				PixelBounds: macvision.PixelRect{X: 10, Y: 10, Width: 40, Height: 20},
			},
			{
				Text:        "引擎",
				PixelBounds: macvision.PixelRect{X: 118, Y: 12, Width: 40, Height: 20},
			},
			{
				Text:        "v0.1",
				PixelBounds: macvision.PixelRect{X: 166, Y: 48, Width: 42, Height: 20},
			},
		}

		got := FormatBlocksLayout(blocks)
		want := "琥珀剪贴板引擎\nAmber Clipper v0.1"
		if got != want {
			t.Fatalf("FormatBlocksLayout() =\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("多栏与表格水平大间隙保留制表符", func(t *testing.T) {
		// 行高 20，1.8 倍阈值为 36；列间隙分别为 90 与 80，均应插入 \t。
		blocks := []macvision.TextBlock{
			{Text: "状态", PixelBounds: macvision.PixelRect{X: 260, Y: 10, Width: 40, Height: 20}},
			{Text: "模块", PixelBounds: macvision.PixelRect{X: 10, Y: 10, Width: 40, Height: 20}},
			{Text: "耗时", PixelBounds: macvision.PixelRect{X: 140, Y: 10, Width: 40, Height: 20}},
			{Text: "OCR", PixelBounds: macvision.PixelRect{X: 10, Y: 38, Width: 40, Height: 20}},
			{Text: "42ms", PixelBounds: macvision.PixelRect{X: 140, Y: 38, Width: 48, Height: 20}},
			{Text: "通过", PixelBounds: macvision.PixelRect{X: 260, Y: 38, Width: 40, Height: 20}},
		}

		got := FormatBlocksLayout(blocks)
		want := "模块\t耗时\t状态\nOCR\t42ms\t通过"
		if got != want {
			t.Fatalf("FormatBlocksLayout() =\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("垂直大间距插入空行分段且兼容仅归一化坐标", func(t *testing.T) {
		// 行高 0.04，1.5 倍阈值为 0.06：
		// 第 1 行与第 2 行垂直间距 = 0.16 - 0.14 = 0.02（单换行）；
		// 第 2 行与第 3 行垂直间距 = 0.28 - 0.20 = 0.08 > 0.06（空行分段）。
		blocks := []macvision.TextBlock{
			{Text: "第一段第一行", Bounds: macvision.NormalizedRect{X: 0.05, Y: 0.10, Width: 0.30, Height: 0.04}},
			{Text: "第一段第二行", Bounds: macvision.NormalizedRect{X: 0.05, Y: 0.16, Width: 0.30, Height: 0.04}},
			{Text: "第二段左栏", Bounds: macvision.NormalizedRect{X: 0.05, Y: 0.28, Width: 0.18, Height: 0.04}},
			{Text: "第二段右栏", Bounds: macvision.NormalizedRect{X: 0.45, Y: 0.28, Width: 0.18, Height: 0.04}},
		}

		got := FormatBlocksLayout(blocks)
		want := "第一段第一行\n第一段第二行\n\n第二段左栏\t第二段右栏"
		if got != want {
			t.Fatalf("FormatBlocksLayout() =\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("空白块与空输入返回空字符串且不修改入参", func(t *testing.T) {
		if got := FormatBlocksLayout(nil); got != "" {
			t.Fatalf("expected empty string for nil blocks, got %q", got)
		}
		blocks := []macvision.TextBlock{
			{Text: "   "},
			{Text: "\t\n"},
		}
		if got := FormatBlocksLayout(blocks); got != "" {
			t.Fatalf("expected empty string for whitespace blocks, got %q", got)
		}
	})
}

/**
 * TestServiceRecognizeImage 验证 RecognizeImage 的默认语言回退、边界框转换、排版整理与参数校验。
 */
func TestServiceRecognizeImage(t *testing.T) {
	fake := macvision.NewFakeRecognizer()
	fake.SetRecognizeResult(macvision.RecognizeResult{
		Engine:     macvision.EngineAppleVision,
		DurationMs: 18,
		Blocks: []macvision.TextBlock{
			{
				Text:        "离线",
				Bounds:      macvision.NormalizedRect{X: 0.1, Y: 0.1, Width: 0.1, Height: 0.05},
				PixelBounds: macvision.PixelRect{X: 100, Y: 100, Width: 100, Height: 50},
				Confidence:  0.98,
			},
			{
				Text:        "识字",
				Bounds:      macvision.NormalizedRect{X: 0.21, Y: 0.1, Width: 0.1, Height: 0.05},
				PixelBounds: macvision.PixelRect{X: 210, Y: 100, Width: 100, Height: 50},
				Confidence:  0.95,
			},
			{
				Text:        "Vision",
				Bounds:      macvision.NormalizedRect{X: 0.6, Y: 0.1, Width: 0.15, Height: 0.05},
				PixelBounds: macvision.PixelRect{X: 600, Y: 100, Width: 150, Height: 50},
				Confidence:  0.99,
			},
		},
	})

	svc := NewService(Options{Recognizer: fake})
	if !svc.Ready() {
		t.Fatalf("expected service to be ready")
	}

	res, err := svc.RecognizeImage(context.Background(), []byte("fake-png-bytes"), nil)
	if err != nil {
		t.Fatalf("RecognizeImage() unexpected error: %v", err)
	}

	wantText := "离线识字\tVision"
	if res.FullText != wantText {
		t.Fatalf("FullText = %q, want %q", res.FullText, wantText)
	}
	if res.Engine != macvision.EngineAppleVision {
		t.Fatalf("Engine = %q, want %q", res.Engine, macvision.EngineAppleVision)
	}
	if res.Duration != 18*time.Millisecond {
		t.Fatalf("Duration = %v, want 18ms", res.Duration)
	}
	if len(res.Blocks) != 3 {
		t.Fatalf("len(Blocks) = %d, want 3", len(res.Blocks))
	}
	if res.Blocks[0].Bounds != (domain.Rect{X: 0.1, Y: 0.1, Width: 0.1, Height: 0.05}) {
		t.Fatalf("unexpected converted block bounds: %+v", res.Blocks[0].Bounds)
	}

	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 recognizer call, got %d", len(calls))
	}
	if !slices.Equal(calls[0].Languages, DefaultLanguages()) {
		t.Fatalf("default languages = %v, want %v", calls[0].Languages, DefaultLanguages())
	}

	t.Run("空图像返回结构化错误", func(t *testing.T) {
		_, err := svc.RecognizeImage(context.Background(), nil, nil)
		if !errors.Is(err, ErrEmptyImage) || !errors.Is(err, macvision.ErrInvalidImage) {
			t.Fatalf("expected ErrEmptyImage & macvision.ErrInvalidImage, got %v", err)
		}
	})

	t.Run("未注入识别器或带类型空指针不崩溃且返回 ErrNilRecognizer", func(t *testing.T) {
		var typedNil *macvision.FakeRecognizer
		nilSvc := NewService(Options{Recognizer: typedNil})
		if nilSvc.Ready() {
			t.Fatalf("expected typed-nil recognizer service not ready")
		}
		_, err := nilSvc.RecognizeImage(context.Background(), []byte("img"), nil)
		if !errors.Is(err, ErrNilRecognizer) || !errors.Is(err, domain.ErrInvalidArgument) {
			t.Fatalf("expected ErrNilRecognizer & domain.ErrInvalidArgument, got %v", err)
		}
	})
}

/**
 * TestDetectQRCodesAndAutoOpen 验证单图多二维码去重、安全协议判定（拦阻 javascript:/file:）
 * 以及 AutoOpenURL 默认关闭与显式开启仅打开合法 http/https 链接的行为。
 */
func TestDetectQRCodesAndAutoOpen(t *testing.T) {
	fake := macvision.NewFakeRecognizer()
	fake.SetBarcodes([]macvision.BarcodeItem{
		{
			Payload:   "https://amberclipper.dev/docs",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.05, Y: 0.1, Width: 0.2, Height: 0.2},
		},
		{
			// 重复项（含前后空白）应被去重。
			Payload:   "  https://amberclipper.dev/docs  ",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.05, Y: 0.1, Width: 0.2, Height: 0.2},
		},
		{
			Payload:   "https://example.com/release?v=1",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.35, Y: 0.1, Width: 0.2, Height: 0.2},
		},
		{
			Payload:   "纯文本二维码：线下核销码 A942",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.65, Y: 0.1, Width: 0.2, Height: 0.2},
		},
		{
			// 危险协议不得被判定为可打开链接，应归类为纯文本且绝不触发自动打开。
			Payload:   "javascript:alert(1)",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.05, Y: 0.5, Width: 0.2, Height: 0.2},
		},
		{
			// 空白 payload 应被过滤。
			Payload:   "   \t\n ",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.4, Y: 0.5, Width: 0.2, Height: 0.2},
		},
	})

	var opened []string
	svc := NewService(Options{
		Recognizer: fake,
		QRURLOpener: func(rawURL string) error {
			opened = append(opened, rawURL)
			return nil
		},
	})

	// 1. 直接验证 DetectQRCodes 去重与 IsURL 判定。
	qrs, err := svc.DetectQRCodes(context.Background(), []byte("fake-qr-image"))
	if err != nil {
		t.Fatalf("DetectQRCodes() unexpected error: %v", err)
	}
	if len(qrs) != 4 {
		t.Fatalf("len(qrs) = %d, want 4 (got %+v)", len(qrs), qrs)
	}
	if !qrs[0].IsURL || qrs[0].Payload != "https://amberclipper.dev/docs" {
		t.Fatalf("qrs[0] unexpected: %+v", qrs[0])
	}
	if !qrs[1].IsURL || qrs[1].Payload != "https://example.com/release?v=1" {
		t.Fatalf("qrs[1] unexpected: %+v", qrs[1])
	}
	if qrs[2].IsURL || qrs[2].Payload != "纯文本二维码：线下核销码 A942" {
		t.Fatalf("qrs[2] unexpected: %+v", qrs[2])
	}
	if qrs[3].IsURL || qrs[3].Payload != "javascript:alert(1)" {
		t.Fatalf("javascript: payload must not be marked IsURL: %+v", qrs[3])
	}

	// 2. 验证 AnalyzeImage 默认 AutoOpenURL=false 时绝不调用 QRURLOpener，且 OCR 为空不中断二维码结果。
	defaultRes, err := svc.AnalyzeImage(context.Background(), []byte("fake-qr-image"), AnalyzeOptions{})
	if err != nil {
		t.Fatalf("AnalyzeImage(default) unexpected error: %v", err)
	}
	if defaultRes.URLCount != 2 || defaultRes.TextQRCount != 2 {
		t.Fatalf("counts = (URL:%d, Text:%d), want (2, 2)", defaultRes.URLCount, defaultRes.TextQRCount)
	}
	if len(opened) != 0 {
		t.Fatalf("AutoOpenURL defaults to false, but QRURLOpener was called: %v", opened)
	}
	if len(defaultRes.AutoOpenedURLs) != 0 {
		t.Fatalf("expected empty AutoOpenedURLs when disabled, got %v", defaultRes.AutoOpenedURLs)
	}

	// 3. 验证显式开启 AutoOpenURL=true 时仅打开 2 个合法 https:// 链接，不打开 javascript: 与纯文本。
	openRes, err := svc.AnalyzeImage(context.Background(), []byte("fake-qr-image"), AnalyzeOptions{
		AutoOpenURL: true,
	})
	if err != nil {
		t.Fatalf("AnalyzeImage(AutoOpenURL=true) unexpected error: %v", err)
	}
	wantOpened := []string{
		"https://amberclipper.dev/docs",
		"https://example.com/release?v=1",
	}
	if !slices.Equal(opened, wantOpened) {
		t.Fatalf("opened URLs = %v, want %v", opened, wantOpened)
	}
	if !slices.Equal(openRes.AutoOpenedURLs, wantOpened) {
		t.Fatalf("AutoOpenedURLs = %v, want %v", openRes.AutoOpenedURLs, wantOpened)
	}

	// 4. 额外校验 file:、data:、空 Host 等危险或非法 URL 均返回 false。
	invalidCases := []string{
		"",
		"javascript:alert(document.cookie)",
		"file:///Users/demo/secret.txt",
		"data:text/html,<h1>x</h1>",
		"mailto:test@example.com",
		"https://",
		"https:///only-path",
		"https://:8080",
		"http://example.com/with space",
	}
	for _, raw := range invalidCases {
		if IsSafeHTTPURL(raw) {
			t.Fatalf("IsSafeHTTPURL(%q) = true, want false", raw)
		}
	}
	for _, raw := range []string{"http://localhost:8080/ok", "HTTPS://AmberClipper.dev/path?a=1"} {
		if !IsSafeHTTPURL(raw) {
			t.Fatalf("IsSafeHTTPURL(%q) = false, want true", raw)
		}
	}
}

/**
 * TestAnalyzeClipItemEndToEndSearchByOCRText 执行“截图入库 → AnalyzeClipItem 离线 OCR 回写 → FTS5 以文搜图”端到端验证。
 * 使用真实 SQLite WAL + FTS5 资料库（storage.Open）与临时磁盘原图文件，验证通过中文关键词精确命中目标截图卡片。
 */
func TestAnalyzeClipItemEndToEndSearchByOCRText(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	store, err := storage.Open(tmpDir)
	if err != nil {
		t.Fatalf("storage.Open(%q) failed: %v", tmpDir, err)
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("store.Close() failed: %v", closeErr)
		}
	}()

	// 将模拟截图原图落盘，验证 AnalyzeClipItem 从 item.MediaOriginalPath 读取图像字节的路径。
	mediaPath := filepath.Join(tmpDir, "screenshot-e2e.png")
	if err := os.WriteFile(mediaPath, []byte("mock-screenshot-png-payload"), 0o644); err != nil {
		t.Fatalf("write temp screenshot failed: %v", err)
	}

	now := time.Now().UTC()
	screenshotItem := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "屏幕截图 2026-12-31",
		ContentText:       "",
		ContentHash:       "sha256-e2e-ocr-screenshot-001",
		SourceApp:         "AmberClipper",
		SourceBundleID:    "com.amberclipper.app",
		SourceType:        domain.SourceTypeLocalScreenshot,
		MediaOriginalPath: mediaPath,
		ImageWidth:        1440,
		ImageHeight:       900,
		ByteSize:          27,
		CreatedAt:         now,
		LastCopiedAt:      now,
	}
	if err := store.Clips().Create(ctx, screenshotItem); err != nil {
		t.Fatalf("store.Clips().Create() failed: %v", err)
	}
	if screenshotItem.ID <= 0 {
		t.Fatalf("expected created clip item ID > 0, got %d", screenshotItem.ID)
	}

	// 存入另一条无关文本记录，确保以文搜图仅命中目标截图卡片。
	otherItem := &domain.ClipItem{
		ContentType:    domain.ContentTypeText,
		Title:          "日常备忘",
		ContentText:    "购买咖啡豆与燕麦奶",
		ContentHash:    "sha256-e2e-other-text-002",
		SourceApp:      "Notes",
		SourceBundleID: "com.apple.Notes",
		SourceType:     domain.SourceTypeSystemCopy,
		ByteSize:       27,
		CharCount:      9,
		CreatedAt:      now,
		LastCopiedAt:   now,
	}
	if err := store.Clips().Create(ctx, otherItem); err != nil {
		t.Fatalf("create unrelated clip failed: %v", err)
	}

	// 注入 FakeRecognizer，预设包含中文关键词、表格与二维码的识别结果。
	fake := macvision.NewFakeRecognizer()
	fake.SetTextBlocks([]macvision.TextBlock{
		{
			Text:        "季度研发汇报",
			PixelBounds: macvision.PixelRect{X: 20, Y: 20, Width: 120, Height: 24},
			Confidence:  0.99,
		},
		{
			Text:        "中文关键词",
			PixelBounds: macvision.PixelRect{X: 20, Y: 60, Width: 100, Height: 24},
			Confidence:  0.97,
		},
		{
			Text:        "离线索引完成",
			PixelBounds: macvision.PixelRect{X: 240, Y: 60, Width: 120, Height: 24},
			Confidence:  0.96,
		},
	})
	fake.SetBarcodes([]macvision.BarcodeItem{
		{
			Payload:   "https://amberclipper.dev/report",
			Symbology: "qr",
			Bounds:    macvision.NormalizedRect{X: 0.75, Y: 0.70, Width: 0.20, Height: 0.20},
		},
	})

	svc := NewService(Options{
		Recognizer: fake,
		Repo:       store.Clips(),
	})

	analysis, err := svc.AnalyzeClipItem(ctx, *screenshotItem, AnalyzeOptions{})
	if err != nil {
		t.Fatalf("AnalyzeClipItem() failed: %v", err)
	}
	if analysis.UpdatedClipID != screenshotItem.ID {
		t.Fatalf("UpdatedClipID = %d, want %d", analysis.UpdatedClipID, screenshotItem.ID)
	}
	wantFullText := "季度研发汇报\n中文关键词\t离线索引完成"
	if analysis.OCR.FullText != wantFullText {
		t.Fatalf("OCR.FullText = %q, want %q", analysis.OCR.FullText, wantFullText)
	}
	if analysis.URLCount != 1 || analysis.TextQRCount != 0 {
		t.Fatalf("QR counts = (URL:%d, Text:%d), want (1, 0)", analysis.URLCount, analysis.TextQRCount)
	}

	// 验证数据库中的 ocr_text 字段已被完整回写。
	reloaded, err := store.Clips().GetByID(ctx, screenshotItem.ID)
	if err != nil {
		t.Fatalf("GetByID() failed: %v", err)
	}
	if reloaded.OCRText != wantFullText {
		t.Fatalf("persisted OCRText = %q, want %q", reloaded.OCRText, wantFullText)
	}

	// 验证通过真实 SQLite FTS5 全文检索“中文关键词”精确命中该截图卡片。
	searchRes, err := store.Clips().Search(ctx, domain.SearchQuery{
		Keyword: "中文关键词",
	})
	if err != nil {
		t.Fatalf("Search() failed: %v", err)
	}
	if searchRes.Total != 1 || len(searchRes.Items) != 1 {
		t.Fatalf("Search(中文关键词) returned total=%d len=%d, want 1", searchRes.Total, len(searchRes.Items))
	}
	if searchRes.Items[0].ID != screenshotItem.ID {
		t.Fatalf("matched item ID = %d, want %d", searchRes.Items[0].ID, screenshotItem.ID)
	}
	if !strings.Contains(searchRes.Items[0].OCRText, "中文关键词") {
		t.Fatalf("matched item OCRText = %q, expected to contain 中文关键词", searchRes.Items[0].OCRText)
	}
}

/**
 * TestAnalyzeClipItemDirectImageBytesAndEdgeCases 验证 opts.ImageBytes 直接传入以及缺少图片来源时的错误处理。
 */
func TestAnalyzeClipItemDirectImageBytesAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	fake := macvision.NewFakeRecognizer()
	fake.SetTextBlocks([]macvision.TextBlock{
		{Text: "Direct", PixelBounds: macvision.PixelRect{X: 10, Y: 10, Width: 60, Height: 20}},
		{Text: "Memory", PixelBounds: macvision.PixelRect{X: 78, Y: 10, Width: 70, Height: 20}},
	})

	svc := NewService(Options{Recognizer: fake})

	res, err := svc.AnalyzeClipItem(ctx, domain.ClipItem{ID: 99}, AnalyzeOptions{
		ImageBytes: []byte("in-memory-png"),
	})
	if err != nil {
		t.Fatalf("AnalyzeClipItem with ImageBytes failed: %v", err)
	}
	if res.OCR.FullText != "Direct Memory" {
		t.Fatalf("FullText = %q, want %q", res.OCR.FullText, "Direct Memory")
	}
	if res.UpdatedClipID != 0 {
		t.Fatalf("expected UpdatedClipID=0 when repo is nil, got %d", res.UpdatedClipID)
	}

	_, err = svc.AnalyzeClipItem(ctx, domain.ClipItem{}, AnalyzeOptions{})
	if !errors.Is(err, ErrEmptyImage) || !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrEmptyImage & domain.ErrInvalidArgument, got %v", err)
	}
}

/**
 * TestAnalyzeImageConcurrencyErrorsAndCancellation 验证并发分析、单项为空或报错容错、打开链接错误汇总与上下文取消。
 */
func TestAnalyzeImageConcurrencyErrorsAndCancellation(t *testing.T) {
	t.Run("并发调用 AnalyzeImage 无数据竞争", func(t *testing.T) {
		fake := macvision.NewFakeRecognizer()
		fake.SetTextBlocks([]macvision.TextBlock{
			{Text: "并发", PixelBounds: macvision.PixelRect{X: 10, Y: 10, Width: 40, Height: 20}},
			{Text: "安全", PixelBounds: macvision.PixelRect{X: 52, Y: 10, Width: 40, Height: 20}},
		})
		fake.SetBarcodes([]macvision.BarcodeItem{
			{Payload: "https://amberclipper.dev/a", Symbology: "qr"},
			{Payload: "plain-token", Symbology: "qr"},
		})

		svc := NewService(Options{Recognizer: fake})

		const workers = 12
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := svc.AnalyzeImage(context.Background(), []byte("concurrent-img"), AnalyzeOptions{})
				if err != nil {
					errCh <- err
					return
				}
				if res.OCR.FullText != "并发安全" || res.URLCount != 1 || res.TextQRCount != 1 {
					errCh <- errors.New("unexpected concurrent analysis result")
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent AnalyzeImage failed: %v", err)
		}
	})

	t.Run("子任务失败保留另一项结果并返回对应错误", func(t *testing.T) {
		fake := macvision.NewFakeRecognizer()
		fake.SetTextBlocks([]macvision.TextBlock{
			{Text: "保留文字", PixelBounds: macvision.PixelRect{X: 10, Y: 10, Width: 80, Height: 20}},
		})
		fake.SetBarcodeError(macvision.ErrBarcodeFailed)

		svc := NewService(Options{Recognizer: fake})
		res, err := svc.AnalyzeImage(context.Background(), []byte("partial-fail-img"), AnalyzeOptions{})
		if !errors.Is(err, macvision.ErrBarcodeFailed) {
			t.Fatalf("expected macvision.ErrBarcodeFailed, got %v", err)
		}
		if res.OCR.FullText != "保留文字" {
			t.Fatalf("expected OCR result preserved on QR error, got %q", res.OCR.FullText)
		}
	})

	t.Run("打开链接回调失败时返回错误并保留成功打开记录", func(t *testing.T) {
		fake := macvision.NewFakeRecognizer()
		fake.SetBarcodes([]macvision.BarcodeItem{
			{Payload: "https://ok.example.com", Symbology: "qr"},
			{Payload: "https://fail.example.com", Symbology: "qr"},
		})
		openBoom := errors.New("browser unavailable")
		svc := NewService(Options{
			Recognizer: fake,
			QRURLOpener: func(rawURL string) error {
				if strings.Contains(rawURL, "fail") {
					return openBoom
				}
				return nil
			},
		})

		res, err := svc.AnalyzeImage(context.Background(), []byte("open-err-img"), AnalyzeOptions{
			AutoOpenURL: true,
		})
		if !errors.Is(err, openBoom) {
			t.Fatalf("expected openBoom error, got %v", err)
		}
		if !slices.Equal(res.AutoOpenedURLs, []string{"https://ok.example.com"}) {
			t.Fatalf("AutoOpenedURLs = %v, want [https://ok.example.com]", res.AutoOpenedURLs)
		}
	})

	t.Run("上下文取消立即中止识别", func(t *testing.T) {
		fake := macvision.NewFakeRecognizer()
		fake.SetDelay(200 * time.Millisecond)

		svc := NewService(Options{Recognizer: fake})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := svc.AnalyzeImage(ctx, []byte("canceled-img"), AnalyzeOptions{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

/** overwritingRecognizer 在识别途中执行 during，模拟用户此时覆盖了原图。 */
type overwritingRecognizer struct {
	macvision.Recognizer
	during func()
}

func (r overwritingRecognizer) RecognizeText(ctx context.Context, data []byte, languages []string) (macvision.RecognizeResult, error) {
	r.during()
	return r.Recognizer.RecognizeText(ctx, data, languages)
}

/**
 * TestStaleRecognitionIsNotWrittenBack 验证识别期间图片已被打码覆盖时，旧结果不写回，被遮住的文字不会重新可搜；
 * 结果仍返回给界面，不视为失败。
 */
func TestStaleRecognitionIsNotWrittenBack(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	item := domain.ClipItem{ContentType: domain.ContentTypeImage, Title: "截图", ContentHash: "before-redaction"}
	if err := store.Clips().Create(ctx, &item); err != nil {
		t.Fatal(err)
	}
	fake := macvision.NewFakeRecognizer()
	fake.SetTextBlocks([]macvision.TextBlock{{Text: "被遮住的卡号", Confidence: 0.9}})
	svc := NewService(Options{Repo: store.Clips(), Recognizer: overwritingRecognizer{fake, func() {
		redacted := item
		redacted.ContentHash = "after-redaction"
		if err := store.Clips().Update(ctx, &redacted); err != nil {
			t.Error(err)
		}
	}}})
	res, err := svc.AnalyzeClipItem(ctx, item, AnalyzeOptions{ImageBytes: []byte("png")})
	if err != nil || res.UpdatedClipID != 0 || !strings.Contains(res.OCR.FullText, "被遮住的卡号") {
		t.Fatalf("结果应返回但不写回: updated=%d text=%q err=%v", res.UpdatedClipID, res.OCR.FullText, err)
	}
	row, err := store.Clips().GetByID(ctx, item.ID)
	if err != nil || row.OCRText != "" {
		t.Fatalf("旧识别文字不应写回: %q %v", row.OCRText, err)
	}
}
