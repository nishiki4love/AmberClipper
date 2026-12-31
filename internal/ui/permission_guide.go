package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * PermissionGuideOverlay 渲染系统权限按需引导的无边框毛玻璃浮层。
 * 仅在首次触发直接粘贴或截图且缺少对应权限时按需弹出，绝不在应用启动时集中弹窗打扰用户。
 * @param state 主面板状态模型。
 */
func PermissionGuideOverlay(state *PanelState) {
	ui.Show(func() bool {
		return state.PermissionGuideKind.Get() != PermissionGuideNone
	}, func() {
		ui.Overlay(func() {
			ui.Column().
				OnClick(func() {
					state.ClosePermissionGuide()
				}).
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(24),
					s.Background(bindBackdropScrim(state)),
				).
				Children(func() {
					ui.Column().
						OnClick(func() {}).
						Style(
							s.Dynamic(func() s.Attr {
								t := state.Theme.Get()
								return s.Of(
									s.Width(s.Fill),
									s.MaxWidth(460),
									s.Background(t.PanelGlass.WithAlpha(0.96).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(22),
									s.Gap(14),
								)
							}),
							bindPanelShadow(state),
						).
						Children(func() {
							PermissionGuideContent(state)
						})
				})
		})
	})
}

/**
 * PermissionGuideContent 根据当前 PermissionGuideKind 渲染“辅助功能”或“屏幕录制”的按需引导步骤与操作按钮。
 * @param state 主面板状态模型。
 */
func PermissionGuideContent(state *PanelState) {
	ui.DynamicOn(func() PermissionGuideKind {
		return state.PermissionGuideKind.Get()
	}, func(kind PermissionGuideKind) {
		switch kind {
		case PermissionGuideAccessibility:
			accessibilityGuideBody(state)
		case PermissionGuideScreenRecording:
			screenRecordingGuideBody(state)
		}
	})
}

/**
 * accessibilityGuideBody 渲染辅助功能权限按需引导（含直接粘贴平滑降级提示、前往系统设置与重新检测）。
 */
func accessibilityGuideBody(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(12)).
		Children(func() {
			ui.Text("需要「辅助功能」权限").Style(
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text("直接粘贴与自动滚动长截图需要模拟按键或滚轮事件。若暂不授权，直接粘贴将平滑降级为「选中即复制」，您可手动按 ⌘V 粘贴，不影响离线记录与搜索。").Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			permissionStepBox(state, []string{
				"1. 点击下方「前往系统设置」打开隐私与安全性中的辅助功能列表",
				"2. 勾选启用 AmberClipper 开关",
				"3. 返回本窗口并点击「重新检测」立即恢复直接粘贴",
			})

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Wrap(true)).
				Children(func() {
					borderlessPillButton(state, "暂不授权", nil, func() {
						state.ClosePermissionGuide()
						state.ShowToast("已保持选中即复制降级模式")
					})

					borderlessPillButton(state, "重新检测", nil, func() {
						granted := false
						if state.Actions.OnCheckAccessibility != nil {
							granted = state.Actions.OnCheckAccessibility()
						}
						if granted {
							state.ClosePermissionGuide()
							state.ShowToast("已检测到辅助功能权限，直接粘贴已恢复")
						} else {
							state.ShowToast("尚未检测到辅助功能权限，请确认已勾选 AmberClipper")
						}
					})

					borderlessPillButton(state, "前往系统设置", func() bool { return true }, func() {
						if state.Actions.OnOpenAccessibilitySettings != nil {
							state.Actions.OnOpenAccessibilitySettings()
						} else {
							state.ShowToast("正在打开系统设置：隐私与安全性 > 辅助功能")
						}
					})
				})
		})
}

/**
 * screenRecordingGuideBody 渲染屏幕录制权限按需引导（含纯本地离线承诺、前往系统设置与稍后再说）。
 */
func screenRecordingGuideBody(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(12)).
		Children(func() {
			ui.Text("需要「屏幕录制」权限").Style(
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text("区域截图、窗口吸附、实时取色与离线 OCR 需要读取本机屏幕画面。全部捕获与识别均在本地离线完成，绝不上传任何画面数据。").Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			permissionStepBox(state, []string{
				"1. 点击下方「前往系统设置」打开隐私与安全性中的屏幕录制列表",
				"2. 勾选启用 AmberClipper",
				"3. 按 macOS 提示重新打开应用即可使用全部截图与取色功能",
			})

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Wrap(true)).
				Children(func() {
					borderlessPillButton(state, "稍后再说", nil, func() {
						state.ClosePermissionGuide()
					})

					if state.Actions.OnCheckScreenRecording != nil {
						borderlessPillButton(state, "重新检测权限", nil, func() {
							if state.Actions.OnCheckScreenRecording() {
								state.ClosePermissionGuide()
								state.ShowToast("已检测到屏幕录制权限，截图与取色功能已就绪")
							} else {
								state.ShowToast("尚未检测到屏幕录制权限，请确认已勾选 AmberClipper")
							}
						})
					}

					if state.Actions.OnRequestScreenRecording != nil {
						borderlessPillButton(state, "请求屏幕录制权限", nil, func() {
							if state.Actions.OnRequestScreenRecording() {
								state.ClosePermissionGuide()
								state.ShowToast("已获取屏幕录制权限，截图与取色功能已就绪")
							} else {
								state.ShowToast("已发起屏幕录制权限请求，请在系统设置中勾选 AmberClipper")
							}
						})
					}

					borderlessPillButton(state, "前往系统设置", func() bool { return true }, func() {
						if state.Actions.OnOpenScreenRecordingSettings != nil {
							state.Actions.OnOpenScreenRecordingSettings()
						} else {
							state.ShowToast("正在打开系统设置：隐私与安全性 > 屏幕录制")
						}
					})
				})
		})
}

/**
 * permissionStepBox 渲染无边框微沉降权限操作步骤清单容器。
 */
func permissionStepBox(state *PanelState, steps []string) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(12, 14),
			s.Radius(12),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			for _, step := range steps {
				ui.Text(step).Style(
					s.FontSize(12),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
			}
		})
}
