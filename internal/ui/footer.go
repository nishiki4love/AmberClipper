/**
 * @file internal/ui/footer.go
 * @description 主面板底部键盘流指令条（11px，无边框分割线）。
 * 左侧为紧凑无中点提示组（项间距 16px）：↵ 粘贴、⇧↵ 纯文本、空格 速览、⌘T 文本工坊；
 * 右侧精简呈现有效运行状态（安全模糊与顺序队列/条目数），不堆砌冗余口号文案。
 */
package ui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * FooterBar 渲染固定于主面板最底行的键盘流指令条。
 * @param state 主面板状态模型。
 */
func FooterBar(state *PanelState) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(0, 4),
			s.Gap(12),
			s.Wrap(true),
		).
		Children(func() {
			// 左侧紧凑无分隔点键盘流提示组（项间距 16px，按键加粗为主文本色，动作名为次级灰）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(16), s.Wrap(true)).
				Children(func() {
					keyHint(state, "↵", "粘贴", true)
					keyHint(state, "⇧↵", "纯文本", true)
					keyHint(state, "空格", "速览", false)
					keyHint(state, "⌘T", "文本工坊", true)
				})

			// 右侧功能状态提示（仅展示安全模糊与顺序队列/历史计数，不展示多余说明文案）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(0), s.Wrap(true)).
				Children(func() {
					ui.Show(state.SafeBlurEnabled, func() {
						ui.Row().
							Style(s.Align(s.Center)).
							Children(func() {
								ui.Text("安全模糊").Style(
									sansFontAttr(),
									s.FontSize(11),
									s.FontWeight(s.Semibold),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
								metaDot(state)
							})
					})

					ui.Show(func() bool {
						return state.QueueCount.Get() > 0
					}, func() {
						ui.Text(func() string {
							return fmt.Sprintf("顺序队列 %d", state.QueueCount.Get())
						}).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					}, func() {
						ui.Text(func() string {
							total := state.Total.Get()
							shown := len(state.Items.Get())
							if total > shown {
								return fmt.Sprintf("已显示 %d / %d 条", shown, total)
							}
							return fmt.Sprintf("共 %d 条", total)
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
 * @param keyLabel 按键标识。
 * @param desc 动作名称。
 * @param useMono 是否对按键符号应用等宽字体栈。
 */
func keyHint(state *PanelState, keyLabel, desc string, useMono bool) {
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
