/**
 * @file internal/ui/manage_view.go
 * @description 管理类界面：分组管理浮层、分组标签与卡片的右键菜单。
 * 分组的新建、编辑与删除确认由 PinboardEditor 提供，这里只负责浏览、排序与快速改色。
 */
package ui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

/** pinboardDrag 为分组标签排序的拖放载荷。 */
type pinboardDrag struct{ id int64 }

/**
 * pinboardDot 渲染分组标识色圆点。
 */
func pinboardDot(state *PanelState, size float32, token func() string) ui.Element {
	return ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(size/2), s.Shrink(0),
		s.Background(func() s.Color {
			return state.Theme.Get().PinboardColor(token()).ToStyleColor()
		}),
	)
}

// ---------- 分组管理浮层 ----------

/**
 * PinboardManagerOverlay 渲染分组管理浮层：列出全部分组，支持改色、排序、编辑与删除。
 */
func PinboardManagerOverlay(state *PanelState) {
	ui.DialogBase(state.PinboardManagerOpen, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(bindBackdropScrim(state)))
		panel.Label(locales.ManageGroups).Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				return s.Of(
					s.Width(s.Fill),
					s.MaxWidth(480),
					s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
					s.Radius(t.Radius.LG),
					s.Padding(20),
					s.Gap(14),
				)
			}),
			sansFontAttr(),
			bindPanelShadow(state),
		)
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(locales.ManageGroups).Style(
				s.FontSize(15), s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(locales.ManageGroupsHint).Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})

		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(320)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.For(state.Pinboards, func(b domain.Pinboard) int64 { return b.ID }, func(b domain.Pinboard) {
					pinboardManagerRow(state, b)
				})
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			borderlessPillButton(state, locales.PanelNewGroup, func() bool { return true }, state.RequestNewPinboard)
			borderlessActionButton(state, locales.CommonDone, true, state.ClosePinboardManager)
		})
	})
}

/**
 * pinboardMemo 按 ID 跟踪分组最新快照，使改名与改色原地更新而不重建元素。
 */
func pinboardMemo(state *PanelState, initial domain.Pinboard) *ui.Memo[domain.Pinboard] {
	return ui.NewMemo(func() domain.Pinboard {
		for _, b := range state.Pinboards.Get() {
			if b.ID == initial.ID {
				return b
			}
		}
		return initial
	})
}

func pinboardManagerRow(state *PanelState, initial domain.Pinboard) {
	board := pinboardMemo(state, initial)
	id := initial.ID
	position := ui.NewMemo(func() int {
		for i, b := range state.Pinboards.Get() {
			if b.ID == id {
				return i
			}
		}
		return -1
	})

	ui.Row().
		Style(
			s.Width(s.Fill),
			s.MinHeight(38),
			s.Padding(4, 8),
			s.Radius(10),
			s.Align(s.Center),
			s.Gap(8),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.ButtonBase().
				Label(func() string { return locales.ManageColorOf(board.Get().DisplayName()) }).
				PopoverMenuButton(func(m *ui.Menu) {
					styleMenu(state, m)
					addColorItems(state, m, board.Get())
				}).
				Style(s.Width(24), s.Height(24), s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover))).
				Children(func() {
					pinboardDot(state, 10, func() string { return board.Get().ColorToken })
				})

			ui.Text(func() string { return board.Get().DisplayName() }).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(13), s.SingleLine(true), s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			borderlessActionButton(state, locales.CommonEdit, false, func() { state.RequestEditPinboard(id) }).
				Label(func() string { return locales.ManageEditOf(board.Get().DisplayName()) })
			if initial.IsSystem {
				ui.Text(locales.ManageBuiltIn).Style(
					s.FontSize(11), s.Padding(0, 8),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
			} else {
				borderlessActionButton(state, locales.CommonDelete, false, func() { state.RequestDeletePinboard(id) }).
					Label(func() string { return locales.ManageDeleteOf(board.Get().DisplayName()) })
			}
			borderlessIconButton(state, IconChevronUp, 14, locales.ManageMoveUp, nil, func() {
				state.MovePinboard(id, state.pinboardIndex(id)-1)
			}).Label(func() string { return locales.ManageMoveUpOf(board.Get().DisplayName()) }).
				Disabled(func() bool { return position.Get() <= 0 }).
				Style(s.Disabled(s.Opacity(0.35)))
			borderlessIconButton(state, IconChevronDown, 14, locales.ManageMoveDown, nil, func() {
				state.MovePinboard(id, state.pinboardIndex(id)+1)
			}).Label(func() string { return locales.ManageMoveDownOf(board.Get().DisplayName()) }).
				Disabled(func() bool { return position.Get() >= len(state.Pinboards.Get())-1 }).
				Style(s.Disabled(s.Opacity(0.35)))
		})
}

