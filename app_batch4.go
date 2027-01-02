/**
 * @file app_batch4.go
 * @description 批次 4（上下文关联、端到端加密同步、资料库迁移与界面语言）应用编排的主体部分：
 * 1. 启动时按引导文件定位资料库，位置不可用时交给用户决定，绝不静默新建空库；
 * 2. 资料库迁移：暂停全部会写库的后台任务，界面线程在冻结期间不触碰数据库，结束后统一恢复；
 * 3. 图片速览的邻近记录、按原类型复制与界面语言切换。
 * 同步引擎的接线见 app_batch4_sync.go。
 *
 * 线程约定：migrationRuntime 中未特别说明的字段由 amberApp.mu 保护。迁移在后台执行，界面更新一律经 dispatchToUI。
 */
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** frozenCloseWait 为资料库保持冻结时，退出流程等待后台任务的上限。等待解冻的任务永远不会自行结束。 */
	frozenCloseWait = 2 * time.Second
)

/** errMigrationBusy 为迁移期间被拦截的界面回调返回的错误。 */
var errMigrationBusy = usertext.New("amberclipper: storage migration in progress", locales.AppMigrationBusy)

// ---------- 1. 资料库定位与启动 ----------

/**
 * dataDirProblem 表示引导文件指向的资料库当前无法使用。此时不得打开任何资料库，由用户决定下一步。
 */
type dataDirProblem struct {
	/** Dir 为配置的资料库位置，引导文件损坏时未知，为空。 */
	Dir string
	Err error
}

func (p *dataDirProblem) Error() string {
	return fmt.Sprintf("amberclipper: 资料库位置不可用 %q: %v", p.Dir, p.Err)
}

func (p *dataDirProblem) Unwrap() error { return p.Err }

/**
 * dataDirChoice 为用户在资料库不可用时的选择。
 */
type dataDirChoice int

const (
	/** dataDirQuit 为零值：对话框异常关闭时按退出处理，不会误建资料库。 */
	dataDirQuit dataDirChoice = iota
	dataDirRetry
	dataDirUseDefault
)

/** errLaunchDeclined 表示用户在资料库不可用时选择退出。 */
var errLaunchDeclined = errors.New("amberclipper: launch declined by user")

/**
 * resolveLibraryDirs 确定资料库目录与存放引导文件的固定目录，只读，不创建任何文件。
 * 显式给出 DataDir 时直接使用它，供测试与调试绕过引导文件。
 */
func resolveLibraryDirs(opts amberAppOptions) (dataDir, bootstrapDir string, err error) {
	dataDir, bootstrapDir = strings.TrimSpace(opts.DataDir), strings.TrimSpace(opts.BootstrapDir)
	if bootstrapDir == "" {
		bootstrapDir = dataDir
	}
	if bootstrapDir == "" {
		if bootstrapDir, err = storage.DefaultDataDir(); err != nil {
			return "", "", fmt.Errorf("amberclipper: 解析默认数据目录失败: %w", err)
		}
	}
	if bootstrapDir, err = filepath.Abs(bootstrapDir); err != nil {
		return "", "", fmt.Errorf("amberclipper: 解析默认数据目录失败: %w", err)
	}
	switch {
	case dataDir != "":
		return dataDir, bootstrapDir, nil
	case opts.UseDefaultLibrary:
		return bootstrapDir, bootstrapDir, nil
	}
	if dataDir, err = storage.ResolveDataDir(bootstrapDir); err != nil {
		return "", "", &dataDirProblem{Dir: dataDir, Err: err}
	}
	return dataDir, bootstrapDir, nil
}

/**
 * launchAmberApp 构建应用，资料库位置不可用时反复询问用户，直到成功、失败或用户退出。
 * @param ask 展示问题并返回用户的选择，在主线程调用。
 * @returns 用户选择退出时返回 errLaunchDeclined。
 */
func launchAmberApp(opts amberAppOptions, ask func(*dataDirProblem) dataDirChoice) (*amberApp, error) {
	for {
		app, err := newAmberApp(opts)
		var problem *dataDirProblem
		if !errors.As(err, &problem) {
			return app, err
		}
		switch ask(problem) {
		case dataDirRetry:
		case dataDirUseDefault:
			opts.UseDefaultLibrary = true
		default:
			return nil, errLaunchDeclined
		}
	}
}

/**
 * askDataDirProblem 弹出系统对话框说明资料库不可用，并给出重试、使用默认位置与退出三个选择。
 */
