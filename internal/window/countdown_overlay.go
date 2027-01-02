/**
 * @file internal/window/countdown_overlay.go
 * @description 延时截图倒计时胶囊小窗控制器。
 * 在光标所在显示器的右上角避让顶部菜单栏并留出安全呼吸边距，以无边框毛玻璃胶囊形态提示 3 秒/5 秒倒计时，
 * 全程不抢占焦点且开启内容保护，确保用户打开的右键菜单或下拉浮层不被关闭，也不会将胶囊自身截入画面。
 */
package window

import (
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * 延时截图倒计时胶囊小窗默认几何与边距常量（单位：逻辑像素 DIP）。
 */
const (
	/** 默认胶囊宽度。 */
	DefaultCountdownWidth = 168
	/** 英文界面的默认胶囊宽度，英文文案更长。 */
	DefaultCountdownWidthEnglish = 208
	/** 默认胶囊高度。 */
	DefaultCountdownHeight = 48
	/** 默认胶囊全圆角半径（高度的一半）。 */
	DefaultCountdownCornerRadius = 24
	/** 距目标显示器顶部安全边距，用于避让 macOS 菜单栏与刘海区域。 */
	DefaultCountdownTopMargin = 48
	/** 距目标显示器右侧安全呼吸边距。 */
	DefaultCountdownRightMargin = 24
	/** 默认窗口标题（仅用于辅助功能与调试标识）。 */
	DefaultCountdownTitle = "AmberClipper Countdown"
)

/**
 * CountdownOverlayOptions 配置延时截图倒计时胶囊小窗控制器。
 */
type CountdownOverlayOptions struct {
	/** 窗口标题，留空时默认使用 DefaultCountdownTitle。 */
	Title string
	/** 胶囊宽度（DIP），小于等于 0 时使用当前界面语言的默认宽度。 */
	Width int
	/** 胶囊高度（DIP），小于等于 0 时使用 DefaultCountdownHeight (48)。 */
	Height int
	/** 胶囊圆角半径（DIP），小于等于 0 时使用 DefaultCountdownCornerRadius (24)。 */
	CornerRadius int
	/** 原生毛玻璃材质，留空时默认使用 mygo.VibrancyHUD。 */
	Vibrancy mygo.Vibrancy
	/** 自定义窗口工厂（测试时注入 mock，生产环境留空默认使用 mygoWindowFactory）。 */
	WindowFactory WindowFactory
	/** 胶囊窗口关闭销毁后的可选回调（无锁执行）。 */
	OnClosed func()
}

/**
 * CountdownOverlayController 管理延时截图倒计时胶囊小窗的显隐与 UI 更新。
 * 保证同一时刻最多存在一个倒计时胶囊小窗，所有原生窗口操作均在释放互斥锁之后执行。
 */
type CountdownOverlayController struct {
	mu           sync.Mutex
	title        string
	width        int
	height       int
	cornerRadius int
	vibrancy     mygo.Vibrancy
	factory      WindowFactory
	onClosed     func()
	win          NativeWindow
	open         bool
	gen          uint64
	cleanups     []func()
}

/**
 * NewCountdownOverlayController 创建延时截图倒计时胶囊小窗控制器实例。
 * @param {CountdownOverlayOptions} opts 倒计时胶囊小窗配置项。
 * @returns {*CountdownOverlayController} 初始化完成的控制器实例。
 */
func NewCountdownOverlayController(opts CountdownOverlayOptions) *CountdownOverlayController {
	title := opts.Title
	if title == "" {
		title = DefaultCountdownTitle
	}
	height := opts.Height
	if height <= 0 {
		height = DefaultCountdownHeight
	}
	cornerRadius := opts.CornerRadius
	if cornerRadius <= 0 {
		cornerRadius = DefaultCountdownCornerRadius
	}
	vibrancy := opts.Vibrancy
	if vibrancy == "" {
		vibrancy = mygo.VibrancyHUD
	}
	factory := opts.WindowFactory
	if factory == nil {
		factory = mygoWindowFactory
	}
	return &CountdownOverlayController{
		title:        title,
		width:        opts.Width,
		height:       height,
		cornerRadius: cornerRadius,
		vibrancy:     vibrancy,
		factory:      factory,
		onClosed:     opts.OnClosed,
	}
}

/**
 * ComputeCountdownBounds 计算延时截图倒计时胶囊小窗在目标显示器右上角的逻辑矩形边界。
 * 默认距显示器顶部留出 48px 安全边距（避让顶部菜单栏与刘海），距显示器右缘留出 24px 呼吸边距；
 * 在极小分辨率屏幕上自动钳制到显示器边界内，同时兼容负坐标外接副屏。
 * @param {maccapture.DisplayInfo} display 光标所在的目标显示器信息。
 * @param {int} width 胶囊宽度（小于等于 0 时使用当前界面语言的默认宽度）。
 * @param {int} height 胶囊高度（小于等于 0 时回退为 DefaultCountdownHeight）。
 * @returns {Rect} 胶囊小窗在全局逻辑坐标系下的矩形边界。
 */
func ComputeCountdownBounds(display maccapture.DisplayInfo, width, height int) Rect {
	if width <= 0 {
		width = widthForLanguage(DefaultCountdownWidth, DefaultCountdownWidthEnglish)
	}
	if height <= 0 {
		height = DefaultCountdownHeight
	}

	b := display.LogicalBounds
	dispX := int(math.Round(b.X))
	dispY := int(math.Round(b.Y))
	dispW := int(math.Round(b.Width))
	dispH := int(math.Round(b.Height))

	x := dispX + dispW - DefaultCountdownRightMargin - width
	y := dispY + DefaultCountdownTopMargin

	if dispW > 0 && x < dispX {
		x = dispX
	}
	if dispH > 0 && y+height > dispY+dispH {
		y = dispY + dispH - height
		if y < dispY {
			y = dispY
		}
	}

	return Rect{
		X:      x,
		Y:      y,
		Width:  width,
		Height: height,
	}
}

/**
 * ComputeCountdownBounds 为控制器提供的边界计算便捷方法，等价于包级 ComputeCountdownBounds。
 * @param {maccapture.DisplayInfo} display 目标显示器信息。
 * @param {int} width 胶囊宽度。
 * @param {int} height 胶囊高度。
 * @returns {Rect} 胶囊小窗逻辑矩形边界。
 */
func (c *CountdownOverlayController) ComputeCountdownBounds(display maccapture.DisplayInfo, width, height int) Rect {
	return ComputeCountdownBounds(display, width, height)
}

/**
 * WindowOptionsForDisplay 构造在目标显示器右上角展示倒计时胶囊的 MyGo 窗口选项。
 * 开启 DisableFocus 与 ContentProtection，保证倒计时期间不打断用户当前菜单交互且不被截入画面。
 * @param {maccapture.DisplayInfo} display 目标显示器信息。
 * @param {mygo.Content} content 倒计时胶囊原生 UI 内容。
 * @returns {mygo.WindowOptions} 构建倒计时胶囊窗口的完整 MyGo 参数。
 */
func (c *CountdownOverlayController) WindowOptionsForDisplay(display maccapture.DisplayInfo, content mygo.Content) mygo.WindowOptions {
	c.mu.Lock()
	title := c.title
	width := c.width
	height := c.height
	cornerRadius := c.cornerRadius
	vibrancy := c.vibrancy
	c.mu.Unlock()

	bounds := ComputeCountdownBounds(display, width, height)
	return mygo.WindowOptions{
		Title:             title,
		Width:             bounds.Width,
		Height:            bounds.Height,
		Position:          &mygo.Point{X: bounds.X, Y: bounds.Y},
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		Vibrancy:          vibrancy,
		CornerRadius:      cornerRadius,
		AlwaysOnTop:       true,
		ContentProtection: true,
		Panel:             true,
		SkipTaskbar:       true,
		DisableMove:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		DisableFocus:      true,
		FullScreen:        false,
		Content:           content,
	}
}

/**
 * Show 在目标显示器右上角安全边界内弹出延时截图倒计时胶囊小窗。
 * 若已有倒计时小窗正在展示，先安全销毁旧窗再创建新窗；采用 ShowInactive 展示以保持原应用焦点与下拉菜单打开状态。
 * @param {maccapture.DisplayInfo} display 光标所在显示器信息。
 * @param {mygo.Content} content 胶囊小窗原生 UI 内容。
 */
func (c *CountdownOverlayController) Show(display maccapture.DisplayInfo, content mygo.Content) {
	c.mu.Lock()
	oldWin := c.win
	oldCleanups := c.cleanups
	c.win = nil
	c.cleanups = nil
	c.open = false
	c.gen++
	myGen := c.gen
	factory := c.factory
	c.mu.Unlock()

	runCleanups(oldCleanups)
	if oldWin != nil {
		oldWin.Destroy()
	}

	opts := c.WindowOptionsForDisplay(display, content)
	win := factory(opts)
	if win == nil {
		return
	}

	var cleanups []func()
	if off := win.OnClose(func(_ bool) bool {
		c.closeByGen(myGen, false)
		return false
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	c.mu.Lock()
	if c.gen != myGen {
		c.mu.Unlock()
		runCleanups(cleanups)
		win.Destroy()
		return
	}
	c.win = win
	c.open = true
	c.cleanups = cleanups
	c.mu.Unlock()

	win.ShowInactive()
}

/**
 * Close 关闭并销毁当前倒计时胶囊小窗，重置内部状态并在无锁环境下触发 OnClosed 回调。
 */
func (c *CountdownOverlayController) Close() {
	c.mu.Lock()
	win := c.win
	cleanups := c.cleanups
	wasOpen := c.open
	onClosed := c.onClosed
	c.win = nil
	c.cleanups = nil
	c.open = false
	c.gen++
	c.mu.Unlock()

	runCleanups(cleanups)
	if win != nil {
		win.Destroy()
	}
	if wasOpen && onClosed != nil {
		onClosed()
	}
}

/**
 * IsOpen 查询倒计时胶囊小窗当前是否处于打开状态。
 * @returns {bool} 已打开返回 true，否则返回 false。
 */
func (c *CountdownOverlayController) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open && c.win != nil
}

/**
 * UpdateUI 线程安全地向倒计时胶囊小窗的 UI 主线程投递状态更新函数（例如刷新剩余秒数信号）。
 * 窗口已关闭或 fn 为 nil 时直接返回。
 * @param {func()} fn 在 UI 主线程执行的更新函数。
 */
func (c *CountdownOverlayController) UpdateUI(fn func()) {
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

/**
 * closeByGen 响应原生窗口关闭事件，按代次清理状态并触发 OnClosed 回调。
 * @param {uint64} targetGen 注册关闭监听时绑定的代次。
 * @param {bool} destroyWin 是否需要销毁底层窗口。
 */
func (c *CountdownOverlayController) closeByGen(targetGen uint64, destroyWin bool) {
	c.mu.Lock()
	if c.gen != targetGen || !c.open {
		c.mu.Unlock()
		return
	}
	win := c.win
	cleanups := c.cleanups
	onClosed := c.onClosed
	c.win = nil
	c.cleanups = nil
	c.open = false
	c.gen++
	c.mu.Unlock()

	runCleanups(cleanups)
	if destroyWin && win != nil {
		win.Destroy()
	}
	if onClosed != nil {
		onClosed()
	}
}
