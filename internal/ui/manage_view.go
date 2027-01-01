/**
 * @file internal/ui/manage_view.go
 * @description 管理类界面：二次确认弹窗、分组管理浮层、卡片与分组右键菜单、多选批量操作条。
 * 弹窗统一基于 ui.DialogBase：打开时接管键盘，关闭后焦点自动归还原元素。
 */
package ui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/** cardDrag 为卡片拖放载荷，携带一条或多条记录 ID。 */
type cardDrag struct{ ids []int64 }

/** pinboardDrag 为分组标签排序的拖放载荷。 */
type pinboardDrag struct{ id int64 }

/**
 * styleDialog 为模态弹窗统一套用柔雾背景与无边框毛玻璃面板外观。
 */
func styleDialog(state *PanelState, backdrop, panel ui.Element, width float32) {
	backdrop.Style(s.Padding(24), s.Background(bindBackdropScrim(state)))
	panel.Style(
		s.Dynamic(func() s.Attr {
			t := state.Theme.Get()
			return s.Of(
				s.Width(s.Fill),
				s.MaxWidth(width),
				s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
				s.Radius(t.Radius.LG),
				s.Padding(20),
				s.Gap(14),
			)
		}),
		sansFontAttr(),
		bindPanelShadow(state),
	)
}

/**
 * dialogHeading 渲染弹窗标题与说明。
 */
func dialogHeading(state *PanelState, title, desc string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(title).Style(
			s.FontSize(15), s.FontWeight(s.Semibold),
			s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
		)
		if desc != "" {
			ui.Text(desc).Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		}
	})
}

/**
 * ConfirmOverlay 渲染不可撤销操作的二次确认弹窗。默认焦点在“取消”，直接回车不会触发危险操作。
 */
func ConfirmOverlay(state *PanelState) {
	ui.DialogBase(state.ConfirmOpen, func(backdrop, panel ui.Element) {
		req := state.Confirm.Peek()
		styleDialog(state, backdrop, panel, 400)
		panel.Role(ui.RoleAlertDialog).Label(req.Title)
		dialogHeading(state, req.Title, req.Message)

		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for _, a := range req.Actions {
				confirmActionButton(state, a)
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
			borderlessActionButton(state, "取消", false, state.CloseConfirm).AutoFocus()
		})
	})
}

func confirmActionButton(state *PanelState, a ConfirmAction) {
	ui.ButtonBase().
		Label(a.Label).
		OnClick(func() { state.runConfirm(a) }).
		Style(
			s.Width(s.Fill),
			s.Direction(s.Vertical),
			s.Align(s.Start),
			s.Gap(2),
			s.Padding(10, 14),
			s.Radius(12),
			s.Cursor(s.CursorPointer),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
			s.Hover(s.Background(s.Palette.SurfacePressed)),
		).
		Children(func() {
			ui.Text(a.Label).Style(
				s.FontSize(13), s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					if a.Danger {
						return t.StatusDanger
					}
					return t.TextPrimary
				})),
			)
			if a.Desc != "" {
				ui.Text(a.Desc).Style(
					s.FontSize(11),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
			}
		})
}

/**
 * borderlessTextInput 渲染无描边的单行输入框。
 */
func borderlessTextInput(state *PanelState, value *ui.Signal[string], label, placeholder string) *ui.TextInputElement {
	in := ui.TextInputBase(value).Placeholder(placeholder)
	in.Element.Label(label).Style(
		s.Grow(1),
		s.MinWidth(80),
		s.Padding(7, 10),
		s.Radius(10),
		sansFontAttr(),
		s.FontSize(12),
		s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
		s.PlaceholderColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
		s.CaretColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
	)
	return in
}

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
 * PinboardManagerOverlay 渲染分组管理浮层：顶部新建，下方列表支持改名、改色、排序与删除。
 */
