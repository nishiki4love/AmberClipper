/**
 * @file app_manage.go
 * @description amberApp 的管理类编排：分组与批量操作、光标极速列表、全局与单条内容热键、检查更新、回收站清理。
 * 除特别说明外，方法均在 UI 主线程调用。
 */
package main

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

const (
	/** trashRetention 为回收站保留时长，与删除提示“24 小时回收站”一致。 */
	trashRetention = 24 * time.Hour
	/** trashSweepInterval 为回收站后台清理间隔。 */
	trashSweepInterval = time.Hour
	/** itemShortcutPrefix 为单条内容热键在 ShortcutManager 中的动作前缀。 */
	itemShortcutPrefix = "item:"
)

/**
 * bindManageActions 补齐分组、批量、重命名、清空、录制与检查更新回调。
 */
func (a *amberApp) bindManageActions(act *amberui.Actions) {
	clips := a.store.Clips()

	act.OnPasteMerged = func(items []domain.ClipItem) {
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = it.ContentText
		}
		// 合并结果只写入剪贴板，不落库：PasteItem 会登记防回环哈希，避免生成一条重复的拼接记录。
		a.pasteFromPanel(domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: strings.Join(parts, "\n")}, true)
	}
	act.OnDeleteMany = func(items []domain.ClipItem) {
		ids := make([]int64, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		if err := clips.SoftDelete(a.ctx, ids, a.clock()); err != nil {
			a.state.ShowToast("批量删除失败：" + err.Error())
			return
		}
		a.reloadAllData()
		a.state.ShowToast(fmt.Sprintf("已删除 %d 条记录", len(ids)))
	}
	act.OnRename = func(item domain.ClipItem, title string) error {
		if err := clips.UpdateTitle(a.ctx, item.ID, title); err != nil {
			return err
		}
		a.reloadAllData()
		return nil
	}
	act.OnAssignPinboard = func(ids []int64, boardID int64) error {
		var target *int64
		if boardID > 0 {
			target = &boardID
		}
		// 中途失败时也刷新列表，保证界面与已写入部分一致。
		defer a.reloadAllData()
		for _, id := range ids {
			if err := clips.AssignPinboard(a.ctx, id, target); err != nil {
				return err
			}
		}
		return nil
	}
	act.OnCreatePinboard = func(name, color string) (domain.Pinboard, error) {
		board := domain.Pinboard{Name: name, ColorToken: color, SortOrder: a.nextPinboardOrder()}
		if err := clips.CreatePinboard(a.ctx, &board); err != nil {
			return domain.Pinboard{}, err
		}
		a.reloadPinboards()
		return board, nil
	}
	act.OnUpdatePinboard = func(board domain.Pinboard) error {
		defer a.reloadPinboards()
		return clips.UpdatePinboard(a.ctx, &board)
	}
	act.OnReorderPinboards = func(ids []int64) error {
		defer a.reloadPinboards()
		boards := a.state.Pinboards.Peek()
		for order, id := range ids {
			i := slices.IndexFunc(boards, func(b domain.Pinboard) bool { return b.ID == id })
			if i < 0 || boards[i].SortOrder == order+1 {
				continue
			}
			board := boards[i]
			board.SortOrder = order + 1
			if err := clips.UpdatePinboard(a.ctx, &board); err != nil {
				return err
			}
		}
		return nil
	}
	act.OnDeletePinboard = func(board domain.Pinboard, deleteItems bool) error {
		if err := clips.DeletePinboard(a.ctx, board.ID, deleteItems, a.clock()); err != nil {
			return err
		}
		a.reloadAllData()
		return nil
	}
	act.OnCountPinboardItems = func(id int64) int {
		res, err := clips.Search(a.ctx, domain.SearchQuery{PinboardID: &id, Limit: 1})
		if err != nil {
			log.Printf("amberclipper: 统计分组记录失败: %v", err)
			return 0
		}
		return res.Total
	}
	act.OnClearUnpinned = func() {
		n, err := clips.ClearUnpinned(a.ctx, a.clock())
		if err != nil {
			a.state.ShowToast("清空历史失败：" + err.Error())
			return
		}
		a.reloadAllData()
		a.state.ShowToast(fmt.Sprintf("已清空 %d 条未置顶历史", n))
	}
	act.OnShortcutRecording = a.setShortcutRecording
	act.OnCheckUpdates = func() {
		if _, notice := a.updateSvc.CheckNow(); notice != "" {
			a.state.ShowToast(notice)
		}
		a.syncUpdateStatus()
	}
}

/**
 * pasteFromPanel 执行主面板粘贴并统一处理失败、结果提示与辅助功能降级引导。
 */
