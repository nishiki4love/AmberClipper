package capture

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * testEnv 封装带真实 SQLite 仓储、媒体落盘、FakeCapturer、FakeBridge 与低功耗 Monitor 的测试夹具。
 */
type testEnv struct {
	t        *testing.T
	store    *storage.Store
	settings *settings.Service
	capturer *maccapture.FakeCapturer
	bridge   *macbridge.FakeBridge
	monitor  *clip.Monitor
	mediaFn  clip.MediaSaver
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.Open(dir)
	if err != nil {
		t.Fatalf("open test store failed: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})

	settingsSvc := settings.NewService(store.Settings())
	if _, err := settingsSvc.Load(context.Background()); err != nil {
		t.Fatalf("load settings failed: %v", err)
	}

	capturer := maccapture.NewFakeCapturer()
	capturer.SetScreenRecordingPermission(true)
	bridge := macbridge.NewFakeBridge()

	mediaFn := func(_ context.Context, pngData []byte, _ string) (clip.SavedMedia, error) {
		saved, err := store.Media().SaveImage(pngData)
		if err != nil {
			return clip.SavedMedia{}, err
		}
		return clip.SavedMedia{
			OriginalPath: saved.OriginalPath,
			ThumbPath:    saved.ThumbPath,
			Width:        saved.Width,
			Height:       saved.Height,
			ByteSize:     saved.ByteSize,
		}, nil
	}

	mon := clip.NewMonitor(clip.MonitorOptions{
		Bridge:     bridge,
		Repo:       store.Clips(),
		Settings:   settingsSvc,
		MediaSaver: mediaFn,
	})

	return &testEnv{
		t:        t,
		store:    store,
		settings: settingsSvc,
		capturer: capturer,
		bridge:   bridge,
		monitor:  mon,
		mediaFn:  mediaFn,
	}
}

func makeUniformNRGBA(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func makeCheckerboardNRGBA(w, h, cell int, a, b color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if ((x/cell)+(y/cell))%2 == 0 {
				img.SetNRGBA(x, y, a)
			} else {
				img.SetNRGBA(x, y, b)
			}
		}
	}
	return img
}

func hasPixelCloseTo(img *image.NRGBA, rect image.Rectangle, target color.NRGBA, tol int) bool {
	b := rect.Intersect(img.Bounds())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := img.NRGBAAt(x, y)
			if absInt(int(p.R)-int(target.R)) <= tol &&
				absInt(int(p.G)-int(target.G)) <= tol &&
				absInt(int(p.B)-int(target.B)) <= tol &&
				p.A >= 120 {
				return true
			}
		}
	}
	return false
}

func regionStdDevLuma(img *image.NRGBA, rect image.Rectangle) float64 {
	b := rect.Intersect(img.Bounds())
	var sum, sumSq float64
	var n int
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := img.NRGBAAt(x, y)
			luma := 0.299*float64(p.R) + 0.587*float64(p.G) + 0.114*float64(p.B)
			sum += luma
			sumSq += luma * luma
			n++
		}
	}
	if n == 0 {
		return 0
	}
	mean := sum / float64(n)
	variance := sumSq/float64(n) - mean*mean
	if variance < 0 {
		variance = 0
	}
	return math.Sqrt(variance)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

/**
 * TestCoordinatesSelectionWindowAndToolbar 覆盖：
 * Retina 2x / 普通 1x / 负坐标副屏的坐标换算、8 向微调与 1px 键盘微调、窗口 Z-Order 吸附与工具栏靠边翻转。
 */
