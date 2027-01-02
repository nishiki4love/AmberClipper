/**
 * @file internal/ui/collage_bar.go
 * @description 主面板多选批量操作轻条与多选图片一键拼图配置浮层（P1）。
 * 严格遵循 DESIGN.md 无边框毛玻璃设计规范：零 1px 硬边框、中点分隔与四套语义主题联动。
 */
package ui

import (
	"fmt"
	"strings"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

var collageBackgroundSwatches = []struct {
	hex   string
	label func() string
}{
	{"#FAF8F4", locales.ToolsCollageWarm},
	{"#EDF4FA", locales.ToolsCollageIce},
	{"#14171E", locales.ToolsCollageSmoke},
	{"#FFFFFF", locales.ToolsCollageWhite},
}

/**
 * BatchSelectionBar 在主面板多选条数 >= 2 时于卡片区与底栏之间展示无边框批量操作轻条。
 * 选中 >= 2 张图片时自动凸显主焦点「拼图」按钮，其余场景提供合并粘贴、加入队列与批量删除。
 * @param state 主面板响应式状态模型。
 */
func BatchSelectionBar(state *PanelState) {
	ui.Show(func() bool {
		return state.MultiSelectCountReactive() >= 2
	}, func() {
		ui.Row().
			Label(locales.ToolsBatchBarLabel).
			Style(
				s.Width(s.Fill),
				s.Padding(8, 14),
				s.Radius(12),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(10),
				s.Wrap(true),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
			).
			Children(func() {
				// 左侧已选数量统计（中点分隔）。
				ui.Text(func() string {
					total := state.MultiSelectCountReactive()
					imgs := state.SelectedImageCountReactive()
					if imgs >= 2 {
						return locales.ToolsBatchSelectedImages(total, imgs)
					}
					return locales.ToolsBatchSelected(total)
				}).Style(
					sansFontAttr(),
					s.FontSize(12),
					s.FontWeight(s.Semibold),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
				)

				// 右侧批量操作轻按钮组。
				ui.Row().
					Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
					Children(func() {
						ui.Show(func() bool {
							return state.SelectedImageCountReactive() >= 2
						}, func() {
							ui.ButtonBase().
								Label(locales.ToolsBatchCollage).
								OnClick(func() {
									state.OpenCollageModal()
								}).
								Style(
									s.Padding(5, 12),
									s.Radius(9999),
									s.Gap(5),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
									s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentSwatch })),
								).
								Children(func() {
									renderSVGIcon(IconCollage, 14, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentSwatchText }))
									ui.Text(locales.ToolsBatchCollage).Style(
										sansFontAttr(),
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentSwatchText })),
									)
								})
						})

						borderlessActionButton(state, locales.ToolsBatchMergePaste, false, func() {
							items := state.SelectedItems()
							if state.Actions.OnMergePaste != nil {
								state.Actions.OnMergePaste(items)
							} else {
								state.ShowToast(locales.ToolsBatchMergePasted(len(items)))
							}
							state.ClearMultiSelect()
						})

						metaDot(state)

						borderlessActionButton(state, locales.ToolsBatchEnqueue, false, func() {
							state.EnqueueSelectedItems()
						})

						metaDot(state)

						borderlessActionButton(state, locales.ToolsBatchAssign, false, nil).
							Menu(func(m *ui.Menu) {
								buildAssignMenu(state, m, state.SelectedItems())
							})

						metaDot(state)

						ui.ButtonBase().
							Label(locales.ToolsBatchDelete).
							OnClick(func() {
								items := state.SelectedItems()
								if state.Actions.OnBatchDelete != nil {
									state.Actions.OnBatchDelete(items)
								} else {
									state.ShowToast(locales.ToolsBatchTrashed(len(items)))
								}
								state.ClearMultiSelect()
							}).
							Style(
								s.Padding(4, 8),
								s.Radius(8),
								s.Cursor(s.CursorPointer),
								s.Background(s.Transparent),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(locales.ToolsBatchDelete).Style(
									sansFontAttr(),
									s.FontSize(12),
									s.FontWeight(s.Medium),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
								)
							})

						metaDot(state)

						borderlessActionButton(state, locales.ToolsBatchClear, false, func() {
							state.ClearMultiSelect()
						})
					})
			})
	})
}