func PinboardManagerOverlay(state *PanelState) {
	ui.DialogBase(state.PinboardManagerOpen, func(backdrop, panel ui.Element) {
		styleDialog(state, backdrop, panel, 480)
		panel.Label("分组管理")
		desc := "置于分组内的记录不受自动清理影响。预置分组可改色与排序，名称用于自动归类，不能修改。"
		if n := len(state.pendingAssign); n > 0 {
			desc = fmt.Sprintf("新建后会把选中的 %d 条记录归入该分组。", n)
		}
		dialogHeading(state, "分组管理", desc)

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			borderlessTextInput(state, state.PinboardDraft, "新分组名称", "新分组名称").
				OnChange(func() { state.PinboardError.Set("") }).
				OnSubmit(state.SubmitNewPinboard).
				AutoFocus()
			borderlessPillButton(state, "新建分组", func() bool { return true }, state.SubmitNewPinboard)
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			for _, sw := range theme.PinboardSwatches() {
				colorChoice(state, sw, func() bool { return state.PinboardDraftColor.Get() == sw.Token }, func() {
					state.PinboardDraftColor.Set(sw.Token)
				})
			}
		})
		ui.Show(func() bool { return state.PinboardError.Get() != "" }, func() {
			ui.Text(state.PinboardError).Role(ui.RoleAlert).Style(
				s.FontSize(11), s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
			)
		})

		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(280)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.For(state.Pinboards, func(b domain.Pinboard) int64 { return b.ID }, func(b domain.Pinboard) {
					pinboardManagerRow(state, b)
				})
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
			borderlessActionButton(state, "完成", true, state.ClosePinboardManager)
		})
	})
}

/**
 * colorChoice 渲染单个标识色选项，选中态以微光圆底表示。
 */
func colorChoice(state *PanelState, sw theme.PinboardSwatch, active func() bool, pick func()) {
	ui.ButtonBase().
		Label("标识色 "+sw.Label).
		Role(ui.RoleRadio).
		Checked(active).
		Tooltip(sw.Label).
		OnClick(pick).
		Style(
			s.Width(26), s.Height(26), s.Radius(13),
			s.Align(s.Center), s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if active() {
					t := state.Theme.Get()
					return t.TextPrimary.WithAlpha(0.14).ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			pinboardDot(state, 12, func() string { return sw.Token })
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
				Label(func() string { return "修改颜色 " + board.Get().Name }).
				PopoverMenuButton(func(m *ui.Menu) {
					styleMenu(state, m)
					addColorItems(state, m, board.Get())
				}).
				Style(s.Width(24), s.Height(24), s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover))).
				Children(func() {
					pinboardDot(state, 10, func() string { return board.Get().ColorToken })
				})

			ui.Show(func() bool { return state.EditingPinboardID.Get() == id }, func() {
				in := borderlessTextInput(state, state.PinboardEditDraft, "重命名分组", "分组名称").
					OnSubmit(state.CommitRenamePinboard).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEscape {
							return false
						}
						state.EditingPinboardID.Set(0)
						state.PinboardError.Set("")
						return true
					})
				in.AutoFocus()
				borderlessActionButton(state, "保存", true, state.CommitRenamePinboard)
			}, func() {
				ui.Text(func() string { return board.Get().Name }).Style(
					s.Grow(1), s.FontSize(13), s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
				if initial.IsSystem {
					ui.Text("预置").Style(
						s.FontSize(11), s.Padding(0, 8),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				} else {
					borderlessActionButton(state, "重命名", false, func() { state.BeginRenamePinboard(id) }).
						Label(func() string { return "重命名 " + board.Get().Name })
					borderlessActionButton(state, "删除", false, func() { state.RequestDeletePinboard(id) }).
						Label(func() string { return "删除 " + board.Get().Name })
				}
				borderlessIconButton(state, IconChevronUp, 14, "上移", nil, func() {
					state.MovePinboard(id, state.pinboardIndex(id)-1)
				}).Label(func() string { return "上移 " + board.Get().Name }).
					Disabled(func() bool { return position.Get() <= 0 }).
					Style(s.Disabled(s.Opacity(0.35)))
				borderlessIconButton(state, IconChevronDown, 14, "下移", nil, func() {
					state.MovePinboard(id, state.pinboardIndex(id)+1)
				}).Label(func() string { return "下移 " + board.Get().Name }).
					Disabled(func() bool { return position.Get() >= len(state.Pinboards.Get())-1 }).
					Style(s.Disabled(s.Opacity(0.35)))
			})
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
	for _, sw := range theme.PinboardSwatches() {
		m.Item(sw.Label).Radio(b.ColorToken == sw.Token).OnClick(func() {
			state.SetPinboardColor(b.ID, sw.Token)
		})
	}
}

