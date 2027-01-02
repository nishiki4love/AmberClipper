/**
 * @file internal/window/cursor_list.go
 * @description 光标极速列表浮窗控制器：在光标附近呼出独立的非激活毛玻璃小窗。
 * 与主面板控制器完全独立，不读写吸附状态机，因此呼出与退出都不会改变主面板的停靠记忆。
 */
package window

import (
	"sync"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** DefaultCursorListWidth 为极速列表宽度（DIP）。 */
	DefaultCursorListWidth = 320
	/** cursorListGap 为列表与光标的间距，避免窗口出现时鼠标正压在第一行上。 */
	cursorListGap = 10
	/** cursorListCornerRadius 为极速列表圆角。 */
	cursorListCornerRadius = 16
)

/**
 * CursorListOptions 配置极速列表控制器。
 */
type CursorListOptions struct {
	/** Content 为列表原生 UI 内容，窗口复用期间只构建一次。 */
	Content mygo.Content
	/** Vibrancy 为毛玻璃材质。 */
	Vibrancy mygo.Vibrancy
	/** ContentProtection 为初始防录屏状态，跟随安全模糊开关。 */
	ContentProtection bool
	/** WindowFactory 与 ScreenProvider 供测试注入，留空使用 MyGo 默认实现。 */
	WindowFactory  WindowFactory
	ScreenProvider ScreenProvider
}

/**
 * CursorListController 管理极速列表窗口的创建、定位与显隐。
 * 原生窗口调用均在释放互斥锁之后执行，避免失焦回调同步重入造成死锁。
 */
type CursorListController struct {
	mu        sync.Mutex
	opts      CursorListOptions
	factory   WindowFactory
	screens   ScreenProvider
	win       NativeWindow
	cleanups  []func()
	visible   bool
	closed    bool
	vibrancy  mygo.Vibrancy
	protected bool
}

/**
 * NewCursorListController 创建极速列表控制器，窗口延迟到首次呼出时创建。
 */
func NewCursorListController(opts CursorListOptions) *CursorListController {
	c := &CursorListController{
		opts:      opts,
		factory:   opts.WindowFactory,
		screens:   opts.ScreenProvider,
		vibrancy:  opts.Vibrancy,
		protected: opts.ContentProtection,
	}
	if c.factory == nil {
		c.factory = mygoWindowFactory
	}
	if c.screens == nil {
		c.screens = MyGoScreenProvider{}
	}
	if c.vibrancy == "" {
		c.vibrancy = mygo.VibrancyPopover
	}
	return c
}

/**
 * ComputeCursorListBounds 计算列表窗口矩形：默认位于光标右下方，
 * 空间不足时翻转到左侧或上方，最后钳制在光标所在屏幕的可见区内。
 */
func ComputeCursorListBounds(cursor Point, screens []ScreenInfo, width, height int) Rect {
	out := Rect{X: cursor.X + cursorListGap, Y: cursor.Y + cursorListGap, Width: width, Height: height}
	if len(screens) == 0 {
		return out
	}
	// 光标可能落在菜单栏等可见区之外，按完整屏幕边界判断归属，找不到时退回主屏。
	target := screens[0]
	for _, sc := range screens {
		if sc.IsPrimary {
			target = sc
		}
	}
	for _, sc := range screens {
		b := sc.Bounds
		if cursor.X >= b.X && cursor.X < b.X+b.Width && cursor.Y >= b.Y && cursor.Y < b.Y+b.Height {
			target = sc
			break
		}
	}
	area := target.VisibleBounds
	out.Width = min(width, area.Width)
	out.Height = min(height, area.Height)
	if out.X+out.Width > area.X+area.Width {
		out.X = cursor.X - cursorListGap - out.Width
	}
	if out.Y+out.Height > area.Y+area.Height {
		out.Y = cursor.Y - cursorListGap - out.Height
	}
	out.X = max(area.X, min(out.X, area.X+area.Width-out.Width))
	out.Y = max(area.Y, min(out.Y, area.Y+area.Height-out.Height))
	return out
}

/**
 * Show 在光标附近展示列表并取得键盘焦点；窗口为非激活面板，原前台应用保持激活。
 * @param height 本次内容所需高度（DIP）。
 */
func (c *CursorListController) Show(height int) {
	bounds := ComputeCursorListBounds(c.screens.CursorPoint(), c.screens.Screens(), DefaultCursorListWidth, height)
	win := c.ensureWindow(bounds)
	if win == nil {
		return
	}
	win.SetBounds(bounds)
	c.mu.Lock()
	c.visible = true
	c.mu.Unlock()
	win.Show()
}

/**
 * Hide 隐藏列表，窗口保留以便下次快速呼出。
 */
func (c *CursorListController) Hide() {
	c.mu.Lock()
	win := c.win
	was := c.visible
	c.visible = false
	c.mu.Unlock()
	if was && win != nil {
		win.Hide()
	}
}

/**
 * IsVisible 返回列表当前是否可见。
 */
func (c *CursorListController) IsVisible() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.visible
}

/**
 * SetVibrancy 跟随主题深浅切换毛玻璃材质。
 */
func (c *CursorListController) SetVibrancy(v mygo.Vibrancy) {
	c.mu.Lock()
	c.vibrancy = v
	win := c.win
	c.mu.Unlock()
	if win != nil {
		win.SetVibrancy(v)
	}
}

/**
 * SetContentProtection 跟随安全模糊切换防录屏。
 */
func (c *CursorListController) SetContentProtection(on bool) {
	c.mu.Lock()
	c.protected = on
	win := c.win
	c.mu.Unlock()
	if win != nil {
		win.SetContentProtection(on)
	}
}

/**
 * Close 销毁窗口并注销监听，之后的 Show 不再生效。
 */
func (c *CursorListController) Close() {
	c.mu.Lock()
	win, cleanups := c.win, c.cleanups
	c.win, c.cleanups = nil, nil
	c.visible = false
	c.closed = true
	c.mu.Unlock()
	runCleanups(cleanups)
	if win != nil {
		win.Destroy()
	}
}

/**
 * ensureWindow 首次呼出时创建隐藏窗口并挂载失焦隐藏。仅在主线程由 Show 调用。
 */
func (c *CursorListController) ensureWindow(bounds Rect) NativeWindow {
	c.mu.Lock()
	if c.closed || c.win != nil {
		win := c.win
		c.mu.Unlock()
		return win
	}
	opts := mygo.WindowOptions{
		Title:             locales.QuickListWindow(),
		Width:             bounds.Width,
		Height:            bounds.Height,
		Position:          &mygo.Point{X: bounds.X, Y: bounds.Y},
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		Vibrancy:          c.vibrancy,
		CornerRadius:      cursorListCornerRadius,
		AlwaysOnTop:       true,
		ContentProtection: c.protected,
		Panel:             true,
		SkipTaskbar:       true,
		DisableMove:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		Content:           c.opts.Content,
	}
	c.mu.Unlock()

	win := c.factory(opts)
	if win == nil {
		return nil
	}
	offs := []func(){
		win.OnBlur(c.Hide),
		win.OnClose(func(quitting bool) bool {
			if quitting {
				return false
			}
			c.Hide()
			return true
		}),
	}
	c.mu.Lock()
	c.win = win
	c.cleanups = offs
	c.mu.Unlock()
	return win
}
