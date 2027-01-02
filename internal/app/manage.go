/**
 * @file internal/app/manage.go
 * @description 分组与条目管理、光标极速列表、全局与单条记录热键绑定以及检查更新编排。
 */
package app

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/textlab"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * globalShortcutBindings 按设置中的键位映射生成全部全局动作热键，由 applyShortcuts 统一注册。
 * @param bindings 领域层的全局快捷键映射表。
 */
func (a *amberApp) globalShortcutBindings(bindings map[domain.ShortcutAction]string) []window.ShortcutBinding {
	handlers := map[window.ShortcutAction]func(){
		window.ActionPanelToggle: func() {
			a.togglePanel()
		},
		window.ActionPastePlainLatest: func() {
			res, err := a.paster.PasteLatestPlainText(a.ctx)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					a.showPanelWithToast(locales.AppNothingToPaste())
					return
				}
				a.showPanelWithToast(failureText(locales.AppPastePlainFailed, err))
				return
			}
			if res.DegradedToCopyOnly {
				a.showPanelWithToast(res.Message)
				a.postToUI(func() {
					a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
				})
			}
		},
		window.ActionCursorQuickList: a.toggleCursorList,
		window.ActionPanelPinOrReset: func() {
			a.mu.Lock()
			panel := a.panelCtrl
			a.mu.Unlock()
			if panel != nil {
				panel.ResetToCenter()
			}
			a.postToUI(func() {
				a.state.SetDockEdge(window.DockCenter)
				a.state.ShowToast(locales.AppPanelCentered())
			})
		},
		window.ActionPinboardPrev: func() {
			a.postToUI(func() {
				a.state.CyclePinboard(-1)
			})
		},
		window.ActionPinboardNext: func() {
			a.postToUI(func() {
				a.state.CyclePinboard(1)
			})
		},
		window.ActionCaptureArea: func() {
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          domain.CaptureModeRegion,
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		},
		window.ActionCaptureRepeat: func() {
			a.startRepeatLastCapture()
		},
		window.ActionCaptureScroll: func() {
			a.triggerScrollCapture()
		},
		window.ActionCaptureOCR: func() {
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          domain.CaptureModeRegion,
				AutoRunOCR:    true,
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		},
		window.ActionPinToggleClickThrough: func() {
			a.handleGlobalPinClickThroughToggle()
		},
	}

	specs := window.DefaultShortcutSpecs()
	customAccs := domainShortcutsToWindowAccelerators(bindings)
	out := make([]window.ShortcutBinding, 0, len(specs)+domain.MaxItemShortcuts)
	for _, spec := range specs {
		if acc := customAccs[spec.Action]; acc != "" {
			spec.Accelerator = acc
		}
		fn := handlers[spec.Action]
		if fn != nil {
			fn = a.unlessMigrating(fn)
		}
		out = append(out, window.ShortcutBinding{Spec: spec, Handler: fn})
	}
	return out
}

/**
 * domainShortcutsToWindowAccelerators 将领域层快捷键映射表转换为 window 包识别的 MyGo 加速器映射。
 * @param src 领域层快捷键映射（如 "⌘⇧V"）。
 * @returns 适配 window.ShortcutAction 的 MyGo 加速器映射（如 "Cmd+Shift+V"）。
 */
func domainShortcutsToWindowAccelerators(src map[domain.ShortcutAction]string) map[window.ShortcutAction]string {
	out := make(map[window.ShortcutAction]string, len(src))
	for dAct, wAct := range windowActions {
		if combo, ok := src[dAct]; ok {
			if acc := settings.ShortcutAccelerator(combo); acc != "" {
				out[wAct] = acc
			}
		}
	}
	return out
}

/** windowActions 将领域层快捷键动作映射到窗口层热键动作。 */
var windowActions = map[domain.ShortcutAction]window.ShortcutAction{
	domain.ShortcutCaptureRegion:    window.ActionCaptureArea,
	domain.ShortcutCaptureRepeat:    window.ActionCaptureRepeat,
	domain.ShortcutCaptureScroll:    window.ActionCaptureScroll,
	domain.ShortcutCaptureOCR:       window.ActionCaptureOCR,
	domain.ShortcutTogglePanel:      window.ActionPanelToggle,
	domain.ShortcutDirectPlainPaste: window.ActionPastePlainLatest,
	domain.ShortcutQuickList:        window.ActionCursorQuickList,
	domain.ShortcutResetPanel:       window.ActionPanelPinOrReset,
	domain.ShortcutPrevPinboard:     window.ActionPinboardPrev,
	domain.ShortcutNextPinboard:     window.ActionPinboardNext,
}

/**
 * domainActionFor 反查窗口层动作对应的领域动作，用于在设置页对应行展示注册失败原因。
 */
