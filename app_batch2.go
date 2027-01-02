/**
 * @file app_batch2.go
 * @description 批次 2（P1 贴图进阶、24 小时轻量回收站、顺序粘贴队列与本地文本工坊/动态模板）全链路应用编排：
 * 1. 桌面贴图划词文本复制回调与全局解绑穿透快捷键联动；
 * 2. 24 小时轻量回收站计数、列表加载、单条/全部恢复、物理删除、彻底清空与未置顶历史批量移入；
 * 3. 顺序粘贴队列服务与边缘悬浮胶囊窗口同步（队列非空自动非激活显现、清空自动隐藏、全交互闭环）；
 * 4. ⌘T 双栏无边框毛玻璃文本工坊、卡片零宽字符一键清洗以及动态模板填参求值直贴/复制。
 */
package main

import (
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/textlab"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

// ---------- 1. 桌面贴图进阶（F-04 划词复制与全局穿透解绑） ----------

/**
 * handlePinCopyText 响应桌面贴图 OCR 划词复制与文本/代码/色值便利贴点击复制动作，
 * 经防回环登记写入系统剪贴板并向主面板展示轻提示。
 */
func (a *amberApp) handlePinCopyText(_ domain.PinWindowInfo, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if err := a.writeTextWithSelfWrite(text, true); err != nil {
		a.postToUI(func() {
			a.state.ShowToast(failureText(locales.AppCopyPinSelectionFailed, err))
		})
		return
	}
	a.postToUI(func() {
		a.state.ShowToast(locales.AppPinSelectionCopied())
	})
}

/**
 * handleGlobalPinClickThroughToggle 响应全局热键（默认 ⌘⌥⇧P）：
 * 若当前存在处于鼠标穿透对照模式的贴图，则优先一键全部解除恢复交互；
 * 否则对活跃贴图切换穿透模式，若无任何活跃贴图则给出轻量提示。
 */
func (a *amberApp) handleGlobalPinClickThroughToggle() {
	if a.pinMgr == nil {
		return
	}
	if exited := a.pinMgr.ExitAllClickThrough(); exited > 0 {
		a.postToUI(func() {
			a.state.ShowToast(locales.AppClickThroughOff(exited))
		})
		return
	}
	if len(a.pinMgr.ListPins()) == 0 {
		a.postToUI(func() {
			a.state.ShowToast(locales.AppNoPins())
		})
		return
	}
	entered := a.pinMgr.ToggleAllClickThrough()
	a.postToUI(func() {
		if entered {
			a.state.ShowToast(locales.AppClickThroughOn())
		} else {
			a.state.ShowToast(locales.AppPinsInteractive())
		}
	})
}

// ---------- 2. 24 小时轻量回收站（F-07） ----------

/**
 * refreshTrashData 同步刷新回收站条目计数与回收站列表视图，确保底栏「回收站 N」与保留时长实时一致。
 */
func (a *amberApp) refreshTrashData() {
	if a.store == nil || a.state == nil {
		return
	}
	if a.state.TrashState != nil {
		a.state.TrashState.RetentionHours.Set(a.settingsSvc.TrashRetentionHours())
		a.state.TrashState.Now.Set(a.clock())
	}
	count, err := a.store.Clips().CountTrash(a.ctx)
	if err != nil {
		return
	}
	a.state.TrashCount.Set(int(count))

	if count == 0 {
		a.state.SetTrashItems(nil)
		return
	}
	res, err := a.store.Clips().Search(a.ctx, domain.SearchQuery{
		OnlyDeleted: true,
		Limit:       domain.DefaultSearchPageSize,
	})
	if err != nil {
		return
	}
	a.state.SetTrashItems(res.Items)
}

/**
 * handleRestoreTrashItem 将单条软删除记录移出 24 小时回收站恢复至正常剪贴板历史。
 */
func (a *amberApp) handleRestoreTrashItem(item domain.ClipItem) {
	if item.ID <= 0 {
		return
	}
	if err := a.store.Clips().Restore(a.ctx, []int64{item.ID}); err != nil {
		a.state.ShowToast(failureText(locales.AppRestoreItemFailed, err))
		return
	}
	a.reloadAllData()
	a.state.ShowToast(locales.AppItemRestored())
}

/**
 * handleHardDeleteTrashItem 经二次确认后彻底物理删除单条回收站记录及其零引用磁盘图片。
 */
func (a *amberApp) handleHardDeleteTrashItem(item domain.ClipItem) {
	if item.ID <= 0 {
		return
	}
	if _, err := a.store.Clips().HardDelete(a.ctx, []int64{item.ID}); err != nil {
		a.state.ShowToast(failureText(locales.AppEraseItemFailed, err))
		return
	}
	a.reloadAllData()
	a.state.ShowToast(locales.AppItemErased())
}

/**
 * handleRestoreAllTrash 将当前回收站内的全部记录一键恢复至剪贴板历史。
 */
func (a *amberApp) handleRestoreAllTrash() {
	res, err := a.store.Clips().Search(a.ctx, domain.SearchQuery{
		OnlyDeleted: true,
		Limit:       10000,
	})
	if err != nil {
		a.state.ShowToast(failureText(locales.AppReadTrashFailed, err))
		return
	}
	if len(res.Items) == 0 {
		return
	}
	ids := make([]int64, 0, len(res.Items))
	for _, it := range res.Items {
		ids = append(ids, it.ID)
	}
	if err := a.store.Clips().Restore(a.ctx, ids); err != nil {
		a.state.ShowToast(failureText(locales.AppRestoreAllFailed, err))
		return
	}
	a.reloadAllData()
	a.state.ShowToast(locales.AppAllRestored(len(ids)))
}

/**
 * handleEmptyTrash 经二次确认后彻底清空当前回收站并同步回收磁盘零引用原图与缩略图。
 */
func (a *amberApp) handleEmptyTrash() {
	res, err := a.store.Clips().EmptyTrash(a.ctx)
	if err != nil {
		a.state.ShowToast(failureText(locales.AppEmptyTrashFailed, err))
		return
	}
	a.reloadAllData()
	a.state.ShowToast(locales.AppTrashEmptied(int(res.Count)))
}

/**
 * handleClearUnpinnedHistory 经二次确认后将全部未置顶且未归入分组的历史移入 24 小时回收站。
 */
func (a *amberApp) handleClearUnpinnedHistory() {
	count, err := a.store.Clips().ClearUnpinned(a.ctx, a.clock())
	if err != nil {
		a.state.ShowToast(failureText(locales.AppClearHistoryFailed, err))
		return
	}
	a.reloadAllData()
	a.state.ShowToast(locales.AppHistoryCleared(int(count)))
}

// ---------- 3. 顺序粘贴队列与边缘悬浮胶囊（F-09） ----------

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

// ---------- 4. 本地文本工坊、零宽清洗与动态模板（F-10） ----------

/**
 * openTextWorkshopForSelected 以主面板当前焦点卡片（或空文本）打开 ⌘T 双栏无边框毛玻璃文本工坊窗。
 */
func (a *amberApp) openTextWorkshopForSelected() {
	if item, ok := a.state.SelectedItem(); ok {
		a.openTextWorkshopWindow(item)
		return
	}
	a.openTextWorkshopWindow(domain.ClipItem{ContentType: domain.ContentTypeText})
}

/**
 * openTextWorkshopWindow 按需懒创建并复用 ⌘T 双栏文本工坊窗口，载入目标卡片正文或 OCR 文本。
 */
func (a *amberApp) openTextWorkshopWindow(item domain.ClipItem) {
	if a.blockPrivateItems(item) {
		return
	}
	initialText := item.ContentText
	if strings.TrimSpace(initialText) == "" && strings.TrimSpace(item.OCRText) != "" {
		initialText = item.OCRText
	}
	win, st := a.ensureTextWorkshopWindow(initialText, item.ID)
	st.LoadText(initialText, item.ID)
	a.workshopBase = item
	if win != nil {
		win.Show()
		win.Focus()
	}
}

/**
 * ensureTextWorkshopWindow 创建或复用无边框毛玻璃文本工坊独立窗口（关闭时隐藏以实现毫秒级复开）。
 */
func (a *amberApp) ensureTextWorkshopWindow(initialText string, sourceItemID int64) (window.NativeWindow, *amberui.TextWorkshopState) {
	a.mu.Lock()
	if a.workshopWin != nil && a.workshopState != nil {
		win, st := a.workshopWin, a.workshopState
		a.mu.Unlock()
		return win, st
	}
	a.mu.Unlock()

	st := amberui.NewTextWorkshopState(initialText, sourceItemID, a.secondaryTheme, guardedActions(a, amberui.TextWorkshopActions{
		OnApplyTransform: func(opID, currentText string) (string, error) {
			return textlab.ApplyTransform(opID, currentText)
		},
		OnApplyRegex: func(currentText string, params amberui.TextWorkshopRegexParams) amberui.TextWorkshopRegexOutput {
			res, err := textlab.RegexReplace(currentText, textlab.RegexReplaceRequest{
				Pattern:         params.Pattern,
				Replacement:     params.Replacement,
				CaseInsensitive: params.IgnoreCase,
				Multiline:       params.Multiline,
				ReplaceAll:      params.ReplaceAll,
			})
			if err != nil {
				return amberui.TextWorkshopRegexOutput{Result: currentText, Error: usertext.Reason(err)}
			}
			return amberui.TextWorkshopRegexOutput{Result: res.Output, MatchCount: res.MatchCount}
		},
		OnStripZeroWidth: func(text string) string {
			return textlab.StripZeroWidth(text)
		},
		OnPaste: func(text string) {
			a.hideTextWorkshopWindow()
			a.pastePlainTextDirect(text, false)
		},
		OnCopy: func(text string) {
			if err := a.writeTextWithSelfWrite(text, true); err != nil {
				a.postToUI(func() {
					a.state.ShowToast(failureText(locales.AppCopyWorkshopFailed, err))
				})
				return
			}
			a.postToUI(func() {
				a.state.ShowToast(locales.AppWorkshopCopied())
			})
		},
		OnWriteBack: func(itemID int64, text string) {
			a.handleWorkshopWriteBack(itemID, text)
		},
		OnSplitToQueue: func(text string, delimiter string) {
			a.handleEnqueueSplitText(text, domain.QueueSplitDelimiter(delimiter))
		},
		OnClose: func() {
			a.hideTextWorkshopWindow()
		},
	}))

	opts := window.NewTextWorkshopOptions(
		locales.AppWindowTextWorkshop(),
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.TextWorkshopView(st)),
	)
	win := a.createFloatingWindow(opts)
	cleanups := []func(){a.followWindowTitle(win, locales.AppWindowTextWorkshop)}
	if off := win.OnClose(func(quitting bool) bool {
		if quitting {
			return false
		}
		win.Hide()
		return true
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	a.mu.Lock()
	if a.workshopWin != nil && a.workshopState != nil {
		existingWin, existingState := a.workshopWin, a.workshopState
		a.mu.Unlock()
		for _, off := range cleanups {
			if off != nil {
				off()
			}
		}
		win.Destroy()
		return existingWin, existingState
	}
	a.workshopWin = win
	a.workshopState = st
	a.workshopWinCleanups = cleanups
	a.mu.Unlock()
	return win, st
}

/**
 * hideTextWorkshopWindow 隐藏可复用的文本工坊独立窗口。
 */
func (a *amberApp) hideTextWorkshopWindow() {
	a.mu.Lock()
	win := a.workshopWin
	a.mu.Unlock()
	if win != nil {
		win.Hide()
	}
}

/**
 * handleStripZeroWidth 响应卡片一键「清除零宽」动作，去除隐形零宽字符并写入系统剪贴板。
 */
func (a *amberApp) handleStripZeroWidth(item domain.ClipItem, cleaned string) {
	if cleaned == "" {
		cleaned = textlab.StripZeroWidth(item.ContentText)
	}
	if err := a.writeTextWithSelfWrite(cleaned, true); err != nil {
		a.state.ShowToast(failureText(locales.AppCopyCleanedFailed, err))
		return
	}
	removed := textlab.DetectZeroWidth(item.ContentText)
	if removed > 0 {
		a.state.ShowToast(locales.AppZeroWidthRemoved(removed))
	} else {
		a.state.ShowToast(locales.AppZeroWidthCleaned())
	}
}

/**
 * openTemplateModalForItem 读取当前系统剪贴板文本作为 {{clipboard}} 上下文，弹出动态模板填参预览窗。
 */
func (a *amberApp) openTemplateModalForItem(item domain.ClipItem) {
	if a.state == nil || a.state.TemplateModal == nil {
		return
	}
	clipText := ""
	if snap, err := a.bridge.ReadPasteboardSnapshot(); err == nil && !snap.HasConcealed {
		clipText = snap.Text
	}
	evalCtx := textlab.TemplateEvalContext{
		Now:           a.clock,
		ClipboardText: clipText,
	}
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = firstLineSummary(item.ContentText, locales.AppTemplateFallbackTitle())
	}
	a.state.TemplateModal.OpenFromTextlab(title, item.ContentText, evalCtx)
}

/**
 * handlePasteRenderedTemplate 将动态模板填参求值后的文本执行直接粘贴或仅复制。
 */
func (a *amberApp) handlePasteRenderedTemplate(_ domain.ClipItem, rendered string, copyOnly bool) {
	a.pastePlainTextDirect(rendered, copyOnly)
}

/**
 * pastePlainTextDirect 通过 PasteExecutor 将加工或模板渲染后的纯文本直接粘贴至原焦点应用或降级复制。
 */
func (a *amberApp) pastePlainTextDirect(text string, copyOnly bool) {
	synthetic := domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       firstLineSummary(text, "文本结果"),
		ContentText: text,
		ContentHash: clip.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
	}
	res, err := a.paster.PasteItem(a.ctx, synthetic, clip.PasteOptions{
		ForcePlainText: true,
		CopyOnly:       copyOnly,
		BeforePaste:    a.hidePanelWindow,
	})
	if err != nil {
		a.state.ShowToast(failureText(locales.AppOutputTextFailed, err))
		return
	}
	a.state.ShowToast(res.Message)
	if res.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}
