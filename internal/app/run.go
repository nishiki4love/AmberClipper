/**
 * @file internal/app/run.go
 * @description 应用启动入口与单实例约束，协调进程锁、再次启动唤起主面板与测试探针钩子。
 */
package app

import (
	"errors"
	"log"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/internal/update"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * probe 供性能实测与真窗口端到端测试复用正式启动流程；常规构建中两个函数均为空。
 */
var probe struct {
	/** configure 在创建应用前调整依赖注入选项。 */
	configure func(*amberAppOptions)
	/** started 在原生窗口与后台任务就绪后启动探测。 */
	started func(*amberApp)
}

/**
 * main 为 AmberClipper 进程入口，负责构建应用实例并交由 MyGo 原生事件循环托管生命周期。
 */
func Run() {
	instance := claimSingleInstance(launchGuard())
	if instance == nil {
		return
	}
	// 更新插件必须在事件循环启动前注册；未配置更新源时它保持停用，不会联网。
	mygo.Use(update.Plugin())
	opts := amberAppOptions{UpdateBackend: update.PluginBackend{}, KeepRunning: mygo.Power.KeepRunning}
	useSystemLanguage(&opts)
	if probe.configure != nil {
		probe.configure(&opts)
	}
	application, err := newAmberApp(opts)
	var problem *dataDirProblem
	if err != nil && !errors.As(err, &problem) {
		log.Fatalf("AmberClipper 启动失败: %v", err)
	}

	// 菜单栏常驻应用在所有窗口关闭或隐藏后继续在后台驻留。
	window.ConfigureMenuBarApp()
	mygo.App.OnWindowAllClosed(func() {})
	closeApplication := func() {
		if application != nil {
			application.Close()
		}
	}
	mygo.App.OnQuit(closeApplication)
	mygo.App.WhenReady(func() {
		if application == nil {
			// 资料库位置不可用，系统对话框要等事件循环就绪才能显示，因此在这里询问并重新构建。
			if application, err = launchAmberApp(opts, askDataDirProblem); err != nil {
				if !errors.Is(err, errLaunchDeclined) {
					log.Printf("amberclipper: 启动失败: %v", err)
					mygo.Dialog.Error(locales.DialogLaunchFailed(), locales.DialogLaunchFailedDetail())
				}
				mygo.App.Quit()
				return
			}
		}
		application.startRuntime()
		instance.started(application)
		if probe.started != nil {
			probe.started(application)
		}
	})

	if err := mygo.App.Run(); err != nil {
		closeApplication()
		log.Fatal(err)
	}
}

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

func (isolatedLaunch) RequestSingleInstanceLock() bool { return true }

func (isolatedLaunch) OnSecondInstance(func([]string, string)) func() { return func() {} }

func (isolatedLaunch) OnActivate(func(bool)) func() { return func() {} }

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
