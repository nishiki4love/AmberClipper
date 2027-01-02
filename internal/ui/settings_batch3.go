/**
 * @file internal/ui/settings_batch3.go
 * @description 批次 3 偏好设置独立视图模型与无边框毛玻璃配置区块：
 * 1. 「隐私与安全」新增：屏幕共享/录屏自动开启安全模糊开关、会议录屏进程名单增删与恢复默认、
 *    当前命中会议进程状态轻提示，以及加密私密分组锁定状态/立即锁定/自动锁定超时/口令管理入口。
 * 2. 「截图与保存」新增：离线 OCR 引擎切换（Apple Vision / 本地增强 ONNX）与模型下载校验状态机
 *    （未安装 -> 下载中 ProgressBar + 取消 -> SHA-256 校验中 -> 就绪/删除 -> 失败重试，明确零静默联网）。
 */
package ui

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * OCREngineChoice 表示设置页可选的离线 OCR 引擎标识（与 domain.OCREngine 解耦，波次 3B 映射）。
 */
type OCREngineChoice string

const (
	/** OCREngineChoiceVision 为系统原生 Apple Vision 引擎。 */
	OCREngineChoiceVision OCREngineChoice = "apple_vision"
	/** OCREngineChoiceONNX 为可选本地增强 ONNX 引擎（中日韩英混排）。 */
	OCREngineChoiceONNX OCREngineChoice = "local_onnx"
)

/**
 * OCRModelDownloadPhase 表示本地增强 OCR 模型卡片的状态机阶段。
 */
type OCRModelDownloadPhase string

const (
	/** OCRModelNotInstalled 表示模型尚未下载到本地。 */
	OCRModelNotInstalled OCRModelDownloadPhase = "not_installed"
	/** OCRModelDownloading 表示正在按用户主动点击流式下载模型。 */
	OCRModelDownloading OCRModelDownloadPhase = "downloading"
	/** OCRModelVerifying 表示下载完成正在执行 SHA-256 完整性校验。 */
	OCRModelVerifying OCRModelDownloadPhase = "verifying"
	/** OCRModelReady 表示模型校验通过且可随时加载推理。 */
	OCRModelReady OCRModelDownloadPhase = "ready"
	/** OCRModelFailed 表示下载或校验失败，等待用户重试。 */
	OCRModelFailed OCRModelDownloadPhase = "failed"
	/** OCRModelUnavailable 表示模型发布源尚未配置，没有可下载的文件。 */
	OCRModelUnavailable OCRModelDownloadPhase = "unavailable"
)

/**
 * OCRModelCardInfo 保存模型卡片在设置页的展示元数据。名称、说明与校验摘要留空时，界面按当前语言显示通用说明。
 */
type OCRModelCardInfo struct {
	/** ModelID 为模型唯一标识。 */
	ModelID string
	/** Name 为模型显示名称。 */
	Name string
	/** Description 为适用语言与场景说明。 */
	Description string
	/** SizeLabel 为体积提示（如 "42.5 MB"）。 */
	SizeLabel string
	/** SHA256Short 为校验摘要短串（如 "a1b2c3…e4f5"）。 */
	SHA256Short string
}

/**
 * DefaultOCRModelCard 返回上层尚未写入模型清单时的占位卡片，文字留空，由界面显示通用说明。
 * 真实 ID、名称、体积与校验摘要以 internal/ocr 的模型清单为准，由上层经 SetOCRModelInfo 写入。
 */
func DefaultOCRModelCard() OCRModelCardInfo {
	return OCRModelCardInfo{ModelID: domain.DefaultOCRModelID, SizeLabel: "ONNX"}
}

/** localized 补上留空的文字，须在绑定里调用。 */
func (c OCRModelCardInfo) localized() OCRModelCardInfo {
	c.Name = cmp.Or(c.Name, locales.SettingsOCRModelName())
	c.Description = cmp.Or(c.Description, locales.SettingsOCRModelHint())
	c.SHA256Short = cmp.Or(c.SHA256Short, locales.SettingsOCRModelDigest())
	return c
}

/**
 * DefaultMeetingProcessList 返回预置的会议与录屏应用名单，与 domain 的检测默认值保持同一来源。
 */
