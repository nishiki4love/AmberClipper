/**
 * @file internal/ui/settings_shortcuts.go
 * @description 偏好设置“快捷键与关于”分页：全局热键录制改绑、单条内容绑定管理、画布单键自定义、检查更新与关于。
 * 录制期间通过 Actions.OnShortcutRecording 让宿主暂停全局热键，否则已注册组合会被系统截获而无法录入。
 */
package ui

import (
	"errors"
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/appinfo"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

func (st *PanelState) notifyRecording(on bool) {
	if st.Actions.OnShortcutRecording != nil {
		st.Actions.OnShortcutRecording(on)
	}
}

/**
 * settingsShortcutsTab 渲染“快捷键与关于”分页。
 */
func settingsShortcutsTab(state *PanelState) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		settingsSectionBlock(state, locales.SettingsShortcuts, locales.SettingsShortcutsRecordHint, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for _, action := range domain.AllShortcutActions() {
					globalShortcutRow(state, action)
				}
			})
			ui.Row().Children(func() {
				borderlessPillButton(state, locales.SettingsShortcutsReset, nil, func() {
					if err := state.TryUpdateSettings(settings.RestoreDefaultShortcuts); err != nil {
						state.ShowToast(locales.SettingsShortcutsResetFailed(usertext.Reason(err)))
						return
					}
					state.ShowToast(locales.SettingsShortcutsResetDone())
				})
			})
		})

		settingsSectionBlock(state, locales.SettingsItemKeys, locales.SettingsItemKeysHint, func() {
			ui.Show(func() bool { return len(state.BoundItems.Get()) == 0 }, func() {
				settingsHint(state, locales.SettingsItemKeysEmpty)
			}, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.For(state.BoundItems, func(b BoundItem) int64 { return b.ClipID }, func(b BoundItem) {
						boundItemRow(state, b)
					})
				})
			})
		})

		settingsSectionBlock(state, locales.SettingsQuickPaste, locales.SettingsQuickPasteHint, func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
				for _, m := range domain.AllQuickPasteModifiers() {
					borderlessPillButton(state, func() string { return locales.SettingsQuickPasteOption(m.Symbol()) }, func() bool {
						return state.Settings.Get().QuickPasteModifier == m
					}, func() {
						state.UpdateSettings(func(cfg *domain.AppSettings) { cfg.QuickPasteModifier = m })
					})
				}
			})
		})

		settingsSectionBlock(state, locales.SettingsCanvasKeysTitle, locales.SettingsCanvasRecordHint, func() {
			settingsTwoColumns(func() {
				for _, action := range domain.AllCanvasActions() {
					canvasShortcutRow(state, action)
				}
			})
			settingsHint(state, locales.SettingsCanvasFixed)
			ui.Row().Children(func() {
				borderlessPillButton(state, locales.SettingsCanvasReset, nil, func() {
					if err := state.TryUpdateSettings(func(cfg *domain.AppSettings) { cfg.CanvasShortcuts = domain.DefaultCanvasShortcuts() }); err != nil {
						state.ShowToast(locales.SettingsShortcutsResetFailed(usertext.Reason(err)))
						return
					}
					state.ShowToast(locales.SettingsCanvasResetDone())
				})
			})
		})

		settingsSectionBlock(state, locales.SettingsUpdates, locales.SettingsUpdatesHint, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
				borderlessPillButton(state, locales.SettingsUpdatesCheck, func() bool { return true }, func() {
					if state.Actions.OnCheckUpdates != nil {
						state.Actions.OnCheckUpdates()
					} else {
						state.ShowToast(locales.SettingsUpdatesMissing())
					}
				})
				borderlessPillButton(state, locales.SettingsUpdatesAuto, func() bool { return state.Settings.Get().AutoCheckUpdates }, func() {
					state.UpdateSettings(func(cfg *domain.AppSettings) { cfg.AutoCheckUpdates = !cfg.AutoCheckUpdates })
				}).Role(ui.RoleSwitch).Checked(func() bool { return state.Settings.Get().AutoCheckUpdates })
			})
			ui.Show(func() bool { return state.UpdateStatus.Get() != "" }, func() {
				settingsHint(state, state.UpdateStatus.Get)
			})
		})

		settingsSectionBlock(state, locales.SettingsAbout, func() string { return "AmberClipper v" + appinfo.Version() }, func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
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

func settingsTwoColumns(children func()) {
	ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(6)).Children(children)
}

