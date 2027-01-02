package pin

import (
	"context"
	"image/color"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

type stubPinOCRService struct {
	calls  atomic.Int32
	blocks []domain.OCRTextBlock
	err    error
}

func (s *stubPinOCRService) RecognizeImage(_ context.Context, _ []byte, _ []string) (domain.OCRResult, error) {
	s.calls.Add(1)
	if s.err != nil {
		return domain.OCRResult{}, s.err
	}
	return domain.OCRResult{
		FullText: "stub",
		Blocks:   slices.Clone(s.blocks),
		Engine:   "apple_vision",
	}, nil
}

func (s *stubPinOCRService) DetectQRCodes(_ context.Context, _ []byte) ([]domain.QRCodeItem, error) {
	return nil, nil
}

/**
 * TestClickThroughOpacityMemoryGlobalToggleAndRestoreHandle 验证：
 * 1. 进入穿透态自动记忆原不透明度（>0.55 降至 0.45，<=0.55 维持不变），退出还原；
 * 2. SetInputRegion 仅开放左上角 28×28 区域；
 * 3. ToggleAllClickThrough 与 ExitAllClickThrough 批量控制全部活跃贴图；
 * 4. 视图左上角 28×28 微型控制点悬停提示与点击恢复交互（零响应式泄漏）。
 */
func TestClickThroughOpacityMemoryGlobalToggleAndRestoreHandle(t *testing.T) {
	rec := &mockWindowRecorder{}
	mgr := NewManager(Options{WindowFactory: rec.factory})
	defer mgr.CloseAll()

	pngBytes := makeTestPNG(t, 320, 200, color.RGBA{R: 180, G: 120, B: 60, A: 255})
	p1, err := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{Opacity: 0.90})
	if err != nil {
		t.Fatalf("PinImage #1 失败: %v", err)
	}
	p2, err := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{Opacity: 0.40})
	if err != nil {
		t.Fatalf("PinImage #2 失败: %v", err)
	}

	// 全局一键进入穿透态。
	if entered := mgr.ToggleAllClickThrough(); !entered {
		t.Fatalf("首次 ToggleAllClickThrough 应返回 true")
	}

	wins := rec.snapshot()
	wins[0].mu.Lock()
	op1 := wins[0].opacity
	wins[0].mu.Unlock()
	wins[1].mu.Lock()
	op2 := wins[1].opacity
	wins[1].mu.Unlock()
	if math.Abs(op1-ClickThroughDefaultOpacity) > 1e-9 {
		t.Fatalf("高不透明度贴图进入穿透应降至 0.45，实际 %.2f", op1)
	}
	if math.Abs(op2-0.40) > 1e-9 {
		t.Fatalf("原本 <= 0.55 的贴图进入穿透应保持 0.40，实际 %.2f", op2)
	}
	wantRegion := []mygo.Rectangle{{X: 0, Y: 0, Width: 28, Height: 28}}
	if !slices.Equal(wins[0].InputRegion(), wantRegion) || !slices.Equal(wins[1].InputRegion(), wantRegion) {
		t.Fatalf("全部穿透贴图均应限定左上角 28×28 输入区")
	}

	// ExitAllClickThrough 一键解除全部穿透并返回恢复数量。
	if restored := mgr.ExitAllClickThrough(); restored != 2 {
		t.Fatalf("ExitAllClickThrough 期望恢复 2 张贴图，实际 %d", restored)
	}
	wins[0].mu.Lock()
	op1Restored := wins[0].opacity
	wins[0].mu.Unlock()
	if math.Abs(op1Restored-0.90) > 1e-9 || wins[0].InputRegion() != nil {
		t.Fatalf("退出穿透后应还原 0.90 不透明度并清空输入区: op=%.2f region=%+v", op1Restored, wins[0].InputRegion())
	}

	// 再次 ToggleClickThrough 单张切换，验证 ToggleAllClickThrough 在混合态下优先全部退出。
	if active, err := mgr.ToggleClickThrough(context.Background(), p1.PinID); err != nil || !active {
		t.Fatalf("ToggleClickThrough(%s) 失败: active=%v err=%v", p1.PinID, active, err)
	}
	if mgr.ToggleAllClickThrough() {
		t.Fatalf("存在任意穿透贴图时 ToggleAllClickThrough 应统一退出并返回 false")
	}
	_ = p2

	// 使用 ui.NewTester 验证左上角 28×28 恢复控制点悬停提示与点击退出穿透。
	bmp, _ := ui.DecodeBitmap(pngBytes)
	state := NewPinViewState(PinViewInit{
		PinID:        "pin-ct-view",
		ContentType:  domain.ContentTypeImage,
		Bitmap:       bmp,
		ClickThrough: true,
		Theme:        theme.WarmJadeAmber,
	})
	var toggled int
	tt := ui.NewTester(PinView(state, PinViewActions{
		OnToggleClickThrough: func() {
			toggled++
			state.ClickThrough.Set(!state.ClickThrough.Peek())
		},
	}), 320, 200)
	defer tt.Close()

	tt.MoveTo(ui.Point{X: 12, Y: 12})
	if !tt.HasText("点击恢复交互") {
		t.Fatalf("悬停左上角 28×28 控制点时应浮现「点击恢复交互」提示")
	}
	if err := tt.Click("关闭鼠标穿透"); err != nil {
		t.Fatalf("点击左上角微型恢复控制点失败: %v", err)
	}
	if toggled != 1 || state.ClickThrough.Peek() {
		t.Fatalf("点击恢复控制点后应退出穿透态: toggled=%d clickThrough=%v", toggled, state.ClickThrough.Peek())
	}

	// 在正常态按窗口内 P 键应触发 OnToggleClickThrough 进入鼠标穿透对照模式。
	tt.Key(0, ui.KeyP)
	if toggled != 2 || !state.ClickThrough.Peek() {
		t.Fatalf("按 P 键应切换进入鼠标穿透对照模式: toggled=%d clickThrough=%v", toggled, state.ClickThrough.Peek())
	}
	assertNoReactiveLeaks(t, tt)
}

