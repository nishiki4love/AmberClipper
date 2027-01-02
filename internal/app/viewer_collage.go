/**
 * @file internal/app/viewer_collage.go
 * @description 独立无边框看图预览窗、邻近上下文查看、多选批量操作与多图实时拼图编排。
 */
package app

import (
	"fmt"
	"image"
	"log"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * openImageViewer 打开或复用独立无边框毛玻璃看图预览窗，自动载入当前历史图片序列并定位至目标索引。
 * @param items 可供左右切换浏览的历史图片切片。
 * @param initialIndex 当前选中图片索引。
 */
func (a *amberApp) openImageViewer(items []domain.ClipItem, initialIndex int) {
	filtered := filterImageItems(items)
	if len(filtered) == 0 {
		filtered = filterImageItems(a.state.Items.Peek())
	}
	if len(filtered) == 0 {
		a.state.ShowToast(locales.AppNoImagesToPreview())
		return
	}
	if initialIndex < 0 {
		initialIndex = 0
	}
	if initialIndex >= len(filtered) {
		initialIndex = len(filtered) - 1
	}

	win, st := a.ensureImageViewerWindow(filtered, initialIndex)
	st.SetItems(filtered, initialIndex)
	if win != nil {
		win.Show()
		win.Focus()
	}
}

/**
 * ensureImageViewerWindow 按需懒创建并复用独立看图预览窗（关闭时隐藏以实现极速二次打开）。
 */
func (a *amberApp) ensureImageViewerWindow(items []domain.ClipItem, initialIndex int) (window.NativeWindow, *amberui.ImageViewerState) {
	a.mu.Lock()
	if a.viewerWin != nil && a.viewerState != nil {
		win, st := a.viewerWin, a.viewerState
		a.mu.Unlock()
		return win, st
	}
	a.mu.Unlock()

	viewerState := amberui.NewImageViewerState(items, initialIndex, a.secondaryTheme, guardedActions(a, amberui.ImageViewerActions{
		OnAnnotate: func(item domain.ClipItem) {
			a.triggerAnnotateClipItem(item)
		},
		OnPin: func(item domain.ClipItem) {
			a.triggerPinClipItem(item)
		},
		OnOCR: func(item domain.ClipItem) {
			a.triggerOCRClipItem(item)
		},
		OnSaveTransform: func(item domain.ClipItem, tr amberui.ImageTransformState, overwrite bool) {
			a.saveImageViewerTransform(item, tr, overwrite)
		},
		OnClose: func() {
			a.hideImageViewerWindow()
		},
		OnLoadEncryptedMedia: a.loadEncryptedMedia,
	}))

	opts := window.NewImageViewerOptions(
		locales.AppWindowImageViewer(),
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.ImageViewerView(viewerState)),
	)
	win := a.createFloatingWindow(opts)
	cleanups := []func(){a.followWindowTitle(win, locales.AppWindowImageViewer)}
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
	if a.viewerWin != nil && a.viewerState != nil {
		existingWin, existingState := a.viewerWin, a.viewerState
		a.mu.Unlock()
		for _, off := range cleanups {
			if off != nil {
				off()
			}
		}
		win.Destroy()
		return existingWin, existingState
	}
	a.viewerWin = win
	a.viewerState = viewerState
	a.viewerWinCleanups = cleanups
	a.mu.Unlock()
	return win, viewerState
}

/**
 * hideImageViewerWindow 隐藏独立看图预览窗以便后续快速复用。
 */
func (a *amberApp) hideImageViewerWindow() {
	a.mu.Lock()
	win := a.viewerWin
	a.mu.Unlock()
	if win != nil {
		win.Hide()
	}
}

/**
 * saveImageViewerTransform 将独立看图窗中累积的水平/垂直翻转与 90° 旋转组合变换无损落盘，
 * 支持覆盖原历史卡片或另存为新记录，并同步刷新主面板与看图窗列表。
 */
