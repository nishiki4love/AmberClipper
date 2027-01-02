/**
 * @file internal/window/scroll_capture.go
 * @description 滚动长截图全屏透明叠加窗控制器与局部输入区穿透排布计算。
 * 遵循 Product.md F-03 规范：使用无边框透明置顶 Panel 覆盖目标显示器（禁用 FullScreen 并开启 ContentProtection），
 * 进入滚动采集态后通过 Window.SetInputRegion 仅保留右侧/左侧 148px 实时预览侧边条与底部悬浮控制条接收点击，
 * 确保选区内部鼠标与滚轮事件完整穿透至底层目标窗口且界面自身绝不被截入拼接帧。
 */
package window

import (
	"fmt"
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

const (
	/** DefaultScrollOverlayTitle 为滚动长截图叠加窗默认标题（用于辅助功能与窗口标识）。 */
	DefaultScrollOverlayTitle = "AmberClipper Scroll Capture"
	/** ScrollPreviewStripWidth 为实时拼接预览侧边条标准宽度（DIP）。 */
	ScrollPreviewStripWidth = 148
	/** ScrollPreviewStripMinHeight 为实时预览侧边条最小高度（DIP）。 */
	ScrollPreviewStripMinHeight = 200
	/** ScrollPreviewStripMaxHeight 为实时预览侧边条最大高度（DIP）。 */
	ScrollPreviewStripMaxHeight = 520
	/** ScrollControlBarWidth 为控制条尚未排版时采用的估值（DIP），按最长的文案留足；排版后一律使用实测宽度。 */
	ScrollControlBarWidth = 460
	/** ScrollControlBarHeight 为底部圆角悬浮控制条标准高度（DIP）。 */
	ScrollControlBarHeight = 46
	/** ScrollHUDGap 为 HUD 部件与选区边缘之间的标准间距（DIP）。 */
	ScrollHUDGap = 12
	/** ScrollHUDSafeMargin 为 HUD 部件距显示器外缘的最小安全边距（DIP）。 */
	ScrollHUDSafeMargin = 12
)

/**
 * ScrollHUDLayout 描述滚动长截图期间预览侧边条与悬浮控制条在叠加窗局部坐标系（原点为显示器左上角）中的排布矩形。
 */
type ScrollHUDLayout struct {
	/** PreviewStrip 为 148px 宽实时拼接预览侧边条局部矩形。 */
	PreviewStrip Rect
	/** ControlBar 为底部 rounded-full 悬浮控制条局部矩形。 */
	ControlBar Rect
	/** PreviewOnLeft 为 true 表示右缘空间不足，预览条已自动翻转至选区左侧。 */
	PreviewOnLeft bool
	/** ControlAbove 为 true 表示底缘空间不足，控制条已自动翻转至选区上方。 */
	ControlAbove bool
}

/**
 * InputRegionRects 返回采集态需要保留鼠标响应的局部输入矩形切片（预览侧边条与悬浮控制条）。
 * @returns 窗口局部坐标矩形切片。
 */
func (l ScrollHUDLayout) InputRegionRects() []Rect {
	out := make([]Rect, 0, 2)
	if !l.PreviewStrip.Empty() {
		out = append(out, l.PreviewStrip)
	}
	if !l.ControlBar.Empty() {
		out = append(out, l.ControlBar)
	}
	return out
}

/** widthForLanguage 按界面语言选择控件宽度，中文为默认值。 */
func widthForLanguage(chinese, english int) int {
	if i18n.Locale() == "en" {
		return english
	}
	return chinese
}

/**
 * ComputeScrollHUDLayout 根据显示器逻辑尺寸与选区局部矩形，计算不越界且自动避让边缘的实时预览侧边条与悬浮控制条位置。
 * @param displayW 目标显示器逻辑宽度（DIP）。
 * @param displayH 目标显示器逻辑高度（DIP）。
 * @param localSel 选区相对于显示器左上角的局部矩形（DIP）。
 * @param barW 控制条内容的实测宽度（DIP），随语言与采集状态变化；非正值时采用 ScrollControlBarWidth。
 * @returns 计算完成的 ScrollHUDLayout。
 */
func ComputeScrollHUDLayout(displayW, displayH int, localSel Rect, barW int) ScrollHUDLayout {
	if displayW <= 0 {
		displayW = 1280
	}
	if displayH <= 0 {
		displayH = 800
	}

	margin := ScrollHUDSafeMargin
	gap := ScrollHUDGap

	// 1. 优先将 148px 预览侧边条置于选区右侧，空间不足时翻转至左侧并钳制在屏幕内。
	stripW := ScrollPreviewStripWidth
	stripH := clampInt(localSel.Height, ScrollPreviewStripMinHeight, ScrollPreviewStripMaxHeight)
	if maxAvailH := displayH - margin*2; maxAvailH > 0 && stripH > maxAvailH {
		stripH = maxAvailH
	}

	stripX := localSel.Right() + gap
	previewOnLeft := false
	if stripX+stripW > displayW-margin {
		leftCandidate := localSel.X - gap - stripW
		if leftCandidate >= margin {
			stripX = leftCandidate
			previewOnLeft = true
		} else {
			stripX = maxInt(margin, displayW-margin-stripW)
		}
	}
	stripY := clampInt(localSel.Y, margin, maxInt(margin, displayH-margin-stripH))

	// 2. 优先将悬浮控制条居中置于选区正下方，底缘空间不足时自动上翻至选区上方。
	if barW <= 0 {
		barW = ScrollControlBarWidth
	}
	if maxAvailW := displayW - margin*2; maxAvailW > 0 && barW > maxAvailW {
		barW = maxAvailW
	}
	barH := ScrollControlBarHeight
	barX := clampInt(localSel.X+(localSel.Width-barW)/2, margin, maxInt(margin, displayW-margin-barW))
	barY := localSel.Bottom() + gap
	controlAbove := false
	if barY+barH > displayH-margin {
		topCandidate := localSel.Y - gap - barH
		if topCandidate >= margin {
			barY = topCandidate
			controlAbove = true
		} else {
			barY = maxInt(margin, displayH-margin-barH)
		}
	}

	return ScrollHUDLayout{
		PreviewStrip:  Rect{X: stripX, Y: stripY, Width: stripW, Height: stripH},
		ControlBar:    Rect{X: barX, Y: barY, Width: barW, Height: barH},
		PreviewOnLeft: previewOnLeft,
		ControlAbove:  controlAbove,
	}
}

/**
 * ScrollCaptureOverlayOptions 配置滚动长截图全屏叠加窗控制器。
 */
type ScrollCaptureOverlayOptions struct {
	/** 窗口标题，留空默认使用 DefaultScrollOverlayTitle。 */
	Title string
	/** 自定义窗口工厂（测试时注入 mock，生产环境留空使用 mygoWindowFactory）。 */
	WindowFactory WindowFactory
	/** 可选的原生叠加窗层级提升函数。 */
	OverlayPromoter OverlayPromoter
	/** 可选的前台应用焦点恢复器。 */
	FocusRestorer FocusRestorer
	/** 叠加窗关闭销毁后的回调（总在锁外触发）。 */
	OnClosed func()
}

/**
 * ScrollCaptureOverlayController 管理滚动长截图无边框透明叠加窗及其局部穿透输入区生命周期。
 * 保证同一时刻最多存在一个活跃滚动叠加窗，全部原生调用均在释放互斥锁后执行。
 */
type ScrollCaptureOverlayController struct {
	mu            sync.Mutex
	title         string
	factory       WindowFactory
	promoter      OverlayPromoter
	focusRestorer FocusRestorer
	onClosed      func()
	win           NativeWindow
	display       maccapture.DisplayInfo
	open          bool
	focusCaptured bool
	inputRegion   []Rect
	gen           uint64
	cleanups      []func()
}

/**
 * NewScrollCaptureOverlayController 创建滚动长截图叠加窗控制器实例。
 * @param opts 控制器配置项。
 * @returns 初始化完成的控制器指针。
 */
func NewScrollCaptureOverlayController(opts ScrollCaptureOverlayOptions) *ScrollCaptureOverlayController {
	title := opts.Title
	if title == "" {
		title = DefaultScrollOverlayTitle
	}
	factory := opts.WindowFactory
	if factory == nil {
		factory = mygoWindowFactory
	}
	return &ScrollCaptureOverlayController{
		title:         title,
		factory:       factory,
		promoter:      opts.OverlayPromoter,
		focusRestorer: opts.FocusRestorer,
		onClosed:      opts.OnClosed,
	}
}

/**
 * WindowOptionsForDisplay 构造滚动长截图全屏叠加窗参数：
 * 禁用 FullScreen 避免空间动画延迟，开启 ContentProtection 杜绝自身 HUD 被截入拼接帧。
 * @param display 目标显示器信息。
 * @param content 滚动叠加窗原生 UI 内容。
 * @returns 完整 MyGo 窗口选项。
 */
func (c *ScrollCaptureOverlayController) WindowOptionsForDisplay(display maccapture.DisplayInfo, content mygo.Content) mygo.WindowOptions {
	c.mu.Lock()
	title := c.title
	c.mu.Unlock()
	return buildScrollCaptureOverlayOptions(title, display, content)
}

/**
 * OpenForDisplay 在目标显示器上打开滚动长截图透明叠加窗。
 * @param display 目标显示器信息。
 * @param content 叠加窗原生 UI 内容。
 * @returns 显示器边界非法、创建失败或提级失败时返回错误。
 */
func (c *ScrollCaptureOverlayController) OpenForDisplay(display maccapture.DisplayInfo, content mygo.Content) error {
	if err := validateScreenRect(display.LogicalBounds); err != nil {
		return err
	}

	c.mu.Lock()
	oldWin := c.win
	oldCleanups := c.cleanups
	wasOpen := c.open
	c.win = nil
	c.cleanups = nil
	c.open = false
	c.inputRegion = nil
	c.display = maccapture.DisplayInfo{}
	c.gen++
	myGen := c.gen
	title := c.title
	factory := c.factory
	promoter := c.promoter
	restorer := c.focusRestorer
	onClosed := c.onClosed
	needCaptureFocus := !c.focusCaptured && restorer != nil
	if needCaptureFocus {
		c.focusCaptured = true
	}
	c.mu.Unlock()

	runCleanups(oldCleanups)
	if oldWin != nil {
		oldWin.Destroy()
	}

	if needCaptureFocus {
		restorer.CaptureFrontmostApp()
	}

	rollbackFocus := func() {
		c.mu.Lock()
		needRestore := !c.open && c.focusCaptured && c.focusRestorer != nil
		if needRestore {
			c.focusCaptured = false
		}
		c.mu.Unlock()
		if needRestore {
			restorer.RestoreFrontmostApp()
		}
	}

	opts := buildScrollCaptureOverlayOptions(title, display, content)
	win := factory(opts)
	if win == nil {
		rollbackFocus()
		if wasOpen && onClosed != nil {
			onClosed()
		}
		return fmt.Errorf("%w: 滚动叠加窗工厂返回空实例", maccapture.ErrWindowInvalid)
	}

	var cleanups []func()
	if off := win.OnClose(func(_ bool) bool {
		c.closeByGen(myGen, false)
		return false
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	if promoter != nil {
		if rawWin := extractMyGoWindow(win); rawWin != nil {
			if err := promoter(rawWin, display.LogicalBounds); err != nil {
				runCleanups(cleanups)
				win.Destroy()
				rollbackFocus()
				if wasOpen && onClosed != nil {
					onClosed()
				}
				return err
			}
		}
	}

	c.mu.Lock()
	if c.gen != myGen {
		needRestore := !c.open && c.focusCaptured && c.focusRestorer != nil
		if needRestore {
			c.focusCaptured = false
		}
		c.mu.Unlock()
		runCleanups(cleanups)
		win.Destroy()
		if needRestore {
			restorer.RestoreFrontmostApp()
		}
		return nil
	}
	c.win = win
	c.display = display
	c.open = true
	c.cleanups = cleanups
	c.mu.Unlock()

	win.ShowInactive()
	return nil
}

/**
 * ApplyCaptureInputRegion 通过 SetInputRegion 仅对预览侧边条与悬浮控制条接收鼠标事件，
 * 使选区内部完全穿透给底层目标滚动窗口。区域必须取自界面实际排版的结果，否则看得见的按钮会点不到。
 * @param layout 界面当前采用的 HUD 布局。
 */
func (c *ScrollCaptureOverlayController) ApplyCaptureInputRegion(layout ScrollHUDLayout) {
	c.mu.Lock()
	win := c.win
	open := c.open
	rects := layout.InputRegionRects()
	c.inputRegion = append([]Rect(nil), rects...)
	c.mu.Unlock()

	if open && win != nil {
		applyNativeInputRegion(win, rects)
	}
}

/**
 * ClearInputRegion 恢复叠加窗全区域鼠标响应（例如退出穿透采集态时调用）。
 */
func (c *ScrollCaptureOverlayController) ClearInputRegion() {
	c.mu.Lock()
	win := c.win
	open := c.open
	c.inputRegion = nil
	c.mu.Unlock()

	if open && win != nil {
		applyNativeInputRegion(win, nil)
	}
}

/**
 * InputRegion 返回当前生效的局部穿透输入区副本，供单元测试与状态诊断使用。
 * @returns 当前输入矩形切片副本（nil 表示全窗口接收输入）。
 */
func (c *ScrollCaptureOverlayController) InputRegion() []Rect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inputRegion == nil {
		return nil
	}
	return append([]Rect(nil), c.inputRegion...)
}

/**
 * Close 关闭并销毁当前滚动叠加窗，归还前台焦点并触发 OnClosed 回调。
 */
func (c *ScrollCaptureOverlayController) Close() {
	c.mu.Lock()
	win := c.win
	cleanups := c.cleanups
	wasOpen := c.open
	restorer := c.focusRestorer
	onClosed := c.onClosed
	needRestoreFocus := c.focusCaptured && restorer != nil
	c.win = nil
	c.cleanups = nil
	c.open = false
	c.focusCaptured = false
	c.inputRegion = nil
	c.display = maccapture.DisplayInfo{}
	c.gen++
	c.mu.Unlock()

	runCleanups(cleanups)
	if win != nil {
		win.Destroy()
	}
	if needRestoreFocus {
		restorer.RestoreFrontmostApp()
	}
	if wasOpen && onClosed != nil {
		onClosed()
	}
}

/**
 * IsOpen 查询滚动长截图叠加窗当前是否处于打开状态。
 * @returns 打开状态返回 true。
 */
func (c *ScrollCaptureOverlayController) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open && c.win != nil
}

/**
 * UpdateUI 线程安全地将更新函数投递到滚动叠加窗 UI 主线程执行。
 * @param fn 在 UI 主线程执行的信号更新回调。
 */
func (c *ScrollCaptureOverlayController) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	win := c.win
	open := c.open
	c.mu.Unlock()
	if open && win != nil {
		win.Update(fn)
	}
}

