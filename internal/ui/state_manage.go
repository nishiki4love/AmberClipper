/**
 * @file internal/ui/state_manage.go
 * @description 主面板的管理类状态：不可撤销确认、分组增删改排、卡片多选、内联重命名与单条专属快捷键。
 * 全部写信号方法只允许在事件处理器或 UI 线程投递的回调中调用。
 */
package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/** maxPinboardNameRunes 限制分组名长度，保证胶囊条单行可读。 */
const maxPinboardNameRunes = 12

/**
 * ConfirmAction 描述确认弹窗中的一个可选操作；Desc 非空时以两行形式说明后果。
 */
type ConfirmAction struct {
	Label  string
	Desc   string
	Danger bool
	Run    func()
}

/**
 * ConfirmRequest 描述一次二次确认请求。弹窗始终额外提供“取消”并默认聚焦在取消上。
 */
type ConfirmRequest struct {
	Title   string
	Message string
	Actions []ConfirmAction
}

/**
 * RequestConfirm 打开二次确认弹窗。
 */
func (st *PanelState) RequestConfirm(req ConfirmRequest) {
	st.Confirm.Set(&req)
	st.ConfirmOpen.Set(true)
}

/**
 * CloseConfirm 取消并关闭二次确认弹窗。
 */
func (st *PanelState) CloseConfirm() { st.ConfirmOpen.Set(false) }

/**
 * runConfirm 先关闭弹窗再执行操作，保证操作产生的提示不被弹窗遮挡。
 */
func (st *PanelState) runConfirm(a ConfirmAction) {
	st.CloseConfirm()
	if a.Run != nil {
		a.Run()
	}
}

// ---------- 分组管理 ----------

/**
 * pinboardByID 返回指定分组快照（Peek，供处理器使用）。
 */
func (st *PanelState) pinboardByID(id int64) (domain.Pinboard, bool) {
	for _, b := range st.Pinboards.Peek() {
		if b.ID == id {
			return b, true
		}
	}
	return domain.Pinboard{}, false
}

/**
 * validatePinboardName 校验分组名；重名会让自动归类与菜单无法区分分组，因此直接拒绝。
 */
func (st *PanelState) validatePinboardName(raw string, selfID int64) (string, error) {
	name := strings.Join(strings.Fields(raw), " ")
	if name == "" {
		return "", fmt.Errorf("分组名称不能为空")
	}
	if len([]rune(name)) > maxPinboardNameRunes {
		return "", fmt.Errorf("分组名称最多 %d 个字", maxPinboardNameRunes)
	}
	if name == allHistoryLabel {
		return "", fmt.Errorf("“%s”是固定入口，请换一个名称", allHistoryLabel)
	}
	for _, b := range st.Pinboards.Peek() {
		if b.ID != selfID && strings.EqualFold(b.Name, name) {
			return "", fmt.Errorf("已存在同名分组“%s”", b.Name)
		}
	}
	return name, nil
}

/**
 * OpenPinboardManager 打开分组管理浮层；renameID 大于 0 时直接进入该分组的重命名态。
 */
func (st *PanelState) OpenPinboardManager(renameID int64) {
	st.PinboardDraft.Set("")
	st.PinboardError.Set("")
	st.PinboardDraftColor.Set(theme.PinboardSwatches()[0].Token)
	st.EditingPinboardID.Set(0)
	st.pendingAssign = nil
	st.PinboardManagerOpen.Set(true)
	if renameID > 0 {
		st.BeginRenamePinboard(renameID)
	}
}

/**
 * ClosePinboardManager 关闭分组管理浮层并丢弃未提交草稿。
 */
func (st *PanelState) ClosePinboardManager() {
	st.EditingPinboardID.Set(0)
	st.PinboardError.Set("")
	st.pendingAssign = nil
	st.PinboardManagerOpen.Set(false)
}

/**
 * CreatePinboardForItems 打开管理浮层新建分组，创建成功后把 ids 直接归入新分组。
 */
func (st *PanelState) CreatePinboardForItems(ids []int64) {
	st.OpenPinboardManager(0)
	// 弹窗内容在本次事件处理结束后才构建，此处赋值可被标题说明读取到。
	st.pendingAssign = slices.Clone(ids)
}

/**
 * SubmitNewPinboard 校验草稿并创建分组。
 */
