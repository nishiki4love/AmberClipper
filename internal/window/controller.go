/**
 * @file internal/window/controller.go
 * @description 基于 MyGo v1.0.0-beta.19 真实 API 的剪贴板主面板窗口控制器。
 * 通过小接口隔离原生窗口与屏幕查询，支持完整无头单元测试与真实 macOS 无边框毛玻璃 Panel 生命周期控制。
 */
package window

import (
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
)

/**
 * 默认主面板圆角（对齐 DESIGN.md 第 4.1 节 rounded-xl: 20px）。
 * 注：在 MyGo v1.0.0-beta.19 中，CornerRadius 为 WindowOptions 创建期字段，
 * Window 提供只读 CornerRadius() float64，无运行期 SetCornerRadius 方法。
 */
const DefaultPanelCornerRadius = 20

/**
 * 主面板默认不透明度与可调下限（对齐 Product.md 5.2 节 50% 至 100%）。
 */
const (
	MinPanelOpacity     = 0.50
	MaxPanelOpacity     = 1.00
	DefaultPanelOpacity = 1.00
)

/**
 * 抽象原生窗口接口，收敛 PanelController 对 *mygo.Window 的依赖以便无 GUI 单元测试。
 */
type NativeWindow interface {
	Show()
	ShowInactive()
	Hide()
	Focus()
	IsVisible() bool
	Bounds() Rect
	SetBounds(r Rect)
	SetMinimumSize(width, height int)
	SetMaximumSize(width, height int)
	SetOpacity(v float64)
	SetContentProtection(v bool)
	SetAlwaysOnTop(v bool)
	SetVibrancy(v mygo.Vibrancy)
	OnMove(fn func()) (off func())
	OnResize(fn func()) (off func())
	OnBlur(fn func()) (off func())
	OnClose(fn func(quitting bool) bool) (off func())
	Update(fn func())
	Destroy()
}

/**
 * InputRegionSetter 为可选的窗口局部输入区接口，支持将无边框透明窗口的大部分区域穿透给底层应用，
 * 仅保留指定矩形集合接收鼠标点击与悬停事件（用于滚动长截图采集态与桌面贴图穿透恢复点）。
 */
type InputRegionSetter interface {
	SetInputRegion(rects []mygo.Rectangle)
}

/**
 * TitleSetter 为可选的标题更新接口，界面语言切换后用来重新设置窗口标题。
 */
type TitleSetter interface {
	SetTitle(title string)
}

/**
 * 创建原生窗口的工厂函数签名。
 */
type WindowFactory func(opts mygo.WindowOptions) NativeWindow

/**
 * 显示器与光标查询接口，隔离 mygo.Screen 全局模块。
 */
type ScreenProvider interface {
	Screens() []ScreenInfo
	CursorPoint() Point
	OnDisplaysChanged(fn func()) (off func())
}

/**
 * 可选的前台应用焦点恢复钩子。
 * 在 macOS 上，mygo.WindowOptions{Panel: true} 会将窗口创建为非激活 NSPanel，
 * 隐藏时系统原生将键盘焦点交回原前台应用；如上层需要配合自定义原生模块做额外激活控制，可注入此接口。
 */
type FocusRestorer interface {
	CaptureFrontmostApp()
	RestoreFrontmostApp()
}

/**
 * 主面板控制器配置项。
 */
