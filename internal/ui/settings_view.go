package ui

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * PreferencesView 返回独立偏好设置窗口的完整 MyGo 原生视图构建函数。
 * 可单独挂载至 macOS 偏好设置窗口，或直接用于 ui.NewTester 单元测试。
 * @param state 主面板共享状态模型。
 * @returns 偏好设置视图构造函数。
 */
func PreferencesView(state *PanelState) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		ui.Themed(func() *ui.Theme {
			return state.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(16),
				sansFontAttr(),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.PanelGlass })),
			).
			Children(func() {
				SettingsContent(state, false)
			})
	}
}

/**
 * SettingsOverlay 在主面板内部以无边框毛玻璃浮层形式展示偏好设置界面。
 * @param state 主面板状态模型。
 */
func SettingsOverlay(state *PanelState) {
	ui.Show(state.SettingsOpen, func() {
		ui.Overlay(func() {
			ui.Column().
				OnClick(func() {
					state.CloseSettings()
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
									s.MaxWidth(760),
									s.Height(520),
									s.Background(t.PanelGlass.WithAlpha(0.96).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(20),
									s.Gap(12),
									s.Overflow(s.Clip),
								)
							}),
							bindPanelShadow(state),
						).
						Children(func() {
							SettingsContent(state, true)
						})
				})
		})
	})
}

/**
 * SettingsContent 渲染左侧精简导航 + 右侧无边框表单的偏好设置主体内容。
 * @param state 主面板状态模型。
 * @param showClose 为 true 时在右上角渲染“关闭设置”按钮（用于浮层模式）。
 */
func SettingsContent(state *PanelState, showClose bool) {
	// 顶部标题栏。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).
		Children(func() {
			ui.Text("偏好设置").Style(
				sansFontAttr(),
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			if showClose {
				ui.ButtonBase().
					Label("关闭设置").
					OnClick(func() {
						state.CloseSettings()
					}).
					Style(
						s.Padding(4, 8),
						s.Radius(8),
						s.Gap(4),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.Background(s.Transparent),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() {
						renderSVGIcon(IconClose, 13, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
						ui.Text("关闭设置").Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					})
			}
		})

	// 双栏无边框主体（顶对齐，左侧导航撑满高度）。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Align(s.Start),
			s.Gap(16),
			s.Overflow(s.Clip),
		).
		Children(func() {
			// 左侧精简导航栏。
			settingsSidebar(state)

			// 右侧无边框滚动表单区域。
			ui.ScrollView().
				Style(
					s.Grow(1),
					s.Height(s.Fill),
					s.Padding(4, 6),
				).
				Children(func() {
					ui.DynamicOn(func() SettingsTab {
						return state.SettingsTab.Get()
					}, func(tab SettingsTab) {
						switch tab {
						case SettingsTabCapture:
							settingsCaptureTab(state)
						case SettingsTabClipboard:
							settingsClipboardTab(state)
						case SettingsTabPrivacy:
							settingsPrivacyTab(state)
						case SettingsTabShortcuts:
							settingsShortcutsTab(state)
						default:
							settingsGeneralTab(state)
						}
					})
				})
		})
}

/**
 * settingsSidebar 渲染偏好设置左侧 5 分页无边框导航列表。
 */
func settingsSidebar(state *PanelState) {
	tabs := []struct {
		id    SettingsTab
		label string
	}{
		{SettingsTabGeneral, "通用"},
		{SettingsTabCapture, "截图与保存"},
		{SettingsTabClipboard, "剪切板与外观"},
		{SettingsTabPrivacy, "隐私与安全"},
		{SettingsTabShortcuts, "快捷键与关于"},
	}

	ui.Column().
		Style(
			s.Width(156),
			s.Height(s.Fill),
			s.Padding(8),
			s.Radius(14),
			s.Gap(4),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			for _, tb := range tabs {
				tabItem := tb
				active := ui.NewMemo(func() bool {
					return state.SettingsTab.Get() == tabItem.id
				})
				ui.ButtonBase().
					Label(tabItem.label).
					OnClick(func() {
						state.SettingsTab.Set(tabItem.id)
					}).
					Style(
						s.Width(s.Fill),
						s.Justify(s.Start),
						s.Padding(8, 12),
						s.Radius(10),
						s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							t := state.Theme.Get()
							if active.Get() {
								return t.FocusedCardBg.ToStyleColor()
							}
							return s.Transparent
						}),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() {
						ui.Text(tabItem.label).Style(
							s.FontSize(12),
							s.FontWeight(func() s.Weight {
								if active.Get() {
									return s.Semibold
								}
								return s.Medium
							}),
							s.TextColor(func() s.Color {
								t := state.Theme.Get()
								if active.Get() {
									return t.AccentText.ToStyleColor()
								}
								return t.TextSecondary.ToStyleColor()
							}),
						)
					})
			}
		})
}

