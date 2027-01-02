/**
 * @file app_batch4_edit.go
 * @description 「先读后写」动作的乐观并发：速览编辑、文本工坊写回、图片标注与看图窗变换在打开时记下基线，
 * 保存前与库里的当前内容核对。同步在这期间换掉或删除了内容时，把用户的结果另存为新记录，双方都不会丢失。
 *
 * 核对与写入由仓储的 UpdateIfMatch 在同一事务内完成，同步无法插在两者之间。
 * 写入一律以库里的当前行为底稿，只改动本次编辑的字段，置顶、分组与识别文本等同期变化因此得以保留。
 */
package main

import (
	"errors"
	"fmt"
	"image"
	"log"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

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