func settingsHint(state *PanelState, text func() string) {
	ui.Text(text).Style(
		s.FontSize(11),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
	)
}

/**
 * shortcutRow 渲染“名称 + 右侧控件”键位行，issue 非空时在名称下方说明系统注册失败原因。
 */
func shortcutRow(state *PanelState, label func() string, issue func() string, control func()) {
	ui.Row().
		Style(
			s.Width(s.Fill), s.MinHeight(38), s.Padding(4, 6, 4, 10), s.Radius(8),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
		).
		Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(label).Style(
					s.FontSize(12), s.SingleLine(true), s.Ellipsis("…"),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
				ui.Show(func() bool { return issue() != "" }, func() {
					ui.Text(issue).Style(
						s.FontSize(10.5),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
					)
				})
			})
			control()
		})
}

/**
 * parseCombo 将设置中的符号键位转换为录制控件使用的结构，无法解析时返回零值（显示为未设置）。
 */
func parseCombo(combo string) ui.KeyShortcut {
	k, err := ui.ParseKeyShortcut(settings.ShortcutAccelerator(combo))
	if err != nil {
		return ui.KeyShortcut{}
	}
	return k
}

/**
 * comboRecorder 渲染组合键录制控件。
 * current 为持久化值：设置被恢复默认或保存失败时，控件显示值随之回正。
 */
func comboRecorder(
	state *PanelState,
	label func() string,
	current func() string,
	owner settings.ShortcutOwner,
	save func(combo string) error,
	clear func(),
) {
	value := ui.NewSignal(parseCombo(ui.Untrack(current)))
	ui.Watch(current, func(combo, _ string) { value.Set(parseCombo(combo)) })

	rec := ui.ShortcutRecorder(value).
		Validate(func(k ui.KeyShortcut) error {
			err := settings.ValidateShortcutCandidate(state.Settings.Peek(), owner, k.String())
			if err == nil {
				return nil
			}
			// 录制控件直接展示 Error()，这里换成当前语言的说明。
			return errors.New(usertext.Reason(err))
		}).
		OnRecording(state.notifyRecording)
	// 控件的名称与占位只接受字符串，切换语言或记录改名后须重新写入。
	name := func() [2]string { return [2]string{label(), locales.SettingsKeyUnset()} }
	rename := func(v [2]string) { rec.Label(v[0]).Placeholder(v[1]) }
	rename(ui.Untrack(name))
	ui.Watch(name, func(v, _ [2]string) { rename(v) })
	rec.Element.Style(s.MinWidth(140), s.Width(140), s.Shrink(0), s.FontSize(12))
	rec.OnChange(func() {
		k := value.Peek()
		if k.IsZero() {
			clear()
			value.Set(parseCombo(ui.Untrack(current)))
			return
		}
		if err := save(k.String()); err != nil {
			state.ShowToast(usertext.Reason(err))
			value.Set(parseCombo(ui.Untrack(current)))
		}
	})
}

func globalShortcutRow(state *PanelState, action domain.ShortcutAction) {
	setCombo := func(combo string) error {
		return state.TryUpdateSettings(func(cfg *domain.AppSettings) {
			cfg.GlobalShortcuts[action] = settings.NormalizeShortcut(combo)
		})
	}
	shortcutRow(state, action.Label, func() string {
		return state.ShortcutIssues.Get()["action:"+string(action)]
	}, func() {
		comboRecorder(state, action.Label, func() string {
			return state.Settings.Get().GlobalShortcuts[action]
		}, settings.ShortcutOwner{Action: action}, setCombo, func() {
			def := domain.DefaultGlobalShortcuts()[action]
			if err := settings.ValidateShortcutCandidate(state.Settings.Peek(), settings.ShortcutOwner{Action: action}, def); err != nil {
				state.ShowToast(locales.SettingsShortcutsResetFailed(usertext.Reason(err)))
				return
			}
			if err := setCombo(def); err != nil {
				state.ShowToast(locales.SettingsShortcutsResetFailed(usertext.Reason(err)))
			}
		})
	})
}