func domainActionFor(action window.ShortcutAction) domain.ShortcutAction {
	for dAct, wAct := range windowActions {
		if wAct == action {
			return dAct
		}
	}
	return ""
}

/**
 * shortcutsEqual 比较两份全局快捷键映射表内容是否完全一致。
 */
func shortcutsEqual(a, b map[domain.ShortcutAction]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

const (
	/** itemShortcutPrefix 为单条内容热键在 ShortcutManager 中的动作前缀。 */
	itemShortcutPrefix = "item:"
)

/**
 * bindManageActions 补齐重命名、分组改色与排序、键位录制与检查更新回调。
 */
func (a *amberApp) bindManageActions(act *amberui.Actions) {
	act.OnRename = a.renameItem
	act.OnSetPinboardColor = func(id int64, token string) error {
		defer a.reloadPinboards()
		return a.updatePinboard(id, func(b *domain.Pinboard) { b.ColorToken = token })
	}
	act.OnReorderPinboards = func(ids []int64) error {
		defer a.reloadPinboards()
		// 智能规则按分组顺序匹配，顺序变化后缓存的规则须重新读取。
		defer a.smartRules.Invalidate()
		for order, id := range ids {
			if err := a.updatePinboard(id, func(b *domain.Pinboard) { b.SortOrder = order + 1 }); err != nil {
				return err
			}
		}
		return nil
	}
	act.OnShortcutRecording = a.setShortcutRecording
	act.OnCheckUpdates = func() {
		if _, notice := a.updateSvc.CheckNow(); notice != "" {
			a.state.ShowToast(notice)
		}
		a.syncUpdateStatus()
	}
}

/** errRenameLocked 表示重命名期间私密分组已经锁定，条目不能再写入。 */
var errRenameLocked = usertext.New("manage: private group is locked", locales.AppUnlockFirst)

/**
 * renameItem 保存卡片标题。私密条目的标题属于密文，必须重新加密后保存。
 */
func (a *amberApp) renameItem(item domain.ClipItem, title string) error {
	if item.IsEncrypted {
		if item.PinboardID == nil || !a.vaultSvc.TouchActivity(*item.PinboardID) {
			return errRenameLocked
		}
		a.saveEncryptedEdit(item, title, item.ContentText)
		return nil
	}
	if err := a.store.Clips().UpdateTitle(a.ctx, item.ID, title); err != nil {
		return err
	}
	a.reloadAllData()
	return nil
}

/**
 * updatePinboard 以资料库中的最新分组为基准修改单个字段。界面快照可能早于同步或编辑器的写入，直接保存会覆盖对方的改动。
 */
func (a *amberApp) updatePinboard(id int64, mutate func(*domain.Pinboard)) error {
	board, err := a.store.Clips().GetPinboard(a.ctx, id)
	if err != nil {
		return err
	}
	before := *board
	mutate(board)
	if board.ColorToken == before.ColorToken && board.SortOrder == before.SortOrder {
		return nil
	}
	return a.store.Clips().UpdatePinboard(a.ctx, board)
}

/**
 * assignPendingTo 把「新建分组并归入」流程中等待归类的记录移入刚建成的分组。
 */
func (a *amberApp) assignPendingTo(boardID int64) {
	if items := a.state.TakePendingAssign(); len(items) > 0 {
		a.handleAssignPinboard(items, boardID)
	}
}

/**
 * hasTemplateFields 判断条目是否为需要先填写参数的动态模板。
 */
func hasTemplateFields(item domain.ClipItem) bool {
	return item.ContentType == domain.ContentTypeTemplate && len(textlab.ParseTemplate(item.ContentText).Fields) > 0
}

/**
 * pasteFromPanel 执行主面板粘贴并统一处理失败、结果提示与辅助功能降级引导。
 */
func (a *amberApp) pasteFromPanel(item domain.ClipItem, plainText bool) {
	if !a.requirePrivateUnlocked(item) {
		return
	}
	if hasTemplateFields(item) {
		// 经由界面状态打开才会登记模板所属条目，私密分组锁定时据此关闭填参窗并清除明文。
		a.state.OpenTemplateModalForItem(item, textlab.TemplateEvalContext{})
		return
	}
	opts := clip.PasteOptions{ForcePlainText: plainText, BeforePaste: a.hidePanelWindow}
	if item.IsEncrypted {
		// 粘贴前会隐藏主面板，「隐藏即锁」的分组随即锁定，因此必须先取得图片明文。
		png, ok := a.preparePrivatePaste(item)
		if !ok {
			return
		}
		defer vault.ZeroBytes(png)
		opts.ImagePNGOverride = png
	}
	res, err := a.paster.PasteItem(a.ctx, item, opts)
	if err != nil {
		a.state.ShowToast(failureText(locales.AppPasteFailed, err))
		return
	}
	a.state.ClearRevealedSecrets()
	a.state.ShowToast(res.Message)
	if res.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}

/**
 * pasteWithoutPanel 用于主面板未参与的粘贴入口（极速列表、单条热键）：
 * 成功时不打扰前台应用，失败或降级时才呼出主面板说明原因。私密条目不从这里粘贴。
 */
func (a *amberApp) pasteWithoutPanel(item domain.ClipItem, plainText bool) {
	if item.IsEncrypted || a.blockedByMigration() {
		a.cursorList.Hide()
		return
	}
	if hasTemplateFields(item) {
		a.cursorList.Hide()
		a.showPanel()
		a.postToUI(func() { a.state.OpenTemplateModalForItem(item, textlab.TemplateEvalContext{}) })
		return
	}
	hideAll := func() {
		a.cursorList.Hide()
		a.hidePanelWindow()
	}
	res, err := a.paster.PasteItem(a.ctx, item, clip.PasteOptions{ForcePlainText: plainText, BeforePaste: hideAll})
	// 仅复制模式不会触发 BeforePaste，此处补上列表收起。
	a.cursorList.Hide()
	if err != nil {
		a.showPanelWithToast(failureText(locales.AppPasteFailed, err))
		return
	}
	if res.DegradedToCopyOnly {
		a.showPanelWithToast(res.Message)
		a.postToUI(func() { a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility) })
	}
}