type PanelOptions struct {
	/** 窗口标题（无边框窗口主要用于辅助功能与窗口标识）。 */
	Title string
	/** 原生 UI 视图内容（通常由 ui.View(...) 构建）。 */
	Content mygo.Content
	/** 毛玻璃材质，默认 mygo.VibrancyPopover（对应 DESIGN.md 的 NSVisualEffectView .popover / .hudWindow）。 */
	Vibrancy mygo.Vibrancy
	/** 无边框圆角半径（DIPs），默认 20。 */
	CornerRadius int
	/** 初始防录屏/防截屏内容保护开关，默认开启（true）。 */
	ContentProtection *bool
	/** 初始背景不透明度（0.50 至 1.00），默认 1.00。 */
	Opacity float64
	/** 呼出面板时是否跟随光标所在显示器，默认开启（true）。 */
	FollowCursorScreen *bool
	/** 失去焦点时是否自动隐藏（未固定态），默认开启（true）。 */
	HideOnBlur *bool
	/** 吸附状态机配置。 */
	DockConfig DockConfig
	/** 初始持久化快照（可选，传入后自动执行越界容错校验）。 */
	InitialSnapshot *DockSnapshot
	/** 自定义窗口工厂（测试时注入 mock，生产环境留空使用 mygo.NewWindow）。 */
	WindowFactory WindowFactory
	/** 自定义屏幕提供者（测试时注入 mock，生产环境留空使用 mygo.Screen）。 */
	ScreenProvider ScreenProvider
	/** 可选前台焦点恢复器。 */
	FocusRestorer FocusRestorer

	/** 窗口状态变更回调（停靠边、尺寸或布局模式变化时触发）。 */
	OnStateChange func(snap DockSnapshot)
	/** 拖动吸附预览变更回调（用于通知 UI 绘制/隐藏半透明吸附预览框）。 */
	OnSnapPreview func(preview SnapPreview)
	/** 窗口显示/隐藏状态变化回调。 */
	OnVisibilityChange func(visible bool)
}

/**
 * 剪贴板主面板窗口控制器。
 * 统筹 MyGo 原生 Panel 窗口生命周期、冷热呼出、隐藏恢复原前台焦点、
 * 居中/四边吸附边界实时联动与防录屏内容保护开关。
 */
type PanelController struct {
	mu                 sync.Mutex
	initMu             sync.Mutex
	opts               PanelOptions
	factory            WindowFactory
	screens            ScreenProvider
	focusRestorer      FocusRestorer
	dock               *DockStateMachine
	win                NativeWindow
	visible            bool
	pinned             bool
	contentProtection  bool
	opacity            float64
	vibrancy           mygo.Vibrancy
	followCursorScreen bool
	hideOnBlur         bool
	/** 居中态按需展开二次筛选条时的临时附加高度（不写入持久化的 floatingHeight）。 */
	extraHeight int
	/** 原子重入嵌套计数：在向原生窗口下发边界/尺寸时递增，避免同步 delegate 回调重入或死锁。 */
	applyingBounds atomic.Int32
	cleanups       []func()
}

/**
 * 创建主面板控制器实例。
 * 构造阶段不会立即创建系统窗口，可按需通过 WarmUp() 预热或首次 Show() 冷呼出。
 * @param {PanelOptions} opts 面板配置项。
 * @returns {*PanelController} 主面板控制器。
 */
func NewPanelController(opts PanelOptions) *PanelController {
	if opts.Title == "" {
		opts.Title = "AmberClipper"
	}
	if opts.Vibrancy == "" {
		opts.Vibrancy = mygo.VibrancyPopover
	}
	if opts.CornerRadius <= 0 {
		opts.CornerRadius = DefaultPanelCornerRadius
	}
	contentProtection := true
	if opts.ContentProtection != nil {
		contentProtection = *opts.ContentProtection
	}
	followCursor := true
	if opts.FollowCursorScreen != nil {
		followCursor = *opts.FollowCursorScreen
	}
	hideOnBlur := true
	if opts.HideOnBlur != nil {
		hideOnBlur = *opts.HideOnBlur
	}
	opacity := DefaultPanelOpacity
	if opts.Opacity > 0 {
		opacity = clampOpacity(opts.Opacity)
	}

	factory := opts.WindowFactory
	if factory == nil {
		factory = mygoWindowFactory
	}
	screenProvider := opts.ScreenProvider
	if screenProvider == nil {
		screenProvider = MyGoScreenProvider{}
	}

	initialScreens := screenProvider.Screens()
	dock := NewDockStateMachine(opts.DockConfig, initialScreens)
	if opts.InitialSnapshot != nil {
		dock.RestoreSnapshot(*opts.InitialSnapshot)
	}

	c := &PanelController{
		opts:               opts,
		factory:            factory,
		screens:            screenProvider,
		focusRestorer:      opts.FocusRestorer,
		dock:               dock,
		contentProtection:  contentProtection,
		opacity:            opacity,
		vibrancy:           opts.Vibrancy,
		followCursorScreen: followCursor,
		hideOnBlur:         hideOnBlur,
	}

	if off := screenProvider.OnDisplaysChanged(func() {
		c.ReconcileDisplays()
	}); off != nil {
		c.cleanups = append(c.cleanups, off)
	}

	return c
}

