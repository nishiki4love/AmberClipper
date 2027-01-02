/**
 * @file internal/app/library_migration.go
 * @description 资料库引导定位、不可用恢复决策、运行时迁移冻结与旧资料库清理管理。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** frozenCloseWait 为资料库保持冻结时，退出流程等待后台任务的上限。等待解冻的任务永远不会自行结束。 */
	frozenCloseWait = 2 * time.Second
)

/** errMigrationBusy 为迁移期间被拦截的界面回调返回的错误。 */
var errMigrationBusy = usertext.New("amberclipper: storage migration in progress", locales.AppMigrationBusy)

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
 * holdPanel 在系统面板打开期间让主面板失焦后不自动隐藏。系统面板是独立窗口，一出现主面板就会失去键盘焦点。
 * @returns 恢复自动隐藏的函数，可重复调用；嵌套时最后一次恢复才生效。
 */
func (a *amberApp) holdPanel() func() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.panelHolds++
	a.mu.Unlock()
	if panel != nil {
		panel.SetPinned(true)
	}
	return sync.OnceFunc(func() {
		a.mu.Lock()
		a.panelHolds--
		last := a.panelHolds == 0
		a.mu.Unlock()
		if last && panel != nil {
			panel.SetPinned(false)
		}
	})
}

/**
 * pickInSettings 打开设置界面发起的系统面板，结束后把焦点还给设置界面，随后的结果才看得到。可在任意线程调用。
 */
func (a *amberApp) pickInSettings(pick func() (string, error)) (string, error) {
	release := a.holdPanel()
	path, err := pick()
	a.dispatchToUI(a.presentSettings)
	release()
	return strings.TrimSpace(path), err
}

/**
 * presentSettings 让正在使用的设置界面回到用户面前：独立设置窗可见时使用它，否则显示主面板。不访问资料库，须在界面线程调用。
 */
func (a *amberApp) presentSettings() {
	a.mu.Lock()
	prefs, panel := a.prefsWin, a.panelCtrl
	a.mu.Unlock()
	if prefs != nil && prefs.IsVisible() {
		prefs.Focus()
		return
	}
	// 已经可见时不再调用 Show，它会按光标所在屏幕重新摆放窗口。
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
}

/**
 * guardedActions 为独立窗口的界面动作加上与主面板相同的迁移守卫，积压在事件队列里的点击不会在资料库冻结之后读写数据库。
 */
func guardedActions[T any](a *amberApp, actions T) T {
	guardUIActions(reflect.ValueOf(&actions).Elem(), a.migrating)
	return actions
}

/**
 * retainedLibraries 列出仍留有旧数据的位置，最近移走的在前。需要读取旧数据库，须在后台调用。
 * 顺便补做此前因磁盘没有连接而推迟的私密内容清理，用户打开这一页往往正是因为刚刚接回磁盘。
 */