func askDataDirProblem(problem *dataDirProblem) dataDirChoice {
	// 菜单栏应用启动时不在前台，不激活的话对话框会被其他窗口挡住。
	mygo.App.Focus()
	opts := dataDirProblemMessage(problem)
	res, err := mygo.Dialog.Message(opts)
	if err != nil {
		log.Printf("amberclipper: 无法显示资料库位置提示: %v", err)
		return dataDirQuit
	}
	return []dataDirChoice{dataDirRetry, dataDirUseDefault, dataDirQuit}[min(max(res.Button, 0), 2)]
}

/**
 * dataDirProblemMessage 生成对话框内容。必须说清默认位置是另一份资料库，避免用户误以为历史已经丢失。
 */
func dataDirProblemMessage(problem *dataDirProblem) mygo.MessageOptions {
	reason := locales.DialogLibraryCheckDisk()
	if problem.Dir != "" {
		reason = locales.DialogLibraryUnreadable(problem.Dir)
	}
	if errors.Is(problem.Err, storage.ErrBootstrapCorrupt) {
		reason = locales.DialogLibraryRecordCorrupt()
	}
	return mygo.MessageOptions{
		Type:         mygo.MessageWarning,
		Title:        "AmberClipper",
		Message:      locales.DialogLibraryMissing(),
		Detail:       reason + "\n\n" + locales.DialogLibraryDefaultNote(),
		Buttons:      []string{locales.CommonRetry(), locales.DialogUseDefaultLocation(), locales.CommonQuit()},
		CancelButton: 2,
	}
}

// ---------- 2. 资料库迁移 ----------

/**
 * migrationRuntime 保存资料库迁移的运行期状态。
 */
type migrationRuntime struct {
	svc *migration.Service
	/** temporary 表示本次运行临时使用默认位置的资料库，引导文件仍指向原位置，期间不允许迁移。 */
	temporary bool
	/** active 在迁移期间为 true，需要重启才能完成切换时保持为 true。只在持有 amberApp.mu 时修改，可在任意线程读取。 */
	active atomic.Bool
	/** restartRequired 表示资料库会一直冻结到进程退出。 */
	restartRequired atomic.Bool
	cancel          context.CancelFunc
	/** deferred 为迁移期间积压的界面回调。它们大多会读写数据库，在界面线程上执行会一直等到解冻。 */
	deferred []func()
	/** results 按旧目录保存本次运行中的迁移结果，移除旧数据时用来报告没有搬走的文件。清单中的文件名是明文内容的哈希，只留在内存里。 */
	results map[string]*migration.Result
	/** oldData 为最近一次读到的旧资料库登记，由 amberApp.mu 保护。 */
	oldData []migration.OldData
}

/**
 * initStorageMigration 创建迁移服务。须在资料库打开之后、界面动作装配之前调用。
 */
func (a *amberApp) initStorageMigration() error {
	svc, err := migration.New(migration.Options{Store: a.store, BootstrapDir: a.bootstrapDir})
	if err != nil {
		return fmt.Errorf("amberclipper: 初始化资料库迁移服务失败: %w", err)
	}
	a.migration.svc = svc
	a.migration.temporary = a.opts.UseDefaultLibrary
	a.migration.results = map[string]*migration.Result{}
	return nil
}

/**
 * migrating 判断资料库是否因迁移而锁定，可在任意线程调用。
 */
func (a *amberApp) migrating() bool { return a.migration.active.Load() }

/**
 * runOrDefer 立即执行 fn；迁移期间改为排队，结束后在界面线程补做。供窗口事件这类不能丢弃的写入使用，须在界面线程调用。
 */
func (a *amberApp) runOrDefer(fn func()) {
	if !a.deferWhileMigrating(fn) {
		fn()
	}
}

/**
 * deferWhileMigrating 在迁移期间把回调加入积压队列。
 * @returns 是否已经排队。
 */
func (a *amberApp) deferWhileMigrating(fn func()) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.migration.active.Load() {
		return false
	}
	a.migration.deferred = append(a.migration.deferred, fn)
	return true
}

/**
 * blockedByMigration 在迁移期间给出提示并返回 true。主面板会随之显示，用户才能看到提示与迁移进度。
 */
func (a *amberApp) blockedByMigration() bool {
	if !a.migrating() {
		return false
	}
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
	a.dispatchToUI(func() { a.state.ShowToast(locales.AppMigrationBusy()) })
	return true
}