/**
 * 预热主面板：提前以隐藏态创建原生 Panel 窗口，使后续热呼出耗时稳定控制在 100ms 以内。
 * @returns {DockSnapshot} 当前面板布局快照。
 */
func (c *PanelController) WarmUp() DockSnapshot {
	c.ensureWindow()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dock.State()
}

/**
 * 冷/热呼出主面板。
 * 呼出前同步最新显示器拓扑并执行越界容错，必要时跟随光标所在屏幕居中或贴边定位。
 * 所有原生窗口调用均在释放 c.mu 后执行，避免 macOS 同步 delegate 重入引发死锁。
 * @returns {DockSnapshot} 呼出后的状态快照。
 */
func (c *PanelController) Show() DockSnapshot {
	screens := c.screens.Screens()
	cursor := c.screens.CursorPoint()

	c.mu.Lock()
	c.dock.ReconcileScreens(screens)
	snap := c.dock.PrepareShowAtCursor(cursor, c.followCursorScreen)
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	wasVisible := c.visible
	restorer := c.focusRestorer
	onState := c.opts.OnStateChange
	onVis := c.opts.OnVisibilityChange
	c.mu.Unlock()

	if restorer != nil && !wasVisible {
		restorer.CaptureFrontmostApp()
	}

	win := c.ensureWindow()
	c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)

	c.mu.Lock()
	c.visible = true
	c.mu.Unlock()

	win.Show()

	if onState != nil {
		onState(snap)
	}
	if !wasVisible && onVis != nil {
		onVis(true)
	}
	return snap
}

/**
 * 隐藏主面板并交回原前台应用焦点。
 * 依托 mygo.WindowOptions{Panel: true}，macOS 原生保持原前台应用激活态，隐藏时键盘焦点自动归还。
 * 在释放 c.mu 后调用 win.Hide()，避免同步 windowDidResignKey -> onBlur 重入自锁。
 */
func (c *PanelController) Hide() {
	c.mu.Lock()
	win := c.win
	wasVisible := c.visible
	c.visible = false
	restorer := c.focusRestorer
	onVis := c.opts.OnVisibilityChange
	c.mu.Unlock()

	if win != nil {
		win.Hide()
	}
	if restorer != nil && wasVisible {
		restorer.RestoreFrontmostApp()
	}
	if wasVisible && onVis != nil {
		onVis(false)
	}
}

/**
 * 切换主面板显隐状态（对应全局快捷键 ⌘⇧V）。
 * @returns {bool} 切换后是否处于可见状态。
 */
func (c *PanelController) Toggle() bool {
	c.mu.Lock()
	vis := c.visible
	c.mu.Unlock()
	if vis {
		c.Hide()
		return false
	}
	c.Show()
	return true
}

/**
 * 查询主面板当前是否可见。
 * @returns {bool} 可见返回 true。
 */
func (c *PanelController) IsVisible() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.visible
}

/**
 * 设置面板固定状态：固定后失去焦点不再自动隐藏。
 * @param {bool} pinned true 固定面板，false 恢复失焦自动隐藏。
 */
func (c *PanelController) SetPinned(pinned bool) {
	c.mu.Lock()
	c.pinned = pinned
	c.mu.Unlock()
}

/**
 * 查询面板当前是否处于固定态。
 * @returns {bool} 固定态返回 true。
 */
func (c *PanelController) IsPinned() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pinned
}

/**
 * 切换主面板固定状态。
 * @returns {bool} 切换后的固定状态。
 */