func boundItemRow(state *PanelState, b BoundItem) {
	// 安全模糊开启时，行标题与辅助功能名称都不得带出记录内容。
	title := func() string {
		if state.SafeBlurEnabled.Get() {
			return locales.SettingsItemHidden()
		}
		for _, it := range state.BoundItems.Get() {
			if it.ClipID == b.ClipID {
				return it.Title
			}
		}
		return b.Title
	}
	shortcutRow(state, title, func() string {
		return state.ShortcutIssues.Get()[fmt.Sprintf("item:%d", b.ClipID)]
	}, func() {
		unbind := func() { state.UnassignItemShortcut(b.ClipID) }
		comboRecorder(state, func() string { return locales.SettingsItemKeyOf(title()) }, func() string {
			return state.Settings.Get().ItemShortcutFor(b.ClipID)
		}, settings.ShortcutOwner{ClipID: b.ClipID}, func(combo string) error {
			return state.TryUpdateSettings(func(cfg *domain.AppSettings) {
				settings.AssignItemShortcut(cfg, b.ClipID, combo)
			})
		}, unbind)
		borderlessActionButton(state, locales.SettingsItemKeyRemove, false, unbind).Label(func() string { return locales.SettingsItemKeyRemoveOf(title()) })
	})
}

/**
 * canvasShortcutRow 渲染画布单键录制行。
 * 内建录制控件只接受带修饰键的组合，因此单键由获焦按钮直接监听按键完成录入。
 */
func canvasShortcutRow(state *PanelState, action domain.CanvasAction) {
	recording := ui.NewSignal(false)
	refused := ui.NewSignal("")
	finish := func() {
		if recording.Peek() {
			recording.Set(false)
			refused.Set("")
			state.notifyRecording(false)
		}
	}
	ui.OnCleanup(func() {
		if recording.Peek() {
			state.notifyRecording(false)
		}
	})

	shortcutRow(state, action.Label, refused.Get, func() {
		ui.ButtonBase().
			Label(func() string { return locales.SettingsCanvasKeyOf(action.Label()) }).
			OnClick(func() {
				if recording.Peek() {
					finish()
					return
				}
				recording.Set(true)
				state.notifyRecording(true)
			}).
			OnFocus(func(on bool) {
				if !on {
					finish()
				}
			}).
			OnKey(func(k ui.KeyEvent) bool {
				if !recording.Peek() {
					return false
				}
				if k.Key == ui.KeyTab {
					return false
				}
				if k.Key == ui.KeyEscape {
					finish()
					return true
				}
				key := canvasKeyName(k)
				if err := settings.ValidateCanvasKey(state.Settings.Peek().CanvasShortcuts, action, key); err != nil {
					refused.Set(usertext.Reason(err))
					return true
				}
				if err := state.TryUpdateSettings(func(cfg *domain.AppSettings) { cfg.CanvasShortcuts[action] = key }); err != nil {
					refused.Set(usertext.Reason(err))
					return true
				}
				finish()
				return true
			}).
			Style(
				s.MinWidth(64), s.Padding(6, 12), s.Radius(8), s.Shrink(0),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					t := state.Theme.Get()
					if recording.Get() {
						return t.AccentSwatch.WithAlpha(0.18).ToStyleColor()
					}
					return t.InsetBg.ToStyleColor()
				}),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).
			Children(func() {
				ui.Text(func() string {
					if recording.Get() {
						return locales.SettingsKeyPress()
					}
					return state.Settings.Get().CanvasShortcuts[action]
				}).Style(
					monoFontAttr(), s.FontSize(12), s.FontWeight(s.Semibold),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
				)
			})
	})
}

/**
 * canvasKeyName 将按键事件转换为画布单键名；带修饰键或非字母数字时返回空字符串。
 */
func canvasKeyName(k ui.KeyEvent) string {
	if k.Mods != 0 {
		return ""
	}
	return domain.NormalizeCanvasKey(ui.KeyShortcut{Key: k.Key}.String())
}

/**
 * canvasKey 将画布单键名解析为 MyGo 按键。
 */
func canvasKey(name string) (ui.Key, bool) {
	k, err := ui.ParseKeyShortcut(name)
	return k.Key, err == nil && k.Mods == 0
}