func (a *amberApp) reloadPinboards() {
	boards, err := a.store.Clips().ListPinboards(a.ctx)
	if err != nil {
		log.Printf("amberclipper: 读取分组失败: %v", err)
		return
	}
	a.state.SetPinboards(boards)
}

/**
 * toggleCursorList 在光标附近呼出或收起极速列表，不读写主面板停靠状态。
 */
func (a *amberApp) toggleCursorList() {
	if a.cursorList.IsVisible() {
		a.cursorList.Hide()
		return
	}
	a.postToUI(func() {
		res, err := a.store.Clips().Search(a.ctx, domain.SearchQuery{Limit: amberui.CursorListCapacity, ExcludeEncryptedLocked: true})
		if err != nil {
			a.showPanelWithToast(failureText(locales.AppReadHistoryFailed, err))
			return
		}
		// 先写入内容再展示，避免首帧闪现上一次的列表。
		a.cursorListState.Load(res.Items)
		a.cursorList.Show(amberui.CursorListHeight(len(res.Items)))
	})
}

/**
 * newCursorList 创建极速列表状态与控制器，原生窗口延迟到首次呼出时创建。
 */
func (a *amberApp) newCursorList() {
	a.cursorListState = amberui.NewCursorListState(a.state, a.pasteWithoutPanel, func() { a.cursorList.Hide() })
	a.cursorList = window.NewCursorListController(window.CursorListOptions{
		Content:           ui.View(amberui.CursorListView(a.cursorListState)),
		Vibrancy:          vibrancyForTheme(a.currentTheme().Dark),
		ContentProtection: a.effectiveSafeBlur(),
		WindowFactory:     a.resolveOverlayWindowFactory(),
		ScreenProvider:    a.opts.ScreenProvider,
	})
}

/**
 * applyShortcuts 按当前设置整体重注册全局热键与单条内容热键，并把系统占用等失败原因同步到设置页。
 * 录制进行中只保持注销状态，结束后由 setShortcutRecording(false) 重新调用。
 */
func (a *amberApp) applyShortcuts() {
	a.mu.Lock()
	mgr, tray, recording := a.shortcutMgr, a.trayMgr, a.shortcutRecording
	a.mu.Unlock()
	if mgr == nil {
		return
	}
	if recording {
		mgr.UnregisterAll()
		return
	}

	cfg := a.settingsSvc.Current()
	bindings := a.globalShortcutBindings(cfg.GlobalShortcuts)
	for _, b := range cfg.ItemShortcuts {
		id := b.ClipID
		bindings = append(bindings, window.ShortcutBinding{
			Spec: window.ShortcutSpec{
				Action:      window.ShortcutAction(fmt.Sprintf("%s%d", itemShortcutPrefix, id)),
				Accelerator: settings.ShortcutAccelerator(b.Shortcut),
				Display:     b.Shortcut,
				Description: locales.ManageShortcutPasteItem(),
			},
			Handler: a.unlessMigrating(func() { a.pasteBoundItem(id) }),
		})
	}

	issues := map[string]bool{}
	for _, st := range mgr.ReplaceAll(bindings) {
		if st.Registered {
			continue
		}
		log.Printf("amberclipper: 热键 %s (%s) 注册失败: %s", st.Action, st.Accelerator, st.Error)
		key := string(st.Action)
		if !strings.HasPrefix(key, itemShortcutPrefix) {
			key = "action:" + string(domainActionFor(st.Action))
		}
		issues[key] = st.Conflict
	}
	if tray != nil {
		tray.UpdateAccelerators(mgr.Accelerators())
	}
	a.postToUI(func() {
		a.shortcutIssues = issues
		a.renderShortcutIssues()
	})
}