/**
 * unlessMigrating 包装全局快捷键与托盘动作，迁移期间只提示不执行。
 */
func (a *amberApp) unlessMigrating(fn func()) func() {
	return func() {
		if !a.blockedByMigration() {
			fn()
		}
	}
}

/**
 * guardUIActions 让界面动作在迁移期间直接返回。迁移弹窗已经挡住了正常操作，这里防止计时器、焦点变化等
 * 不经过点击的路径在界面线程上访问冻结的数据库。逐个动作手写判断容易遗漏，因此按字段统一包装。
 */
func guardUIActions(actions reflect.Value, blocked func() bool) {
	errType := reflect.TypeFor[error]()
	for i := range actions.NumField() {
		field := actions.Field(i)
		switch name := actions.Type().Field(i).Name; {
		case name == "StorageMigration" || name == "OnHidePanel" || name == "OnResetCenter":
			// 迁移弹窗自身的动作，以及不访问数据库的窗口操作。
		case field.Kind() == reflect.Struct:
			guardUIActions(field, blocked)
		case field.Kind() == reflect.Func && !field.IsNil():
			inner := reflect.ValueOf(field.Interface())
			field.Set(reflect.MakeFunc(field.Type(), func(args []reflect.Value) []reflect.Value {
				if !blocked() {
					return inner.Call(args)
				}
				out := make([]reflect.Value, field.Type().NumOut())
				for j := range out {
					out[j] = reflect.Zero(field.Type().Out(j))
					if field.Type().Out(j) == errType {
						out[j] = reflect.ValueOf(&errMigrationBusy).Elem()
					}
				}
				return out
			}))
		}
	}
}

/**
 * storageMigrationActions 返回资料库位置与迁移弹窗的业务回调。
 */
func (a *amberApp) storageMigrationActions() amberui.StorageMigrationActions {
	reveal := func(dir string) {
		if err := a.bridge.RevealInFinder(dir); err != nil {
			a.showSettingsError(locales.AppRevealFolderFailed)
		}
	}
	return amberui.StorageMigrationActions{
		OnChooseDir:      a.chooseMigrationTarget,
		OnRestoreDefault: a.restoreDefaultLibrary,
		OnReloadRetained: a.reloadRetainedLibraries,
		OnRemoveRetained: a.removeRetainedLibrary,
		OnForgetRetained: a.forgetRetainedLibrary,
		OnStart:          a.startStorageMigration,
		OnCancel: func() {
			a.mu.Lock()
			cancel := a.migration.cancel
			a.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		},
		OnRevealDir:     reveal,
		OnRemoveOldData: a.removeMigratedData,
		OnRestart: func() {
			if a.opts.Relaunch != nil {
				a.opts.Relaunch()
				return
			}
			mygo.App.Relaunch()
		},
	}
}

/**
 * chooseMigrationTarget 选择新位置并在后台预检，通过后才打开确认页，避免用户确认之后才得知不可用。
 */
func (a *amberApp) chooseMigrationTarget() {
	if a.blockTemporaryMigration() {
		return
	}
	pick := a.opts.OpenMigrationDirDialog
	if pick == nil {
		pick = openMigrationDirDialog
	}
	a.goBackground(func() {
		dir, err := a.pickInSettings(pick)
		if err != nil {
			a.postToUI(func() { a.showSettingsError(locales.AppOpenFolderPanelFailed) })
			return
		}
		if dir != "" {
			a.precheckMigration(dir, nil)
		}
	})
}

/**
 * openMigrationDirDialog 弹出系统目录选择面板，取消时返回空字符串。
 */
func openMigrationDirDialog() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:             locales.DialogLibraryMoveTitle(),
		Message:           locales.DialogLibraryMoveMessage(),
		ButtonLabel:       locales.CommonChooseFolder(),
		Directory:         true,
		CreateDirectories: true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

/**
 * startStorageMigration 在界面线程完成迁移前的收尾，随后把迁移交给后台。
 * 从这里返回之后直到迁移结束，界面线程上不再有任何数据库访问：界面动作经 guardUIActions 拦截，
 * 此前已经入队的回调在执行时由 postToUI 再次判断并改为积压。
 */
