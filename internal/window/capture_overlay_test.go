/**
 * @file internal/window/capture_overlay_test.go
 * @description 多屏捕获叠加窗控制器、延时截图倒计时胶囊控制器与二级毛玻璃浮窗辅助函数的无 GUI 单元测试。
 * 覆盖多屏（Retina 2x 主屏 + 1x 副屏 + 负坐标副屏）定位、无 FullScreen 红线、PromoteOverlayWindow 提级、
 * 重复打开替换旧窗、同步 delegate 重入无死锁、右上角安全边距定位以及高并发竞态验证。
 */
package window

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/** 编译期断言 maccapture.FakeCapturer.PromoteOverlayWindow 满足 OverlayPromoter 签名。 */
var _ OverlayPromoter = (*maccapture.FakeCapturer)(nil).PromoteOverlayWindow

/**
 * 线程安全的叠加窗测试替身，支持模拟同步 OnClose delegate 回调与可选底层 *mygo.Window 暴露。
 */
type overlayMockWindow struct {
	mu                sync.Mutex
	opts              mygo.WindowOptions
	rawWin            *mygo.Window
	visible           bool
	showCount         int
	showInactiveCount int
	focusCount        int
	hideCount         int
	destroyCount      int
	updateCount       int
	syncCloseOnDest   bool
	onClose           func(quitting bool) bool
}

func (m *overlayMockWindow) MyGoWindow() *mygo.Window {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rawWin
}

func (m *overlayMockWindow) Show() {
	m.mu.Lock()
	m.visible = true
	m.showCount++
	m.mu.Unlock()
}

func (m *overlayMockWindow) ShowInactive() {
	m.mu.Lock()
	m.visible = true
	m.showInactiveCount++
	m.mu.Unlock()
}

func (m *overlayMockWindow) Hide() {
	m.mu.Lock()
	m.visible = false
	m.hideCount++
	m.mu.Unlock()
}

func (m *overlayMockWindow) Focus() {
	m.mu.Lock()
	m.focusCount++
	m.mu.Unlock()
}

func (m *overlayMockWindow) IsVisible() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.visible
}

func (m *overlayMockWindow) Bounds() Rect {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, y := 0, 0
	if m.opts.Position != nil {
		x, y = m.opts.Position.X, m.opts.Position.Y
	}
	return Rect{X: x, Y: y, Width: m.opts.Width, Height: m.opts.Height}
}

func (m *overlayMockWindow) SetBounds(r Rect) {
	m.mu.Lock()
	m.opts.Position = &mygo.Point{X: r.X, Y: r.Y}
	m.opts.Width = r.Width
	m.opts.Height = r.Height
	m.mu.Unlock()
}

func (m *overlayMockWindow) SetMinimumSize(w, h int) {
	m.mu.Lock()
	m.opts.MinWidth, m.opts.MinHeight = w, h
	m.mu.Unlock()
}

func (m *overlayMockWindow) SetMaximumSize(w, h int) {
	m.mu.Lock()
	m.opts.MaxWidth, m.opts.MaxHeight = w, h
	m.mu.Unlock()
}

func (m *overlayMockWindow) SetOpacity(v float64) {
	m.mu.Lock()
	m.opts.Opacity = v
	m.mu.Unlock()
}

func (m *overlayMockWindow) SetContentProtection(v bool) {
	m.mu.Lock()
	m.opts.ContentProtection = v
	m.mu.Unlock()
}

func (m *overlayMockWindow) SetAlwaysOnTop(v bool) {
	m.mu.Lock()
	m.opts.AlwaysOnTop = v
	m.mu.Unlock()
}

func (m *overlayMockWindow) SetVibrancy(v mygo.Vibrancy) {
	m.mu.Lock()
	m.opts.Vibrancy = v
	m.mu.Unlock()
}

func (m *overlayMockWindow) OnMove(fn func()) func()   { return func() {} }
func (m *overlayMockWindow) OnResize(fn func()) func() { return func() {} }
func (m *overlayMockWindow) OnBlur(fn func()) func()   { return func() {} }

func (m *overlayMockWindow) OnClose(fn func(quitting bool) bool) func() {
	m.mu.Lock()
	m.onClose = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.onClose = nil
		m.mu.Unlock()
	}
}

