/**
 * @file internal/app/trash.go
 * @description 24 小时轻量回收站的计数、加载、单条/批量恢复、物理删除与清空编排。
 */
package app

import (
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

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
