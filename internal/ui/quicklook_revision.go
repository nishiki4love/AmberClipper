/**
 * @file internal/ui/quicklook_revision.go
 * @description 速览内容的版本跟踪。速览持有条目副本，同步可能随时换掉库里的内容：浏览时自动换成新版本，
 * 编辑时保留用户正在看的基线并提示，由上层在保存时核对基线，任何一方的内容都不会被静默覆盖。
 */
package ui

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * QuickLookChange 表示编辑期间库里的条目发生了什么变化。
 */
type QuickLookChange string

const (
	/** QuickLookUnchanged 表示编辑基线仍是最新内容。 */
	QuickLookUnchanged QuickLookChange = ""
	/** QuickLookUpdated 表示条目已有新版本。 */
	QuickLookUpdated QuickLookChange = "updated"
	/** QuickLookDeleted 表示条目已被删除。 */
	QuickLookDeleted QuickLookChange = "deleted"
)

/**
 * ItemLoader 按主键读取库里的最新条目。
 * @returns 条目不存在或已在回收站时返回 nil；ok 为 false 表示暂时无法读取，界面保持现状。
 */
type ItemLoader func(id int64) (item *domain.ClipItem, ok bool)

/**
 * SameClipContent 判断两份副本的内容是否一致。置顶、分组与复制时间等元数据不影响编辑，不参与比较。
 */
func SameClipContent(x, y domain.ClipItem) bool {
	return x.ContentType == y.ContentType && x.Title == y.Title && x.ContentText == y.ContentText &&
		x.RichHTML == y.RichHTML && x.ContentHash == y.ContentHash
}

/**
 * RefreshQuickLook 以库里的最新内容更新速览、返回入口与关联记录，须在 UI 线程调用。
 * 正在编辑时不替换基线，只记录变化；私密条目由锁定流程管理，不在这里处理。
 */
func (st *PanelState) RefreshQuickLook(load ItemLoader) {
	cur := st.QuickLookItem.Peek()
	if load == nil || cur == nil || !st.QuickLookOpen.Peek() {
		return
	}
	if origin := st.quickLookOrigin.Peek(); origin != nil && !origin.IsEncrypted {
		if latest, ok := load(origin.ID); ok && (latest == nil || !latest.IsEncrypted) {
			st.quickLookOrigin.Set(latest)
		}
	}
	if nearby := slices.Clone(st.NearbyContext.Peek()); len(nearby) > 0 {
		kept := nearby[:0]
		for _, e := range nearby {
			latest, ok := load(e.Item.ID)
			if ok && latest == nil {
				continue
			}
			if ok && !latest.IsEncrypted {
				e.Item = *latest
			}
			kept = append(kept, e)
		}
		st.NearbyContext.Set(kept)
	}
	if cur.IsEncrypted {
		return
	}
	latest, ok := load(cur.ID)
	if !ok || (latest != nil && latest.IsEncrypted) {
		return
	}
	switch {
	case !st.QuickLookEditMode.Peek():
		st.applyLatestQuickLook(latest)
	case latest == nil:
		st.quickLookLatest = nil
		st.QuickLookChange.Set(QuickLookDeleted)
	case SameClipContent(*cur, *latest):
		st.quickLookLatest = nil
		st.QuickLookChange.Set(QuickLookUnchanged)
	default:
		st.quickLookLatest = latest
		st.QuickLookChange.Set(QuickLookUpdated)
	}
}

/**
 * applyLatestQuickLook 让速览展示最新副本，nil 表示条目已经不在。查看关联记录时先回到原图。
 */
func (st *PanelState) applyLatestQuickLook(latest *domain.ClipItem) {
	if latest != nil {
		st.QuickLookItem.Set(latest)
		return
	}
	if !st.ReturnToQuickLookOrigin() {
		st.CloseQuickLook()
	}
}

/**
 * ReplaceQuickLookItem 在保存结果与界面的预期不同时替换速览内容，例如修改被另存为新记录。速览已经关闭或换到别的条目时忽略。
 * @param id 界面当前应当展示的条目主键。
 */
func (st *PanelState) ReplaceQuickLookItem(id int64, item domain.ClipItem) {
	if cur := st.QuickLookItem.Peek(); cur != nil && cur.ID == id && st.QuickLookOpen.Peek() {
		st.QuickLookItem.Set(&item)
	}
}

/**
 * ResumeQuickLookEdit 在保存失败后回到编辑态并放回用户输入，避免刚写的内容随失败一起消失。
 * @param base 编辑开始时的条目。
 */
func (st *PanelState) ResumeQuickLookEdit(base domain.ClipItem, title, content string) {
	if cur := st.QuickLookItem.Peek(); cur == nil || cur.ID != base.ID || !st.QuickLookOpen.Peek() {
		return
	}
	st.QuickLookItem.Set(&base)
	st.QuickLookDraftTitle.Set(title)
	st.QuickLookDraftContent.Set(content)
	st.QuickLookEditMode.Set(true)
}

/**
 * CancelQuickLookEdit 放弃编辑草稿。编辑期间到达的新版本此时才展示。
 */
func (st *PanelState) CancelQuickLookEdit() {
	if !st.QuickLookEditMode.Peek() {
		return
	}
	st.QuickLookEditMode.Set(false)
	change, latest := st.QuickLookChange.Peek(), st.quickLookLatest
	st.resetQuickLookChange()
	if change != QuickLookUnchanged {
		st.applyLatestQuickLook(latest)
	}
}

/**
 * parkQuickLookEdit 在面板隐藏时处理没有保存的编辑。普通条目的草稿原样保留，用户切去别处查资料再回来可以接着写；
 * 私密与敏感内容不能在面板隐藏后留在内存里，只能放弃，并说明原因。
 */
func (st *PanelState) parkQuickLookEdit() {
	item := st.QuickLookItem.Peek()
	if item == nil || !st.QuickLookEditMode.Peek() {
		return
	}
	changed := strings.TrimSpace(st.QuickLookDraftTitle.Peek()) != strings.TrimSpace(item.Title) || st.QuickLookDraftContent.Peek() != item.ContentText
	private := item.IsEncrypted || item.IsSecret
	if changed && !private {
		return
	}
	title, content := item.Title, item.ContentText
	st.CancelQuickLookEdit()
	if private {
		title, content = "", ""
	}
	st.QuickLookDraftTitle.Set(title)
	st.QuickLookDraftContent.Set(content)
	if changed {
		st.ShowToast(locales.QuicklookDraftDiscarded())
	}
}

func (st *PanelState) resetQuickLookChange() {
	st.quickLookLatest = nil
	st.QuickLookChange.Set(QuickLookUnchanged)
}

/**
 * quickLookChangeBar 在编辑期间说明条目已有变化，以及保存后会发生什么。
 */
func quickLookChangeBar(state *PanelState) {
	ui.Show(func() bool { return state.QuickLookChange.Get() != QuickLookUnchanged }, func() {
		ui.Row().
			Label(locales.QuicklookChangeLabel).
			Style(
				s.Width(s.Fill), s.Padding(8, 12), s.Radius(10), s.Align(s.Center), s.Gap(8),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
			).
			Children(func() {
				renderSVGIcon(IconAlertTriangle, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
				ui.Text(func() string {
					if state.QuickLookChange.Get() == QuickLookDeleted {
						return locales.QuicklookChangeDeleted()
					}
					return locales.QuicklookChangeUpdated()
				}).Style(
					sansFontAttr(), s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.LineHeight(1.4),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
				)
			})
	})
}