/**
 * settingsGeneralTab 渲染“通用”分页：开机自启动、外观模式、4 套主题色卡预览切换与隐藏状态栏图标。
 */
func settingsGeneralTab(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			// 开机自启动开关。
			settingsToggleRow(
				state,
				"开机自启动",
				"登录 macOS 后自动在后台静默启动（SMAppService）",
				func() bool { return state.Settings.Get().LaunchAtLogin },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.LaunchAtLogin = !cfg.LaunchAtLogin
					})
				},
			)

			// 外观模式分段切换。
			settingsSectionBlock(state, "外观模式", "默认跟随系统浅色与深色切换，也可手动锁定", func() {
				modes := []struct {
					mode  domain.AppearanceMode
					label string
				}{
					{domain.AppearanceModeSystem, "跟随系统"},
					{domain.AppearanceModeLight, "浅色"},
					{domain.AppearanceModeDark, "深色"},
				}
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						for _, m := range modes {
							item := m
							borderlessPillButton(state, item.label, func() bool {
								return state.Settings.Get().AppearanceMode == item.mode
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.AppearanceMode = item.mode
								})
							})
						}
					})
			})

			// 4 套主题色卡预览切换（暖玉琥珀 / 烟熏琥珀 / 冰雾静蓝 / 松墨青灰）。
			settingsSectionBlock(state, "主题色卡", "四套无边框毛玻璃语义主题，点击立即生效", func() {
				ui.Box().
					Style(
						s.Width(s.Fill),
						s.Columns(s.Repeat(2, s.Fr(1))),
						s.Gap(10),
					).
					Children(func() {
						for _, th := range theme.AllThemes() {
							themeSwatchCard(state, th)
						}
					})
			})

			// 隐藏状态栏图标开关（附带唤醒提示）。
			settingsToggleRow(
				state,
				"隐藏状态栏图标",
				"隐藏后可通过全局快捷键 ⌘⇧V 随时呼出剪切板主面板与设置",
				func() bool { return state.Settings.Get().HideStatusBarIcon },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.HideStatusBarIcon = !cfg.HideStatusBarIcon
					})
				},
			)
		})
}

/**
 * themeSwatchCard 渲染单个主题微缩预览色卡（展示底色、主焦点色块与 5 级色阶）。
 */
