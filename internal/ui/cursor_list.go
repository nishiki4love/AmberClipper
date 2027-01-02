/**
 * @file internal/ui/cursor_list.go
 * @description 光标极速列表视图：与主面板同序的前 9 条记录，数字键直贴，方向键加回车选贴，⇧ 组合粘贴纯文本，Esc 退出。
 */
package ui

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** CursorListCapacity 为极速列表条数上限，与数字键 1 至 9 一一对应。 */
	CursorListCapacity  = 9
	cursorListRowHeight = 34
	cursorListPadding   = 8
	cursorListFooter    = 26
)

/**
 * CursorListState 持有极速列表的独立选中状态；主题与安全模糊复用主面板状态，保证两处同步。
 */
type CursorListState struct {
	Panel    *PanelState
	Items    *ui.Signal[[]domain.ClipItem]
	Selected *ui.Signal[int]
	OnPaste  func(item domain.ClipItem, plainText bool)
	OnClose  func()
}

/**
 * NewCursorListState 创建极速列表状态。
 */
func NewCursorListState(panel *PanelState, onPaste func(domain.ClipItem, bool), onClose func()) *CursorListState {
	return &CursorListState{
		Panel:    panel,
		Items:    ui.NewSignalFunc([]domain.ClipItem{}, nil),
		Selected: ui.NewSignal(0),
		OnPaste:  onPaste,
		OnClose:  onClose,
	}
}

/**
 * Load 替换列表内容并把选中项复位到第一条。
 */
func (st *CursorListState) Load(items []domain.ClipItem) {
	if len(items) > CursorListCapacity {
		items = items[:CursorListCapacity]
	}
	st.Items.Set(append([]domain.ClipItem{}, items...))
	st.Selected.Set(0)
}

/**
 * CursorListHeight 返回 count 条记录所需的窗口高度；空列表保留一行说明。
 */
func CursorListHeight(count int) int {
	return max(1, min(count, CursorListCapacity))*cursorListRowHeight + 2*cursorListPadding + cursorListFooter
}

func (st *CursorListState) paste(index int, plain bool) {
	items := st.Items.Peek()
	if index >= 0 && index < len(items) && st.OnPaste != nil {
		st.OnPaste(items[index], plain)
	}
}

func (st *CursorListState) move(delta int) {
	if n := len(st.Items.Peek()); n > 0 {
		st.Selected.Set((st.Selected.Peek() + delta + n) % n)
	}
}

/**
 * CursorListView 返回极速列表窗口的视图构建函数。
 */
func CursorListView(st *CursorListState) func() {
	return func() {
		state := st.Panel
		ui.Current().Root().Style(s.Background(s.Transparent))

		ui.Shortcut(0, ui.KeyEscape, func() {
			if st.OnClose != nil {
				st.OnClose()
			}
		})
		ui.Shortcut(0, ui.KeyUp, func() { st.move(-1) })
		ui.Shortcut(0, ui.KeyDown, func() { st.move(1) })
		ui.Shortcut(0, ui.KeyEnter, func() { st.paste(st.Selected.Peek(), false) })
		ui.Shortcut(ui.Shift, ui.KeyEnter, func() { st.paste(st.Selected.Peek(), true) })
		for i := range CursorListCapacity {
			ui.Shortcut(0, ui.Key1+ui.Key(i), func() { st.paste(i, false) })
			ui.Shortcut(ui.Shift, ui.Key1+ui.Key(i), func() { st.paste(i, true) })
		}

		ui.Themed(func() *ui.Theme { return state.Theme.Get().ToUITheme() }).
			Label(locales.SettingsKeyQuickList).
			Style(
				s.Width(s.Fill), s.Height(s.Fill),
				s.Padding(cursorListPadding),
				sansFontAttr(),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.PanelGlass })),
			).
			Children(func() {
				ui.Show(func() bool { return len(st.Items.Get()) == 0 }, func() {
					ui.Row().Style(s.Height(cursorListRowHeight), s.Padding(0, 10), s.Align(s.Center)).Children(func() {
						ui.Text(locales.PanelEmpty).Style(
							s.FontSize(12),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					})
				}, func() {
					ui.For(st.Items, func(it domain.ClipItem) int64 { return it.ID }, func(it domain.ClipItem) {
						cursorListRow(st, it)
					})
				})
				ui.Row().Style(s.Height(cursorListFooter), s.Padding(4, 10, 0, 10), s.Align(s.Center), s.Gap(14)).Children(func() {
					keyHint(state, func() string { return "1-9" }, locales.QuickListPasteNumber, true)
					keyHint(state, func() string { return "↵" }, locales.FooterPaste, true)
					keyHint(state, func() string { return "⇧" }, locales.FooterPlainText, true)
					keyHint(state, func() string { return "Esc" }, locales.QuickListHide, true)
				})
			})
	}
}

func cursorListRow(st *CursorListState, item domain.ClipItem) {
	state := st.Panel
	index := ui.NewMemo(func() int {
		for i, it := range st.Items.Get() {
			if it.ID == item.ID {
				return i
			}
		}
		return -1
	})
	selected := ui.NewMemo(func() bool { return index.Get() == st.Selected.Get() })
	title := func() string {
		if state.SafeBlurEnabled.Get() || item.IsEncrypted {
			return locales.CardTypeHidden(item.ContentType.Label())
		}
		return ItemTitle(item)
	}
	c := ui.Current()

	ui.ButtonBase().
		Label(title).
		OnClick(func() { st.paste(index.Peek(), c.Modifiers()&ui.Shift != 0) }).
		Style(
			s.Width(s.Fill), s.Height(cursorListRowHeight), s.Padding(0, 10), s.Radius(9),
			s.Align(s.Center), s.Gap(10), s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if selected.Get() {
					return state.Theme.Get().FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(func() string { return strconv.Itoa(index.Get() + 1) }).Style(
				monoFontAttr(), s.Width(12), s.FontSize(11), s.FontWeight(s.Semibold),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if selected.Get() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
			ui.Text(title).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(12), s.SingleLine(true), s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(item.ContentType.Label).Style(
				s.FontSize(11), s.Shrink(0),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

/**
 * ItemTitle 返回可在列表中直接展示的标题；敏感凭证无标题时不回退到正文，私密条目只给类型，避免明文外露。
 */
func ItemTitle(item domain.ClipItem) string {
	if item.IsEncrypted {
		return item.ContentType.Label()
	}
	if (item.IsSecret || item.ContentType == domain.ContentTypeSecret) && firstNonEmptyLine(item.Title) == "" {
		return domain.ContentTypeSecret.Label()
	}
	return displayItemTitle(item)
}