func (c *ScrollCaptureOverlayController) closeByGen(targetGen uint64, destroyWin bool) {
	c.mu.Lock()
	if c.gen != targetGen || !c.open {
		c.mu.Unlock()
		return
	}
	win := c.win
	cleanups := c.cleanups
	restorer := c.focusRestorer
	onClosed := c.onClosed
	needRestoreFocus := c.focusCaptured && restorer != nil
	c.win = nil
	c.cleanups = nil
	c.open = false
	c.focusCaptured = false
	c.inputRegion = nil
	c.display = maccapture.DisplayInfo{}
	c.gen++
	c.mu.Unlock()

	runCleanups(cleanups)
	if destroyWin && win != nil {
		win.Destroy()
	}
	if needRestoreFocus {
		restorer.RestoreFrontmostApp()
	}
	if onClosed != nil {
		onClosed()
	}
}

func buildScrollCaptureOverlayOptions(title string, display maccapture.DisplayInfo, content mygo.Content) mygo.WindowOptions {
	if title == "" {
		title = DefaultScrollOverlayTitle
	}
	b := display.LogicalBounds
	pos := &mygo.Point{
		X: int(math.Round(b.X)),
		Y: int(math.Round(b.Y)),
	}
	return mygo.WindowOptions{
		Title:             title,
		Width:             int(math.Round(b.Width)),
		Height:            int(math.Round(b.Height)),
		Position:          pos,
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		AlwaysOnTop:       true,
		ContentProtection: true,
		DisableShadow:     true,
		DisableMove:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		FullScreen:        false,
		Panel:             true,
		SkipTaskbar:       true,
		CornerRadius:      0,
		Content:           content,
	}
}

func applyNativeInputRegion(win NativeWindow, rects []Rect) {
	var mygoRects []mygo.Rectangle
	if rects != nil {
		mygoRects = make([]mygo.Rectangle, len(rects))
		for i, r := range rects {
			mygoRects[i] = mygo.Rectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
		}
	}
	if setter, ok := win.(InputRegionSetter); ok {
		setter.SetInputRegion(mygoRects)
		return
	}
	if raw := extractMyGoWindow(win); raw != nil {
		raw.SetInputRegion(mygoRects)
	}
}
