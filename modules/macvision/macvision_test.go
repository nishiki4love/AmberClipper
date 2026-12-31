package macvision

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

/**
 * TestFakeRecognizerTextAndBarcodes 验证 FakeRecognizer 的预设文本块、多二维码、深拷贝隔离与调用记录。
 */
func TestFakeRecognizerTextAndBarcodes(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeRecognizer()

	// 验证空字节输入返回 ErrInvalidImage。
	if _, err := fake.RecognizeText(ctx, nil, nil); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("nil 图像调用 RecognizeText 应返回 ErrInvalidImage，实际为 %v", err)
	}
	if _, err := fake.DetectBarcodes(ctx, []byte{}); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("空图像调用 DetectBarcodes 应返回 ErrInvalidImage，实际为 %v", err)
	}

	// 验证 SetTextBlocks 自动拼接 FullText 并保留默认引擎标识。
	presetBlocks := []TextBlock{
		{
			Text:        "第一行文本",
			Bounds:      NormalizedRect{X: 0.1, Y: 0.1, Width: 0.4, Height: 0.1},
			PixelBounds: PixelRect{X: 100, Y: 50, Width: 400, Height: 50},
			Confidence:  0.98,
		},
		{
			Text:        "第二行文本",
			Bounds:      NormalizedRect{X: 0.1, Y: 0.3, Width: 0.5, Height: 0.1},
			PixelBounds: PixelRect{X: 100, Y: 150, Width: 500, Height: 50},
			Confidence:  0.95,
		},
	}
	fake.SetTextBlocks(presetBlocks)

	// 修改外部入参切片，验证不会污染内部预设。
	presetBlocks[0].Text = "mutated-input"

	res, err := fake.RecognizeText(ctx, []byte("fake-png"), []string{"zh-Hans", "en-US"})
	if err != nil {
		t.Fatalf("RecognizeText 不应失败: %v", err)
	}
	if res.Engine != EngineAppleVision {
		t.Fatalf("默认引擎应为 %q，实际为 %q", EngineAppleVision, res.Engine)
	}
	if res.FullText != "第一行文本\n第二行文本" {
		t.Fatalf("自动拼接的 FullText 不匹配: got=%q", res.FullText)
	}
	if len(res.Blocks) != 2 || res.Blocks[0].Text != "第一行文本" {
		t.Fatalf("返回文本块不匹配: %+v", res.Blocks)
	}

	// 修改返回切片，验证输出已做深拷贝隔离。
	res.Blocks[0].Text = "mutated-output"
	resAgain, err := fake.RecognizeText(ctx, []byte("fake-png"), nil)
	if err != nil {
		t.Fatalf("二次 RecognizeText 失败: %v", err)
	}
	if resAgain.Blocks[0].Text != "第一行文本" {
		t.Fatalf("FakeRecognizer 返回的 Blocks 未做深拷贝隔离")
	}

	// 验证 SetRecognizeResult 完整覆盖与默认引擎补全。
	fake.SetRecognizeResult(RecognizeResult{
		FullText:   "自定义全文",
		Blocks:     []TextBlock{{Text: "单块", Confidence: 0.99}},
		DurationMs: 42,
	})
	customRes, err := fake.RecognizeText(ctx, []byte("fake-png"), []string{"en-US"})
	if err != nil {
		t.Fatalf("自定义结果 RecognizeText 失败: %v", err)
	}
	if customRes.FullText != "自定义全文" || customRes.Engine != EngineAppleVision || customRes.DurationMs != 42 {
		t.Fatalf("自定义识别结果不匹配: %+v", customRes)
	}

	// 验证多二维码预设与深拷贝隔离。
	presetBarcodes := []BarcodeItem{
		{
			Payload:     "https://amberclipper.local/1",
			Symbology:   "qr",
			Bounds:      NormalizedRect{X: 0.05, Y: 0.1, Width: 0.3, Height: 0.3},
			PixelBounds: PixelRect{X: 50, Y: 100, Width: 300, Height: 300},
		},
		{
			Payload:     "AMBER-QR-2",
			Symbology:   "qr",
			Bounds:      NormalizedRect{X: 0.55, Y: 0.1, Width: 0.3, Height: 0.3},
			PixelBounds: PixelRect{X: 550, Y: 100, Width: 300, Height: 300},
		},
	}
	fake.SetBarcodes(presetBarcodes)
	presetBarcodes[0].Payload = "mutated-qr"

	items, err := fake.DetectBarcodes(ctx, []byte("fake-qr-png"))
	if err != nil {
		t.Fatalf("DetectBarcodes 失败: %v", err)
	}
	if len(items) != 2 || items[0].Payload != "https://amberclipper.local/1" || items[1].Payload != "AMBER-QR-2" {
		t.Fatalf("二维码检测结果不匹配: %+v", items)
	}

	items[0].Payload = "mutated-out-qr"
	itemsAgain, err := fake.DetectBarcodes(ctx, []byte("fake-qr-png"))
	if err != nil {
		t.Fatalf("二次 DetectBarcodes 失败: %v", err)
	}
	if itemsAgain[0].Payload != "https://amberclipper.local/1" {
		t.Fatalf("FakeRecognizer 返回的 BarcodeItem 切片未做深拷贝隔离")
	}

	// 验证调用历史记录与 ResetCalls。
	if fake.CallCount("RecognizeText") != 4 || fake.CallCount("DetectBarcodes") != 3 {
		t.Fatalf("调用计数异常: ocr=%d qr=%d", fake.CallCount("RecognizeText"), fake.CallCount("DetectBarcodes"))
	}
	calls := fake.Calls()
	if len(calls) != 7 || !slices.Equal(calls[2].Languages, []string{"zh-Hans", "en-US"}) {
		t.Fatalf("调用历史记录不匹配: %+v", calls)
	}
	fake.ResetCalls()
	if len(fake.Calls()) != 0 {
		t.Fatalf("ResetCalls 后调用历史应为空")
	}
}

