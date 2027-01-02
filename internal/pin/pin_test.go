/**
 * @file internal/pin/pin_test.go
 * @description 桌面悬浮贴图引擎的完整单元测试，覆盖缩放与透明度边界、8 向热区命中与等比缩放、
 * 多实例并发生命周期、实时图像热更新、磁盘图片加载、鼠标穿透与跨空间同步，以及 ui.NewTester 原生视图交互。
 */
package pin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * makeTestPNG 生成指定宽高与纯色填充的合法 PNG 字节流，供各单测使用。
 */
func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

/**
 * mockPinWindow 实现 NativeWindow 接口的线程安全无头测试替身，
 * 用于校验窗口选项、边界更新、不透明度、鼠标穿透、跨空间与 Update UI 线程调度。
 */
type mockPinWindow struct {
	mu                     sync.Mutex
	uiMu                   sync.Mutex
	opts                   mygo.WindowOptions
	bounds                 domain.Rect
	opacity                float64
	ignoreMouseEvents      bool
	inputRegion            []mygo.Rectangle
	alwaysOnTop            bool
	visibleOnAllWorkspaces bool
	visible                bool
	destroyed              bool
	updateCalls            int
	onMove                 func()
	onClose                func(quitting bool) bool
	onUpdate               func()
}

func newMockPinWindow(opts mygo.WindowOptions) *mockPinWindow {
	x, y := 0.0, 0.0
	if opts.Position != nil {
		x = float64(opts.Position.X)
		y = float64(opts.Position.Y)
	}
	return &mockPinWindow{
		opts:              opts,
		bounds:            domain.Rect{X: x, Y: y, Width: float64(opts.Width), Height: float64(opts.Height)},
		opacity:           opts.Opacity,
		ignoreMouseEvents: opts.IgnoreMouseEvents,
		alwaysOnTop:       opts.AlwaysOnTop,
	}
}

func (w *mockPinWindow) Show() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *mockPinWindow) ShowInactive() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *mockPinWindow) Hide() {
	w.mu.Lock()
	w.visible = false
	w.mu.Unlock()
}

func (w *mockPinWindow) Bounds() domain.Rect {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bounds
}

func (w *mockPinWindow) SetBounds(r domain.Rect) {
	w.mu.Lock()
	w.bounds = r
	onMove := w.onMove
	w.mu.Unlock()
	// 模拟 macOS SetBounds 同步回触发 OnMove，验证 Manager 不会死锁或发生回环。
	if onMove != nil {
		onMove()
	}
}

func (w *mockPinWindow) SetOpacity(v float64) {
	w.mu.Lock()
	w.opacity = v
	w.mu.Unlock()
}

func (w *mockPinWindow) SetIgnoreMouseEvents(v bool) {
	w.mu.Lock()
	w.ignoreMouseEvents = v
	w.mu.Unlock()
}

func (w *mockPinWindow) SetInputRegion(rects []mygo.Rectangle) {
	w.mu.Lock()
	if rects == nil {
		w.inputRegion = nil
	} else {
		w.inputRegion = append([]mygo.Rectangle(nil), rects...)
	}
	w.mu.Unlock()
}

func (w *mockPinWindow) InputRegion() []mygo.Rectangle {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.inputRegion == nil {
		return nil
	}
	return append([]mygo.Rectangle(nil), w.inputRegion...)
}

func (w *mockPinWindow) SetAlwaysOnTop(v bool) {
	w.mu.Lock()
	w.alwaysOnTop = v
	w.mu.Unlock()
}

func (w *mockPinWindow) SetVisibleOnAllWorkspaces(v bool) {
	w.mu.Lock()
	w.visibleOnAllWorkspaces = v
	w.mu.Unlock()
}

func (w *mockPinWindow) OnMove(fn func()) func() {
	w.mu.Lock()
	w.onMove = fn
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		w.onMove = nil
		w.mu.Unlock()
	}
}

func (w *mockPinWindow) OnClose(fn func(quitting bool) bool) func() {
	w.mu.Lock()
	w.onClose = fn
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		w.onClose = nil
		w.mu.Unlock()
	}
}

func (w *mockPinWindow) Update(fn func()) {
	// 串行化模拟 macOS 单线程 UI 主循环，确保跨协程通过 Window.Update 提交的信号读写绝不并发竞争。
	w.uiMu.Lock()
	defer w.uiMu.Unlock()

	w.mu.Lock()
	w.updateCalls++
	hook := w.onUpdate
	w.mu.Unlock()
	if fn != nil {
		fn()
	}
	if hook != nil {
		hook()
	}
}

func (w *mockPinWindow) Destroy() {
	w.mu.Lock()
	w.destroyed = true
	w.visible = false
	w.mu.Unlock()
}

func (w *mockPinWindow) Raw() *mygo.Window { return nil }

/**
 * mockWindowRecorder 记录工厂创建的所有 mock 窗口，便于并发测试按创建顺序断言。
 */
type mockWindowRecorder struct {
	mu      sync.Mutex
	windows []*mockPinWindow
}

func (r *mockWindowRecorder) factory(opts mygo.WindowOptions) NativeWindow {
	w := newMockPinWindow(opts)
	r.mu.Lock()
	r.windows = append(r.windows, w)
	r.mu.Unlock()
	return w
}

