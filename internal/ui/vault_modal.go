/**
 * @file internal/ui/vault_modal.go
 * @description 无边框毛玻璃本地加密私密分组弹窗（宽 440px，F-06）。
 * 完整覆盖 4 个流转态：
 * 1. VaultModalSetup：初始化设置口令（掩码输入 + 弱/中/强强度条 + 确认口令 + Argon2id 加载态）；
 * 2. VaultModalRecoveryKey：一次性恢复密钥强确认页（等宽分段展示 + 复制 + 强制勾选门禁）；
 * 3. VaultModalUnlock：解锁弹窗（掩码输入 + 回车解锁 + 切换使用恢复密钥重置口令）；
 * 4. VaultModalManage：私密管理态（锁定状态、立即锁定、自动锁定超时档位、修改口令）。
 * 安全约束：关闭、提交、锁定或切换状态时立即清零全部口令与密钥草稿信号。
 */
package ui

import (
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * VaultModalMode 表示加密私密分组弹窗的当前流转状态。
 */
type VaultModalMode string

const (
	/** VaultModalSetup 为首次创建私密分组时设置口令状态。 */
	VaultModalSetup VaultModalMode = "setup"
	/** VaultModalRecoveryKey 为一次性恢复密钥强确认展示状态。 */
	VaultModalRecoveryKey VaultModalMode = "recovery_key"
	/** VaultModalUnlock 为锁定态口令解锁状态（支持内切至恢复密钥重置口令）。 */
	VaultModalUnlock VaultModalMode = "unlock"
	/** VaultModalManage 为已解锁/已创建后的私密管理与修改口令状态。 */
	VaultModalManage VaultModalMode = "manage"
)

/**
 * PassphraseStrength 表示口令强度等级（弱 / 中 / 强）。
 */
type PassphraseStrength int

const (
	/** StrengthEmpty 表示尚未输入口令。 */
	StrengthEmpty PassphraseStrength = iota
	/** StrengthWeak 表示弱口令（不足 8 位或字符类别单一）。 */
	StrengthWeak
	/** StrengthMedium 表示中等强度口令。 */
	StrengthMedium
	/** StrengthStrong 表示强口令（长度充足且包含多种字符类别）。 */
	StrengthStrong
)

/**
 * EvaluatePassphraseStrength 根据长度与字符多样性评估本地私密口令强度。
 * @param pass 待评估口令明文。
 * @returns 强度等级与进度比例（0.0 至 1.0）。
 */
func EvaluatePassphraseStrength(pass string) (PassphraseStrength, float64) {
	if len(pass) == 0 {
		return StrengthEmpty, 0
	}
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	for _, r := range pass {
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	cats := 0
	for _, ok := range []bool{hasLower, hasUpper, hasDigit, hasSymbol} {
		if ok {
			cats++
		}
	}
	runeLen := len([]rune(pass))
	switch {
	case runeLen >= 12 && cats >= 3:
		return StrengthStrong, 1.0
	case runeLen >= 8 && cats >= 2:
		return StrengthMedium, 0.66
	default:
		return StrengthWeak, 0.33
	}
}

func strengthLabel(lv PassphraseStrength) string {
	switch lv {
	case StrengthWeak:
		return locales.VaultStrengthWeak()
	case StrengthMedium:
		return locales.VaultStrengthMedium()
	case StrengthStrong:
		return locales.VaultStrengthStrong()
	default:
		return locales.VaultStrengthEmpty()
	}
}

/**
 * VaultModalActions 定义加密私密分组弹窗向业务安全层（internal/vault）抛出的回调集合。
 */
type VaultModalActions struct {
	/** OnCreateVault 提交首次口令以派生密钥并创建私密分组（完成后调用 ShowRecoveryKey）。 */
	OnCreateVault func(passphrase string)
	/** OnCopyRecoveryKey 点击复制一次性恢复密钥。写剪贴板可能失败，由实现方把真实结果写入 ToastMessage。 */
	OnCopyRecoveryKey func(recoveryKey string)
	/** OnRecoveryKeySaved 用户勾选已离线保存并点击完成确认时触发。 */
	OnRecoveryKeySaved func()
	/** OnUnlock 提交口令解锁私密分组（Argon2id 校验在后台执行）。 */
	OnUnlock func(passphrase string)
	/** OnRecoverWithKey 提交一次性恢复密钥与新口令重置访问权限。 */
	OnRecoverWithKey func(recoveryKey, newPassphrase string)
	/** OnChangePassphrase 在管理态提交旧口令与新口令完成重加密。 */
	OnChangePassphrase func(oldPassphrase, newPassphrase string)
	/** OnLockNow 在管理态点击「立即锁定」时触发。 */
	OnLockNow func()
	/** OnAutoLockChange 切换自动锁定超时档位（秒，0 表示隐藏面板即锁）时触发。 */
	OnAutoLockChange func(seconds int)
	/** OnClose 关闭弹窗或取消操作时触发。 */
	OnClose func()
}

/**
 * VaultModalState 持有宽 440px 无边框毛玻璃私密分组弹窗的全部响应式状态。
 */
type VaultModalState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Open 控制弹窗显隐。 */
	Open *ui.Signal[bool]
	/** Mode 为当前弹窗流转态。 */
	Mode *ui.Signal[VaultModalMode]
	/** VaultName 为目标私密分组名称（用于标题提示），为空时标题使用通用名称。 */
	VaultName *ui.Signal[string]
	/** PinboardID 为目标私密分组 ID，由 OpenForPinboard 写入；OpenMode 不带分组信息时为 0。弹窗关闭后保留，供异步回调辨认目标。 */
	PinboardID *ui.Signal[int64]
	/** Unlocked 指示当前私密分组是否处于解锁状态。 */
	Unlocked *ui.Signal[bool]
	/** AutoLockSeconds 为自动锁定超时秒数（300 / 900 / 1800 / 0）。 */
	AutoLockSeconds *ui.Signal[int]
	/** Busy 指示 Argon2id 派生或加密任务正在后台运行。 */
	Busy *ui.Signal[bool]
	/** BusyText 为加载态说明文案。 */
	BusyText *ui.Signal[string]
	/** ErrorMessage 保存校验或解锁失败的提示文案。 */
	ErrorMessage *ui.Signal[string]
	/** ToastMessage 保存复制成功等轻量反馈文案。 */
	ToastMessage *ui.Signal[string]

	// 首次设口令与解锁输入草稿（关闭/提交/锁定时强制清零）。
	PassphraseDraft        *ui.Signal[string]
	ConfirmPassphraseDraft *ui.Signal[string]

	// 一次性恢复密钥强确认门禁。
	RecoveryKeyDisplay *ui.Signal[string]
	RecoveryKeyAck     *ui.Signal[bool]

	// 解锁态下切换为恢复密钥重置模式。
	UseRecoveryMode  *ui.Signal[bool]
	RecoveryKeyInput *ui.Signal[string]

	// 管理态修改口令输入草稿。
	OldPassphraseDraft *ui.Signal[string]
	NewPassphraseDraft *ui.Signal[string]

	/** Actions 为安全服务回调集合。 */
	Actions VaultModalActions

	/** onEscape 由主面板注入，让 Esc 按全局浮层顺序逐层退出；独立使用时为空。 */
	onEscape func() bool
	// 弹窗自己写入的提示随界面语言更新；上层直接写入信号的文案保持写入时的语言。
	errorLive, busyLive, toastLive liveText
}

/**
 * NewVaultModalState 创建加密私密分组弹窗状态模型。
 * @param th 语义主题信号（nil 时回退默认暖玉琥珀）。
 * @param actions 安全层回调集合。
 * @returns 初始化完成的 VaultModalState 指针。
 */
func NewVaultModalState(th *ui.Signal[theme.Theme], actions VaultModalActions) *VaultModalState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &VaultModalState{
		Theme:                  th,
		Open:                   ui.NewSignal(false),
		Mode:                   ui.NewSignal(VaultModalSetup),
		VaultName:              ui.NewSignal(""),
		PinboardID:             ui.NewSignal[int64](0),
		Unlocked:               ui.NewSignal(false),
		AutoLockSeconds:        ui.NewSignal(300),
		Busy:                   ui.NewSignal(false),
		BusyText:               ui.NewSignal(""),
		ErrorMessage:           ui.NewSignal(""),
		ToastMessage:           ui.NewSignal(""),
		PassphraseDraft:        ui.NewSignal(""),
		ConfirmPassphraseDraft: ui.NewSignal(""),
		RecoveryKeyDisplay:     ui.NewSignal(""),
		RecoveryKeyAck:         ui.NewSignal(false),
		UseRecoveryMode:        ui.NewSignal(false),
		RecoveryKeyInput:       ui.NewSignal(""),
		OldPassphraseDraft:     ui.NewSignal(""),
		NewPassphraseDraft:     ui.NewSignal(""),
		Actions:                actions,
	}
}