func (c *PanelController) TogglePinned() bool {
	c.mu.Lock()
	c.pinned = !c.pinned
	p := c.pinned
	c.mu.Unlock()
	return p
}

/**
 * 开启或关闭屏幕共享/截屏安全防录屏保护（Window.SetContentProtection）。
 * @param {bool} enabled true 禁止窗口被截屏或屏幕共享捕获，false 允许捕获。
 */
func (c *PanelController) SetContentProtection(enabled bool) {
	c.mu.Lock()
	c.contentProtection = enabled
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetContentProtection(enabled)
	}
}

/**
 * 查询当前防录屏内容保护开关状态。
 * @returns {bool} 开启返回 true。
 */
func (c *PanelController) ContentProtection() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.contentProtection
}

/**
 * 调节主面板背景不透明度，自动限制在 50% 至 100% 区间（对齐 Product.md 5.2 节）。
 * @param {float64} opacity 目标不透明度（0.50 至 1.00）。
 * @returns {float64} 实际生效的不透明度值。
 */
func (c *PanelController) SetOpacity(opacity float64) float64 {
	clamped := clampOpacity(opacity)
	c.mu.Lock()
	c.opacity = clamped
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetOpacity(clamped)
	}
	return clamped
}

/**
 * 查询当前生效的面板不透明度。
 * @returns {float64} 不透明度值（0.50 至 1.00）。
 */
func (c *PanelController) Opacity() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opacity
}

/**
 * 切换原生毛玻璃材质（如 VibrancyPopover / VibrancyHUD / VibrancyGlass）。
 * @param {mygo.Vibrancy} v 目标材质枚举。
 */
func (c *PanelController) SetVibrancy(v mygo.Vibrancy) {
	c.mu.Lock()
	c.vibrancy = v
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetVibrancy(v)
	}
}

/**
 * 开关边缘自动吸附能力。
 * @param {bool} enabled true 启用拖动边缘吸附，false 仅自由悬浮。
 */
func (c *PanelController) SetAutoSnapEnabled(enabled bool) {
	c.mu.Lock()
	c.dock.SetAutoSnapEnabled(enabled)
	preview := c.dock.Preview()
	onPreview := c.opts.OnSnapPreview
	c.mu.Unlock()

	if onPreview != nil {
		onPreview(preview)
	}
}

/**
 * 临时调整居中态面板附加高度（例如按需展开二次筛选条时向下补足高度，避免裁切卡片）。
 * 附加高度不会写入持久化的 FloatingHeight，仅作用于当前窗口边界并受所在屏幕工作区钳制。
 */
