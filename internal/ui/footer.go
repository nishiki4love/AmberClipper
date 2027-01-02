/**
 * @file internal/ui/footer.go
 * @description 主面板底部键盘流指令条（11px，无边框分割线）。
 * 左侧为紧凑无中点提示组（项间距 16px）：↵ 粘贴、⇧↵ 纯文本、空格 速览、⌘T 文本工坊；
 * 右侧精简呈现有效运行状态（安全模糊与顺序队列/条目数），不堆砌冗余口号文案。
 */
package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * FooterBar 渲染固定于主面板最底行的键盘流指令条。
 * @param state 主面板状态模型。
 */
func FooterBar(state *PanelState) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.MinHeight(24),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(4, 4, 0, 4),
			s.Gap(12),
			s.Wrap(true),
		).
		Children(func() {
			// 左侧紧凑无分隔点键盘流提示组（项间距 16px，按键加粗为主文本色，动作名为次级灰）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(16), s.Wrap(true)).
				Children(func() {
					keyHint(state, func() string { return "↵" }, locales.FooterPaste, true)
					keyHint(state, func() string { return "⇧↵" }, locales.FooterPlainText, true)
					keyHint(state, locales.FooterSpaceKey, locales.FooterQuickLook, false)
					clickableKeyHint(state, "⌘T", locales.FooterTextWorkshop, true, func() {
						state.OpenTextWorkshopForSelected()
					})
				})

			// 右侧功能状态提示（安全模糊、24h 回收站入口与顺序队列/历史计数）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(0), s.Wrap(true)).
				Children(func() {
					ui.Show(state.SafeBlurEnabled, func() {
						ui.Row().
							Style(s.Align(s.Center)).
							Children(func() {
								ui.Text(locales.FooterPrivacyBlur).Style(
									sansFontAttr(),
									s.FontSize(11),
									s.FontWeight(s.Semibold),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
								metaDot(state)
							})
					})

					ui.Show(func() bool {
						return state.TrashCount.Get() > 0
					}, func() {
						ui.Row().
							Style(s.Align(s.Center)).
							Children(func() {
								ui.ButtonBase().
									Label(locales.FooterTrashLabel).
									OnClick(func() {
										if state.ViewMode.Peek() == PanelViewTrash {
											state.CloseTrashView()
										} else {
											state.OpenTrashView()
										}
									}).
									Style(
										s.Padding(2, 4),
										s.Radius(6),
										s.Cursor(s.CursorPointer),
										s.Background(s.Transparent),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									).
									Children(func() {
										ui.Text(func() string {
											return locales.FooterTrash(state.TrashCount.Get())
										}).Style(
											sansFontAttr(),
											s.FontSize(11),
											s.FontWeight(func() s.Weight {
												if state.ViewMode.Get() == PanelViewTrash {
													return s.Semibold
												}
												return s.Medium
											}),
											s.TextColor(func() s.Color {
												t := state.Theme.Get()
												if state.ViewMode.Get() == PanelViewTrash {
													return t.AccentText.ToStyleColor()
												}
												return t.TextSecondary.ToStyleColor()
											}),
										)
									})
								metaDot(state)
							})
					})

					ui.Show(func() bool {
						return state.QueueCount.Get() > 0
					}, func() {
						ui.ButtonBase().
							Label(locales.FooterQueueLabel).
							OnClick(func() {
								if state.Actions.OnToggleQueueCapsule != nil {
									state.Actions.OnToggleQueueCapsule()
								} else {
									state.ShowToast(locales.FooterQueueRemaining(state.QueueCount.Peek()))
								}
							}).
							Style(
								s.Padding(2, 4),
								s.Radius(6),
								s.Cursor(s.CursorPointer),
								s.Background(s.Transparent),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(func() string {
									return locales.FooterQueue(state.QueueCount.Get())
								}).Style(
									sansFontAttr(),
									s.FontSize(11),
									s.FontWeight(s.Medium),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
							})
					}, func() {
						ui.Text(func() string {
							total := state.Total.Get()
							shown := len(state.Items.Get())
							if total > shown {
								return locales.FooterShown(shown, total)
							}
							return locales.FooterTotal(total)
						}).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					})
				})
		})
}

/**
 * keyHint 渲染单个“按键符号 + 动作名”紧凑键盘提示片段。
 * @param state 主面板状态模型。
 * @param keyLabel 返回按键标识，空格键的名称随语言变化。
 * @param desc 返回动作名称，传入函数使其随语言切换更新。
 * @param useMono 是否对按键符号应用等宽字体栈。
 */
func keyHint(state *PanelState, keyLabel, desc func() string, useMono bool) {
	fontAttr := sansFontAttr()
	if useMono {
		fontAttr = monoFontAttr()
	}
	ui.Row().
		Style(s.Align(s.Center), s.Gap(4)).
		Children(func() {
			ui.Text(keyLabel).Style(
				fontAttr,
				s.FontSize(11),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(desc).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

/**
 * clickableKeyHint 渲染支持鼠标点击触发的紧凑键盘提示按钮（例如底栏「⌘T 文本工坊」）。
 */
func clickableKeyHint(state *PanelState, keyLabel string, desc func() string, useMono bool, onClick func()) {
	fontAttr := sansFontAttr()
	if useMono {
		fontAttr = monoFontAttr()
	}
	ui.ButtonBase().
		Label(desc).
		OnClick(onClick).
		Style(
			s.Padding(2, 4),
			s.Radius(6),
			s.Align(s.Center),
			s.Gap(4),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(keyLabel).Style(
				fontAttr,
				s.FontSize(11),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(desc).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}
