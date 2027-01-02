/**
 * @file internal/ui/settings_sync.go
 * @description 偏好设置「同步」分页视图：总开关与联网说明、传输方式、WebDAV 配置、局域网设备、
 * 同步范围与冲突副本。关闭总开关时只显示开关与范围说明，不展示任何会触发联网的入口。
 * 进行中的配对由 sync_pairing.go 的弹窗呈现。
 */
package ui

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * settingsSyncTab 渲染「同步」分页。
 */
func settingsSyncTab(state *PanelState) {
	y := state.Sync
	// 分页打开时请上层刷新状态。推迟到构建完成之后，回调里才可以写信号。
	ui.Current().Post(func() {
		if y.Actions.OnOpen != nil {
			y.Actions.OnOpen()
		}
	})

	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			ui.Show(func() bool { return y.Unavailable.Get() != "" }, func() {
				settingsSectionBlock(state, locales.SyncUnavailable, nil, func() { settingsErrorBar(state, y.Unavailable.Get) })
			}, func() { syncMainSection(state) })
			syncScopeSection(state)
			syncCredentialSection(state)
			ui.Show(func() bool { return len(y.Conflicts.Get()) > 0 }, func() { syncConflictSection(state) })
		})
}

/**
 * syncMainSection 渲染总开关与所选传输方式的配置。
 */
func syncMainSection(state *PanelState) {
	y := state.Sync
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(14)).
		Children(func() {
			settingsToggleRow(
				state,
				locales.SyncEnable,
				locales.SyncEnableHint,
				y.Enabled.Get,
				func() {
					next := !y.Enabled.Peek()
					y.Enabled.Set(next)
					if !next {
						y.ClearSecrets()
						y.cancelPairing()
					}
					if y.Actions.OnToggleEnabled != nil {
						y.Actions.OnToggleEnabled(next)
					}
				},
			)
			ui.Show(y.Enabled, func() {
				syncTransportSection(state)
				ui.DynamicOn(y.Transport.Get, func(transport domain.SyncTransport) {
					ui.Column().
						Style(s.Width(s.Fill), s.Gap(14)).
						Children(func() {
							switch transport {
							case domain.SyncTransportWebDAV:
								syncWebDAVSection(state)
							case domain.SyncTransportLAN:
								syncLANSection(state)
							default:
								return
							}
							syncStatusSection(state)
						})
				})
			})
		})
}

func syncTransportSection(state *PanelState) {
	y := state.Sync
	settingsSectionBlock(state, locales.SyncTransport, locales.SyncTransportHint, func() {
		ui.Row().
			Style(s.Gap(8), s.Wrap(true)).
			Children(func() {
				for _, opt := range []struct {
					val   domain.SyncTransport
					label func() string
				}{
					{domain.SyncTransportNone, locales.SyncTransportNone},
					{domain.SyncTransportWebDAV, locales.SyncWebDAV},
					{domain.SyncTransportLAN, locales.SyncLAN},
				} {
					borderlessPillButton(state, opt.label, func() bool { return y.Transport.Get() == opt.val }, func() {
						if y.Transport.Peek() == opt.val {
							return
						}
						y.ClearSecrets()
						y.cancelPairing()
						y.FormError.Set("")
						y.Transport.Set(opt.val)
						if y.Actions.OnSelectTransport != nil {
							y.Actions.OnSelectTransport(opt.val)
						}
					})
				}
			})
	})
}

/**
 * syncField 渲染带标题的输入框。标题始终可见，填写之后仍能分辨各栏含义。
 */
func syncField(state *PanelState, title func() string, value *ui.Signal[string], placeholder func() string, password bool, onSubmit func()) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(4)).
		Children(func() {
			ui.Text(title).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			input := ui.TextInputBase(value).Placeholder(placeholder)
			if password {
				input = input.Password(true)
			}
			if onSubmit != nil {
				input = input.OnSubmit(onSubmit)
			}
			input.Element.
				Label(func() string { return locales.SyncFieldInput(title()) }).
				Style(vaultInputStyle(state.subThemeSig, true))
		})
}