/**
 * addAssignItems 填充“归类到分组”子菜单；current 为当前分组 ID，0 表示未归类或多选混合。
 */
func addAssignItems(state *PanelState, m *ui.Menu, ids []int64, current int64) {
	for _, b := range state.Pinboards.Get() {
		m.Item(b.Name).Radio(b.ID == current).OnClick(func() { state.AssignItems(ids, b.ID) })
	}
	m.Separator()
	m.Item("新建分组…").OnClick(func() { state.CreatePinboardForItems(ids) })
	m.Item("移出分组").Disabled(current == 0 && len(ids) == 1).OnClick(func() { state.AssignItems(ids, 0) })
}

/**
 * buildPinboardMenu 填充分组标签右键菜单。
 */
func buildPinboardMenu(state *PanelState, m *ui.Menu, b domain.Pinboard) {
	styleMenu(state, m)
	boards := state.Pinboards.Get()
	index := -1
	for i, it := range boards {
		if it.ID == b.ID {
			index = i
		}
	}
	m.Item("重命名").Disabled(b.IsSystem).OnClick(func() { state.OpenPinboardManager(b.ID) })
	m.Submenu("标识色", func(sub *ui.Menu) { addColorItems(state, sub, b) })
	m.Item("左移").Disabled(index <= 0).OnClick(func() { state.MovePinboard(b.ID, index-1) })
	m.Item("右移").Disabled(index >= len(boards)-1).OnClick(func() { state.MovePinboard(b.ID, index+1) })
	m.Separator()
	m.Item("新建分组…").OnClick(func() { state.OpenPinboardManager(0) })
	m.Item("管理分组…").OnClick(func() { state.OpenPinboardManager(0) })
	m.Separator()
	m.Item("删除分组…").Danger().Disabled(b.IsSystem).OnClick(func() { state.RequestDeletePinboard(b.ID) })
}

/**
 * buildCardMenu 填充卡片右键菜单；右键落在多选集合内时切换为批量菜单。
 */
