package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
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
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(24),
					s.Background(bindBackdropScrim(state)),
				).
				Children(func() {
					// 模态浮层会屏蔽主面板的窗口快捷键，Esc 须在层内登记。
					ui.Shortcut(0, ui.KeyEscape, func() { state.HandleEscape() })
					ui.Column().
						OnClick(func() {}).
						Style(
							s.Dynamic(func() s.Attr {
								t := state.Theme.Get()
								return s.Of(
									s.Width(s.Fill),
									s.MaxWidth(460),
									s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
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
			ui.Text(locales.PermissionAccessibilityTitle).Style(
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text(locales.PermissionAccessibilityIntro).Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			permissionStepBox(state, []func() string{
				locales.PermissionAccessibilityStep1,
				locales.PermissionAccessibilityStep2,
				locales.PermissionAccessibilityStep3,
			})

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Wrap(true)).
				Children(func() {
					borderlessPillButton(state, locales.PermissionNotNow, nil, func() {
						state.ClosePermissionGuide()
						state.ShowToast(locales.PermissionCopyOnlyKept())
					})

					borderlessPillButton(state, locales.PermissionCheckAgain, nil, func() {
						granted := false
						if state.Actions.OnCheckAccessibility != nil {
							granted = state.Actions.OnCheckAccessibility()
						}
						if granted {
							state.ClosePermissionGuide()
							state.ShowToast(locales.PermissionAccessibilityGranted())
						} else {
							state.ShowToast(locales.PermissionAccessibilityMissing())
						}
					})

					borderlessPillButton(state, locales.PermissionOpenSettings, func() bool { return true }, func() {
						if state.Actions.OnOpenAccessibilitySettings != nil {
							state.Actions.OnOpenAccessibilitySettings()
						} else {
							state.ShowToast(locales.PermissionOpeningAccessibility())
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
			ui.Text(locales.PermissionScreenTitle).Style(
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text(locales.PermissionScreenIntro).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			permissionStepBox(state, []func() string{
				locales.PermissionScreenStep1,
				locales.PermissionScreenStep2,
				locales.PermissionScreenStep3,
			})

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Wrap(true)).
				Children(func() {
					borderlessPillButton(state, locales.PermissionLater, nil, func() {
						state.ClosePermissionGuide()
					})

					if state.Actions.OnCheckScreenRecording != nil {
						borderlessPillButton(state, locales.PermissionScreenCheckAgain, nil, func() {
							if state.Actions.OnCheckScreenRecording() {
								state.ClosePermissionGuide()
								state.ShowToast(locales.PermissionScreenGranted())
							} else {
								state.ShowToast(locales.PermissionScreenMissing())
							}
						})
					}

					if state.Actions.OnRequestScreenRecording != nil {
						borderlessPillButton(state, locales.PermissionScreenRequest, nil, func() {
							if state.Actions.OnRequestScreenRecording() {
								state.ClosePermissionGuide()
								state.ShowToast(locales.PermissionScreenAllowed())
							} else {
								state.ShowToast(locales.PermissionScreenRequested())
							}
						})
					}

					borderlessPillButton(state, locales.PermissionOpenSettings, func() bool { return true }, func() {
						if state.Actions.OnOpenScreenRecordingSettings != nil {
							state.Actions.OnOpenScreenRecordingSettings()
						} else {
							state.ShowToast(locales.PermissionOpeningScreen())
						}
					})
				})
		})
}

/**
 * permissionStepBox 渲染无边框微沉降权限操作步骤清单容器。
 */
func permissionStepBox(state *PanelState, steps []func() string) {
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
