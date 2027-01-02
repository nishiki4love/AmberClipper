/**
 * @file internal/window/queue_capsule.go
 * @description 边缘悬浮顺序粘贴队列胶囊窗口控制器（F-09）。
 * 采用无边框透明置顶非激活 Panel（ShowInactive 不抢占前台焦点），支持安全模糊 ContentProtection 联动、
 * 贴靠当前屏幕右侧或底边留白 16px，以及收起态（320×44）与展开态（336×400）的平滑尺寸自适应与屏界钳制。
 */
package window

import (
	"sync"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** QueueCapsuleCollapsedWidth 为胶囊收起态默认宽度（DIP）。 */
	QueueCapsuleCollapsedWidth = 320
	/** QueueCapsuleCollapsedHeight 为胶囊收起态默认高度（DIP）。 */
	QueueCapsuleCollapsedHeight = 44
	/** QueueCapsuleExpandedWidth 为队列展开态默认宽度（DIP）。 */
	QueueCapsuleExpandedWidth = 336
	/** QueueCapsuleExpandedHeight 为队列展开态默认高度（DIP）。 */
	QueueCapsuleExpandedHeight = 400
	/** QueueCapsuleEdgeMargin 为胶囊距屏幕边缘的标准呼吸留白（DIP）。 */
	QueueCapsuleEdgeMargin = 16
	/** QueueCapsuleCornerRadius 为队列胶囊窗口圆角半径（DIP）。 */
	QueueCapsuleCornerRadius = 20
)

/**
 * QueueCapsuleAnchor 表示顺序粘贴队列悬浮胶囊贴靠屏幕边缘的方位（右侧或底边）。
 */
type QueueCapsuleAnchor string

const (
	/** QueueAnchorRight 表示贴靠当前屏幕右侧边缘留白 16px。 */
	QueueAnchorRight QueueCapsuleAnchor = "right"
	/** QueueAnchorBottom 表示贴靠当前屏幕底部边缘居中留白 16px。 */
	QueueAnchorBottom QueueCapsuleAnchor = "bottom"
)

/**
 * Valid 判断队列胶囊停靠方位枚举是否合法。
 * @returns 合法返回 true。
 */
func (a QueueCapsuleAnchor) Valid() bool {
	return a == QueueAnchorRight || a == QueueAnchorBottom
}

/**
 * ComputeQueueCapsuleBounds 根据显示器可见工作区、停靠方位与展开状态计算不越界的胶囊矩形。
 * @param workArea 目标显示器可用工作区（已避让菜单栏与程序坞）。
 * @param anchor 停靠方位（right / bottom）。
 * @param expanded true 为展开态（336×400），false 为收起态（320×44）。
 * @returns 钳制在可见工作区内的逻辑窗口矩形。
 */
func ComputeQueueCapsuleBounds(workArea Rect, anchor QueueCapsuleAnchor, expanded bool) Rect {
	w := QueueCapsuleCollapsedWidth
	h := QueueCapsuleCollapsedHeight
	if expanded {
		w = QueueCapsuleExpandedWidth
		h = QueueCapsuleExpandedHeight
	}
	if workArea.Empty() {
		return Rect{X: QueueCapsuleEdgeMargin, Y: QueueCapsuleEdgeMargin, Width: w, Height: h}
	}

	margin := QueueCapsuleEdgeMargin
	maxW := maxInt(1, workArea.Width-margin*2)
	maxH := maxInt(1, workArea.Height-margin*2)
	if w > maxW {
		w = maxW
	}
	if h > maxH {
		h = maxH
	}

	var x, y int
	switch anchor {
	case QueueAnchorBottom:
		x = workArea.X + (workArea.Width-w)/2
		y = workArea.Bottom() - margin - h
	default:
		x = workArea.Right() - margin - w
		y = workArea.Bottom() - margin - h
	}

	x = clampInt(x, workArea.X+margin, maxInt(workArea.X+margin, workArea.Right()-margin-w))
	y = clampInt(y, workArea.Y+margin, maxInt(workArea.Y+margin, workArea.Bottom()-margin-h))
	return Rect{X: x, Y: y, Width: w, Height: h}
}

/**
 * QueueCapsuleOptions 配置顺序粘贴队列悬浮胶囊窗口控制器。
 */
type QueueCapsuleOptions struct {
	/** 窗口标题，留空时使用随界面语言变化的默认标题。 */
	Title string
	/** 原生毛玻璃材质，留空默认使用 mygo.VibrancyPopover。 */
	Vibrancy mygo.Vibrancy
	/** 初始停靠边缘（默认 QueueAnchorRight）。 */
	Anchor QueueCapsuleAnchor
	/** 初始安全模糊防录屏保护开关。 */
	ContentProtection bool
	/** 原生 UI 视图内容。 */
	Content mygo.Content
	/** 自定义窗口工厂（测试可注入 mock，生产留空默认使用 mygoWindowFactory）。 */
	WindowFactory WindowFactory
	/** 自定义屏幕提供者（测试可注入 mock，生产留空默认使用 MyGoScreenProvider）。 */
	ScreenProvider ScreenProvider
	/** 窗口关闭或隐藏回调。 */
	OnClosed func()
}