/**
 * ClearDrafts 立即清零全部口令、恢复密钥与错误草稿信号，防止敏感输入滞留界面状态。
 */
func (st *VaultModalState) ClearDrafts() {
	st.PassphraseDraft.Set("")
	st.ConfirmPassphraseDraft.Set("")
	st.RecoveryKeyInput.Set("")
	st.OldPassphraseDraft.Set("")
	st.NewPassphraseDraft.Set("")
	st.ErrorMessage.Set("")
}

/**
 * OpenMode 切换流转态、清零旧草稿并打开私密分组弹窗。
 */
func (st *VaultModalState) OpenMode(mode VaultModalMode, vaultName string) {
	st.ClearDrafts()
	st.Busy.Set(false)
	st.BusyText.Set("")
	st.ToastMessage.Set("")
	st.UseRecoveryMode.Set(false)
	st.RecoveryKeyAck.Set(false)
	if strings.TrimSpace(vaultName) != "" {
		st.VaultName.Set(strings.TrimSpace(vaultName))
	}
	st.PinboardID.Set(0)
	st.Mode.Set(mode)
	st.Open.Set(true)
}

/**
 * OpenForPinboard 针对指定私密分组打开弹窗，并记录分组 ID 供回调辨认目标。
 */
func (st *VaultModalState) OpenForPinboard(mode VaultModalMode, board domain.Pinboard) {
	st.OpenMode(mode, board.Name)
	st.PinboardID.Set(board.ID)
}

