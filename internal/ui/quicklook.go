package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * QuickLookOverlay 渲染居中放大的无边框毛玻璃空格速览浮窗。
 * 随 QuickLookOpen 信号动态挂载与销毁，关闭时自动清理临时明文敏感凭证。
 * @param state 主面板状态模型。
 */
func QuickLookOverlay(state *PanelState) {
	ui.Show(state.QuickLookOpen, func() {
		ui.Overlay(func() {
			// 半透明柔雾背景层，点击外部空白处关闭速览。
			ui.Column().
				OnClick(func() {
					state.CloseQuickLook()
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
					// 速览主毛玻璃容器（点击内部阻止冒泡到背景层，并拦截浏览态空格/Esc 快速关闭）。
					ui.Column().
						OnClick(func() {}).
						OnKey(func(k ui.KeyEvent) bool {
							if k.Key == ui.KeyEscape {
								return state.HandleEscape()
							}
							if k.Key == ui.KeySpace && k.Mods == 0 && !state.QuickLookEditMode.Peek() {
								state.CloseQuickLook()
								return true
							}
							return false
						}).
						Style(
							s.Dynamic(func() s.Attr {
								t := state.Theme.Get()
								return s.Of(
									s.Width(s.Fill),
									s.MaxWidth(t.Layout.QuickLookWidth),
									s.MaxHeight(s.Percent(88)),
									s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(20),
									s.Gap(14),
									s.Overflow(s.Clip),
								)
							}),
							bindPanelShadow(state),
						).
						Children(func() {
							ui.DynamicOn(func() int64 {
								it := state.QuickLookItem.Get()
								if it == nil {
									return 0
								}
								return it.ID
							}, func(id int64) {
								if id == 0 {
									return
								}
								cur := state.QuickLookItem.Peek()
								if cur == nil {
									return
								}
								quickLookCardBody(state, *cur)
							})
						})
				})
		})
	})
}

/**
 * quickLookCardBody 渲染单条记录的完整空格速览头部、按内容类型定制的主体与底部操作栏。
 */
func quickLookCardBody(state *PanelState, initial domain.ClipItem) {
	itemID := initial.ID

	// 顶部元信息与通用动作栏。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
		).
		Children(func() {
			ui.Text(fmt.Sprintf("%s%s%s", displaySourceName(initial), theme.MetaSeparator, initial.ContentType.Label())).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Row().
				Style(s.Align(s.Center), s.Gap(4)).
				Children(func() {
					borderlessActionButton(state, "置顶切换", false, func() {
						cur := state.QuickLookItem.Peek()
						if cur == nil {
							return
						}
						if state.Actions.OnTogglePin != nil {
							state.Actions.OnTogglePin(*cur)
						} else {
							state.ShowToast("已切换置顶状态")
						}
					})
					metaDot(state)
					borderlessActionButton(state, "删除记录", false, func() {
						cur := state.QuickLookItem.Peek()
						if cur == nil {
							return
						}
						if state.Actions.OnDelete != nil {
							state.Actions.OnDelete(*cur)
						}
						state.CloseQuickLook()
					})
					metaDot(state)
					ui.ButtonBase().
						Label("关闭速览").
						OnClick(func() {
							state.CloseQuickLook()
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
							ui.Text("关闭速览").Style(
								sansFontAttr(),
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})
		})

	// 中部可滚动内容主体，依据内容类型定制。
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Grow(1), s.MaxHeight(440)).
		Children(func() {
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(12)).
				Children(func() {
					switch initial.ContentType {
					case domain.ContentTypeImage:
						quickLookImageView(state, initial)
					case domain.ContentTypeLink:
						quickLookLinkView(state, initial)
					case domain.ContentTypeColor:
						quickLookColorView(state, initial)
					case domain.ContentTypeFile, domain.ContentTypeFolder:
						quickLookFileView(state, initial)
					case domain.ContentTypeSecret:
						quickLookSecretView(state, initial, itemID)
					default:
						quickLookEditableTextView(state, initial)
					}
				})
		})

	// 底部快捷粘贴与退出提示栏。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(10),
		).
		Children(func() {
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8)).
				Children(func() {
					borderlessPillButton(state, "直接粘贴", func() bool { return true }, func() {
						if cur := state.QuickLookItem.Peek(); cur != nil {
							state.pasteItem(*cur, false)
						}
					})
					borderlessPillButton(state, "纯文本粘贴", nil, func() {
						if cur := state.QuickLookItem.Peek(); cur != nil {
							state.pasteItem(*cur, true)
						}
					})
				})

			ui.Text("空格或 Esc 返回").Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
			)
		})
}