func DefaultMeetingProcessList() []string {
	return domain.DefaultScreenShareProcessList()
}

/**
 * Batch3SettingsActions 定义批次 3 设置区块向后台服务抛出的回调集合。
 */
type Batch3SettingsActions struct {
	// 会议与录屏自动安全模糊。
	OnToggleScreenShareBlur      func(enabled bool)
	OnAddMeetingProcess          func(name string)
	OnRemoveMeetingProcess       func(name string)
	OnResetMeetingProcessDefault func()

	// 加密私密分组管理。
	OnOpenVaultModal   func()
	OnLockVaultNow     func()
	OnSetVaultAutoLock func(seconds int)

	// 离线 OCR 引擎与模型管理。
	OnSelectOCREngine func(engine OCREngineChoice)
	OnDownloadModel   func(modelID string)
	OnCancelDownload  func(modelID string)
	OnDeleteModel     func(modelID string)
}

/**
 * Batch3SettingsState 持有批次 3 设置页新增区块的全部响应式状态信号。
 */
type Batch3SettingsState struct {
	// 会议与录屏保护状态。
	ScreenShareAutoBlur    *ui.Signal[bool]
	MeetingProcessList     *ui.Signal[[]string]
	NewMeetingProcessDraft *ui.Signal[string]
	ActiveMeetingProcess   *ui.Signal[string]

	// 加密私密分组状态。
	VaultConfigured      *ui.Signal[bool]
	VaultUnlocked        *ui.Signal[bool]
	VaultAutoLockSeconds *ui.Signal[int]

	// 离线 OCR 引擎与模型下载状态机。
	SelectedOCREngine *ui.Signal[OCREngineChoice]
	OCRModelInfo      *ui.Signal[OCRModelCardInfo]
	OCRModelPhase     *ui.Signal[OCRModelDownloadPhase]
	OCRDownloadRatio  *ui.Signal[float64]
	OCRModelError     *ui.Signal[string]

	/** Actions 为后台业务服务回调集合。 */
	Actions Batch3SettingsActions
}

/**
 * NewBatch3SettingsState 初始化批次 3 设置页状态模型。
 * @param actions 外部领域服务联动回调。
 * @returns 初始化完成的 Batch3SettingsState 指针。
 */
func NewBatch3SettingsState(actions Batch3SettingsActions) *Batch3SettingsState {
	return &Batch3SettingsState{
		ScreenShareAutoBlur:    ui.NewSignal(false),
		MeetingProcessList:     ui.NewSignalFunc(DefaultMeetingProcessList(), nil),
		NewMeetingProcessDraft: ui.NewSignal(""),
		ActiveMeetingProcess:   ui.NewSignal(""),
		VaultConfigured:        ui.NewSignal(false),
		VaultUnlocked:          ui.NewSignal(false),
		VaultAutoLockSeconds:   ui.NewSignal(300),
		SelectedOCREngine:      ui.NewSignal(OCREngineChoiceVision),
		OCRModelInfo:           ui.NewSignalFunc(DefaultOCRModelCard(), nil),
		OCRModelPhase:          ui.NewSignal(OCRModelNotInstalled),
		OCRDownloadRatio:       ui.NewSignal(0.0),
		OCRModelError:          ui.NewSignal(""),
		Actions:                actions,
	}
}

/**
 * SetOCRModelProgress 供下载任务回到 UI 线程后同步更新阶段、进度比例与错误文案。
 */
func (b *Batch3SettingsState) SetOCRModelProgress(phase OCRModelDownloadPhase, ratio float64, errMsg string) {
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	b.OCRModelPhase.Set(phase)
	b.OCRDownloadRatio.Set(ratio)
	b.OCRModelError.Set(strings.TrimSpace(errMsg))
}

/**
 * SetOCRModelInfo 写入模型卡片元数据，须在 UI 线程调用。
 */
func (b *Batch3SettingsState) SetOCRModelInfo(info OCRModelCardInfo) {
	b.OCRModelInfo.Set(info)
}

/**
 * settingsMeetingPrivacySection 渲染「隐私与安全」分页中的会议录屏自动模糊与进程名单管理区块。
 */