func syncWebDAVSection(state *PanelState) {
	y := state.Sync
	passwordHint := func() string {
		switch {
		case !y.PasswordSaved.Get():
			return locales.SyncAppPasswordHint()
		case !passwordMatchesServer(y.PasswordServer.Get(), y.URLDraft.Get()):
			return locales.SyncPasswordNewServer()
		default:
			return locales.SyncSavedInKeychain()
		}
	}
	passphraseHint := func() string {
		if y.PassphraseSaved.Get() {
			return locales.SyncSavedInKeychain()
		}
		return locales.SyncPassphraseHint()
	}
	busy := ui.NewMemo(func() bool { return y.TestPhase.Get() == SyncTestRunning })
	settingsSectionBlock(state, locales.SyncWebDAV, locales.SyncWebDAVHint, func() {
		syncField(state, locales.SyncServerAddress, y.URLDraft, func() string { return "https://dav.example.com/amberclipper" }, false, nil)
		syncField(state, locales.SyncUsername, y.UsernameDraft, locales.SyncUsernameHint, false, nil)
		syncField(state, locales.SyncPassword, y.PasswordDraft, passwordHint, true, nil)
		syncField(state, locales.SyncPassphrase, y.PassphraseDraft, passphraseHint, true, nil)
		ui.Show(func() bool { return y.PassphraseDraft.Get() != "" || !y.PassphraseSaved.Get() }, func() {
			syncField(state, locales.SyncPassphraseConfirm, y.PassphraseConfirmDraft, locales.SyncPassphraseConfirmHint, true, func() { y.submitWebDAV(false) })
		})
		settingsNote(state, locales.SyncPassphraseNote)

		ui.Show(func() bool { return y.FormError.Get() != "" }, func() {
			settingsErrorBar(state, y.formErrorText)
		})
		ui.DynamicOn(y.TestPhase.Get, func(phase SyncTestPhase) {
			message := func(fallback func() string) func() string {
				return func() string {
					if msg := y.TestMessage.Get(); msg != "" {
						return msg
					}
					return fallback()
				}
			}
			switch phase {
			case SyncTestRunning:
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Spinner().Style(s.FontSize(11))
					ui.Text(locales.SyncTesting).Style(
						sansFontAttr(), s.FontSize(12),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})
			case SyncTestPassed:
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					renderSVGIcon(IconCheckCircle, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusSuccess }))
					ui.Text(message(locales.SyncTestPassed)).Style(
						sansFontAttr(), s.FontSize(12), s.FontWeight(s.Medium),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusSuccess })),
					)
				})
			case SyncTestFailed:
				settingsErrorBar(state, message(locales.SyncTestFailed))
			}
		})
		ui.Row().
			Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).
			Children(func() {
				settingsActionButton(state, locales.SyncSaveConfig, true, busy.Get, func() { y.submitWebDAV(false) })
				settingsActionButton(state, locales.SyncSaveAndTest, false, busy.Get, func() { y.submitWebDAV(true) })
			})
	})
	ui.Show(y.PassphraseSaved, func() { syncSpaceSection(state) })
}

/**
 * syncSpaceSection 列出同一同步空间中的其他设备，并提供更换同步口令。WebDAV 没有逐台撤销的手段，
 * 更换口令是让丢失的设备读不到新内容的唯一办法，因此与设备列表放在一起。
 */