func TestCoordinatesSelectionWindowAndToolbar(t *testing.T) {
	retinaDisplay := maccapture.DisplayInfo{
		DisplayID:     "1",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 1440, Height: 900},
		PixelWidth:    2880,
		PixelHeight:   1800,
		ScaleFactor:   2.0,
		IsPrimary:     true,
	}
	ext1xDisplay := maccapture.DisplayInfo{
		DisplayID:     "2",
		LogicalBounds: maccapture.ScreenRect{X: 1440, Y: 0, Width: 1920, Height: 1080},
		PixelWidth:    1920,
		PixelHeight:   1080,
		ScaleFactor:   1.0,
	}
	negPortraitDisplay := maccapture.DisplayInfo{
		DisplayID:     "3",
		LogicalBounds: maccapture.ScreenRect{X: -1080, Y: -200, Width: 1080, Height: 1920},
		PixelWidth:    2160,
		PixelHeight:   3840,
		ScaleFactor:   2.0,
	}

	// 1. 多屏逻辑坐标与物理像素坐标精准互转
	cropRetina := LogicalRectToPixelCrop(retinaDisplay, domain.Rect{X: 100, Y: 50, Width: 200, Height: 120})
	if cropRetina != image.Rect(200, 100, 600, 340) {
		t.Fatalf("unexpected retina crop: got %v", cropRetina)
	}
	ptRetina := LogicalPointToPixel(retinaDisplay, 100.5, 50.5)
	if ptRetina != image.Pt(201, 101) {
		t.Fatalf("unexpected retina point: got %v", ptRetina)
	}

	crop1x := LogicalRectToPixelCrop(ext1xDisplay, domain.Rect{X: 1540, Y: 100, Width: 300, Height: 200})
	if crop1x != image.Rect(100, 100, 400, 300) {
		t.Fatalf("unexpected 1x crop: got %v", crop1x)
	}

	cropNeg := LogicalRectToPixelCrop(negPortraitDisplay, domain.Rect{X: -980, Y: -100, Width: 200, Height: 400})
	if cropNeg != image.Rect(200, 200, 600, 1000) {
		t.Fatalf("unexpected negative portrait crop: got %v", cropNeg)
	}
	ptNeg := LogicalPointToPixel(negPortraitDisplay, -980, -100)
	if ptNeg != image.Pt(200, 200) {
		t.Fatalf("unexpected negative portrait point: got %v", ptNeg)
	}
	lx, ly := PixelPointToLogical(negPortraitDisplay, 200, 200)
	if lx != -980 || ly != -100 {
		t.Fatalf("unexpected reverse logical point: got (%v, %v)", lx, ly)
	}

	// 2. 窗口 Z-Order 升序吸附并裁剪至显示器边界
	windows := []maccapture.WindowInfo{
		{
			WindowID:  20,
			OwnerName: "BackApp",
			Bounds:    maccapture.ScreenRect{X: 50, Y: 50, Width: 500, Height: 400},
			ZOrder:    2,
		},
		{
			WindowID:  10,
			OwnerName: "FrontApp",
			Bounds:    maccapture.ScreenRect{X: -40, Y: 100, Width: 340, Height: 200},
			ZOrder:    0,
		},
	}
	hit, ok := HitTestWindow(windows, retinaDisplay.LogicalBounds, 150, 150)
	if !ok || hit.WindowID != 10 {
		t.Fatalf("expected FrontApp (ZOrder 0) hit, got ok=%v win=%+v", ok, hit)
	}
	if hit.Bounds.X != 0 || hit.Bounds.Width != 300 {
		t.Fatalf("expected window clipped to display left edge [0..300], got %+v", hit.Bounds)
	}
	hitBack, ok := HitTestWindow(windows, retinaDisplay.LogicalBounds, 400, 350)
	if !ok || hitBack.WindowID != 20 {
		t.Fatalf("expected BackApp hit outside FrontApp, got ok=%v win=%+v", ok, hitBack)
	}

	// 3. 8 向选区微调与 1px 键盘逐像素微调
	bounds := domain.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
	sel := domain.Rect{X: 100, Y: 100, Width: 200, Height: 150}

	rNW := ResizeSelection(sel, bounds, HandleTopLeft, -20, -10)
	if rNW != (domain.Rect{X: 80, Y: 90, Width: 220, Height: 160}) {
		t.Fatalf("HandleTopLeft mismatch: %+v", rNW)
	}
	rSE := ResizeSelection(sel, bounds, HandleBottomRight, 30, 40)
	if rSE != (domain.Rect{X: 100, Y: 100, Width: 230, Height: 190}) {
		t.Fatalf("HandleBottomRight mismatch: %+v", rSE)
	}
	rClampMin := ResizeSelection(sel, bounds, HandleRight, -500, 0)
	if rClampMin.Width != MinSelectionSize {
		t.Fatalf("expected clamped min width %v, got %v", MinSelectionSize, rClampMin.Width)
	}

	nudged1 := NudgeSelection(sel, bounds, 1, -1)
	if nudged1 != (domain.Rect{X: 101, Y: 99, Width: 200, Height: 150}) {
		t.Fatalf("1px logical nudge mismatch: %+v", nudged1)
	}
	nudgedPhys := NudgeSelectionPhysical(sel, bounds, 2.0, 1, -1)
	if nudgedPhys != (domain.Rect{X: 100.5, Y: 99.5, Width: 200, Height: 150}) {
		t.Fatalf("1px physical Retina nudge mismatch: %+v", nudgedPhys)
	}
	nudgedEdge := NudgeSelection(sel, bounds, -999, 999)
	if nudgedEdge.X != 0 || nudgedEdge.Y != 750 {
		t.Fatalf("expected nudge clamped inside screen, got %+v", nudgedEdge)
	}

	// 4. 悬浮标注工具栏靠边自动避让（默认下方 -> 下越界翻上方 -> 上下均越界退守内部底缘 -> 水平钳制）
	barW, barH, gap := 320.0, 42.0, 10.0

	tbBelow := ComputeToolbarRect(bounds, domain.Rect{X: 400, Y: 200, Width: 300, Height: 200}, barW, barH, gap)
	if tbBelow.Y != 410 {
		t.Fatalf("expected toolbar below selection at Y=410, got %+v", tbBelow)
	}

	tbAbove := ComputeToolbarRect(bounds, domain.Rect{X: 400, Y: 720, Width: 300, Height: 160}, barW, barH, gap)
	if tbAbove.Y != 720-gap-barH {
		t.Fatalf("expected toolbar flipped above selection at Y=%v, got %+v", 720-gap-barH, tbAbove)
	}

	tbInside := ComputeToolbarRect(bounds, bounds, barW, barH, gap)
	if tbInside.Y != 900-gap-barH {
		t.Fatalf("expected fullscreen toolbar inside bottom edge Y=%v, got %+v", 900-gap-barH, tbInside)
	}

	tbLeftClamp := ComputeToolbarRect(bounds, domain.Rect{X: 0, Y: 200, Width: 80, Height: 100}, barW, barH, gap)
	if tbLeftClamp.X != 0 {
		t.Fatalf("expected toolbar horizontally clamped to left=0, got %+v", tbLeftClamp)
	}
	tbRightClamp := ComputeToolbarRect(bounds, domain.Rect{X: 1380, Y: 200, Width: 60, Height: 100}, barW, barH, gap)
	if tbRightClamp.X != 1440-barW {
		t.Fatalf("expected toolbar horizontally clamped to right=%v, got %+v", 1440-barW, tbRightClamp)
	}
}

/**
 * TestAnnotationEngineUndoRedoAndStepRollback 覆盖：
 * 9 种工具单键映射、椭圆 Shift 正圆约束、矢量对象选中/移动/调整大小/改属性/删除、
 * 多步撤销/重做以及撤销或删除最新序号标注时 NextStepNumber 同步回退。
 */