/**
 * CollageModalOverlay 渲染多选图片一键拼图配置无边框毛玻璃浮层。
 * 支持纵向长图、横向对比、宫格拼接、间距与对齐选择、异步缩略预览以及合成并复制或转入标注。
 * @param state 主面板响应式状态模型。
 */
func CollageModalOverlay(state *PanelState) {
	ui.Show(state.CollageOpen, func() {
		c := ui.Current()

		// 当拼图浮层打开或配置变更时，按需异步生成拼图实时缩略预览位图。
		ui.Effect(func() {
			cfg := state.CollageConfig.Get()
			imgs := state.SelectedImageItemsReactive()
			builder := state.Actions.OnBuildCollagePreview

			var canceled atomic.Bool
			ui.OnCleanup(func() {
				canceled.Store(true)
			})

			if builder == nil || len(imgs) < 2 {
				return
			}

			go func(items []domain.ClipItem, opts domain.CollageSettings) {
				if canceled.Load() {
					return
				}
				bmp, err := builder(items, opts)
				if err != nil || canceled.Load() {
					return
				}
				PostUpdate(c, func() {
					if !canceled.Load() {
						state.CollagePreview.Set(bmp)
					}
				})
			}(imgs, cfg)
		})

		ui.Overlay(func() {
			ui.Column().
				OnClick(func() {
					state.CloseCollageModal()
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
						Label(locales.ToolsCollageLabel).
						OnClick(func() {}).
						Style(
							s.Dynamic(func() s.Attr {
								t := state.Theme.Get()
								return s.Of(
									s.Width(s.Fill),
									s.MaxWidth(680),
									s.MaxHeight(s.Percent(100)),
									s.Background(t.PanelGlass.WithAlpha(0.96).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(20),
									s.Gap(16),
									s.Overflow(s.Clip),
								)
							}),
							bindPanelShadow(state),
						).
						Children(func() {
							// 顶部标题与参与拼图数量。
							ui.Row().
								Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
								Children(func() {
									ui.Row().
										Style(s.Align(s.Center), s.Gap(8)).
										Children(func() {
											renderSVGIcon(IconCollage, 17, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
											ui.Text(locales.ToolsCollageTitle).Style(
												sansFontAttr(),
												s.FontSize(16),
												s.FontWeight(s.Semibold),
												s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
											)
											metaDot(state)
											ui.Text(func() string {
												return locales.ToolsCollageCount(state.SelectedImageCountReactive())
											}).Style(
												monoFontAttr(),
												s.FontSize(12),
												s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
											)
										})

									borderlessActionButton(state, locales.ToolsCollageClose, false, func() {
										state.CloseCollageModal()
									})
								})

							// 双栏主体：左侧实时拼图预览，右侧排版配置。
							// 侧边抽屉放不下双栏时上下排列，超出高度的部分在卡片内滚动。
							ui.ScrollView().
								Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)).
								Children(func() {
									ui.Row().
										Style(s.Width(s.Fill), s.Align(s.Stretch), s.Justify(s.Center), s.Gap(16), s.Wrap(true)).
										Children(func() {
											collagePreviewPane(state)
											collageConfigPane(state)
										})
								})

							// 底部输出动作栏。
							ui.Row().
								Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
								Children(func() {
									ui.Text(locales.ToolsCollageNote).Style(
										sansFontAttr(),
										s.FontSize(11),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
									)
									ui.Row().
										Style(s.Align(s.Center), s.Gap(8)).
										Children(func() {
											borderlessPillButton(state, locales.CommonCancel, nil, func() {
												state.CloseCollageModal()
											})
											borderlessPillButton(state, locales.ToolsCollageAnnotate, nil, func() {
												state.TriggerStitchCollage(true)
											})
											borderlessPillButton(state, locales.ToolsCollageCopy, func() bool { return true }, func() {
												state.TriggerStitchCollage(false)
											})
										})
								})
						})
				})
		})
	})
}