func themeSwatchCard(state *PanelState, preview theme.Theme) {
	isCurrent := ui.NewMemo(func() bool {
		return state.Theme.Get().ID == preview.ID
	})

	ui.ButtonBase().
		Label(preview.Name).
		OnClick(func() {
			state.ApplyThemePreset(preview.Pack, preview.Dark)
		}).
		Style(
			s.Direction(s.Vertical),
			s.Align(s.Stretch),
			s.Width(s.Fill),
			s.Padding(10),
			s.Radius(12),
			s.Gap(8),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if isCurrent.Get() {
					return state.Theme.Get().FocusedCardBg.ToStyleColor()
				}
				return state.Theme.Get().CardDefault.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			// 微缩色卡条：展示该主题底色与 5 级色阶（数据色块而非硬编码当前 UI 主题色）。
			ui.Row().
				Style(
					s.Width(s.Fill),
					s.Height(26),
					s.Padding(4),
					s.Radius(8),
					s.Gap(4),
					s.Background(preview.Background.ToStyleColor()),
				).
				Children(func() {
					for _, stop := range preview.Scale {
						ui.Box().Style(
							s.Grow(1),
							s.Height(18),
							s.Radius(4),
							s.Background(stop.ToStyleColor()),
						)
					}
				})

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
				Children(func() {
					ui.Text(preview.Name).Style(
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					ui.Text(func() string {
						if isCurrent.Get() {
							return "当前使用"
						}
						if preview.Dark {
							return "深色"
						}
						return "浅色"
					}).Style(
						s.FontSize(11),
						s.TextColor(func() s.Color {
							t := state.Theme.Get()
							if isCurrent.Get() {
								return t.AccentText.ToStyleColor()
							}
							return t.TextSubtle.ToStyleColor()
						}),
					)
				})
		})
}

/**
 * settingsCaptureTab 渲染“截图与保存”分页：自动保存、图片格式、默认保存目录、手动保存方式、
 * 截图自动隐藏主面板、贴图跨全屏空间与二维码自动打开链接控制。
 */
func settingsCaptureTab(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsToggleRow(
				state,
				"复制截图后自动保存",
				"截图写入系统剪贴板并入史时，同时自动落盘一份图片到默认保存目录",
				func() bool { return state.Settings.Get().AutoSaveScreenshot },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.AutoSaveScreenshot = !cfg.AutoSaveScreenshot
					})
				},
			)

			settingsSectionBlock(state, "默认保存格式", "用于自动保存与手动导出截图时的图像编码格式", func() {
				formats := []struct {
					val   domain.ImageFormat
					label string
				}{
					{domain.ImageFormatPNG, ".png"},
					{domain.ImageFormatJPG, ".jpg"},
				}
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						for _, f := range formats {
							item := f
							borderlessPillButton(state, item.label, func() bool {
								return state.Settings.Get().ScreenshotFormat == item.val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.ScreenshotFormat = item.val
								})
							})
						}
					})
			})

			settingsSectionBlock(state, "默认保存目录", "截图自动保存与固定目录手动保存时写入的本地路径", func() {
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(8, 12),
						s.Radius(10),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(10),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
					).
					Children(func() {
						ui.Text(func() string {
							return shortenDisplayPath(state.Settings.Get().EffectiveScreenshotSaveDir())
						}).Style(
							s.Grow(1),
							s.FontSize(12),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)

						borderlessPillButton(state, "选择目录", func() bool { return true }, func() {
							if state.Actions.OnChooseScreenshotSaveDir != nil {
								state.Actions.OnChooseScreenshotSaveDir()
							} else {
								state.ShowToast("当前环境暂未绑定目录选择器")
							}
						})
					})
			})

			settingsSectionBlock(state, "手动保存方式", "在截图画布按 S 或点击保存按钮时的路径选择策略", func() {
				modes := []struct {
					val   domain.ManualSaveMode
					label string
				}{
					{domain.ManualSaveFixedDir, "固定目录"},
					{domain.ManualSaveAskEachTime, "每次询问"},
				}
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						for _, m := range modes {
							item := m
							borderlessPillButton(state, item.label, func() bool {
								return state.Settings.Get().ManualSaveMode == item.val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.ManualSaveMode = item.val
								})
							})
						}
					})
			})

			settingsToggleRow(
				state,
				"截图时自动隐藏主面板",
				"发起区域截图、延时截图或重复选区时自动隐藏剪切板主面板避免遮挡画面",
				func() bool { return state.Settings.Get().HidePanelOnCapture },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.HidePanelOnCapture = !cfg.HidePanelOnCapture
					})
				},
			)

			settingsToggleRow(
				state,
				"桌面贴图跨全屏空间显示",
				"开启后悬浮贴图窗口可随桌面切换并显示在全屏应用空间之上",
				func() bool { return state.Settings.Get().PinAcrossSpaces },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.PinAcrossSpaces = !cfg.PinAcrossSpaces
					})
				},
			)

			settingsToggleRow(
				state,
				"二维码识别后自动打开链接",
				"默认关闭以防误跳转；开启后仅自动打开合法的 http / https 网址",
				func() bool { return state.Settings.Get().QRCodeAutoOpenURL },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.QRCodeAutoOpenURL = !cfg.QRCodeAutoOpenURL
					})
				},
			)
		})
}