func (m *overlayMockWindow) Update(fn func()) {
	m.mu.Lock()
	m.updateCount++
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (m *overlayMockWindow) Destroy() {
	m.mu.Lock()
	m.visible = false
	m.destroyCount++
	syncClose := m.syncCloseOnDest
	cb := m.onClose
	m.mu.Unlock()
	if syncClose && cb != nil {
		cb(false)
	}
}

func (m *overlayMockWindow) triggerNativeClose() {
	m.mu.Lock()
	cb := m.onClose
	m.mu.Unlock()
	if cb != nil {
		cb(false)
	}
}

/**
 * 线程安全的前台焦点恢复器测试替身。
 */
type threadSafeFocusRestorer struct {
	captured atomic.Int32
	restored atomic.Int32
}

func (f *threadSafeFocusRestorer) CaptureFrontmostApp() { f.captured.Add(1) }
func (f *threadSafeFocusRestorer) RestoreFrontmostApp() { f.restored.Add(1) }

/**
 * 构造测试用的三屏组合：Retina 2x 主屏 + 1x 右侧外接副屏 + 负坐标左侧外接副屏。
 */
func testMultiDisplayInfos() (primary, right1x, leftNeg maccapture.DisplayInfo) {
	primary = maccapture.DisplayInfo{
		DisplayID:     "1",
		Label:         "Built-in Retina Display",
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 1440, Height: 900},
		PixelWidth:    2880,
		PixelHeight:   1800,
		ScaleFactor:   2.0,
		IsPrimary:     true,
		IsInternal:    true,
	}
	right1x = maccapture.DisplayInfo{
		DisplayID:     "2",
		Label:         "External 1080p",
		LogicalBounds: maccapture.ScreenRect{X: 1440, Y: 0, Width: 1920, Height: 1080},
		PixelWidth:    1920,
		PixelHeight:   1080,
		ScaleFactor:   1.0,
		IsPrimary:     false,
		IsInternal:    false,
	}
	leftNeg = maccapture.DisplayInfo{
		DisplayID:     "3",
		Label:         "External 1440p Left",
		LogicalBounds: maccapture.ScreenRect{X: -2560, Y: -200, Width: 2560, Height: 1440},
		PixelWidth:    5120,
		PixelHeight:   2880,
		ScaleFactor:   2.0,
		IsPrimary:     false,
		IsInternal:    false,
	}
	return primary, right1x, leftNeg
}