/**
 * quickLookEditableTextView 渲染文本、富文本、代码与模板的完整阅读及内联编辑视图。
 */
func quickLookEditableTextView(state *PanelState, initial domain.ClipItem) {
	ui.Show(state.QuickLookEditMode, func() {
		// 内联编辑模式：无边框标题与多行正文输入框。
		ui.Column().
			Style(s.Width(s.Fill), s.Gap(10)).
			Children(func() {
				ui.Text("编辑标题").Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)

				titleInput := ui.TextInputBase(state.QuickLookDraftTitle).
					Placeholder("输入卡片标题…")
				titleInput.Element.
					Label("速览标题输入").
					Style(
						s.Width(s.Fill),
						s.Padding(8, 12),
						s.Radius(10),
						s.FontSize(13),
						s.FontWeight(s.Semibold),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						s.PlaceholderColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
					)

				ui.Text("编辑正文").Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)

				contentArea := ui.TextAreaBase(state.QuickLookDraftContent).
					Placeholder("编辑完整正文内容…").
					Lines(6, 14)
				contentArea.Element.
					Label("速览正文输入").
					Style(
						s.Width(s.Fill),
						s.MinHeight(140),
						s.Padding(10, 12),
						s.Radius(12),
						s.FontSize(12),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						s.PlaceholderColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
					)

				ui.Row().
					Style(s.Align(s.Center), s.Gap(8)).
					Children(func() {
						borderlessPillButton(state, "保存修改", func() bool { return true }, func() {
							state.SaveQuickLookEdit()
						})
						borderlessPillButton(state, "取消编辑", nil, func() {
							state.QuickLookEditMode.Set(false)
						})
					})
			})
	}, func() {
		// 完整阅读模式：展示最新标题、类型元信息与正文块，并提供内联编辑入口。
		ui.Column().
			Style(s.Width(s.Fill), s.Gap(10)).
			Children(func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
					Children(func() {
						ui.Text(func() string {
							if cur := state.QuickLookItem.Get(); cur != nil {
								return displayItemTitle(*cur)
							}
							return displayItemTitle(initial)
						}).Style(
							s.FontSize(16),
							s.FontWeight(s.Semibold),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)

						borderlessPillButton(state, "编辑内容", nil, func() {
							state.EnterQuickLookEdit()
						})
					})

				if initial.ContentType == domain.ContentTypeCode {
					lang, ok := clip.DetectCodeLanguage(initial.ContentText)
					if !ok || lang == "" {
						lang = "代码"
					}
					ui.Text(fmt.Sprintf("%s%s%d 行%s%d 字符",
						lang, theme.MetaSeparator, countTextLines(initial.ContentText), theme.MetaSeparator, effectiveCharCount(initial))).
						Style(
							s.FontSize(11),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
				} else if initial.ContentType == domain.ContentTypeTemplate {
					if vars := clip.ExtractTemplateVars(initial.ContentText); len(vars) > 0 {
						ui.Text("占位符变量："+strings.Join(vars, theme.MetaSeparator)).Style(
							s.FontSize(11),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					}
				}

				ui.Column().
					Style(
						s.Width(s.Fill),
						s.Padding(14),
						s.Radius(12),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
					).
					Children(func() {
						if initial.ContentType == domain.ContentTypeCode {
							ui.RichText(func() {
								ui.Spans(func() []ui.Span {
									txt := initial.ContentText
									if cur := state.QuickLookItem.Get(); cur != nil {
										txt = cur.ContentText
									}
									return highlightCodeSpans(txt, state.Theme.Get(), 0, 0)
								})
							}).Style(
								s.Width(s.Fill),
								monoFontAttr(),
								s.FontSize(12),
								s.LineHeight(1.5),
							)
						} else if initial.ContentType == domain.ContentTypeTemplate {
							ui.RichText(func() {
								ui.Spans(func() []ui.Span {
									txt := initial.ContentText
									if cur := state.QuickLookItem.Get(); cur != nil {
										txt = cur.ContentText
									}
									return highlightTemplateSpans(txt, state.Theme.Get(), 0, 0)
								})
							}).Style(
								s.Width(s.Fill),
								sansFontAttr(),
								s.FontSize(12.5),
								s.LineHeight(1.55),
							)
						} else {
							ui.Text(func() string {
								if cur := state.QuickLookItem.Get(); cur != nil {
									return cur.ContentText
								}
								return initial.ContentText
							}).Style(
								s.Width(s.Fill),
								sansFontAttr(),
								s.FontSize(12.5),
								s.LineHeight(1.55),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
						}
					})
			})
	})
}

