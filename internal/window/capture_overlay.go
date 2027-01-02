/**
 * @file internal/window/capture_overlay.go
 * @description 多屏全屏截图捕获叠加窗控制器。
 * 通过无边框透明 Panel 窗口覆盖目标显示器逻辑边界，并可选调用 maccapture.Capturer.PromoteOverlayWindow
 * 将窗口层级提升至屏幕保护层以覆盖菜单栏、刘海与程序坞，彻底规避 macOS 原生 FullScreen 切换动画延迟。
 */
package window

import (
	"fmt"
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * 截图叠加窗默认标题（仅用于辅助功能与调试识别）。
 */
const DefaultCaptureOverlayTitle = "AmberClipper Capture"

/**
 * OverlayPromoter 定义将底层 MyGo 原生叠加窗提升至全屏覆盖层级的回调函数签名。
 * 生产环境直接注入 maccapture.Capturer.PromoteOverlayWindow，单元测试可注入替身函数。
 * @param {*mygo.Window} win 底层 MyGo 窗口实例。
 * @param {maccapture.ScreenRect} bounds 目标显示器全局逻辑坐标边界（主屏左上角原点）。
 * @returns {error} 提级失败或参数非法时返回错误。
 */
type OverlayPromoter func(win *mygo.Window, bounds maccapture.ScreenRect) error

/**
 * MyGoWindowProvider 为可选的底层窗口解包接口。
 * 测试替身或自定义 NativeWindow 适配器可实现该接口，以便 CaptureOverlayController
 * 在调用 OverlayPromoter 时提取底层 *mygo.Window 句柄。
 */
type MyGoWindowProvider interface {
	MyGoWindow() *mygo.Window
}

/**
 * CaptureOverlayOptions 配置多屏全屏捕获叠加窗控制器。
 */
type CaptureOverlayOptions struct {
	/** 窗口标题，留空时默认使用 DefaultCaptureOverlayTitle。 */
	Title string
	/** 自定义窗口工厂（测试时注入 mock，生产环境留空默认使用 mygoWindowFactory）。 */
	WindowFactory WindowFactory
	/** 可选的原生叠加窗层级提升函数（生产环境注入 maccapture.Capturer.PromoteOverlayWindow）。 */
	OverlayPromoter OverlayPromoter
	/** 可选的前台应用焦点恢复器（首次打开前记录前台应用，关闭后归还焦点）。 */
	FocusRestorer FocusRestorer
	/** 叠加窗关闭并销毁后的回调（总是在释放内部互斥锁后调用）。 */
	OnClosed func()
}

/**
 * CaptureOverlayController 管理全屏截图捕获叠加窗的生命周期。
 * 保证同一时刻最多存在一个活跃捕获叠加窗，所有原生窗口调用与外部回调均在无锁状态下执行，
 * 避免 macOS 同步 delegate 重入引发死锁。
 */
type CaptureOverlayController struct {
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
	gen           uint64
	cleanups      []func()
}

/**
 * NewCaptureOverlayController 创建多屏全屏捕获叠加窗控制器实例。
 * @param {CaptureOverlayOptions} opts 叠加窗控制器配置项。
 * @returns {*CaptureOverlayController} 初始化完成的控制器实例。
 */
func NewCaptureOverlayController(opts CaptureOverlayOptions) *CaptureOverlayController {
	title := opts.Title
	if title == "" {
		title = DefaultCaptureOverlayTitle
	}
	factory := opts.WindowFactory
	if factory == nil {
		factory = mygoWindowFactory
	}
	return &CaptureOverlayController{
		title:         title,
		factory:       factory,
		promoter:      opts.OverlayPromoter,
		focusRestorer: opts.FocusRestorer,
		onClosed:      opts.OnClosed,
	}
}

/**
 * WindowOptionsForDisplay 根据目标显示器逻辑边界构造默认标题的捕获叠加窗 MyGo 参数。
 * 显式设置 Position 以支持 (0,0) 主屏与负坐标外接副屏的精确定位，且严禁启用 FullScreen。
 * @param {maccapture.DisplayInfo} display 目标显示器信息。
 * @param {mygo.Content} content 叠加窗原生 UI 内容。
 * @returns {mygo.WindowOptions} 构建叠加窗所需的完整 MyGo 窗口选项。
 */
func WindowOptionsForDisplay(display maccapture.DisplayInfo, content mygo.Content) mygo.WindowOptions {
	return buildCaptureOverlayOptions(DefaultCaptureOverlayTitle, display, content)
}

/**
 * WindowOptionsForDisplay 根据控制器标题与目标显示器逻辑边界构造捕获叠加窗参数。
 * 导出该方法便于单元测试直接断言无边框、透明、置顶、无阴影、零圆角及禁用 FullScreen 等关键标志。
 * @param {maccapture.DisplayInfo} display 目标显示器信息。
 * @param {mygo.Content} content 叠加窗原生 UI 内容。
 * @returns {mygo.WindowOptions} 构建叠加窗所需的完整 MyGo 窗口选项。
 */
func (c *CaptureOverlayController) WindowOptionsForDisplay(display maccapture.DisplayInfo, content mygo.Content) mygo.WindowOptions {
	c.mu.Lock()
	title := c.title
	c.mu.Unlock()
	return buildCaptureOverlayOptions(title, display, content)
}

/**
 * OpenForDisplay 在目标显示器的逻辑边界上打开全屏捕获叠加窗。
 * 若当前已有活跃叠加窗，会先安全移除监听并销毁旧窗，再创建新窗；
 * 若注入了 OverlayPromoter 且底层存在真实 *mygo.Window，会先执行层级提升覆盖菜单栏、刘海与程序坞，
 * 随后显示并聚焦窗口。
 * @param {maccapture.DisplayInfo} display 目标显示器拓扑与逻辑边界信息。
 * @param {mygo.Content} content 叠加窗原生 UI 内容。
 * @returns {error} 显示器边界非法、窗口创建失败或提级失败时返回错误。
 */
func (c *CaptureOverlayController) OpenForDisplay(display maccapture.DisplayInfo, content mygo.Content) error {
	return c.openWindow(display, content, true)
}

/**
 * OpenInactiveForDisplay 与 OpenForDisplay 相同，但展示时不抢占键盘焦点。
 * 画面冻结前若夺走焦点，其他应用正展开的菜单与悬浮提示会消失，用户就截不到它们；
 * 冻结完成后由调用方执行 Focus。
 */
func (c *CaptureOverlayController) OpenInactiveForDisplay(display maccapture.DisplayInfo, content mygo.Content) error {
	return c.openWindow(display, content, false)
}

/** Focus 将键盘焦点交给当前叠加窗；窗口已关闭时忽略。 */
func (c *CaptureOverlayController) Focus() {
	c.mu.Lock()
	win := c.win
	c.mu.Unlock()
	if win != nil {
		win.Focus()
	}
}

func (c *CaptureOverlayController) openWindow(display maccapture.DisplayInfo, content mygo.Content, activate bool) error {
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

	// 先在无锁状态下销毁旧叠加窗，保证同一时刻仅存在一个活跃捕获叠加窗。
	runCleanups(oldCleanups)
	if oldWin != nil {
		oldWin.Destroy()
	}

	// 仅在尚未捕获原前台应用时记录焦点，避免跨屏重开覆盖最初的用户应用。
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

	opts := buildCaptureOverlayOptions(title, display, content)
	win := factory(opts)
	if win == nil {
		rollbackFocus()
		if wasOpen && onClosed != nil {
			onClosed()
		}
		return fmt.Errorf("%w: 窗口工厂返回空窗口实例", maccapture.ErrWindowInvalid)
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
		// 在创建或提级期间已被新的 OpenForDisplay 或 Close 取代，立即清理当前孤立窗口。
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

	if activate {
		win.Show()
		win.Focus()
	} else {
		win.ShowInactive()
	}
	return nil
}

/**
 * Close 安全关闭并销毁当前捕获叠加窗，重置内部状态，归还原前台应用焦点并触发 OnClosed 回调。
 * 所有原生窗口操作与回调均在释放互斥锁之后执行，防止同步 delegate 重入引发死锁。
 */
func (c *CaptureOverlayController) Close() {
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
 * IsOpen 查询当前是否存在活跃的捕获叠加窗。
 * @returns {bool} 叠加窗处于打开状态时返回 true。
 */
func (c *CaptureOverlayController) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open && c.win != nil
}

/**
 * ActiveDisplay 返回当前活跃捕获叠加窗所覆盖的显示器信息。
 * @returns {maccapture.DisplayInfo, bool} 打开状态返回显示器信息与 true，未打开返回零值与 false。
 */
func (c *CaptureOverlayController) ActiveDisplay() (maccapture.DisplayInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.open || c.win == nil {
		return maccapture.DisplayInfo{}, false
	}
	return c.display, true
}

/**
 * UpdateUI 线程安全地将更新函数投递到当前捕获叠加窗的 UI 主线程执行。
 * 窗口已关闭或 fn 为 nil 时安全忽略，且不在持有互斥锁期间调用 win.Update。
 * @param {func()} fn 需要在 UI 主线程执行的信号更新函数。
 */
func (c *CaptureOverlayController) UpdateUI(fn func()) {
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
 * closeByGen 按代次安全收尾关闭状态，用于响应系统或用户直接触发的原生 OnClose 事件。
 * @param {uint64} targetGen 注册监听时绑定的窗口代次。
 * @param {bool} destroyWin 是否需要调用底层 win.Destroy()。
 */
func (c *CaptureOverlayController) closeByGen(targetGen uint64, destroyWin bool) {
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

/**
 * buildCaptureOverlayOptions 按目标显示器逻辑边界构建严格合规的捕获叠加窗参数。
 * 必须保持 FullScreen 为 false 以彻底避免 macOS 原生全屏空间切换动画延迟，保障 150ms 内弹出。
 * @param {string} title 窗口标题。
 * @param {maccapture.DisplayInfo} display 目标显示器信息。
 * @param {mygo.Content} content 原生 UI 内容。
 * @returns {mygo.WindowOptions} MyGo 窗口选项。
 */
func buildCaptureOverlayOptions(title string, display maccapture.DisplayInfo, content mygo.Content) mygo.WindowOptions {
	if title == "" {
		title = DefaultCaptureOverlayTitle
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

/**
 * validateScreenRect 校验显示器逻辑边界是否为有限数值且具备正宽高。
 * 坐标 X/Y 允许为负数以支持位于主屏左侧或上方的外接副屏。
 * @param {maccapture.ScreenRect} r 待校验的逻辑边界矩形。
 * @returns {error} 参数非法时返回包装后的 maccapture.ErrInvalidArgument。
 */
func validateScreenRect(r maccapture.ScreenRect) error {
	if math.IsNaN(r.X) || math.IsInf(r.X, 0) ||
		math.IsNaN(r.Y) || math.IsInf(r.Y, 0) ||
		math.IsNaN(r.Width) || math.IsInf(r.Width, 0) ||
		math.IsNaN(r.Height) || math.IsInf(r.Height, 0) ||
		r.Width <= 0 || r.Height <= 0 {
		return fmt.Errorf("%w: 显示器逻辑边界非法 (%+v)", maccapture.ErrInvalidArgument, r)
	}
	return nil
}

/**
 * extractMyGoWindow 从抽象 NativeWindow 中提取底层 *mygo.Window 句柄。
 * 兼容生产环境的 mygoWindowAdapter 以及实现了 MyGoWindowProvider 的外部适配器或测试替身。
 * @param {NativeWindow} win 抽象原生窗口。
 * @returns {*mygo.Window} 底层 MyGo 窗口指针；非真实窗口且未提供解包方法时返回 nil。
 */
func extractMyGoWindow(win NativeWindow) *mygo.Window {
	if win == nil {
		return nil
	}
	if adapter, ok := win.(*mygoWindowAdapter); ok {
		return adapter.w
	}
	if provider, ok := win.(MyGoWindowProvider); ok {
		return provider.MyGoWindow()
	}
	return nil
}

/**
 * runCleanups 依次执行并忽略空的事件注销函数。
 * @param {[]func()} cleanups 待执行的注销函数切片。
 */
func runCleanups(cleanups []func()) {
	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
}