/**
 * Dismiss 处理关闭按钮、点击遮罩与 Esc。恢复密钥只展示一次，未勾选已保存时拒绝关闭；
 * 已勾选时等同点击完成，保证上层一定收到 OnRecoveryKeySaved。
 */
func (st *VaultModalState) Dismiss() {
	if st.Mode.Peek() != VaultModalRecoveryKey {
		st.Close()
		return
	}
	if !st.RecoveryKeyAck.Peek() {
		st.errorLive.set(st.ErrorMessage, locales.VaultAckBeforeClose)
		return
	}
	st.ConfirmRecoveryKeySaved()
}

/**
 * HandleEscape 处理 Esc，弹窗打开时总是消费按键。
 * @returns 弹窗处于打开状态返回 true。
 */
func (st *VaultModalState) HandleEscape() bool {
	if !st.Open.Peek() {
		return false
	}
	st.Dismiss()
	return true
}

/**
 * ShowRecoveryKey 进入一次性恢复密钥强确认页并强制重置勾选门禁。
 * @param key 经 VaultService 生成的一次性恢复密钥文本。
 */
func (st *VaultModalState) ShowRecoveryKey(key string) {
	st.ClearDrafts()
	st.Busy.Set(false)
	st.BusyText.Set("")
	st.RecoveryKeyDisplay.Set(strings.TrimSpace(key))
	st.RecoveryKeyAck.Set(false)
	st.Mode.Set(VaultModalRecoveryKey)
	st.Open.Set(true)
}

/**
 * SetBusy 更新 Argon2id 派生或重加密加载态。
 */
func (st *VaultModalState) SetBusy(busy bool, msg string) {
	st.Busy.Set(busy)
	st.BusyText.Set(msg)
}

/**
 * SetError 结束加载态并展示失败提示文案。
 */
func (st *VaultModalState) SetError(msg string) {
	st.Busy.Set(false)
	st.BusyText.Set("")
	st.ErrorMessage.Set(strings.TrimSpace(msg))
}

/**
 * Close 关闭私密分组弹窗并强制清零全部敏感草稿与恢复密钥明文显示。
 */
func (st *VaultModalState) Close() {
	st.ClearDrafts()
	st.RecoveryKeyDisplay.Set("")
	st.RecoveryKeyAck.Set(false)
	st.UseRecoveryMode.Set(false)
	st.Busy.Set(false)
	st.BusyText.Set("")
	st.Open.Set(false)
	if st.Actions.OnClose != nil {
		st.Actions.OnClose()
	}
}

/**
 * SubmitSetup 校验首次设口令与确认口令后提交创建并立即清零口令草稿。
 */
func (st *VaultModalState) SubmitSetup() {
	if st.Busy.Peek() {
		return
	}
	pass := st.PassphraseDraft.Peek()
	confirm := st.ConfirmPassphraseDraft.Peek()
	if len([]rune(pass)) < 6 {
		st.errorLive.set(st.ErrorMessage, locales.VaultTooShort)
		return
	}
	if pass != confirm {
		st.errorLive.set(st.ErrorMessage, locales.VaultMismatch)
		return
	}
	st.ClearDrafts()
	st.Busy.Set(true)
	st.busyLive.set(st.BusyText, locales.VaultBusyDeriving)
	if st.Actions.OnCreateVault != nil {
		st.Actions.OnCreateVault(pass)
	}
}

