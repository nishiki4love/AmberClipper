/**
 * @file app_batch4_library.go
 * @description 资料库位置设置的配套编排：系统面板期间保持主面板可见、让结果出现在用户面前，
 * 以及列出与移除移动之后保留的旧资料库。
 */
package main

import (
	"context"
	"errors"
	"log"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/locales"
)

// ---------- 1. 系统面板与结果的可见性 ----------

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

// ---------- 2. 保留的旧资料库 ----------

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

// ---------- 3. 资料库中途断开 ----------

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