func (st *PanelState) SubmitNewPinboard() {
	name, err := st.validatePinboardName(st.PinboardDraft.Peek(), 0)
	if err != nil {
		st.PinboardError.Set(err.Error())
		return
	}
	if st.Actions.OnCreatePinboard == nil {
		return
	}
	board, err := st.Actions.OnCreatePinboard(name, st.PinboardDraftColor.Peek())
	if err != nil {
		st.PinboardError.Set("新建分组失败：" + err.Error())
		return
	}
	st.PinboardDraft.Set("")
	st.PinboardError.Set("")
	if ids := st.pendingAssign; len(ids) > 0 {
		st.pendingAssign = nil
		st.AssignItems(ids, board.ID)
		st.ClosePinboardManager()
		return
	}
	st.ShowToast("已新建分组“" + board.Name + "”")
}

/**
 * BeginRenamePinboard 进入分组内联重命名。预置分组靠名称匹配自动归类规则，不允许改名。
 */
func (st *PanelState) BeginRenamePinboard(id int64) {
	b, ok := st.pinboardByID(id)
	if !ok || b.IsSystem {
		return
	}
	st.PinboardEditDraft.Set(b.Name)
	st.PinboardError.Set("")
	st.EditingPinboardID.Set(id)
}

/**
 * CommitRenamePinboard 提交分组重命名；名称未变时直接退出编辑态。
 */
func (st *PanelState) CommitRenamePinboard() {
	id := st.EditingPinboardID.Peek()
	b, ok := st.pinboardByID(id)
	if !ok {
		st.EditingPinboardID.Set(0)
		return
	}
	name, err := st.validatePinboardName(st.PinboardEditDraft.Peek(), id)
	if err != nil {
		st.PinboardError.Set(err.Error())
		return
	}
	st.EditingPinboardID.Set(0)
	st.PinboardError.Set("")
	if name != b.Name {
		b.Name = name
		st.updatePinboard(b)
	}
}

/**
 * SetPinboardColor 修改分组标识色。
 */
func (st *PanelState) SetPinboardColor(id int64, token string) {
	if b, ok := st.pinboardByID(id); ok && b.ColorToken != token {
		b.ColorToken = token
		st.updatePinboard(b)
	}
}

func (st *PanelState) updatePinboard(b domain.Pinboard) {
	if st.Actions.OnUpdatePinboard == nil {
		return
	}
	if err := st.Actions.OnUpdatePinboard(b); err != nil {
		st.ShowToast("更新分组失败：" + err.Error())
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
		st.ShowToast("调整分组顺序失败：" + err.Error())
	}
}

/**
 * pinboardIndex 返回分组当前排序下标。
 */
func (st *PanelState) pinboardIndex(id int64) int {
	return slices.IndexFunc(st.Pinboards.Peek(), func(b domain.Pinboard) bool { return b.ID == id })
}

/**
 * RequestDeletePinboard 弹出删除分组的二选一确认：仅删分组，或连同组内记录一起删除。
 */
func (st *PanelState) RequestDeletePinboard(id int64) {
	b, ok := st.pinboardByID(id)
	if !ok || b.IsSystem {
		return
	}
	count := 0
	if st.Actions.OnCountPinboardItems != nil {
		count = st.Actions.OnCountPinboardItems(id)
	}
	run := func(deleteItems bool) func() {
		return func() {
			if st.Actions.OnDeletePinboard == nil {
				return
			}
			if err := st.Actions.OnDeletePinboard(b, deleteItems); err != nil {
				st.ShowToast("删除分组失败：" + err.Error())
				return
			}
			if st.ActivePinboardID.Peek() == b.ID {
				st.SelectPinboard(0)
			}
			st.ShowToast("已删除分组“" + b.Name + "”")
		}
	}
	req := ConfirmRequest{Title: "删除分组“" + b.Name + "”"}
	if count == 0 {
		req.Message = "该分组内没有记录，删除后无法恢复分组本身。"
		req.Actions = []ConfirmAction{{Label: "删除分组", Danger: true, Run: run(false)}}
	} else {
		req.Message = fmt.Sprintf("组内有 %d 条记录，请选择如何处理。", count)
		req.Actions = []ConfirmAction{
			{Label: "仅删除分组", Desc: "记录保留在全部历史中，之后按保留上限清理", Run: run(false)},
			{Label: "连同记录一起删除", Desc: fmt.Sprintf("%d 条记录一并删除，应用内无法恢复", count), Danger: true, Run: run(true)},
		}
	}
	st.RequestConfirm(req)
}

/**
 * AssignItems 将记录归入分组；boardID 为 0 表示移出分组。
 */
func (st *PanelState) AssignItems(ids []int64, boardID int64) {
	if len(ids) == 0 || st.Actions.OnAssignPinboard == nil {
		return
	}
	if err := st.Actions.OnAssignPinboard(ids, boardID); err != nil {
		st.ShowToast("归类失败：" + err.Error())
		return
	}
	st.ClearMultiSelection()
	suffix := ""
	if len(ids) > 1 {
		suffix = fmt.Sprintf("%s%d 条", theme.MetaSeparator, len(ids))
	}
	if b, ok := st.pinboardByID(boardID); ok {
		st.ShowToast("已归入“" + b.Name + "”" + suffix)
	} else {
		st.ShowToast("已移出分组" + suffix)
	}
}