func (a *amberApp) retainedLibraries(ctx context.Context) ([]amberui.RetainedLibrary, error) {
	a.cleanRetired(ctx)
	old, err := a.migration.svc.ListOldData(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.migration.oldData = old
	a.mu.Unlock()
	return retainedRows(old), nil
}

/**
 * retainedRows 以当前语言生成旧资料库列表，较新的排在前面。
 */
func retainedRows(old []migration.OldData) []amberui.RetainedLibrary {
	out := make([]amberui.RetainedLibrary, 0, len(old))
	for _, o := range slices.Backward(old) {
		var notes []string
		if o.Independent {
			notes = append(notes, locales.AppOldLibraryIndependent())
		}
		if o.PendingCleanup && !o.Available {
			notes = append(notes, locales.AppOldLibraryCleanupOffline())
		} else if o.MayHoldPlaintext {
			notes = append(notes, locales.AppOldLibraryMayHoldPrivate())
		}
		if o.Removing && !o.Independent {
			notes = append(notes, locales.AppOldLibraryRemoving())
		}
		out = append(out, amberui.RetainedLibrary{
			Dir: o.Dir, MovedAt: o.RetiredAt, SizeBytes: o.TotalBytes, Offline: !o.Available, Manual: o.Independent,
			Sensitive: o.MayHoldPlaintext,
			Note:      strings.Join(notes, theme.MetaSeparator),
		})
	}
	return out
}

/**
 * refreshRetainedNotes 在语言切换后以上次读到的登记重新生成说明，不访问资料库。须在界面线程调用。
 */
func (a *amberApp) refreshRetainedNotes() {
	m := a.state.StorageMigration
	if len(m.Retained.Peek()) == 0 {
		return
	}
	a.mu.Lock()
	old := a.migration.oldData
	a.mu.Unlock()
	m.SetRetained(retainedRows(old))
}

/**
 * reloadRetainedLibraries 刷新设置页中的旧资料库列表。临时使用默认库时，主库的旧位置与它无关，不列出。
 */
func (a *amberApp) reloadRetainedLibraries() {
	if a.migration.temporary {
		return
	}
	a.goBackground(func() {
		if list, ok := a.loadRetained(); ok {
			a.postToUI(func() { a.state.StorageMigration.SetRetained(list) })
		}
	})
}

func (a *amberApp) loadRetained() ([]amberui.RetainedLibrary, bool) {
	list, err := a.retainedLibraries(a.ctx)
	if err != nil {
		if a.ctx.Err() == nil {
			log.Printf("amberclipper: 读取保留的旧资料库失败: %v", err)
		}
		return nil, false
	}
	return list, true
}

/**
 * removeRetainedLibrary 在设置页二次确认后移除一处旧资料库。
 */
func (a *amberApp) removeRetainedLibrary(dir string) {
	a.goBackground(func() {
		kept, failure := a.removeLibraryAt(dir)
		list, ok := a.loadRetained()
		a.postToUI(func() {
			m := a.state.StorageMigration
			if !ok {
				list = m.Retained.Peek()
			}
			m.FinishRetainedRemoval(list)
			switch {
			case failure != nil:
				a.showSettingsError(failure)
			case kept > 0:
				a.state.ShowToast(locales.AppOldLibraryRemovedKept(kept))
			default:
				a.state.ShowToast(locales.AppOldLibraryRemoved())
			}
		})
	})
}

/**
 * forgetRetainedLibrary 在设置页确认后停止跟踪一处旧资料库，只删除登记。用户在访达中自行处理之后，
 * 它与磁盘没有连接无法区分，不提供这个出口就会一直显示，此后每次移入私密分组也都会提示没有清理。
 */
func (a *amberApp) forgetRetainedLibrary(dir string) {
	a.goBackground(func() {
		err := a.store.ForgetRetired(a.ctx, dir)
		if err == nil {
			a.mu.Lock()
			delete(a.migration.results, dir)
			a.mu.Unlock()
		}
		list, ok := a.loadRetained()
		a.postToUI(func() {
			m := a.state.StorageMigration
			if !ok {
				list = m.Retained.Peek()
			}
			m.FinishRetainedRemoval(list)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				log.Printf("amberclipper: 停止跟踪旧资料库失败: %v", err)
				a.showSettingsError(locales.AppNotFinished)
				return
			}
			a.state.ShowToast(locales.AppOldLibraryForgotten())
		})
	})
}

/**
 * cleanRetired 补做旧资料库中推迟的私密内容清理，没有待办时立即返回。须在后台调用。
 */
func (a *amberApp) cleanRetired(ctx context.Context) {
	err := a.store.RetryRetiredCleanup(ctx)
	waiting := errors.Is(err, storage.ErrRetiredOffline)
	if ctx.Err() == nil {
		a.batch3.retiredWaiting.Store(waiting)
		if err != nil && !waiting {
			log.Printf("amberclipper: 清理旧资料库中的私密内容失败，将在下次启动时重试")
		}
	}
}

/**
 * retryRetiredCleanup 在主面板呼出时补做推迟的清理。系统没有提供统一的磁盘挂载通知，
 * 用户接回磁盘之后不一定会打开设置页。没有待办时不访问资料库，不影响呼出速度。
 */
func (a *amberApp) retryRetiredCleanup() {
	if a.batch3.retiredWaiting.Load() && !a.migrating() {
		a.goBackground(func() { a.cleanRetired(a.ctx) })
	}
}

/**
 * removeLibraryAt 按登记的清单删除旧位置的资料库文件，须在后台调用，中途失败后可以再次调用。
 * @returns 因移动之后有改动而保留的文件数，以及可直接展示的失败原因。
 */
func (a *amberApp) removeLibraryAt(dir string) (kept int, failure func() string) {
	a.mu.Lock()
	res := a.migration.results[dir]
	a.mu.Unlock()
	var (
		removal *migration.Removal
		err     error
	)
	if res != nil {
		// 本次运行中的结果还能报告迁移时没有搬走的文件，重启之后以资料库内登记的清单为准。
		removal, err = a.migration.svc.RemoveOldData(a.ctx, res)
	} else {
		removal, err = a.migration.svc.RemoveOldDir(a.ctx, dir)
	}
	switch {
	case errors.Is(err, migration.ErrOldDataUnknown):
		return 0, locales.AppOldLibraryUnknown
	case errors.Is(err, migration.ErrOldDataOffline):
		return 0, locales.AppOldLibraryOffline
	case errors.Is(err, migration.ErrOldDataIndependent):
		return 0, locales.AppOldLibraryInUse
	case err != nil:
		log.Printf("amberclipper: 移除旧资料库失败: %s", migrationLogText(err))
		return 0, locales.AppOldLibraryPartlyRemoved
	}
	failed := 0
	for _, f := range removal.Kept {
		if f.Reason == migration.SkipFailed {
			failed++
		}
	}
	if failed > 0 {
		return len(removal.Kept), func() string { return locales.AppOldLibraryFilesLeft(failed) }
	}
	return len(removal.Kept), nil
}