/**
 * collagePreviewPane 渲染左侧无边框拼图实时缩略预览或结构化示意图。
 */
func collagePreviewPane(state *PanelState) {
	ui.Column().
		Style(
			s.Width(250),
			s.MinHeight(240),
			s.Padding(12),
			s.Radius(14),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(8),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Show(func() bool {
				return state.CollagePreview.Get() != nil
			}, func() {
				ui.Image(func() ui.ImageSource {
					return state.CollagePreview.Get()
				}).
					Fit(ui.Contain).
					Style(s.Width(s.Fill), s.Height(200), s.Radius(10))
			}, func() {
				// 无实时位图时的排版模式示意块，随 Mode / Spacing / BackgroundHex 实时反馈。
				ui.Column().
					Style(
						s.Dynamic(func() s.Attr {
							cfg := state.CollageConfig.Get()
							bg := state.Theme.Get().CardDefault
							if parsed, err := theme.ParseHex(cfg.BackgroundHex); err == nil {
								bg = parsed
							}
							return s.Of(
								s.Width(196),
								s.Height(168),
								s.Padding(12),
								s.Radius(10),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Background(bg.ToStyleColor()),
							)
						}),
					).
					Children(func() {
						ui.DynamicOn(func() string {
							return state.CollageConfig.Get().Mode
						}, func(mode string) {
							collageSchematicBlocks(state, mode)
						})
					})
			})

			ui.Text(func() string {
				cfg := state.CollageConfig.Get()
				return locales.ToolsCollageSummary(collageModeLabel(cfg.Mode), cfg.Spacing, collageAlignLabel(cfg.Align))
			}).Style(
				monoFontAttr(),
				s.FontSize(10.5),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

func collageSchematicBlocks(state *PanelState, mode string) {
	blockColor := bindThemeColor(state, func(t theme.Theme) theme.RGBA {
		return t.AccentSwatch.WithAlpha(0.52)
	})
	switch mode {
	case domain.CollageModeHorizontal:
		ui.Row().
			Style(s.Width(s.Fill), s.Height(96), s.Gap(6), s.Align(s.Center)).
			Children(func() {
				ui.Box().Style(s.Grow(1), s.Height(84), s.Radius(6), s.Background(blockColor))
				ui.Box().Style(s.Grow(1), s.Height(84), s.Radius(6), s.Background(blockColor))
				ui.Box().Style(s.Grow(1), s.Height(84), s.Radius(6), s.Background(blockColor))
			})
	case domain.CollageModeGrid:
		ui.Box().
			Style(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(6)).
			Children(func() {
				for range 4 {
					ui.Box().Style(s.Width(s.Fill), s.Height(58), s.Radius(6), s.Background(blockColor))
				}
			})
	default:
		ui.Column().
			Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).
			Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(40), s.Radius(6), s.Background(blockColor))
				ui.Box().Style(s.Width(s.Fill), s.Height(40), s.Radius(6), s.Background(blockColor))
				ui.Box().Style(s.Width(s.Fill), s.Height(40), s.Radius(6), s.Background(blockColor))
			})
	}
}

/**
 * collageConfigPane 渲染右侧拼图布局方向、间距、对齐与底色无边框配置表单。
 */