func syncSpaceSection(state *PanelState) {
	y := state.Sync
	settingsSectionBlock(state, locales.SyncSpace, locales.SyncSpaceHint, func() {
		ui.Show(func() bool { return len(y.SpaceDevices.Get()) == 0 }, func() {
			ui.Text(locales.SyncSpaceEmpty).Style(
				sansFontAttr(), s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
		ui.For(y.SpaceDevices, func(d SyncSpaceDevice) SyncSpaceDevice { return d }, func(d SyncSpaceDevice) {
			syncListRow(state, deviceLabel(d.Name), func() string {
				if d.LastSeenAt.IsZero() {
					return locales.SyncNeverUploaded()
				}
				return locales.SyncLastUpload(localMinute(d.LastSeenAt))
			}, func() {})
		})
		settingsNote(state, locales.SyncSpaceNote)
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			settingsActionButton(state, locales.SyncChangePassphrase, false, y.ChangingPassphrase.Get, func() {
				// 表单在上方，往往已经滚出视野，问题显示在固定的设置标题下方。
				if problem := y.newPassphraseProblem(); problem != "" {
					state.ShowSettingsError(problem)
					return
				}
				state.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
					return ConfirmDialogSpec{
						Title:         locales.SyncChangePassphraseTitle(),
						Message:       locales.SyncChangePassphraseMessage(),
						ConfirmLabel:  locales.SyncChangePassphraseConfirm(),
						ConfirmDanger: true,
						CancelLabel:   locales.CommonCancel(),
						OnConfirm: func() {
							if problem := y.changePassphrase(); problem != "" {
								state.ShowSettingsError(problem)
							}
						},
					}
				})
			})
			ui.Show(y.ChangingPassphrase, func() {
				ui.Text(locales.SyncChangingPassphrase).Style(
					sansFontAttr(), s.FontSize(12),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
			})
		})
	})
}

/**
 * syncCredentialSection 提供从系统钥匙串删除同步凭证的入口，停用同步之后同样可用。没有保存过凭证时不占位置。
 */
func syncCredentialSection(state *PanelState) {
	y := state.Sync
	ui.Show(y.hasStoredCredentials, func() {
		settingsSectionBlock(state, locales.SyncCredentials, locales.SyncCredentialsHint, func() {
			ui.Row().Children(func() {
				syncDangerText(state, locales.SyncForgetCredentials, locales.SyncForgetCredentialsText, func() {
					state.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
						return ConfirmDialogSpec{
							Title:         locales.SyncForgetTitle(),
							Message:       locales.SyncForgetMessage(),
							ConfirmLabel:  locales.SyncForgetConfirm(),
							ConfirmDanger: true,
							CancelLabel:   locales.CommonCancel(),
							OnConfirm: func() {
								if y.Actions.OnForgetCredentials != nil {
									y.Actions.OnForgetCredentials()
								}
							},
						}
					})
				})
			})
		})
	})
}