func TestCaptureOverlayMultiDisplayPromoteAndLifecycle(t *testing.T) {
	primary, right1x, leftNeg := testMultiDisplayInfos()

	var created []*overlayMockWindow
	var promotedWins []*mygo.Window
	var promotedBounds []maccapture.ScreenRect
	focus := &threadSafeFocusRestorer{}
	var closedCount atomic.Int32

	var ctrl *CaptureOverlayController
	ctrl = NewCaptureOverlayController(CaptureOverlayOptions{
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			w := &overlayMockWindow{
				opts:            opts,
				rawWin:          new(mygo.Window),
				syncCloseOnDest: true,
			}
			created = append(created, w)
			return w
		},
		OverlayPromoter: func(win *mygo.Window, bounds maccapture.ScreenRect) error {
			promotedWins = append(promotedWins, win)
			promotedBounds = append(promotedBounds, bounds)
			return nil
		},
		FocusRestorer: focus,
		OnClosed: func() {
			// 在回调中重入读取状态，验证不会产生锁重入死锁。
			if ctrl.IsOpen() {
				t.Errorf("OnClosed 触发时控制器应已处于关闭状态")
			}
			closedCount.Add(1)
		},
	})

	// 1. 校验三屏 WindowOptionsForDisplay 精确逻辑坐标与严格非 FullScreen 标志。
	displays := []maccapture.DisplayInfo{primary, right1x, leftNeg}
	for _, d := range displays {
		opts := ctrl.WindowOptionsForDisplay(d, nil)
		pkgOpts := WindowOptionsForDisplay(d, nil)
		if opts.Position == nil || pkgOpts.Position == nil {
			t.Fatalf("显示器 %s 必须显式设置 Position 以防主屏 (0,0) 被居中", d.DisplayID)
		}
		wantX := int(math.Round(d.LogicalBounds.X))
		wantY := int(math.Round(d.LogicalBounds.Y))
		wantW := int(math.Round(d.LogicalBounds.Width))
		wantH := int(math.Round(d.LogicalBounds.Height))
		if opts.Position.X != wantX || opts.Position.Y != wantY || opts.Width != wantW || opts.Height != wantH {
			t.Fatalf("显示器 %s 边界不匹配：got pos=(%d,%d) size=%dx%d, want pos=(%d,%d) size=%dx%d",
				d.DisplayID, opts.Position.X, opts.Position.Y, opts.Width, opts.Height, wantX, wantY, wantW, wantH)
		}
		if opts.FullScreen {
			t.Fatalf("显示器 %s 严禁设置 FullScreen: true", d.DisplayID)
		}
		if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || !opts.DisableShadow ||
			!opts.DisableMove || !opts.DisableResize || !opts.DisableMinimize ||
			!opts.DisableMaximize || !opts.DisableFullScreen || !opts.Panel || !opts.SkipTaskbar {
			t.Fatalf("显示器 %s 叠加窗关键标志位缺失：%+v", d.DisplayID, opts)
		}
		if opts.CornerRadius != 0 {
			t.Fatalf("叠加窗圆角应为 0，实际为 %d", opts.CornerRadius)
		}
	}

	// 2. 依次在三块屏幕上打开叠加窗，校验每次均提级且重复打开自动销毁旧窗。
	for i, d := range displays {
		if err := ctrl.OpenForDisplay(d, nil); err != nil {
			t.Fatalf("在显示器 %s 上打开叠加窗失败：%v", d.DisplayID, err)
		}
		if !ctrl.IsOpen() {
			t.Fatalf("OpenForDisplay 后 IsOpen 应为 true")
		}
		active, ok := ctrl.ActiveDisplay()
		if !ok || active.DisplayID != d.DisplayID {
			t.Fatalf("ActiveDisplay 不匹配：got=(%+v, %v), want=%s", active, ok, d.DisplayID)
		}
		cur := created[i]
		if cur.showCount != 1 || cur.focusCount != 1 {
			t.Fatalf("叠加窗应显示并聚焦各 1 次：show=%d focus=%d", cur.showCount, cur.focusCount)
		}
		if promotedWins[i] != cur.rawWin || promotedBounds[i] != d.LogicalBounds {
			t.Fatalf("PromoteOverlayWindow 入参不匹配：win=%p/%p bounds=%+v/%+v",
				promotedWins[i], cur.rawWin, promotedBounds[i], d.LogicalBounds)
		}
		if i > 0 && created[i-1].destroyCount != 1 {
			t.Fatalf("重复打开新叠加窗前必须销毁旧窗：prev destroyCount=%d", created[i-1].destroyCount)
		}
	}

	// 重复跨屏替换期间应仅捕获一次原前台焦点，且不提前触发 OnClosed。
	if got := focus.captured.Load(); got != 1 {
		t.Fatalf("期望仅在首次打开时记录前台焦点 1 次，实际 %d", got)
	}
	if got := closedCount.Load(); got != 0 {
		t.Fatalf("替换旧叠加窗不应提前触发 OnClosed，实际 %d", got)
	}

	// 3. 测试 UpdateUI 线程安全投递。
	var updated bool
	ctrl.UpdateUI(func() { updated = true })
	if !updated || created[2].updateCount != 1 {
		t.Fatalf("UpdateUI 未正常派发：updated=%v count=%d", updated, created[2].updateCount)
	}

	// 4. 关闭叠加窗：销毁当前窗、重置状态、归还原前台焦点并回调 OnClosed 一次。
	ctrl.Close()
	if ctrl.IsOpen() {
		t.Fatalf("Close 后 IsOpen 应为 false")
	}
	if _, ok := ctrl.ActiveDisplay(); ok {
		t.Fatalf("Close 后 ActiveDisplay 应返回 false")
	}
	if created[2].destroyCount != 1 {
		t.Fatalf("Close 应销毁当前活跃窗口 1 次，实际 %d", created[2].destroyCount)
	}
	if got := focus.restored.Load(); got != 1 {
		t.Fatalf("Close 应归还原前台焦点 1 次，实际 %d", got)
	}
	if got := closedCount.Load(); got != 1 {
		t.Fatalf("Close 应触发 OnClosed 1 次，实际 %d", got)
	}

	// 重复 Close 幂等且不重复触发回调；关闭后 UpdateUI 安全忽略。
	ctrl.Close()
	updated = false
	ctrl.UpdateUI(func() { updated = true })
	if updated || closedCount.Load() != 1 || focus.restored.Load() != 1 {
		t.Fatalf("重复 Close 或关闭后 UpdateUI 行为异常：updated=%v closed=%d restored=%d",
			updated, closedCount.Load(), focus.restored.Load())
	}
}