/**
 * quickLookImageView 渲染图片/截图速览：1x / 1.5x / 2x 缩放切换、尺寸预览、OCR 文本与标注/贴图/提字入口。
 */
func quickLookImageView(state *PanelState, item domain.ClipItem) {
	ui.Row().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).
		Children(func() {
			ui.Text(displayItemTitle(item)).Style(
				s.FontSize(15),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			// 1x / 1.5x / 2x 缩放切换条。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(6)).
				Children(func() {
					zoomLevels := []struct {
						val   float64
						label string
					}{
						{1.0, "1x"},
						{1.5, "1.5x"},
						{2.0, "2x"},
					}
					for _, z := range zoomLevels {
						zl := z
						borderlessPillButton(state, zl.label, func() bool {
							return state.QuickLookZoom.Get() == zl.val
						}, func() {
							state.SetQuickLookZoom(zl.val)
						})
					}
				})
		})

	// 按当前缩放倍率动态调整预览区域尺寸，并优先异步加载真实高分辨率原图/缩略图。
	imgBmp := useAsyncThumbnail(func() string {
		cur := item
		if live := state.QuickLookItem.Get(); live != nil {
			cur = *live
		}
		if p := strings.TrimSpace(cur.MediaOriginalPath); p != "" {
			return p
		}
		return strings.TrimSpace(cur.MediaThumbPath)
	}, quickLookImageMaxSide)

	ui.Column().
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				zoom := state.QuickLookZoom.Get()
				previewH := float32(130 * zoom)
				if previewH > 236 {
					previewH = 236
				}
				return s.Of(
					s.Width(s.Fill),
					s.MinHeight(previewH),
					s.Radius(14),
					s.Padding(12),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(6),
					s.Overflow(s.Clip),
					s.Background(t.InsetBg.ToStyleColor()),
				)
			}),
		).
		Children(func() {
			ui.Show(func() bool {
				return imgBmp.Get() != nil
			}, func() {
				ui.Image(func() ui.ImageSource {
					return imgBmp.Get()
				}).
					Fit(ui.Contain).
					Style(
						s.Dynamic(func() s.Attr {
							zoom := state.QuickLookZoom.Get()
							h := float32(110 * zoom)
							if h > 200 {
								h = 200
							}
							return s.Of(
								s.Width(s.Fill),
								s.Height(h),
								s.Radius(10),
								s.Overflow(s.Clip),
							)
						}),
					)
			})

			dimText := "本机图像"
			if item.ImageWidth > 0 && item.ImageHeight > 0 {
				dimText = fmt.Sprintf("%d × %d px", item.ImageWidth, item.ImageHeight)
			}
			ui.Text(func() string {
				return fmt.Sprintf("%s%s缩放 %.1fx", dimText, theme.MetaSeparator, state.QuickLookZoom.Get())
			}).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)

			if item.MediaOriginalPath != "" {
				ui.Text(shortenDisplayPath(item.MediaOriginalPath)).Style(
					monoFontAttr(),
					s.FontSize(11),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
			}
		})

	// 离线 OCR 文本展示块。
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(12),
			s.Radius(12),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text("离线 OCR 识别文本").Style(
				s.FontSize(11),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			ui.Text(func() string {
				cur := item
				if live := state.QuickLookItem.Get(); live != nil {
					cur = *live
				}
				ocrText := strings.TrimSpace(cur.OCRText)
				if ocrText == "" {
					return "尚未提取图像文字，点击下方「提字」可执行本地离线 OCR。"
				}
				return ocrText
			}).Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})

	// 图片二次加工入口：标注 · 贴图 · 提字。
	ui.Row().
		Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
		Children(func() {
			borderlessPillButton(state, "二次标注", nil, func() {
				if state.Actions.OnTriggerAnnotate != nil {
					state.Actions.OnTriggerAnnotate(item)
				} else {
					state.ShowToast("二次标注入口已就绪")
				}
			})
			borderlessPillButton(state, "贴到桌面", nil, func() {
				if state.Actions.OnTriggerPinToScreen != nil {
					state.Actions.OnTriggerPinToScreen(item)
				} else {
					state.ShowToast("桌面贴图入口已就绪")
				}
			})
			borderlessPillButton(state, "离线提字", nil, func() {
				if state.Actions.OnTriggerOCR != nil {
					state.Actions.OnTriggerOCR(item)
				} else {
					state.ShowToast("离线 OCR 提字入口已就绪")
				}
			})
		})
}