/**
 * ConfirmRecoveryKeySaved 校验已勾选「我已离线保存恢复密钥」后完成初始化确认。
 */
func (st *VaultModalState) ConfirmRecoveryKeySaved() {
	if !st.RecoveryKeyAck.Peek() {
		st.errorLive.set(st.ErrorMessage, locales.VaultAckRequired)
		return
	}
	st.ClearDrafts()
	st.RecoveryKeyDisplay.Set("")
	st.RecoveryKeyAck.Set(false)
	st.Open.Set(false)
	if st.Actions.OnRecoveryKeySaved != nil {
		st.Actions.OnRecoveryKeySaved()
	}
}

/**
 * SubmitUnlock 提交口令解锁或恢复密钥重置请求，提交后立即清零输入草稿。
 */
func (st *VaultModalState) SubmitUnlock() {
	if st.Busy.Peek() {
		return
	}
	if st.UseRecoveryMode.Peek() {
		key := strings.TrimSpace(st.RecoveryKeyInput.Peek())
		newPass := st.NewPassphraseDraft.Peek()
		confirm := st.ConfirmPassphraseDraft.Peek()
		if key == "" {
			st.errorLive.set(st.ErrorMessage, locales.VaultRecoveryRequired)
			return
		}
		if len([]rune(newPass)) < 6 {
			st.errorLive.set(st.ErrorMessage, locales.VaultNewTooShort)
			return
		}
		if newPass != confirm {
			st.errorLive.set(st.ErrorMessage, locales.VaultNewMismatch)
			return
		}
		st.ClearDrafts()
		st.Busy.Set(true)
		st.busyLive.set(st.BusyText, locales.VaultBusyRecovering)
		if st.Actions.OnRecoverWithKey != nil {
			st.Actions.OnRecoverWithKey(key, newPass)
		}
		return
	}

	pass := st.PassphraseDraft.Peek()
	if pass == "" {
		st.errorLive.set(st.ErrorMessage, locales.VaultPassphraseRequired)
		return
	}
	st.ClearDrafts()
	st.Busy.Set(true)
	st.busyLive.set(st.BusyText, locales.VaultBusyUnlocking)
	if st.Actions.OnUnlock != nil {
		st.Actions.OnUnlock(pass)
	}
}

/**
 * SubmitChangePassphrase 在管理态校验旧口令与新口令后触发修改口令回调并清零草稿。
 */
func (st *VaultModalState) SubmitChangePassphrase() {
	if st.Busy.Peek() {
		return
	}
	oldPass := st.OldPassphraseDraft.Peek()
	newPass := st.NewPassphraseDraft.Peek()
	confirm := st.ConfirmPassphraseDraft.Peek()
	if oldPass == "" {
		st.errorLive.set(st.ErrorMessage, locales.VaultCurrentRequired)
		return
	}
	if len([]rune(newPass)) < 6 {
		st.errorLive.set(st.ErrorMessage, locales.VaultNewTooShort)
		return
	}
	if newPass != confirm {
		st.errorLive.set(st.ErrorMessage, locales.VaultNewMismatch)
		return
	}
	st.ClearDrafts()
	st.Busy.Set(true)
	st.busyLive.set(st.BusyText, locales.VaultBusyChanging)
	if st.Actions.OnChangePassphrase != nil {
		st.Actions.OnChangePassphrase(oldPass, newPass)
	}
}

/**
 * LockNow 立即清零草稿并触发锁定回调。
 */
func (st *VaultModalState) LockNow() {
	st.ClearDrafts()
	st.Unlocked.Set(false)
	if st.Actions.OnLockNow != nil {
		st.Actions.OnLockNow()
	}
	st.toastLive.set(st.ToastMessage, locales.VaultLockedNow)
}

/**
 * VaultModalOverlay 以模态毛玻璃浮层方式挂载宽 440px 私密分组弹窗。
 */
func VaultModalOverlay(st *VaultModalState) {
	ui.Show(st.Open, func() {
		ui.Overlay(func() {
			ui.Column().
				OnClick(func() {
					st.Dismiss()
				}).
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(20),
					s.Background(bindSignalBackdropScrim(st.Theme)),
				).
				Children(func() {
					renderVaultModalCard(st)
				})
		})
	})
}

/**
 * VaultModalView 返回独立渲染私密分组弹窗的视图函数（供 ui.NewTester 或独立窗使用）。
 */
func VaultModalView(st *VaultModalState) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Padding(16),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				renderVaultModalCard(st)
			})
	}
}