func TestCaptureOverlayValidationPromoteFailureAndNativeClose(t *testing.T) {
	primary, _, _ := testMultiDisplayInfos()

	t.Run("非法显示器边界返回ErrInvalidArgument", func(t *testing.T) {
		calledFactory := false
		ctrl := NewCaptureOverlayController(CaptureOverlayOptions{
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				calledFactory = true
				return &overlayMockWindow{opts: opts}
			},
		})
		badCases := []maccapture.DisplayInfo{
			{DisplayID: "zero", LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 0, Height: 900}},
			{DisplayID: "neg", LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: 1440, Height: -1}},
			{DisplayID: "nan", LogicalBounds: maccapture.ScreenRect{X: math.NaN(), Y: 0, Width: 1440, Height: 900}},
		}
		for _, bad := range badCases {
			err := ctrl.OpenForDisplay(bad, nil)
			if !errors.Is(err, maccapture.ErrInvalidArgument) {
				t.Fatalf("期望 %s 返回 ErrInvalidArgument，实际 %v", bad.DisplayID, err)
			}
		}
		if calledFactory {
			t.Fatalf("非法边界不应触发窗口创建")
		}
	})

	t.Run("PromoteOverlayWindow失败时安全回滚并销毁窗口", func(t *testing.T) {
		boom := errors.New("promote failed")
		var created *overlayMockWindow
		focus := &threadSafeFocusRestorer{}

		ctrl := NewCaptureOverlayController(CaptureOverlayOptions{
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				created = &overlayMockWindow{opts: opts, rawWin: new(mygo.Window)}
				return created
			},
			OverlayPromoter: func(_ *mygo.Window, _ maccapture.ScreenRect) error {
				return boom
			},
			FocusRestorer: focus,
		})

		err := ctrl.OpenForDisplay(primary, nil)
		if !errors.Is(err, boom) {
			t.Fatalf("期望返回提级错误 boom，实际 %v", err)
		}
		if ctrl.IsOpen() {
			t.Fatalf("提级失败后控制器不应处于打开态")
		}
		if created == nil || created.destroyCount != 1 {
			t.Fatalf("提级失败后应立即销毁已创建窗口")
		}
		if focus.captured.Load() != 1 || focus.restored.Load() != 1 {
			t.Fatalf("提级失败后应归还已捕获的前台焦点：captured=%d restored=%d",
				focus.captured.Load(), focus.restored.Load())
		}
	})

	t.Run("无底层MyGoWindow时跳过提级且原生关闭同步复位", func(t *testing.T) {
		var created *overlayMockWindow
		promoterCalled := false
		var closed int

		ctrl := NewCaptureOverlayController(CaptureOverlayOptions{
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				created = &overlayMockWindow{opts: opts, rawWin: nil}
				return created
			},
			OverlayPromoter: func(_ *mygo.Window, _ maccapture.ScreenRect) error {
				promoterCalled = true
				return nil
			},
			OnClosed: func() { closed++ },
		})

		if err := ctrl.OpenForDisplay(primary, nil); err != nil {
			t.Fatalf("OpenForDisplay 失败：%v", err)
		}
		if promoterCalled {
			t.Fatalf("底层无真实 *mygo.Window 时不应调用 OverlayPromoter")
		}

		// 模拟系统/用户直接关闭叠加窗。
		created.triggerNativeClose()
		if ctrl.IsOpen() || closed != 1 {
			t.Fatalf("原生关闭后应复位状态并触发 OnClosed 1 次：open=%v closed=%d", ctrl.IsOpen(), closed)
		}
	})

	t.Run("跨屏重开提级失败时归还原焦点并触发OnClosed", func(t *testing.T) {
		_, right1x, _ := testMultiDisplayInfos()
		boom := errors.New("second promote failed")
		focus := &threadSafeFocusRestorer{}
		var closed int
		calls := 0

		ctrl := NewCaptureOverlayController(CaptureOverlayOptions{
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				return &overlayMockWindow{opts: opts, rawWin: new(mygo.Window)}
			},
			OverlayPromoter: func(_ *mygo.Window, _ maccapture.ScreenRect) error {
				calls++
				if calls == 2 {
					return boom
				}
				return nil
			},
			FocusRestorer: focus,
			OnClosed:      func() { closed++ },
		})

		if err := ctrl.OpenForDisplay(primary, nil); err != nil {
			t.Fatalf("首次打开应成功：%v", err)
		}
		if err := ctrl.OpenForDisplay(right1x, nil); !errors.Is(err, boom) {
			t.Fatalf("第二次打开应返回提级错误：%v", err)
		}
		if ctrl.IsOpen() || focus.captured.Load() != 1 || focus.restored.Load() != 1 || closed != 1 {
			t.Fatalf("跨屏重开失败后状态未清理干净：open=%v captured=%d restored=%d closed=%d",
				ctrl.IsOpen(), focus.captured.Load(), focus.restored.Load(), closed)
		}
	})
}

