/**
 * @file internal/ui/settings_notice.go
 * @description 设置界面内的操作结果提示。它固定在设置标题下方，不随表单滚动，内置设置页与独立设置窗各渲染一份。
 */
package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * SettingsNotice 为一次设置操作的结果。
 */
type SettingsNotice struct {
	Text string
	/** Failed 为 true 时以警示色展示。 */
	Failed bool
}

/**
 * settingsNoticeBar 渲染设置标题下方的操作结果，长文案自动换行，由用户收起或被下一条结果取代。
 * @param marginY 上下外边距，容器已有行距时为 0。
 */
func settingsNoticeBar(state *PanelState, marginY float32) {
	pick := func(normal, failed func(theme.Theme) theme.RGBA) func() s.Color {
		return bindThemeColor(state, func(t theme.Theme) theme.RGBA {
			if state.SettingsNotice.Get().Failed {
				return failed(t)
			}
			return normal(t)
		})
	}
	fg := pick(func(t theme.Theme) theme.RGBA { return t.AccentText }, func(t theme.Theme) theme.RGBA { return t.StatusDanger })
	ui.Show(func() bool { return state.SettingsNotice.Get().Text != "" }, func() {
		ui.Row().
			Label(locales.SettingsNoticeLabel).
			Style(
				s.Width(s.Fill), s.Shrink(0), s.Margin(marginY, 0), s.Padding(7, 12), s.Radius(10), s.Align(s.Center), s.Gap(8),
				s.Background(pick(func(t theme.Theme) theme.RGBA { return t.FocusedCardBg }, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
			).
			Children(func() {
				ui.Show(func() bool { return state.SettingsNotice.Get().Failed }, func() {
					renderSVGIcon(IconAlertTriangle, 14, fg)
				}, func() {
					renderSVGIcon(IconCheckCircle, 14, fg)
				})
				ui.Text(func() string { return state.SettingsNotice.Get().Text }).Style(
					sansFontAttr(), s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.LineHeight(1.4),
					s.TextColor(fg),
				)
				ui.ButtonBase().
					Label(locales.SettingsNoticeDismiss).
					OnClick(state.ClearToast).
					Style(
						s.Padding(4), s.Radius(8), s.Shrink(0), s.Cursor(s.CursorPointer),
						s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() { renderSVGIcon(IconClose, 12, fg) })
			})
	})
}