/**
 * TestPinOCROverlayCacheInvalidationAndSelection 验证：
 * 1. Contain 布局坐标换算、点选/框选命中与阅读顺序文本拼接；
 * 2. Manager.TriggerPinOCR 按内容哈希缓存命中与 UpdatePinImage 刷新后缓存立即失效；
 * 3. PinView 隐形 OCR 划词层点击、拖框多选、⌘C 复制与 Esc 优先退出划词态（零响应式泄漏）。
 */
func TestPinOCROverlayCacheInvalidationAndSelection(t *testing.T) {
	// 1. 纯几何换算与阅读顺序拼接校验。
	imgRect := ComputeContainImageRect(400, 300, 400, 200)
	if math.Abs(imgRect.X-0) > 1e-6 || math.Abs(imgRect.Y-50) > 1e-6 ||
		math.Abs(imgRect.Width-400) > 1e-6 || math.Abs(imgRect.Height-200) > 1e-6 {
		t.Fatalf("Contain 居中矩形计算异常: %+v", imgRect)
	}
	blocks := []domain.OCRTextBlock{
		{Text: "Hello", Bounds: domain.Rect{X: 0.10, Y: 0.10, Width: 0.30, Height: 0.15}},
		{Text: "Amber", Bounds: domain.Rect{X: 0.50, Y: 0.10, Width: 0.30, Height: 0.15}},
		{Text: "第二行代码", Bounds: domain.Rect{X: 0.10, Y: 0.50, Width: 0.50, Height: 0.15}},
	}
	r0 := OCRBlockToDisplayRect(blocks[0], imgRect, 400, 200)
	if math.Abs(r0.X-40) > 1e-6 || math.Abs(r0.Y-70) > 1e-6 || math.Abs(r0.Width-120) > 1e-6 {
		t.Fatalf("OCR 归一化坐标换算异常: %+v", r0)
	}
	if hit := HitTestOCRBlockAtPoint(blocks, imgRect, 400, 200, 60, 80); hit != 0 {
		t.Fatalf("点选 (60,80) 应命中第 0 块，实际 %d", hit)
	}
	hits := HitTestOCRBlocksInRect(blocks, imgRect, 400, 200, domain.Rect{X: 30, Y: 60, Width: 300, Height: 140})
	if !slices.Equal(hits, []int{0, 1, 2}) {
		t.Fatalf("框选应命中全部 3 块，实际 %v", hits)
	}
	joined := JoinSelectedOCRText(blocks, []int{2, 1, 0})
	if joined != "Hello Amber\n第二行代码" {
		t.Fatalf("阅读顺序文本拼接异常: got=%q", joined)
	}

	// 2. Manager OCR 缓存与 UpdatePinImage 失效校验。
	ocrStub := &stubPinOCRService{blocks: blocks}
	rec := &mockWindowRecorder{}
	var copiedMu sync.Mutex
	var copiedTexts []string
	mgr := NewManager(Options{
		WindowFactory: rec.factory,
		OCRService:    ocrStub,
		OnCopyText: func(_ domain.PinWindowInfo, text string) {
			copiedMu.Lock()
			copiedTexts = append(copiedTexts, text)
			copiedMu.Unlock()
		},
	})
	defer mgr.CloseAll()

	png1 := makeTestPNG(t, 400, 200, color.RGBA{R: 250, G: 245, B: 235, A: 255})
	info, err := mgr.PinImage(context.Background(), png1, domain.PinWindowOptions{})
	if err != nil {
		t.Fatalf("PinImage 失败: %v", err)
	}
	got1, err := mgr.TriggerPinOCR(context.Background(), info.PinID)
	if err != nil || len(got1) != 3 || ocrStub.calls.Load() != 1 {
		t.Fatalf("首次 TriggerPinOCR 异常: len=%d calls=%d err=%v", len(got1), ocrStub.calls.Load(), err)
	}
	// 第二次同图命中哈希缓存，不应重复调用 OCRService。
	got2, err := mgr.TriggerPinOCR(context.Background(), info.PinID)
	if err != nil || len(got2) != 3 || ocrStub.calls.Load() != 1 {
		t.Fatalf("同图二次 TriggerPinOCR 应命中内存缓存: len=%d calls=%d err=%v", len(got2), ocrStub.calls.Load(), err)
	}

	// 二次标注更新图片后，旧 OCR 缓存必须失效，再次 TriggerPinOCR 应重新调用 OCRService。
	png2 := makeTestPNG(t, 400, 200, color.RGBA{R: 230, G: 240, B: 250, A: 255})
	if err := mgr.UpdatePinImage(context.Background(), info.PinID, png2); err != nil {
		t.Fatalf("UpdatePinImage 失败: %v", err)
	}
	mgr.mu.Lock()
	vs := mgr.pins[info.PinID].viewState
	mgr.mu.Unlock()
	if vs.OCRSelectMode.Peek() || len(vs.OCRBlocks.Peek()) != 0 {
		t.Fatalf("UpdatePinImage 后应清空旧 OCR 块并退出划词态")
	}
	if _, err := mgr.TriggerPinOCR(context.Background(), info.PinID); err != nil || ocrStub.calls.Load() != 2 {
		t.Fatalf("更新图片后再次 TriggerPinOCR 应重新识别: calls=%d err=%v", ocrStub.calls.Load(), err)
	}

	// 3. PinView 隐形 OCR 划词层 ui.NewTester 交互验证。
	bmp, _ := ui.DecodeBitmap(png1)
	viewState := NewPinViewState(PinViewInit{
		PinID:       "pin-ocr-ui",
		ContentType: domain.ContentTypeImage,
		Bitmap:      bmp,
		Theme:       theme.WarmJadeAmber,
	})
	var viewCopied []string
	var closedCount int
	tt := ui.NewTester(PinView(viewState, PinViewActions{
		ZoomHintDuration: 300 * time.Millisecond,
		OnToggleOCR: func() {
			viewState.OCRBlocks.Set(blocks)
			viewState.OCRSelectMode.Set(true)
		},
		OnCopyText: func(text string) {
			viewCopied = append(viewCopied, text)
		},
		OnClose: func() {
			closedCount++
		},
	}), 400, 200)
	defer tt.Close()

	// 按 O 键激活按需划词层。
	tt.Key(0, ui.KeyO)
	if !viewState.OCRSelectMode.Peek() {
		t.Fatalf("按 O 键应进入图片 OCR 划词态")
	}

	// 拖框多选第 0 与第 1 块，按 ⌘C 复制选中文字。
	tt.Drag(ui.Point{X: 30, Y: 15}, ui.Point{X: 330, Y: 55})
	if len(viewState.OCRSelectedIndices.Peek()) < 2 {
		t.Fatalf("拖拽拉框应选中第一行两块文字，实际选中下标: %v", viewState.OCRSelectedIndices.Peek())
	}
	tt.Key(ui.Super, ui.KeyC)
	if len(viewCopied) != 1 || viewCopied[0] != "Hello Amber" {
		t.Fatalf("⌘C 应复制划选文本 Hello Amber，实际: %v", viewCopied)
	}

	// 在划词态按 Esc 应优先退出划词层，不直接关闭贴图；再按 Esc 才关闭贴图。
	tt.Key(0, ui.KeyEscape)
	if viewState.OCRSelectMode.Peek() || closedCount != 0 {
		t.Fatalf("划词态按 Esc 应先退出划词而不关闭贴图: ocrMode=%v closed=%d", viewState.OCRSelectMode.Peek(), closedCount)
	}
	tt.Key(0, ui.KeyEscape)
	if closedCount != 1 {
		t.Fatalf("退出划词后再按 Esc 应关闭贴图，实际 closed=%d", closedCount)
	}
	assertNoReactiveLeaks(t, tt)
}