func (a *amberApp) startStorageMigration(target string) {
	if a.migration.temporary {
		a.failMigration(locales.AppTemporaryLibrary)
		return
	}
	a.cancelRulePreview()
	a.abandonVaultOp()
	a.cancelDelayedCapture()
	a.closeCaptureOverlay()
	a.closeScrollCapture()
	a.vaultSvc.LockAll()
	a.state.LockAllPinboards()
	a.state.ClearRevealedSecrets()
	downloadEnded := a.stopModelDownload()
	restoreWindows := a.hideAuxiliaryWindows()

	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	if a.closed || a.migration.active.Load() {
		a.mu.Unlock()
		cancel()
		return
	}
	a.migration.cancel = cancel
	a.migration.active.Store(true)
	a.mu.Unlock()

	a.goBackground(func() {
		defer cancel()
		a.runStorageMigration(ctx, target, downloadEnded, restoreWindows)
	})
}

/**
 * runStorageMigration 在后台执行迁移，并在结束后恢复全部服务。
 */
func (a *amberApp) runStorageMigration(ctx context.Context, target string, downloadEnded <-chan struct{}, restoreWindows func()) {
	m := a.state.StorageMigration
	a.pauseForMigration(ctx, downloadEnded)
	res, err := a.migration.svc.Migrate(ctx, target, func(p migration.Progress) {
		if hook := a.opts.OnMigrationProgress; hook != nil {
			hook(p)
		}
		a.dispatchToUI(func() {
			m.SetProgress(amberui.StorageMigrationProgress{
				Phase: amberui.StorageMigrationPhase(p.Phase), CurrentFile: p.CurrentFile,
				FilesDone: int64(p.DoneFiles), FilesTotal: int64(p.TotalFiles),
				BytesDone: p.DoneBytes, BytesTotal: p.TotalBytes, Cancelable: p.Cancelable,
			})
		})
	})
	if err != nil {
		log.Printf("amberclipper: 移动资料库未完成: %s", migrationLogText(err))
	}
	if errors.Is(err, migration.ErrRestartRequired) {
		// 资料库会一直冻结到退出，后台服务不再恢复，只留下重启入口。
		a.migration.restartRequired.Store(true)
		a.batch3.moveMu.Unlock()
		a.dispatchToUI(func() {
			m.RequireRestart()
			a.presentSettings()
		})
		return
	}

	if err == nil {
		// 新旧目录的文件内容一致，旧路径在移除旧数据之前仍然有效，更新顺序不影响正在显示的图片。
		a.modelMgr.SetDataDir(res.TargetDir)
		amberui.ClearThumbnails()
	}
	a.mu.Lock()
	a.migration.active.Store(false)
	a.migration.cancel = nil
	pending := a.migration.deferred
	a.migration.deferred = nil
	if err == nil {
		a.migration.results[res.SourceDir] = res
	}
	a.mu.Unlock()
	a.batch3.moveMu.Unlock()
	a.resumeAfterMigration()

	a.dispatchToUI(func() {
		for _, fn := range pending {
			fn()
		}
		if err == nil {
			a.rebaseViewerItems(res.SourceDir, res.TargetDir)
		}
		a.reloadAllData()
		a.refreshQueueSnapshot()
		a.syncOCRModelCard()
		restoreWindows()
		switch {
		case err == nil:
			a.finishMigration(res)
		case errors.Is(err, context.Canceled):
			m.Canceled()
		default:
			a.failMigration(func() string { return migrationErrorText(err) })
		}
		// 移动往往需要几分钟，用户多半已经切到别的应用，主面板随之隐藏，结果页要主动出现。
		a.presentSettings()
		a.reloadRetainedLibraries()
	})
}

/**
 * pauseForMigration 停下全部会读写资料库的后台服务并等待它们退出。迁移模块自身也会冻结数据库，
 * 先停下服务可以避免一批任务卡在冻结的连接上，也让采集游标停在已入库的位置。
 */
func (a *amberApp) pauseForMigration(ctx context.Context, downloadEnded <-chan struct{}) {
	a.suspendSync(ctx)
	a.monitor.Stop()
	a.expiry.Stop()
	a.trashSched.Stop()
	// 归组与加密编辑由多次写入组成，等进行中的一次完成，并阻止新的开始。
	a.batch3.moveMu.Lock()
	// 模型文件不受资料库冻结约束，半成品不能留给复制步骤。
	if downloadEnded != nil {
		<-downloadEnded
	}
	if err := a.onnxSession.Release(); err != nil {
		log.Printf("amberclipper: 迁移前释放增强识别模型失败: %v", err)
	}
}

