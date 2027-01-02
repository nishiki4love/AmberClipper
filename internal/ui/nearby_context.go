/**
 * @file internal/ui/nearby_context.go
 * @description 空格速览的邻近上下文提示：图片速览在有关联记录时加宽并展开右侧侧边提示，
 * 窄窗改为图片下方的折叠区。关联结果由上层异步查询后写回，以代次号丢弃过期结果。
 */
package ui

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** quickLookContextWidth 为展开侧边提示后的速览宽度。 */
	quickLookContextWidth = 840
	/** nearbySidebarWidth 为侧边提示宽度。 */
	nearbySidebarWidth = 212
	/** nearbySidebarMinWindow 为并排放下正文与侧边提示所需的窗口宽度，低于它时改用折叠区。 */
	nearbySidebarMinWindow = 720
	/** nearbySidebarMinHeight 保证正文很短时侧边提示仍能看到三四条，速览高度不会随切换忽高忽低。 */
	nearbySidebarMinHeight = 380
)

/**
 * NearbyContextGeneration 返回当前查询的代次号。上层在 OnLoadNearbyContext 被调用时同步读取，
 * 查询完成后随结果交回 SetNearbyContext，须在 UI 线程调用。
 */
func (st *PanelState) NearbyContextGeneration() uint64 {
	return st.nearbyGeneration
}

/**
 * SetNearbyContext 写回一次邻近查询的结果，须在 UI 线程调用。
 * 速览已关闭、已换到别的条目或条目已移入私密分组时代次号不再匹配，结果会被丢弃。
 * @param generation OnLoadNearbyContext 触发时由 NearbyContextGeneration 取得的代次号。
 * @param entries 关联结果，空切片表示没有邻近记录，界面保持原宽度。
 * @returns 结果是否被采用。
 */
func (st *PanelState) SetNearbyContext(generation uint64, entries []clip.ContextEntry) bool {
	if generation != st.nearbyGeneration || !st.QuickLookOpen.Peek() {
		return false
	}
	visible := slices.DeleteFunc(slices.Clone(entries), func(e clip.ContextEntry) bool {
		return e.Item.IsEncrypted || e.Item.IsSecret
	})
	if len(visible) == 0 && len(st.NearbyContext.Peek()) == 0 {
		return true
	}
	st.NearbyContext.Set(visible)
	return true
}

/**
 * resetNearbyContext 清空关联结果与返回入口，并使在途查询失效。
 */
func (st *PanelState) resetNearbyContext() {
	st.nearbyGeneration++
	st.NearbyExpanded.Set(false)
	st.quickLookOrigin.Set(nil)
	if len(st.NearbyContext.Peek()) > 0 {
		st.NearbyContext.Set([]clip.ContextEntry{})
	}
}

/**
 * requestNearbyContext 为新打开的速览条目发起邻近查询，不支持关联的条目不打扰上层。
 */
func (st *PanelState) requestNearbyContext(item domain.ClipItem) {
	st.resetNearbyContext()
	if clip.SupportsContextLink(item) && st.Actions.OnLoadNearbyContext != nil {
		st.Actions.OnLoadNearbyContext(item)
	}
}

/**
 * OpenNearbyItem 在当前速览中查看一条关联记录。关联列表与原图保留，可以继续切换或返回。
 */
func (st *PanelState) OpenNearbyItem(item domain.ClipItem) {
	cur := st.QuickLookItem.Peek()
	if cur == nil || cur.ID == item.ID {
		return
	}
	if st.quickLookOrigin.Peek() == nil {
		origin := *cur
		st.quickLookOrigin.Set(&origin)
	}
	st.showQuickLookItem(item)
}

/**
 * ReturnToQuickLookOrigin 从关联记录回到原图，返回是否确实发生了返回。
 * 查看期间原图可能完成了识别或改名，因此优先取列表里的最新副本。
 */
func (st *PanelState) ReturnToQuickLookOrigin() bool {
	origin := st.quickLookOrigin.Peek()
	if origin == nil {
		return false
	}
	latest := *origin
	if i := slices.IndexFunc(st.Items.Peek(), func(it domain.ClipItem) bool { return it.ID == latest.ID }); i >= 0 {
		latest = st.Items.Peek()[i]
	}
	st.quickLookOrigin.Set(nil)
	st.showQuickLookItem(latest)
	return true
}