// ---------- 右键菜单 ----------

/**
 * styleMenu 统一右键菜单外观：无边框、无分割线，以留白分组。
 * 菜单悬在卡片正文之上，底色叠成不透明，避免卡片文字透出影响辨认。
 */
func styleMenu(state *PanelState, m *ui.Menu) {
	t := state.Theme.Get()
	m.MaxWidth(280)
	m.Style(
		s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
		s.Radius(12), s.Padding(6), s.BorderWidth(0), sansFontAttr(), s.FontSize(12))
	m.ItemStyle(s.Padding(5, 10), s.Radius(8))
	m.SeparatorStyle(s.Height(0), s.Margin(3, 0), s.Background(s.Transparent))
}

func addColorItems(state *PanelState, m *ui.Menu, b domain.Pinboard) {
	for _, token := range theme.PinboardSwatches() {
		m.Item(pinboardAccentLabels[token]()).Radio(b.ColorToken == token).OnClick(func() {
			state.SetPinboardColor(b.ID, token)
		})
	}
}

/**
 * buildPinboardMenu 填充分组标签右键菜单，boardID 为 0 表示「全部历史」，只提供新建与管理。
 */
func buildPinboardMenu(state *PanelState, m *ui.Menu, boardID int64) {
	styleMenu(state, m)
	boards := state.Pinboards.Peek()
	if b, ok := findPinboard(boards, boardID); ok {
		index := state.pinboardIndex(boardID)
		if state.IsPinboardLocked(boardID) {
			m.Item(locales.PanelUnlockGroup()).OnClick(func() { state.SelectPinboard(boardID) })
		}
		m.Item(locales.PanelEditGroup()).OnClick(func() { state.RequestEditPinboard(boardID) })
		m.Submenu(locales.ManageColor(), func(sub *ui.Menu) { addColorItems(state, sub, b) })
		m.Item(locales.ManageMoveLeft()).Disabled(index <= 0).OnClick(func() { state.MovePinboard(boardID, index-1) })
		m.Item(locales.ManageMoveRight()).Disabled(index >= len(boards)-1).OnClick(func() { state.MovePinboard(boardID, index+1) })
		m.Separator()
		defer func() {
			m.Separator()
			m.Item(locales.PinboardDelete()).Danger().Disabled(b.IsSystem).OnClick(func() { state.RequestDeletePinboard(boardID) })
		}()
	}
	m.Item(locales.PanelNewGroup()).OnClick(state.RequestNewPinboard)
	m.Item(locales.ManageGroups()).OnClick(state.OpenPinboardManager)
}

/**
 * buildCardMenu 填充卡片右键菜单；右键落在多选集合内时切换为批量菜单。
 */
