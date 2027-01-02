/**
 * @file internal/ui/confirm_dialog.go
 * @description 通用无边框毛玻璃二次确认弹窗（用于彻底清空 24 小时回收站、缩短保留期与删除分组等高风险操作）。
 * 严格遵循 DESIGN.md 无边框毛玻璃设计规范：零 1px 硬边框、危险操作着 StatusDanger、支持 Esc 一键取消与可选双项动作。
 */
package ui

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * ConfirmDialogSpec 描述一次二次确认弹窗的标题、正文说明与按钮动作配置。
 */
type ConfirmDialogSpec struct {
	/** Title 为弹窗主标题（如「确认彻底清空回收站」）。 */
	Title string
	/** Message 为不可撤销风险提示正文。 */
	Message string
	/** ConfirmLabel 为主确认按钮文案，留空默认「确认」。 */
	ConfirmLabel string
	/** ConfirmDanger 为 true 时主确认按钮采用危险红警示色（StatusDanger）。 */
	ConfirmDanger bool
	/** SecondaryLabel 为可选的第二确认按钮文案（例如删组时「仅删分组保留历史」）。 */
	SecondaryLabel string
	/** SecondaryDanger 为 true 时第二确认按钮同样采用危险红警示色。 */
	SecondaryDanger bool
	/** CancelLabel 为取消按钮文案，留空默认「取消」。 */
	CancelLabel string
	/** OnConfirm 点击主确认按钮时触发。 */
	OnConfirm func()
	/** OnSecondary 点击可选第二按钮时触发。 */
	OnSecondary func()
	/** OnCancel 点击取消、点击遮罩或按 Esc 时触发。 */
	OnCancel func()
	/** rebuild 按当前语言重新生成规格，由 ShowLive 设置。 */
	rebuild func() ConfirmDialogSpec
}

/**
 * ConfirmDialogState 持有通用二次确认弹窗的显隐与规格信号状态。
 */
type ConfirmDialogState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Open 控制二次确认浮层的显示状态。 */
	Open *ui.Signal[bool]
	/** Spec 保存当前展示的确认内容与回调配置。 */
	Spec *ui.Signal[ConfirmDialogSpec]
}

/**
 * NewConfirmDialogState 创建通用二次确认弹窗状态模型。
 * @param th 语义主题信号（nil 时回退默认暖玉琥珀）。
 * @returns 初始化完成的 ConfirmDialogState 指针。
 */
func NewConfirmDialogState(th *ui.Signal[theme.Theme]) *ConfirmDialogState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &ConfirmDialogState{
		Theme: th,
		Open:  ui.NewSignal(false),
		Spec:  ui.NewSignalFunc(ConfirmDialogSpec{}, nil),
	}
}

/**
 * Show 填充规格并打开二次确认弹窗。
 * @param spec 弹窗文案与回调配置。
 */
func (st *ConfirmDialogState) Show(spec ConfirmDialogSpec) {
	if strings.TrimSpace(spec.ConfirmLabel) == "" {
		spec.ConfirmLabel = locales.CommonConfirm()
	}
	if strings.TrimSpace(spec.CancelLabel) == "" {
		spec.CancelLabel = locales.CommonCancel()
	}
	st.Spec.Set(spec)
	st.Open.Set(true)
}

/**
 * ShowLive 打开文案跟随界面语言的二次确认弹窗。
 * @param build 生成规格，弹窗显示期间语言变化时会再次调用，因此只能使用已经取出的值，不得读取信号或产生副作用。
 */
func (st *ConfirmDialogState) ShowLive(build func() ConfirmDialogSpec) {
	spec := build()
	spec.rebuild = build
	st.Show(spec)
}

/** texts 返回用于展示的规格，在绑定中调用时随语言更新。回调仍以 Spec 中保存的为准。 */
func (st *ConfirmDialogState) texts() ConfirmDialogSpec {
	spec := st.Spec.Get()
	if spec.rebuild != nil {
		return spec.rebuild()
	}
	return spec
}

/**
 * Close 静默关闭二次确认弹窗。
 */
func (st *ConfirmDialogState) Close() {
	st.Open.Set(false)
}

/**
 * Confirm 关闭弹窗并执行主确认回调。
 */
func (st *ConfirmDialogState) Confirm() {
	spec := st.Spec.Peek()
	st.Open.Set(false)
	if spec.OnConfirm != nil {
		spec.OnConfirm()
	}
}

/**
 * Secondary 关闭弹窗并执行第二选项回调。
 */
func (st *ConfirmDialogState) Secondary() {
	spec := st.Spec.Peek()
	st.Open.Set(false)
	if spec.OnSecondary != nil {
		spec.OnSecondary()
	}
}

