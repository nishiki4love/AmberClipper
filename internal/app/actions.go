/**
 * @file internal/app/actions.go
 * @description 组装传递给表现层 internal/ui 的全部交互回调集合。
 */
package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * buildUIActions 装配 UI 层与底层仓储、截图/标注/贴图/OCR 引擎、粘贴执行器、窗口控制器及系统桥接之间的完整动作回调集合。
 * @returns 完整绑定的 amberui.Actions 结构体。
 */
func (a *amberApp) buildUIActions() amberui.Actions {
	actions := amberui.Actions{
		OnPaste: a.pasteFromPanel,
		OnPasteImageFile: func(item domain.ClipItem) {
			filePath := firstLinePath(item.ContentText)
			res, err := a.paster.PasteImageFileAsImageWithOptions(a.ctx, filePath, clip.PasteOptions{
				BeforePaste: a.hidePanelWindow,
			})
			if err != nil {
				a.state.ShowToast(failureText(locales.AppImageConvertFailed, err))
				return
			}
			a.state.ShowToast(res.Message)
			if res.DegradedToCopyOnly {
				a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
			}
		},
		OnRevealInFinder: func(item domain.ClipItem) {
			filePath := firstLinePath(item.ContentText)
			if err := a.paster.RevealInFinder(a.ctx, filePath); err != nil {
				a.state.ShowToast(failureText(locales.AppRevealFailed, err))
				return
			}
			a.state.ShowToast(locales.AppRevealed())
		},
		OnOpenURL: func(item domain.ClipItem) {
			if err := a.paster.OpenLink(a.ctx, item.ContentText); err != nil {
				a.state.ShowToast(failureText(locales.AppOpenLinkFailed, err))
				return
			}
			a.state.ShowToast(locales.AppLinkOpened())
		},
		OnCopyCleanURL: func(item domain.ClipItem) {
			res, err := a.paster.CopyCleanURL(a.ctx, item.ContentText)
			if err != nil {
				a.state.ShowToast(failureText(locales.AppCopyCleanLinkFailed, err))
				return
			}
			if res.RemovedTrackers > 0 {
				a.state.ShowToast(locales.AppCleanLinkCopiedRemoved(res.RemovedTrackers))
			} else {
				a.state.ShowToast(locales.AppCleanLinkCopied())
			}
		},
		OnCopyPath: func(item domain.ClipItem) {
			filePath := firstLinePath(item.ContentText)
			if _, err := a.paster.CopyAbsolutePath(a.ctx, filePath); err != nil {
				a.state.ShowToast(failureText(locales.AppCopyPathFailed, err))
				return
			}
			a.state.ShowToast(locales.AppPathCopied())
		},
		OnCopyColor: func(_ domain.ClipItem, format string, value string) {
			if strings.TrimSpace(value) == "" {
				return
			}
			if err := a.writeTextWithSelfWrite(value, true); err != nil {
				a.state.ShowToast(failureText(locales.AppCopyColorFailed, err))
				return
			}
			a.state.ShowToast(locales.AppColorCopied(format, value))
		},
		OnEditSave:       a.saveQuickLookEdit,
		OnLoadLatestItem: a.loadLatestItem,
		OnDelete: func(item domain.ClipItem) {
			if err := a.store.Clips().SoftDelete(a.ctx, []int64{item.ID}, a.clock()); err != nil {
				a.state.ShowToast(failureText(locales.AppDeleteItemFailed, err))
				return
			}
			a.state.CloseQuickLook()
			a.reloadAllData()
			a.state.ShowToast(locales.AppMovedToTrash())
		},
		OnTogglePin: func(item domain.ClipItem) {
			nextPinned := !item.IsPinned
			if err := a.store.Clips().SetPinned(a.ctx, item.ID, nextPinned); err != nil {
				a.state.ShowToast(failureText(locales.AppKeepAtTopFailed, err))
				return
			}
			a.refreshItems()
			if nextPinned {
				a.state.ShowToast(locales.AppKeptAtTop())
			} else {
				a.state.ShowToast(locales.AppNoLongerAtTop())
			}
		},
		// 手动值落库时 handleSettingsChanged 已同步守卫、托盘与全部窗口，这里再按守卫的合成结果确认一次。
		OnToggleSafeBlur: func(_ bool) {
			a.applyContentProtection(a.effectiveSafeBlur())
		},
		OnLoadNearbyContext: a.loadNearbyContext,
		OnCopyItem:          a.copyItem,
		OnChangeLanguage:    a.changeLanguage,
		Sync:                a.syncSettingsActions(),
		StorageMigration:    a.storageMigrationActions(),
		OnLocateInHistory: func(item domain.ClipItem) {
			idx, err := a.store.Clips().LocateHistoryIndex(a.ctx, item.ID)
			if err != nil {
				a.refreshItems()
				if item.IsEncrypted {
					a.state.ShowToast(locales.AppPrivateNotInHistory())
					return
				}
				a.state.ShowToast(locales.AppLocateFailed())
				return
			}
			pageSize := domain.DefaultSearchPageSize
			a.state.PageOffset.Set((idx / pageSize) * pageSize)
			a.refreshItems()
			if idx >= 0 && idx < len(a.state.Items.Peek()) {
				a.state.SelectedIndex.Set(idx)
			}
			a.state.ShowToast(locales.AppLocated(idx + 1))
		},
		OnResetCenter: func() {
			a.mu.Lock()
			panel := a.panelCtrl
			a.mu.Unlock()
			if panel != nil {
				panel.ResetToCenter()
			}
		},
		OnHidePanel: func() {
			a.hidePanelWindow()
		},
		OnTriggerScreenshot: func() {
			a.startRegionCapture(domain.CaptureRequest{
				Mode:          domain.CaptureModeRegion,
				HideMainPanel: a.settingsSvc.Current().HidePanelOnCapture,
			})
		},
		OnTriggerScrollCapture: func() {
			a.triggerScrollCapture()
		},
		OnTriggerAnnotate: func(item domain.ClipItem) {
			a.triggerAnnotateClipItem(item)
		},
		OnTriggerPinToScreen: func(item domain.ClipItem) {
			a.triggerPinClipItem(item)
		},
		OnTriggerOCR: func(item domain.ClipItem) {
			a.triggerOCRClipItem(item)
		},
		OnOpenAccessibilitySettings: func() {
			if err := a.bridge.OpenAccessibilitySettings(); err != nil {
				a.state.ShowToast(failureText(locales.AppOpenAccessibilityFailed, err))
			}
		},
		OnOpenScreenRecordingSettings: func() {
			if err := a.bridge.OpenScreenRecordingSettings(); err != nil {
				a.state.ShowToast(failureText(locales.AppOpenScreenRecordingFailed, err))
			}
		},
		OnCheckAccessibility: func() bool {
			return a.bridge.CheckAccessibility()
		},
		OnCheckScreenRecording: func() bool {
			return a.capturer.CheckScreenRecordingPermission()
		},
		OnRequestScreenRecording: func() bool {
			return a.capturer.RequestScreenRecordingPermission()
		},
		OnChooseScreenshotSaveDir: func() {
			a.chooseScreenshotSaveDir()
		},
		OnOpenDataDir: func() {
			a.openDataDir()
		},
		OnReload: func(query domain.SearchQuery) {
			a.reloadItems(query)
		},
		OnOpenImageViewer: func(items []domain.ClipItem, initialIndex int) {
			a.openImageViewer(items, initialIndex)
		},
		OnMergePaste: func(items []domain.ClipItem) {
			a.handleMergePaste(items)
		},
		OnAddToQueue: func(items []domain.ClipItem) {
			a.handleEnqueueItems(items)
		},
		OnBatchDelete: func(items []domain.ClipItem) {
			a.handleBatchDelete(items)
		},
		OnBuildCollagePreview: func(items []domain.ClipItem, cfg domain.CollageSettings) (*ui.Bitmap, error) {
			return a.buildCollagePreview(items, cfg)
		},
		OnStitchCollage: func(items []domain.ClipItem, req domain.CollageRequest, openEditor bool) {
			a.handleStitchCollage(items, req, openEditor)
		},
		OnOpenTrash: func() {
			a.refreshTrashData()
		},
		OnRestoreTrashItem: func(item domain.ClipItem) {
			a.handleRestoreTrashItem(item)
		},
		OnHardDeleteTrashItem: func(item domain.ClipItem) {
			a.handleHardDeleteTrashItem(item)
		},
		OnRestoreAllTrash: func() {
			a.handleRestoreAllTrash()
		},
		OnEmptyTrash: func() {
			a.handleEmptyTrash()
		},
		OnEmptyTrashFromSettings: func() {
			a.handleEmptyTrash()
		},
		OnClearUnpinnedHistory: func() {
			a.handleClearUnpinnedHistory()
		},
		OnOpenTextWorkshop: func() {
			a.openTextWorkshopForSelected()
		},
		OnOpenTextWorkshopItem: func(item domain.ClipItem) {
			a.openTextWorkshopWindow(item)
		},
		OnStripZeroWidth: func(item domain.ClipItem, cleaned string) {
			a.handleStripZeroWidth(item, cleaned)
		},
		OnToggleQueueCapsule: func() {
			a.toggleQueueCapsuleWindow()
		},
		OnFilterBarVisibilityChange: func(visible bool) {
			a.mu.Lock()
			ctrl := a.panelCtrl
			a.mu.Unlock()
			if ctrl == nil {
				return
			}
			// 展开二次筛选条时临时补足 46px 高度，避免底部卡片被裁切。
			if visible {
				ctrl.SetExtraHeight(46)
				return
			}
			ctrl.SetExtraHeight(0)
		},
		OnEnqueueItem: func(item domain.ClipItem) {
			a.handleEnqueueItems([]domain.ClipItem{item})
		},
		OnEnqueueSplitText: func(text string, delimiter domain.QueueSplitDelimiter) {
			a.handleEnqueueSplitText(text, delimiter)
		},
		OnPasteNextQueue: func() {
			a.handlePasteNextQueue()
		},
		OnOpenTemplateModal: func(item domain.ClipItem) {
			a.openTemplateModalForItem(item)
		},
		OnPasteRenderedTemplate: func(item domain.ClipItem, rendered string) {
			a.handlePasteRenderedTemplate(item, rendered, false)
		},
		OnCopyRenderedTemplate: func(item domain.ClipItem, rendered string) {
			a.handlePasteRenderedTemplate(item, rendered, true)
		},
		PinboardEditor: amberui.PinboardEditorActions{
			OnPreviewChange:      a.scheduleRulePreview,
			OnSave:               a.handlePinboardSave,
			OnDeletePinboardOnly: a.deletePinboardKeepItems,
			OnDeleteWithItems:    a.deletePinboardWithItems,
			OnCancel:             a.cancelRulePreview,
		},
		Vault: amberui.VaultModalActions{
			OnCreateVault:      a.handleCreateVault,
			OnCopyRecoveryKey:  a.handleCopyRecoveryKey,
			OnRecoveryKeySaved: a.handleRecoveryKeySaved,
			OnUnlock:           a.handleVaultUnlock,
			OnRecoverWithKey:   a.handleVaultRecover,
			OnChangePassphrase: a.handleVaultChangePassphrase,
			OnLockNow:          a.handleVaultLockNow,
			OnAutoLockChange:   func(int) { a.applyVaultAutoLock() },
			OnClose:            a.handleVaultModalClosed,
		},
		Batch3: amberui.Batch3SettingsActions{
			// 自动模糊开关、名单与引擎选择已经写入偏好设置，由 handleSettingsChanged 统一生效。
			OnOpenVaultModal:   a.openVaultManager,
			OnLockVaultNow:     a.lockAllVaults,
			OnSetVaultAutoLock: func(int) { a.applyVaultAutoLock() },
			OnDownloadModel:    a.startModelDownload,
			OnCancelDownload:   func(string) { a.cancelModelDownload() },
			OnDeleteModel:      a.deleteOCRModel,
		},
		OnEditPinboard:           a.editPinboard,
		OnLockedPinboardSelected: func(board domain.Pinboard) { a.openVaultUnlock(board, nil) },
		OnAssignPinboard:         a.handleAssignPinboard,
		OnLoadEncryptedMedia:     a.loadEncryptedMedia,
		OnPrivateActivity:        func(id int64) { a.vaultSvc.TouchActivity(id) },
		// PanelState.UpdateSettings 已直接通过 SettingsService.Update 持久化并触发 Subscribe 副作用，
		// 此处避免二次执行 mutate 造成布尔开关反转。
		OnUpdateSettings: nil,
	}
	a.bindManageActions(&actions)
	return actions
}