func buildCardMenu(state *PanelState, m *ui.Menu, item domain.ClipItem) {
	styleMenu(state, m)
	if targets := state.itemsForAction(item); len(targets) > 1 {
		m.Item(locales.ToolsBatchMergePaste()).OnClick(state.MergePasteSelected)
		m.Item(locales.ToolsBatchEnqueue()).OnClick(state.EnqueueSelectedItems)
		m.Submenu(locales.PanelMenuAddToGroupCount(len(targets)), func(sub *ui.Menu) { buildAssignMenu(state, sub, targets) })
		m.Item(locales.ToolsBatchClear()).OnClick(state.ClearMultiSelect)
		m.Separator()
		m.Item(locales.ManageDeleteConfirm(len(targets))).Danger().OnClick(func() { state.RequestDelete(targets) })
		return
	}

	run := func(fn func(domain.ClipItem)) func() {
		return func() {
			if fn != nil {
				fn(item)
			}
		}
	}
	a := state.Actions

	m.Item(locales.PanelMenuPaste()).OnClick(func() { state.pasteItem(item, false) })
	plain := func() {
		m.Item(locales.PanelMenuPastePlain()).OnClick(func() { state.pasteItem(item, true) })
	}
	switch item.ContentType {
	case domain.ContentTypeImage:
		m.Separator()
		m.Item(locales.CardAnnotate()).OnClick(func() { state.AnnotateItem(item) })
		m.Item(locales.CardPin()).OnClick(func() { state.PinItemToScreen(item) })
		m.Item(locales.CardExtractText()).OnClick(func() { state.RecognizeItemText(item) })
	case domain.ContentTypeFile, domain.ContentTypeFolder:
		if paths := splitItemPaths(item.ContentText); item.ContentType == domain.ContentTypeFile && len(paths) > 0 && isImageFilePath(paths[0]) {
			m.Item(locales.CardPasteAsImage()).OnClick(run(a.OnPasteImageFile))
		}
		m.Separator()
		m.Item(locales.CardCopyPath()).OnClick(run(a.OnCopyPath))
		m.Item(locales.CommonShowInFinder()).OnClick(run(a.OnRevealInFinder))
	case domain.ContentTypeLink:
		plain()
		m.Separator()
		m.Item(locales.QuicklookOpenInBrowser()).OnClick(run(a.OnOpenURL))
		m.Item(locales.QuicklookCopyCleanLink()).OnClick(run(a.OnCopyCleanURL))
	default:
		plain()
	}

	m.Separator()
	m.Item(locales.PanelMenuQuickLook()).OnClick(func() { state.OpenQuickLook(item) })
	m.Item(locales.ToolsBatchEnqueue()).OnClick(func() { state.EnqueueItem(item) })
	pinLabel := locales.PanelMenuPin()
	if item.IsPinned {
		pinLabel = locales.PanelMenuUnpin()
	}
	m.Item(pinLabel).OnClick(run(a.OnTogglePin))
	m.Item(locales.ManageRename()).Disabled(state.SafeBlurEnabled.Peek() || state.ItemLocked(item)).
		OnClick(func() { state.BeginRename(item) })
	m.Submenu(locales.PanelMenuAddToGroup(), func(sub *ui.Menu) { buildAssignMenu(state, sub, []domain.ClipItem{item}) })
	m.Submenu(locales.ManageShortcut(), func(sub *ui.Menu) { addShortcutItems(state, sub, item) }).
		Disabled(canBindShortcut(item) != nil)
	m.Separator()
	m.Item(locales.PanelMenuDelete()).Danger().OnClick(func() { state.RequestDelete([]domain.ClipItem{item}) })
}

/**
 * addShortcutItems 列出 ⌘⇧1 至 ⌘⇧9 槽位及占用说明；其他组合在设置页录制。
 */
func addShortcutItems(state *PanelState, m *ui.Menu, item domain.ClipItem) {
	cfg := state.Settings.Peek()
	bound := settings.NormalizeShortcut(cfg.ItemShortcutFor(item.ID))
	custom := bound != ""
	for n := 1; n <= domain.MaxItemShortcuts; n++ {
		combo := settings.NormalizeShortcut(fmt.Sprintf("⌘⇧%d", n))
		it := m.Item(combo).Radio(bound == combo)
		if bound == combo {
			custom = false
		} else if err := settings.ValidateShortcutCandidate(cfg, settings.ShortcutOwner{ClipID: item.ID}, combo); err != nil {
			it.Disabled(true).Trailing(locales.ManageShortcutTaken())
		}
		it.OnClick(func() {
			if err := state.AssignItemShortcut(item, combo); err != nil {
				state.ShowToast(usertext.Reason(err))
			}
		})
	}
	m.Separator()
	if custom {
		m.Item(bound).Radio(true).Trailing(locales.ManageShortcutCustom())
	}
	m.Item(locales.ManageShortcutUnbind()).Disabled(bound == "").OnClick(func() { state.UnassignItemShortcut(item.ID) })
}