/**
 * Cancel 关闭弹窗并执行取消回调。
 */
func (st *ConfirmDialogState) Cancel() {
	spec := st.Spec.Peek()
	st.Open.Set(false)
	if spec.OnCancel != nil {
		spec.OnCancel()
	}
}

/**
 * ConfirmDialogView 返回独立挂载的二次确认弹窗视图函数，便于单元测试直接验证。
 * @param st 二次确认状态模型。
 * @returns 符合 MyGo 单次构建规范的视图函数。
 */
func ConfirmDialogView(st *ConfirmDialogState) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))
		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(s.Width(s.Fill), s.Height(s.Fill), sansFontAttr(), s.Background(s.Transparent)).
			Children(func() {
				ConfirmDialogOverlay(st)
			})
	}
}

/**
 * ConfirmDialogOverlay 在任意父视图顶层按需渲染无边框毛玻璃二次确认浮层。
 * 点击外部柔雾遮罩或按下 Esc 键均安全取消关闭。
 * @param st 二次确认状态模型。
 */
func ConfirmDialogOverlay(st *ConfirmDialogState) {
	ui.Show(st.Open, func() {
		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() {
				if st.Open.Peek() {
					st.Cancel()
				}
			})

			ui.Column().
				OnClick(func() {
					st.Cancel()
				}).
				Modal().
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(24),
					s.Background(func() s.Color {
						t := st.Theme.Get()
						if t.Dark {
							return t.Background.WithAlpha(0.58).ToStyleColor()
						}
						return t.ShadowColor.WithAlpha(0.24).ToStyleColor()
					}),
				).
				Children(func() {
					ui.Column().
						Label(locales.TrashDialogLabel).
						OnClick(func() {}).
						Style(
							s.Dynamic(func() s.Attr {
								t := st.Theme.Get()
								return s.Of(
									s.Width(s.Fill),
									s.MaxWidth(420),
									s.Background(t.PanelGlass.Over(t.Background).WithAlpha(1).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(20),
									s.Gap(14),
								)
							}),
							bindSignalShadow(st.Theme),
						).
						Children(func() {
							ui.Text(func() string {
								return st.texts().Title
							}).Style(
								sansFontAttr(),
								s.FontSize(16),
								s.FontWeight(s.Semibold),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)

							ui.Show(func() bool {
								return strings.TrimSpace(st.texts().Message) != ""
							}, func() {
								ui.Text(func() string {
									return st.texts().Message
								}).Style(
									sansFontAttr(),
									s.FontSize(12.5),
									s.LineHeight(1.5),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
								)
							})

							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Align(s.Center),
									s.Justify(s.End),
									s.Gap(8),
									s.Wrap(true),
								).
								Children(func() {
									// 取消按钮。
									confirmDialogButton(
										st,
										func() string {
											lbl := strings.TrimSpace(st.texts().CancelLabel)
											if lbl == "" {
												return locales.CommonCancel()
											}
											return lbl
										},
										func() bool { return false },
										func() bool { return false },
										func() { st.Cancel() },
									).AutoFocus() // 默认落在取消，误按回车不会执行删除或清空。

									// 可选第二动作按钮（如「仅删分组保留历史」）。
									ui.Show(func() bool {
										return strings.TrimSpace(st.texts().SecondaryLabel) != ""
									}, func() {
										confirmDialogButton(
											st,
											func() string { return st.texts().SecondaryLabel },
											func() bool { return false },
											func() bool { return st.Spec.Get().SecondaryDanger },
											func() { st.Secondary() },
										)
									})

									// 主确认按钮（支持危险警示色 StatusDanger）。
									confirmDialogButton(
										st,
										func() string {
											lbl := strings.TrimSpace(st.texts().ConfirmLabel)
											if lbl == "" {
												return locales.CommonConfirm()
											}
											return lbl
										},
										func() bool { return !st.Spec.Get().ConfirmDanger },
										func() bool { return st.Spec.Get().ConfirmDanger },
										func() { st.Confirm() },
									)
								})
						})
				})
		})
	})
}

func confirmDialogButton(
	st *ConfirmDialogState,
	labelFn func() string,
	accentFn func() bool,
	dangerFn func() bool,
	onClick func(),
) ui.Element {
	return ui.ButtonBase().
		Label(labelFn).
		OnClick(onClick).
		Style(
			s.Padding(7, 14),
			s.Radius(10),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if dangerFn() {
					return t.DiffDelBg.ToStyleColor()
				}
				if accentFn() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(labelFn).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if dangerFn() || accentFn() {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if dangerFn() {
						return t.StatusDanger.ToStyleColor()
					}
					if accentFn() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextPrimary.ToStyleColor()
				}),
			)
		})
}