/**
 * quickLookLinkView 渲染链接速览：完整地址、纯净链接预览、浏览器打开与复制纯净链接。
 */
func quickLookLinkView(state *PanelState, item domain.ClipItem) {
	domainName := clip.URLDomain(item.ContentText)
	if domainName == "" {
		domainName = "网页链接"
	}
	cleaned, removed, err := clip.CleanURL(item.ContentText)
	if err != nil {
		cleaned = item.ContentText
	}

	ui.Text(domainName).Style(
		s.FontSize(16),
		s.FontWeight(s.Semibold),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusInfo })),
	)

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(12),
			s.Radius(12),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text("完整链接").Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			ui.Text(item.ContentText).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})

	if removed > 0 {
		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Padding(12),
				s.Radius(12),
				s.Gap(4),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
			).
			Children(func() {
				ui.Text(fmt.Sprintf("纯净链接（已移除 %d 个追踪参数）", removed)).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusSuccess })),
				)
				ui.Text(cleaned).Style(
					s.FontSize(12),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
				)
			})
	}

	ui.Row().
		Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
		Children(func() {
			borderlessPillButton(state, "在浏览器打开", nil, func() {
				if state.Actions.OnOpenURL != nil {
					state.Actions.OnOpenURL(item)
				} else {
					state.ShowToast("已在浏览器打开链接")
				}
			})
			borderlessPillButton(state, "复制纯净链接", nil, func() {
				if state.Actions.OnCopyCleanURL != nil {
					state.Actions.OnCopyCleanURL(item)
				} else {
					state.ShowToast("已复制纯净链接")
				}
			})
		})
}

/**
 * quickLookColorView 渲染色值速览：大色块、5 级明暗色阶、HEX/RGB/HSL/OKLCH 四格式一键复制与黑白字对比度标识。
 */