func (a *amberApp) saveImageViewerTransform(item domain.ClipItem, tr amberui.ImageTransformState, overwrite bool) {
	if tr.IsIdentity() {
		return
	}
	a.goBackground(func() {
		if a.isPrivateItem(item) {
			a.postToUI(func() {
				a.state.ShowToast(locales.AppPrivateItemBlocked())
			})
			return
		}
		imgPath := strings.TrimSpace(item.MediaOriginalPath)
		if imgPath == "" {
			imgPath = strings.TrimSpace(item.MediaThumbPath)
		}
		if imgPath == "" {
			a.postToUI(func() {
				a.state.ShowToast(locales.AppTransformNoFile())
			})
			return
		}
		raw, err := os.ReadFile(imgPath)
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppReadImageFileFailed, err))
			})
			return
		}
		src, err := decodeImageToNRGBA(raw)
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppDecodeImageFailed, err))
			})
			return
		}
		transformed := applyCombinedViewerTransform(src, tr)
		// 与移入私密分组互斥，核对与写入之间不会再被加密插队。
		a.batch3.moveMu.Lock()
		saved, overwrite, conflict, err := a.commitImageEdit(item, transformed, overwrite)
		a.batch3.moveMu.Unlock()
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppSaveTransformFailed, err))
			})
			return
		}

		if overwrite {
			amberui.EvictThumbnails(item.MediaOriginalPath, item.MediaThumbPath)
		}
		a.postToUI(func() {
			a.reloadAllData()
			a.mu.Lock()
			vs := a.viewerState
			a.mu.Unlock()
			if vs != nil {
				latestImages := filterImageItems(a.state.Items.Peek())
				targetIdx := findClipItemIndex(latestImages, saved.ID)
				if targetIdx < 0 {
					latestImages = []domain.ClipItem{saved}
					targetIdx = 0
				}
				vs.SetItems(latestImages, targetIdx)
				vs.SetSourceImage(transformed)
				if conflict != "" {
					vs.ToastMessage.Set(conflict)
				} else if overwrite {
					vs.ToastMessage.Set(locales.AppTransformReplaced())
				} else {
					vs.ToastMessage.Set(locales.AppTransformSavedAsNew())
				}
			}
			if conflict != "" {
				a.state.ShowToast(conflict)
			} else if overwrite {
				a.state.ShowToast(locales.AppTransformReplacedItem())
			} else {
				a.state.ShowToast(locales.AppTransformSavedAsNewItem())
			}
		})
	})
}

/**
 * applyCombinedViewerTransform 按与 ImageViewer 预览一致的顺序（先水平/垂直翻转，再顺时针旋转 90°/180°/270°）
 * 调用 capture 无损像素重排函数执行组合变换。
 */
func applyCombinedViewerTransform(src *image.NRGBA, tr amberui.ImageTransformState) *image.NRGBA {
	cur := capture.ImageToNRGBA(src)
	if cur == nil || tr.IsIdentity() {
		return cur
	}
	if tr.FlipH {
		cur = capture.FlipHorizontal(cur)
	}
	if tr.FlipV {
		cur = capture.FlipVertical(cur)
	}
	rot := ((tr.RotationDeg % 360) + 360) % 360
	switch rot {
	case 90:
		cur = capture.Rotate90CW(cur)
	case 180:
		cur = capture.Rotate90CW(capture.Rotate90CW(cur))
	case 270:
		cur = capture.Rotate90CCW(cur)
	}
	return cur
}

/**
 * handleBatchDelete 将主面板多选中的全部记录批量软删除移入 24 小时本地回收站。
 */