func renderVaultModalCard(st *VaultModalState) {
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st.onEscape != nil {
			st.onEscape()
			return
		}
		st.HandleEscape()
	})

	ui.Column().
		Label(locales.VaultDialogLabel).
		OnClick(func() {}).
		Style(
			s.Dynamic(func() s.Attr {
				t := st.Theme.Get()
				return s.Of(
					s.Width(440),
					s.MaxWidth(s.Fill),
					s.MaxHeight(s.Fill),
					s.Padding(22),
					s.Gap(14),
					s.Radius(t.Radius.XL),
					s.Overflow(s.Clip),
					s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
				)
			}),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			// 顶部图标与状态标题。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).
				Children(func() {
					ui.Row().
						Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Align(s.Center), s.Gap(8)).
						Children(func() {
							ui.Show(st.Unlocked, func() {
								renderSVGIcon(IconUnlock, 17, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusSuccess }))
							}, func() {
								renderSVGIcon(IconLock, 17, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
							})
							ui.Text(func() string {
								name := st.VaultName.Get()
								if name == "" {
									name = locales.VaultDefaultName()
								}
								switch st.Mode.Get() {
								case VaultModalRecoveryKey:
									return locales.VaultRecoveryTitle()
								case VaultModalUnlock:
									if st.UseRecoveryMode.Get() {
										return locales.VaultResetTitle()
									}
									return locales.VaultUnlockTitle(name)
								case VaultModalManage:
									return locales.VaultManageTitle()
								default:
									return locales.VaultSetupTitle(name)
								}
							}).Style(
								sansFontAttr(),
								// 分组名没有长度限制，标题单行省略，右上角的关闭按钮始终留在卡片内。
								s.Shrink(1),
								s.MinWidth(0),
								s.SingleLine(true),
								s.Ellipsis("…"),
								s.FontSize(16),
								s.FontWeight(s.Semibold),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
						})

					ui.ButtonBase().
						Label(locales.VaultCloseDialog).
						OnClick(func() {
							st.Dismiss()
						}).
						Style(
							s.Width(28),
							s.Height(28),
							s.Shrink(0),
							s.Radius(8),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Background(s.Transparent),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							renderSVGIcon(IconClose, 15, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary }))
						})
				})

			// 4 个流转态主体。底坞窗口最矮只有 320，主体在卡片内滚动，提示与错误固定在滚动区之外。
			ui.ScrollView().
				Style(s.Width(s.Fill), s.Grow(1), s.Shrink(1), s.MinHeight(0)).
				Children(func() {
					ui.DynamicOn(func() VaultModalMode {
						return st.Mode.Get()
					}, func(mode VaultModalMode) {
						switch mode {
						case VaultModalRecoveryKey:
							renderVaultRecoveryKeyBody(st)
						case VaultModalUnlock:
							renderVaultUnlockBody(st)
						case VaultModalManage:
							renderVaultManageBody(st)
						default:
							renderVaultSetupBody(st)
						}
					})
				})

			// 轻量反馈提示条。
			ui.Show(func() bool {
				return strings.TrimSpace(st.ToastMessage.Get()) != ""
			}, func() {
				ui.Text(func() string { return st.toastLive.text(st.ToastMessage) }).Style(
					sansFontAttr(),
					s.FontSize(12),
					s.FontWeight(s.Medium),
					s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
				)
			})

			// 后台 Argon2id 加载态指示。
			ui.Show(st.Busy, func() {
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(8, 12),
						s.Radius(10),
						s.Align(s.Center),
						s.Gap(8),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
					).
					Children(func() {
						ui.Spinner()
						ui.Text(func() string {
							if txt := strings.TrimSpace(st.busyLive.text(st.BusyText)); txt != "" {
								return txt
							}
							return locales.VaultBusy()
						}).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					})
			})

			// 错误提示条。
			ui.Show(func() bool {
				return strings.TrimSpace(st.ErrorMessage.Get()) != ""
			}, func() {
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(8, 12),
						s.Radius(10),
						s.Align(s.Center),
						s.Gap(8),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.DiffDelBg })),
					).
					Children(func() {
						renderSVGIcon(IconAlertTriangle, 14, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger }))
						ui.Text(func() string { return st.errorLive.text(st.ErrorMessage) }).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
						)
					})
			})
		})
}