func (a *amberApp) pasteFromPanel(item domain.ClipItem, plainText bool) {
	res, err := a.paster.PasteItem(a.ctx, item, clip.PasteOptions{ForcePlainText: plainText, BeforePaste: a.hidePanelWindow})
	if err != nil {
		a.state.ShowToast("粘贴失败：" + err.Error())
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
 * 成功时不打扰前台应用，失败或降级时才呼出主面板说明原因。
 */
func (a *amberApp) pasteWithoutPanel(item domain.ClipItem, plainText bool) {
	hideAll := func() {
		a.cursorList.Hide()
		a.hidePanelWindow()
	}
	res, err := a.paster.PasteItem(a.ctx, item, clip.PasteOptions{ForcePlainText: plainText, BeforePaste: hideAll})
	// 仅复制模式不会触发 BeforePaste，此处补上列表收起。
	a.cursorList.Hide()
	if err != nil {
		a.showPanelWithToast("粘贴失败：" + err.Error())
		return
	}
	if res.DegradedToCopyOnly {
		a.showPanelWithToast(res.Message)
		a.postToUI(func() { a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility) })
	}
}

func (a *amberApp) nextPinboardOrder() int {
	order := 0
	for _, b := range a.state.Pinboards.Peek() {
		order = max(order, b.SortOrder)
	}
	return order + 1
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
 * refreshItems 原位刷新当前已加载的全部分页。
 * 与 reloadItems 的区别：后者在 Offset 大于 0 时追加下一页，用于刷新会产生重复条目。
 */
func (a *amberApp) refreshItems() {
	query := a.state.CurrentSearchQuery()
	query.Limit += max(0, query.Offset-a.listBase)
	query.Offset = min(query.Offset, a.listBase)
	res, err := a.store.Clips().Search(a.ctx, query)
	if err != nil {
		log.Printf("amberclipper: 刷新历史记录失败: %v", err)
		return
	}
	a.state.SetItems(res.Items, res.Total)
}

// ---------- 光标极速列表 ----------

/**
 * toggleCursorList 在光标附近呼出或收起极速列表，不读写主面板停靠状态。
 */
func (a *amberApp) toggleCursorList() {
	if a.cursorList.IsVisible() {
		a.cursorList.Hide()
		return
	}
	a.postToUI(func() {
		res, err := a.store.Clips().Search(a.ctx, domain.SearchQuery{Limit: amberui.CursorListCapacity})
		if err != nil {
			a.showPanelWithToast("读取历史失败：" + err.Error())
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
		ContentProtection: a.settingsSvc.Current().SafeBlurEnabled,
		WindowFactory:     a.resolveOverlayWindowFactory(),
		ScreenProvider:    a.opts.ScreenProvider,
	})
}

// ---------- 全局热键与单条内容热键 ----------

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
				Module:      "剪切板",
				Accelerator: settings.ShortcutAccelerator(b.Shortcut),
				Display:     b.Shortcut,
				Description: "粘贴指定记录",
			},
			Handler: func() { a.pasteBoundItem(id) },
		})
	}

	issues := map[string]string{}
	for _, st := range mgr.ReplaceAll(bindings) {
		if st.Registered {
			continue
		}
		log.Printf("amberclipper: 热键 %s (%s) 注册失败: %s", st.Action, st.Accelerator, st.Error)
		key := string(st.Action)
		if !strings.HasPrefix(key, itemShortcutPrefix) {
			key = "action:" + string(domainActionFor(st.Action))
		}
		if st.Conflict {
			issues[key] = "已被系统或其他应用占用，请改用其他组合"
		} else {
			issues[key] = "系统未接受此组合，请改用其他组合"
		}
	}
	if tray != nil {
		tray.UpdateAccelerators(mgr.Accelerators())
	}
	a.postToUI(func() {
		if !maps.Equal(a.state.ShortcutIssues.Peek(), issues) {
			a.state.ShortcutIssues.Set(issues)
		}
	})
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
		a.showPanelWithToast("读取绑定记录失败：" + err.Error())
		return
	}
	if err != nil || item == nil || item.DeletedAt != nil {
		a.postToUI(a.syncBoundItems)
		a.showPanelWithToast("该快捷键对应的记录已删除，已解除绑定")
		return
	}
	a.pasteWithoutPanel(*item, false)
}

/**
 * syncBoundItems 清理指向已删除记录的绑定，并刷新设置页列表标题。
 */
func (a *amberApp) syncBoundItems() {
	bindings := a.settingsSvc.Current().ItemShortcuts
	bound := make([]amberui.BoundItem, 0, len(bindings))
	stale := map[int64]bool{}
	for _, b := range bindings {
		item, err := a.store.Clips().GetByID(a.ctx, b.ClipID)
		switch {
		case errors.Is(err, domain.ErrNotFound) || (err == nil && item.DeletedAt != nil):
			stale[b.ClipID] = true
		case err != nil:
			// 读取异常时保留绑定，避免临时错误导致用户配置丢失。
			log.Printf("amberclipper: 读取绑定记录 %d 失败: %v", b.ClipID, err)
		default:
			bound = append(bound, amberui.BoundItem{ClipID: b.ClipID, Title: amberui.ItemTitle(*item), Shortcut: b.Shortcut})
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
	if !slices.Equal(a.state.BoundItems.Peek(), bound) {
		a.state.BoundItems.Set(bound)
	}
}

// ---------- 检查更新与回收站 ----------

/**
 * syncUpdateStatus 刷新设置页的更新状态说明，不产生网络请求。
 */
func (a *amberApp) syncUpdateStatus() {
	a.state.UpdateStatus.Set(a.updateSvc.Status(a.settingsSvc.Current().AutoCheckUpdates))
}

/**
 * checkUpdatesFromTray 响应托盘“检查更新”；无法在线检查时呼出主面板说明，避免点击后毫无反馈。
 */
func (a *amberApp) checkUpdatesFromTray() {
	if _, notice := a.updateSvc.CheckNow(); notice != "" {
		a.showPanelWithToast(notice)
	}
	a.postToUI(a.syncUpdateStatus)
}

/**
 * startTrashSweeper 启动时及每小时彻底清除超过 24 小时的已删除记录与无引用媒体。
 */
func (a *amberApp) startTrashSweeper() {
	sweep := func() {
		res, err := a.store.Clips().PurgeExpiredTrash(a.ctx, a.clock().Add(-trashRetention))
		if err != nil && a.ctx.Err() == nil {
			log.Printf("amberclipper: 清理回收站失败: %v", err)
		} else if res.Count > 0 {
			log.Printf("amberclipper: 已彻底清除 %d 条过期删除记录", res.Count)
		}
	}
	a.goBackground(func() {
		ticker := time.NewTicker(trashSweepInterval)
		defer ticker.Stop()
		for {
			sweep()
			select {
			case <-a.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}