/**
 * TestFakeRecognizerDelayCancellationAndErrors 验证延迟模拟、上下文取消、超时与错误注入恢复。
 */
func TestFakeRecognizerDelayCancellationAndErrors(t *testing.T) {
	fake := NewFakeRecognizer()
	fake.SetTextBlocks([]TextBlock{{Text: "延迟测试", Confidence: 0.9}})
	fake.SetBarcodes([]BarcodeItem{{Payload: "QR-DELAY", Symbology: "qr"}})
	fake.SetDelay(20 * time.Millisecond)

	// 验证正常延迟执行并自动填充 DurationMs。
	start := time.Now()
	res, err := fake.RecognizeText(context.Background(), []byte("img"), nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("带延迟的 RecognizeText 不应失败: %v", err)
	}
	if elapsed < 15*time.Millisecond || res.DurationMs < 20 {
		t.Fatalf("延迟模拟未生效: elapsed=%v durationMs=%d", elapsed, res.DurationMs)
	}

	// 验证已取消上下文立即返回 context.Canceled。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	fake.SetDelay(2 * time.Second)
	cancelStart := time.Now()
	if _, err := fake.RecognizeText(canceledCtx, []byte("img"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文应返回 context.Canceled，实际为 %v", err)
	}
	if _, err := fake.DetectBarcodes(canceledCtx, []byte("img")); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文调用 DetectBarcodes 应返回 context.Canceled，实际为 %v", err)
	}
	if time.Since(cancelStart) > 200*time.Millisecond {
		t.Fatalf("已取消上下文未立即返回")
	}

	// 验证延迟等待期间超时中止。
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer timeoutCancel()
	if _, err := fake.RecognizeText(timeoutCtx, []byte("img"), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时上下文应返回 context.DeadlineExceeded，实际为 %v", err)
	}

	timeoutCtx2, timeoutCancel2 := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer timeoutCancel2()
	if _, err := fake.DetectBarcodes(timeoutCtx2, []byte("img")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时上下文调用 DetectBarcodes 应返回 context.DeadlineExceeded，实际为 %v", err)
	}

	// 验证错误注入与清除恢复。
	fake.SetDelay(0)
	fake.SetRecognizeError(ErrRecognitionFailed)
	if _, err := fake.RecognizeText(context.Background(), []byte("img"), nil); !errors.Is(err, ErrRecognitionFailed) {
		t.Fatalf("注入 ErrRecognitionFailed 未生效: %v", err)
	}
	fake.SetRecognizeError(nil)
	if _, err := fake.RecognizeText(context.Background(), []byte("img"), nil); err != nil {
		t.Fatalf("清除 OCR 错误注入后应恢复成功: %v", err)
	}

	fake.SetBarcodeError(ErrBarcodeFailed)
	if _, err := fake.DetectBarcodes(context.Background(), []byte("img")); !errors.Is(err, ErrBarcodeFailed) {
		t.Fatalf("注入 ErrBarcodeFailed 未生效: %v", err)
	}
	fake.SetBarcodeError(nil)
	if items, err := fake.DetectBarcodes(context.Background(), []byte("img")); err != nil || len(items) != 1 {
		t.Fatalf("清除二维码错误注入后应恢复成功: items=%+v err=%v", items, err)
	}
}