/**
 * QueueCapsuleController 管理边缘悬浮顺序粘贴队列胶囊的生命周期、展开收起尺寸与防录屏保护。
 * 所有原生窗口调用均在释放互斥锁之后执行，防止同步 delegate 重入死锁。
 */
type QueueCapsuleController struct {
	mu                sync.Mutex
	initMu            sync.Mutex
	title             func() string
	vibrancy          mygo.Vibrancy
	anchor            QueueCapsuleAnchor
	contentProtection bool
	content           mygo.Content
	factory           WindowFactory
	screens           ScreenProvider
	onClosed          func()
	win               NativeWindow
	visible           bool
	expanded          bool
	bounds            Rect
	cleanups          []func()
}

/**
 * NewQueueCapsuleController 创建顺序粘贴队列悬浮胶囊窗口控制器。
 * @param opts 胶囊窗口配置项。
 * @returns 初始化完成的控制器指针。
 */
func NewQueueCapsuleController(opts QueueCapsuleOptions) *QueueCapsuleController {
	title := locales.ToolsWindowQueue
	if custom := opts.Title; custom != "" {
		title = func() string { return custom }
	}
	vibrancy := opts.Vibrancy
	if vibrancy == mygo.VibrancyNone {
		vibrancy = mygo.VibrancyPopover
	}
	anchor := opts.Anchor
	if !anchor.Valid() {
		anchor = QueueAnchorRight
	}
	factory := opts.WindowFactory
	if factory == nil {
		factory = mygoWindowFactory
	}
	screens := opts.ScreenProvider
	if screens == nil {
		screens = MyGoScreenProvider{}
	}

	c := &QueueCapsuleController{
		title:             title,
		vibrancy:          vibrancy,
		anchor:            anchor,
		contentProtection: opts.ContentProtection,
		content:           opts.Content,
		factory:           factory,
		screens:           screens,
		onClosed:          opts.OnClosed,
	}
	c.bounds = c.computeBoundsForCursorLocked(false)
	return c
}

/**
 * WindowOptions 返回当前停靠方位与展开状态对应的真实 MyGo Panel 窗口创建参数。
 * @returns MyGo 窗口选项。
 */
func (c *QueueCapsuleController) WindowOptions() mygo.WindowOptions {
	c.mu.Lock()
	b := c.computeBoundsForCursorLocked(c.expanded)
	title := c.title()
	vibrancy := c.vibrancy
	prot := c.contentProtection
	content := c.content
	c.mu.Unlock()

	return buildQueueCapsuleWindowOptions(title, b, vibrancy, prot, content)
}

/**
 * Show 以 ShowInactive 非激活方式在光标所在屏边缘展示顺序粘贴队列胶囊，不打断原前台应用输入焦点。
 * @returns 展示后的窗口逻辑边界。
 */
func (c *QueueCapsuleController) Show() Rect {
	win := c.ensureWindow()
	c.RefreshTitle()

	c.mu.Lock()
	b := c.computeBoundsForCursorLocked(c.expanded)
	c.bounds = b
	c.visible = true
	c.mu.Unlock()

	win.SetBounds(b)
	win.ShowInactive()
	return b
}

/**
 * RefreshTitle 按当前界面语言重新设置窗口标题，须在主线程调用。窗口会隐藏复用，因此每次展示前也会执行。
 */
func (c *QueueCapsuleController) RefreshTitle() {
	c.mu.Lock()
	win, title := c.win, c.title()
	c.mu.Unlock()
	if setter, ok := win.(TitleSetter); ok {
		setter.SetTitle(title)
	}
}

/**
 * Hide 隐藏顺序粘贴队列悬浮胶囊并保留底层窗口实例以便下次毫秒级复用。
 */
func (c *QueueCapsuleController) Hide() {
	c.mu.Lock()
	win := c.win
	wasVisible := c.visible
	c.visible = false
	onClosed := c.onClosed
	c.mu.Unlock()

	if win != nil {
		win.Hide()
	}
	if wasVisible && onClosed != nil {
		onClosed()
	}
}

/**
 * IsVisible 查询悬浮胶囊当前是否处于显示状态。
 * @returns 显示返回 true。
 */
func (c *QueueCapsuleController) IsVisible() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.visible
}

/**
 * SetExpanded 切换胶囊收起态（320×44）与展开态（336×400），自动贴边重算并钳制边界。
 * @param expanded true 展开列表，false 收起为窄胶囊。
 * @returns 更新后的窗口逻辑边界。
 */
func (c *QueueCapsuleController) SetExpanded(expanded bool) Rect {
	c.mu.Lock()
	c.expanded = expanded
	b := c.computeBoundsForCursorLocked(expanded)
	c.bounds = b
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetBounds(b)
	}
	return b
}

