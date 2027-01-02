/**
 * @file internal/app/queue.go
 * @description 顺序粘贴队列服务与边缘悬浮胶囊窗口同步、入队拆分与合并粘贴编排。
 */
package app

import (
	"errors"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * initQueueCapsule 初始化顺序粘贴队列悬浮胶囊状态模型、窗口控制器并订阅 QueueService 快照广播。
 */
func (a *amberApp) initQueueCapsule() {
	var capsuleState *amberui.QueueCapsuleState
	capsuleState = amberui.NewQueueCapsuleState(a.secondaryTheme, guardedActions(a, amberui.QueueCapsuleActions{
		OnPasteNext: func() {
			a.handlePasteNextQueue()
		},
		OnToggleExpand: func(expanded bool) {
			if a.queueCapsuleCtrl != nil {
				a.queueCapsuleCtrl.SetExpanded(expanded)
			}
		},
		OnTogglePause: func(paused bool) {
			if a.queueSvc != nil {
				_ = a.queueSvc.SetPaused(a.ctx, paused)
			}
		},
		OnUndoDequeue: func() {
			a.handleUndoDequeue()
		},
		OnMergePaste: func() {
			a.handleQueueMergePaste()
		},
		OnClearAll: func() {
			if a.queueSvc != nil {
				_ = a.queueSvc.Clear(a.ctx)
			}
		},
		OnRemoveItem: func(id int64) {
			if a.queueSvc != nil {
				_ = a.queueSvc.Remove(a.ctx, id)
			}
		},
		OnReorder: func(orderedIDs []int64) {
			if a.queueSvc != nil {
				_ = a.queueSvc.Reorder(a.ctx, orderedIDs)
			}
		},
		OnOrderChange: func(order amberui.QueueOrderMode) {
			if a.queueSvc != nil {
				_ = a.queueSvc.SetOrder(a.ctx, domain.PasteQueueOrder(order))
			}
		},
		OnSuffixChange: func(suffix amberui.QueueSuffixKey) {
			if a.queueSvc != nil {
				_ = a.queueSvc.SetSuffixKey(a.ctx, domain.PasteQueueSuffixKey(suffix))
			}
		},
		OnToggleAutoEnqueue: func(enabled bool) {
			if a.queueSvc != nil {
				_ = a.queueSvc.SetAutoEnqueue(a.ctx, enabled)
			}
		},
		OnCountChange: func(count int) {
			if a.state != nil {
				a.state.QueueCount.Set(count)
			}
		},
	}))

	a.queueCapsuleState = capsuleState

	// 在未启动 AppKit 主循环的测试环境中仅当注入假窗口工厂时预建控制器，
	// 避免 newAmberApp 在 mygo.App.Run 之前触发 mygo.Screen.Displays() 主线程等待；
	// 真实桌面运行则在 startRuntime（WhenReady 主循环就绪后）创建控制器。
	if a.opts.OverlayWindowFactory != nil || a.opts.WindowFactory != nil {
		a.ensureQueueCapsuleController()
	}

	if a.queueSvc != nil {
		unsub := a.queueSvc.Subscribe(func(snap domain.QueueSnapshot) {
			a.postToUI(func() {
				a.applyQueueSnapshotOnUI(snap, true)
			})
		})
		a.addCleanup(unsub)
	}
}

/**
 * fallbackTestScreenProvider 为注入假窗口工厂但未自定义显示器提供器的集成测试提供零主线程阻塞的虚拟屏幕。
 */
type fallbackTestScreenProvider struct{}

func (fallbackTestScreenProvider) Screens() []window.ScreenInfo {
	r := window.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
	return []window.ScreenInfo{
		{
			DisplayID:     1,
			Name:          "Test Display",
			Bounds:        r,
			VisibleBounds: r,
			ScaleFactor:   2.0,
			IsPrimary:     true,
		},
	}
}

func (fallbackTestScreenProvider) CursorPoint() window.Point {
	return window.Point{X: 720, Y: 450}
}

func (fallbackTestScreenProvider) OnDisplaysChanged(_ func()) func() {
	return func() {}
}

/**
 * ensureQueueCapsuleController 惰性构造边缘悬浮顺序粘贴队列窗口控制器（幂等）。
 * 在真实运行期须于 mygo.App.WhenReady 主事件循环启动后调用。
 */
func (a *amberApp) ensureQueueCapsuleController() {
	a.mu.Lock()
	if a.queueCapsuleCtrl != nil || a.queueCapsuleState == nil {
		a.mu.Unlock()
		return
	}
	capsuleState := a.queueCapsuleState
	a.mu.Unlock()

	screenProvider := a.opts.ScreenProvider
	if screenProvider == nil && (a.opts.OverlayWindowFactory != nil || a.opts.WindowFactory != nil) {
		screenProvider = fallbackTestScreenProvider{}
	}

	ctrl := window.NewQueueCapsuleController(window.QueueCapsuleOptions{
		Vibrancy:          vibrancyForTheme(a.currentTheme().Dark),
		Anchor:            window.QueueAnchorRight,
		ContentProtection: a.effectiveSafeBlur(),
		Content:           ui.View(amberui.QueueCapsuleView(capsuleState)),
		WindowFactory:     a.resolveOverlayWindowFactory(),
		ScreenProvider:    screenProvider,
	})

	a.mu.Lock()
	if a.queueCapsuleCtrl == nil {
		a.queueCapsuleCtrl = ctrl
	} else {
		ctrl.Destroy()
		ctrl = nil
	}
	a.mu.Unlock()
	if ctrl != nil {
		a.addCleanup(a.onLanguageChanged(ctrl.RefreshTitle))
	}
}

/**
 * syncInitialQueueSnapshot 从持久化队列仓储加载初始快照，更新底栏计数并在允许显窗时自动弹出非空胶囊。
 */
func (a *amberApp) syncInitialQueueSnapshot(allowShowWindow bool) {
	if a.queueSvc == nil {
		return
	}
	snap, err := a.queueSvc.Snapshot(a.ctx)
	if err != nil {
		return
	}
	a.applyQueueSnapshotOnUI(snap, allowShowWindow)
}

/**
 * applyQueueSnapshotOnUI 在 UI 主线程同步顺序粘贴队列状态到主面板底栏 QueueCount 与边缘悬浮胶囊。
 * 队列非空时自动非激活显示胶囊，队列为空且不可撤销或已彻底清空时自动隐藏胶囊。
 */
func (a *amberApp) applyQueueSnapshotOnUI(snap domain.QueueSnapshot, manageVisibility bool) {
	if a.state != nil {
		a.state.QueueCount.Set(snap.Count)
	}
	if a.queueCapsuleState != nil {
		a.queueItems = snap.Items
		a.queueCapsuleState.SetItems(queueCapsuleEntries(snap.Items))
		a.queueCapsuleState.CanUndo.Set(snap.CanUndo)
		a.queueCapsuleState.Paused.Set(snap.Settings.Paused)
		a.queueCapsuleState.Order.Set(amberui.QueueOrderMode(snap.Settings.Order))
		a.queueCapsuleState.SuffixKey.Set(amberui.QueueSuffixKey(snap.Settings.SuffixKey))
		a.queueCapsuleState.AutoEnqueue.Set(snap.Settings.AutoEnqueue)
	}

	if manageVisibility && a.queueCapsuleCtrl != nil {
		if snap.Count > 0 {
			if !a.queueCapsuleCtrl.IsVisible() {
				a.queueCapsuleCtrl.Show()
			}
		} else if !snap.CanUndo {
			if a.queueCapsuleCtrl.IsVisible() {
				a.queueCapsuleCtrl.Hide()
			}
		}
	}
}

/**
 * queueItemTitle 返回队列条目的展示标题，应用自动生成的标题换成当前语言。
 */
func queueItemTitle(it domain.PasteQueueItem) string {
	return domain.ClipItem{ContentType: it.PayloadType, SourceType: it.SourceType, Title: it.Title, ContentText: it.ContentText}.DisplayTitle()
}

/**
 * queueCapsuleEntries 以当前语言生成胶囊中的条目。
 */
func queueCapsuleEntries(items []domain.PasteQueueItem) []amberui.QueueCapsuleEntry {
	entries := make([]amberui.QueueCapsuleEntry, len(items))
	for i, it := range items {
		title := queueItemTitle(it)
		if title == "" {
			title = firstLineSummary(it.ContentText, it.PayloadType.Label())
		}
		entries[i] = amberui.QueueCapsuleEntry{
			ID:          it.ID,
			Title:       title,
			Preview:     firstLineSummary(it.ContentText, title),
			PayloadType: it.PayloadType.Label(),
		}
	}
	return entries
}

/**
 * toggleQueueCapsuleWindow 点击主面板底栏「顺序队列 N」时切换边缘悬浮胶囊的显隐或展开态。
 */
func (a *amberApp) toggleQueueCapsuleWindow() {
	if a.queueCapsuleCtrl == nil {
		return
	}
	if !a.queueCapsuleCtrl.IsVisible() {
		a.syncInitialQueueSnapshot(false)
		a.queueCapsuleCtrl.Show()
		return
	}
	if a.queueCapsuleState != nil {
		a.queueCapsuleState.ToggleExpanded()
		return
	}
	a.queueCapsuleCtrl.Hide()
}

/**
 * handleEnqueueItems 将单条或多选剪贴板记录加入顺序粘贴队列（自动过滤敏感凭证）。
 */
func (a *amberApp) handleEnqueueItems(items []domain.ClipItem) {
	if a.queueSvc == nil || len(items) == 0 || a.blockPrivateItems(items...) {
		return
	}
	added, err := a.queueSvc.EnqueueItems(a.ctx, items)
	if err != nil {
		a.state.ShowToast(failureText(locales.AppEnqueueFailed, err))
		return
	}
	if added == 0 {
		a.state.ShowToast(locales.AppEnqueueNothing())
		return
	}
	a.state.ShowToast(locales.AppEnqueued(added))
}

/**
 * handleEnqueueSplitText 将文本按换行、逗号或 Tab 拆分后顺序入队。
 */
func (a *amberApp) handleEnqueueSplitText(text string, delimiter domain.QueueSplitDelimiter) {
	if a.queueSvc == nil {
		return
	}
	if !delimiter.Valid() {
		delimiter = domain.QueueSplitNewline
	}
	added, err := a.queueSvc.EnqueueSplitText(a.ctx, text, delimiter)
	if err != nil {
		a.state.ShowToast(failureText(locales.AppSplitFailed, err))
		return
	}
	if added == 0 {
		a.state.ShowToast(locales.AppSplitNothing())
		return
	}
	done := locales.AppSplitByNewline
	switch delimiter {
	case domain.QueueSplitComma:
		done = locales.AppSplitByComma
	case domain.QueueSplitTab:
		done = locales.AppSplitByTab
	}
	a.state.ShowToast(done(added))
}

/**
 * handlePasteNextQueue 执行顺序粘贴队列下一项出队粘贴（支持 FIFO/LIFO 与粘贴后附加 Tab/↵）。
 */
func (a *amberApp) handlePasteNextQueue() {
	if a.queueSvc == nil {
		return
	}
	res, err := a.queueSvc.PasteNextWithResult(a.ctx, clip.PasteOptions{
		BeforePaste: a.hidePanelWindow,
	})
	if err != nil {
		if errors.Is(err, domain.ErrQueueEmpty) {
			a.state.ShowToast(locales.AppQueueEmptyNow())
			return
		}
		a.state.ShowToast(failureText(locales.AppQueuePasteFailed, err))
		return
	}
	msg := res.Paste.Message
	if res.SuffixSent {
		msg = locales.AppQueuePastedWithKey(msg, res.SuffixKey.Label())
	}
	a.state.ShowToast(msg)
	if res.Paste.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}

/**
 * handleUndoDequeue 撤销最近一次顺序队列出队并恢复至队头。
 */
func (a *amberApp) handleUndoDequeue() {
	if a.queueSvc == nil {
		return
	}
	restored, err := a.queueSvc.UndoLastDequeue(a.ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			a.state.ShowToast(locales.AppNothingToUndo())
			return
		}
		a.state.ShowToast(failureText(locales.AppUndoDequeueFailed, err))
		return
	}
	a.state.ShowToast(locales.AppDequeueUndone(firstLineSummary(restored.ContentText, queueItemTitle(*restored))))
}

/**
 * handleQueueMergePaste 按队列分隔符将全部待粘贴项合并输出并清空队列。
 */
func (a *amberApp) handleQueueMergePaste() {
	if a.queueSvc == nil {
		return
	}
	res, err := a.queueSvc.MergePasteAllWithOptions(a.ctx, clip.PasteOptions{
		ForcePlainText: true,
		BeforePaste:    a.hidePanelWindow,
	})
	if err != nil {
		if errors.Is(err, domain.ErrQueueEmpty) {
			a.state.ShowToast(locales.AppQueueEmpty())
			return
		}
		a.state.ShowToast(failureText(locales.AppQueueMergeFailed, err))
		return
	}
	a.state.ShowToast(locales.AppQueueMerged(res.Message))
	if res.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}

/**
 * refreshQueueSnapshot 在条目加密或删除后刷新顺序队列；队列因此变空时收起胶囊，否则保持用户当前的显隐选择。
 */
func (a *amberApp) refreshQueueSnapshot() {
	snap, err := a.queueSvc.Snapshot(a.ctx)
	if err != nil {
		return
	}
	a.applyQueueSnapshotOnUI(snap, snap.Count == 0)
}