func (r *mockWindowRecorder) last() *mockPinWindow {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.windows) == 0 {
		return nil
	}
	return r.windows[len(r.windows)-1]
}

func (r *mockWindowRecorder) snapshot() []*mockPinWindow {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*mockPinWindow, len(r.windows))
	copy(out, r.windows)
	return out
}

/**
 * assertNoReactiveLeaks 在每个 ui.NewTester 视图测试结尾严格校验零 Untracked 与零 StaticEffects。
 */
func assertNoReactiveLeaks(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("检测到脱离响应式绑定的信号读取 Untracked: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("检测到未追踪任何信号的静态副作用 StaticEffects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("检测到在派生/绑定求值内写入信号 OwnedWrites: %v", ow)
	}
}

/**
 * TestScaleBoundsAndWheelZoom 验证贴图缩放的 20%~400% 上下限钳制、滚轮连续缩放与 900ms 提示经由 Window.Update 自动隐藏。
 */
func TestScaleBoundsAndWheelZoom(t *testing.T) {
	rec := &mockWindowRecorder{}
	mgr := NewManager(Options{
		WindowFactory:    rec.factory,
		ZoomHintDuration: 40 * time.Millisecond,
	})
	defer mgr.CloseAll()

	pngBytes := makeTestPNG(t, 400, 200, color.RGBA{R: 201, G: 138, B: 44, A: 255})
	info, err := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{
		InitialBounds: &domain.Rect{X: 120, Y: 80},
	})
	if err != nil {
		t.Fatalf("PinImage 失败: %v", err)
	}

	win := rec.last()
	// 校验生产窗口默认配置符合无边框圆角置顶 Panel 规范。
	if !win.opts.Frameless || !win.opts.Transparent || !win.opts.AlwaysOnTop ||
		!win.opts.Panel || !win.opts.SkipTaskbar || win.opts.CornerRadius != DefaultCornerRadius ||
		!win.opts.DisableMinimize || !win.opts.DisableMaximize || !win.opts.DisableFullScreen ||
		win.opts.DisableShadow {
		t.Fatalf("贴图 WindowOptions 未满足设计规范: %+v", win.opts)
	}

	// 下限钳制到 20%。
	gotScale, err := mgr.SetScale(info.PinID, 0.05)
	if err != nil {
		t.Fatalf("SetScale 下限失败: %v", err)
	}
	if math.Abs(gotScale-MinScale) > 1e-9 {
		t.Fatalf("期望下限缩放 %.2f，实际 %.4f", MinScale, gotScale)
	}
	if b := win.Bounds(); math.Abs(b.Width-80) > 0.01 || math.Abs(b.Height-40) > 0.01 {
		t.Fatalf("期望下限尺寸 80x40，实际 %+v", b)
	}

	// 上限钳制到 400%。
	gotScale, err = mgr.SetScale(info.PinID, 9.99)
	if err != nil {
		t.Fatalf("SetScale 上限失败: %v", err)
	}
	if math.Abs(gotScale-MaxScale) > 1e-9 {
		t.Fatalf("期望上限缩放 %.2f，实际 %.4f", MaxScale, gotScale)
	}
	if b := win.Bounds(); math.Abs(b.Width-1600) > 0.01 || math.Abs(b.Height-800) > 0.01 {
		t.Fatalf("期望上限尺寸 1600x800，实际 %+v", b)
	}

	// 回到 100%，再连续滚轮放大与缩小。
	if _, err := mgr.SetScale(info.PinID, 1.0); err != nil {
		t.Fatalf("SetScale 复位失败: %v", err)
	}
	for i := 0; i < 3; i++ {
		gotScale, err = mgr.ZoomByWheel(info.PinID, 40)
		if err != nil {
			t.Fatalf("ZoomByWheel 放大失败: %v", err)
		}
	}
	if math.Abs(gotScale-1.30) > 1e-9 {
		t.Fatalf("连续滚轮放大 3 次期望 1.30，实际 %.4f", gotScale)
	}
	for i := 0; i < 5; i++ {
		gotScale, err = mgr.ZoomByWheel(info.PinID, -40)
		if err != nil {
			t.Fatalf("ZoomByWheel 缩小失败: %v", err)
		}
	}
	if math.Abs(gotScale-0.80) > 1e-9 {
		t.Fatalf("再连续滚轮缩小 5 次期望 0.80，实际 %.4f", gotScale)
	}

	// 连续放大突破 400% 上限仍被严格限制。
	for i := 0; i < 50; i++ {
		gotScale, err = mgr.ZoomByWheel(info.PinID, 40)
		if err != nil {
			t.Fatalf("ZoomByWheel 连续放大失败: %v", err)
		}
	}
	if math.Abs(gotScale-MaxScale) > 1e-9 {
		t.Fatalf("连续放大后应钳制在 %.2f，实际 %.4f", MaxScale, gotScale)
	}

	// 连续缩小跌破 20% 下限仍被严格限制。
	for i := 0; i < 60; i++ {
		gotScale, err = mgr.ZoomByWheel(info.PinID, -40)
		if err != nil {
			t.Fatalf("ZoomByWheel 连续缩小失败: %v", err)
		}
	}
	if math.Abs(gotScale-MinScale) > 1e-9 {
		t.Fatalf("连续缩小后应钳制在 %.2f，实际 %.4f", MinScale, gotScale)
	}

	// 验证定时隐藏缩放提示经由 win.Update 切回 UI 线程清零。
	shown := make(chan string, 2)
	cleared := make(chan struct{}, 1)
	mgr.mu.Lock()
	vs := mgr.pins[info.PinID].viewState
	mgr.mu.Unlock()

	win.mu.Lock()
	win.onUpdate = func() {
		hint := vs.ZoomHint.Peek()
		if hint == "125%" {
			select {
			case shown <- hint:
			default:
			}
		} else if hint == "" {
			select {
			case cleared <- struct{}{}:
			default:
			}
		}
	}
	win.mu.Unlock()

	if _, err := mgr.SetScale(info.PinID, 1.25); err != nil {
		t.Fatalf("SetScale 1.25 失败: %v", err)
	}
	select {
	case got := <-shown:
		if got != "125%" {
			t.Fatalf("期望缩放提示为 125%%，实际 %q", got)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatalf("未观测到 125%% 缩放提示写入 UI 线程")
	}

	select {
	case <-cleared:
	case <-time.After(500 * time.Millisecond):
		var cur string
		win.Update(func() { cur = vs.ZoomHint.Peek() })
		t.Fatalf("缩放提示未在定时器到期后经由 Window.Update 清零，当前值 %q", cur)
	}
}