func TestCountdownOverlayBoundsAndLifecycle(t *testing.T) {
	primary, right1x, leftNeg := testMultiDisplayInfos()

	// 1. 校验三屏右上角安全边界定位（距顶 48px、距右 24px）。
	cases := []struct {
		name    string
		display maccapture.DisplayInfo
		w, h    int
		want    Rect
	}{
		{
			name:    "Retina2x主屏右上角定位",
			display: primary,
			w:       168,
			h:       48,
			want:    Rect{X: 1440 - 24 - 168, Y: 48, Width: 168, Height: 48},
		},
		{
			name:    "1x右侧外接副屏右上角定位",
			display: right1x,
			w:       168,
			h:       48,
			want:    Rect{X: 1440 + 1920 - 24 - 168, Y: 48, Width: 168, Height: 48},
		},
		{
			name:    "负坐标左侧外接副屏右上角定位",
			display: leftNeg,
			w:       0, // 零值回退至默认 168x48
			h:       0,
			want:    Rect{X: -2560 + 2560 - 24 - 168, Y: -200 + 48, Width: 168, Height: 48},
		},
		{
			name: "极小屏自动钳制不越出左顶边",
			display: maccapture.DisplayInfo{
				DisplayID:     "tiny",
				LogicalBounds: maccapture.ScreenRect{X: 100, Y: 50, Width: 140, Height: 60},
			},
			w:    168,
			h:    48,
			want: Rect{X: 100, Y: 62, Width: 168, Height: 48},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeCountdownBounds(tc.display, tc.w, tc.h)
			if got != tc.want {
				t.Fatalf("ComputeCountdownBounds 不匹配：got=%+v want=%+v", got, tc.want)
			}
		})
	}

	// 2. 校验胶囊小窗配置参数、显隐开关、替换旧窗、UpdateUI 与 OnClosed。
	var created []*overlayMockWindow
	var closedCount atomic.Int32
	ctrl := NewCountdownOverlayController(CountdownOverlayOptions{
		WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
			w := &overlayMockWindow{opts: opts, syncCloseOnDest: true}
			created = append(created, w)
			return w
		},
		OnClosed: func() { closedCount.Add(1) },
	})

	if b := ctrl.ComputeCountdownBounds(primary, 168, 48); b != (Rect{X: 1248, Y: 48, Width: 168, Height: 48}) {
		t.Fatalf("控制器方法 ComputeCountdownBounds 结果异常：%+v", b)
	}

	ctrl.Show(primary, nil)
	if !ctrl.IsOpen() {
		t.Fatalf("Show 后倒计时胶囊应处于打开状态")
	}
	if len(created) != 1 {
		t.Fatalf("期望创建 1 个胶囊窗口，实际 %d", len(created))
	}
	wOpts := created[0].opts
	if wOpts.Width != 168 || wOpts.Height != 48 || wOpts.CornerRadius != 24 {
		t.Fatalf("胶囊尺寸或圆角不符合规范：%+v", wOpts)
	}
	if wOpts.Position == nil || wOpts.Position.X != 1248 || wOpts.Position.Y != 48 {
		t.Fatalf("胶囊定位不符合右上角安全边距：%+v", wOpts.Position)
	}
	if !wOpts.Frameless || !wOpts.Transparent || !wOpts.AlwaysOnTop || !wOpts.Panel ||
		!wOpts.DisableMove || !wOpts.DisableResize || !wOpts.DisableFocus || !wOpts.ContentProtection ||
		wOpts.Vibrancy != mygo.VibrancyHUD || wOpts.FullScreen {
		t.Fatalf("胶囊关键窗口参数不符合规范：%+v", wOpts)
	}
	if created[0].showInactiveCount != 1 {
		t.Fatalf("倒计时胶囊应通过 ShowInactive 展示以避免抢占菜单焦点，实际 %d", created[0].showInactiveCount)
	}

	// 线程安全更新倒计时 UI。
	var tickApplied bool
	ctrl.UpdateUI(func() { tickApplied = true })
	if !tickApplied || created[0].updateCount != 1 {
		t.Fatalf("倒计时 UpdateUI 未派发：applied=%v count=%d", tickApplied, created[0].updateCount)
	}

	// 再次 Show 应先安全销毁旧胶囊。
	ctrl.Show(leftNeg, nil)
	if len(created) != 2 || created[0].destroyCount != 1 {
		t.Fatalf("重复 Show 应销毁旧胶囊窗口：len=%d oldDestroy=%d", len(created), created[0].destroyCount)
	}
	if created[1].opts.Position.X != -192 || created[1].opts.Position.Y != -152 {
		t.Fatalf("负坐标副屏胶囊位置异常：%+v", created[1].opts.Position)
	}

	ctrl.Close()
	if ctrl.IsOpen() || created[1].destroyCount != 1 || closedCount.Load() != 1 {
		t.Fatalf("Close 后状态异常：open=%v destroy=%d closed=%d",
			ctrl.IsOpen(), created[1].destroyCount, closedCount.Load())
	}

	// 重复 Close 幂等且关闭后 UpdateUI 安全忽略。
	ctrl.Close()
	tickApplied = false
	ctrl.UpdateUI(func() { tickApplied = true })
	if tickApplied || closedCount.Load() != 1 {
		t.Fatalf("关闭后 UpdateUI 或重复 Close 行为异常：applied=%v closed=%d", tickApplied, closedCount.Load())
	}
}