func renderVaultSetupBody(st *VaultModalState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(10)).
		Children(func() {
			ui.Text(locales.VaultSetupAbout).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.LineHeight(1.45),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			passInp := ui.TextInputBase(st.PassphraseDraft).
				Password(true).
				Placeholder(locales.VaultSetupPlaceholder)
			passInp.Element.
				Label(locales.VaultSetupInput).
				AutoFocus().
				Style(vaultInputStyle(st.Theme, false))

			// 口令强度条（弱 / 中 / 强）。
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(4)).
				Children(func() {
					ui.Row().
						Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
						Children(func() {
							ui.Text(locales.VaultStrength).Style(
								sansFontAttr(),
								s.FontSize(11),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
							)
							ui.Text(func() string {
								lv, _ := EvaluatePassphraseStrength(st.PassphraseDraft.Get())
								return strengthLabel(lv)
							}).Style(
								sansFontAttr(),
								s.FontSize(11),
								s.FontWeight(s.Semibold),
								s.TextColor(func() s.Color {
									t := st.Theme.Get()
									lv, _ := EvaluatePassphraseStrength(st.PassphraseDraft.Get())
									switch lv {
									case StrengthStrong:
										return t.StatusSuccess.ToStyleColor()
									case StrengthMedium:
										return t.AccentText.ToStyleColor()
									case StrengthWeak:
										return t.StatusDanger.ToStyleColor()
									default:
										return t.TextSubtle.ToStyleColor()
									}
								}),
							)
						})

					ui.ProgressBar(func() float64 {
						_, ratio := EvaluatePassphraseStrength(st.PassphraseDraft.Get())
						return ratio
					}).Style(
						s.Width(s.Fill),
						s.Height(5),
						s.Radius(3),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
						s.TextColor(func() s.Color {
							t := st.Theme.Get()
							lv, _ := EvaluatePassphraseStrength(st.PassphraseDraft.Get())
							switch lv {
							case StrengthStrong:
								return t.StatusSuccess.ToStyleColor()
							case StrengthMedium:
								return t.AccentSwatch.ToStyleColor()
							default:
								return t.StatusDanger.ToStyleColor()
							}
						}),
					)
				})

			confirmInp := ui.TextInputBase(st.ConfirmPassphraseDraft).
				Password(true).
				Placeholder(locales.VaultConfirmPlaceholder).
				OnSubmit(func() { st.SubmitSetup() })
			confirmInp.Element.
				Label(locales.VaultConfirmInput).
				Style(vaultInputStyle(st.Theme, false))

			ui.Row().
				Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).
				Children(func() {
					signalPillButton(st.Theme, locales.CommonCancel, false, func() { st.Close() })
					signalPillButton(st.Theme, locales.VaultCreateButton, true, func() { st.SubmitSetup() })
				})
		})
}

func renderVaultRecoveryKeyBody(st *VaultModalState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(12)).
		Children(func() {
			ui.Text(locales.VaultRecoveryAbout).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.LineHeight(1.45),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			// 等宽分段展示恢复密钥 + 复制按钮。
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Padding(14),
					s.Radius(12),
					s.Gap(10),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Row().
						Style(s.Align(s.Center), s.Gap(8)).
						Children(func() {
							renderSVGIcon(IconKey, 15, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
							ui.Text(locales.VaultRecoveryKey).Style(
								sansFontAttr(),
								s.FontSize(11.5),
								s.FontWeight(s.Medium),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
							)
						})

					ui.Text(st.RecoveryKeyDisplay).Style(
						monoFontAttr(),
						s.FontSize(15),
						s.FontWeight(s.Semibold),
						s.LineHeight(1.5),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)

					ui.Row().
						Style(s.Width(s.Fill), s.Justify(s.End)).
						Children(func() {
							signalPillButton(st.Theme, locales.VaultCopyRecoveryKey, false, func() {
								// 密钥只展示这一次，没有确认写入成功就不能提示已复制。
								if st.Actions.OnCopyRecoveryKey != nil {
									st.Actions.OnCopyRecoveryKey(st.RecoveryKeyDisplay.Peek())
								}
							})
						})
				})

			// 强制勾选门禁。
			signalCheckbox(st.Theme, st.RecoveryKeyAck, locales.VaultAck, func() { st.ErrorMessage.Set("") })

			ui.Row().
				Style(s.Width(s.Fill), s.Justify(s.End)).
				Children(func() {
					btn := ui.ButtonBase().
						Label(locales.VaultFinishButton).
						Disabled(func() bool { return !st.RecoveryKeyAck.Get() }).
						OnClick(func() { st.ConfirmRecoveryKeySaved() }).
						Style(
							s.Padding(8, 16),
							s.Radius(10),
							s.Cursor(s.CursorPointer),
							s.Background(func() s.Color {
								t := st.Theme.Get()
								if !st.RecoveryKeyAck.Get() {
									return t.InsetBg.ToStyleColor()
								}
								return t.FocusedCardBg.ToStyleColor()
							}),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							ui.Text(locales.VaultFinishButton).Style(
								sansFontAttr(),
								s.FontSize(12.5),
								s.FontWeight(s.Semibold),
								s.TextColor(func() s.Color {
									t := st.Theme.Get()
									if !st.RecoveryKeyAck.Get() {
										return t.TextSubtle.ToStyleColor()
									}
									return t.AccentText.ToStyleColor()
								}),
							)
						})
					_ = btn
				})
		})
}