/**
 * TestOpacityBoundsAndOptionWheel 验证不透明度 0.1~1.0 上下限钳制与 Option+滚轮调节。
 */
func TestOpacityBoundsAndOptionWheel(t *testing.T) {
	rec := &mockWindowRecorder{}
	mgr := NewManager(Options{WindowFactory: rec.factory})
	defer mgr.CloseAll()

	pngBytes := makeTestPNG(t, 300, 200, color.RGBA{R: 59, G: 110, B: 156, A: 255})
	info, err := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{})
	if err != nil {
		t.Fatalf("PinImage 失败: %v", err)
	}
	win := rec.last()

	// 下限钳制到 0.10。
	if err := mgr.SetOpacity(context.Background(), info.PinID, -0.5); err != nil {
		t.Fatalf("SetOpacity 下限失败: %v", err)
	}
	win.mu.Lock()
	gotWinOpacity := win.opacity
	win.mu.Unlock()
	if math.Abs(gotWinOpacity-MinOpacity) > 1e-9 {
		t.Fatalf("期望不透明度下限 %.2f，实际 %.4f", MinOpacity, gotWinOpacity)
	}

	// 上限钳制到 1.00。
	if err := mgr.SetOpacity(context.Background(), info.PinID, 2.5); err != nil {
		t.Fatalf("SetOpacity 上限失败: %v", err)
	}
	win.mu.Lock()
	gotWinOpacity = win.opacity
	win.mu.Unlock()
	if math.Abs(gotWinOpacity-MaxOpacity) > 1e-9 {
		t.Fatalf("期望不透明度上限 %.2f，实际 %.4f", MaxOpacity, gotWinOpacity)
	}

	// Option+滚轮连续向下微调（每次 -0.05）。
	var op float64
	for i := 0; i < 4; i++ {
		op, err = mgr.AdjustOpacityByWheel(info.PinID, -40)
		if err != nil {
			t.Fatalf("AdjustOpacityByWheel 减小失败: %v", err)
		}
	}
	if math.Abs(op-0.80) > 1e-9 {
		t.Fatalf("期望微调后不透明度 0.80，实际 %.4f", op)
	}

	// 持续减小至低于 0.10 应停留在 0.10。
	for i := 0; i < 30; i++ {
		op, err = mgr.AdjustOpacityByWheel(info.PinID, -40)
		if err != nil {
			t.Fatalf("AdjustOpacityByWheel 下探失败: %v", err)
		}
	}
	if math.Abs(op-MinOpacity) > 1e-9 {
		t.Fatalf("期望下限停留 %.2f，实际 %.4f", MinOpacity, op)
	}

	// 持续增大至超过 1.00 应停留在 1.00。
	for i := 0; i < 30; i++ {
		op, err = mgr.AdjustOpacityByWheel(info.PinID, 40)
		if err != nil {
			t.Fatalf("AdjustOpacityByWheel 上探失败: %v", err)
		}
	}
	if math.Abs(op-MaxOpacity) > 1e-9 {
		t.Fatalf("期望上限停留 %.2f，实际 %.4f", MaxOpacity, op)
	}

	// 零位移不应改变当前值。
	unchanged, err := mgr.AdjustOpacityByWheel(info.PinID, 0)
	if err != nil || math.Abs(unchanged-MaxOpacity) > 1e-9 {
		t.Fatalf("零滚轮位移应维持 %.2f，实际 %.4f (err=%v)", MaxOpacity, unchanged, err)
	}
}

/**
 * TestResizeHitTestAndProportionalScaling 验证 8 个边角热区命中判定及所有方向严格等比缩放（宽高比误差 < 0.01）。
 */
