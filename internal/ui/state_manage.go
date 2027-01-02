/**
 * @file internal/ui/state_manage.go
 * @description 主面板的管理类状态：分组排序与改色、卡片多选、批量操作、内联重命名、单条专属快捷键与保留上限。
 * 分组的新建、编辑与删除统一走 PinboardEditor，二次确认统一走 ConfirmDialog。
 * 全部写信号方法只允许在事件处理器或 UI 线程投递的回调中调用。
 */
package ui

import (
	"slices"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

// ---------- 分组管理 ----------

/**
 * OpenPinboardManager 打开分组管理浮层。
 */
func (st *PanelState) OpenPinboardManager() { st.PinboardManagerOpen.Set(true) }

/**
 * ClosePinboardManager 关闭分组管理浮层。
 */
func (st *PanelState) ClosePinboardManager() { st.PinboardManagerOpen.Set(false) }

/**
 * CreatePinboardForItems 打开分组编辑器新建分组，建成后由上层通过 TakePendingAssign 取回记录并归入新分组。
 */
func (st *PanelState) CreatePinboardForItems(items []domain.ClipItem) {
	st.RequestNewPinboard()
	st.pendingAssign = slices.Clone(items)
}

/**
 * TakePendingAssign 取走等待归入新分组的记录。编辑器取消或改为编辑其他分组时已经清空，不会误归。
 */
func (st *PanelState) TakePendingAssign() []domain.ClipItem {
	items := st.pendingAssign
	st.pendingAssign = nil
	return items
}

/**
 * RequestDeletePinboard 弹出删除分组的二选一确认，与编辑器内的删除共用同一流程。
 */
func (st *PanelState) RequestDeletePinboard(id int64) {
	if board, ok := findPinboard(st.Pinboards.Peek(), id); ok && !board.IsSystem {
		st.PinboardEditor.confirmDelete(board.ID, board.DisplayName(), board.IsEncrypted)
	}
}

/**
 * SetPinboardColor 修改分组标识色。
 */
func (st *PanelState) SetPinboardColor(id int64, token string) {
	board, ok := findPinboard(st.Pinboards.Peek(), id)
	if !ok || board.ColorToken == token || st.Actions.OnSetPinboardColor == nil {
		return
	}
	if err := st.Actions.OnSetPinboardColor(id, token); err != nil {
		st.ShowToast(locales.ManageColorFailed(usertext.Reason(err)))
	}
}

/**
 * MovePinboard 将分组移动到 target 下标位置（不含“全部历史”），越界时钳制。
 */
func (st *PanelState) MovePinboard(id int64, target int) {
	boards := slices.Clone(st.Pinboards.Peek())
	from := slices.IndexFunc(boards, func(b domain.Pinboard) bool { return b.ID == id })
	if from < 0 {
		return
	}
	target = max(0, min(target, len(boards)-1))
	if target == from || st.Actions.OnReorderPinboards == nil {
		return
	}
	moved := boards[from]
	boards = slices.Insert(slices.Delete(boards, from, from+1), target, moved)
	ids := make([]int64, len(boards))
	for i, b := range boards {
		ids[i] = b.ID
	}
	if err := st.Actions.OnReorderPinboards(ids); err != nil {
		st.ShowToast(locales.ManageReorderFailed(usertext.Reason(err)))
	}
}

/**
 * pinboardIndex 返回分组当前排序下标。
 */
func (st *PanelState) pinboardIndex(id int64) int {
	return slices.IndexFunc(st.Pinboards.Peek(), func(b domain.Pinboard) bool { return b.ID == id })
}

// ---------- 多选与批量操作 ----------

/**
 * HandleCardSelect 处理卡片点击：⌘ 切换多选，⇧ 从当前聚焦卡片连选，普通点击只聚焦并清空多选。
 * ⌘ 首次点击会把原聚焦卡片一并纳入，与访达的多选习惯一致。
 * @param index 被点击卡片在当前列表中的 0 起始索引。
 * @param cmdHeld 是否按住 Command 键。
 * @param shiftHeld 是否按住 Shift 键。
 */
func (st *PanelState) HandleCardSelect(index int, cmdHeld, shiftHeld bool) {
	items := st.Items.Peek()
	if index < 0 || index >= len(items) {
		return
	}
	id := items[index].ID
	focus := st.SelectedIndex.Peek()
	switch {
	case cmdHeld:
		next := slices.Clone(st.MultiSelected.Peek())
		if len(next) == 0 && focus != index && focus >= 0 && focus < len(items) {
			next = append(next, items[focus].ID)
		}
		if at := slices.Index(next, id); at >= 0 {
			next = slices.Delete(next, at, at+1)
		} else {
			next = append(next, id)
		}
		if len(next) < 2 {
			// 只剩一条时退回普通单选，避免批量操作与聚焦卡片指向不同记录。
			if len(next) == 1 {
				if at := slices.IndexFunc(items, func(it domain.ClipItem) bool { return it.ID == next[0] }); at >= 0 {
					index = at
				}
			}
			next = []int64{}
		}
		st.MultiSelected.Set(next)
		st.SelectedIndex.Set(index)
	case shiftHeld:
		// 连选期间焦点即锚点，保持不动，再次 ⇧ 点击可重新框定范围。
		anchor := max(0, min(focus, len(items)-1))
		lo, hi := min(anchor, index), max(anchor, index)
		next := itemIDs(items[lo : hi+1])
		if len(next) < 2 {
			next = []int64{}
		}
		st.MultiSelected.Set(next)
	default:
		st.ClearMultiSelect()
		st.SelectedIndex.Set(index)
	}
}

/**
 * ClearMultiSelect 清空多选集合并关闭依赖它的拼图浮层。
 */
func (st *PanelState) ClearMultiSelect() {
	if len(st.MultiSelected.Peek()) > 0 {
		st.MultiSelected.Set([]int64{})
	}
	st.CollageOpen.Set(false)
	st.CollagePreview.Set(nil)
}

/**
 * IsItemMultiSelectedReactive 响应式判断记录是否处于多选集合。
 */
func (st *PanelState) IsItemMultiSelectedReactive(id int64) bool {
	return slices.Contains(st.MultiSelected.Get(), id)
}

/**
 * MultiSelectCountReactive 响应式返回仍在当前列表中的已选条数。
 */
func (st *PanelState) MultiSelectCountReactive() int {
	return len(pickItems(st.Items.Get(), st.MultiSelected.Get()))
}

/**
 * SelectedItems 按选择顺序返回多选记录，未多选时为空。供事件处理器使用。
 */
func (st *PanelState) SelectedItems() []domain.ClipItem {
	return pickItems(st.Items.Peek(), st.MultiSelected.Peek())
}

/**
 * actionItems 返回键盘动作的作用范围：多选时为整个选区，否则为当前聚焦记录。
 */
func (st *PanelState) actionItems() []domain.ClipItem {
	if items := st.SelectedItems(); len(items) > 0 {
		return items
	}
	if item, ok := st.SelectedItem(); ok {
		return []domain.ClipItem{item}
	}
	return nil
}

/**
 * itemsForAction 返回对某张卡片操作时实际涉及的条目：卡片属于多选集合时为整个选区，否则仅为它自己。
 */
func (st *PanelState) itemsForAction(item domain.ClipItem) []domain.ClipItem {
	if slices.Contains(st.MultiSelected.Peek(), item.ID) {
		return st.SelectedItems()
	}
	return []domain.ClipItem{item}
}

/**
 * SelectedImageItems 按选择顺序返回已多选的图片，拼图按这个顺序排列。
 */
func (st *PanelState) SelectedImageItems() []domain.ClipItem { return imagesOf(st.SelectedItems()) }

/**
 * SelectedImageItemsReactive 为 SelectedImageItems 的响应式版本。
 */
func (st *PanelState) SelectedImageItemsReactive() []domain.ClipItem {
	return imagesOf(pickItems(st.Items.Get(), st.MultiSelected.Get()))
}

/**
 * SelectedImageCountReactive 响应式返回已多选的图片数量。
 */
func (st *PanelState) SelectedImageCountReactive() int { return len(st.SelectedImageItemsReactive()) }

func imagesOf(items []domain.ClipItem) []domain.ClipItem {
	return slices.DeleteFunc(items, func(it domain.ClipItem) bool { return it.ContentType != domain.ContentTypeImage })
}

/** pickItems 按 ids 的顺序挑出条目，返回新切片。 */
func pickItems(items []domain.ClipItem, ids []int64) []domain.ClipItem {
	out := make([]domain.ClipItem, 0, len(ids))
	for _, id := range ids {
		if i := slices.IndexFunc(items, func(it domain.ClipItem) bool { return it.ID == id }); i >= 0 {
			out = append(out, items[i])
		}
	}
	return out
}

func itemIDs(items []domain.ClipItem) []int64 {
	out := make([]int64, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

/**
 * MergePasteSelected 按选择顺序合并粘贴多选记录。敏感凭证不参与，避免与普通文本拼接后绕过销毁策略。
 */
func (st *PanelState) MergePasteSelected() {
	items := st.SelectedItems()
	if slices.ContainsFunc(items, func(it domain.ClipItem) bool { return it.IsSecret || it.ContentType == domain.ContentTypeSecret }) {
		st.ShowToast(locales.ManageMergeNoSecrets())
		return
	}
	if st.Actions.OnMergePaste != nil {
		st.Actions.OnMergePaste(items)
	} else {
		st.ShowToast(locales.ToolsBatchMergePasted(len(items)))
	}
	st.ClearMultiSelect()
}

/**
 * RequestDelete 把记录移入回收站。单条即时生效；多条先确认，避免误触后逐条找回。
 */
func (st *PanelState) RequestDelete(items []domain.ClipItem) {
	if len(items) == 0 {
		return
	}
	if len(items) == 1 {
		if st.Actions.OnDelete != nil {
			st.Actions.OnDelete(items[0])
		}
		st.ClearMultiSelect()
		return
	}
	count, protected := len(items), 0
	for _, it := range items {
		if it.IsPinned || it.PinboardID != nil {
			protected++
		}
	}
	st.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
		msg := locales.ManageDeleteMessage(count)
		if protected > 0 {
			msg += locales.ManageDeleteProtected(protected)
		}
		return ConfirmDialogSpec{
			Title:         locales.ManageDeleteTitle(),
			Message:       msg,
			ConfirmLabel:  locales.ManageDeleteConfirm(count),
			ConfirmDanger: true,
			OnConfirm: func() {
				if st.Actions.OnBatchDelete != nil {
					st.Actions.OnBatchDelete(items)
				} else {
					st.ShowToast(locales.ToolsBatchTrashed(count))
				}
				st.ClearMultiSelect()
			},
		}
	})
}

// ---------- 内联重命名 ----------

/**
 * BeginRename 进入卡片标题内联重命名。标题不可见时（安全模糊或私密条目已锁定）禁止编辑。
 */
func (st *PanelState) BeginRename(item domain.ClipItem) {
	if st.ItemLocked(item) {
		st.ShowToast(locales.PanelLockedUnlockFirst())
		return
	}
	if st.SafeBlurEnabled.Peek() {
		st.ShowToast(locales.ManageRenameBlurred())
		return
	}
	st.ClearMultiSelect()
	st.RenameDraft.Set(displayItemTitle(item))
	st.RenamingID.Set(item.ID)
}

/**
 * CancelRename 放弃重命名，草稿可能含私密标题，一并清空。
 */
func (st *PanelState) CancelRename() {
	st.RenamingID.Set(0)
	st.RenameDraft.Set("")
}

/**
 * CommitRename 提交重命名；空标题或未修改时保持原值。
 */
func (st *PanelState) CommitRename() {
	id := st.RenamingID.Peek()
	if id == 0 {
		return
	}
	title := strings.Join(strings.Fields(st.RenameDraft.Peek()), " ")
	st.CancelRename()
	items := slices.Clone(st.Items.Peek())
	i := slices.IndexFunc(items, func(it domain.ClipItem) bool { return it.ID == id })
	if i < 0 || title == "" || title == displayItemTitle(items[i]) {
		return
	}
	if st.Actions.OnRename != nil {
		if err := st.Actions.OnRename(items[i], title); err != nil {
			st.ShowToast(locales.ManageRenameFailed(usertext.Reason(err)))
			return
		}
	}
	items[i].Title = title
	st.Items.Set(items)
	st.ShowToast(locales.ManageRenamed())
}

// ---------- 单条专属快捷键 ----------

var (
	errShortcutSecret  = usertext.New("ui: secrets cannot be bound to a shortcut", locales.ManageShortcutSecret)
	errShortcutPrivate = usertext.New("ui: private items cannot be bound to a shortcut", locales.ManageShortcutPrivate)
	errShortcutLimit   = usertext.New("ui: too many bound items", func() string { return locales.ManageShortcutLimit(domain.MaxItemShortcuts) })
)

/** canBindShortcut 判断记录能否绑定专属快捷键：凭证会自动销毁，私密条目锁定后无法粘贴，两者都不允许。 */
func canBindShortcut(item domain.ClipItem) error {
	switch {
	case item.IsSecret || item.ContentType == domain.ContentTypeSecret:
		return errShortcutSecret
	case item.IsEncrypted:
		return errShortcutPrivate
	}
	return nil
}

/**
 * AssignItemShortcut 为记录绑定专属全局快捷键，失败原因以 usertext.Reason 展示。
 */
func (st *PanelState) AssignItemShortcut(item domain.ClipItem, combo string) error {
	if err := canBindShortcut(item); err != nil {
		return err
	}
	cfg := st.Settings.Peek()
	if err := settings.ValidateShortcutCandidate(cfg, settings.ShortcutOwner{ClipID: item.ID}, combo); err != nil {
		return err
	}
	if cfg.ItemShortcutFor(item.ID) == "" && len(cfg.ItemShortcuts) >= domain.MaxItemShortcuts {
		return errShortcutLimit
	}
	if err := st.TryUpdateSettings(func(c *domain.AppSettings) {
		settings.AssignItemShortcut(c, item.ID, combo)
	}); err != nil {
		return err
	}
	msg := locales.ManageShortcutBound(settings.NormalizeShortcut(combo))
	if !item.IsPinned && item.PinboardID == nil {
		msg += theme.MetaSeparator + locales.ManageShortcutPinHint()
	}
	st.ShowToast(msg)
	return nil
}

/**
 * UnassignItemShortcut 解除记录的专属快捷键。
 */
func (st *PanelState) UnassignItemShortcut(clipID int64) {
	if err := st.TryUpdateSettings(func(c *domain.AppSettings) {
		settings.RetainItemShortcuts(c, func(id int64) bool { return id != clipID })
	}); err != nil {
		st.ShowToast(locales.ManageShortcutUnbindFailed(usertext.Reason(err)))
		return
	}
	st.ShowToast(locales.ManageShortcutUnbound())
}

// ---------- 历史保留上限 ----------

/**
 * ChangeRetention 修改保留上限；缩短会立即清理超限记录，因此先确认，放宽则直接生效。
 */
func (st *PanelState) ChangeRetention(count domain.RetentionCount, days domain.RetentionDays) {
	cur := st.Settings.Peek()
	apply := func() {
		st.UpdateSettings(func(c *domain.AppSettings) {
			c.RetentionCount = count
			c.RetentionDays = days
		})
	}
	// 0 或负值表示无限制，任何有限值都比它更短。
	shorter := func(next, prev int) bool { return next > 0 && (prev <= 0 || next < prev) }
	fewer, sooner := shorter(int(count), int(cur.RetentionCount)), shorter(int(days), int(cur.RetentionDays))
	if !fewer && !sooner {
		apply()
		return
	}
	st.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
		spec := ConfirmDialogSpec{
			Title:         locales.PanelRetentionTitle(),
			Message:       locales.PanelRetentionMessage(int(days)),
			ConfirmLabel:  locales.PanelRetentionConfirm(),
			ConfirmDanger: true,
			OnConfirm: func() {
				apply()
				if fewer {
					st.ShowToast(locales.PanelRetentionCountDone(int(count)))
				} else {
					st.ShowToast(locales.PanelRetentionDone(int(days)))
				}
			},
		}
		if fewer {
			spec.Title, spec.Message = locales.PanelRetentionCountTitle(), locales.PanelRetentionCountMessage(int(count))
		}
		return spec
	})
}