func buildCardMenu(state *PanelState, m *ui.Menu, item domain.ClipItem) {
	styleMenu(state, m)
	if targets := state.targetItems(item); len(targets) > 1 {
		ids := itemIDs(targets)
		m.Item("合并粘贴").Disabled(!canMerge(targets)).OnClick(state.PasteMerged)
		m.Submenu("归类到分组", func(sub *ui.Menu) { addAssignItems(state, sub, ids, 0) })
		m.Item("取消选择").OnClick(state.ClearMultiSelection)
		m.Separator()
		m.Item(fmt.Sprintf("删除 %d 条…", len(targets))).Danger().OnClick(func() { state.RequestDelete(targets) })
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

	m.Item("粘贴").OnClick(func() { state.pasteItem(item, false) })
	switch item.ContentType {
	case domain.ContentTypeImage:
		m.Separator()
		m.Item("标注").OnClick(run(a.OnTriggerAnnotate))
		m.Item("贴到桌面").OnClick(run(a.OnTriggerPinToScreen))
		m.Item("提取文字").OnClick(run(a.OnTriggerOCR))
	case domain.ContentTypeFile, domain.ContentTypeFolder:
		if paths := splitItemPaths(item.ContentText); item.ContentType == domain.ContentTypeFile && len(paths) > 0 && isImageFilePath(paths[0]) {
			m.Item("转为图片本体粘贴").OnClick(run(a.OnPasteImageFile))
		}
		m.Separator()
		m.Item("复制绝对路径").OnClick(run(a.OnCopyPath))
		m.Item("在访达中显示").OnClick(run(a.OnRevealInFinder))
	default:
		m.Item("粘贴为纯文本").OnClick(func() { state.pasteItem(item, true) })
		if item.ContentType == domain.ContentTypeLink {
			m.Separator()
			m.Item("在浏览器中打开").OnClick(run(a.OnOpenURL))
			m.Item("复制纯净链接").OnClick(run(a.OnCopyCleanURL))
		}
	}

	m.Separator()
	pinLabel := "置顶"
	if item.IsPinned {
		pinLabel = "取消置顶"
	}
	m.Item(pinLabel).OnClick(run(a.OnTogglePin))
	m.Item("重命名").Disabled(state.SafeBlurEnabled.Get()).OnClick(func() { state.BeginRename(item) })
	current := int64(0)
	if item.PinboardID != nil {
		current = *item.PinboardID
	}
	m.Submenu("归类到分组", func(sub *ui.Menu) { addAssignItems(state, sub, []int64{item.ID}, current) })
	m.Submenu("专属快捷键", func(sub *ui.Menu) { addShortcutItems(state, sub, item) }).
		Disabled(item.IsSecret || item.ContentType == domain.ContentTypeSecret)
	m.Separator()
	m.Item("删除").Danger().OnClick(func() { state.RequestDelete([]domain.ClipItem{item}) })
}

/**
 * addShortcutItems 列出 ⌘⇧1 至 ⌘⇧9 槽位及占用说明；其他组合在设置页录制。
 */
func addShortcutItems(state *PanelState, m *ui.Menu, item domain.ClipItem) {
	cfg := state.Settings.Get()
	bound := settings.NormalizeShortcut(cfg.ItemShortcutFor(item.ID))
	custom := bound != ""
	for n := 1; n <= domain.MaxItemShortcuts; n++ {
		combo := settings.NormalizeShortcut(fmt.Sprintf("⌘⇧%d", n))
		it := m.Item(combo).Radio(bound == combo)
		if bound == combo {
			custom = false
		} else if err := settings.ValidateShortcutCandidate(cfg, settings.ShortcutOwner{ClipID: item.ID}, combo); err != nil {
			it.Disabled(true).Trailing("已占用")
		}
		it.OnClick(func() {
			if err := state.AssignItemShortcut(item, combo); err != nil {
				state.ShowToast(err.Error())
			}
		})
	}
	m.Separator()
	if custom {
		m.Item(bound).Radio(true).Trailing("自定义")
	}
	m.Item("解除绑定").Disabled(bound == "").OnClick(func() { state.UnassignItemShortcut(item.ID) })
}

// ---------- 多选批量操作条 ----------

/**
 * bulkActionBar 在选中两条及以上时替换底部指令条。
 */
func bulkActionBar(state *PanelState) {
	ui.Row().
		Label("批量操作").
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
		Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("已选 %d 条", len(state.MultiSelected.Get()))
			}).Style(
				sansFontAttr(), s.FontSize(12), s.FontWeight(s.Semibold), s.Padding(0, 4),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Show(func() bool {
					return canMerge(pickItems(state.Items.Get(), state.MultiSelected.Get()))
				}, func() {
					borderlessActionButton(state, "合并粘贴", true, state.PasteMerged)
				})
				borderlessActionButton(state, "归类", true, nil).PopoverMenuButton(func(m *ui.Menu) {
					styleMenu(state, m)
					addAssignItems(state, m, state.MultiSelected.Get(), 0)
				})
				borderlessActionButton(state, "删除", false, func() { state.RequestDelete(state.SelectedItems()) })
				borderlessActionButton(state, "取消选择", false, state.ClearMultiSelection)
			})
		})
}