func TestResizeHitTestAndProportionalScaling(t *testing.T) {
	const (
		w       = 400.0
		h       = 300.0
		hitSize = 8.0
	)
	hitCases := []struct {
		name string
		x, y float64
		want ResizeHandle
	}{
		{"top_left", 2, 2, ResizeTopLeft},
		{"top_right", w - 2, 2, ResizeTopRight},
		{"bottom_left", 2, h - 2, ResizeBottomLeft},
		{"bottom_right", w - 2, h - 2, ResizeBottomRight},
		{"top_edge", w / 2, 3, ResizeTop},
		{"bottom_edge", w / 2, h - 3, ResizeBottom},
		{"left_edge", 3, h / 2, ResizeLeft},
		{"right_edge", w - 3, h / 2, ResizeRight},
		{"center_drag_area", w / 2, h / 2, ResizeNone},
		{"out_of_bounds_neg", -1, 10, ResizeNone},
		{"out_of_bounds_far", w + 1, h / 2, ResizeNone},
	}

	for _, tc := range hitCases {
		if got := HitTestResizeHandle(w, h, tc.x, tc.y, hitSize); got != tc.want {
			t.Errorf("HitTestResizeHandle[%s](%.1f, %.1f) = %q, want %q", tc.name, tc.x, tc.y, got, tc.want)
		}
	}

	// 验证全部 8 个方向经由 Manager.UpdateBoundsFromResize 严格维持原始宽高比（4:3）并尊重 20%~400% 边界。
	rec := &mockWindowRecorder{}
	mgr := NewManager(Options{WindowFactory: rec.factory})
	defer mgr.CloseAll()

	pngBytes := makeTestPNG(t, 400, 300, color.RGBA{R: 125, G: 163, B: 142, A: 255})
	baseAspect := 400.0 / 300.0

	dragCases := []struct {
		handle ResizeHandle
		dx, dy float64
	}{
		{ResizeRight, 100, 0},
		{ResizeLeft, -100, 0},
		{ResizeBottom, 0, 75},
		{ResizeTop, 0, -75},
		{ResizeBottomRight, 120, 60},
		{ResizeBottomLeft, -120, 60},
		{ResizeTopRight, 120, -60},
		{ResizeTopLeft, -120, -60},
		// 极端放大与缩小，测试 400% 与 20% 钳制后仍保持精确宽高比。
		{ResizeBottomRight, 5000, 5000},
		{ResizeTopLeft, 5000, 5000},
	}

	for _, dc := range dragCases {
		info, err := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{
			InitialBounds: &domain.Rect{X: 200, Y: 150},
		})
		if err != nil {
			t.Fatalf("PinImage(%s) 失败: %v", dc.handle, err)
		}
		start := info.Bounds

		gotRect, err := mgr.UpdateBoundsFromResize(info.PinID, dc.handle, dc.dx, dc.dy)
		if err != nil {
			t.Fatalf("UpdateBoundsFromResize(%s) 失败: %v", dc.handle, err)
		}

		gotAspect := gotRect.Width / gotRect.Height
		if math.Abs(gotAspect-baseAspect) >= 0.01 {
			t.Fatalf("方向 %s 宽高比漂移超出误差阈值: got %.6f, want %.6f (rect=%+v)", dc.handle, gotAspect, baseAspect, gotRect)
		}
		if gotRect.Width < 400*MinScale-0.01 || gotRect.Width > 400*MaxScale+0.01 {
			t.Fatalf("方向 %s 宽度超出 20%%~400%% 范围: %+v", dc.handle, gotRect)
		}

		// 验证固定对侧锚点未漂移。
		switch dc.handle {
		case ResizeBottomRight:
			if math.Abs(gotRect.X-start.X) > 0.01 || math.Abs(gotRect.Y-start.Y) > 0.01 {
				t.Fatalf("BottomRight 缩放左上锚点漂移: start=%+v got=%+v", start, gotRect)
			}
		case ResizeTopLeft:
			startRight, startBottom := start.X+start.Width, start.Y+start.Height
			gotRight, gotBottom := gotRect.X+gotRect.Width, gotRect.Y+gotRect.Height
			if math.Abs(gotRight-startRight) > 0.01 || math.Abs(gotBottom-startBottom) > 0.01 {
				t.Fatalf("TopLeft 缩放右下锚点漂移: start=%+v got=%+v", start, gotRect)
			}
		}
	}

	// 非法热区返回 ErrInvalidArgument。
	info, _ := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{})
	if _, err := mgr.UpdateBoundsFromResize(info.PinID, ResizeNone, 10, 10); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("非法热区期望 ErrInvalidArgument，实际 %v", err)
	}
}

/**
 * TestMultiPinConcurrentLifecycleAndCloseAll 验证多贴图并发创建、稳定有序列表、独立关闭与 CloseAll 批量销毁。
 */