/**
 * forgetNearbyItems 移除指定条目的关联副本；原图被移入私密分组时整组关联一并清除。
 */
func (st *PanelState) forgetNearbyItems(match func(id int64) bool) {
	if origin := st.quickLookOrigin.Peek(); origin != nil && match(origin.ID) {
		st.resetNearbyContext()
		return
	}
	loaded := st.NearbyContext.Peek()
	if len(loaded) == 0 {
		// 在途查询可能仍带着这些条目的明文，作废后重新查询一次。
		if cur := st.QuickLookItem.Peek(); cur != nil && st.QuickLookOpen.Peek() {
			st.requestNearbyContext(*cur)
		}
		return
	}
	if kept := slices.DeleteFunc(slices.Clone(loaded), func(e clip.ContextEntry) bool { return match(e.Item.ID) }); len(kept) != len(loaded) {
		st.NearbyContext.Set(kept)
	}
}

/**
 * CopyItem 把条目复制到系统剪贴板。上层未接线时，有正文的条目由界面直接写入剪贴板。
 */
func (st *PanelState) CopyItem(c *ui.Context, item domain.ClipItem) {
	if st.Actions.OnCopyItem != nil {
		st.Actions.OnCopyItem(item)
		return
	}
	if c == nil || strings.TrimSpace(item.ContentText) == "" {
		st.ShowToast(locales.NearbyCopyUnavailable())
		return
	}
	c.WriteClipboard(item.ContentText)
	st.ShowToast(locales.CommonCopied())
}

/**
 * nearbySidebarVisible 响应式判断是否在速览右侧展开侧边提示。须在视图中调用。
 */
func nearbySidebarVisible(state *PanelState) *ui.Memo[bool] {
	size := ui.Current().Size()
	return ui.NewMemo(func() bool {
		return len(state.NearbyContext.Get()) > 0 && size.Get().Width >= nearbySidebarMinWindow
	})
}

func nearbySummaryTitle(state *PanelState) func() string {
	return func() string {
		return locales.NearbySummary(len(state.NearbyContext.Get()))
	}
}

/**
 * nearbyContextSidebar 渲染速览右侧的关联列表。它脱离文档流并贴住容器上下边，
 * 条目再多也只在自身内滚动，不会撑高速览。
 */