/**
 * TestFakeRecognizerConcurrentAccess 验证 FakeRecognizer 在多协程并发读写与调用下无竞态。
 */
func TestFakeRecognizerConcurrentAccess(t *testing.T) {
	fake := NewFakeRecognizer()
	fake.SetTextBlocks([]TextBlock{{Text: "并发识别", Confidence: 0.96}})
	fake.SetBarcodes([]BarcodeItem{{Payload: "CONCURRENT-QR", Symbology: "qr"}})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for range 20 {
				if worker%2 == 0 {
					_, _ = fake.RecognizeText(context.Background(), []byte("img"), []string{"zh-Hans"})
				} else {
					_, _ = fake.DetectBarcodes(context.Background(), []byte("img"))
				}
				_ = fake.Calls()
				_ = fake.CallCount("RecognizeText")
			}
		}(i)
	}
	wg.Wait()

	if fake.CallCount("RecognizeText") != 80 || fake.CallCount("DetectBarcodes") != 80 {
		t.Fatalf("并发调用计数异常: ocr=%d qr=%d", fake.CallCount("RecognizeText"), fake.CallCount("DetectBarcodes"))
	}
}

/**
 * TestNativeRecognizerInvalidImages 验证 macOS 原生实现面对空字节与非法图像载荷均返回 ErrInvalidImage。
 */
func TestNativeRecognizerInvalidImages(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 宿主执行 Swift 原生 Vision 测试")
	}

	rec, err := NewRecognizer()
	if err != nil {
		t.Fatalf("初始化 macOS 原生 Recognizer 失败: %v", err)
	}

	cases := []struct {
		name string
		data []byte
	}{
		{name: "nil 字节流", data: nil},
		{name: "空切片", data: []byte{}},
		{name: "纯文本垃圾字节", data: []byte("not-a-valid-png-or-jpeg")},
		{name: "截断的 PNG 文件头", data: []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := rec.RecognizeText(context.Background(), tc.data, nil); !errors.Is(err, ErrInvalidImage) {
				t.Fatalf("RecognizeText 期望 ErrInvalidImage，实际为 %v", err)
			}
			if _, err := rec.DetectBarcodes(context.Background(), tc.data); !errors.Is(err, ErrInvalidImage) {
				t.Fatalf("DetectBarcodes 期望 ErrInvalidImage，实际为 %v", err)
			}
		})
	}
}

/**
 * TestNativeRecognizerBlankPNG 验证原生 Vision 对纯白空白 PNG 返回空结果且不报错。
 */
func TestNativeRecognizerBlankPNG(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 宿主执行 Swift 原生 Vision 测试")
	}

	rec, err := NewRecognizer()
	if err != nil {
		t.Fatalf("初始化 macOS 原生 Recognizer 失败: %v", err)
	}

	blankPNG := mustEncodePNG(t, newWhiteCanvas(320, 160))

	res, err := rec.RecognizeText(context.Background(), blankPNG, nil)
	if err != nil {
		t.Fatalf("空白 PNG 调用 RecognizeText 不应失败: %v", err)
	}
	if res.Engine != EngineAppleVision {
		t.Fatalf("原生引擎标识应为 %q，实际为 %q", EngineAppleVision, res.Engine)
	}
	if res.DurationMs < 0 {
		t.Fatalf("DurationMs 不应为负数: %d", res.DurationMs)
	}
	if len(res.Blocks) != 0 || res.FullText != "" {
		t.Fatalf("空白 PNG 应返回空识别结果，实际为 blocks=%d fullText=%q", len(res.Blocks), res.FullText)
	}

	barcodes, err := rec.DetectBarcodes(context.Background(), blankPNG)
	if err != nil {
		t.Fatalf("空白 PNG 调用 DetectBarcodes 不应失败: %v", err)
	}
	if len(barcodes) != 0 {
		t.Fatalf("空白 PNG 不应检测到二维码，实际为 %+v", barcodes)
	}
}

