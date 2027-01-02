package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/appinfo"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/** settingsInputMinWidth 保证名单输入框至少能看清一段内容，放不下时右侧按钮换到下一行。 */
const settingsInputMinWidth = 180

/**
 * PreferencesView 返回独立偏好设置窗口的完整 MyGo 原生视图构建函数。
 * 可单独挂载至 macOS 偏好设置窗口，或直接用于 ui.NewTester 单元测试。
 * @param state 主面板共享状态模型。
 * @returns 偏好设置视图构造函数。
 */
func PreferencesView(state *PanelState) func() {
	return PreferencesViewWithBatch3(state, state.Batch3)
}

/**
 * PreferencesViewWithBatch3 返回挂载了批次 3 设置区块（会议保护名单、加密私密分组与离线 OCR 模型管理）的独立设置视图。
 */
func PreferencesViewWithBatch3(state *PanelState, b3 *Batch3SettingsState) func() {
	return func() {
		onLanguageSwitch(state.clearStaleToast)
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
				SettingsContentWithBatch3(state, b3, false)
				// 独立设置窗里点「口令管理」时主面板可能是隐藏的，弹窗需要在本窗口内可见。
				if state.VaultModal != nil {
					VaultModalOverlay(state.VaultModal)
				}
				// 配对请求可能在只打开设置窗时到来。
				SyncPairingOverlay(state)
				// 迁移期间设置窗同样要锁定，移除旧数据的二次确认盖在它上面。
				StorageMigrationOverlay(state.StorageMigration)
				if state.ConfirmDialog != nil {
					ConfirmDialogOverlay(state.ConfirmDialog)
				}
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
			compact := compactWindow()
			pad := func(regular, narrow float32) func() float32 {
				return func() float32 {
					if compact.Get() {
						return narrow
					}
					return regular
				}
			}
			ui.Column().
				OnClick(func() {
					state.CloseSettings()
				}).
				// 焦点移入浮层，否则在设置页打字会落进被遮住的搜索框。
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(pad(24, 12)),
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
									s.MaxWidth(760),
									s.Height(520),
									s.MaxHeight(s.Fill),
									s.Background(t.PanelGlass.WithAlpha(0.96).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(pad(20, 14)()),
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
	SettingsContentWithBatch3(state, state.Batch3, showClose)
}

/**
 * SettingsContentWithBatch3 渲染左侧精简导航 + 右侧无边框表单（可选挂载批次 3 配置区块）。
 */
func SettingsContentWithBatch3(state *PanelState, b3 *Batch3SettingsState, showClose bool) {
	// 顶部标题栏。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).
		Children(func() {
			ui.Text(locales.SettingsTitle).Style(
				sansFontAttr(),
				s.FontSize(16),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			if showClose {
				ui.ButtonBase().
					Label(locales.SettingsClose).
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
						ui.Text(locales.SettingsClose).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					})
			}
		})

	// 操作结果固定在表单之外，滚动到任何位置都能看到。
	noticeMargin := float32(0)
	if !showClose {
		// 独立设置窗的容器没有行距，由提示条自己留出上下间隔。
		noticeMargin = 10
	}
	settingsNoticeBar(state, noticeMargin)

	// 双栏无边框主体（顶对齐，左侧导航撑满高度）。抽屉态宽度不足以并排，导航改到表单上方。
	compact := compactWindow()
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Dynamic(func() s.Attr {
				if compact.Get() {
					return s.Of(s.Direction(s.Vertical), s.Align(s.Stretch), s.Gap(10))
				}
				return s.Of(s.Align(s.Start), s.Gap(16))
			}),
			s.Overflow(s.Clip),
		).
		Children(func() {
			// 精简导航栏。
			settingsSidebar(state, compact)

			// 右侧无边框滚动表单区域。
			ui.ScrollView().
				Style(
					s.Grow(1),
					s.MinWidth(0),
					s.MinHeight(0),
					s.Padding(4, 6),
					s.Dynamic(func() s.Attr {
						if compact.Get() {
							return s.Of(s.Width(s.Fill))
						}
						return s.Of(s.Height(s.Fill))
					}),
				).
				Children(func() {
					ui.DynamicOn(func() SettingsTab {
						return state.SettingsTab.Get()
					}, func(tab SettingsTab) {
						switch tab {
						case SettingsTabCapture:
							settingsCaptureTab(state, b3)
						case SettingsTabClipboard:
							settingsClipboardTab(state)
						case SettingsTabPrivacy:
							settingsPrivacyTab(state, b3)
						case SettingsTabSync:
							settingsSyncTab(state)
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
 * settingsSidebar 渲染偏好设置 6 分页无边框导航：常规宽度为左侧竖列，窄窗为顶部可换行的横排。
 */
func settingsSidebar(state *PanelState, compact *ui.Memo[bool]) {
	tabs := []struct {
		id    SettingsTab
		label func() string
	}{
		{SettingsTabGeneral, locales.SettingsTabGeneral},
		{SettingsTabCapture, locales.SettingsTabCapture},
		{SettingsTabClipboard, locales.SettingsTabClipboard},
		{SettingsTabPrivacy, locales.SettingsTabPrivacy},
		{SettingsTabSync, locales.SettingsTabSync},
		{SettingsTabShortcuts, locales.SettingsTabShortcuts},
	}

	ui.Column().
		Style(
			s.Dynamic(func() s.Attr {
				if compact.Get() {
					return s.Of(s.Width(s.Fill), s.Direction(s.Horizontal), s.Wrap(true), s.Padding(6), s.Shrink(0))
				}
				return s.Of(s.Width(156), s.Height(s.Fill), s.Padding(8), s.Shrink(0))
			}),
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
						// 上一页的操作结果与新页面无关。
						state.SettingsNotice.Set(SettingsNotice{})
						state.SettingsTab.Set(tabItem.id)
					}).
					Style(
						s.Dynamic(func() s.Attr {
							if compact.Get() {
								return s.Of(s.Padding(5, 8))
							}
							return s.Of(s.Width(s.Fill), s.Padding(8, 12))
						}),
						s.Justify(s.Start),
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
				locales.SettingsLaunchAtLogin,
				locales.SettingsLaunchAtLoginHint,
				func() bool { return state.Settings.Get().LaunchAtLogin },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.LaunchAtLogin = !cfg.LaunchAtLogin
					})
				},
			)

			// 外观模式分段切换。
			settingsSectionBlock(state, locales.SettingsAppearance, locales.SettingsAppearanceHint, func() {
				modes := []struct {
					mode  domain.AppearanceMode
					label func() string
				}{
					{domain.AppearanceModeSystem, locales.SettingsAppearanceSystem},
					{domain.AppearanceModeLight, locales.SettingsLight},
					{domain.AppearanceModeDark, locales.SettingsDark},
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
			settingsSectionBlock(state, locales.SettingsThemes, locales.SettingsThemesHint, func() {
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

			// 语言名称以各自语言书写，切错语言后仍能认出自己的语言。
			settingsSectionBlock(state, locales.SettingsLanguage, locales.SettingsLanguageHint, func() {
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						for _, opt := range []struct {
							lang  domain.InterfaceLanguage
							label func() string
						}{
							{domain.InterfaceLanguageSystem, locales.SettingsLanguageSystem},
							{domain.InterfaceLanguageZhHans, func() string { return "简体中文" }},
							{domain.InterfaceLanguageEn, func() string { return "English" }},
						} {
							borderlessPillButton(state, opt.label, func() bool {
								return state.Settings.Get().InterfaceLanguage == opt.lang
							}, func() {
								if state.Settings.Peek().InterfaceLanguage == opt.lang {
									return
								}
								state.UpdateSettings(func(cfg *domain.AppSettings) { cfg.InterfaceLanguage = opt.lang })
								if state.Actions.OnChangeLanguage != nil {
									state.Actions.OnChangeLanguage(string(opt.lang))
								}
							})
						}
					})
			})

			// 隐藏状态栏图标开关（附带唤醒提示）。
			settingsToggleRow(
				state,
				locales.SettingsHideStatusIcon,
				locales.SettingsHideStatusIconHint,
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

	name := themeLabel(preview)
	ui.ButtonBase().
		Label(name).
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

			// 窄栏放不下英文名称与状态时，状态整体换到下一行，不在词中折断。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true)).
				Children(func() {
					ui.Text(name).Style(
						s.NoWrap(true),
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					ui.Text(func() string {
						if isCurrent.Get() {
							return locales.SettingsThemeCurrent()
						}
						if preview.Dark {
							return locales.SettingsDark()
						}
						return locales.SettingsLight()
					}).Style(
						s.NoWrap(true),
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
 * themeLabel 返回主题在当前语言下的名称。theme.Theme.Name 固定为中文，未登记的主题以它展示。
 */
func themeLabel(t theme.Theme) func() string {
	switch t.ID {
	case theme.WarmJadeAmber.ID:
		return locales.SettingsThemeWarmJade
	case theme.SmokedAmber.ID:
		return locales.SettingsThemeSmoked
	case theme.IceMistIndigo.ID:
		return locales.SettingsThemeIceMist
	case theme.PineInkSage.ID:
		return locales.SettingsThemePineInk
	default:
		return func() string { return t.Name }
	}
}

/**
 * beautifyPresetLabel 返回截图美化预设在当前语言下的名称。
 */
func beautifyPresetLabel(p theme.BeautifyPreset) func() string {
	switch p.ID {
	case theme.BeautifyPresetWarmAmber:
		return locales.SettingsPresetWarmAmber
	case theme.BeautifyPresetIceMist:
		return locales.SettingsPresetIceMist
	case theme.BeautifyPresetSmokedSlate:
		return locales.SettingsPresetSmokedSlate
	case theme.BeautifyPresetPurePaper:
		return locales.SettingsPresetPurePaper
	default:
		return func() string { return p.Name }
	}
}

/**
 * withCount 把带数量的文案固定为一个选项标签，显示时仍按当前语言生成。
 */
func withCount(text func(count int) string, count int) func() string {
	return func() string { return text(count) }
}

/**
 * localMinute 把时间写到分钟。中文沿用 2006-01-02 15:04，其他语言按各自习惯书写。须在绑定里调用。
 */
func localMinute(t time.Time) string {
	t = t.Local()
	if locale := i18n.Locale(); !strings.HasPrefix(locale, "zh") {
		return i18n.FormatDate(locale, t, i18n.DateOptions{Date: i18n.MediumStyle, Time: i18n.ShortStyle})
	}
	return t.Format("2006-01-02 15:04")
}

/**
 * settingsCaptureTab 渲染“截图与保存”分页：自动保存、图片格式、默认保存目录、手动保存方式、
 * 截图自动隐藏主面板、贴图跨全屏空间与二维码自动打开链接控制。
 */
func settingsCaptureTab(state *PanelState, b3 *Batch3SettingsState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsToggleRow(
				state,
				locales.SettingsAutoSave,
				locales.SettingsAutoSaveHint,
				func() bool { return state.Settings.Get().AutoSaveScreenshot },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.AutoSaveScreenshot = !cfg.AutoSaveScreenshot
					})
				},
			)

			settingsSectionBlock(state, locales.SettingsFormat, locales.SettingsFormatHint, func() {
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

			settingsSectionBlock(state, locales.SettingsSaveDir, locales.SettingsSaveDirHint, func() {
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

						borderlessPillButton(state, locales.SettingsChooseDir, func() bool { return true }, func() {
							if state.Actions.OnChooseScreenshotSaveDir != nil {
								state.Actions.OnChooseScreenshotSaveDir()
							} else {
								state.ShowToast(locales.SettingsNoDirPicker())
							}
						})
					})
			})

			settingsSectionBlock(state, locales.SettingsManualSave, locales.SettingsManualSaveHint, func() {
				modes := []struct {
					val   domain.ManualSaveMode
					label func() string
				}{
					{domain.ManualSaveFixedDir, locales.SettingsManualSaveFixed},
					{domain.ManualSaveAskEachTime, locales.SettingsManualSaveAsk},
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
				locales.SettingsHidePanelOnCapture,
				locales.SettingsHidePanelOnCaptureHint,
				func() bool { return state.Settings.Get().HidePanelOnCapture },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.HidePanelOnCapture = !cfg.HidePanelOnCapture
					})
				},
			)

			settingsToggleRow(
				state,
				locales.SettingsPinAcrossSpaces,
				locales.SettingsPinAcrossSpacesHint,
				func() bool { return state.Settings.Get().PinAcrossSpaces },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.PinAcrossSpaces = !cfg.PinAcrossSpaces
					})
				},
			)

			settingsToggleRow(
				state,
				locales.SettingsQRAutoOpen,
				locales.SettingsQRAutoOpenHint,
				func() bool { return state.Settings.Get().QRCodeAutoOpenURL },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.QRCodeAutoOpenURL = !cfg.QRCodeAutoOpenURL
					})
				},
			)

			settingsToggleRow(
				state,
				locales.SettingsWindowShadow,
				locales.SettingsWindowShadowHint,
				func() bool { return state.Settings.Get().DefaultWindowShadowCapture },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.DefaultWindowShadowCapture = !cfg.DefaultWindowShadowCapture
					})
				},
			)

			// 本地截图美化默认偏好：开关、4 套预设色卡、内边距、微圆角与自然投影。
			settingsSectionBlock(state, locales.SettingsBeautify, locales.SettingsBeautifyHint, func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
					Children(func() {
						borderlessPillButton(state, locales.SettingsBeautifyOn, func() bool {
							return state.Settings.Get().Beautify.Enabled
						}, func() {
							state.UpdateSettings(func(cfg *domain.AppSettings) {
								cfg.Beautify.Enabled = !cfg.Beautify.Enabled
							})
						})

						borderlessPillButton(state, locales.SettingsBeautifyShadow, func() bool {
							return state.Settings.Get().Beautify.ShadowEnabled
						}, func() {
							state.UpdateSettings(func(cfg *domain.AppSettings) {
								cfg.Beautify.ShadowEnabled = !cfg.Beautify.ShadowEnabled
							})
						})
					})

				// 4 套内置预设微缩色卡。
				ui.Row().
					Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).
					Children(func() {
						for _, preset := range theme.AllBeautifyPresets() {
							p := preset
							name := beautifyPresetLabel(p)
							isCurrent := ui.NewMemo(func() bool {
								return state.Settings.Get().Beautify.PresetID == p.ID
							})
							ui.ButtonBase().
								Label(func() string { return locales.SettingsBeautifyPreset(name()) }).
								OnClick(func() {
									state.UpdateSettings(func(cfg *domain.AppSettings) {
										cfg.Beautify.PresetID = p.ID
									})
								}).
								Style(
									s.Padding(6, 10),
									s.Radius(10),
									s.Gap(6),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
									s.Background(func() s.Color {
										t := state.Theme.Get()
										if isCurrent.Get() {
											return t.FocusedCardBg.ToStyleColor()
										}
										return t.CardDefault.ToStyleColor()
									}),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								).
								Children(func() {
									ui.Row().
										Style(s.Width(22), s.Height(14), s.Radius(4), s.Overflow(s.Clip)).
										Children(func() {
											ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.Background(p.StartColor.ToStyleColor()))
											ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.Background(p.EndColor.ToStyleColor()))
										})
									ui.Text(name).Style(
										sansFontAttr(),
										s.FontSize(11.5),
										s.FontWeight(func() s.Weight {
											if isCurrent.Get() {
												return s.Semibold
											}
											return s.Medium
										}),
										s.TextColor(func() s.Color {
											t := state.Theme.Get()
											if isCurrent.Get() {
												return t.AccentText.ToStyleColor()
											}
											return t.TextPrimary.ToStyleColor()
										}),
									)
								})
						}
					})

				// 内边距与微圆角档位。
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).
					Children(func() {
						ui.Text(locales.SettingsPadding).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
						for _, pad := range []int{16, 32, 48, 64} {
							val := pad
							borderlessPillButton(state, withCount(locales.SettingsPaddingValue, val), func() bool {
								return state.Settings.Get().Beautify.Padding == val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.Beautify.Padding = val
								})
							})
						}
					})

				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).
					Children(func() {
						ui.Text(locales.SettingsCorner).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
						for _, rad := range []int{8, 12, 16} {
							val := rad
							borderlessPillButton(state, withCount(locales.SettingsCornerValue, val), func() bool {
								return state.Settings.Get().Beautify.CornerRadius == val
							}, func() {
								state.UpdateSettings(func(cfg *domain.AppSettings) {
									cfg.Beautify.CornerRadius = val
								})
							})
						}
					})
			})

			if b3 != nil {
				settingsOCREngineSection(state, b3)
			}
			settingsStorageLocationSection(state)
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
				locales.SettingsEdgeSnap,
				locales.SettingsEdgeSnapHint,
				func() bool { return state.Settings.Get().EdgeSnapEnabled },
				func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.EdgeSnapEnabled = !cfg.EdgeSnapEnabled
					})
				},
			)

			// 复位居中与面板不透明度调节（50%~100%）。
			settingsSectionBlock(state, locales.SettingsOpacity, locales.SettingsOpacityHint, func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(8)).
					Children(func() {
						ui.Text(func() string {
							return locales.SettingsOpacityValue(state.Settings.Get().PanelOpacity)
						}).Style(
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)

						borderlessPillButton(state, locales.SettingsResetCenter, nil, func() {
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
			settingsSectionBlock(state, locales.SettingsRetention, locales.SettingsRetentionHint, func() {
				counts := []struct {
					val   domain.RetentionCount
					label func() string
				}{
					{domain.RetentionCount300, withCount(locales.SettingsItemCount, 300)},
					{domain.RetentionCount1000, withCount(locales.SettingsItemCount, 1000)},
					{domain.RetentionCount5000, withCount(locales.SettingsItemCount, 5000)},
					{domain.RetentionCountUnlimited, locales.SettingsUnlimited},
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
					label func() string
				}{
					{domain.RetentionDays7, withCount(locales.CommonDays, 7)},
					{domain.RetentionDays30, withCount(locales.CommonDays, 30)},
					{domain.RetentionDays90, withCount(locales.CommonDays, 90)},
					{domain.RetentionDays365, locales.SettingsOneYear},
					{domain.RetentionDaysForever, locales.SettingsForever},
				}
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, d := range days {
							item := d
							borderlessPillButton(state, item.label, func() bool {
								return state.Settings.Get().RetentionDays == item.val
							}, func() {
								state.RequestShortenRetentionDays(item.val)
							})
						}
					})
			})

			// 粘贴策略开关。
			settingsToggleRow(
				state,
				locales.SettingsDirectPaste,
				locales.SettingsDirectPasteHint,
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
				locales.SettingsPlainPaste,
				locales.SettingsPlainPasteHint,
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
				locales.SettingsPlainApps,
				locales.SettingsPlainAppsHint,
				state.NewForcePlainBundleDraft,
				locales.SettingsPlainAppsPlaceholder,
				locales.SettingsPlainAppsInput,
				locales.SettingsPlainAppsAdd,
				locales.SettingsPlainAppsRemove,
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

			// 24 小时轻量回收站与清空未置顶历史管理区块（高危操作统一走不可撤销二次确认）。
			settingsSectionBlock(state, locales.SettingsCleanup, locales.SettingsCleanupHint, func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
					Children(func() {
						ui.Text(func() string {
							hours := state.Settings.Get().TrashRetentionHours
							if hours <= 0 {
								hours = 24
							}
							return locales.SettingsTrashSummary(state.TrashCount.Get(), hours)
						}).Style(
							monoFontAttr(),
							s.FontSize(11.5),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)

						ui.Row().
							Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
							Children(func() {
								borderlessPillButton(state, locales.SettingsViewTrash, func() bool { return true }, func() {
									state.OpenTrashView()
								})
								borderlessPillButton(state, locales.SettingsEmptyTrash, nil, func() {
									state.RequestEmptyTrashFromSettings()
								})
								borderlessPillButton(state, locales.SettingsClearUnpinned, nil, func() {
									state.RequestClearUnpinnedHistory()
								})
							})
					})
			})
		})
}