func renderVaultUnlockBody(st *VaultModalState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(10)).
		Children(func() {
			ui.Show(st.UseRecoveryMode, func() {
				ui.Text(locales.VaultResetAbout).Style(
					sansFontAttr(),
					s.FontSize(12),
					s.LineHeight(1.45),
					s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
				recInp := ui.TextInputBase(st.RecoveryKeyInput).Placeholder(locales.VaultRecoveryPlaceholder)
				recInp.Element.
					Label(locales.VaultRecoveryInput).
					AutoFocus().
					Style(vaultInputStyle(st.Theme, false))

				newInp := ui.TextInputBase(st.NewPassphraseDraft).
					Password(true).
					Placeholder(locales.VaultResetNewPlaceholder)
				newInp.Element.
					Label(locales.VaultResetNewInput).
					Style(vaultInputStyle(st.Theme, false))

				confirmInp := ui.TextInputBase(st.ConfirmPassphraseDraft).
					Password(true).
					Placeholder(locales.VaultResetConfirmPlaceholder).
					OnSubmit(func() { st.SubmitUnlock() })
				confirmInp.Element.
					Label(locales.VaultResetConfirmInput).
					Style(vaultInputStyle(st.Theme, false))
			}, func() {
				ui.Text(locales.VaultUnlockAbout).Style(
					sansFontAttr(),
					s.FontSize(12),
					s.LineHeight(1.45),
					s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)

				passInp := ui.TextInputBase(st.PassphraseDraft).
					Password(true).
					Placeholder(locales.VaultUnlockPlaceholder).
					OnSubmit(func() { st.SubmitUnlock() })
				passInp.Element.
					Label(locales.VaultUnlockInput).
					AutoFocus().
					Style(vaultInputStyle(st.Theme, false))
			})

			ui.Row().
				// 英文按钮较长，侧边停靠的窄面板放不下时换行。
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
				Children(func() {
					ui.ButtonBase().
						Label(locales.VaultToggleRecovery).
						OnClick(func() {
							st.ClearDrafts()
							st.UseRecoveryMode.Set(!st.UseRecoveryMode.Peek())
						}).
						Style(
							s.Padding(4, 6),
							s.Radius(6),
							s.Cursor(s.CursorPointer),
							s.Background(s.Transparent),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							ui.Text(func() string {
								if st.UseRecoveryMode.Get() {
									return locales.VaultUsePassphrase()
								}
								return locales.VaultUseRecoveryKey()
							}).Style(
								sansFontAttr(),
								s.FontSize(11.5),
								s.FontWeight(s.Medium),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})

					ui.Row().
						Style(s.Align(s.Center), s.Gap(8)).
						Children(func() {
							signalPillButton(st.Theme, locales.CommonCancel, false, func() { st.Close() })
							ui.Show(st.UseRecoveryMode, func() {
								signalPillButton(st.Theme, locales.VaultResetButton, true, func() { st.SubmitUnlock() })
							}, func() {
								signalPillButton(st.Theme, locales.VaultUnlockButton, true, func() { st.SubmitUnlock() })
							})
						})
				})
		})
}