/**
 * TestNativeRecognizerCanceledContext 验证原生 Vision 异步调用正确响应已取消的 Go context。
 */
func TestNativeRecognizerCanceledContext(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 宿主执行 Swift 原生 Vision 测试")
	}

	rec, err := NewRecognizer()
	if err != nil {
		t.Fatalf("初始化 macOS 原生 Recognizer 失败: %v", err)
	}

	blankPNG := mustEncodePNG(t, newWhiteCanvas(160, 80))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := rec.RecognizeText(ctx, blankPNG, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文调用 RecognizeText 期望 context.Canceled，实际为 %v", err)
	}
	if _, err := rec.DetectBarcodes(ctx, blankPNG); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文调用 DetectBarcodes 期望 context.Canceled，实际为 %v", err)
	}
}

/**
 * TestNativeRecognizerTextPNG 生成包含两行高对比度清晰文字的真实 PNG，
 * 验证 Apple Vision 离线识别准确率、左上角原点坐标转换、像素框映射与自上而下阅读顺序。
 */
func TestNativeRecognizerTextPNG(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 宿主执行 Swift 原生 Vision 测试")
	}

	rec, err := NewRecognizer()
	if err != nil {
		t.Fatalf("初始化 macOS 原生 Recognizer 失败: %v", err)
	}

	const imgW, imgH = 840, 360
	canvas := newWhiteCanvas(imgW, imgH)
	// 第一行绘制在上半区（y: 56..112），第二行绘制在下半区（y: 230..286）。
	drawPixelText(canvas, "AMBER 2026", 80, 56, 8)
	drawPixelText(canvas, "CLIPPER OCR", 80, 230, 8)
	pngBytes := mustEncodePNG(t, canvas)

	// 传入空 languages，同时验证默认 ["zh-Hans", "zh-Hant", "en-US"] 离线识别管线正常。
	res, err := rec.RecognizeText(context.Background(), pngBytes, nil)
	if err != nil {
		t.Fatalf("含文字 PNG 调用 RecognizeText 失败: %v", err)
	}
	t.Logf("Vision OCR 结果: engine=%s duration=%dms blocks=%d fullText=%q", res.Engine, res.DurationMs, len(res.Blocks), res.FullText)

	if res.Engine != EngineAppleVision {
		t.Fatalf("Engine 应为 %q，实际为 %q", EngineAppleVision, res.Engine)
	}
	if res.DurationMs < 0 {
		t.Fatalf("DurationMs 不应为负数: %d", res.DurationMs)
	}
	if len(res.Blocks) < 2 {
		t.Fatalf("期望识别出至少 2 个文本块，实际为 %d: %+v", len(res.Blocks), res.Blocks)
	}

	upperFull := strings.ToUpper(res.FullText)
	if !strings.Contains(upperFull, "AMBER") || !strings.Contains(upperFull, "2026") {
		t.Fatalf("FullText 应包含第一行文字 AMBER 2026，实际为 %q", res.FullText)
	}
	if !strings.Contains(upperFull, "CLIPPER") || !strings.Contains(upperFull, "OCR") {
		t.Fatalf("FullText 应包含第二行文字 CLIPPER OCR，实际为 %q", res.FullText)
	}

	// 校验每个文本块的左上角归一化坐标与原图像素坐标一致性。
	for i, blk := range res.Blocks {
		assertValidTopLeftRect(t, "TextBlock", i, blk.Bounds, blk.PixelBounds, imgW, imgH)
		if blk.Confidence <= 0 || blk.Confidence > 1.001 {
			t.Fatalf("文本块[%d] 置信度超出合理范围: %f", i, blk.Confidence)
		}
	}

	// 校验阅读顺序与左上角 Y 轴方向：上半区第一行必须排在下半区第二行之前，且像素纵坐标落在上半区。
	firstIdx := strings.Index(upperFull, "AMBER")
	secondIdx := strings.Index(upperFull, "CLIPPER")
	if firstIdx < 0 || secondIdx < 0 || firstIdx >= secondIdx {
		t.Fatalf("FullText 未按从上到下阅读顺序排列: %q", res.FullText)
	}

	topBlock := res.Blocks[0]
	bottomBlock := res.Blocks[len(res.Blocks)-1]
	if topBlock.Bounds.Y >= bottomBlock.Bounds.Y {
		t.Fatalf("左上角原点转换异常: 首块 y=%f 应小于末块 y=%f", topBlock.Bounds.Y, bottomBlock.Bounds.Y)
	}
	if topBlock.PixelBounds.Y > 160 || bottomBlock.PixelBounds.Y < 180 {
		t.Fatalf("像素纵坐标未正确映射到原图上下半区: topY=%.1f bottomY=%.1f", topBlock.PixelBounds.Y, bottomBlock.PixelBounds.Y)
	}
}