func syncLANSection(state *PanelState) {
	y := state.Sync
	settingsSectionBlock(state, locales.SyncLAN, locales.SyncLANHint, func() {
		syncField(state, locales.SyncDeviceName, y.DeviceNameDraft, locales.SyncDeviceNameHint, false, func() { syncSaveDeviceName(y) })
		ui.Row().
			Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).
			Children(func() {
				settingsActionButton(state, locales.SyncDeviceNameSave, false, nil, func() { syncSaveDeviceName(y) })
			})

		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).
			Children(func() {
				ui.Text(func() string {
					if y.PairingWindow.Get() {
						return locales.SyncPairingOpen()
					}
					return locales.SyncPairingClosed()
				}).Style(
					sansFontAttr(), s.Grow(1), s.MinWidth(settingsInputMinWidth), s.FontSize(12),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
				toggle := func(open bool) func() {
					return func() {
						if y.Actions.OnSetPairingWindow != nil {
							y.Actions.OnSetPairingWindow(open)
						}
					}
				}
				ui.Show(y.PairingWindow, func() {
					settingsActionButton(state, locales.SyncPairingStop, false, nil, toggle(false))
				}, func() {
					settingsActionButton(state, locales.SyncPairingAllow, false, nil, toggle(true))
				})
			})

		syncSubheading(state, locales.SyncNearby)
		ui.Show(func() bool { return len(y.Discovered.Get()) == 0 }, func() {
			ui.Text(func() string {
				if y.Discovering.Get() {
					return locales.SyncSearching()
				}
				return locales.SyncNearbyEmpty()
			}).Style(
				sansFontAttr(), s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
		ui.For(y.Discovered, func(d SyncDiscoveredDevice) SyncDiscoveredDevice { return d }, func(d SyncDiscoveredDevice) {
			syncListRow(state, deviceLabel(d.Name), func() string { return d.Address }, func() {
				pairingBusy := func() bool {
					phase := y.Pairing.Get().Phase
					return phase != SyncPairingNone && phase != SyncPairingFailed
				}
				settingsActionButton(state, func() string { return locales.SyncPairWith(syncDeviceName(d.Name)) }, true, pairingBusy, func() { y.startPairing(d) }, locales.SyncPair)
			})
		})
		ui.Row().
			Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).
			Children(func() {
				settingsActionButton(state, locales.SyncSearchAgain, false, y.Discovering.Get, y.refreshDevices)
			})

		syncSubheading(state, locales.SyncPaired)
		ui.Show(func() bool { return len(y.Peers.Get()) == 0 }, func() {
			ui.Text(locales.SyncPairedEmpty).Style(
				sansFontAttr(), s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
		// 名称、地址与上次同步时间都会变化，键中包含它们以便整行刷新。
		ui.For(y.Peers, func(p domain.SyncPeer) string {
			at := ""
			if p.LastSyncedAt != nil {
				at = p.LastSyncedAt.String()
			}
			return strings.Join([]string{p.DeviceID, p.Name, p.Address, at}, "\x00")
		}, func(p domain.SyncPeer) {
			syncListRow(state, deviceLabel(p.Name), func() string { return syncPeerText(p) }, func() {
				syncDangerText(state, func() string { return locales.SyncRevokeLabel(syncDeviceName(p.Name)) }, locales.SyncRevoke, func() {
					state.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
						return ConfirmDialogSpec{
							Title:         locales.SyncRevokeTitle(syncDeviceName(p.Name)),
							Message:       locales.SyncRevokeMessage(),
							ConfirmLabel:  locales.SyncRevokeConfirm(),
							ConfirmDanger: true,
							CancelLabel:   locales.CommonCancel(),
							OnConfirm: func() {
								if y.Actions.OnRevokePeer != nil {
									y.Actions.OnRevokePeer(p.DeviceID)
								}
							},
						}
					})
				})
			})
		})
	})
}

func syncSaveDeviceName(y *SyncSettingsState) {
	if y.Actions.OnSetDeviceName != nil {
		y.Actions.OnSetDeviceName(strings.TrimSpace(y.DeviceNameDraft.Peek()))
	}
}

func syncDeviceName(name string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return locales.SyncUnnamedDevice()
}

func deviceLabel(name string) func() string {
	return func() string { return syncDeviceName(name) }
}

func syncStatusSection(state *PanelState) {
	y := state.Sync
	settingsSectionBlock(state, locales.SyncStatus, nil, func() {
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).
			Children(func() {
				ui.Text(func() string { return syncStatusText(y.Status.Get()) }).Style(
					sansFontAttr(), s.FontSize(12),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
				settingsActionButton(state, locales.SyncNow, true, func() bool { return y.Status.Get().Phase == SyncPhaseSyncing }, y.syncNow)
			})
		ui.Show(func() bool { return y.Status.Get().Phase == SyncPhaseFailed }, func() {
			settingsErrorBar(state, func() string {
				if msg := y.Status.Get().Error; msg != "" {
					return msg
				}
				return locales.SyncIncomplete()
			})
		})
		ui.Show(func() bool { return !y.Status.Get().ClockHeldUntil.IsZero() }, func() {
			settingsErrorBar(state, func() string { return syncClockText(y.Status.Get().ClockHeldUntil) })
		})
		ui.Show(func() bool { return y.Status.Get().RemoteMissing }, func() {
			settingsNote(state, locales.SyncRemoteMissing)
			ui.Row().Children(func() {
				settingsActionButton(state, locales.SyncRecreate, false, nil, func() {
					state.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
						return ConfirmDialogSpec{
							Title:         locales.SyncRecreateTitle(),
							Message:       locales.SyncRecreateMessage(),
							ConfirmLabel:  locales.SyncRecreateConfirm(),
							ConfirmDanger: true,
							CancelLabel:   locales.CommonCancel(),
							OnConfirm: func() {
								if y.Actions.OnRecreateRemote != nil {
									y.Actions.OnRecreateRemote()
								}
							},
						}
					})
				})
			})
		})
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).
			Children(func() {
				ui.Text(locales.SyncInterval).Style(
					sansFontAttr(), s.FontSize(11.5),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
				for _, opt := range []struct {
					minutes int
					label   func() string
				}{{5, withCount(locales.SyncEveryMinutes, 5)}, {15, withCount(locales.SyncEveryMinutes, 15)}, {60, locales.SyncHourly}, {1440, locales.SyncDaily}} {
					borderlessPillButton(state, opt.label, func() bool { return y.IntervalMinutes.Get() == opt.minutes }, func() {
						y.IntervalMinutes.Set(opt.minutes)
						if y.Actions.OnSetInterval != nil {
							y.Actions.OnSetInterval(opt.minutes)
						}
					})
				}
			})
	})
	settingsToggleRow(
		state,
		locales.SyncImages,
		locales.SyncImagesHint,
		y.IncludeImages.Get,
		func() {
			next := !y.IncludeImages.Peek()
			y.IncludeImages.Set(next)
			if y.Actions.OnToggleIncludeImages != nil {
				y.Actions.OnToggleIncludeImages(next)
			}
		},
	)
}