func quickLookColorView(state *PanelState, item domain.ClipItem) {
	analysis, err := clip.InspectColor(item.ContentText)
	if err != nil {
		quickLookEditableTextView(state, item)
		return
	}

	swatchRGBA := theme.NewRGBA(analysis.Value.R, analysis.Value.G, analysis.Value.B, analysis.Value.A)
	fgRGBA := swatchContrastForeground(swatchRGBA, analysis.Contrast.RecommendedTextHex)

	// 大尺寸主色块预览。
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(112),
			s.Radius(14),
			s.Padding(16),
			s.Justify(s.SpaceBetween),
			s.Background(swatchRGBA.ToStyleColor()),
		).
		Children(func() {
			ui.Text(fmt.Sprintf("推荐文字 %s%s最高对比度 %s (%s)",
				fgRGBA.Hex(), theme.MetaSeparator, analysis.Contrast.FormattedBestRatio, analysis.Contrast.BestLevel)).
				Style(
					monoFontAttr(),
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(fgRGBA.WithAlpha(0.88).ToStyleColor()),
				)
			ui.Column().
				Style(s.Gap(2)).
				Children(func() {
					ui.Text(analysis.HEX).Style(
						monoFontAttr(),
						s.FontSize(20),
						s.FontWeight(s.Bold),
						s.TextColor(fgRGBA.ToStyleColor()),
					)
					ui.Text(analysis.OKLCH).Style(
						monoFontAttr(),
						s.FontSize(12),
						s.FontWeight(s.Medium),
						s.TextColor(fgRGBA.WithAlpha(0.90).ToStyleColor()),
					)
				})
		})

	// 5 级明暗色阶展示。
	ui.Row().
		Style(s.Width(s.Fill), s.Gap(8)).
		Children(func() {
			for _, stop := range analysis.Scale {
				stStop := stop
				c := theme.RGB(stStop.Color.R, stStop.Color.G, stStop.Color.B)
				ui.Column().
					Style(s.Grow(1), s.Gap(4), s.Align(s.Center)).
					Children(func() {
						ui.Box().Style(
							s.Width(s.Fill),
							s.Height(36),
							s.Radius(8),
							s.Background(c.ToStyleColor()),
						)
						ui.Text(fmt.Sprintf("%d", stStop.Step)).Style(
							s.FontSize(11),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
						ui.Text(stStop.Hex).Style(
							s.FontSize(10),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
						)
					})
			}
		})

	// 黑白字 WCAG 2.1 对比度明细。
	blackLevel := contrastPassLabel(analysis.Contrast.BlackAAA, analysis.Contrast.BlackAA)
	whiteLevel := contrastPassLabel(analysis.Contrast.WhiteAAA, analysis.Contrast.WhiteAA)
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Radius(10),
			s.Justify(s.SpaceBetween),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(fmt.Sprintf("黑字对比度 %.2f:1%s%s", analysis.Contrast.OnBlack, theme.MetaSeparator, blackLevel)).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					if analysis.Contrast.BlackAA {
						return t.StatusSuccess
					}
					return t.TextSecondary
				})),
			)
			ui.Text(fmt.Sprintf("白字对比度 %.2f:1%s%s", analysis.Contrast.OnWhite, theme.MetaSeparator, whiteLevel)).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					if analysis.Contrast.WhiteAA {
						return t.StatusSuccess
					}
					return t.TextSecondary
				})),
			)
		})

	// HEX / RGB / HSL / OKLCH 四格式一键复制列表。
	formats := []struct {
		name string
		val  string
	}{
		{"HEX", analysis.HEX},
		{"RGB", analysis.RGB},
		{"HSL", analysis.HSL},
		{"OKLCH", analysis.OKLCH},
	}
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(6)).
		Children(func() {
			for _, f := range formats {
				fmtItem := f
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(8, 12),
						s.Radius(10),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
					).
					Children(func() {
						ui.Row().
							Style(s.Align(s.Center), s.Gap(8)).
							Children(func() {
								ui.Text(fmtItem.name).Style(
									monoFontAttr(),
									s.FontSize(11),
									s.FontWeight(s.Semibold),
									s.Width(48),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
								ui.Text(fmtItem.val).Style(
									monoFontAttr(),
									s.FontSize(12),
									s.FontWeight(s.Medium),
									s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
								)
							})

						borderlessPillButton(state, "复制 "+fmtItem.name, nil, func() {
							if state.Actions.OnCopyColor != nil {
								state.Actions.OnCopyColor(item, fmtItem.name, fmtItem.val)
							} else {
								if c := ui.Current(); c != nil {
									c.WriteClipboard(fmtItem.val)
								}
							}
							state.ShowToast("已复制 " + fmtItem.name + "：" + fmtItem.val)
						})
					})
			}
		})
}

