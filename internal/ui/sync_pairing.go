/**
 * @file internal/ui/sync_pairing.go
 * @description 局域网配对弹窗。对方发起配对时用户往往停在别的页面，配对窗口又只有两分钟，
 * 因此配对码与确认按钮放在独立弹窗里，在居中、抽屉与底坞三态以及独立设置窗中都无需滚动即可看到。
 */
package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * pairingShown 判断配对弹窗是否正在显示（使用 Peek，供处理器调用）。配对只属于局域网直连，换成其他传输方式后不再呈现。
 */
func (y *SyncSettingsState) pairingShown() bool {
	return y.Pairing.Peek().Phase != SyncPairingNone && y.Transport.Peek() == domain.SyncTransportLAN
}

/**
 * SyncPairingOverlay 渲染进行中的配对，主面板与独立设置窗各挂载一份，共用同一状态。
 */
func SyncPairingOverlay(state *PanelState) {
	type layer struct{ pairing, aboveSettings bool }
	// 浮层按打开的先后叠放，设置页在配对开始之后打开时需要重建，弹窗才能回到最上层。
	ui.DynamicOn(func() layer {
		if state.Sync.Pairing.Get().Phase == SyncPairingNone || state.Sync.Transport.Get() != domain.SyncTransportLAN {
			return layer{}
		}
		return layer{pairing: true, aboveSettings: state.SettingsOpen.Get()}
	}, func(l layer) {
		if !l.pairing {
			return
		}
		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() { state.HandleEscape() })
			// 点击遮罩不关闭：误触会让对方收到拒绝，并消耗一次配对机会。
			ui.Column().
				OnClick(func() {}).
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(14),
					s.Background(bindBackdropScrim(state)),
				).
				Children(func() { syncPairingCard(state) })
		})
	})
}

/**
 * syncPairingCard 渲染配对进展。核对阶段的文案与按钮都强调两端一致：
 * 配对码由双方各自算出，不一致意味着连接可能被第三方截住。说明文字放不下时只滚动中部，标题、配对码与按钮始终可见。
 */
func syncPairingCard(state *PanelState) {
	y := state.Sync
	phase := ui.NewMemo(func() SyncPairingPhase { return y.Pairing.Get().Phase })
	name := func() string { return syncDeviceName(y.Pairing.Get().DeviceName) }
	title := func() string {
		switch phase.Get() {
		case SyncPairingConnecting:
			return locales.SyncPairConnecting(name())
		case SyncPairingCompare:
			if y.Pairing.Get().Incoming {
				return locales.SyncPairIncoming(name())
			}
			return locales.SyncPairOutgoing(name())
		case SyncPairingWaiting:
			return locales.SyncPairWaiting(name())
		default:
			return locales.SyncPairFailed(name())
		}
	}
	// 焦点停在弹窗本身，习惯性按下的回车或空格不会被当作确认。
	var card ui.Element
	ui.Watch(phase.Get, func(_, _ SyncPairingPhase) { card.Focus() })
	ui.Column().
		Label(locales.SyncPairDialog).
		Ref(&card).
		TabStop(false).
		AutoFocus().
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				return s.Of(
					s.Width(440),
					s.MaxWidth(s.Fill),
					s.MaxHeight(s.Fill),
					s.Padding(20),
					s.Gap(12),
					s.Radius(t.Radius.XL),
					s.Overflow(s.Clip),
					s.Background(t.PanelGlass.WithAlpha(0.97).ToStyleColor()),
				)
			}),
			bindPanelShadow(state),
		).
		Children(func() {
			ui.Text(title).Style(
				sansFontAttr(), s.Width(s.Fill), s.Shrink(0), s.FontSize(15), s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Show(func() bool { return phase.Get() == SyncPairingCompare }, func() {
				ui.Text(func() string { return formatPairingCode(y.Pairing.Get().Code) }).
					Style(
						monoFontAttr(), s.Width(s.Fill), s.Shrink(0), s.FontSize(30), s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
			})
			ui.ScrollView().
				Style(s.Width(s.Fill), s.Grow(1), s.Shrink(1), s.MinHeight(0)).
				Children(func() {
					ui.DynamicOn(phase.Get, func(p SyncPairingPhase) {
						switch p {
						case SyncPairingConnecting:
							settingsNote(state, locales.SyncPairConnectingNote)
						case SyncPairingCompare:
							settingsNote(state, locales.SyncPairCompareNote)
						case SyncPairingWaiting:
							settingsNote(state, locales.SyncPairWaitingNote)
						default:
							settingsErrorBar(state, func() string {
								if msg := y.pairingError.current(y.Pairing.Get().Error); msg != "" {
									return msg
								}
								return locales.SyncPairIncomplete()
							})
						}
					})
				})
			ui.Row().
				Style(s.Width(s.Fill), s.Shrink(0), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Wrap(true)).
				Children(func() {
					ui.DynamicOn(phase.Get, func(p SyncPairingPhase) {
						switch p {
						case SyncPairingCompare:
							settingsActionButton(state, locales.SyncPairMismatch, false, nil, y.cancelPairing)
							settingsActionButton(state, locales.SyncPairMatch, true, nil, y.confirmPairing)
						case SyncPairingFailed:
							settingsActionButton(state, locales.SyncPairGotIt, true, nil, y.cancelPairing)
						default:
							settingsActionButton(state, locales.SyncPairCancel, false, nil, y.cancelPairing)
						}
					})
				})
		})
}