func syncScopeSection(state *PanelState) {
	settingsSectionBlock(state, locales.SyncScope, nil, func() {
		for _, row := range []struct {
			icon *ui.SVG
			text func() string
		}{
			{IconCheckCircle, locales.SyncScopeIncluded},
			{IconLock, locales.SyncScopeExcluded},
			{IconMerge, locales.SyncScopeConflict},
		} {
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).
				Children(func() {
					renderSVGIcon(row.icon, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
					ui.Text(row.text).Style(
						sansFontAttr(), s.Grow(1), s.MinWidth(0), s.FontSize(12), s.LineHeight(1.4),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
				})
		}
	})
}

func syncConflictSection(state *PanelState) {
	y := state.Sync
	settingsSectionBlock(state, locales.SyncConflicts, locales.SyncConflictsHint, func() {
		ui.For(y.Conflicts, func(c domain.SyncConflict) int64 { return c.ID }, func(c domain.SyncConflict) {
			title := func() string {
				if state.SafeBlurEnabled.Get() {
					return locales.SyncConflictBlurred()
				}
				return nearbyExcerpt(c.Item)
			}
			meta := func() string {
				return strings.Join([]string{
					c.Item.ContentType.Label(),
					displaySourceName(c.Item),
					locales.SyncConflictModified(localMinute(c.Meta.UpdatedAt)),
				}, theme.MetaSeparator)
			}
			id := strconv.FormatInt(c.ID, 10)
			syncListRow(state, title, meta, func() {
				settingsActionButton(state, func() string { return locales.SyncConflictRestore(id) }, true, nil, func() {
					if y.Actions.OnRestoreConflict != nil {
						y.Actions.OnRestoreConflict(c.ID)
					}
				}, locales.CommonRestore)
				syncDangerText(state, func() string { return locales.SyncConflictDelete(id) }, locales.CommonDelete, func() {
					state.ConfirmDialog.ShowLive(func() ConfirmDialogSpec {
						return ConfirmDialogSpec{
							Title:         locales.SyncConflictDeleteTitle(),
							Message:       locales.SyncConflictDeleteMessage(),
							ConfirmLabel:  locales.SyncConflictDeleteConfirm(),
							ConfirmDanger: true,
							CancelLabel:   locales.CommonCancel(),
							OnConfirm: func() {
								if y.Actions.OnDismissConflict != nil {
									y.Actions.OnDismissConflict(c.ID)
								}
							},
						}
					})
				})
			})
		})
	})
}

func syncSubheading(state *PanelState, text func() string) {
	ui.Text(text).Style(
		sansFontAttr(), s.Padding(4, 0, 0, 0), s.FontSize(12), s.FontWeight(s.Semibold),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
	)
}

/**
 * syncListRow 渲染设备或冲突副本的一行：标题单行省略，右侧动作始终完整可见。次级说明为空时不占位置。
 */
func syncListRow(state *PanelState, title, meta func() string, actions func()) {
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
			ui.Column().
				Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(2)).
				Children(func() {
					ui.Text(title).Style(
						sansFontAttr(), s.Width(s.Fill), s.FontSize(12.5), s.FontWeight(s.Medium), s.SingleLine(true), s.Ellipsis("…"),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					ui.Show(func() bool { return meta() != "" }, func() {
						ui.Text(meta).Style(
							sansFontAttr(), s.Width(s.Fill), s.FontSize(11), s.MaxLines(metaLineLimit), s.Ellipsis("…"),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					})
				})
			ui.Row().Style(s.Shrink(0), s.Align(s.Center), s.Gap(4)).Children(actions)
		})
}