/**
 * IsExpanded 查询胶囊当前是否处于展开态。
 * @returns 展开返回 true。
 */
func (c *QueueCapsuleController) IsExpanded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expanded
}

/**
 * SetAnchor 切换胶囊贴靠边缘方位（right / bottom）并实时刷新窗口位置。
 * @param anchor 目标停靠方位。
 * @returns 更新后的窗口逻辑边界。
 */
func (c *QueueCapsuleController) SetAnchor(anchor QueueCapsuleAnchor) Rect {
	if !anchor.Valid() {
		anchor = QueueAnchorRight
	}
	c.mu.Lock()
	c.anchor = anchor
	b := c.computeBoundsForCursorLocked(c.expanded)
	c.bounds = b
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetBounds(b)
	}
	return b
}

/**
 * SetContentProtection 同步切换悬浮胶囊防录屏内容保护（联动安全模糊模式）。
 * @param enabled true 禁止被屏幕共享与录屏捕获。
 */
func (c *QueueCapsuleController) SetContentProtection(enabled bool) {
	c.mu.Lock()
	c.contentProtection = enabled
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetContentProtection(enabled)
	}
}

/**
 * SetVibrancy 同步切换悬浮胶囊的原生毛玻璃材质（跟随浅色/深色主题切换）。
 * @param v 目标材质枚举。
 */
func (c *QueueCapsuleController) SetVibrancy(v mygo.Vibrancy) {
	if v == mygo.VibrancyNone {
		return
	}
	c.mu.Lock()
	c.vibrancy = v
	win := c.win
	c.mu.Unlock()

	if win != nil {
		win.SetVibrancy(v)
	}
}

/**
 * Bounds 返回控制器最近一次计算应用的窗口逻辑边界。
 * @returns 窗口逻辑矩形。
 */
func (c *QueueCapsuleController) Bounds() Rect {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bounds
}

/**
 * UpdateUI 线程安全地将更新函数投递到胶囊窗口的 UI 主线程执行。
 * @param fn 需要在主线程执行的信号更新函数。
 */
func (c *QueueCapsuleController) UpdateUI(fn func()) {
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
 * Destroy 销毁胶囊窗口并释放全部事件订阅。
 */
func (c *QueueCapsuleController) Destroy() {
	c.mu.Lock()
	win := c.win
	cleanups := c.cleanups
	c.win = nil
	c.cleanups = nil
	c.visible = false
	c.mu.Unlock()

	runCleanups(cleanups)
	if win != nil {
		win.Destroy()
	}
}

func (c *QueueCapsuleController) ensureWindow() NativeWindow {
	c.mu.Lock()
	if c.win != nil {
		w := c.win
		c.mu.Unlock()
		return w
	}
	c.mu.Unlock()

	c.initMu.Lock()
	defer c.initMu.Unlock()

	c.mu.Lock()
	if c.win != nil {
		w := c.win
		c.mu.Unlock()
		return w
	}
	b := c.computeBoundsForCursorLocked(c.expanded)
	opts := buildQueueCapsuleWindowOptions(c.title(), b, c.vibrancy, c.contentProtection, c.content)
	factory := c.factory
	c.mu.Unlock()

	win := factory(opts)
	var cleanups []func()
	if off := win.OnClose(func(quitting bool) bool {
		if quitting {
			return false
		}
		c.Hide()
		return true
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	c.mu.Lock()
	c.win = win
	c.bounds = b
	c.cleanups = append(c.cleanups, cleanups...)
	c.mu.Unlock()
	return win
}

func (c *QueueCapsuleController) computeBoundsForCursorLocked(expanded bool) Rect {
	screens := c.screens.Screens()
	cursor := c.screens.CursorPoint()
	var targetWorkArea Rect
	for _, sc := range screens {
		if sc.Bounds.ContainsPoint(cursor) || sc.WorkArea().ContainsPoint(cursor) {
			targetWorkArea = sc.WorkArea()
			break
		}
	}
	if targetWorkArea.Empty() {
		for _, sc := range screens {
			if sc.IsPrimary {
				targetWorkArea = sc.WorkArea()
				break
			}
		}
	}
	if targetWorkArea.Empty() && len(screens) > 0 {
		targetWorkArea = screens[0].WorkArea()
	}
	return ComputeQueueCapsuleBounds(targetWorkArea, c.anchor, expanded)
}

func buildQueueCapsuleWindowOptions(
	title string,
	bounds Rect,
	vibrancy mygo.Vibrancy,
	contentProtection bool,
	content mygo.Content,
) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             title,
		Width:             bounds.Width,
		Height:            bounds.Height,
		Position:          &mygo.Point{X: bounds.X, Y: bounds.Y},
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		Vibrancy:          vibrancy,
		CornerRadius:      QueueCapsuleCornerRadius,
		AlwaysOnTop:       true,
		ContentProtection: contentProtection,
		Panel:             true,
		SkipTaskbar:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		FullScreen:        false,
		Content:           content,
	}
}