func TestMultiPinConcurrentLifecycleAndCloseAll(t *testing.T) {
	rec := &mockWindowRecorder{}
	var closedMu sync.Mutex
	closedIDs := make(map[string]int)

	mgr := NewManager(Options{
		WindowFactory: rec.factory,
		OnClosed: func(info domain.PinWindowInfo) {
			closedMu.Lock()
			closedIDs[info.PinID]++
			closedMu.Unlock()
		},
	})

	pngBytes := makeTestPNG(t, 200, 120, color.RGBA{R: 133, G: 84, B: 16, A: 255})
	const total = 12

	var wg sync.WaitGroup
	ids := make([]string, total)
	errs := make([]error, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			info, err := mgr.PinImage(context.Background(), pngBytes, domain.PinWindowOptions{
				Title: fmt.Sprintf("贴图-%d", idx),
			})
			if err != nil {
				errs[idx] = err
				return
			}
			ids[idx] = info.PinID
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发创建贴图 #%d 失败: %v", i, err)
		}
	}

	list1 := mgr.ListPins()
	list2 := mgr.ListPins()
	if len(list1) != total {
		t.Fatalf("期望活跃贴图数量 %d，实际 %d", total, len(list1))
	}
	// 两次 ListPins 必须返回一致稳定顺序。
	for i := range list1 {
		if list1[i].PinID != list2[i].PinID {
			t.Fatalf("ListPins 顺序不稳定: index %d got %q vs %q", i, list1[i].PinID, list2[i].PinID)
		}
	}

	// 独立关闭前 3 张贴图，剩余贴图仍不受影响。
	for i := 0; i < 3; i++ {
		if err := mgr.ClosePin(context.Background(), list1[i].PinID); err != nil {
			t.Fatalf("ClosePin(%s) 失败: %v", list1[i].PinID, err)
		}
	}
	if err := mgr.ClosePin(context.Background(), list1[0].PinID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("重复关闭已销毁贴图期望 ErrNotFound，实际 %v", err)
	}
	if remain := len(mgr.ListPins()); remain != total-3 {
		t.Fatalf("期望剩余 %d 张贴图，实际 %d", total-3, remain)
	}

	// 批量销毁全部剩余贴图。
	mgr.CloseAll()
	if remain := len(mgr.ListPins()); remain != 0 {
		t.Fatalf("CloseAll 后期望 0 张活跃贴图，实际 %d", remain)
	}

	for _, w := range rec.snapshot() {
		w.mu.Lock()
		destroyed := w.destroyed
		w.mu.Unlock()
		if !destroyed {
			t.Fatalf("CloseAll 后仍有未销毁的原生窗口")
		}
	}

	closedMu.Lock()
	closedCount := len(closedIDs)
	closedMu.Unlock()
	if closedCount != total {
		t.Fatalf("期望 OnClosed 覆盖全部 %d 张贴图，实际 %d", total, closedCount)
	}
}

/**
 * TestUpdatePinImageSyncAndValidation 验证标注回写 UpdatePinImage 同步刷新图像、尺寸与保留缩放比例，且拒绝非法字节。
 */
func TestUpdatePinImageSyncAndValidation(t *testing.T) {
	rec := &mockWindowRecorder{}
	mgr := NewManager(Options{WindowFactory: rec.factory})
	defer mgr.CloseAll()

	origPNG := makeTestPNG(t, 200, 100, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	info, err := mgr.PinImage(context.Background(), origPNG, domain.PinWindowOptions{
		InitialBounds: &domain.Rect{X: 50, Y: 60},
	})
	if err != nil {
		t.Fatalf("PinImage 失败: %v", err)
	}
	if _, err := mgr.SetScale(info.PinID, 1.5); err != nil {
		t.Fatalf("SetScale 1.5 失败: %v", err)
	}

	// 非法字节与空字节必须返回 ErrInvalidArgument，且保留原图不变。
	if err := mgr.UpdatePinImage(context.Background(), info.PinID, []byte("not-a-png")); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("非法图像字节期望 ErrInvalidArgument，实际 %v", err)
	}
	if err := mgr.UpdatePinImage(context.Background(), info.PinID, nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("空图像字节期望 ErrInvalidArgument，实际 %v", err)
	}
	if err := mgr.UpdatePinImage(context.Background(), "missing-pin", origPNG); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("不存在贴图期望 ErrNotFound，实际 %v", err)
	}

	// 更新为 320x240 新标注图像，保持当前 1.5 倍缩放与左上角 (50, 60)。
	editedPNG := makeTestPNG(t, 320, 240, color.RGBA{R: 0, G: 180, B: 90, A: 255})
	win := rec.last()
	win.mu.Lock()
	updatesBefore := win.updateCalls
	win.mu.Unlock()

	if err := mgr.UpdatePinImage(context.Background(), info.PinID, editedPNG); err != nil {
		t.Fatalf("UpdatePinImage 失败: %v", err)
	}

	win.mu.Lock()
	updatesAfter := win.updateCalls
	win.mu.Unlock()
	if updatesAfter <= updatesBefore {
		t.Fatalf("UpdatePinImage 必须经由 Window.Update 切回 UI 线程刷新位图")
	}

	gotBytes, ok := mgr.PinPNGData(info.PinID)
	if !ok || !bytes.Equal(gotBytes, editedPNG) {
		t.Fatalf("内存 PNG 快照未同步更新为新图像")
	}
	gotScale, ok := mgr.ScaleOf(info.PinID)
	if !ok || math.Abs(gotScale-1.5) > 1e-9 {
		t.Fatalf("UpdatePinImage 后应保持 1.5 缩放比例，实际 %.4f", gotScale)
	}

	pins := mgr.ListPins()
	if len(pins) != 1 {
		t.Fatalf("期望 1 张贴图，实际 %d", len(pins))
	}
	b := pins[0].Bounds
	if math.Abs(b.X-50) > 0.01 || math.Abs(b.Y-60) > 0.01 ||
		math.Abs(b.Width-480) > 0.01 || math.Abs(b.Height-360) > 0.01 {
		t.Fatalf("期望更新后窗口边界为 (50,60,480,360)，实际 %+v", b)
	}

	// 验证 viewState.Bitmap 已更新为 320x240 新位图。
	mgr.mu.Lock()
	src := mgr.pins[info.PinID].viewState.Bitmap.Peek()
	mgr.mu.Unlock()
	bmp, ok := src.(*ui.Bitmap)
	if !ok || bmp == nil {
		t.Fatalf("期望 viewState.Bitmap 为非空 *ui.Bitmap")
	}
	bw, bh := bmp.Size()
	if bw != 320 || bh != 240 {
		t.Fatalf("期望更新后 Bitmap 尺寸 320x240，实际 %dx%d", bw, bh)
	}
}