func settingsMeetingPrivacySection(state *PanelState, b3 *Batch3SettingsState) {
	settingsSectionBlock(state, locales.SettingsMeeting, locales.SettingsMeetingHint, func() {
		// 主开关。
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).
			Children(func() {
				ui.Text(locales.SettingsMeetingToggle).Style(
					sansFontAttr(),
					s.Grow(1),
					s.Shrink(1),
					s.MinWidth(0),
					s.FontSize(12.5),
					s.FontWeight(s.Medium),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
				ui.ButtonBase().
					Label(locales.SettingsMeetingToggle).
					Role(ui.RoleSwitch).
					Checked(func() bool { return b3.ScreenShareAutoBlur.Get() }).
					OnClick(func() {
						next := !b3.ScreenShareAutoBlur.Peek()
						b3.ScreenShareAutoBlur.Set(next)
						if b3.Actions.OnToggleScreenShareBlur != nil {
							b3.Actions.OnToggleScreenShareBlur(next)
						}
					}).
					Style(
						s.Padding(5, 12),
						s.Radius(9999),
						s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							t := state.Theme.Get()
							if b3.ScreenShareAutoBlur.Get() {
								return t.AccentSwatch.ToStyleColor()
							}
							return t.CardDefault.ToStyleColor()
						}),
					).
					Children(func() {
						ui.Text(func() string {
							if b3.ScreenShareAutoBlur.Get() {
								return locales.CommonOn()
							}
							return locales.CommonOff()
						}).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.FontWeight(s.Semibold),
							s.TextColor(func() s.Color {
								t := state.Theme.Get()
								if b3.ScreenShareAutoBlur.Get() {
									return t.AccentSwatchText.ToStyleColor()
								}
								return t.TextSecondary.ToStyleColor()
							}),
						)
					})
			})

		// 当前命中会议进程轻提示。
		ui.Show(func() bool {
			return strings.TrimSpace(b3.ActiveMeetingProcess.Get()) != ""
		}, func() {
			ui.Row().
				Style(
					s.Width(s.Fill),
					s.Padding(6, 10),
					s.Radius(8),
					s.Align(s.Center),
					s.Gap(6),
					s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
				).
				Children(func() {
					renderSVGIcon(IconShield, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
					ui.Text(func() string {
						return locales.SettingsMeetingActive(b3.ActiveMeetingProcess.Get())
					}).Style(
						sansFontAttr(),
						s.FontSize(11.5),
						s.FontWeight(s.Medium),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
				})
		})

		// 新增进程名输入行 + 恢复默认名单，窄窗中按钮换行。
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).
			Children(func() {
				inp := ui.TextInputBase(b3.NewMeetingProcessDraft).
					Placeholder(locales.SettingsMeetingPlaceholder).
					OnSubmit(func() {
						addMeetingProcess(b3)
					})
				inp.Element.
					Label(locales.SettingsMeetingInput).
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

				borderlessPillButton(state, locales.SettingsMeetingAdd, func() bool { return true }, func() {
					addMeetingProcess(b3)
				})
				borderlessPillButton(state, locales.SettingsMeetingReset, nil, func() {
					b3.MeetingProcessList.Set(DefaultMeetingProcessList())
					if b3.Actions.OnResetMeetingProcessDefault != nil {
						b3.Actions.OnResetMeetingProcessDefault()
					}
					state.ShowToast(locales.SettingsMeetingResetDone())
				})
			})

		// 进程名单增删列表。
		ui.Column().
			Style(s.Width(s.Fill), s.Gap(4)).
			Children(func() {
				ui.For(b3.MeetingProcessList, func(name string) string { return name }, func(proc string) {
					procName := proc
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
							ui.Text(procName).Style(
								monoFontAttr(),
								s.Grow(1), s.Shrink(1), s.MinWidth(0), s.BreakAll(true),
								s.FontSize(12),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
							ui.ButtonBase().
								Label(func() string { return locales.SettingsMeetingRemove(procName) }).
								OnClick(func() {
									cur := b3.MeetingProcessList.Peek()
									next := make([]string, 0, len(cur))
									for _, item := range cur {
										if !strings.EqualFold(item, procName) {
											next = append(next, item)
										}
									}
									b3.MeetingProcessList.Set(next)
									if b3.Actions.OnRemoveMeetingProcess != nil {
										b3.Actions.OnRemoveMeetingProcess(procName)
									}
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
										sansFontAttr(),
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

func addMeetingProcess(b3 *Batch3SettingsState) {
	val := strings.TrimSpace(b3.NewMeetingProcessDraft.Peek())
	if val == "" {
		return
	}
	cur := slices.Clone(b3.MeetingProcessList.Peek())
	for _, existing := range cur {
		if strings.EqualFold(existing, val) {
			b3.NewMeetingProcessDraft.Set("")
			return
		}
	}
	cur = append([]string{val}, cur...)
	b3.MeetingProcessList.Set(cur)
	b3.NewMeetingProcessDraft.Set("")
	if b3.Actions.OnAddMeetingProcess != nil {
		b3.Actions.OnAddMeetingProcess(val)
	}
}

/**
 * settingsEncryptedVaultSection 渲染「隐私与安全」分页中的加密私密分组状态、锁定超时与口令管理入口。
 */
func settingsEncryptedVaultSection(state *PanelState, b3 *Batch3SettingsState) {
	settingsSectionBlock(state, locales.SettingsVault, locales.SettingsVaultHint, func() {
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
			Children(func() {
				ui.Row().
					Style(s.Align(s.Center), s.Gap(6)).
					Children(func() {
						ui.Show(b3.VaultUnlocked, func() {
							renderSVGIcon(IconUnlock, 15, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusSuccess }))
						}, func() {
							renderSVGIcon(IconLock, 15, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary }))
						})
						ui.Text(func() string {
							if !b3.VaultConfigured.Get() {
								return locales.SettingsVaultNotSetUp()
							}
							if b3.VaultUnlocked.Get() {
								return locales.SettingsVaultUnlocked()
							}
							return locales.SettingsVaultLocked()
						}).Style(
							sansFontAttr(),
							s.FontSize(12.5),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)
					})

				ui.Row().
					Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
					Children(func() {
						ui.Show(func() bool {
							return b3.VaultConfigured.Get() && b3.VaultUnlocked.Get()
						}, func() {
							borderlessPillButton(state, locales.SettingsVaultLockNow, nil, func() {
								b3.VaultUnlocked.Set(false)
								if b3.Actions.OnLockVaultNow != nil {
									b3.Actions.OnLockVaultNow()
								}
								state.ShowToast(locales.SettingsVaultLockedToast())
							})
						})

						ui.ButtonBase().
							Label(locales.SettingsVaultManageLabel).
							OnClick(func() {
								if b3.Actions.OnOpenVaultModal != nil {
									b3.Actions.OnOpenVaultModal()
								}
							}).
							Style(
								s.Padding(6, 12),
								s.Radius(10),
								s.Cursor(s.CursorPointer),
								s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(func() string {
									if b3.VaultConfigured.Get() {
										return locales.SettingsVaultManage()
									}
									return locales.SettingsVaultCreate()
								}).Style(
									sansFontAttr(),
									s.FontSize(12),
									s.FontWeight(s.Semibold),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
							})
					})
			})

		// 自动锁定超时档位。
		ui.Row().
			Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).
			Children(func() {
				ui.Text(locales.SettingsVaultAutoLock).Style(
					sansFontAttr(),
					s.FontSize(11.5),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
				lockOpts := []struct {
					sec   int
					label func() string
				}{
					{300, withCount(locales.CommonMinutes, 5)},
					{900, withCount(locales.CommonMinutes, 15)},
					{1800, withCount(locales.CommonMinutes, 30)},
					{0, locales.SettingsVaultLockOnHide},
				}
				for _, opt := range lockOpts {
					item := opt
					borderlessPillButton(state, item.label, func() bool {
						return b3.VaultAutoLockSeconds.Get() == item.sec
					}, func() {
						b3.VaultAutoLockSeconds.Set(item.sec)
						if b3.Actions.OnSetVaultAutoLock != nil {
							b3.Actions.OnSetVaultAutoLock(item.sec)
						}
					})
				}
			})
	})
}

/**
 * settingsOCREngineSection 渲染「截图与保存」分页中的离线 OCR 引擎切换与本地增强模型下载校验状态机。
 */
func settingsOCREngineSection(state *PanelState, b3 *Batch3SettingsState) {
	settingsSectionBlock(state, locales.SettingsOCR, locales.SettingsOCRHint, func() {
		// 分段切换引擎。
		ui.Row().
			Style(
				s.Width(s.Fill),
				s.Padding(4),
				s.Radius(12),
				s.Gap(4),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
			).
			Children(func() {
				engines := []struct {
					choice OCREngineChoice
					label  func() string
				}{
					{OCREngineChoiceVision, locales.SettingsOCRVision},
					{OCREngineChoiceONNX, locales.SettingsOCRONNX},
				}
				for _, e := range engines {
					entry := e
					active := ui.NewMemo(func() bool {
						return b3.SelectedOCREngine.Get() == entry.choice
					})
					ui.ButtonBase().
						Label(func() string { return locales.SettingsOCREngineLabel(entry.label()) }).
						OnClick(func() {
							b3.SelectedOCREngine.Set(entry.choice)
							if b3.Actions.OnSelectOCREngine != nil {
								b3.Actions.OnSelectOCREngine(entry.choice)
							}
						}).
						Style(
							s.Grow(1),
							s.Padding(7, 10),
							s.Radius(9),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Background(func() s.Color {
								if active.Get() {
									return state.Theme.Get().FocusedCardBg.ToStyleColor()
								}
								return s.Transparent
							}),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							ui.Text(entry.label).Style(
								sansFontAttr(),
								s.FontSize(11.5),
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

		// 模型卡片与下载校验状态机。
		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Padding(12),
				s.Radius(12),
				s.Gap(10),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
			).
			Children(func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Start), s.Justify(s.SpaceBetween), s.Gap(10)).
					Children(func() {
						ui.Column().
							Style(s.Grow(1), s.Gap(3)).
							Children(func() {
								ui.Row().
									Style(s.Align(s.Center), s.Gap(6)).
									Children(func() {
										renderSVGIcon(IconCpu, 15, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
										ui.Text(func() string {
											return b3.OCRModelInfo.Get().localized().Name
										}).Style(
											sansFontAttr(),
											s.FontSize(12.5),
											s.FontWeight(s.Semibold),
											s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
										)
									})
								ui.Text(func() string {
									info := b3.OCRModelInfo.Get().localized()
									return info.Description
								}).Style(
									sansFontAttr(),
									s.FontSize(11),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
								)
								ui.Text(func() string {
									info := b3.OCRModelInfo.Get().localized()
									return info.SizeLabel + theme.MetaSeparator + info.SHA256Short
								}).Style(
									monoFontAttr(),
									s.FontSize(10.5),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
								)
							})

						// 右侧状态动作区。
						ui.DynamicOn(func() OCRModelDownloadPhase {
							return b3.OCRModelPhase.Get()
						}, func(phase OCRModelDownloadPhase) {
							switch phase {
							case OCRModelUnavailable:
								// 没有发布源时不给下载入口，原因在卡片下方说明。
							case OCRModelDownloading:
								borderlessPillButton(state, locales.SettingsOCRCancel, nil, func() {
									id := b3.OCRModelInfo.Peek().ModelID
									if b3.Actions.OnCancelDownload != nil {
										b3.Actions.OnCancelDownload(id)
									}
									b3.SetOCRModelProgress(OCRModelNotInstalled, 0, "")
								})
							case OCRModelVerifying:
								ui.Row().
									Style(s.Align(s.Center), s.Gap(6)).
									Children(func() {
										ui.Spinner().Style(s.FontSize(11))
										ui.Text(locales.SettingsOCRVerifying).Style(
											sansFontAttr(),
											s.FontSize(11.5),
											s.FontWeight(s.Medium),
											s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
										)
									})
							case OCRModelReady:
								ui.Row().
									Style(s.Align(s.Center), s.Gap(8)).
									Children(func() {
										ui.Row().
											Style(s.Align(s.Center), s.Gap(4)).
											Children(func() {
												renderSVGIcon(IconCheckCircle, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusSuccess }))
												ui.Text(locales.SettingsOCRReady).Style(
													sansFontAttr(),
													s.FontSize(11.5),
													s.FontWeight(s.Semibold),
													s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusSuccess })),
												)
											})
										ui.ButtonBase().
											Label(locales.SettingsOCRDelete).
											OnClick(func() {
												id := b3.OCRModelInfo.Peek().ModelID
												if b3.Actions.OnDeleteModel != nil {
													b3.Actions.OnDeleteModel(id)
												}
												b3.SetOCRModelProgress(OCRModelNotInstalled, 0, "")
											}).
											Style(
												s.Padding(5, 10),
												s.Radius(8),
												s.Cursor(s.CursorPointer),
												s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
												s.Hover(s.Background(s.Palette.SurfaceHover)),
											).
											Children(func() {
												ui.Text(locales.SettingsOCRDeleteText).Style(
													sansFontAttr(),
													s.FontSize(11),
													s.FontWeight(s.Medium),
													s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
												)
											})
									})
							case OCRModelFailed:
								borderlessPillButton(state, locales.SettingsOCRRetry, func() bool { return true }, func() {
									id := b3.OCRModelInfo.Peek().ModelID
									b3.SetOCRModelProgress(OCRModelDownloading, 0, "")
									if b3.Actions.OnDownloadModel != nil {
										b3.Actions.OnDownloadModel(id)
									}
								})
							default:
								ui.ButtonBase().
									Label(locales.SettingsOCRDownloadLabel).
									OnClick(func() {
										id := b3.OCRModelInfo.Peek().ModelID
										b3.SetOCRModelProgress(OCRModelDownloading, 0, "")
										if b3.Actions.OnDownloadModel != nil {
											b3.Actions.OnDownloadModel(id)
										}
									}).
									Style(
										s.Padding(6, 12),
										s.Radius(10),
										s.Gap(5),
										s.Align(s.Center),
										s.Cursor(s.CursorPointer),
										s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									).
									Children(func() {
										renderSVGIcon(IconDownload, 13, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
										ui.Text(locales.SettingsOCRDownload).Style(
											sansFontAttr(),
											s.FontSize(11.5),
											s.FontWeight(s.Semibold),
											s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
										)
									})
							}
						})
					})

				// 发布源未配置说明。
				ui.Show(func() bool {
					return b3.OCRModelPhase.Get() == OCRModelUnavailable
				}, func() {
					ui.Text(locales.SettingsOCRUnavailable).Style(
						sansFontAttr(),
						s.FontSize(11.5),
						s.FontWeight(s.Medium),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})

				// 下载进度条与百分比。
				ui.Show(func() bool {
					return b3.OCRModelPhase.Get() == OCRModelDownloading
				}, func() {
					ui.Column().
						Style(s.Width(s.Fill), s.Gap(4)).
						Children(func() {
							ui.ProgressBar(func() float64 {
								return b3.OCRDownloadRatio.Get()
							}).Style(
								s.Width(s.Fill),
								s.Height(6),
								s.Radius(3),
								s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentSwatch })),
							)
							ui.Text(func() string {
								pct := int(b3.OCRDownloadRatio.Get()*100 + 0.5)
								return locales.SettingsOCRDownloading(pct)
							}).Style(
								monoFontAttr(),
								s.FontSize(11),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})

				// 失败原因提示。
				ui.Show(func() bool {
					return b3.OCRModelPhase.Get() == OCRModelFailed && strings.TrimSpace(b3.OCRModelError.Get()) != ""
				}, func() {
					ui.Row().
						Style(
							s.Width(s.Fill),
							s.Padding(6, 10),
							s.Radius(8),
							s.Align(s.Center),
							s.Gap(6),
							s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
						).
						Children(func() {
							renderSVGIcon(IconAlertTriangle, 13, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger }))
							ui.Text(b3.OCRModelError).Style(
								sansFontAttr(),
								s.FontSize(11),
								s.FontWeight(s.Medium),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
							)
						})
				})
			})
	})
}