func TestAnnotationEngineUndoRedoAndStepRollback(t *testing.T) {
	// 1. 9 种默认单键映射核对
	expectedOrder := []ToolType{
		ToolRect, ToolEllipse, ToolArrow, ToolBrush, ToolMosaic,
		ToolText, ToolHighlight, ToolStep, ToolEyedropper,
	}
	if !slices.Equal(AllDrawingTools(), expectedOrder) {
		t.Fatalf("unexpected drawing tool list: %v", AllDrawingTools())
	}
	for i, tool := range expectedOrder {
		key := string(rune('1' + i))
		got, ok := ToolForShortcutKey(key)
		if !ok || got != tool || tool.ShortcutKey() != key {
			t.Fatalf("shortcut mapping mismatch for key %s: got=%s ok=%v", key, got, ok)
		}
	}

	// 2. 椭圆 Shift 锁定正圆（四象限验证）
	sqBR := ConstrainSquareRect(100, 100, 180, 130)
	if sqBR != (domain.Rect{X: 100, Y: 100, Width: 80, Height: 80}) {
		t.Fatalf("ConstrainSquareRect bottom-right mismatch: %+v", sqBR)
	}
	sqTL := ConstrainSquareRect(100, 100, 60, 20)
	if sqTL != (domain.Rect{X: 20, Y: 20, Width: 80, Height: 80}) {
		t.Fatalf("ConstrainSquareRect top-left mismatch: %+v", sqTL)
	}

	// 3. 矢量对象完整生命周期（增、命中、选、移、调大小、改属性、删）
	canvas := NewAnnotationCanvas()
	rectAnn := canvas.AddAnnotation(Annotation{
		Type:         ToolRect,
		Bounds:       domain.Rect{X: 20, Y: 20, Width: 100, Height: 60},
		Color:        "#D97706",
		StrokeWidth:  4,
		CornerRadius: 8,
		Filled:       false,
	})
	if hit, ok := canvas.HitTestAnnotation(20, 40); !ok || hit.ID != rectAnn.ID {
		t.Fatalf("expected hit on hollow rect edge, got ok=%v hit=%+v", ok, hit)
	}
	if _, ok := canvas.HitTestAnnotation(70, 50); ok {
		t.Fatalf("expected center of hollow rect not to hit")
	}

	moved, ok := canvas.MoveAnnotation(rectAnn.ID, 15, 25)
	if !ok || moved.Bounds.X != 35 || moved.Bounds.Y != 45 {
		t.Fatalf("MoveAnnotation failed: ok=%v bounds=%+v", ok, moved.Bounds)
	}

	resized, ok := canvas.ResizeAnnotation(rectAnn.ID, HandleBottomRight, 40, 20, domain.Rect{X: 0, Y: 0, Width: 500, Height: 500})
	if !ok || resized.Bounds.Width != 140 || resized.Bounds.Height != 80 {
		t.Fatalf("ResizeAnnotation failed: ok=%v bounds=%+v", ok, resized.Bounds)
	}

	updated, ok := canvas.UpdateAnnotation(rectAnn.ID, func(a *Annotation) {
		a.Color = "#EF4444"
		a.Filled = true
	})
	if !ok || updated.Color != "#EF4444" || !updated.Filled {
		t.Fatalf("UpdateAnnotation failed: ok=%v ann=%+v", ok, updated)
	}
	if _, ok := canvas.SelectAnnotation(rectAnn.ID); !ok || canvas.SelectedID() != rectAnn.ID {
		t.Fatalf("SelectAnnotation failed")
	}

	// 4. 自动递增序号标注 + 撤销回退 + 删除最新序号回退 + 重做恢复
	s1 := canvas.AddAnnotation(Annotation{Type: ToolStep, Bounds: domain.Rect{X: 10, Y: 10, Width: 28, Height: 28}})
	s2 := canvas.AddAnnotation(Annotation{Type: ToolStep, Bounds: domain.Rect{X: 60, Y: 10, Width: 28, Height: 28}})
	s3 := canvas.AddAnnotation(Annotation{Type: ToolStep, Bounds: domain.Rect{X: 110, Y: 10, Width: 28, Height: 28}})
	if s1.StepNumber != 1 || s2.StepNumber != 2 || s3.StepNumber != 3 || canvas.NextStepNumber() != 4 {
		t.Fatalf("unexpected step sequence: %d,%d,%d next=%d", s1.StepNumber, s2.StepNumber, s3.StepNumber, canvas.NextStepNumber())
	}

	// 撤销第 3 步 -> NextStepNumber 必须同步回退为 3
	if !canvas.Undo() || canvas.NextStepNumber() != 3 {
		t.Fatalf("expected Undo to roll back NextStepNumber to 3, got %d", canvas.NextStepNumber())
	}
	// 重做恢复第 3 步 -> NextStepNumber 恢复为 4
	if !canvas.Redo() || canvas.NextStepNumber() != 4 {
		t.Fatalf("expected Redo to restore NextStepNumber to 4, got %d", canvas.NextStepNumber())
	}

	// 删除最新序号 s3 -> NextStepNumber 同步回退为 3
	if !canvas.DeleteAnnotation(s3.ID) || canvas.NextStepNumber() != 3 {
		t.Fatalf("expected DeleteAnnotation(s3) to roll back NextStepNumber to 3, got %d", canvas.NextStepNumber())
	}
	s3Again := canvas.AddAnnotation(Annotation{Type: ToolStep, Bounds: domain.Rect{X: 150, Y: 10, Width: 28, Height: 28}})
	if s3Again.StepNumber != 3 || canvas.NextStepNumber() != 4 {
		t.Fatalf("expected newly added step after rollback to reuse 3, got %d next=%d", s3Again.StepNumber, canvas.NextStepNumber())
	}

	// 连续 Undo 撤销新增与删除操作，状态精确恢复
	if !canvas.Undo() || canvas.NextStepNumber() != 3 {
		t.Fatalf("undo add s3Again failed: next=%d", canvas.NextStepNumber())
	}
	if !canvas.Undo() || canvas.NextStepNumber() != 4 {
		t.Fatalf("undo delete s3 failed: next=%d", canvas.NextStepNumber())
	}
}

/**
 * TestOfflineCompositeRendererPixels 覆盖离线合成像素断言：
 * 验证矩形、椭圆、箭头、画笔、高亮、序号、文字均真实写入预期颜色像素；
 * 验证马赛克与高斯模糊真正平滑/脱敏改变原图高频棋盘格像素；
 * 验证 PNG 与 JPG 编码输出合法图像。
 */