/**
 * TestStickyNotesCodeColorAndTextDeepening 验证代码、色值与模板桌面便利贴的深化渲染、
 * 单行/多格式一键复制与零响应式泄漏断言。
 */
func TestStickyNotesCodeColorAndTextDeepening(t *testing.T) {
	var copied []string
	onCopyText := func(text string) {
		copied = append(copied, text)
	}

	// 1. 色值便利贴：主色块、5 级色阶与 HEX/RGB/HSL/OKLCH 点击复制。
	colorState := NewPinViewState(PinViewInit{
		PinID:       "pin-color-deep",
		ContentType: domain.ContentTypeColor,
		Title:       "#C98A2C",
		ContentText: "#C98A2C",
		SourceApp:   "Figma",
		Theme:       theme.WarmJadeAmber,
	})
	ttColor := ui.NewTester(PinView(colorState, PinViewActions{
		OnCopyText: onCopyText,
	}), 280, 180)
	defer ttColor.Close()

	if !ttColor.HasText("HEX") || !ttColor.HasText("RGB") || !ttColor.HasText("HSL") || !ttColor.HasText("OKLCH") {
		t.Fatalf("色值便利贴应渲染 HEX/RGB/HSL/OKLCH 四格式按钮")
	}
	if err := ttColor.Click("复制 OKLCH"); err != nil {
		t.Fatalf("点击「复制 OKLCH」失败: %v", err)
	}
	if err := ttColor.Click("色阶 500"); err != nil {
		t.Fatalf("点击 5 级色阶 500 失败: %v", err)
	}
	if len(copied) != 2 || !strings.HasPrefix(copied[0], "oklch(") || !strings.HasPrefix(copied[1], "#") {
		t.Fatalf("色值格式或色阶复制结果异常: %v", copied)
	}
	assertNoReactiveLeaks(t, ttColor)

	// 2. 代码便利贴：接入 internal/syntax 词法高亮并支持逐行点击复制与 ⌘C 全文复制。
	copied = nil
	codeState := NewPinViewState(PinViewInit{
		PinID:       "pin-code-deep",
		ContentType: domain.ContentTypeCode,
		Title:       "handler.go",
		ContentText: "func handle(id int) bool {\n\treturn id > 0\n}",
		SourceApp:   "VS Code",
		Theme:       theme.SmokedAmber,
	})
	ttCode := ui.NewTester(PinView(codeState, PinViewActions{
		OnCopyText: onCopyText,
	}), 360, 220)
	defer ttCode.Close()

	if err := ttCode.Click("复制代码第 2 行"); err != nil {
		t.Fatalf("点击代码便利贴第 2 行失败: %v", err)
	}
	ttCode.Key(ui.Super, ui.KeyC)
	if len(copied) != 2 || strings.TrimSpace(copied[0]) != "return id > 0" || !strings.Contains(copied[1], "func handle") {
		t.Fatalf("代码便利贴单行或全文复制异常: %v", copied)
	}
	assertNoReactiveLeaks(t, ttCode)

	// 3. 动态模板便利贴：高亮占位符并支持单行点击摘取。
	copied = nil
	tplState := NewPinViewState(PinViewInit{
		PinID:       "pin-tpl-deep",
		ContentType: domain.ContentTypeTemplate,
		Title:       "周报模板",
		ContentText: "日期：{{date}}\n负责人：{{input:姓名|Robin}}",
		Theme:       theme.IceMistIndigo,
	})
	ttTpl := ui.NewTester(PinView(tplState, PinViewActions{
		OnCopyText: onCopyText,
	}), 360, 220)
	defer ttTpl.Close()

	if err := ttTpl.Click("复制正文第 1 行"); err != nil {
		t.Fatalf("点击模板便利贴首行失败: %v", err)
	}
	if len(copied) != 1 || copied[0] != "日期：{{date}}" {
		t.Fatalf("模板便利贴首行复制异常: %v", copied)
	}
	assertNoReactiveLeaks(t, ttTpl)
}
