/**
 * @file internal/app/editor.go
 * @description 截图/贴图二次标注编辑器，以及速览编辑、文本工坊写回和图片编辑的乐观并发控制。
 */
package app

import (
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

/**
 * triggerAnnotateClipItem 读取历史图片卡片的本地原图，在无边框毛玻璃浮窗中打开二次矢量标注画布。
 * 保存支持「覆盖原卡片」「另存为新记录」与一键「贴图」。
 * @param item 需要二次标注的历史图片条目。
 */
func (a *amberApp) triggerAnnotateClipItem(item domain.ClipItem) {
	if a.blockPrivateItems(item) {
		return
	}
	imgPath := strings.TrimSpace(item.MediaOriginalPath)
	if imgPath == "" {
		imgPath = strings.TrimSpace(item.MediaThumbPath)
	}
	if imgPath == "" {
		a.state.ShowToast(locales.AppAnnotateNoFile())
		return
	}
	raw, err := os.ReadFile(imgPath)
	if err != nil {
		a.state.ShowToast(failureText(locales.AppReadImageFailed, err))
		return
	}
	if err := a.openImageEditor(item, raw, ""); err != nil {
		a.state.ShowToast(failureText(locales.AppOpenEditorFailed, err))
	}
}

/**
 * openPinSecondaryEditor 响应桌面贴图悬浮微条「编辑」动作，加载贴图原图进入二次标注画布，
 * 保存后同步调用 pinMgr.UpdatePinImage 实时刷新原贴图窗口，并按用户选择覆盖原历史卡片或另存为新记录。
 * @param info 触发编辑的贴图窗口快照。
 * @param pngData 贴图当前持有的图像字节流。
 */
func (a *amberApp) openPinSecondaryEditor(info domain.PinWindowInfo, pngData []byte) {
	if a.blockedByMigration() {
		return
	}
	var originalItem domain.ClipItem
	if info.ClipItemID > 0 {
		if fetched, err := a.store.Clips().GetByID(a.ctx, info.ClipItemID); err == nil && fetched != nil {
			originalItem = *fetched
			if hash, ok := a.pinBase(info.PinID); ok {
				originalItem.ContentHash = hash
			}
		}
	}

	if originalItem.IsEncrypted {
		// 贴图创建后原条目移入了私密分组，编辑结果会以明文另存，因此不再开放编辑。
		a.showPanelWithToast(locales.AppPrivateItemBlocked())
		return
	}

	raw := pngData
	if len(raw) == 0 && strings.TrimSpace(originalItem.MediaOriginalPath) != "" {
		if diskBytes, err := os.ReadFile(originalItem.MediaOriginalPath); err == nil {
			raw = diskBytes
		}
	}
	if len(raw) == 0 {
		a.showPanelWithToast(locales.AppOnlyImagePinsEditable())
		return
	}
	if err := a.openImageEditor(originalItem, raw, info.PinID); err != nil {
		a.showPanelWithToast(failureText(locales.AppOpenPinEditorFailed, err))
	}
}

/**
 * openImageEditor 在无边框毛玻璃二级浮窗中打开历史图片或贴图的矢量二次标注画布（CaptureModeImageEditor）。
 * @param originalItem 关联的历史图片条目（非历史来源贴图可为零值）。
 * @param imgBytes 待标注图像的原始字节流。
 * @param pinID 关联的桌面贴图标识（非空时保存动作同步热更新该贴图窗口）。
 * @returns 解码或建窗失败时返回错误。
 */
func (a *amberApp) openImageEditor(originalItem domain.ClipItem, imgBytes []byte, pinID string) error {
	frame, err := decodeImageToNRGBA(imgBytes)
	if err != nil {
		return err
	}
	b := frame.Bounds()
	w, h := b.Dx(), b.Dy()
	disp := maccapture.DisplayInfo{
		DisplayID:     "image-editor",
		Label:         locales.AppEditorDisplay(),
		LogicalBounds: maccapture.ScreenRect{X: 0, Y: 0, Width: float64(w), Height: float64(h)},
		PixelWidth:    w,
		PixelHeight:   h,
		ScaleFactor:   1.0,
		IsPrimary:     true,
	}
	sess := capture.NewSession(disp, frame, nil, a.captureSvc)

	saveEdited := func(s *capture.Session, overwrite bool) {
		if s == nil {
			a.closeImageEditorWindow()
			return
		}
		// 画布打开期间原条目可能已移入私密分组，此时无论覆盖还是另存都会留下明文图片。
		if a.isPrivateItem(originalItem) {
			a.closeImageEditorWindow()
			a.showPanelWithToast(locales.AppPrivateItemBlocked())
			return
		}
		img, compErr := s.CompositeSelection(a.textRasterizer)
		if compErr != nil {
			a.showPanelWithToast(failureText(locales.AppComposeEditFailed, compErr))
			return
		}
		newPNG, encErr := capture.EncodeImage(img, domain.ImageFormatPNG)
		if encErr != nil {
			a.showPanelWithToast(failureText(locales.AppEncodeEditFailed, encErr))
			return
		}

		if pinID != "" {
			if updErr := a.pinMgr.UpdatePinImage(a.ctx, pinID, newPNG); updErr != nil {
				log.Printf("amberclipper: 同步刷新贴图 %s 图像失败: %v", pinID, updErr)
			}
		}

		// 若贴图不关联历史卡片且用户选择覆盖，自动转为另存为新历史记录以保留成果。
		effectiveOverwrite := overwrite && originalItem.ID > 0
		saved, effectiveOverwrite, conflict, saveErr := a.commitImageEdit(originalItem, img, effectiveOverwrite)
		if saveErr != nil {
			a.showPanelWithToast(failureText(locales.AppSaveEditFailed, saveErr))
			return
		}
		if pinID != "" && effectiveOverwrite {
			a.rememberPinBase(pinID, saved.ContentHash)
		}
		a.closeImageEditorWindow()

		a.postToUI(func() {
			a.reloadAllData()
			if conflict != "" {
				a.state.ShowToast(conflict)
				return
			}
			if effectiveOverwrite {
				if pinID != "" {
					a.state.ShowToast(locales.AppEditUpdatedPinAndItem())
				} else {
					a.state.ShowToast(locales.AppEditReplacedItem())
				}
			} else {
				if pinID != "" {
					a.state.ShowToast(locales.AppEditUpdatedPinNewItem())
				} else {
					a.state.ShowToast(locales.AppEditSavedAsNew())
				}
			}
		})
	}

	initBeautify := a.settingsSvc.BeautifySettings()
	sess.SetBeautifySettings(initBeautify)
	var editorState *amberui.CaptureOverlayState

	editorState = amberui.NewCaptureOverlayState(sess, a.secondaryTheme, amberui.CaptureModeImageEditor, guardedActions(a, amberui.CaptureOverlayActions{
		OnOverwriteOriginal: func(s *capture.Session) {
			saveEdited(s, true)
		},
		OnSaveAsNew: func(s *capture.Session) {
			saveEdited(s, false)
		},
		OnAutoRedact: func(s *capture.Session) {
			a.runAutoRedactAsync(s, editorState)
		},
		OnBeautifyChange: func(cfg domain.BeautifySettings) {
			a.handleOverlayBeautifyChange(sess, cfg)
		},
		OnPin: func(s *capture.Session) {
			if s == nil {
				a.closeImageEditorWindow()
				return
			}
			img, compErr := s.CompositeSelection(a.textRasterizer)
			if compErr != nil {
				a.showPanelWithToast(failureText(locales.AppComposePinFailed, compErr))
				return
			}
			newPNG, encErr := capture.EncodeImage(img, domain.ImageFormatPNG)
			if encErr != nil {
				a.showPanelWithToast(failureText(locales.AppEncodePinFailed, encErr))
				return
			}
			if pinID != "" {
				if updErr := a.pinMgr.UpdatePinImage(a.ctx, pinID, newPNG); updErr != nil {
					a.showPanelWithToast(failureText(locales.AppRefreshPinFailed, updErr))
					return
				}
			} else {
				title := originalItem.DisplayTitle()
				if title == "" {
					title = locales.AppPinTitle(pixelSize(w, h))
				}
				if _, pinErr := a.pinMgr.PinImage(a.ctx, newPNG, domain.PinWindowOptions{
					Title:            title,
					ShowAcrossSpaces: a.settingsSvc.Current().PinAcrossSpaces,
				}); pinErr != nil {
					a.showPanelWithToast(failureText(locales.AppCreatePinFailed, pinErr))
					return
				}
			}
			a.closeImageEditorWindow()
			a.postToUI(func() {
				a.state.ShowToast(locales.AppEditPinned())
			})
		},
		OnOCR: func(s *capture.Session) {
			if s == nil {
				a.closeImageEditorWindow()
				return
			}
			img, compErr := s.CompositeSelection(a.textRasterizer)
			if compErr != nil {
				a.showPanelWithToast(failureText(locales.AppComposeOCRImageFailed, compErr))
				return
			}
			newPNG, encErr := capture.EncodeImage(img, domain.ImageFormatPNG)
			if encErr != nil {
				a.showPanelWithToast(failureText(locales.AppEncodeOCRImageFailed, encErr))
				return
			}
			a.closeImageEditorWindow()
			a.runOCRAsync(originalItem, newPNG)
		},
		OnPickColor: func(_ *capture.Session, sample capture.MagnifierSample, _ bool) {
			a.commitOverlayPickColor(sample, false)
		},
		OnCancel: func(_ *capture.Session) {
			a.closeImageEditorWindow()
		},
	}))
	editorState.SetBeautifySettings(initBeautify)

	editorState.CanvasKeys = a.settingsSvc.Current().CanvasShortcuts

	a.closeImageEditorWindow()

	winW := clampInt(w+80, 720, 1120)
	winH := clampInt(h+140, 520, 780)
	opts := window.NewFloatingSheetOptions(
		locales.AppWindowAnnotate(),
		winW,
		winH,
		680,
		480,
		vibrancyForTheme(a.currentTheme().Dark),
		ui.View(amberui.CaptureOverlayView(editorState)),
	)
	win := a.createFloatingWindow(opts)
	cleanups := []func(){a.followWindowTitle(win, locales.AppWindowAnnotate)}
	if off := win.OnClose(func(_ bool) bool {
		a.mu.Lock()
		if a.editorWin == win {
			a.editorWin = nil
			a.editorState = nil
			a.editorWinCleanups = nil
		}
		a.mu.Unlock()
		return false
	}); off != nil {
		cleanups = append(cleanups, off)
	}

	a.mu.Lock()
	a.editorWin = win
	a.editorState = editorState
	a.editorWinCleanups = cleanups
	a.editorItemID = originalItem.ID
	a.mu.Unlock()

	win.Show()
	win.Focus()
	return nil
}

/**
 * closeImageEditorWindow 安全销毁当前打开的历史图片二次标注浮窗。
 */
func (a *amberApp) closeImageEditorWindow() {
	a.mu.Lock()
	win := a.editorWin
	st := a.editorState
	cleanups := a.editorWinCleanups
	a.editorWin = nil
	a.editorState = nil
	a.editorWinCleanups = nil
	a.mu.Unlock()

	if st != nil && st.Session != nil {
		st.Session.Close()
	}
	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
	if win != nil {
		win.Destroy()
	}
}

/** errSealedWhileEditing 表示图片在编辑或保存期间移入了私密分组，任何写入都会留下明文图片。文案直接展示给用户。 */
var errSealedWhileEditing = usertext.New("amberclipper: image was sealed while editing", locales.AppReasonSealed)

/** errBoardChanged 表示分组在编辑器打开期间已被其他设备修改。 */
var errBoardChanged = errors.New("amberclipper: pinboard changed while editing")

/**
 * loadLatestItem 读取条目当前内容，已删除或位于回收站时返回 nil。语义见 amberui.ItemLoader。
 */
func (a *amberApp) loadLatestItem(id int64) (*domain.ClipItem, bool) {
	row, err := a.store.Clips().GetByID(a.ctx, id)
	switch {
	case errors.Is(err, domain.ErrNotFound) || (err == nil && row.DeletedAt != nil):
		return nil, true
	case err != nil:
		if a.ctx.Err() == nil {
			log.Printf("amberclipper: 读取条目失败: %v", err)
		}
		return nil, false
	}
	return row, true
}

/**
 * applyEditedText 写入新正文并更新随之变化的统计与去重哈希。哈希停留在旧内容时，再次复制旧内容会被并入已经改过的条目，
 * 同步也会把两台设备上不同的内容当成同一条。图片与文件的哈希来自字节或路径，与文字无关，保持不变。
 */
func applyEditedText(item *domain.ClipItem, text string) {
	if item.ContentText == text {
		return
	}
	item.ContentText = text
	item.CharCount = utf8.RuneCountInString(text)
	switch item.ContentType {
	case domain.ContentTypeImage, domain.ContentTypeFile, domain.ContentTypeFolder:
	default:
		item.ByteSize = int64(len(text))
		item.ContentHash = clip.ComputeContentHash(item.ContentType, text, item.RichHTML, nil, nil)
	}
}

/**
 * saveEditAsNew 把基于旧版本的修改另存为新记录，敏感标记与销毁时间一并沿用，不会因此变成长期保存的明文。
 * 图片与文件条目只有文字被编辑，媒体仍属于原记录，因此另存为文本。
 */
func (a *amberApp) saveEditAsNew(base domain.ClipItem, title, text string) (domain.ClipItem, error) {
	now := a.clock()
	item := base
	item.ID, item.Title, item.IsPinned, item.DeletedAt = 0, title, false, nil
	item.CreatedAt, item.LastCopiedAt = now, now
	switch base.ContentType {
	case domain.ContentTypeImage, domain.ContentTypeFile, domain.ContentTypeFolder:
		item.ContentType = domain.ContentTypeText
		item.MediaOriginalPath, item.MediaThumbPath, item.OCRText = "", "", ""
		item.ImageWidth, item.ImageHeight = 0, 0
		item.ContentText, item.CharCount, item.ByteSize = "", 0, 0
		item.ContentHash = clip.ComputeContentHash(item.ContentType, "", "", nil, nil)
	}
	applyEditedText(&item, text)
	if item.PinboardID != nil {
		// 分组可能随同步一起被删除或改为私密。
		if board, err := a.store.Clips().GetPinboard(a.ctx, *item.PinboardID); err != nil || board.IsEncrypted {
			item.PinboardID = nil
		}
	}
	if err := a.store.Clips().Create(a.ctx, &item); err != nil {
		return domain.ClipItem{}, fmt.Errorf("amberclipper: 另存修改失败: %w", err)
	}
	return item, nil
}

/**
 * saveQuickLookEdit 保存速览中的编辑。须在界面线程调用。
 * @param base 编辑开始时的条目。
 */
func (a *amberApp) saveQuickLookEdit(base domain.ClipItem, title, text string) {
	if base.IsEncrypted {
		a.saveEncryptedEdit(base, title, text)
		return
	}
	// 界面已经先行更新，无论结果如何都以库里的内容重新加载。
	defer a.refreshItems()
	fail := func(reason string) {
		a.state.ResumeQuickLookEdit(base, title, text)
		a.state.ShowToast(reason)
	}
	updated, conflict, err := a.updateUnchangedItem(base.ID, func(current domain.ClipItem) bool {
		return amberui.SameClipContent(base, current) || (current.Title == title && current.ContentText == text)
	}, func(item *domain.ClipItem) {
		item.Title = title
		applyEditedText(item, text)
	})
	switch {
	case errors.Is(err, domain.ErrEncryptedItemImmutable):
		// 正文已经受私密分组保护，不能再以明文另存，也不继续展示。
		a.state.CloseQuickLook()
		a.state.ShowToast(locales.AppEditItemSealed())
		return
	case err != nil:
		log.Printf("amberclipper: 保存编辑失败: %v", err)
		fail(locales.AppEditSaveFailed())
		return
	case conflict == nil:
		a.state.ReplaceQuickLookItem(base.ID, *updated)
		return
	}
	saved, err := a.saveEditAsNew(base, title, text)
	if err != nil {
		log.Print(err)
		fail(locales.AppEditSaveFailed())
		return
	}
	a.state.ReplaceQuickLookItem(base.ID, saved)
	a.state.ShowToast(conflict())
}

/**
 * updateUnchangedItem 在条目仍是编辑时所见的版本时原子写入。
 * @returns 写入后的行；内容已变或条目已删除时不写入，conflict 给出另存为新记录后的说明；其余失败经 err 返回。
 */
func (a *amberApp) updateUnchangedItem(
	id int64, match func(current domain.ClipItem) bool, edit func(item *domain.ClipItem),
) (updated *domain.ClipItem, conflict func() string, err error) {
	updated, err = a.store.Clips().UpdateIfMatch(a.ctx, id, match, edit)
	switch {
	case errors.Is(err, domain.ErrItemChanged):
		return nil, locales.AppKeptBoth, nil
	case errors.Is(err, domain.ErrNotFound):
		return nil, locales.AppKeptDeleted, nil
	}
	return updated, nil, err
}

/**
 * handleWorkshopWriteBack 将文本工坊加工后的正文写回原剪贴板历史卡片（同步刷新 SQLite 与 FTS5 索引）。
 * 打开工坊之后原卡片的正文有了变化或已被删除时，另存为新记录，随后的写回针对新记录。
 */
func (a *amberApp) handleWorkshopWriteBack(itemID int64, newText string) {
	if itemID <= 0 {
		a.state.ShowToast(locales.AppWriteBackNoItem())
		return
	}
	a.mu.Lock()
	workshop := a.workshopState
	a.mu.Unlock()
	fail := func(reason string) {
		if workshop != nil {
			workshop.FailWriteBack(reason)
		}
		a.state.ShowToast(reason)
	}
	base := a.workshopBase
	if base.ID != itemID {
		latest, ok := a.loadLatestItem(itemID)
		switch {
		case !ok:
			fail(locales.AppWriteBackFailed())
			return
		case latest == nil:
			fail(locales.AppWriteBackItemGone())
			return
		}
		base = *latest
	}
	updated, conflict, err := a.updateUnchangedItem(itemID, func(current domain.ClipItem) bool {
		return current.ContentText == base.ContentText && current.RichHTML == base.RichHTML && current.ContentHash == base.ContentHash
	}, func(item *domain.ClipItem) { applyEditedText(item, newText) })
	switch {
	case errors.Is(err, domain.ErrEncryptedItemImmutable):
		fail(locales.AppPrivateItemBlocked())
		return
	case err != nil:
		log.Printf("amberclipper: 文本工坊写回失败: %v", err)
		fail(locales.AppWriteBackFailed())
		return
	case conflict != nil:
		saved, err := a.saveEditAsNew(base, base.Title, newText)
		if err != nil {
			log.Print(err)
			fail(locales.AppWriteBackFailed())
			return
		}
		a.workshopBase = saved
		if workshop != nil {
			workshop.WroteBackAsNew(saved.ID, conflict())
		}
		a.postToUI(func() {
			a.reloadAllData()
			a.state.ShowToast(conflict())
		})
		return
	}
	a.workshopBase = *updated
	a.postToUI(func() {
		a.reloadAllData()
		a.state.RefreshQuickLook(a.loadLatestItem)
		a.state.ShowToast(locales.AppWroteBack())
	})
}

/**
 * commitImageEdit 把图片编辑结果覆盖到原条目，或另存为新记录。可在任意线程调用。
 * 入口处的私密检查与这里之间隔着解码与合成，大图可能需要几秒，因此落库前再核对一次，另存也不例外。
 * @param base 打开编辑时的条目，不关联历史的贴图为零值。
 * @returns 写入的条目、是否覆盖了原条目，以及因原图已变而改为另存时给用户的说明。
 */
func (a *amberApp) commitImageEdit(base domain.ClipItem, img image.Image, overwrite bool) (saved domain.ClipItem, replaced bool, conflict string, err error) {
	if a.isPrivateItem(base) {
		return saved, false, "", errSealedWhileEditing
	}
	if overwrite {
		// 图片由内容哈希标识，媒体路径会随资料库移动而变化，不参与比较。
		saved, err = a.captureSvc.CommitEditedClipItem(a.ctx, base, img, true)
		switch {
		case err == nil:
			return saved, true, "", nil
		case errors.Is(err, domain.ErrNotFound):
			conflict = locales.AppImageDeletedSavedNew()
		case errors.Is(err, domain.ErrItemChanged):
			conflict = locales.AppImageChangedSavedNew()
		case errors.Is(err, domain.ErrEncryptedItemImmutable):
			// 加密同样会改变内容，不能当作换了图片而另存一份明文。
			return saved, false, "", errSealedWhileEditing
		default:
			return saved, false, "", err
		}
	}
	saved, err = a.captureSvc.CommitEditedClipItem(a.ctx, base, img, false)
	return saved, false, conflict, err
}

/**
 * rememberPinBase 记录贴图所展示的图片版本。贴图只持有字节，二次编辑时要据此判断原条目是否已经换过图片。
 */
func (a *amberApp) rememberPinBase(pinID, contentHash string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pinBases == nil {
		a.pinBases = map[string]string{}
	}
	a.pinBases[pinID] = contentHash
}

func (a *amberApp) pinBase(pinID string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	hash, ok := a.pinBases[pinID]
	return hash, ok
}

/**
 * samePinboardSettings 判断分组中可在编辑器里修改的部分是否一致。
 */
func samePinboardSettings(x, y domain.Pinboard) bool {
	return x.Name == y.Name && x.ColorToken == y.ColorToken && x.SmartRuleJSON == y.SmartRuleJSON &&
		x.AutoApplyEnabled == y.AutoApplyEnabled && x.IsEncrypted == y.IsEncrypted
}