func nearbyContextSidebar(state *PanelState) {
	ui.Column().
		Label(locales.NearbyLabel).
		Style(
			s.Position(s.Absolute),
			s.Top(20), s.Right(20), s.Bottom(20),
			s.Width(nearbySidebarWidth),
			s.Gap(10),
		).
		Children(func() {
			ui.Text(nearbySummaryTitle(state)).Style(
				sansFontAttr(),
				s.Padding(6, 0, 0, 0),
				s.Shrink(0),
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			ui.ScrollView().
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
				Children(func() { nearbyContextList(state) })
		})
}

/**
 * nearbyContextFold 渲染窄窗下图片下方的折叠区，默认收起，避免把识别文本挤出首屏。
 */
func nearbyContextFold(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(8)).
		Children(func() {
			ui.ButtonBase().
				Label(nearbySummaryTitle(state)).
				OnClick(func() { state.NearbyExpanded.Set(!state.NearbyExpanded.Peek()) }).
				Style(
					s.Width(s.Fill),
					s.Direction(s.Horizontal),
					s.Padding(8, 12),
					s.Radius(10),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.Cursor(s.CursorPointer),
					s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).
				Children(func() {
					ui.Text(nearbySummaryTitle(state)).Style(
						sansFontAttr(),
						s.FontSize(12),
						s.FontWeight(s.Medium),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					ui.Icon(func() *ui.SVG {
						if state.NearbyExpanded.Get() {
							return IconChevronUp
						}
						return IconChevronDown
					}).Style(
						s.Width(14), s.Height(14), s.Shrink(0),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})
			ui.Show(state.NearbyExpanded, func() { nearbyContextList(state) })
		})
}

func nearbyContextList(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(8)).
		Children(func() {
			ui.For(state.NearbyContext, func(e clip.ContextEntry) int64 { return e.Item.ID }, func(e clip.ContextEntry) {
				nearbyContextRow(state, e)
			})
		})
}

/**
 * nearbyContextRow 渲染单条关联记录：相对时间、来源与类型、摘要与复制入口，点击在速览中打开。
 * 安全模糊开启时摘要与无障碍名称都不含正文。
 */
func nearbyContextRow(state *PanelState, initial clip.ContextEntry) {
	itemID := initial.Item.ID
	// 关联内容可以在速览里就地编辑，摘要按 ID 读取最新副本。
	live := func() domain.ClipItem {
		entries := state.NearbyContext.Get()
		if i := slices.IndexFunc(entries, func(e clip.ContextEntry) bool { return e.Item.ID == itemID }); i >= 0 {
			return entries[i].Item
		}
		return initial.Item
	}
	current := ui.NewMemo(func() bool {
		cur := state.QuickLookItem.Get()
		return cur != nil && cur.ID == itemID
	})
	c := ui.Current()

	ui.ButtonBase().
		Label(func() string {
			return locales.NearbyOpenLabel(int(itemID), initial.RelativeLabel(), initial.Item.ContentType.Label())
		}).
		OnClick(func() { state.OpenNearbyItem(ui.Untrack(live)) }).
		Style(
			s.Width(s.Fill),
			s.Direction(s.Vertical),
			s.Align(s.Stretch),
			s.Padding(10),
			s.Radius(12),
			s.Gap(4),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := state.Theme.Get()
				if current.Get() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).
				Children(func() {
					ui.Text(initial.RelativeLabel).Style(
						sansFontAttr(),
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
					borderlessIconButton(state, IconCopy, 13, func() string { return locales.NearbyCopyLabel(int(itemID)) }, nil, func() {
						state.CopyItem(c, ui.Untrack(live))
					}).Style(s.Width(22), s.Height(22), s.Shrink(0), s.Radius(7))
				})
			ui.Text(func() string {
				return displaySourceName(initial.Item) + theme.MetaSeparator + initial.Item.ContentType.Label()
			}).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			ui.Text(func() string {
				if state.SafeBlurEnabled.Get() {
					return locales.NearbyBlurred()
				}
				return nearbyExcerpt(live())
			}).Style(
				sansFontAttr(),
				s.Width(s.Fill),
				s.FontSize(12),
				s.LineHeight(1.4),
				s.MaxLines(2),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})
}

/**
 * nearbyExcerpt 生成关联记录的单段摘要：有正文时取正文并合并空白，图片与空内容退回标题。
 */
func nearbyExcerpt(item domain.ClipItem) string {
	if item.ContentType != domain.ContentTypeImage {
		if text := strings.Join(strings.Fields(truncateRunes(item.ContentText, 400)), " "); text != "" {
			return truncateRunes(text, 80)
		}
	}
	return displayItemTitle(item)
}

/**
 * quickLookReturnBar 在查看关联记录时给出返回原图的入口。
 */
func quickLookReturnBar(state *PanelState) {
	ui.Show(func() bool { return state.quickLookOrigin.Get() != nil }, func() {
		ui.Row().
			Style(s.Width(s.Fill), s.Justify(s.Start), s.Shrink(0)).
			Children(func() {
				ui.ButtonBase().
					Label(locales.NearbyBack).
					OnClick(func() { state.ReturnToQuickLookOrigin() }).
					Style(
						s.Padding(6, 12, 6, 8),
						s.Radius(10),
						s.Gap(4),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() {
						renderSVGIcon(IconChevronLeft, 13, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
						ui.Text(locales.NearbyBack).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Semibold),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					})
			})
	})
}

/**
 * nearbyBlurBlock 在安全模糊期间替代关联记录的正文。
 */
func nearbyBlurBlock(state *PanelState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.MinHeight(92),
			s.Radius(12),
			s.Padding(14),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(locales.NearbyBlurred).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)
		})
}