/**
 * renderShortcutIssues 以当前语言写入热键注册失败的原因，语言切换时重新执行。
 */
func (a *amberApp) renderShortcutIssues() {
	texts := make(map[string]string, len(a.shortcutIssues))
	for key, conflict := range a.shortcutIssues {
		if conflict {
			texts[key] = locales.ManageShortcutOccupied()
		} else {
			texts[key] = locales.ManageShortcutRejected()
		}
	}
	if !maps.Equal(a.state.ShortcutIssues.Peek(), texts) {
		a.state.ShortcutIssues.Set(texts)
	}
}

/**
 * setShortcutRecording 在设置页录制键位期间暂停全部全局热键，否则已注册组合会被系统先行截获。
 */
func (a *amberApp) setShortcutRecording(on bool) {
	a.mu.Lock()
	changed := a.shortcutRecording != on
	a.shortcutRecording = on
	a.mu.Unlock()
	if changed {
		a.applyShortcuts()
	}
}

/**
 * pasteBoundItem 响应单条内容专属热键；记录已被删除时清理失效绑定并说明原因。
 */
func (a *amberApp) pasteBoundItem(id int64) {
	item, err := a.store.Clips().GetByID(a.ctx, id)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		a.showPanelWithToast(failureText(locales.AppReadHistoryFailed, err))
		return
	}
	if err != nil || item == nil || item.DeletedAt != nil {
		a.postToUI(a.syncBoundItems)
		a.showPanelWithToast(locales.ManageShortcutGone())
		return
	}
	if item.IsEncrypted {
		a.postToUI(a.syncBoundItems)
		a.showPanelWithToast(locales.ManageShortcutNowPrivate())
		return
	}
	a.pasteWithoutPanel(*item, false)
}

/**
 * syncBoundItems 清理指向已删除或已转为私密的记录的绑定，并刷新设置页列表标题。
 */
func (a *amberApp) syncBoundItems() {
	bindings := a.settingsSvc.Current().ItemShortcuts
	bound := make([]domain.ClipItem, 0, len(bindings))
	stale := map[int64]bool{}
	for _, b := range bindings {
		item, err := a.store.Clips().GetByID(a.ctx, b.ClipID)
		switch {
		case errors.Is(err, domain.ErrNotFound) || (err == nil && (item.DeletedAt != nil || item.IsEncrypted)):
			stale[b.ClipID] = true
		case err != nil:
			// 读取异常时保留绑定，避免临时错误导致用户配置丢失。
			log.Printf("amberclipper: 读取绑定记录 %d 失败: %v", b.ClipID, err)
		default:
			bound = append(bound, *item)
		}
	}
	if len(stale) > 0 {
		updated, err := a.settingsSvc.Update(a.ctx, func(cfg *domain.AppSettings) {
			settings.RetainItemShortcuts(cfg, func(id int64) bool { return !stale[id] })
		})
		if err != nil {
			log.Printf("amberclipper: 清理失效绑定失败: %v", err)
		} else {
			a.state.Settings.Set(updated)
		}
	}
	a.boundClips = bound
	a.renderBoundItems()
}

/**
 * renderBoundItems 以当前语言写入绑定列表。无标题记录的名称由类型与尺寸生成，语言切换时重新执行。
 */
func (a *amberApp) renderBoundItems() {
	cfg := a.settingsSvc.Current()
	rows := make([]amberui.BoundItem, 0, len(a.boundClips))
	for _, item := range a.boundClips {
		if combo := cfg.ItemShortcutFor(item.ID); combo != "" {
			rows = append(rows, amberui.BoundItem{ClipID: item.ID, Title: amberui.ItemTitle(item), Shortcut: combo})
		}
	}
	if !slices.Equal(a.state.BoundItems.Peek(), rows) {
		a.state.BoundItems.Set(rows)
	}
}

/**
 * syncUpdateStatus 刷新设置页的更新状态说明，不产生网络请求。
 */
func (a *amberApp) syncUpdateStatus() {
	a.showText(a.state.UpdateStatus, func() string { return a.updateSvc.Status(a.settingsSvc.Current().AutoCheckUpdates) })
}

/**
 * checkUpdatesFromTray 响应托盘「检查更新」；无法在线检查时呼出主面板说明，避免点击后毫无反馈。
 */
func (a *amberApp) checkUpdatesFromTray() {
	if _, notice := a.updateSvc.CheckNow(); notice != "" {
		a.showPanelWithToast(notice)
	}
	a.postToUI(a.syncUpdateStatus)
}