/**
 * TestNativeRecognizerMultiQRCodePNG 生成包含两个真实 Version 1-L 二维码的 PNG，
 * 验证 Apple Vision 离线多二维码解析、码制规范化与左上角定位框坐标转换。
 */
func TestNativeRecognizerMultiQRCodePNG(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 宿主执行 Swift 原生 Vision 测试")
	}

	rec, err := NewRecognizer()
	if err != nil {
		t.Fatalf("初始化 macOS 原生 Recognizer 失败: %v", err)
	}

	const imgW, imgH = 760, 380
	canvas := newWhiteCanvas(imgW, imgH)

	// 在左侧绘制第一个二维码，在右侧偏下绘制第二个二维码，便于验证多码定位与坐标方向。
	leftQR := encodeVersion1QR("AMBER-LEFT")
	rightQR := encodeVersion1QR("AMBER-RIGHT")
	drawQRMatrix(canvas, leftQR, 60, 60, 10)
	drawQRMatrix(canvas, rightQR, 460, 100, 10)

	pngBytes := mustEncodePNG(t, canvas)
	items, err := rec.DetectBarcodes(context.Background(), pngBytes)
	if err != nil {
		t.Fatalf("双二维码 PNG 调用 DetectBarcodes 失败: %v", err)
	}
	t.Logf("Vision 多二维码检测结果: count=%d items=%+v", len(items), items)

	if len(items) != 2 {
		t.Fatalf("期望检测到 2 个二维码，实际检测到 %d 个: %+v", len(items), items)
	}

	for i, item := range items {
		if item.Symbology != "qr" {
			t.Fatalf("码体[%d] Symbology 期望为 qr，实际为 %q", i, item.Symbology)
		}
		assertValidTopLeftRect(t, "BarcodeItem", i, item.Bounds, item.PixelBounds, imgW, imgH)
	}

	if items[0].Payload != "AMBER-LEFT" || items[1].Payload != "AMBER-RIGHT" {
		t.Fatalf("多二维码视觉排序或载荷不匹配: got=[%q, %q]", items[0].Payload, items[1].Payload)
	}
	if items[0].Bounds.X >= items[1].Bounds.X {
		t.Fatalf("左右二维码横坐标顺序异常: leftX=%f rightX=%f", items[0].Bounds.X, items[1].Bounds.X)
	}
	if items[0].PixelBounds.Y >= items[1].PixelBounds.Y {
		t.Fatalf("左上角原点纵坐标异常: 偏上码 Y=%.1f 应小于偏下码 Y=%.1f", items[0].PixelBounds.Y, items[1].PixelBounds.Y)
	}
}

// MARK: - 测试辅助：坐标断言、PNG 渲染与极简 Version 1-L 二维码编码

/**
 * assertValidTopLeftRect 校验左上角原点归一化矩形与像素矩形的范围合法性及比例换算精度。
 */
func assertValidTopLeftRect(t *testing.T, label string, idx int, norm NormalizedRect, px PixelRect, imgW, imgH float64) {
	t.Helper()
	if norm.X < 0 || norm.X > 1 || norm.Y < 0 || norm.Y > 1 || norm.Width <= 0 || norm.Height <= 0 {
		t.Fatalf("%s[%d] 归一化坐标越界: %+v", label, idx, norm)
	}
	if norm.X+norm.Width > 1.0001 || norm.Y+norm.Height > 1.0001 {
		t.Fatalf("%s[%d] 归一化宽高超出 [0,1]: %+v", label, idx, norm)
	}

	const eps = 1e-3
	if math.Abs(px.X-norm.X*imgW) > eps ||
		math.Abs(px.Y-norm.Y*imgH) > eps ||
		math.Abs(px.Width-norm.Width*imgW) > eps ||
		math.Abs(px.Height-norm.Height*imgH) > eps {
		t.Fatalf("%s[%d] 像素坐标与归一化坐标换算不一致: norm=%+v px=%+v", label, idx, norm, px)
	}
}