func collageConfigPane(state *PanelState) {
	ui.Column().
		Style(s.Grow(1), s.Basis(260), s.MinWidth(0), s.Gap(12)).
		Children(func() {
			// 拼接方向模式。
			collageOptionGroup(state, locales.ToolsCollageLayout, func() {
				modes := []struct {
					val   string
					label func() string
				}{
					{domain.CollageModeVertical, locales.ToolsCollageVertical},
					{domain.CollageModeHorizontal, locales.ToolsCollageHorizontal},
					{domain.CollageModeGrid, locales.ToolsCollageGrid},
				}
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, m := range modes {
							item := m
							borderlessPillButton(state, item.label, func() bool {
								return state.CollageConfig.Get().Mode == item.val
							}, func() {
								state.UpdateCollageConfig(func(cfg *domain.CollageSettings) {
									cfg.Mode = item.val
								})
							})
						}
					})
			})

			// 图片间距档位。
			collageOptionGroup(state, locales.ToolsCollageSpacing, func() {
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, sp := range []int{0, 8, 12, 24} {
							val := sp
							borderlessPillButton(state, fmt.Sprintf("%d px", val), func() bool {
								return state.CollageConfig.Get().Spacing == val
							}, func() {
								state.UpdateCollageConfig(func(cfg *domain.CollageSettings) {
									cfg.Spacing = val
								})
							})
						}
					})
			})

			// 子图对齐方式。
			collageOptionGroup(state, locales.ToolsCollageAlign, func() {
				aligns := []struct {
					val   string
					label func() string
				}{
					{domain.CollageAlignStart, locales.ToolsCollageAlignStart},
					{domain.CollageAlignCenter, locales.ToolsCollageAlignCenter},
					{domain.CollageAlignEnd, locales.ToolsCollageAlignEnd},
				}
				ui.Row().
					Style(s.Gap(6), s.Wrap(true)).
					Children(func() {
						for _, a := range aligns {
							item := a
							borderlessPillButton(state, item.label, func() bool {
								return state.CollageConfig.Get().Align == item.val
							}, func() {
								state.UpdateCollageConfig(func(cfg *domain.CollageSettings) {
									cfg.Align = item.val
								})
							})
						}
					})
			})

			// 画布留白底色。
			collageOptionGroup(state, locales.ToolsCollageBackground, func() {
				ui.Row().
					Style(s.Gap(8), s.Wrap(true)).
					Children(func() {
						for _, sw := range collageBackgroundSwatches {
							swatch := sw
							rgba := theme.MustHex(swatch.hex)
							ui.ButtonBase().
								Label(func() string { return locales.ToolsCollageSwatchLabel(swatch.label()) }).
								OnClick(func() {
									state.UpdateCollageConfig(func(cfg *domain.CollageSettings) {
										cfg.BackgroundHex = swatch.hex
									})
								}).
								Style(
									s.Padding(4, 10),
									s.Radius(9999),
									s.Gap(6),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
									s.Background(func() s.Color {
										t := state.Theme.Get()
										if strings.EqualFold(state.CollageConfig.Get().BackgroundHex, swatch.hex) {
											return t.FocusedCardBg.ToStyleColor()
										}
										return t.InsetBg.ToStyleColor()
									}),
								).
								Children(func() {
									ui.Box().Style(
										s.Width(12),
										s.Height(12),
										s.Radius(6),
										s.Background(rgba.ToStyleColor()),
									)
									ui.Text(swatch.label).Style(
										sansFontAttr(),
										s.FontSize(11.5),
										s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
									)
								})
						}
					})
			})
		})
}

func collageOptionGroup(state *PanelState, title func() string, content func()) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(6)).
		Children(func() {
			ui.Text(title).Style(
				sansFontAttr(),
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			content()
		})
}

func collageModeLabel(mode string) string {
	switch mode {
	case domain.CollageModeHorizontal:
		return locales.ToolsCollageHorizontal()
	case domain.CollageModeGrid:
		return locales.ToolsCollageGrid()
	default:
		return locales.ToolsCollageVertical()
	}
}

func collageAlignLabel(align string) string {
	switch align {
	case domain.CollageAlignStart:
		return locales.ToolsCollageAlignStart()
	case domain.CollageAlignEnd:
		return locales.ToolsCollageAlignEnd()
	default:
		return locales.ToolsCollageAlignCenter()
	}
}