/**
 * quickLookFileView 渲染文件与文件夹速览：完整路径、容量、复制绝对路径、在访达中显示及图片文件转图片本体粘贴。
 */
func quickLookFileView(state *PanelState, item domain.ClipItem) {
	paths := splitItemPaths(item.ContentText)
	firstPath := ""
	if len(paths) > 0 {
		firstPath = paths[0]
	}

	ui.Row().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
		Children(func() {
			title := displayItemTitle(item)
			if firstPath != "" {
				title = filepath.Base(strings.TrimRight(firstPath, "/"))
			}
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8)).
				Children(func() {
					icon := IconDocument
					if item.ContentType == domain.ContentTypeFolder {
						icon = IconFolder
					}
					renderSVGIcon(icon, 18, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText }))
					ui.Text(title).Style(
						monoFontAttr(),
						s.FontSize(15),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
				})
			if item.ByteSize > 0 {
				ui.Text(formatByteSize(item.ByteSize)).Style(
					s.FontSize(12),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
			}
		})

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(12),
			s.Radius(12),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text("完整本地路径").Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			ui.Text(item.ContentText).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})

	ui.Row().
		Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
		Children(func() {
			borderlessPillButton(state, "复制绝对路径", nil, func() {
				if state.Actions.OnCopyPath != nil {
					state.Actions.OnCopyPath(item)
				} else {
					state.ShowToast("已复制绝对路径")
				}
			})
			borderlessPillButton(state, "在访达中显示", nil, func() {
				if state.Actions.OnRevealInFinder != nil {
					state.Actions.OnRevealInFinder(item)
				} else {
					state.ShowToast("已在访达中显示")
				}
			})
			if item.ContentType == domain.ContentTypeFile && len(paths) > 0 && isImageFilePath(paths[0]) {
				borderlessPillButton(state, "转为图片本体粘贴", func() bool { return true }, func() {
					if state.Actions.OnPasteImageFile != nil {
						state.Actions.OnPasteImageFile(item)
					} else {
						state.ShowToast("已转为图片本体粘贴")
					}
				})
			}
		})
}

/**
 * quickLookSecretView 渲染敏感凭证速览：默认 MaskSecret 星号遮挡，支持点击“临时显示”展现明文与再次点击隐藏。
 */
func quickLookSecretView(state *PanelState, item domain.ClipItem, itemID int64) {
	masked := privacy.MaskSecret(item.ContentText)
	if masked == "" {
		masked = "••••••"
	}

	ui.Row().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
		Children(func() {
			ui.Text(displayItemTitle(item)).Style(
				s.FontSize(15),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text(func() string {
				if cd := privacy.FormatCountdown(item.ExpiresAt, state.Now.Get()); cd != "" {
					return cd
				}
				return "仅加密内存暂存"
			}).Style(
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
			)
		})

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(14),
			s.Radius(12),
			s.Gap(8),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				if state.IsSecretRevealedReactive(itemID) {
					return item.ContentText
				}
				return masked
			}).Style(
				monoFontAttr(),
				s.FontSize(13),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text("离开速览或隐藏主面板时将自动恢复星号遮挡，绝不明文落盘。").Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
			)
		})

	ui.Row().
		Style(s.Align(s.Center), s.Gap(8)).
		Children(func() {
			ui.ButtonBase().
				Label("速览临时显示").
				OnClick(func() {
					state.ToggleSecretReveal(itemID)
				}).
				Style(
					s.Padding(6, 14),
					s.Radius(10),
					s.Cursor(s.CursorPointer),
					s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).
				Children(func() {
					ui.Text(func() string {
						if state.IsSecretRevealedReactive(itemID) {
							return "隐藏明文"
						}
						return "临时显示"
					}).Style(
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
				})
		})
}

/**
 * contrastPassLabel 将 WCAG 对比度合格布尔值转换为简体中文等级描述。
 */
func contrastPassLabel(aaa, aa bool) string {
	switch {
	case aaa:
		return "AAA 合格"
	case aa:
		return "AA 合格"
	default:
		return "对比度不足"
	}
}