func TestNewFloatingSheetOptions(t *testing.T) {
	t.Run("标准OCR与二次标注浮窗参数", func(t *testing.T) {
		opts := NewFloatingSheetOptions("离线 OCR 结果", 680, 520, 480, 360, mygo.VibrancySheet, nil)
		if opts.Title != "离线 OCR 结果" {
			t.Fatalf("Title 不匹配：%q", opts.Title)
		}
		if opts.Width != 680 || opts.Height != 520 || opts.MinWidth != 480 || opts.MinHeight != 360 {
			t.Fatalf("尺寸参数不匹配：%+v", opts)
		}
		if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || !opts.DisableFullScreen || opts.FullScreen {
			t.Fatalf("无边框置顶标志位不符合规范：%+v", opts)
		}
		if opts.CornerRadius != DefaultFloatingSheetCornerRadius {
			t.Fatalf("圆角期望 %d，实际 %d", DefaultFloatingSheetCornerRadius, opts.CornerRadius)
		}
		if opts.Vibrancy != mygo.VibrancySheet {
			t.Fatalf("材质期望 VibrancySheet，实际 %q", opts.Vibrancy)
		}
	})

	t.Run("零值与下限越界回退安全默认值", func(t *testing.T) {
		opts := NewFloatingSheetOptions("", 200, 0, 420, -10, mygo.VibrancyNone, nil)
		if opts.Title != DefaultFloatingSheetTitle {
			t.Fatalf("默认标题期望 %q，实际 %q", DefaultFloatingSheetTitle, opts.Title)
		}
		if opts.Width != 420 {
			t.Fatalf("宽度小于 MinWidth 时应抬升至 420，实际 %d", opts.Width)
		}
		if opts.Height != DefaultFloatingSheetHeight {
			t.Fatalf("零高度应回退至 %d，实际 %d", DefaultFloatingSheetHeight, opts.Height)
		}
		if opts.MinHeight != 0 {
			t.Fatalf("负 MinHeight 应归零，实际 %d", opts.MinHeight)
		}
		if opts.Vibrancy != DefaultFloatingSheetVibrancy {
			t.Fatalf("空材质应回退至 %q，实际 %q", DefaultFloatingSheetVibrancy, opts.Vibrancy)
		}
	})
}