/**
 * restoreDefaultLibrary 请求把资料库移回默认位置。默认位置多半还留着移走之前的旧资料库，预检不通过时直接说明如何处理。
 */
func (a *amberApp) restoreDefaultLibrary() {
	if a.blockTemporaryMigration() {
		return
	}
	a.goBackground(func() {
		a.precheckMigration(a.bootstrapDir, map[error]func() string{
			migration.ErrTargetHasLibrary: locales.AppDefaultLocationOccupied,
		})
		a.reloadRetainedLibraries()
	})
}

/**
 * blockTemporaryMigration 在临时使用默认库时说明为什么不能移动。
 */
func (a *amberApp) blockTemporaryMigration() bool {
	if !a.migration.temporary {
		return false
	}
	a.showSettingsError(func() string {
		return locales.AppTemporaryLibrary() + theme.MetaSeparator + locales.AppReconnectToMove()
	})
	return true
}

/**
 * precheckMigration 检查目标目录，通过后打开确认页，否则就地说明原因。须在后台调用。
 * @param texts 个别错误的专用说明，可为 nil。
 */
func (a *amberApp) precheckMigration(dir string, texts map[error]func() string) {
	plan, err := a.migration.svc.Precheck(a.ctx, dir)
	a.postToUI(func() {
		if err != nil {
			text := func() string { return migrationErrorText(err) }
			for target, custom := range texts {
				if errors.Is(err, target) {
					text = custom
				}
			}
			a.showSettingsError(text)
			return
		}
		a.state.StorageMigration.RequestMigration(plan.TargetDir)
	})
}

/** libraryProbeInterval 为断开期间探测的间隔，只核对本地文件，开销很小。 */
const libraryProbeInterval = 2 * time.Second

/**
 * libraryOutage 记录资料库中途断开的情况，由 amberApp.mu 保护。
 */
type libraryOutage struct {
	active bool
	missed int
}

/**
 * noteLibraryError 识别资料库中途不可用（外置磁盘断开、目录被移走）并常驻提示，直到探测到恢复。可在任意线程调用。
 * 不提示的话列表看上去一切正常，用户不会知道期间复制的内容没有保存。
 * @param copied 表示失败的是一次剪贴板收录。
 */
func (a *amberApp) noteLibraryError(err error, copied bool) {
	if !errors.Is(err, storage.ErrDataDirUnavailable) {
		return
	}
	a.mu.Lock()
	first := !a.outage.active
	a.outage.active = true
	if copied {
		a.outage.missed++
	}
	missed := a.outage.missed
	a.mu.Unlock()
	a.dispatchToUI(func() { a.showLibraryOutage(missed) })
	if first {
		a.goBackground(a.waitForLibrary)
	}
}

/**
 * showLibraryOutage 更新常驻提示。投递期间资料库可能已经恢复，以当前状态为准。须在界面线程调用。
 */
func (a *amberApp) showLibraryOutage(missed int) {
	a.mu.Lock()
	active := a.outage.active
	a.mu.Unlock()
	if active {
		a.state.LibraryOffline.Set(amberui.LibraryOffline{Active: true, Missed: missed})
	}
}

/**
 * waitForLibrary 探测到资料库恢复后收起提示、刷新列表，并补收仍在剪贴板上的那一次复制。
 */
func (a *amberApp) waitForLibrary() {
	interval := a.opts.LibraryProbeInterval
	if interval <= 0 {
		interval = libraryProbeInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
		}
		if _, err := a.store.Clips().ListPinboards(a.ctx); err == nil {
			break
		}
	}
	a.mu.Lock()
	missed := a.outage.missed
	a.outage = libraryOutage{}
	a.mu.Unlock()
	if a.monitor.RetryFailed() {
		missed--
	}
	a.postToUI(func() {
		a.mu.Lock()
		again := a.outage.active
		a.mu.Unlock()
		if again {
			return
		}
		a.state.LibraryOffline.Set(amberui.LibraryOffline{})
		a.reloadAllData()
		a.refreshQueueSnapshot()
		text := locales.AppLibraryReconnected()
		if missed > 0 {
			text += theme.MetaSeparator + locales.AppCopiesMissed(missed)
		}
		a.state.ShowToast(text)
	})
}