func (c *PanelController) SetExtraHeight(extra int) {
	if extra < 0 {
		extra = 0
	}
	c.mu.Lock()
	if c.extraHeight == extra {
		c.mu.Unlock()
		return
	}
	c.extraHeight = extra
	win := c.win
	snap := c.dock.State()
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	c.mu.Unlock()

	if win != nil && snap.Edge == DockCenter {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
}

/**
 * effectiveBoundsLocked 返回叠加临时附加高度后的窗口约束与边界（调用方须持有 c.mu）。
 * 仅在居中悬浮态生效，且确保底边不超出所在显示器可见工作区。
 */
func (c *PanelController) effectiveBoundsLocked(snap DockSnapshot) (minW, minH, maxW, maxH int, bounds Rect) {
	minW, minH, maxW, maxH = c.dock.SizeLimits()
	bounds = snap.Bounds
	if snap.Edge != DockCenter || c.extraHeight <= 0 {
		return minW, minH, maxW, maxH, bounds
	}
	if maxH > 0 {
		maxH += c.extraHeight
	}
	targetH := bounds.Height + c.extraHeight
	if screen, ok := c.dock.screenByID(snap.DisplayID); ok {
		wa := screen.WorkArea()
		if !wa.Empty() {
			if targetH > wa.Height {
				targetH = wa.Height
			}
			if maxH > wa.Height {
				maxH = wa.Height
			}
			if bounds.Y+targetH > wa.Bottom() {
				bounds.Y = maxInt(wa.Y, wa.Bottom()-targetH)
			}
		}
	}
	bounds.Height = targetH
	return minW, minH, maxW, maxH, bounds
}

/**
 * 主动切换主面板停靠形态（居中悬浮 / 左 / 右 / 上 / 下吸附）并实时调整窗口边界与尺寸约束。
 * @param {DockEdge} edge 目标停靠边。
 * @returns {DockSnapshot} 切换后的状态快照。
 */
func (c *PanelController) SnapToEdge(edge DockEdge) DockSnapshot {
	screens := c.screens.Screens()

	c.mu.Lock()
	c.dock.ReconcileScreens(screens)
	snap := c.dock.SnapToEdge(edge, c.dock.DisplayID())
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	win := c.win
	onState := c.opts.OnStateChange
	c.mu.Unlock()

	if win != nil {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
	if onState != nil {
		onState(snap)
	}
	return snap
}

/**
 * 一键复位主面板至光标所在屏居中（双击拖拽区或按 ⌘\ 触发）。
 * @returns {DockSnapshot} 复位后的状态快照。
 */
func (c *PanelController) ResetToCenter() DockSnapshot {
	screens := c.screens.Screens()
	cursor := c.screens.CursorPoint()

	c.mu.Lock()
	c.dock.ReconcileScreens(screens)
	snap := c.dock.ResetToCenter(&cursor)
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	win := c.win
	onState := c.opts.OnStateChange
	onPreview := c.opts.OnSnapPreview
	c.mu.Unlock()

	if win != nil {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
	if onPreview != nil {
		onPreview(SnapPreview{})
	}
	if onState != nil {
		onState(snap)
	}
	return snap
}

/**
 * 处理主面板拖动过程中的位置更新，输出边缘吸附预览并在脱离吸附时即时恢复悬浮尺寸。
 * @param {Rect} bounds 当前窗口矩形。
 * @param {*Point} cursor 当前光标坐标（可为 nil，为 nil 时从 ScreenProvider 读取）。
 * @returns {SnapPreview} 吸附预览信息。
 */
func (c *PanelController) HandleDragMove(bounds Rect, cursor *Point) SnapPreview {
	if cursor == nil {
		pt := c.screens.CursorPoint()
		cursor = &pt
	}

	c.mu.Lock()
	preview, detached := c.dock.OnDragMove(bounds, cursor)
	snap := c.dock.State()
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	win := c.win
	onPreview := c.opts.OnSnapPreview
	onState := c.opts.OnStateChange
	c.mu.Unlock()

	if detached && win != nil {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
	if detached && onState != nil {
		onState(snap)
	}
	if onPreview != nil {
		onPreview(preview)
	}
	return preview
}

/**
 * 处理主面板拖动松手事件：命中热区则贴边停靠并重排窗口，否则保持悬浮。
 * @param {Rect} bounds 松手时的窗口边界。
 * @param {*Point} cursor 松手时的光标坐标（可为 nil）。
 * @returns {DockSnapshot} 提交后的最终状态快照。
 */
func (c *PanelController) HandleDragEnd(bounds Rect, cursor *Point) DockSnapshot {
	if cursor == nil {
		pt := c.screens.CursorPoint()
		cursor = &pt
	}

	c.mu.Lock()
	snap := c.dock.OnDragEnd(bounds, cursor)
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	win := c.win
	onPreview := c.opts.OnSnapPreview
	onState := c.opts.OnStateChange
	c.mu.Unlock()

	if win != nil {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
	if onPreview != nil {
		onPreview(SnapPreview{})
	}
	if onState != nil {
		onState(snap)
	}
	return snap
}

/**
 * 响应显示器热插拔、外接屏断开或分辨率变化事件，自动执行越界容错与窗口复位。
 * @returns {DockSnapshot, bool} 返回校准后的状态快照与是否发生了窗口更新。
 */
func (c *PanelController) ReconcileDisplays() (DockSnapshot, bool) {
	screens := c.screens.Screens()

	c.mu.Lock()
	snap, changed := c.dock.ReconcileScreens(screens)
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	win := c.win
	onState := c.opts.OnStateChange
	c.mu.Unlock()

	if changed && win != nil {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
	if changed && onState != nil {
		onState(snap)
	}
	return snap, changed
}

/**
 * 读取当前不可变状态快照。
 * @returns {DockSnapshot} 当前窗口位置、停靠边与排版模式。
 */
func (c *PanelController) State() DockSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dock.State()
}

/**
 * 返回主面板在当前屏幕的期望 WindowOptions（便于测试校验与外部诊断）。
 * @returns {mygo.WindowOptions} 构建原生 Panel 窗口所使用的真实 MyGo 参数。
 */
func (c *PanelController) WindowOptions() mygo.WindowOptions {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buildWindowOptionsLocked(c.dock.State())
}

/**
 * 在主线程安全批量更新主面板的原生 UI 信号（封装 Window.Update）。
 * @param {func()} fn 在 UI 主线程执行的更新函数。
 */
func (c *PanelController) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	win := c.win
	c.mu.Unlock()
	if win != nil {
		win.Update(fn)
	}
}

/**
 * 销毁窗口与全部事件监听，释放控制器资源。
 */
func (c *PanelController) Destroy() {
	c.mu.Lock()
	cleanups := c.cleanups
	c.cleanups = nil
	win := c.win
	c.win = nil
	c.visible = false
	c.mu.Unlock()

	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
	if win != nil {
		win.Destroy()
	}
}

/**
 * 确保原生窗口已创建并挂载移动、缩放、失焦与关闭事件监听。
 * 使用独立 initMu 串行化初始化过程，绝不在持有 c.mu 时调用原生工厂或注册回调，防止同步事件重入死锁。
 * @returns {NativeWindow} 已就绪的原生窗口实例。
 */
func (c *PanelController) ensureWindow() NativeWindow {
	c.mu.Lock()
	if c.win != nil {
		win := c.win
		c.mu.Unlock()
		return win
	}
	c.mu.Unlock()

	c.initMu.Lock()
	defer c.initMu.Unlock()

	c.mu.Lock()
	if c.win != nil {
		win := c.win
		c.mu.Unlock()
		return win
	}
	opts := c.buildWindowOptionsLocked(c.dock.State())
	factory := c.factory
	c.mu.Unlock()

	win := factory(opts)
	var offs []func()
	if off := win.OnMove(func() {
		c.handleNativeMove()
	}); off != nil {
		offs = append(offs, off)
	}
	if off := win.OnResize(func() {
		c.handleNativeResize()
	}); off != nil {
		offs = append(offs, off)
	}
	if off := win.OnBlur(func() {
		c.handleNativeBlur()
	}); off != nil {
		offs = append(offs, off)
	}
	if off := win.OnClose(func(quitting bool) bool {
		if quitting {
			return false
		}
		c.Hide()
		return true
	}); off != nil {
		offs = append(offs, off)
	}

	c.mu.Lock()
	c.win = win
	c.cleanups = append(c.cleanups, offs...)
	c.mu.Unlock()
	return win
}

/**
 * 构建符合 MyGo v1.0.0-beta.19 真实签名的 Panel 窗口选项（调用方须持有 c.mu）。
 * @param {DockSnapshot} snap 初始布局快照。
 * @returns {mygo.WindowOptions} 窗口创建选项。
 */
func (c *PanelController) buildWindowOptionsLocked(snap DockSnapshot) mygo.WindowOptions {
	minW, minH, maxW, maxH := c.dock.SizeLimits()
	pos := &mygo.Point{X: snap.Bounds.X, Y: snap.Bounds.Y}
	return mygo.WindowOptions{
		Title:             c.opts.Title,
		Width:             snap.Bounds.Width,
		Height:            snap.Bounds.Height,
		Position:          pos,
		MinWidth:          minW,
		MinHeight:         minH,
		MaxWidth:          maxW,
		MaxHeight:         maxH,
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		Vibrancy:          c.vibrancy,
		CornerRadius:      c.opts.CornerRadius,
		Opacity:           c.opacity,
		AlwaysOnTop:       true,
		ContentProtection: c.contentProtection,
		Panel:             true,
		SkipTaskbar:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		Content:           c.opts.Content,
	}
}

/**
 * 在无锁状态下将边界与尺寸上下限应用到原生窗口，通过原子计数器屏蔽同步 delegate 触发的 OnMove/OnResize 回环。
 * @param {NativeWindow} win 目标原生窗口。
 * @param {int} minW 最小宽度。
 * @param {int} minH 最小高度。
 * @param {int} maxW 最大宽度。
 * @param {int} maxH 最大高度。
 * @param {Rect} bounds 目标窗口矩形。
 */
func (c *PanelController) applyStateToWindow(win NativeWindow, minW, minH, maxW, maxH int, bounds Rect) {
	c.applyingBounds.Add(1)
	defer c.applyingBounds.Add(-1)

	win.SetMinimumSize(minW, minH)
	win.SetMaximumSize(maxW, maxH)
	win.SetBounds(bounds)
}

/**
 * 处理系统上报的窗口移动事件，联动吸附状态机实时更新预览框。
 * 先无锁检查 applyingBounds 嵌套计数，屏蔽程序主动 SetBounds 引发的同步重入。
 */
func (c *PanelController) handleNativeMove() {
	if c.applyingBounds.Load() > 0 {
		return
	}
	c.mu.Lock()
	win := c.win
	c.mu.Unlock()
	if win == nil {
		return
	}
	bounds := win.Bounds()
	c.HandleDragMove(bounds, nil)
}

/**
 * 处理系统上报的窗口尺寸调整事件，持久化用户自定义悬浮或抽屉尺寸。
 * 所有原生窗口读写均在释放 c.mu 后执行，避免同步 delegate 重入死锁。
 */
func (c *PanelController) handleNativeResize() {
	if c.applyingBounds.Load() > 0 {
		return
	}
	c.mu.Lock()
	win := c.win
	c.mu.Unlock()
	if win == nil {
		return
	}
	bounds := win.Bounds()

	c.mu.Lock()
	logicalBounds := bounds
	if c.dock.Edge() == DockCenter && c.extraHeight > 0 {
		logicalBounds.Height = maxInt(1, logicalBounds.Height-c.extraHeight)
	}
	snap := c.dock.Resize(logicalBounds)
	minW, minH, maxW, maxH, effBounds := c.effectiveBoundsLocked(snap)
	onState := c.opts.OnStateChange
	c.mu.Unlock()

	if effBounds != bounds {
		c.applyStateToWindow(win, minW, minH, maxW, maxH, effBounds)
	}
	if onState != nil {
		onState(snap)
	}
}

/**
 * 处理窗口失焦事件：未固定且启用失焦隐藏时自动隐藏主面板。
 */
func (c *PanelController) handleNativeBlur() {
	c.mu.Lock()
	shouldHide := c.hideOnBlur && !c.pinned && c.visible
	c.mu.Unlock()
	if shouldHide {
		c.Hide()
	}
}

/**
 * 裁剪不透明度至 [0.50, 1.00]。
 * @param {float64} v 输入不透明度。
 * @returns {float64} 裁剪结果。
 */
func clampOpacity(v float64) float64 {
	if v < MinPanelOpacity {
		return MinPanelOpacity
	}
	if v > MaxPanelOpacity {
		return MaxPanelOpacity
	}
	return v
}

// ---------- MyGo v1.0.0-beta.19 原生适配层 ----------

/**
 * 生产环境默认窗口工厂，调用 mygo.NewWindow 并返回 NativeWindow 适配器。
 * @param {mygo.WindowOptions} opts 窗口选项。
 * @returns {NativeWindow} 适配后的窗口对象。
 */
func mygoWindowFactory(opts mygo.WindowOptions) NativeWindow {
	return &mygoWindowAdapter{w: mygo.NewWindow(opts)}
}

type mygoWindowAdapter struct {
	w *mygo.Window
}

func (a *mygoWindowAdapter) SetTitle(title string) { a.w.SetTitle(title) }
func (a *mygoWindowAdapter) Show()                 { a.w.Show() }
func (a *mygoWindowAdapter) ShowInactive()         { a.w.ShowInactive() }
func (a *mygoWindowAdapter) Hide()                 { a.w.Hide() }
func (a *mygoWindowAdapter) Focus()                { a.w.Focus() }
func (a *mygoWindowAdapter) IsVisible() bool {
	return a.w.IsVisible()
}
func (a *mygoWindowAdapter) Bounds() Rect {
	b := a.w.Bounds()
	return Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
}
func (a *mygoWindowAdapter) SetBounds(r Rect) {
	a.w.SetBounds(mygo.Rectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
}
func (a *mygoWindowAdapter) SetMinimumSize(w, h int)     { a.w.SetMinimumSize(w, h) }
func (a *mygoWindowAdapter) SetMaximumSize(w, h int)     { a.w.SetMaximumSize(w, h) }
func (a *mygoWindowAdapter) SetOpacity(v float64)        { a.w.SetOpacity(v) }
func (a *mygoWindowAdapter) SetContentProtection(v bool) { a.w.SetContentProtection(v) }
func (a *mygoWindowAdapter) SetAlwaysOnTop(v bool)       { a.w.SetAlwaysOnTop(v) }
func (a *mygoWindowAdapter) SetVibrancy(v mygo.Vibrancy) { a.w.SetVibrancy(v) }
func (a *mygoWindowAdapter) SetInputRegion(rects []mygo.Rectangle) {
	a.w.SetInputRegion(rects)
}
func (a *mygoWindowAdapter) OnMove(fn func()) func()   { return a.w.OnMove(fn) }
func (a *mygoWindowAdapter) OnResize(fn func()) func() { return a.w.OnResize(fn) }
func (a *mygoWindowAdapter) OnBlur(fn func()) func()   { return a.w.OnBlur(fn) }
func (a *mygoWindowAdapter) Update(fn func())          { a.w.Update(fn) }
func (a *mygoWindowAdapter) Destroy()                  { a.w.Destroy() }
func (a *mygoWindowAdapter) OnClose(fn func(bool) bool) func() {
	return a.w.OnClose(func(e *mygo.CloseEvent) {
		if fn != nil && fn(e.Quitting) {
			e.PreventDefault()
		}
	})
}

/**
 * 基于 mygo.Screen 单例的默认显示器查询实现。
 */
type MyGoScreenProvider struct{}

/**
 * 查询当前系统连接的全部显示器并转换为内部 ScreenInfo。
 * @returns {[]ScreenInfo} 显示器列表。
 */
func (MyGoScreenProvider) Screens() []ScreenInfo {
	displays := mygo.Screen.Displays()
	out := make([]ScreenInfo, 0, len(displays))
	for _, d := range displays {
		out = append(out, ScreenInfo{
			DisplayID: d.ID,
			Name:      d.Label,
			Bounds: Rect{
				X:      d.Bounds.X,
				Y:      d.Bounds.Y,
				Width:  d.Bounds.Width,
				Height: d.Bounds.Height,
			},
			VisibleBounds: Rect{
				X:      d.WorkArea.X,
				Y:      d.WorkArea.Y,
				Width:  d.WorkArea.Width,
				Height: d.WorkArea.Height,
			},
			ScaleFactor: d.ScaleFactor,
			IsPrimary:   d.Primary,
		})
	}
	return out
}

/**
 * 获取当前系统光标所在屏幕坐标。
 * @returns {Point} 光标逻辑坐标。
 */
func (MyGoScreenProvider) CursorPoint() Point {
	pt := mygo.Screen.CursorScreenPoint()
	return Point{X: pt.X, Y: pt.Y}
}

/**
 * 订阅系统显示器变更事件（插拔外接屏、更改缩放或分辨率）。
 * @param {func()} fn 变更回调。
 * @returns {func()} 取消订阅函数。
 */
func (MyGoScreenProvider) OnDisplaysChanged(fn func()) func() {
	return mygo.Screen.OnDisplaysChanged(fn)
}