// ---------- 多选 ----------

/**
 * IsMultiSelectedReactive 响应式判断记录是否处于多选集合。
 */
func (st *PanelState) IsMultiSelectedReactive(id int64) bool {
	return slices.Contains(st.MultiSelected.Get(), id)
}

/**
 * ClearMultiSelection 清空多选集合。
 */
func (st *PanelState) ClearMultiSelection() {
	if len(st.MultiSelected.Peek()) > 0 {
		st.MultiSelected.Set([]int64{})
	}
}

/**
 * ClickCard 处理卡片点击：⌘ 切换多选，⇧ 从当前聚焦卡片连选，普通点击只聚焦并清空多选。
 * ⌘ 首次点击会把原聚焦卡片一并纳入，与访达的多选习惯一致。
 */
func (st *PanelState) ClickCard(index int, mods ui.Modifiers) {
	items := st.Items.Peek()
	if index < 0 || index >= len(items) {
		return
	}
	id := items[index].ID
	focus := st.SelectedIndex.Peek()
	switch {
	case mods&ui.Cmd != 0:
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
	case mods&ui.Shift != 0:
		// 连选期间保持锚点不动，再次 ⇧ 点击可重新框定范围。
		anchor := max(0, min(focus, len(items)-1))
		lo, hi := min(anchor, index), max(anchor, index)
		next := make([]int64, 0, hi-lo+1)
		for i := lo; i <= hi; i++ {
			next = append(next, items[i].ID)
		}
		if len(next) < 2 {
			next = []int64{}
		}
		st.MultiSelected.Set(next)
	default:
		st.ClearMultiSelection()
		st.SelectedIndex.Set(index)
	}
}

/**
 * SelectedItems 按选择顺序返回多选记录；未多选时返回当前聚焦记录。
 */
func (st *PanelState) SelectedItems() []domain.ClipItem {
	ids := st.MultiSelected.Peek()
	if len(ids) == 0 {
		if item, ok := st.SelectedItem(); ok {
			return []domain.ClipItem{item}
		}
		return nil
	}
	return pickItems(st.Items.Peek(), ids)
}

/**
 * targetItems 返回菜单或拖放针对 item 的实际作用范围：item 位于多选集合中时作用于整组。
 */
func (st *PanelState) targetItems(item domain.ClipItem) []domain.ClipItem {
	if ids := st.MultiSelected.Peek(); len(ids) > 1 && slices.Contains(ids, item.ID) {
		return pickItems(st.Items.Peek(), ids)
	}
	return []domain.ClipItem{item}
}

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
 * isMergeableText 判断记录能否参与合并粘贴。敏感凭证不参与，避免与普通文本拼接后绕过销毁策略。
 */
func isMergeableText(item domain.ClipItem) bool {
	switch item.ContentType {
	case domain.ContentTypeText, domain.ContentTypeCode, domain.ContentTypeLink, domain.ContentTypeColor:
		return !item.IsSecret
	default:
		return false
	}
}

func canMerge(items []domain.ClipItem) bool {
	return len(items) > 1 && !slices.ContainsFunc(items, func(it domain.ClipItem) bool { return !isMergeableText(it) })
}

/**
 * PasteMerged 按选择顺序以换行合并粘贴多条文本记录。
 */
func (st *PanelState) PasteMerged() {
	items := st.SelectedItems()
	if !canMerge(items) {
		st.ShowToast("合并粘贴仅支持文本、代码、链接与色值")
		return
	}
	if st.Actions.OnPasteMerged != nil {
		st.Actions.OnPasteMerged(items)
	}
	st.ClearMultiSelection()
}

/**
 * RequestDelete 删除记录。单条沿用即时移入回收站；多条先确认，避免误触批量丢失。
 */
func (st *PanelState) RequestDelete(items []domain.ClipItem) {
	if len(items) == 0 {
		return
	}
	if len(items) == 1 {
		if st.Actions.OnDelete != nil {
			st.Actions.OnDelete(items[0])
		}
		st.ClearMultiSelection()
		return
	}
	protected := 0
	for _, it := range items {
		if it.IsPinned || it.PinboardID != nil {
			protected++
		}
	}
	msg := fmt.Sprintf("将删除选中的 %d 条记录，应用内无法恢复。", len(items))
	if protected > 0 {
		msg += fmt.Sprintf("其中 %d 条已置顶或已归入分组。", protected)
	}
	st.RequestConfirm(ConfirmRequest{
		Title:   "删除选中记录",
		Message: msg,
		Actions: []ConfirmAction{{Label: fmt.Sprintf("删除 %d 条", len(items)), Danger: true, Run: func() {
			if st.Actions.OnDeleteMany != nil {
				st.Actions.OnDeleteMany(items)
			}
			st.ClearMultiSelection()
		}}},
	})
}