/**
 * settingsPrivacyTab 渲染“隐私与安全”分页：敏感凭证销毁时长、安全模糊开关与忽略应用名单增删。
 */
func settingsPrivacyTab(state *PanelState, b3 *Batch3SettingsState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsSectionBlock(state, locales.SettingsSecretTTL, locales.SettingsSecretTTLHint, func() {
				ttls := []struct {
					val   domain.SecretTTLSeconds
					label func() string
				}{
					{domain.SecretTTL30, withCount(locales.CommonSeconds, 30)},
					{domain.SecretTTL90, withCount(locales.CommonSeconds, 90)},
					{domain.SecretTTL300, withCount(locales.CommonMinutes, 5)},
					{domain.SecretTTLDisabled, locales.SettingsSecretTTLOff},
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
				locales.SettingsSafeBlur,
				locales.SettingsSafeBlurHint,
				func() bool { return state.Settings.Get().SafeBlurEnabled },
				func() {
					state.ToggleSafeBlur()
				},
			)

			settingsBundleListBlock(
				state,
				locales.SettingsIgnoredApps,
				locales.SettingsIgnoredAppsHint,
				state.NewIgnoredBundleDraft,
				locales.SettingsIgnoredAppsPlaceholder,
				locales.SettingsIgnoredAppsInput,
				locales.SettingsIgnoredAppsAdd,
				locales.SettingsIgnoredAppsRemove,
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

			if b3 != nil {
				settingsMeetingPrivacySection(state, b3)
				settingsEncryptedVaultSection(state, b3)
			}
		})
}

/**
 * settingsShortcutsTab 渲染“快捷键与关于”分页：默认全局快捷键清单、权限按需引导入口与离线说明。
 */
func settingsShortcutsTab(state *PanelState) {
	actionNames := map[domain.ShortcutAction]func() string{
		domain.ShortcutCaptureRegion:    locales.SettingsKeyCapture,
		domain.ShortcutCaptureRepeat:    locales.SettingsKeyRepeat,
		domain.ShortcutCaptureScroll:    locales.SettingsKeyScroll,
		domain.ShortcutCaptureOCR:       locales.SettingsKeyOCR,
		domain.ShortcutTogglePanel:      locales.SettingsKeyPanel,
		domain.ShortcutDirectPlainPaste: locales.SettingsKeyPlainPaste,
		domain.ShortcutQuickList:        locales.SettingsKeyQuickList,
		domain.ShortcutResetPanel:       locales.SettingsKeyResetPanel,
		domain.ShortcutPrevPinboard:     locales.SettingsKeyPrevGroup,
		domain.ShortcutNextPinboard:     locales.SettingsKeyNextGroup,
	}

	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsSectionBlock(state, locales.SettingsShortcuts, locales.SettingsShortcutsHint, func() {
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
							if label == nil {
								label = func() string { return string(action) }
							}
							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Padding(6, 10),
									s.Radius(8),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Gap(6),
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
										s.Shrink(0),
										s.NoWrap(true),
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						}
					})

				borderlessPillButton(state, locales.SettingsShortcutsReset, nil, func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) {
						cfg.GlobalShortcuts = domain.DefaultGlobalShortcuts()
					})
					state.ShowToast(locales.SettingsShortcutsResetDone())
				})
			})

			settingsSectionBlock(state, locales.SettingsCanvasKeys, locales.SettingsCanvasKeysHint, func() {
				canvasKeys := []struct {
					key  string
					desc func() string
				}{
					{"1", locales.SettingsCanvasRect},
					{"2", locales.SettingsCanvasEllipse},
					{"3", locales.SettingsCanvasArrow},
					{"4", locales.SettingsCanvasPen},
					{"5", locales.SettingsCanvasMosaic},
					{"6", locales.SettingsCanvasText},
					{"7", locales.SettingsCanvasHighlight},
					{"8", locales.SettingsCanvasNumber},
					{"9", locales.SettingsCanvasEyedropper},
					{"Q", locales.SettingsCanvasPickColor},
					{"Shift", locales.SettingsCanvasColorFormat},
					{"R", locales.SettingsCanvasPin},
					{"S", locales.CommonSave},
					{"↵ / ⌘C", locales.CommonCopy},
					{"⌘Z / ⌘⇧Z", locales.SettingsCanvasUndoRedo},
					{"Esc", locales.CommonCancel},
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
									s.Gap(6),
									s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
								).
								Children(func() {
									ui.Text(entry.desc).Style(
										s.FontSize(12),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
									)
									ui.Text(entry.key).Style(
										monoFontAttr(),
										s.Shrink(0),
										s.NoWrap(true),
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						}
					})
			})

			settingsSectionBlock(state, locales.SettingsAbout, func() string { return "AmberClipper v" + appinfo.Version() }, func() {
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						borderlessPillButton(state, locales.SettingsOpenDataDir, func() bool { return true }, func() {
							if state.Actions.OnOpenDataDir != nil {
								state.Actions.OnOpenDataDir()
							} else {
								state.ShowToast(locales.SettingsNoOpenDataDir())
							}
						})
						borderlessPillButton(state, locales.SettingsAccessibilityGuide, nil, func() {
							state.ShowPermissionGuide(PermissionGuideAccessibility)
						})
						borderlessPillButton(state, locales.SettingsScreenRecordingGuide, nil, func() {
							state.ShowPermissionGuide(PermissionGuideScreenRecording)
						})
					})
			})
		})
}

