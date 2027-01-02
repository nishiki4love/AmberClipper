/**
 * @file app_instance.go
 * @description 单实例约束。两个进程同时运行会有两个剪贴板监听器写同一份资料库，因此在打开资料库之前就要确定只有一个实例，
 * 后启动的进程把主面板交给已在运行的实例呼出，然后退出。
 */
package main

import "github.com/egoist/mygo"

/** instanceGuard 为单实例约束所需的应用接口，由 mygo.App 实现。回调均在界面线程执行。 */
type instanceGuard interface {
	RequestSingleInstanceLock() bool
	OnSecondInstance(fn func(args []string, workingDir string)) (off func())
	OnActivate(fn func(hasVisibleWindows bool)) (off func())
}

/** launchGuard 返回本次启动使用的单实例约束。性能实测与端到端测试使用独立资料库，可以与正在运行的正式应用并存。 */
func launchGuard() instanceGuard {
	if probe.configure != nil {
		return isolatedLaunch{}
	}
	return mygo.App
}

/** isolatedLaunch 不占用单实例锁，也不响应再次启动。 */
type isolatedLaunch struct{}

func (isolatedLaunch) RequestSingleInstanceLock() bool                { return true }
func (isolatedLaunch) OnSecondInstance(func([]string, string)) func() { return func() {} }
func (isolatedLaunch) OnActivate(func(bool)) func()                   { return func() {} }

/** instanceReveal 响应再次启动，呼出主面板。启动尚未完成时先记下，就绪后补做。只在界面线程访问。 */
type instanceReveal struct {
	app     *amberApp
	pending bool
}

/**
 * claimSingleInstance 取得单实例锁并登记再次启动时的处理。须在打开资料库之前调用。
 * @returns 已有实例在运行时返回 nil，调用方应立即退出。
 */
func claimSingleInstance(guard instanceGuard) *instanceReveal {
	if !guard.RequestSingleInstanceLock() {
		return nil
	}
	r := &instanceReveal{}
	guard.OnSecondInstance(func([]string, string) { r.reveal() })
	// 在访达中再次打开正在运行的应用时，macOS 不会启动第二个进程，只通知原进程重新激活。
	guard.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			r.reveal()
		}
	})
	return r
}

func (r *instanceReveal) reveal() {
	r.pending = r.app == nil || !r.app.showPanel()
}

/** started 登记已经启动的应用，并补做启动期间收到的呼出请求。 */
func (r *instanceReveal) started(app *amberApp) {
	r.app = app
	if r.pending {
		r.reveal()
	}
}

/**
 * showPanel 呼出主面板，已经显示时把它带到最前。资料库迁移期间同样可以呼出，用户才能看到进度。
 * @returns 主面板尚未创建时返回 false。
 */
func (a *amberApp) showPanel() bool {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel == nil {
		return false
	}
	panel.Show()
	return true
}