/**
 * resumeAfterMigration 恢复后台服务，成功、失败与取消都会执行。应用正在退出时不再启动。
 */
func (a *amberApp) resumeAfterMigration() {
	if a.ctx.Err() != nil {
		return
	}
	a.startBackgroundServices()
	// 迁移期间到期的凭证立即销毁，不等下一次巡检。
	if _, err := a.expiry.PurgeOnce(a.ctx); err != nil && a.ctx.Err() == nil {
		log.Printf("amberclipper: 迁移后销毁到期凭证失败: %v", err)
	}
	a.resumeSync()
}

/**
 * startBackgroundServices 启动剪贴板监听、敏感凭证定时销毁与回收站清理，重复调用没有影响。
 */
func (a *amberApp) startBackgroundServices() {
	a.monitor.Start(a.ctx)
	a.expiry.Start(a.ctx)
	a.trashSched.Start(a.ctx)
}

/**
 * hideAuxiliaryWindows 隐藏迁移弹窗盖不住的独立窗口，它们的保存、识别与队列动作都会访问资料库。
 * 窗口只隐藏不销毁，未保存的标注与文本在恢复后原样可用。
 * @returns 恢复原先可见窗口的函数，须在界面线程调用。
 */
func (a *amberApp) hideAuxiliaryWindows() func() {
	a.mu.Lock()
	windows := []window.NativeWindow{a.viewerWin, a.workshopWin, a.ocrWin, a.editorWin}
	capsule := a.queueCapsuleCtrl
	a.mu.Unlock()

	var hidden []window.NativeWindow
	for _, win := range windows {
		if win != nil && win.IsVisible() {
			win.Hide()
			hidden = append(hidden, win)
		}
	}
	// 极速列表是一次性的选择窗口，收起后不再恢复。
	a.cursorList.Hide()
	capsuleVisible := capsule != nil && capsule.IsVisible()
	if capsuleVisible {
		capsule.Hide()
	}
	return func() {
		for _, win := range hidden {
			win.ShowInactive()
		}
		if capsuleVisible && a.state.QueueCount.Peek() > 0 {
			capsule.Show()
		}
	}
}

/**
 * rebaseViewerItems 把看图窗持有的图片路径换到新目录，保留当前位置与未保存的旋转。
 * 桌面贴图只持有图片字节，二次编辑时按主键重新读取条目，不需要处理。
 */
func (a *amberApp) rebaseViewerItems(oldDir, newDir string) {
	a.mu.Lock()
	viewer := a.viewerState
	a.mu.Unlock()
	if viewer == nil || len(viewer.Items.Peek()) == 0 {
		return
	}
	items := append([]domain.ClipItem(nil), viewer.Items.Peek()...)
	prefix := strings.TrimSuffix(oldDir, string(filepath.Separator)) + string(filepath.Separator)
	for i := range items {
		for _, path := range []*string{&items[i].MediaOriginalPath, &items[i].MediaThumbPath} {
			if rel, ok := strings.CutPrefix(*path, prefix); ok {
				*path = filepath.Join(newDir, rel)
			}
		}
	}
	viewer.Items.Set(items)
}

/**
 * removeMigratedData 在用户二次确认后移除旧位置的资料库文件。
 */
func (a *amberApp) removeMigratedData(oldDir string) {
	a.goBackground(func() {
		kept, failure := a.removeLibraryAt(oldDir)
		a.postToUI(func() {
			m := a.state.StorageMigration
			if failure == nil {
				m.SetOldDataRemoved(kept, "")
				return
			}
			m.SetOldDataRemoved(kept, failure())
			a.followText(m.OldDataError, failure)
		})
		a.reloadRetainedLibraries()
	})
}

/**
 * recoverStorageMigration 在启动后清理上次中断的迁移。已经切换但没有收尾的迁移在补完后展示结果页，
 * 用户仍可以从那里移除旧数据。
 */
func (a *amberApp) recoverStorageMigration() {
	if a.migration.temporary {
		// 引导文件指向另一份资料库，此时无法判断残留属于谁。
		a.postToUI(func() {
			text := locales.AppTemporaryLibrary()
			if a.settingsSvc.Current().SyncActive() {
				text += theme.MetaSeparator + locales.AppTemporaryNoSync()
			}
			a.state.ShowToast(text)
		})
		return
	}
	rec, err := a.migration.svc.Recover(a.ctx)
	if err != nil && a.ctx.Err() == nil {
		log.Printf("amberclipper: 清理上次未完成的资料库移动失败: %s", migrationLogText(err))
	}
	a.cleanRetired(a.ctx)
	if rec != nil {
		a.presentRecovery(rec)
	}
}