/**
 * newWhiteCanvas 创建纯白背景的 RGBA 图像画布。
 */
func newWhiteCanvas(width, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, white)
		}
	}
	return img
}

/**
 * mustEncodePNG 将内存图像编码为 PNG 字节流，编码失败时直接终止当前测试。
 */
func mustEncodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

/**
 * testGlyph5x7 提供高对比度 5x7 像素字模，用于在无字体依赖的测试中绘制清晰文本 PNG。
 */
var testGlyph5x7 = map[rune][7]string{
	' ': {".....", ".....", ".....", ".....", ".....", ".....", "....."},
	'0': {".###.", "#...#", "#..##", "#.#.#", "##..#", "#...#", ".###."},
	'2': {".###.", "#...#", "....#", "..##.", ".#...", "#....", "#####"},
	'6': {"..###", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	'A': {"..#..", ".#.#.", "#...#", "#...#", "#####", "#...#", "#...#"},
	'B': {"####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."},
	'C': {".###.", "#...#", "#....", "#....", "#....", "#...#", ".###."},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'I': {".###.", "..#..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'L': {"#....", "#....", "#....", "#....", "#....", "#....", "#####"},
	'M': {"#...#", "##.##", "#.#.#", "#...#", "#...#", "#...#", "#...#"},
	'O': {".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'P': {"####.", "#...#", "#...#", "####.", "#....", "#....", "#...."},
	'R': {"####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"},
}

/**
 * drawPixelText 使用放大后的 5x7 像素字模在画布上绘制清晰黑色文字。
 */
func drawPixelText(img *image.RGBA, text string, startX, startY, scale int) {
	black := color.RGBA{R: 16, G: 16, B: 16, A: 255}
	cursorX := startX
	for _, ch := range text {
		glyph, ok := testGlyph5x7[ch]
		if !ok {
			cursorX += 6 * scale
			continue
		}
		for row, line := range glyph {
			for col, bit := range line {
				if bit != '#' {
					continue
				}
				fillRect(img, cursorX+col*scale, startY+row*scale, scale, scale, black)
			}
		}
		cursorX += 7 * scale
	}
}

/**
 * fillRect 在 RGBA 画布上填充实心矩形区域。
 */
func fillRect(img *image.RGBA, x, y, w, h int, c color.RGBA) {
	bounds := img.Bounds()
	for dy := range h {
		py := y + dy
		if py < bounds.Min.Y || py >= bounds.Max.Y {
			continue
		}
		for dx := range w {
			px := x + dx
			if px < bounds.Min.X || px >= bounds.Max.X {
				continue
			}
			img.SetRGBA(px, py, c)
		}
	}
}

/**
 * drawQRMatrix 将 21x21 二维码布尔矩阵放大绘制到测试画布上（外部留白由画布背景提供）。
 */
func drawQRMatrix(img *image.RGBA, matrix [21][21]bool, startX, startY, moduleSize int) {
	black := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	for r := range 21 {
		for c := range 21 {
			if matrix[r][c] {
				fillRect(img, startX+c*moduleSize, startY+r*moduleSize, moduleSize, moduleSize, black)
			}
		}
	}
}

/**
 * encodeVersion1QR 生成符合 ISO/IEC 18004 标准的 Version 1-L（21x21，掩码 0）字节模式二维码矩阵。
 * 仅用于测试中零依赖构造可被 Apple Vision 真实解码的二维码图像，支持最多 17 字节载荷。
 */
func encodeVersion1QR(payload string) [21][21]bool {
	data := []byte(payload)
	if len(data) > 17 {
		panic("encodeVersion1QR 仅支持不超过 17 字节的测试载荷")
	}

	// 1. 按字节模式（0100）组装 19 字节数据码字。
	var bits []uint8
	appendBits := func(val uint32, count int) {
		for i := count - 1; i >= 0; i-- {
			bits = append(bits, uint8((val>>i)&1))
		}
	}
	appendBits(0b0100, 4)
	appendBits(uint32(len(data)), 8)
	for _, b := range data {
		appendBits(uint32(b), 8)
	}
	// 终止符（最多 4 bit）与字节对齐补零。
	const dataBitsCap = 19 * 8
	for i := 0; i < 4 && len(bits) < dataBitsCap; i++ {
		bits = append(bits, 0)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}
	var codewords [26]byte
	for i := 0; i < len(bits)/8; i++ {
		var b byte
		for j := range 8 {
			b = (b << 1) | bits[i*8+j]
		}
		codewords[i] = b
	}
	padBytes := [2]byte{0xEC, 0x11}
	for i := len(bits) / 8; i < 19; i++ {
		codewords[i] = padBytes[(i-len(bits)/8)%2]
	}

	// 2. 使用 GF(256) 本原多项式 0x11D 计算 7 字节 Reed-Solomon 纠错码字。
	// 生成多项式 (x - a^0)...(x - a^6) 的系数（不含首项 1）。
	gen := [7]byte{127, 122, 154, 164, 11, 68, 117}
	var rem [7]byte
	for i := range 19 {
		factor := codewords[i] ^ rem[0]
		copy(rem[:6], rem[1:])
		rem[6] = 0
		for j := range 7 {
			rem[j] ^= gf256Mul(gen[j], factor)
		}
	}
	copy(codewords[19:], rem[:])

	// 3. 布置功能图形（定位图形、分隔符、定时图形、暗模块与格式保留区）。
	var matrix [21][21]bool
	var reserved [21][21]bool
	setFunc := func(r, c int, dark bool) {
		if r >= 0 && r < 21 && c >= 0 && c < 21 {
			matrix[r][c] = dark
			reserved[r][c] = true
		}
	}
	drawFinder := func(top, left int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				dark := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 &&
					(dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4))
				setFunc(top+dr, left+dc, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, 14)
	drawFinder(14, 0)

	for i := 8; i <= 12; i++ {
		setFunc(6, i, i%2 == 0)
		setFunc(i, 6, i%2 == 0)
	}
	setFunc(13, 8, true) // 固定暗模块 (4*V + 9, 8)

	// 预留格式信息区（稍后写入纠错等级 L + 掩码 0 的 15 bit 格式码）。
	for i := range 9 {
		if i != 6 {
			reserved[8][i] = true
			reserved[i][8] = true
		}
	}
	for i := 13; i < 21; i++ {
		reserved[8][i] = true
		if i >= 14 {
			reserved[i][8] = true
		}
	}

	// 4. 按标准之字形顺序填充数据与纠错位，并应用掩码 0（(r+c)%2 == 0）。
	bitIdx := 0
	upward := true
	for col := 20; col > 0; col -= 2 {
		if col == 6 {
			col--
		}
		for step := range 21 {
			r := step
			if upward {
				r = 20 - step
			}
			for dx := range 2 {
				c := col - dx
				if reserved[r][c] {
					continue
				}
				var dark bool
				if bitIdx < len(codewords)*8 {
					dark = ((codewords[bitIdx/8] >> (7 - (bitIdx % 8))) & 1) == 1
					bitIdx++
				}
				if (r+c)%2 == 0 {
					dark = !dark
				}
				matrix[r][c] = dark
			}
		}
		upward = !upward
	}

	// 5. 写入 Version 1-L + Mask 0 的标准格式信息（BCH 编码并异或 0x5412 后为 0x77C4）。
	const formatBits uint16 = 0x77C4
	formatBit := func(idx int) bool {
		return ((formatBits >> idx) & 1) == 1
	}
	for i := range 6 {
		matrix[8][i] = formatBit(14 - i)
		matrix[20-i][8] = formatBit(14 - i)
	}
	matrix[8][7] = formatBit(8)
	matrix[8][8] = formatBit(7)
	matrix[7][8] = formatBit(6)
	matrix[14][8] = formatBit(8)
	matrix[8][13] = formatBit(7)
	matrix[8][14] = formatBit(6)
	for i := range 6 {
		matrix[5-i][8] = formatBit(5 - i)
		matrix[8][15+i] = formatBit(5 - i)
	}

	return matrix
}

/**
 * gf256Mul 执行 GF(256)（模多项式 0x11D）上的无查表乘法运算。
 */
func gf256Mul(a, b byte) byte {
	var p byte
	for range 8 {
		if (b & 1) != 0 {
			p ^= a
		}
		carry := a & 0x80
		a <<= 1
		if carry != 0 {
			a ^= 0x1D
		}
		b >>= 1
	}
	return p
}