func TestOfflineCompositeRendererPixels(t *testing.T) {
	// 1. 矢量图形与文字离线渲染像素验证
	base := makeUniformNRGBA(400, 300, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	anns := []Annotation{
		{
			ID:           "rect-1",
			Type:         ToolRect,
			Bounds:       domain.Rect{X: 10, Y: 10, Width: 60, Height: 40},
			Color:        "#FF0000",
			StrokeWidth:  4,
			CornerRadius: 4,
			Filled:       true,
		},
		{
			ID:          "ellipse-1",
			Type:        ToolEllipse,
			Bounds:      domain.Rect{X: 90, Y: 10, Width: 60, Height: 60},
			Color:       "#00AA00",
			StrokeWidth: 4,
			Filled:      true,
		},
		{
			ID:          "arrow-1",
			Type:        ToolArrow,
			Start:       Point{X: 170, Y: 40},
			End:         Point{X: 250, Y: 40},
			Color:       "#0000FF",
			StrokeWidth: 5,
		},
		{
			ID:          "brush-1",
			Type:        ToolBrush,
			Points:      []Point{{X: 20, Y: 100}, {X: 60, Y: 120}, {X: 100, Y: 100}},
			Color:       "#800080",
			StrokeWidth: 6,
		},
		{
			ID:      "highlight-1",
			Type:    ToolHighlight,
			Bounds:  domain.Rect{X: 130, Y: 90, Width: 80, Height: 30},
			Color:   "#F59E0B",
			Opacity: 0.5,
		},
		{
			ID:         "step-1",
			Type:       ToolStep,
			Bounds:     domain.Rect{X: 240, Y: 90, Width: 32, Height: 32},
			Color:      "#1D4ED8",
			StepNumber: 1,
			StepStyle:  StepStyleFilled,
			StepRadius: 16,
		},
		{
			ID:             "text-1",
			Type:           ToolText,
			Bounds:         domain.Rect{X: 20, Y: 160, Width: 180, Height: 40},
			Text:           "HELLO\nAMBER",
			FontSize:       16,
			Color:          "#DC2626",
			TextBackground: true,
		},
	}

	out, err := CompositeImage(base, image.Rect(0, 0, 400, 300), anns, 1.0, nil)
	if err != nil {
		t.Fatalf("CompositeImage failed: %v", err)
	}

	// 验证原图未被原地污染
	if origPx := base.NRGBAAt(30, 30); origPx != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("base image was mutated unexpectedly: %+v", origPx)
	}

	// 矩形中心红色
	if !hasPixelCloseTo(out, image.Rect(25, 20, 55, 40), color.NRGBA{R: 255, G: 0, B: 0, A: 255}, 5) {
		t.Fatalf("rect pixels not rendered with expected red color")
	}
	// 椭圆中心绿色
	if !hasPixelCloseTo(out, image.Rect(110, 30, 130, 50), color.NRGBA{R: 0, G: 170, B: 0, A: 255}, 5) {
		t.Fatalf("ellipse pixels not rendered with expected green color")
	}
	// 箭头杆身与箭头头部蓝色
	if !hasPixelCloseTo(out, image.Rect(190, 35, 248, 45), color.NRGBA{R: 0, G: 0, B: 255, A: 255}, 5) {
		t.Fatalf("arrow pixels not rendered with expected blue color")
	}
	// 画笔轨迹紫色
	if !hasPixelCloseTo(out, image.Rect(40, 100, 80, 125), color.NRGBA{R: 128, G: 0, B: 128, A: 255}, 10) {
		t.Fatalf("brush stroke pixels not rendered with expected purple color")
	}
	// 半透明高亮在白底上混合结果约 (250, 206, 133)
	hlPx := out.NRGBAAt(170, 105)
	if hlPx.R < 230 || hlPx.G < 190 || hlPx.G > 225 || hlPx.B > 160 {
		t.Fatalf("highlight semi-transparent blend mismatch: got %+v", hlPx)
	}
	// 序号圆形徽章蓝底与内部白色数字像素
	if !hasPixelCloseTo(out, image.Rect(244, 94, 268, 118), color.NRGBA{R: 0x1D, G: 0x4E, B: 0xD8, A: 255}, 8) {
		t.Fatalf("step badge background color not found")
	}
	if !hasPixelCloseTo(out, image.Rect(250, 98, 262, 114), color.NRGBA{R: 255, G: 255, B: 255, A: 255}, 15) {
		t.Fatalf("step badge number contrast pixels not found")
	}
	// 文字红色前景像素（内置纯 Go 点阵字体回退）
	if !hasPixelCloseTo(out, image.Rect(20, 160, 180, 220), color.NRGBA{R: 0xDC, G: 0x26, B: 0x26, A: 255}, 10) {
		t.Fatalf("text foreground pixels not rendered via fallback bitmap font")
	}

	// 2. 高频棋盘格脱敏验证：像素马赛克与可分离二维高斯模糊
	checker := makeCheckerboardNRGBA(200, 100, 2, color.NRGBA{R: 0, G: 0, B: 0, A: 255}, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	origStdLeft := regionStdDevLuma(checker, image.Rect(10, 10, 80, 80))
	origStdRight := regionStdDevLuma(checker, image.Rect(110, 10, 180, 80))
	if origStdLeft < 100 || origStdRight < 100 {
		t.Fatalf("expected high-frequency checkerboard stddev > 100, got left=%v right=%v", origStdLeft, origStdRight)
	}

	desensitized, err := CompositeImage(checker, image.Rect(0, 0, 200, 100), []Annotation{
		{
			ID:             "mosaic-pix",
			Type:           ToolMosaic,
			Bounds:         domain.Rect{X: 10, Y: 10, Width: 70, Height: 70},
			MosaicMode:     MosaicPixelate,
			MosaicStrength: 12,
		},
		{
			ID:             "mosaic-blur",
			Type:           ToolMosaic,
			Bounds:         domain.Rect{X: 110, Y: 10, Width: 70, Height: 70},
			MosaicMode:     MosaicGaussianBlur,
			MosaicStrength: 12,
		},
	}, 1.0, nil)
	if err != nil {
		t.Fatalf("CompositeImage mosaic failed: %v", err)
	}

	pixStd := regionStdDevLuma(desensitized, image.Rect(20, 20, 70, 70))
	blurStd := regionStdDevLuma(desensitized, image.Rect(120, 20, 170, 70))
	if pixStd > 25 {
		t.Fatalf("pixelate mosaic failed to flatten checkerboard variance: stddev=%v", pixStd)
	}
	if blurStd > 25 {
		t.Fatalf("gaussian blur failed to smooth checkerboard variance: stddev=%v", blurStd)
	}
	// 确认脱敏区之外原图高频像素未受污染
	outsideStd := regionStdDevLuma(desensitized, image.Rect(85, 10, 105, 80))
	if outsideStd < 100 {
		t.Fatalf("pixels outside mosaic regions were unexpectedly altered: stddev=%v", outsideStd)
	}

	// 3. PNG 与 JPG 编码校验
	pngBytes, err := EncodeImage(out, domain.ImageFormatPNG)
	if err != nil {
		t.Fatalf("EncodeImage PNG failed: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Fatalf("encoded PNG invalid: %v", err)
	}
	jpgBytes, err := EncodeImage(out, domain.ImageFormatJPG)
	if err != nil {
		t.Fatalf("EncodeImage JPG failed: %v", err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(jpgBytes)); err != nil {
		t.Fatalf("encoded JPG invalid: %v", err)
	}
}

/**
 * TestColorPickingAndAntiLoopback 覆盖：
 * 放大镜采样（11x11 网格）、Shift 切换 HEX/RGB、按 Q 取色直出 ContentTypeColor 卡片，
 * 以及 MarkSelfWrite 阻止 Monitor 二次重复入库。
 */
func TestColorPickingAndAntiLoopback(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	display := maccapture.DisplayInfo{
		DisplayID:     "1",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 200, Height: 100},
		PixelWidth:    400,
		PixelHeight:   200,
		ScaleFactor:   2.0,
		IsPrimary:     true,
	}
	frame := makeUniformNRGBA(400, 200, color.NRGBA{R: 0x20, G: 0x30, B: 0x40, A: 0xFF})
	// 在物理像素 (100, 80)（对应逻辑点 50, 40）写入琥珀色 #D97706
	frame.SetNRGBA(100, 80, color.NRGBA{R: 0xD9, G: 0x77, B: 0x06, A: 0xFF})

	svc := NewService(ServiceOptions{
		Capturer:  env.capturer,
		Bridge:    env.bridge,
		Repo:      env.store.Clips(),
		Settings:  env.settings,
		SelfWrite: env.monitor,
	})

	session := NewSession(display, frame, nil, svc)
	sampleHex := session.SampleMagnifier(50, 40, 5)
	if sampleHex.GridSize != 11 || len(sampleHex.Pixels) != 121 {
		t.Fatalf("expected 11x11 magnifier grid, got size=%d len=%d", sampleHex.GridSize, len(sampleHex.Pixels))
	}
	if sampleHex.HEX != "#D97706" || sampleHex.Formatted != "#D97706" {
		t.Fatalf("expected #D97706 sample, got %+v", sampleHex)
	}
	// Shift 切换 RGB
	if fmtMode := session.ToggleColorFormat(); fmtMode != ColorFormatRGB {
		t.Fatalf("expected ColorFormatRGB after toggle, got %s", fmtMode)
	}
	sampleRGB := session.SampleMagnifier(50, 40, 5)
	if sampleRGB.Formatted != "rgb(217, 119, 6)" {
		t.Fatalf("expected rgb(217, 119, 6), got %s", sampleRGB.Formatted)
	}
	// 切回 HEX 并执行按 Q 取色退出
	session.ToggleColorFormat()
	item, err := session.PickColorAt(ctx, 50, 40)
	if err != nil {
		t.Fatalf("PickColorAt failed: %v", err)
	}
	if session.Phase() != PhaseClosed {
		t.Fatalf("expected session closed after PickColorAt, got %s", session.Phase())
	}
	if item.ContentType != domain.ContentTypeColor || item.ContentText != "#D97706" || item.SourceApp != DefaultSourceApp {
		t.Fatalf("unexpected color clip item: %+v", item)
	}

	// 验证系统剪贴板已收到色值，同时 Monitor.PollOnce 因 MarkSelfWrite 完全忽略回环
	ev, err := env.monitor.PollOnce(ctx)
	if err != nil {
		t.Fatalf("Monitor.PollOnce error: %v", err)
	}
	if ev != nil {
		t.Fatalf("expected Monitor to suppress self-write loopback, but got event: %+v", ev)
	}

	res, err := env.store.Clips().Search(ctx, domain.SearchQuery{ContentTypes: []domain.ContentType{domain.ContentTypeColor}})
	if err != nil || len(res.Items) != 1 {
		t.Fatalf("expected exactly 1 color card in repo, got err=%v count=%d", err, len(res.Items))
	}
}

/**
 * TestDelayedCaptureCountdownAndCancel 覆盖：
 * 3 秒延时倒计时回调序列与完成后自动抓帧，以及中途 ctx 取消立即中止不抓帧。
 */
func TestDelayedCaptureCountdownAndCancel(t *testing.T) {
	env := newTestEnv(t)
	var ticks []int
	var mu sync.Mutex

	svc := NewService(ServiceOptions{
		Capturer:     env.capturer,
		Bridge:       env.bridge,
		Repo:         env.store.Clips(),
		Settings:     env.settings,
		SelfWrite:    env.monitor,
		MediaSaver:   env.mediaFn,
		TickInterval: 15 * time.Millisecond,
		OnCountdownTick: func(rem int) {
			mu.Lock()
			ticks = append(ticks, rem)
			mu.Unlock()
		},
	})

	req := domain.CaptureRequest{
		Mode:           domain.CaptureModeDelay3s,
		OverrideRegion: &domain.Rect{X: 10, Y: 10, Width: 100, Height: 80},
	}
	res, err := svc.CaptureDelayed(context.Background(), 3*time.Second, req)
	if err != nil {
		t.Fatalf("CaptureDelayed failed: %v", err)
	}
	if res.Width != 200 || res.Height != 160 {
		t.Fatalf("expected Retina 2x cropped size 200x160, got %dx%d", res.Width, res.Height)
	}
	mu.Lock()
	gotTicks := slices.Clone(ticks)
	mu.Unlock()
	if !slices.Equal(gotTicks, []int{3, 2, 1, 0}) {
		t.Fatalf("expected countdown ticks [3 2 1 0], got %v", gotTicks)
	}

	// 验证中途取消立即中止且绝不触发抓帧
	env.capturer.ResetCalls()
	cancelCtx, cancel := context.WithCancel(context.Background())
	var cancelTicks []int
	svcCancel := NewService(ServiceOptions{
		Capturer:     env.capturer,
		Bridge:       env.bridge,
		TickInterval: 40 * time.Millisecond,
		OnCountdownTick: func(rem int) {
			cancelTicks = append(cancelTicks, rem)
			if rem == 2 {
				cancel()
			}
		},
	})

	_, err = svcCancel.CaptureDelayed(cancelCtx, 3*time.Second, req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !slices.Equal(cancelTicks, []int{3, 2}) {
		t.Fatalf("expected countdown interrupted at [3 2], got %v", cancelTicks)
	}
	if env.capturer.CallCount("CaptureDisplayFrame") != 0 {
		t.Fatalf("expected 0 CaptureDisplayFrame calls after cancel, got %d", env.capturer.CallCount("CaptureDisplayFrame"))
	}
}

/**
 * TestRepeatLastCaptureSuccessAndFallback 覆盖：
 * 重复上次选区成功复现；外接显示器断开回退普通区域截图；选区越界回退普通区域截图。
 */
func TestRepeatLastCaptureSuccessAndFallback(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	var fallbackReasons []string
	var interactCount int

	svc := NewService(ServiceOptions{
		Capturer:   env.capturer,
		Bridge:     env.bridge,
		Repo:       env.store.Clips(),
		Settings:   env.settings,
		SelfWrite:  env.monitor,
		MediaSaver: env.mediaFn,
		OnRepeatFallback: func(reason string) {
			fallbackReasons = append(fallbackReasons, reason)
		},
		InteractSession: func(_ context.Context, session *Session, _ domain.CaptureRequest) (*image.NRGBA, domain.Rect, error) {
			interactCount++
			sel := domain.Rect{X: 20, Y: 20, Width: 100, Height: 60}
			session.SetSelection(sel)
			img, err := session.CompositeSelection(nil)
			return img, sel, err
		},
	})

	// 1. 先在 1x 外接屏（DisplayID "2"）记录一次成功选区
	extRegion := domain.Rect{X: 1500, Y: 100, Width: 300, Height: 200}
	if err := env.settings.SetLastCaptureRegion(ctx, &domain.LastCaptureRegion{
		DisplayID: "2",
		Region:    extRegion,
	}); err != nil {
		t.Fatalf("SetLastCaptureRegion failed: %v", err)
	}
	lastRect, ok := svc.LastRegion()
	if !ok || lastRect != extRegion {
		t.Fatalf("LastRegion mismatch: ok=%v rect=%+v", ok, lastRect)
	}

	// 2. 外接屏在线且选区未越界 -> 直接按原区域出图，不触发交互回退
	res, err := svc.RepeatLastCapture(ctx)
	if err != nil {
		t.Fatalf("RepeatLastCapture failed: %v", err)
	}
	if res.DisplayID != "2" || res.Width != 300 || res.Height != 200 || interactCount != 0 || len(fallbackReasons) != 0 {
		t.Fatalf("unexpected repeat result: res=%+v interact=%d reasons=%v", res, interactCount, fallbackReasons)
	}

	// 3. 模拟外接显示器断开（仅剩主屏 "1"）-> 触发 OnRepeatFallback 并平滑回退 CaptureRegion
	primaryOnly := []maccapture.DisplayInfo{maccapture.DefaultMixedDisplays()[0]}
	env.capturer.SetDisplays(primaryOnly)

	fbRes, err := svc.RepeatLastCapture(ctx)
	if err != nil {
		t.Fatalf("RepeatLastCapture disconnected fallback failed: %v", err)
	}
	if fbRes.DisplayID != "1" || interactCount != 1 || len(fallbackReasons) != 1 {
		t.Fatalf("expected fallback to region capture on display disconnect, got res=%+v interact=%d reasons=%v", fbRes, interactCount, fallbackReasons)
	}

	// 4. 模拟目标屏在线但选区越界 -> 再次触发 OnRepeatFallback 并平滑回退
	if err := env.settings.SetLastCaptureRegion(ctx, &domain.LastCaptureRegion{
		DisplayID: "1",
		Region:    domain.Rect{X: 1300, Y: 800, Width: 300, Height: 200},
	}); err != nil {
		t.Fatalf("SetLastCaptureRegion out-of-bounds failed: %v", err)
	}
	_, err = svc.RepeatLastCapture(ctx)
	if err != nil {
		t.Fatalf("RepeatLastCapture out-of-bounds fallback failed: %v", err)
	}
	if interactCount != 2 || len(fallbackReasons) != 2 {
		t.Fatalf("expected fallback on out-of-bounds region, got interact=%d reasons=%v", interactCount, fallbackReasons)
	}
}

/**
 * TestPermissionDeniedSilentInterception 覆盖：
 * 未授予屏幕录制权限时静默拦截、回调 OnPermissionDenied，且绝不调用 CaptureDisplayFrame。
 */
func TestPermissionDeniedSilentInterception(t *testing.T) {
	env := newTestEnv(t)
	env.capturer.SetScreenRecordingPermission(false)

	deniedCount := 0
	svc := NewService(ServiceOptions{
		Capturer: env.capturer,
		Bridge:   env.bridge,
		OnPermissionDenied: func() {
			deniedCount++
		},
	})

	_, err := svc.CaptureRegion(context.Background(), domain.CaptureRequest{Mode: domain.CaptureModeRegion})
	if !errors.Is(err, maccapture.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied from CaptureRegion, got %v", err)
	}
	_, err = svc.CaptureDelayed(context.Background(), 3*time.Second, domain.CaptureRequest{Mode: domain.CaptureModeDelay3s})
	if !errors.Is(err, maccapture.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied from CaptureDelayed, got %v", err)
	}
	_, err = svc.RepeatLastCapture(context.Background())
	if !errors.Is(err, maccapture.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied from RepeatLastCapture, got %v", err)
	}

	if deniedCount != 3 {
		t.Fatalf("expected OnPermissionDenied callback 3 times, got %d", deniedCount)
	}
	if env.capturer.CallCount("CaptureDisplayFrame") != 0 {
		t.Fatalf("CaptureDisplayFrame must never be called when permission denied, got %d", env.capturer.CallCount("CaptureDisplayFrame"))
	}
	if _, err := svc.StartScrollCapture(context.Background(), domain.CaptureRequest{}); !errors.Is(err, maccapture.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied from StartScrollCapture when permission denied, got %v", err)
	}
}

/**
 * TestCommitToClipboardAutoSaveAndEditedClipItem 覆盖：
 * 1. CommitToClipboard 写入剪贴板（防回环）+ 入库 SourceTypeLocalScreenshot + 开启自动保存落盘；
 * 2. SaveToFile 固定目录与保存弹窗模式；
 * 3. 历史图片二次标注「覆盖原卡片」保留 ID/置顶属性 vs 「另存为新记录」生成新卡片。
 */
func TestCommitToClipboardAutoSaveAndEditedClipItem(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	saveDir := filepath.Join(t.TempDir(), "screenshots")
	_, err := env.settings.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.AutoSaveScreenshot = true
		cfg.ScreenshotFormat = domain.ImageFormatJPG
		cfg.ScreenshotSaveDir = saveDir
		cfg.ManualSaveMode = domain.ManualSaveAskEachTime
	})
	if err != nil {
		t.Fatalf("update settings failed: %v", err)
	}

	dialogPath := filepath.Join(t.TempDir(), "dialog-saved.png")
	dialogCalled := false
	svc := NewService(ServiceOptions{
		Capturer:   env.capturer,
		Bridge:     env.bridge,
		Repo:       env.store.Clips(),
		Settings:   env.settings,
		SelfWrite:  env.monitor,
		MediaSaver: env.mediaFn,
		SaveDialog: func(_ context.Context, _, _ string, _ domain.ImageFormat) (string, error) {
			dialogCalled = true
			return dialogPath, nil
		},
	})

	img1 := makeUniformNRGBA(120, 80, color.NRGBA{R: 0xD9, G: 0x77, B: 0x06, A: 0xFF})
	commitRes, err := svc.CommitToClipboard(ctx, img1, domain.Rect{X: 10, Y: 20, Width: 60, Height: 40}, "1", CommitSaveOptions{})
	if err != nil {
		t.Fatalf("CommitToClipboard failed: %v", err)
	}
	if commitRes.Item.ID <= 0 {
		t.Fatalf("expected persisted ClipItem ID > 0")
	}
	if commitRes.Item.SourceType != domain.SourceTypeLocalScreenshot || commitRes.Item.SourceApp != DefaultSourceApp {
		t.Fatalf("unexpected source metadata: type=%s app=%s", commitRes.Item.SourceType, commitRes.Item.SourceApp)
	}
	if commitRes.Item.MediaOriginalPath == "" || commitRes.Item.MediaThumbPath == "" {
		t.Fatalf("expected MediaSaver paths populated: %+v", commitRes.Item)
	}
	if !strings.HasPrefix(commitRes.SavedPath, saveDir) || !strings.HasSuffix(commitRes.SavedPath, ".jpg") {
		t.Fatalf("expected auto-saved jpg inside %s, got %q", saveDir, commitRes.SavedPath)
	}
	if st, statErr := os.Stat(commitRes.SavedPath); statErr != nil || st.Size() == 0 {
		t.Fatalf("auto-saved screenshot file missing or empty: err=%v", statErr)
	}

	// 验证 Monitor 防回环不会重复入库
	if ev, pollErr := env.monitor.PollOnce(ctx); pollErr != nil || ev != nil {
		t.Fatalf("expected Monitor to ignore self-written screenshot, got ev=%+v err=%v", ev, pollErr)
	}

	// 验证 SaveToFile 弹窗模式
	savedManual, err := svc.SaveToFile(ctx, img1, domain.ImageFormatPNG, "")
	if err != nil || !dialogCalled || savedManual != dialogPath {
		t.Fatalf("SaveToFile dialog mode failed: path=%q called=%v err=%v", savedManual, dialogCalled, err)
	}
	if _, statErr := os.Stat(dialogPath); statErr != nil {
		t.Fatalf("manual saved png file missing: %v", statErr)
	}

	// 给原卡片置顶，以便验证覆盖原卡片时保留元数据
	if err := env.store.Clips().SetPinned(ctx, commitRes.Item.ID, true); err != nil {
		t.Fatalf("SetPinned failed: %v", err)
	}
	origReloaded, err := env.store.Clips().GetByID(ctx, commitRes.Item.ID)
	if err != nil {
		t.Fatalf("GetByID failed: %v", err)
	}

	// 二次标注：1) 覆盖原卡片
	imgEdited1 := makeUniformNRGBA(120, 80, color.NRGBA{R: 0x25, G: 0x63, B: 0xEB, A: 0xFF})
	overwritten, err := svc.CommitEditedClipItem(ctx, *origReloaded, imgEdited1, true)
	if err != nil {
		t.Fatalf("CommitEditedClipItem overwrite failed: %v", err)
	}
	if overwritten.ID != origReloaded.ID || !overwritten.IsPinned {
		t.Fatalf("overwrite must preserve original ID & pinned state: orig=%+v got=%+v", origReloaded, overwritten)
	}
	if overwritten.ContentHash == origReloaded.ContentHash {
		t.Fatalf("expected updated content hash after overwrite")
	}

	// 二次标注：2) 另存为新记录
	imgEdited2 := makeUniformNRGBA(120, 80, color.NRGBA{R: 0x16, G: 0xA3, B: 0x4A, A: 0xFF})
	savedAsNew, err := svc.CommitEditedClipItem(ctx, overwritten, imgEdited2, false)
	if err != nil {
		t.Fatalf("CommitEditedClipItem save-as-new failed: %v", err)
	}
	if savedAsNew.ID == overwritten.ID || savedAsNew.ID <= 0 {
		t.Fatalf("save-as-new must create a brand-new record ID: orig=%d new=%d", overwritten.ID, savedAsNew.ID)
	}

	allImgs, err := env.store.Clips().Search(ctx, domain.SearchQuery{ContentTypes: []domain.ContentType{domain.ContentTypeImage}})
	if err != nil || len(allImgs.Items) != 2 {
		t.Fatalf("expected 2 image cards after overwrite + save-as-new, got count=%d err=%v", len(allImgs.Items), err)
	}
}

/**
 * TestSessionStateMachineEyedropperAndRasterizerFallback 覆盖：
 * Session 完整状态机（PhaseHover -> PhaseDragging -> PhaseEditing -> PhaseClosed）、
 * 单击吸附窗口选区、编辑态吸管（9）取色不关闭会话、自定义 TextRasterizer 注入与失败自动回退，
 * 以及 PrepareSession 并发抓帧和自动隐藏主面板。
 */
func TestSessionStateMachineEyedropperAndRasterizerFallback(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	env.capturer.SetWindows([]maccapture.WindowInfo{
		{
			WindowID:  99,
			DisplayID: "1",
			OwnerName: "Safari",
			Bounds:    maccapture.ScreenRect{X: 100, Y: 80, Width: 500, Height: 300},
			ZOrder:    0,
		},
	})

	hideCount := 0
	svc := NewService(ServiceOptions{
		Capturer:      env.capturer,
		Bridge:        env.bridge,
		Repo:          env.store.Clips(),
		Settings:      env.settings,
		SelfWrite:     env.monitor,
		HideMainPanel: func() { hideCount++ },
	})

	session, err := svc.PrepareSession(ctx, domain.CaptureRequest{Mode: domain.CaptureModeRegion})
	if err != nil {
		t.Fatalf("PrepareSession failed: %v", err)
	}
	if hideCount != 1 {
		t.Fatalf("expected HideMainPanel called once, got %d", hideCount)
	}
	if session.Phase() != PhaseHover {
		t.Fatalf("expected initial phase PhaseHover, got %s", session.Phase())
	}

	// 悬停命中 Safari 窗口，原地单击（零拖动）应直接采纳该窗口选区进入 PhaseEditing
	if win, ok := session.HoverAt(200, 150); !ok || win.WindowID != 99 {
		t.Fatalf("expected Safari window hover hit, got ok=%v win=%+v", ok, win)
	}
	session.BeginDrag(200, 150)
	if session.Phase() != PhaseDragging {
		t.Fatalf("expected PhaseDragging after BeginDrag, got %s", session.Phase())
	}
	sel, ok := session.EndDrag()
	if !ok || session.Phase() != PhaseEditing || sel.Width != 500 || sel.Height != 300 {
		t.Fatalf("expected click-to-select window entering PhaseEditing, got ok=%v phase=%s sel=%+v", ok, session.Phase(), sel)
	}

	// 编辑态吸管取色（工具 9）写入色值卡片且不强制关闭会话
	item, sample, err := session.EyedropperAt(ctx, 200, 150)
	if err != nil {
		t.Fatalf("EyedropperAt failed: %v", err)
	}
	if item.ContentType != domain.ContentTypeColor || sample.HEX == "" {
		t.Fatalf("unexpected eyedropper output: item=%+v sample=%+v", item, sample)
	}
	if session.Phase() != PhaseEditing {
		t.Fatalf("expected session to remain PhaseEditing after EyedropperAt, got %s", session.Phase())
	}

	// 验证自定义 TextRasterizer 报错时平滑回退到内置点阵字体
	session.Canvas().AddAnnotation(Annotation{
		Type:     ToolText,
		Bounds:   domain.Rect{X: 10, Y: 10, Width: 120, Height: 30},
		Text:     "OK",
		FontSize: 14,
		Color:    "#111111",
	})
	failingRasterizer := func(string, float64, float64, string) (*image.NRGBA, error) {
		return nil, errors.New("mock rasterizer error")
	}
	img, err := session.CompositeSelection(failingRasterizer)
	if err != nil || img.Bounds().Dx() != 1000 || img.Bounds().Dy() != 600 {
		t.Fatalf("CompositeSelection with failing rasterizer failed: err=%v bounds=%v", err, img.Bounds())
	}
	if !hasPixelCloseTo(img, image.Rect(15, 15, 120, 60), color.NRGBA{R: 0x11, G: 0x11, B: 0x11, A: 255}, 10) {
		t.Fatalf("expected fallback bitmap text pixels when external rasterizer fails")
	}

	session.Close()
	if session.Phase() != PhaseClosed {
		t.Fatalf("expected PhaseClosed after Close, got %s", session.Phase())
	}
	if _, err := session.PickColorAt(ctx, 200, 150); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("expected ErrSessionClosed on closed session, got %v", err)
	}
}