/**
 * presentRecovery 展示启动补做的结果。可在任意线程调用。
 */
func (a *amberApp) presentRecovery(rec *migration.Recovery) {
	if len(rec.Completed) > 0 {
		last := rec.Completed[len(rec.Completed)-1]
		a.mu.Lock()
		for _, res := range rec.Completed {
			a.migration.results[res.SourceDir] = res
		}
		a.mu.Unlock()
		a.postToUI(func() {
			m := a.state.StorageMigration
			if m.Open.Peek() {
				return
			}
			m.SourceDir.Set(last.SourceDir)
			a.finishMigration(last)
			a.presentSettings()
		})
	}
	var texts []string
	if len(rec.Superseded) > 0 {
		// 这些结果指向已经离开的位置，不能当作当前位置展示。旧数据仍按登记列在设置页。
		texts = append(texts, locales.AppMoveRecovered())
	}
	if len(rec.Kept) > 0 {
		texts = append(texts, locales.AppMoveTargetKept())
	}
	if len(rec.Offline) > 0 {
		texts = append(texts, locales.AppMoveCopyOffline())
	}
	if len(texts) > 0 {
		a.postToUI(func() {
			a.state.ShowToast(strings.Join(texts, theme.MetaSeparator))
			a.reloadRetainedLibraries()
		})
	}
}

/**
 * finishMigration 展示迁移成功的结果页，补充说明跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) finishMigration(res *migration.Result) {
	if len(res.Warnings) > 0 {
		log.Printf("amberclipper: 资料库移动后有 %d 项收尾没有完成，下次启动会补做", len(res.Warnings))
	}
	m := a.state.StorageMigration
	m.Succeed(res.TargetDir, migrationNotice(res))
	a.followText(m.Notice, func() string { return migrationNotice(res) })
}

/**
 * failMigration 展示迁移失败的原因并跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) failMigration(say func() string) {
	m := a.state.StorageMigration
	m.Fail(say())
	a.followText(m.Error, say)
}

/**
 * migrationNotice 汇总迁移成功时需要用户知道的例外，没有例外时为空。
 */
func migrationNotice(res *migration.Result) string {
	var parts []string
	if n := len(res.MissingMedia); n > 0 {
		parts = append(parts, locales.AppMoveMissingImages(n))
	}
	if n := len(res.DamagedMedia); n > 0 {
		parts = append(parts, locales.AppMoveDamagedImages(n))
	}
	skipped := 0
	for _, f := range res.Skipped {
		// 临时文件与访达的辅助文件本来就不需要搬。
		if f.Reason != migration.SkipTemporary {
			skipped++
		}
	}
	if skipped > 0 {
		parts = append(parts, locales.AppMoveSkipped(skipped))
	}
	if len(res.Warnings) > 0 {
		parts = append(parts, locales.AppMoveCleanupPending())
	}
	return strings.Join(parts, theme.MetaSeparator)
}

/**
 * migrationErrorText 把迁移错误转换为可操作的说明。
 */
func migrationErrorText(err error) string {
	return migrationErrorIn(locales.In(i18n.Locale()), err)
}

func migrationErrorIn(msgs locales.Messages, err error) string {
	text := msgs.AppMoveFailed()
	var space *migration.SpaceError
	switch {
	case errors.As(err, &space):
		text = msgs.AppMoveNeedsSpace(formatGigabytes(space.Required), formatGigabytes(space.Available))
	case errors.Is(err, migration.ErrInsufficientSpace):
		text = msgs.AppMoveNoSpace()
	case errors.Is(err, migration.ErrTargetHasLibrary):
		text = msgs.AppMoveTargetHasLibrary()
	case errors.Is(err, migration.ErrTargetConflict):
		text = msgs.AppMoveTargetConflict()
	case errors.Is(err, migration.ErrTargetNotWritable):
		text = msgs.AppMoveNotWritable()
	case errors.Is(err, migration.ErrTargetReadOnly):
		text = msgs.AppMoveReadOnly()
	case errors.Is(err, migration.ErrNetworkVolume):
		text = msgs.AppMoveNetworkDrive()
	case errors.Is(err, migration.ErrInvalidTarget):
		text = msgs.AppMoveInvalidTarget()
	case errors.Is(err, migration.ErrSourceUnavailable):
		text = msgs.AppMoveSourceUnreadable()
	case errors.Is(err, migration.ErrSourceDamaged):
		text = msgs.AppMoveSourceDamaged()
	case errors.Is(err, migration.ErrVerifyFailed):
		text = msgs.AppMoveVerifyFailed()
	case errors.Is(err, migration.ErrMigrationRunning):
		text = msgs.AppMoveRunning()
	}
	var failure *migration.Failure
	if errors.As(err, &failure) && failure.Rollback != nil {
		text += theme.MetaSeparator + msgs.AppMoveCopyRemains()
	}
	return text
}

