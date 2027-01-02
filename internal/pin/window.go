/**
 * @file internal/pin/window.go
 * @description 桌面悬浮贴图窗口的原生抽象接口与 MyGo v1.0.0-beta.19 生产适配层。
 * 通过小接口隔离 *mygo.Window，确保无 GUI 单元测试可完整验证窗口边界、透明度、穿透与销毁行为。
 */
package pin

import (
	"math"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * NativeWindow 抽象贴图引擎所需的最小原生窗口能力集合，隔离对真实 *mygo.Window 的直接依赖。
 */
type NativeWindow interface {
	/** Show 显示悬浮贴图窗口。 */
	Show()
	/** ShowInactive 在不抢占当前前台焦点的情况下显示贴图窗口。 */
	ShowInactive()
	/** Hide 隐藏贴图窗口。 */
	Hide()
	/** Bounds 读取窗口当前屏幕边界。 */
	Bounds() domain.Rect
	/** SetBounds 更新窗口屏幕位置与逻辑尺寸。 */
	SetBounds(r domain.Rect)
	/** SetOpacity 设置窗口整体不透明度（0.1 至 1.0）。 */
	SetOpacity(v float64)
	/** SetIgnoreMouseEvents 切换窗口鼠标事件穿透状态。 */
	SetIgnoreMouseEvents(v bool)
	/** SetInputRegion 限制窗口仅在给定局部矩形集合内接收鼠标事件，其余区域穿透到底层；传 nil 恢复全窗接收。 */
	SetInputRegion(rects []mygo.Rectangle)
	/** SetAlwaysOnTop 设置窗口置顶悬浮状态。 */
	SetAlwaysOnTop(v bool)
	/** SetVisibleOnAllWorkspaces 设置窗口是否跨全屏桌面空间显示。 */
	SetVisibleOnAllWorkspaces(v bool)
	/** OnMove 监听窗口移动事件，返回取消订阅函数。 */
	OnMove(fn func()) (off func())
	/** OnClose 监听窗口关闭事件，返回 true 可拦截默认关闭流程。 */
	OnClose(fn func(quitting bool) bool) (off func())
	/** Update 将 UI 状态变更安全切回 UI 主线程执行。 */
	Update(fn func())
	/** Destroy 销毁原生窗口并释放系统资源。 */
	Destroy()
	/** Raw 返回底层真实 *mygo.Window 句柄；在无头测试替身中可返回 nil。 */
	Raw() *mygo.Window
}

/**
 * WindowFactory 定义创建单个贴图原生窗口的工厂函数签名。
 */
type WindowFactory func(opts mygo.WindowOptions) NativeWindow

/**
 * SpacesConfigurator 定义配置贴图窗口跨全屏空间行为的可注入扩展点，
 * 用于在生产环境中解耦 macOS 原生 maccapture 模块。
 */
type SpacesConfigurator func(win *mygo.Window, acrossSpaces bool) error

/**
 * defaultWindowFactory 为生产环境默认工厂，基于 mygo.NewWindow 创建无边框置顶 Panel 窗口。
 * @param opts MyGo 原生窗口创建参数。
 * @returns 适配后的 NativeWindow 实例。
 */
func defaultWindowFactory(opts mygo.WindowOptions) NativeWindow {
	return &mygoPinWindow{w: mygo.NewWindow(opts)}
}

/**
 * mygoPinWindow 将 *mygo.Window 适配为 NativeWindow 接口。
 */
type mygoPinWindow struct {
	w *mygo.Window
}

func (a *mygoPinWindow) Show()         { a.w.Show() }
func (a *mygoPinWindow) ShowInactive() { a.w.ShowInactive() }
func (a *mygoPinWindow) Hide()         { a.w.Hide() }

func (a *mygoPinWindow) Bounds() domain.Rect {
	b := a.w.Bounds()
	return domain.Rect{
		X:      float64(b.X),
		Y:      float64(b.Y),
		Width:  float64(b.Width),
		Height: float64(b.Height),
	}
}

func (a *mygoPinWindow) SetBounds(r domain.Rect) {
	a.w.SetBounds(mygo.Rectangle{
		X:      int(math.Round(r.X)),
		Y:      int(math.Round(r.Y)),
		Width:  max(int(math.Round(r.Width)), 1),
		Height: max(int(math.Round(r.Height)), 1),
	})
}

func (a *mygoPinWindow) SetOpacity(v float64)              { a.w.SetOpacity(v) }
func (a *mygoPinWindow) SetIgnoreMouseEvents(v bool)       { a.w.SetIgnoreMouseEvents(v) }
func (a *mygoPinWindow) SetInputRegion(r []mygo.Rectangle) { a.w.SetInputRegion(r) }
func (a *mygoPinWindow) SetAlwaysOnTop(v bool)             { a.w.SetAlwaysOnTop(v) }
func (a *mygoPinWindow) SetVisibleOnAllWorkspaces(v bool)  { a.w.SetVisibleOnAllWorkspaces(v) }
func (a *mygoPinWindow) OnMove(fn func()) func()           { return a.w.OnMove(fn) }
func (a *mygoPinWindow) Update(fn func())                  { a.w.Update(fn) }
func (a *mygoPinWindow) Destroy()                          { a.w.Destroy() }
func (a *mygoPinWindow) Raw() *mygo.Window                 { return a.w }

func (a *mygoPinWindow) OnClose(fn func(quitting bool) bool) func() {
	return a.w.OnClose(func(e *mygo.CloseEvent) {
		if fn != nil && fn(e.Quitting) {
			e.PreventDefault()
		}
	})
}