// ---------- 内联重命名 ----------

/**
 * BeginRename 进入卡片标题内联重命名。安全模糊开启时标题不可见，禁止编辑。
 */
func (st *PanelState) BeginRename(item domain.ClipItem) {
	if st.SafeBlurEnabled.Peek() {
		st.ShowToast("请先关闭安全模糊再重命名")
		return
	}
	st.ClearMultiSelection()
	st.RenameDraft.Set(displayItemTitle(item))
	st.RenamingID.Set(item.ID)
}

/**
 * CancelRename 放弃重命名草稿。
 */
func (st *PanelState) CancelRename() { st.RenamingID.Set(0) }

/**
 * CommitRename 提交重命名；空标题或未修改时保持原值。
 */
func (st *PanelState) CommitRename() {
	id := st.RenamingID.Peek()
	if id == 0 {
		return
	}
	st.RenamingID.Set(0)
	title := strings.Join(strings.Fields(st.RenameDraft.Peek()), " ")
	items := slices.Clone(st.Items.Peek())
	i := slices.IndexFunc(items, func(it domain.ClipItem) bool { return it.ID == id })
	if i < 0 || title == "" || title == displayItemTitle(items[i]) {
		return
	}
	if st.Actions.OnRename != nil {
		if err := st.Actions.OnRename(items[i], title); err != nil {
			st.ShowToast("重命名失败：" + err.Error())
			return
		}
	}
	items[i].Title = title
	st.Items.Set(items)
	st.ShowToast("已重命名")
}

// ---------- 单条专属快捷键 ----------

/**
 * AssignItemShortcut 为记录绑定专属全局快捷键，失败时返回可直接展示的说明。
 */
func (st *PanelState) AssignItemShortcut(item domain.ClipItem, combo string) error {
	if item.IsSecret || item.ContentType == domain.ContentTypeSecret {
		return fmt.Errorf("敏感凭证会自动销毁，不能绑定快捷键")
	}
	cfg := st.Settings.Peek()
	if err := settings.ValidateShortcutCandidate(cfg, settings.ShortcutOwner{ClipID: item.ID}, combo); err != nil {
		return err
	}
	if cfg.ItemShortcutFor(item.ID) == "" && len(cfg.ItemShortcuts) >= domain.MaxItemShortcuts {
		return fmt.Errorf("最多绑定 %d 条，请先在设置中解除一条", domain.MaxItemShortcuts)
	}
	if err := st.TryUpdateSettings(func(c *domain.AppSettings) {
		settings.AssignItemShortcut(c, item.ID, combo)
	}); err != nil {
		return err
	}
	msg := "已绑定 " + settings.NormalizeShortcut(combo)
	if !item.IsPinned && item.PinboardID == nil {
		msg += "，建议置顶以免被自动清理"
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
		st.ShowToast("解除绑定失败：" + err.Error())
		return
	}
	st.ShowToast("已解除专属快捷键")
}

// ---------- 历史清理 ----------

/**
 * RequestClearUnpinned 弹出清空未置顶历史的不可撤销确认。
 */
func (st *PanelState) RequestClearUnpinned() {
	st.RequestConfirm(ConfirmRequest{
		Title:   "清空未置顶历史",
		Message: "未置顶且未归入分组的记录将全部删除，应用内无法恢复。已置顶与已分组的记录不受影响。",
		Actions: []ConfirmAction{{Label: "清空历史", Danger: true, Run: func() {
			if st.Actions.OnClearUnpinned != nil {
				st.Actions.OnClearUnpinned()
			}
		}}},
	})
}

/**
 * ChangeRetention 修改保留上限；缩短会立即彻底清除超限记录，因此先确认，放宽则直接生效。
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
	if !shorter(int(count), int(cur.RetentionCount)) && !shorter(int(days), int(cur.RetentionDays)) {
		apply()
		return
	}
	st.RequestConfirm(ConfirmRequest{
		Title:   "缩短历史保留上限",
		Message: "超出新上限的记录会立即彻底删除，无法恢复。已置顶与已分组的记录不受影响。",
		Actions: []ConfirmAction{{Label: "缩短并清理", Danger: true, Run: apply}},
	})
}