/**
 * migrationLogText 生成可以写进日志的错误摘要。原始错误带有图片文件名，它是明文内容的哈希，不应留在日志里。
 */
func migrationLogText(err error) string {
	text := migrationErrorIn(logMessages, err)
	var failure *migration.Failure
	if errors.As(err, &failure) {
		text = fmt.Sprintf("阶段=%s %s", failure.Phase, text)
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		text += theme.MetaSeparator + errno.Error()
	}
	return text
}

func formatGigabytes(n uint64) string {
	if n < 1e9 {
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

/**
 * waitBackground 等待全部托管协程退出。资料库保持冻结时，等待解冻的任务不会结束，只等待有限时间。
 */
func (a *amberApp) waitBackground() {
	done := make(chan struct{})
	go func() {
		a.bgWG.Wait()
		close(done)
	}()
	// 迁移可能在退出过程中才进入冻结状态，因此边等边看。
	for {
		select {
		case <-done:
			return
		case <-time.After(50 * time.Millisecond):
		}
		if !a.migration.restartRequired.Load() {
			continue
		}
		select {
		case <-done:
		case <-time.After(frozenCloseWait):
			log.Printf("amberclipper: 资料库等待重启切换，跳过未结束的后台任务")
		}
		return
	}
}

// ---------- 3. 邻近上下文、按原类型复制与界面语言 ----------

/**
 * loadNearbyContext 为图片速览查询邻近记录，结果按代次写回，速览已经切换时自动丢弃。
 */
func (a *amberApp) loadNearbyContext(item domain.ClipItem) {
	gen := a.state.NearbyContextGeneration()
	a.goBackground(func() {
		entries, err := a.contextLinker.FindNearbyContext(a.ctx, item)
		if err != nil {
			if a.ctx.Err() == nil {
				log.Printf("amberclipper: 查询邻近记录失败: %v", err)
			}
			return
		}
		a.postToUI(func() { a.state.SetNearbyContext(gen, entries) })
	})
}

/**
 * copyItem 按条目原有类型写入剪贴板，不执行粘贴，也不隐藏面板。
 */
func (a *amberApp) copyItem(item domain.ClipItem) {
	if !a.requirePrivateUnlocked(item) {
		return
	}
	opts := clip.PasteOptions{CopyOnly: true}
	if item.IsEncrypted {
		png, ok := a.preparePrivatePaste(item)
		if !ok {
			return
		}
		defer vault.ZeroBytes(png)
		opts.ImagePNGOverride = png
	}
	if _, err := a.paster.PasteItem(a.ctx, item, opts); err != nil {
		log.Printf("amberclipper: 复制条目失败: %v", err)
		a.state.ShowToast(locales.AppCopyItemFailed())
		return
	}
	a.state.ShowToast(locales.CommonCopied())
}

/**
 * changeLanguage 保存界面语言偏好并立即应用。
 * @param tag 空值表示跟随系统，其余为 zh-Hans 或 en。
 */
func (a *amberApp) changeLanguage(tag string) {
	lang := domain.InterfaceLanguage(tag)
	if a.settingsSvc.InterfaceLanguage() != lang {
		if err := a.settingsSvc.SetInterfaceLanguage(a.ctx, lang); err != nil {
			a.state.ShowToast(locales.AppLanguageNotSaved())
			return
		}
	}
	a.applyLanguage(lang)
}

/**
 * applyLanguage 为界面语言切换的唯一入口，启动时与用户切换后都会在界面线程调用。语言真正变化后由 handleLocaleChanged 收尾。
 */
func (a *amberApp) applyLanguage(lang domain.InterfaceLanguage) {
	if a.opts.ApplyLanguage != nil {
		a.opts.ApplyLanguage(lang)
	}
}