/**
 * settingsClipboardTab 渲染“剪切板与外观”分页：边缘吸附、居中复位、不透明度、保留策略、粘贴策略与强制纯文本应用名单。
 */
func settingsClipboardTab(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsToggleRow(
				state,
				"边缘自动吸附",
				"拖动主面板靠近屏幕四边 24px 热区时自动贴边并切换画廊/抽屉排版",
				func() bool { return state.Settings.Get().EdgeSnapEnabled },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.EdgeSnapEnabled = !cfg.EdgeSnapEnabled
					})
				},
			)

			// 复位居中与面板不透明度调节（50%~100%）。
			settingsSectionBlock(state, "窗口位置与面板不透明度", "支持 50% 至 100% 毛玻璃背景不透明度调节", func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(8)).
					Children(func() {
						ui.Text(func() string {
							return fmt.Sprintf("当前不透明度 %d%%", state.Settings.Get().PanelOpacity)
						}).Style(
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)

						borderlessPillButton(state, "复位主面板居中", nil, func() {
							state.ResetCenter()
						})
					})

				ui.Row().
					Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
					Children(func() {
						borderlessPillButton(state, "-5%", nil, func() {
							state.UpdateSettings(func(cfg *domain.AppSettings) {
								cfg.PanelOpacity -= 5
							})
						})
						for _, pct := range []int{50, 70, 88, 100} {
							val := pct
							borderlessPillButton(state, fmt.Sprintf("%d%%", val), func() bool {
								return state.Settings.Get().PanelOpacity == val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.PanelOpacity = val
								})
							})
						}
						borderlessPillButton(state, "+5%", nil, func() {
							state.UpdateSettings(func(cfg *domain.AppSettings) {
								cfg.PanelOpacity += 5
							})
						})
					})
			})

			// 历史条数上限与保留天数上限。
			settingsSectionBlock(state, "历史保留上限", "已置顶与已归入分组的条目不受自动清理影响", func() {
				counts := []struct {
					val   domain.RetentionCount
					label string
				}{
					{domain.RetentionCount300, "300 条"},
					{domain.RetentionCount1000, "1000 条"},
					{domain.RetentionCount5000, "5000 条"},
					{domain.RetentionCountUnlimited, "无限制"},
				}
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, c := range counts {
							item := c
							borderlessPillButton(state, item.label, func() bool {
								return state.Settings.Get().RetentionCount == item.val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.RetentionCount = item.val
								})
							})
						}
					})

				days := []struct {
					val   domain.RetentionDays
					label string
				}{
					{domain.RetentionDays7, "7 天"},
					{domain.RetentionDays30, "30 天"},
					{domain.RetentionDays90, "90 天"},
					{domain.RetentionDays365, "1 年"},
					{domain.RetentionDaysForever, "永久"},
				}
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, d := range days {
							item := d
							borderlessPillButton(state, item.label, func() bool {
								return state.Settings.Get().RetentionDays == item.val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.RetentionDays = item.val
								})
							})
						}
					})
			})

			// 粘贴策略开关。
			settingsToggleRow(
				state,
				"直接粘贴",
				"选中条目后自动隐藏面板并模拟 ⌘V 粘贴至原焦点应用（缺少权限时降级为复制）",
				func() bool { return state.Settings.Get().PasteMode == domain.PasteModeDirect },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						if cfg.PasteMode == domain.PasteModeDirect {
							cfg.PasteMode = domain.PasteModeCopyOnly
						} else {
							cfg.PasteMode = domain.PasteModeDirect
						}
					})
				},
			)

			settingsToggleRow(
				state,
				"默认纯文本粘贴",
				"全局剥离富文本与网页样式，仅输出纯文本内容",
				func() bool { return state.Settings.Get().DefaultPlainText },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.DefaultPlainText = !cfg.DefaultPlainText
					})
				},
			)

			// 强制纯文本目标应用名单增删。
			settingsBundleListBlock(
				state,
				"强制纯文本目标应用名单",
				"向以下应用粘贴富文本时自动剥离样式",
				state.NewForcePlainBundleDraft,
				"输入目标应用 Bundle ID…",
				"纯文本应用输入",
				"添加纯文本应用",
				"移除纯文本",
				func() []string { return state.Settings.Get().ForcePlainTextBundles },
				func(bundleID string) {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.ForcePlainTextBundles = append([]string{bundleID}, cfg.ForcePlainTextBundles...)
					})
				},
				func(bundleID string) {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						next := make([]string, 0, len(cfg.ForcePlainTextBundles))
						for _, b := range cfg.ForcePlainTextBundles {
							if !strings.EqualFold(b, bundleID) {
								next = append(next, b)
							}
						}
						cfg.ForcePlainTextBundles = next
					})
				},
			)
		})
}