/**
 * TestPinClipItemClickThroughAndAcrossSpaces 验证 PinClipItem 磁盘图片加载、非图片便利贴、
 * SetClickThrough 原生同步与 SetAcrossSpaces 跨空间配置。
 */
func TestPinClipItemClickThroughAndAcrossSpaces(t *testing.T) {
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "shot.png")
	pngBytes := makeTestPNG(t, 240, 160, color.RGBA{R: 201, G: 138, B: 44, A: 255})
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}

	rec := &mockWindowRecorder{}
	var spacesCalls []bool
	var editCalled atomic.Int32
	var copyCalled atomic.Int32

	mgr := NewManager(Options{
		WindowFactory: rec.factory,
		SpacesConfigurator: func(win *mygo.Window, acrossSpaces bool) error {
			spacesCalls = append(spacesCalls, acrossSpaces)
			return nil
		},
		OnEdit: func(info domain.PinWindowInfo, data []byte) {
			if len(data) == len(pngBytes) {
				editCalled.Add(1)
			}
		},
		OnCopy: func(info domain.PinWindowInfo, data []byte) {
			if len(data) > 0 {
				copyCalled.Add(1)
			}
		},
	})
	defer mgr.CloseAll()

	// 1. 图片剪贴板条目从磁盘加载并保留 ClipItemID。
	imgPin, err := mgr.PinClipItem(context.Background(), domain.ClipItem{
		ID:                77,
		ContentType:       domain.ContentTypeImage,
		Title:             "桌面截图",
		SourceType:        domain.SourceTypeLocalScreenshot,
		MediaOriginalPath: imgPath,
	}, domain.PinWindowOptions{})
	if err != nil {
		t.Fatalf("PinClipItem 图片失败: %v", err)
	}
	if imgPin.ClipItemID != 77 || imgPin.ContentType != domain.ContentTypeImage {
		t.Fatalf("图片贴图元数据不符: %+v", imgPin)
	}
	if imgPin.Bounds.Width != 240 || imgPin.Bounds.Height != 160 {
		t.Fatalf("期望磁盘图片尺寸 240x160，实际 %+v", imgPin.Bounds)
	}

	// 缺失磁盘文件应明确返回错误。
	if _, err := mgr.PinClipItem(context.Background(), domain.ClipItem{
		ID:                78,
		ContentType:       domain.ContentTypeImage,
		MediaOriginalPath: filepath.Join(tmpDir, "missing.png"),
	}, domain.PinWindowOptions{}); err == nil {
		t.Fatalf("读取不存在的磁盘图片应返回错误")
	}

	// 2. 文本与色值便利贴条目。
	colorPin, err := mgr.PinClipItem(context.Background(), domain.ClipItem{
		ID:          88,
		ContentType: domain.ContentTypeColor,
		Title:       "#C98A2C",
		ContentText: "#C98A2C",
		SourceApp:   "Figma",
	}, domain.PinWindowOptions{})
	if err != nil {
		t.Fatalf("PinClipItem 色值卡片失败: %v", err)
	}
	if colorPin.ClipItemID != 88 || colorPin.ContentType != domain.ContentTypeColor ||
		colorPin.Bounds.Width != DefaultColorPinWidth || colorPin.Bounds.Height != DefaultColorPinHeight {
		t.Fatalf("色值便利贴元数据异常: %+v", colorPin)
	}

	// 3. SetClickThrough 通过 SetInputRegion 仅开放左上角 28×28 恢复控制点并联动半透明对照不透明度。
	if err := mgr.SetClickThrough(context.Background(), imgPin.PinID, true); err != nil {
		t.Fatalf("SetClickThrough(true) 失败: %v", err)
	}
	imgWin := rec.snapshot()[0]
	imgWin.mu.Lock()
	ignored := imgWin.ignoreMouseEvents
	opDuringCT := imgWin.opacity
	imgWin.mu.Unlock()
	if ignored {
		t.Fatalf("穿透态应保持 IgnoreMouseEvents=false，以免覆盖左上角 28×28 SetInputRegion 恢复热区")
	}
	gotRegion := imgWin.InputRegion()
	if len(gotRegion) != 1 || gotRegion[0] != (mygo.Rectangle{X: 0, Y: 0, Width: ClickThroughRestoreHandleSize, Height: ClickThroughRestoreHandleSize}) {
		t.Fatalf("穿透态 SetInputRegion 应限定左上角 28×28，实际: %+v", gotRegion)
	}
	if math.Abs(opDuringCT-ClickThroughDefaultOpacity) > 1e-9 {
		t.Fatalf("原不透明度 > 0.55 进入穿透态应自动降至 0.45，实际 %.2f", opDuringCT)
	}
	if !mgr.ListPins()[0].ClickThrough {
		t.Fatalf("ListPins 快照未同步 ClickThrough=true")
	}

	if err := mgr.SetClickThrough(context.Background(), imgPin.PinID, false); err != nil {
		t.Fatalf("SetClickThrough(false) 失败: %v", err)
	}
	imgWin.mu.Lock()
	opAfterCT := imgWin.opacity
	imgWin.mu.Unlock()
	if imgWin.InputRegion() != nil {
		t.Fatalf("退出穿透态应调用 SetInputRegion(nil) 恢复全窗输入，实际: %+v", imgWin.InputRegion())
	}
	if math.Abs(opAfterCT-DefaultOpacity) > 1e-9 {
		t.Fatalf("退出穿透态应还原记忆的原不透明度 1.00，实际 %.2f", opAfterCT)
	}

	// 4. SetAcrossSpaces 同步全部活跃贴图及后续新建贴图。
	mgr.SetAcrossSpaces(false)
	for _, w := range rec.snapshot() {
		w.mu.Lock()
		across := w.visibleOnAllWorkspaces
		w.mu.Unlock()
		if across {
			t.Fatalf("SetAcrossSpaces(false) 后活跃窗口仍为跨空间状态")
		}
	}
	_, err = mgr.PinClipItem(context.Background(), domain.ClipItem{
		ID:          99,
		ContentType: domain.ContentTypeCode,
		Title:       "snippet.go",
		ContentText: "fmt.Println(\"hello\")",
	}, domain.PinWindowOptions{})
	if err != nil {
		t.Fatalf("PinClipItem 代码片段失败: %v", err)
	}
	newWin := rec.last()
	newWin.mu.Lock()
	newAcross := newWin.visibleOnAllWorkspaces
	newWin.mu.Unlock()
	if newAcross {
		t.Fatalf("SetAcrossSpaces(false) 后新建贴图应默认继承 false")
	}
	if len(spacesCalls) < 4 {
		t.Fatalf("期望 SpacesConfigurator 在创建与更新时被持续调用，实际调用 %d 次", len(spacesCalls))
	}

	// 5. 触发回调钩子与主题热切换。
	mgr.triggerEdit(imgPin.PinID)
	mgr.triggerCopy(imgPin.PinID)
	if editCalled.Load() != 1 || copyCalled.Load() != 1 {
		t.Fatalf("期望 OnEdit=1、OnCopy=1，实际 edit=%d copy=%d", editCalled.Load(), copyCalled.Load())
	}
	mgr.RefreshTheme(theme.SmokedAmber)
	mgr.mu.Lock()
	gotThemeID := mgr.pins[imgPin.PinID].viewState.Theme.Peek().ID
	mgr.mu.Unlock()
	if gotThemeID != theme.SmokedAmber.ID {
		t.Fatalf("RefreshTheme 后期望主题 %q，实际 %q", theme.SmokedAmber.ID, gotThemeID)
	}
}