func syncDangerText(state *PanelState, label, text func() string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(6, 10),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				sansFontAttr(), s.FontSize(12), s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
			)
		})
}

/**
 * settingsNote 渲染区块内的一段次级说明。
 */
func settingsNote(state *PanelState, text func() string) {
	ui.Text(text).Style(
		sansFontAttr(), s.Width(s.Fill), s.FontSize(11.5), s.LineHeight(1.45),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
	)
}

/**
 * settingsErrorBar 渲染低饱和的错误提示条。
 */
func settingsErrorBar(state *PanelState, message func() string) {
	ui.Row().
		Style(
			s.Width(s.Fill), s.Padding(8, 12), s.Radius(10), s.Align(s.Center), s.Gap(8),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
		).
		Children(func() {
			renderSVGIcon(IconAlertTriangle, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger }))
			ui.Text(message).Style(
				sansFontAttr(), s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
			)
		})
}

/**
 * settingsActionButton 渲染沉降块内的动作按钮，底色与 CardDefault 及 InsetBg 都能区分，支持禁用态。
 * @param label 无障碍名称，text 省略时同时作为显示文案。
 * @param disabled 响应式禁用条件，可为 nil。
 */
func settingsActionButton(state *PanelState, label func() string, primary bool, disabled func() bool, onClick func(), text ...func() string) {
	shown := label
	if len(text) > 0 {
		shown = text[0]
	}
	off := func() bool { return disabled != nil && disabled() }
	ui.ButtonBase().
		Label(label).
		Disabled(off).
		OnClick(onClick).
		Style(
			s.Padding(6, 12),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := state.Theme.Get()
				if primary && !off() {
					return t.AccentSwatch.WithAlpha(0.16).ToStyleColor()
				}
				return t.TextSecondary.WithAlpha(0.10).ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			// 禁用态由文字颜色表达，不再叠加框架默认的整体淡化，否则文字对比度低于 4.5:1。
			s.Disabled(s.Opacity(1)),
		).
		Children(func() {
			weight := s.Medium
			if primary {
				weight = s.Semibold
			}
			ui.Text(shown).Style(
				sansFontAttr(), s.FontSize(12), s.FontWeight(weight),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					switch {
					case off():
						return t.TextSecondary.ToStyleColor()
					case primary:
						return t.AccentText.ToStyleColor()
					default:
						return t.TextPrimary.ToStyleColor()
					}
				}),
			)
		})
}