/**
 * settingsPrivacyTab 渲染“隐私与安全”分页：敏感凭证销毁时长、安全模糊开关与忽略应用名单增删。
 */
func settingsPrivacyTab(state *PanelState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsSectionBlock(state, "敏感凭证自动销毁时长", "本地识别私钥、API 密钥、JWT、身份证与银行卡号，到期后彻底清除", func() {
				ttls := []struct {
					val   domain.SecretTTLSeconds
					label string
				}{
					{domain.SecretTTL30, "30 秒"},
					{domain.SecretTTL90, "90 秒"},
					{domain.SecretTTL300, "5 分钟"},
					{domain.SecretTTLDisabled, "关闭销毁"},
				}
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, item := range ttls {
							ttlOpt := item
							borderlessPillButton(state, ttlOpt.label, func() bool {
								return state.Settings.Get().SecretTTLSeconds == ttlOpt.val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.SecretTTLSeconds = ttlOpt.val
								})
							})
						}
					})
			})

			settingsToggleRow(
				state,
				"安全模糊保护",
				"开启后立即遮挡所有卡片正文与敏感细节，适用于投屏与录屏场景",
				func() bool { return state.SafeBlurEnabled.Get() },
				func() {
					state.ToggleSafeBlur()
				},
			)

			settingsBundleListBlock(
				state,
				"忽略应用名单",
				"不收录来自以下密码管理器或隐私应用的剪贴板内容",
				state.NewIgnoredBundleDraft,
				"输入忽略应用 Bundle ID…",
				"忽略应用输入",
				"添加忽略应用",
				"移除忽略",
				func() []string { return state.Settings.Get().IgnoredBundleIDs },
				func(bundleID string) {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.IgnoredBundleIDs = append([]string{bundleID}, cfg.IgnoredBundleIDs...)
					})
				},
				func(bundleID string) {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						next := make([]string, 0, len(cfg.IgnoredBundleIDs))
						for _, b := range cfg.IgnoredBundleIDs {
							if !strings.EqualFold(b, bundleID) {
								next = append(next, b)
							}
						}
						cfg.IgnoredBundleIDs = next
					})
				},
			)
		})
}