func TestOverlayControllersConcurrentRaceSafety(t *testing.T) {
	primary, right1x, leftNeg := testMultiDisplayInfos()
	displays := []maccapture.DisplayInfo{primary, right1x, leftNeg}

	t.Run("CaptureOverlayController并发开关与UpdateUI竞态测试", func(t *testing.T) {
		var mu sync.Mutex
		var allWins []*overlayMockWindow
		var uiRuns atomic.Int64

		ctrl := NewCaptureOverlayController(CaptureOverlayOptions{
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				w := &overlayMockWindow{opts: opts, rawWin: new(mygo.Window), syncCloseOnDest: true}
				mu.Lock()
				allWins = append(allWins, w)
				mu.Unlock()
				return w
			},
			OverlayPromoter: func(_ *mygo.Window, _ maccapture.ScreenRect) error {
				return nil
			},
			FocusRestorer: &threadSafeFocusRestorer{},
		})

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					d := displays[(id+i)%len(displays)]
					switch i % 4 {
					case 0:
						if err := ctrl.OpenForDisplay(d, nil); err != nil {
							t.Errorf("并发 OpenForDisplay 意外出错：%v", err)
						}
					case 1:
						ctrl.UpdateUI(func() { uiRuns.Add(1) })
					case 2:
						_ = ctrl.IsOpen()
						_, _ = ctrl.ActiveDisplay()
					case 3:
						ctrl.Close()
					}
				}
			}(g)
		}
		wg.Wait()
		ctrl.Close()

		if ctrl.IsOpen() {
			t.Fatalf("最终 Close 后 CaptureOverlayController 必须处于关闭态")
		}
		mu.Lock()
		defer mu.Unlock()
		for idx, w := range allWins {
			w.mu.Lock()
			dCount := w.destroyCount
			w.mu.Unlock()
			if dCount == 0 {
				t.Fatalf("第 %d 个并发创建的捕获叠加窗未被销毁（存在窗口泄漏）", idx)
			}
		}
	})

	t.Run("CountdownOverlayController并发开关与UpdateUI竞态测试", func(t *testing.T) {
		var mu sync.Mutex
		var allWins []*overlayMockWindow
		var uiRuns atomic.Int64

		ctrl := NewCountdownOverlayController(CountdownOverlayOptions{
			WindowFactory: func(opts mygo.WindowOptions) NativeWindow {
				w := &overlayMockWindow{opts: opts, syncCloseOnDest: true}
				mu.Lock()
				allWins = append(allWins, w)
				mu.Unlock()
				return w
			},
		})

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					d := displays[(id+i)%len(displays)]
					switch i % 4 {
					case 0:
						ctrl.Show(d, nil)
					case 1:
						ctrl.UpdateUI(func() { uiRuns.Add(1) })
					case 2:
						_ = ctrl.IsOpen()
					case 3:
						ctrl.Close()
					}
				}
			}(g)
		}
		wg.Wait()
		ctrl.Close()

		if ctrl.IsOpen() {
			t.Fatalf("最终 Close 后 CountdownOverlayController 必须处于关闭态")
		}
		mu.Lock()
		defer mu.Unlock()
		for idx, w := range allWins {
			w.mu.Lock()
			dCount := w.destroyCount
			w.mu.Unlock()
			if dCount == 0 {
				t.Fatalf("第 %d 个并发创建的倒计时胶囊窗未被销毁（存在窗口泄漏）", idx)
			}
		}
	})
}

/**
 * TestCaptureOverlayOpensInactiveUntilFocused 验证画面冻结前的遮罩不抢键盘焦点，
 * 否则其他应用展开的菜单会在被截到之前消失。
 */
func TestCaptureOverlayOpensInactiveUntilFocused(t *testing.T) {
	primary, _, _ := testMultiDisplayInfos()
	win := &overlayMockWindow{}
	ctrl := NewCaptureOverlayController(CaptureOverlayOptions{WindowFactory: func(mygo.WindowOptions) NativeWindow { return win }})
	ctrl.Focus()
	if err := ctrl.OpenInactiveForDisplay(primary, nil); err != nil {
		t.Fatal(err)
	}
	if win.showInactiveCount != 1 || win.showCount != 0 || win.focusCount != 0 {
		t.Fatalf("应以非激活方式展示: inactive=%d show=%d focus=%d", win.showInactiveCount, win.showCount, win.focusCount)
	}
	ctrl.Focus()
	if win.focusCount != 1 {
		t.Fatalf("定格后应接管键盘焦点，实际 %d 次", win.focusCount)
	}
}