/**
 * settingsSectionBlock 渲染无边框微沉降设置分组容器。
 * @param desc 标题下的说明，没有时传 nil。
 */
func settingsSectionBlock(state *PanelState, title, desc func() string, content func()) {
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
					if desc != nil {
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
func settingsToggleRow(state *PanelState, title, desc func() string, checked func() bool, onToggle func()) {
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
							return locales.CommonOn()
						}
						return locales.CommonOff()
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
 * @param removeLabel 由 Bundle ID 生成移除按钮的辅助功能名称。
 */
func settingsBundleListBlock(
	state *PanelState,
	title, desc func() string,
	draft *ui.Signal[string],
	placeholder, inputLabel, addLabel func() string,
	removeLabel func(bundleID string) string,
	listFn func() []string,
	onAdd func(string),
	onRemove func(string),
) {
	settingsSectionBlock(state, title, desc, func() {
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).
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
						s.MinWidth(settingsInputMinWidth),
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
								s.Grow(1), s.Shrink(1), s.MinWidth(0), s.BreakAll(true),
								s.FontSize(12),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
							ui.ButtonBase().
								Label(func() string { return removeLabel(bundleID) }).
								OnClick(func() {
									onRemove(bundleID)
								}).
								Style(
									s.Padding(2, 8),
									s.Shrink(0),
									s.Radius(6),
									s.Cursor(s.CursorPointer),
									s.Background(s.Transparent),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								).
								Children(func() {
									ui.Text(locales.CommonRemove).Style(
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