/**
 * settingsShortcutsTab 渲染“快捷键与关于”分页：默认全局快捷键清单、权限按需引导入口与离线说明。
 */
func settingsShortcutsTab(state *PanelState) {
	actionNames := map[domain.ShortcutAction]string{
		domain.ShortcutCaptureRegion:    "区域截图",
		domain.ShortcutCaptureRepeat:    "重复上次区域截图",
		domain.ShortcutCaptureScroll:    "滚动长截图",
		domain.ShortcutCaptureOCR:       "截图并离线 OCR",
		domain.ShortcutTogglePanel:      "呼出 / 隐藏主面板",
		domain.ShortcutDirectPlainPaste: "无面板纯文本直贴",
		domain.ShortcutQuickList:        "光标极速列表",
		domain.ShortcutResetPanel:       "复位面板居中",
		domain.ShortcutPrevPinboard:     "上一个分组",
		domain.ShortcutNextPinboard:     "下一个分组",
	}

	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsSectionBlock(state, "全局快捷键", "遵循 Product.md 7.1 节默认键位编排", func() {
				ui.Box().
					Style(
						s.Width(s.Fill),
						s.Columns(s.Repeat(2, s.Fr(1))),
						s.Gap(6),
					).
					Children(func() {
						for _, act := range domain.AllShortcutActions() {
							action := act
							label := actionNames[action]
							if label == "" {
								label = string(action)
							}
							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Padding(6, 10),
									s.Radius(8),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
								).
								Children(func() {
									ui.Text(label).Style(
										s.FontSize(12),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
									)
									ui.Text(func() string {
										return state.Settings.Get().GlobalShortcuts[action]
									}).Style(
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						}
					})

				borderlessPillButton(state, "恢复默认快捷键", nil, func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.GlobalShortcuts = domain.DefaultGlobalShortcuts()
					})
					state.ShowToast("已恢复默认全局快捷键")
				})
			})

			settingsSectionBlock(state, "截图画布单键速查", "选区确定后可直接使用单键切换工具与输出动作", func() {
				canvasKeys := []struct {
					key  string
					desc string
				}{
					{"1", "矩形"},
					{"2", "椭圆"},
					{"3", "箭头"},
					{"4", "画笔"},
					{"5", "马赛克/模糊"},
					{"6", "文字"},
					{"7", "高亮"},
					{"8", "序号"},
					{"9", "吸管"},
					{"Q", "取色"},
					{"Shift", "切换 HEX/RGB"},
					{"R", "贴图"},
					{"S", "保存"},
					{"↵ / ⌘C", "复制"},
					{"⌘Z / ⌘⇧Z", "撤销重做"},
					{"Esc", "取消"},
				}
				ui.Box().
					Style(
						s.Width(s.Fill),
						s.Columns(s.Repeat(2, s.Fr(1))),
						s.Gap(6),
					).
					Children(func() {
						for _, item := range canvasKeys {
							entry := item
							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Padding(6, 10),
									s.Radius(8),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
								).
								Children(func() {
									ui.Text(entry.desc).Style(
										s.FontSize(12),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
									)
									ui.Text(entry.key).Style(
										monoFontAttr(),
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						}
					})
			})

			settingsSectionBlock(state, "系统权限与关于", "AmberClipper v0.1.0", func() {
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						borderlessPillButton(state, "打开本地数据目录", func() bool { return true }, func() {
							if state.Actions.OnOpenDataDir != nil {
								state.Actions.OnOpenDataDir()
							} else {
								state.ShowToast("当前环境暂未绑定数据目录打开动作")
							}
						})
						borderlessPillButton(state, "辅助功能权限引导", nil, func() {
							state.ShowPermissionGuide(PermissionGuideAccessibility)
						})
						borderlessPillButton(state, "屏幕录制权限引导", nil, func() {
							state.ShowPermissionGuide(PermissionGuideScreenRecording)
						})
					})
			})
		})
}

