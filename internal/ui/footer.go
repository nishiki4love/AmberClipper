package ui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * FooterBar 渲染固定于主面板最底行的键盘流指令条（11px，无边框分割线，纯中点分隔）。
 * 左侧呈现核心键盘操作提示，右侧呈现当前记录数、隐私状态与“纯本地离线”标识。
 * @param state 主面板状态模型。
 */
func FooterBar(state *PanelState) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(6, 2, 0, 2),
			s.Gap(12),
			s.Wrap(true),
		).
		Children(func() {
			// 左侧键盘流提示（按键加粗为主文本色，说明为次级文本色）。
			ui.Row().
				Style(s.Align(s.Center), s.Wrap(true)).
				Children(func() {
					keyHint(state, "↵", "粘贴")
					metaDot(state)
					keyHint(state, "⇧↵", "纯文本")
					metaDot(state)
					keyHint(state, "空格", "速览")
					metaDot(state)
					keyHint(state, "⌘\\", "居中")
				})

			// 右侧状态与纯本地离线提示。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(0), s.Wrap(true)).
				Children(func() {
					ui.Show(state.SafeBlurEnabled, func() {
						ui.Row().
							Style(s.Align(s.Center)).
							Children(func() {
								ui.Text("安全模糊").Style(
									s.FontSize(11),
									s.FontWeight(s.Semibold),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
								metaDot(state)
							})
					})

					ui.Text(func() string {
						total := state.Total.Get()
						shown := len(state.Items.Get())
						if total > shown {
							return fmt.Sprintf("已显示 %d / %d 条", shown, total)
						}
						return fmt.Sprintf("共 %d 条", total)
					}).Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

					metaDot(state)

					ui.Text("纯本地离线").Style(
						s.FontSize(11),
						s.FontWeight(s.Medium),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
				})
		})
}

/**
 * keyHint 渲染单个“按键符号 + 动作名”紧凑键盘提示片段。
 */
func keyHint(state *PanelState, keyLabel, desc string) {
	ui.Row().
		Style(s.Align(s.Center), s.Gap(4)).
		Children(func() {
			ui.Text(keyLabel).Style(
				s.FontSize(11),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(desc).Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}