func (a *amberApp) handleBatchDelete(items []domain.ClipItem) {
	if len(items) == 0 {
		return
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		if it.ID > 0 {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	if err := a.store.Clips().SoftDelete(a.ctx, ids, a.clock()); err != nil {
		a.state.ShowToast(failureText(locales.AppBatchDeleteFailed, err))
		return
	}
	a.state.CloseQuickLook()
	a.reloadAllData()
	a.state.ShowToast(locales.AppBatchDeleted(len(ids)))
}

/**
 * handleMergePaste 将多选条目中的文本按换行合并后按当前粘贴策略直接粘贴或降级复制。
 */
func (a *amberApp) handleMergePaste(items []domain.ClipItem) {
	if len(items) == 0 {
		return
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		// 已锁定分组的旧副本不再输出。
		if it.IsEncrypted && (it.PinboardID == nil || !a.vaultSvc.IsUnlocked(*it.PinboardID)) {
			continue
		}
		text := strings.TrimSpace(it.ContentText)
		if text == "" {
			text = strings.TrimSpace(it.OCRText)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		a.state.ShowToast(locales.AppNothingToMerge())
		return
	}
	merged := strings.Join(parts, "\n")
	synthetic := domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       firstLineSummary(merged, "合并文本"),
		ContentText: merged,
		ContentHash: clip.ComputeContentHash(domain.ContentTypeText, merged, "", nil, nil),
	}
	res, err := a.paster.PasteItem(a.ctx, synthetic, clip.PasteOptions{
		ForcePlainText: true,
		BeforePaste:    a.hidePanelWindow,
	})
	if err != nil {
		a.state.ShowToast(failureText(locales.AppMergePasteFailed, err))
		return
	}
	a.state.ShowToast(locales.AppMerged(len(parts), res.Message))
	if res.DegradedToCopyOnly {
		a.state.ShowPermissionGuide(amberui.PermissionGuideAccessibility)
	}
}

/**
 * buildCollagePreview 读取多选图片并调用 capture.BuildCollageImage 生成实时拼图缩略预览位图。
 * 该回调已在拼图浮层 ui.Effect 派生的后台协程中执行，不阻塞 UI 主线程。
 */
func (a *amberApp) buildCollagePreview(items []domain.ClipItem, cfg domain.CollageSettings) (*ui.Bitmap, error) {
	if a.isPrivateItem(items...) {
		return nil, domain.ErrEncryptedItemImmutable
	}
	imgs := make([]*image.NRGBA, 0, len(items))
	for _, it := range items {
		p := strings.TrimSpace(it.MediaOriginalPath)
		if p == "" {
			p = strings.TrimSpace(it.MediaThumbPath)
		}
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		decoded, err := decodeImageToNRGBA(raw)
		if err != nil {
			continue
		}
		imgs = append(imgs, decoded)
	}
	if len(imgs) < capture.MinCollageImages {
		return nil, fmt.Errorf("%w: collage preview requires at least 2 images", domain.ErrInvalidArgument)
	}
	stitched, err := capture.BuildCollageImage(imgs, domain.CollageRequest{
		Settings: cfg.Normalize(),
	})
	if err != nil {
		return nil, err
	}
	pngBytes, err := capture.EncodeImage(stitched, domain.ImageFormatPNG)
	if err != nil {
		return nil, err
	}
	return ui.DecodeBitmapScaled(pngBytes, 420)
}

/**
 * handleStitchCollage 在后台执行多选图片一键拼图合成、持久化拼图偏好并自动入库与写入剪贴板；
 * 当 openEditor 为 true 时，合成完成后自动在二次标注浮窗中打开合成图。
 */
func (a *amberApp) handleStitchCollage(items []domain.ClipItem, req domain.CollageRequest, openEditor bool) {
	imgItems := filterImageItems(items)
	if len(imgItems) < capture.MinCollageImages {
		a.state.ShowToast(locales.AppCollageNeedsTwo())
		return
	}
	if a.blockPrivateItems(imgItems...) {
		return
	}

	req.Settings = req.Settings.Normalize()
	a.goBackground(func() {
		_, _ = a.settingsSvc.SetCollageSettings(a.ctx, req.Settings)
		res, savedItem, err := a.captureSvc.StitchCollage(a.ctx, imgItems, req)
		if err != nil {
			a.postToUI(func() {
				a.state.ShowToast(failureText(locales.AppCollageFailed, err))
			})
			return
		}

		a.postToUI(func() {
			a.state.CloseCollageModal()
			a.state.ClearMultiSelect()
			a.reloadAllData()
			if openEditor && savedItem != nil && len(res.ImagePNG) > 0 {
				if editErr := a.openImageEditor(*savedItem, res.ImagePNG, ""); editErr != nil {
					a.state.ShowToast(failureText(locales.AppCollageEditorFailed, editErr))
					return
				}
				a.state.ShowToast(locales.AppCollageEditing(res.SourceCount))
				return
			}
			a.state.ShowToast(locales.AppCollageCopied(res.SourceCount, pixelSize(res.Width, res.Height)))
		})
	})
}

/**
 * filterImageItems 从条目切片中筛选全部 ContentTypeImage 条目并保留原顺序。
 */
func filterImageItems(items []domain.ClipItem) []domain.ClipItem {
	out := make([]domain.ClipItem, 0, len(items))
	for _, it := range items {
		if it.ContentType == domain.ContentTypeImage {
			out = append(out, it)
		}
	}
	return out
}

/**
 * findClipItemIndex 按主键 ID 在条目切片中查找索引，未找到时返回 -1。
 */
func findClipItemIndex(items []domain.ClipItem, id int64) int {
	for i, it := range items {
		if it.ID == id {
			return i
		}
	}
	return -1
}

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