/**
 * settingsSectionBlock 渲染无边框微沉降设置分组容器。
 */
func settingsSectionBlock(state *PanelState, title, desc string, content func()) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(14),
			s.Radius(14),
			s.Gap(10),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Column().
				Style(s.Gap(2)).
				Children(func() {
					ui.Text(title).Style(
						s.FontSize(13),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					if desc != "" {
						ui.Text(desc).Style(
							s.FontSize(11),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					}
				})
			content()
		})
}

/**
 * settingsToggleRow 渲染单行无边框开关配置项（左侧说明 + 右侧扁平毛玻璃状态开关）。
 */
func settingsToggleRow(state *PanelState, title, desc string, checked func() bool, onToggle func()) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Padding(12, 14),
			s.Radius(14),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Column().
				Style(s.Grow(1), s.Gap(2)).
				Children(func() {
					ui.Text(title).Style(
						s.FontSize(13),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					ui.Text(desc).Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})

			ui.ButtonBase().
				Label(title).
				Role(ui.RoleSwitch).
				Checked(checked).
				OnClick(onToggle).
				Style(
					s.Padding(5, 12),
					s.Radius(9999),
					s.Cursor(s.CursorPointer),
					s.Background(func() s.Color {
						t := state.Theme.Get()
						if checked() {
							return t.AccentSwatch.ToStyleColor()
						}
						return t.CardDefault.ToStyleColor()
					}),
				).
				Children(func() {
					ui.Text(func() string {
						if checked() {
							return "已开启"
						}
						return "已关闭"
					}).Style(
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.TextColor(func() s.Color {
							t := state.Theme.Get()
							if checked() {
								return t.AccentSwatchText.ToStyleColor()
							}
							return t.TextSecondary.ToStyleColor()
						}),
					)
				})
		})
}

/**
 * settingsBundleListBlock 渲染 Bundle ID 名单的通用无边框增删编辑区块。
 */
func settingsBundleListBlock(
	state *PanelState,
	title, desc string,
	draft *ui.Signal[string],
	placeholder, inputLabel, addLabel, removePrefix string,
	listFn func() []string,
	onAdd func(string),
	onRemove func(string),
) {
	settingsSectionBlock(state, title, desc, func() {
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).
			Children(func() {
				inp := ui.TextInputBase(draft).
					Placeholder(placeholder).
					OnSubmit(func() {
						val := strings.TrimSpace(draft.Peek())
						if val == "" {
							return
						}
						onAdd(val)
						draft.Set("")
					})
				inp.Element.
					Label(inputLabel).
					Style(
						s.Grow(1),
						s.Padding(6, 10),
						s.Radius(10),
						s.FontSize(12),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						s.PlaceholderColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
					)

				borderlessPillButton(state, addLabel, func() bool { return true }, func() {
					val := strings.TrimSpace(draft.Peek())
					if val == "" {
						return
					}
					onAdd(val)
					draft.Set("")
				})
			})

		ui.Column().
			Style(s.Width(s.Fill), s.Gap(4)).
			Children(func() {
				ui.For(listFn, func(b string) string { return b }, func(bundle string) {
					bundleID := bundle
					ui.Row().
						Style(
							s.Width(s.Fill),
							s.Padding(6, 10),
							s.Radius(8),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
						).
						Children(func() {
							ui.Text(bundleID).Style(
								s.FontSize(12),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
							ui.ButtonBase().
								Label(removePrefix+" "+bundleID).
								OnClick(func() {
									onRemove(bundleID)
								}).
								Style(
									s.Padding(2, 8),
									s.Radius(6),
									s.Cursor(s.CursorPointer),
									s.Background(s.Transparent),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								).
								Children(func() {
									ui.Text("移除").Style(
										s.FontSize(11),
										s.FontWeight(s.Medium),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
									)
								})
						})
				})
			})
	})
}