func renderVaultManageBody(st *VaultModalState) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(12)).
		Children(func() {
			// 当前锁定状态与立即锁定操作。
			ui.Row().
				Style(
					s.Width(s.Fill),
					s.Padding(12, 14),
					s.Radius(12),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Text(func() string {
						if st.Unlocked.Get() {
							return locales.VaultStatusUnlocked()
						}
						return locales.VaultStatusLocked()
					}).Style(
						sansFontAttr(),
						s.FontSize(12.5),
						s.FontWeight(s.Medium),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)

					signalPillButton(st.Theme, locales.VaultLockNow, false, func() { st.LockNow() })
				})

			// 自动锁定超时档位。
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(6)).
				Children(func() {
					ui.Text(locales.VaultAutoLock).Style(
						sansFontAttr(),
						s.FontSize(11.5),
						s.FontWeight(s.Medium),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
					ui.Row().
						Style(s.Gap(6), s.Wrap(true)).
						Children(func() {
							presets := []struct {
								sec   int
								label func() string
							}{
								{300, func() string { return locales.CommonMinutes(5) }},
								{900, func() string { return locales.CommonMinutes(15) }},
								{1800, func() string { return locales.CommonMinutes(30) }},
								{0, locales.VaultAutoLockOnHide},
							}
							for _, p := range presets {
								item := p
								active := ui.NewMemo(func() bool {
									return st.AutoLockSeconds.Get() == item.sec
								})
								ui.ButtonBase().
									Label(func() string { return locales.VaultAutoLockOption(item.label()) }).
									OnClick(func() {
										st.AutoLockSeconds.Set(item.sec)
										if st.Actions.OnAutoLockChange != nil {
											st.Actions.OnAutoLockChange(item.sec)
										}
									}).
									Style(
										s.Padding(5, 10),
										s.Radius(8),
										s.Cursor(s.CursorPointer),
										s.Background(func() s.Color {
											t := st.Theme.Get()
											if active.Get() {
												return t.FocusedCardBg.ToStyleColor()
											}
											return t.InsetBg.ToStyleColor()
										}),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									).
									Children(func() {
										ui.Text(item.label).Style(
											sansFontAttr(),
											s.FontSize(11.5),
											s.FontWeight(func() s.Weight {
												if active.Get() {
													return s.Semibold
												}
												return s.Regular
											}),
											s.TextColor(func() s.Color {
												t := st.Theme.Get()
												if active.Get() {
													return t.AccentText.ToStyleColor()
												}
												return t.TextSecondary.ToStyleColor()
											}),
										)
									})
							}
						})
				})

			// 修改口令区块。
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Padding(12, 14),
					s.Radius(12),
					s.Gap(8),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Text(locales.VaultChangeTitle).Style(
						sansFontAttr(),
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					oldInp := ui.TextInputBase(st.OldPassphraseDraft).
						Password(true).
						Placeholder(locales.VaultCurrentPlaceholder)
					oldInp.Element.
						Label(locales.VaultCurrentInput).
						Style(vaultInputStyle(st.Theme, true))

					newInp := ui.TextInputBase(st.NewPassphraseDraft).
						Password(true).
						Placeholder(locales.VaultNewPlaceholder)
					newInp.Element.
						Label(locales.VaultNewInput).
						Style(vaultInputStyle(st.Theme, true))

					confirmInp := ui.TextInputBase(st.ConfirmPassphraseDraft).
						Password(true).
						Placeholder(locales.VaultChangeConfirmPlaceholder).
						OnSubmit(func() { st.SubmitChangePassphrase() })
					confirmInp.Element.
						Label(locales.VaultChangeConfirmInput).
						Style(vaultInputStyle(st.Theme, true))

					ui.Row().
						Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).
						Children(func() {
							signalPillButton(st.Theme, locales.CommonClose, false, func() { st.Close() })
							signalPillButton(st.Theme, locales.VaultChangeButton, true, func() { st.SubmitChangePassphrase() })
						})
				})
		})
}

/**
 * vaultInputStyle 返回口令输入框样式。底色须与所在层级错开，浅色主题下才看得出输入区域。
 * @param onInset 输入框是否位于 InsetBg 沉降块内。
 */
func vaultInputStyle(th *ui.Signal[theme.Theme], onInset bool) s.Attr {
	return s.Of(
		s.Width(s.Fill),
		s.Padding(8, 12),
		s.Radius(10),
		s.FontSize(13),
		s.Background(bindSignalThemeColor(th, func(t theme.Theme) theme.RGBA {
			if onInset {
				return t.CardDefault
			}
			return t.InsetBg
		})),
		s.TextColor(bindSignalThemeColor(th, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
		s.PlaceholderColor(bindSignalThemeColor(th, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
	)
}

func signalPillButton[V ui.StringValue](th *ui.Signal[theme.Theme], label V, primary bool, onClick func()) {
	colorFn := func() s.Color {
		t := th.Get()
		if primary {
			return t.AccentText.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(7, 14),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := th.Get()
				if primary {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if primary {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(colorFn),
			)
		})
}

func bindSignalBackdropScrim(th *ui.Signal[theme.Theme]) func() s.Color {
	return func() s.Color {
		t := th.Get()
		if t.Dark {
			return t.Background.WithAlpha(0.56).ToStyleColor()
		}
		return t.ShadowColor.WithAlpha(0.24).ToStyleColor()
	}
}