/**
 * TestPinViewInteractionsWithTester 使用 ui.NewTester 验证贴图无边框视图交互：
 * 悬停浮现精简操作微条、点击编辑/复制/关闭、滚轮缩放与 900ms 提示显隐、Option+滚轮调透明度、
 * 边缘热区拖拽、双击关闭与 Esc 关闭，并严格断言 len(tt.Untracked()) == 0。
 */
func TestPinViewInteractionsWithTester(t *testing.T) {
	pngBytes := makeTestPNG(t, 320, 200, color.RGBA{R: 201, G: 138, B: 44, A: 255})
	bmp, err := ui.DecodeBitmap(pngBytes)
	if err != nil {
		t.Fatalf("DecodeBitmap 失败: %v", err)
	}

	var editCount, copyCount, closeCount int
	var resizeCalls []ResizeHandle

	state := NewPinViewState(PinViewInit{
		PinID:       "pin-view-1",
		ContentType: domain.ContentTypeImage,
		Title:       "测试贴图",
		Bitmap:      bmp,
		Scale:       1.0,
		Opacity:     1.0,
		Theme:       theme.WarmJadeAmber,
	})

	actions := PinViewActions{
		ZoomHintDuration: 900 * time.Millisecond,
		OnEdit:           func() { editCount++ },
		OnCopy:           func() { copyCount++ },
		OnClose:          func() { closeCount++ },
		OnWheelZoom: func(deltaY float32) (float64, bool) {
			dir := wheelDirection(deltaY)
			next := ClampScale(math.Round((state.Scale.Peek()+float64(dir)*ZoomWheelStep)*100) / 100)
			return next, true
		},
		OnWheelOpacity: func(deltaY float32) (float64, bool) {
			dir := wheelDirection(deltaY)
			next := ClampOpacity(math.Round((state.Opacity.Peek()+float64(dir)*OpacityWheelStep)*100) / 100)
			return next, true
		},
		OnResizeDrag: func(handle ResizeHandle, dx, dy float64) {
			resizeCalls = append(resizeCalls, handle)
		},
	}

	tt := ui.NewTester(PinView(state, actions), 320, 200)
	defer tt.Close()

	// 初始未悬停时不显示操作微条，也无缩放百分比提示。
	if tt.HasText("编辑") || tt.HasText("复制") || tt.HasText("关闭") {
		t.Fatalf("未悬停时不应显示悬浮操作微条")
	}
	if _, ok := tt.Find("缩放比例"); ok {
		t.Fatalf("初始状态下不应显示缩放百分比提示")
	}

	// 1. 悬停后浮现精简单行操作微条，点击「编辑」「复制」「关闭」。
	tt.MoveTo(ui.Point{X: 160, Y: 100})
	if !tt.HasText("编辑") || !tt.HasText("复制") || !tt.HasText("关闭") {
		t.Fatalf("悬停后应显示「编辑 · 复制 · 关闭」微条")
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("点击「编辑」失败: %v", err)
	}
	if err := tt.Click("复制"); err != nil {
		t.Fatalf("点击「复制」失败: %v", err)
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("点击「关闭」失败: %v", err)
	}
	if editCount != 1 || copyCount != 1 || closeCount != 1 {
		t.Fatalf("期望 edit=1 copy=1 close=1，实际 edit=%d copy=%d close=%d", editCount, copyCount, closeCount)
	}

	// 2. 按 Esc 触发关闭。
	tt.Key(0, ui.KeyEscape)
	if closeCount != 2 {
		t.Fatalf("按 Esc 后期望 closeCount=2，实际 %d", closeCount)
	}

	// 3. 双击贴图内容区触发关闭。
	tt.PressButton(ui.Point{X: 160, Y: 90}, 0, 2)
	tt.ReleaseButton(ui.Point{X: 160, Y: 90}, 0)
	if closeCount != 3 {
		t.Fatalf("双击贴图内容区后期望 closeCount=3，实际 %d", closeCount)
	}

	// 4. 普通滚轮缩放：左上角显示 "110%"，推进 900ms 后自动消失。
	tt.SendScroll(ui.Point{X: 160, Y: 100}, ui.ScrollEvent{DY: 40})
	if !tt.HasText("110%") {
		t.Fatalf("滚轮放大后左上角应显示 110%% 缩放提示，实际 ZoomHint=%q", state.ZoomHint.Peek())
	}
	tt.Advance(950 * time.Millisecond)
	if tt.HasText("110%") || state.ZoomHint.Peek() != "" {
		t.Fatalf("推进 950ms 后缩放提示应自动隐藏，实际 ZoomHint=%q", state.ZoomHint.Peek())
	}

	// 5. 按住 Option（Alt）+ 滚轮调节不透明度。
	tt.SendScroll(ui.Point{X: 160, Y: 100}, ui.ScrollEvent{DY: -40, Mods: ui.Alt})
	if math.Abs(state.Opacity.Peek()-0.95) > 1e-9 {
		t.Fatalf("Option+滚轮向下后期望透明度 0.95，实际 %.4f", state.Opacity.Peek())
	}

	// 6. 拖拽右下角隐藏缩放热区触发 OnResizeDrag。
	tt.Drag(ui.Point{X: 318, Y: 198}, ui.Point{X: 300, Y: 180})
	if len(resizeCalls) == 0 || resizeCalls[0] != ResizeBottomRight {
		t.Fatalf("拖拽右下角热区应触发 ResizeBottomRight，实际记录: %v", resizeCalls)
	}

	// 7. 切换深色主题与穿透提示不产生响应式泄漏。
	state.Theme.Set(theme.PineInkSage)
	state.ClickThrough.Set(true)
	tt.Frame()
	if !tt.HasText("穿透对照") {
		t.Fatalf("开启 ClickThrough 后应展示轻量「穿透对照」提示")
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestPinViewStickyNoteCardsWithTester 验证文本与色值便利贴卡片视图渲染及零 Untracked 断言。
 */
func TestPinViewStickyNoteCardsWithTester(t *testing.T) {
	state := NewPinViewState(PinViewInit{
		PinID:       "pin-note-1",
		ContentType: domain.ContentTypeColor,
		Title:       "#C98A2C",
		ContentText: "#C98A2C",
		SourceApp:   "Figma",
		Theme:       theme.IceMistIndigo,
	})

	tt := ui.NewTester(PinView(state, PinViewActions{}), 280, 180)
	defer tt.Close()

	if !tt.HasText("#C98A2C") {
		t.Fatalf("色值便利贴应显示 HEX 色值文案")
	}

	// 动态切换为代码便利贴，验证视图响应式更新。
	state.ContentType.Set(domain.ContentTypeCode)
	state.Title.Set("main.go")
	state.ContentText.Set("func main() {}")
	tt.Frame()

	if !tt.HasText("main.go") || !tt.HasText("func main() {}") {
		t.Fatalf("代码便利贴应正确渲染标题与正文")
	}

	assertNoReactiveLeaks(t, tt)
}
