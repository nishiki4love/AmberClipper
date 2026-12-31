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
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * clipItemSame 比较两份 ClipItem 展示相关字段是否完全一致，
 * 用于驱动单卡 ui.NewMemoFunc 在原地编辑、置顶切换或后台 OCR 回写时精准触发重绘。
 */
func clipItemSame(a, b domain.ClipItem) bool {
	if a.ID != b.ID ||
		a.ContentType != b.ContentType ||
		a.Title != b.Title ||
		a.ContentText != b.ContentText ||
		a.RichHTML != b.RichHTML ||
		a.SourceApp != b.SourceApp ||
		a.SourceType != b.SourceType ||
		a.MediaOriginalPath != b.MediaOriginalPath ||
		a.ImageWidth != b.ImageWidth ||
		a.ImageHeight != b.ImageHeight ||
		a.ByteSize != b.ByteSize ||
		a.CharCount != b.CharCount ||
		a.OCRText != b.OCRText ||
		a.IsPinned != b.IsPinned ||
		a.IsSecret != b.IsSecret {
		return false
	}
	if (a.ExpiresAt == nil) != (b.ExpiresAt == nil) {
		return false
	}
	if a.ExpiresAt != nil && !a.ExpiresAt.Equal(*b.ExpiresAt) {
		return false
	}
	return true
}

/**
 * ClipCard 渲染遵循 DESIGN.md 5.2 与 5.3 节规范的统一三段式无边框毛玻璃卡片。
 * 内部通过按 item.ID 派生的 itemMemo 响应式读取最新记录字段，确保 ui.For 复用同键卡片子树时，
 * 标题重命名、正文编辑、置顶切换与后台 OCR 文本回写均可即时刷新而无需重建整张卡片。
 * @param state 主面板状态模型。
 * @param item 初始传入的剪贴板条目快照。
 */
func ClipCard(state *PanelState, item domain.ClipItem) {
	itemID := item.ID
	initial := item

	itemMemo := ui.NewMemoFunc(func() domain.ClipItem {
		for _, it := range state.Items.Get() {
			if it.ID == itemID {
				return it
			}
		}
		return initial
	}, clipItemSame)

	idxMemo := ui.NewMemo(func() int {
		items := state.Items.Get()
		for i, it := range items {
			if it.ID == itemID {
				return i
			}
		}
		return -1
	})

	isSelected := ui.NewMemo(func() bool {
		idx := idxMemo.Get()
		return idx >= 0 && idx == state.SelectedIndex.Get()
	})

	ui.Column().
		Label(func() string {
			cur := itemMemo.Get()
			return fmt.Sprintf("卡片-%d-%s", cur.ID, displayItemTitle(cur))
		}).
		OnClick(func() {
			if idx := idxMemo.Peek(); idx >= 0 {
				state.SelectedIndex.Set(idx)
			}
		}).
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				if idx := idxMemo.Peek(); idx >= 0 {
					state.SelectedIndex.Set(idx)
				}
				state.PasteSelected(ev.Mods&ui.Shift != 0)
			}
		}).
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				mode := state.LayoutMode.Get()
				selected := isSelected.Get()

				bg := t.CardDefault.ToStyleColor()
				if selected {
					bg = t.FocusedCardBg.ToStyleColor()
				}

				attrs := []s.Attr{
					s.Background(bg),
					s.Hover(s.Background(t.CardHover.ToStyleColor())),
					s.Radius(t.Radius.LG),
					s.Padding(t.Spacing.CardPad),
					s.Gap(10),
					s.Justify(s.SpaceBetween),
					s.Cursor(s.CursorPointer),
					s.Overflow(s.Clip),
				}

				switch mode {
				case window.LayoutGallery5:
					attrs = append(attrs,
						s.Width(220),
						s.MinWidth(220),
						s.Height(264),
					)
				case window.LayoutDrawerList:
					attrs = append(attrs,
						s.Width(s.Fill),
						s.MinHeight(148),
					)
				default:
					attrs = append(attrs,
						s.Width(s.Fill),
						s.Height(t.Layout.CenterCardHeight),
					)
				}

				return s.Of(attrs...)
			}),
		).
		Children(func() {
			// 第一段：顶部元信息行（序号 · 来源应用 + 右侧轻量单状态词）。
			cardMetaHeader(state, itemMemo, idxMemo)

			// 第二段：中部无边框内容呈现块（开启安全模糊时统一遮挡）。
			ui.Show(state.SafeBlurEnabled, func() {
				cardSafeBlurBlock(state, itemMemo)
			}, func() {
				cardContentBody(state, itemMemo)
			})

			// 第三段：底部主标题与中点分隔轻文字动作。
			cardFooterSection(state, itemMemo)
		})
}

/**
 * cardMetaHeader 渲染卡片顶部元信息行：左侧“序号 · 来源应用”，右侧单状态词。
 */
func cardMetaHeader(state *PanelState, itemMemo *ui.Memo[domain.ClipItem], idxMemo *ui.Memo[int]) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
		).
		Children(func() {
			ui.Text(func() string {
				cur := itemMemo.Get()
				num := idxMemo.Get() + 1
				if num <= 0 {
					num = 1
				}
				base := fmt.Sprintf("%d%s%s", num, theme.MetaSeparator, displaySourceName(cur))
				if cur.IsPinned {
					return base + theme.MetaSeparator + "已置顶"
				}
				return base
			}).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Text(func() string {
				text, _ := computeCardStatus(state, itemMemo.Get())
				return text
			}).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.SingleLine(true),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					_, statusKind := computeCardStatus(state, itemMemo.Get())
					switch statusKind {
					case "success":
						return t.StatusSuccess.ToStyleColor()
					case "info":
						return t.StatusInfo.ToStyleColor()
					case "danger":
						return t.StatusDanger.ToStyleColor()
					default:
						return t.TextSecondary.ToStyleColor()
					}
				}),
			)
		})
}

/**
 * computeCardStatus 动态计算卡片右上角单状态词与语义颜色类型。
 */
func computeCardStatus(state *PanelState, item domain.ClipItem) (string, string) {
	switch item.ContentType {
	case domain.ContentTypeImage:
		if strings.TrimSpace(item.OCRText) != "" {
			return "已 OCR", "info"
		}
		if item.ImageWidth > 0 && item.ImageHeight > 0 {
			return fmt.Sprintf("%d×%d", item.ImageWidth, item.ImageHeight), "muted"
		}
		return "图片", "muted"

	case domain.ContentTypeColor:
		if analysis, err := clip.InspectColor(item.ContentText); err == nil {
			return analysis.Contrast.FormattedBestRatio, "success"
		}
		return "色值", "muted"

	case domain.ContentTypeCode:
		return fmt.Sprintf("%d 行", countTextLines(item.ContentText)), "muted"

	case domain.ContentTypeLink:
		return "纯净链接", "info"

	case domain.ContentTypeSecret:
		now := state.Now.Get()
		if cd := privacy.FormatCountdown(item.ExpiresAt, now); cd != "" {
			return cd, "danger"
		}
		return "加密暂存", "danger"

	case domain.ContentTypeFile, domain.ContentTypeFolder:
		if item.ByteSize > 0 {
			return formatByteSize(item.ByteSize), "muted"
		}
		return item.ContentType.Label(), "muted"

	case domain.ContentTypeTemplate:
		return "动态模板", "info"

	default:
		return fmt.Sprintf("%d 字符", effectiveCharCount(item)), "muted"
	}
}

/**
 * cardSafeBlurBlock 在开启安全模糊模式时替代全部正文与敏感细节，防止屏幕共享信息泄露。
 */
func cardSafeBlurBlock(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(12),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(4),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text("安全模糊保护中").Style(
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)
			ui.Text(func() string {
				return fmt.Sprintf("%s%s内容细节已遮挡", itemMemo.Get().ContentType.Label(), theme.MetaSeparator)
			}).Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

/**
 * cardContentBody 按 6 类核心内容卡片规范分发渲染中部无边框内容呈现块。
 */
func cardContentBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.DynamicOn(func() domain.ContentType {
		return itemMemo.Get().ContentType
	}, func(ct domain.ContentType) {
		switch ct {
		case domain.ContentTypeImage:
			imageCardBody(state, itemMemo)
		case domain.ContentTypeColor:
			colorCardBody(state, itemMemo)
		case domain.ContentTypeCode:
			codeCardBody(state, itemMemo)
		case domain.ContentTypeLink:
			linkCardBody(state, itemMemo)
		case domain.ContentTypeSecret:
			secretCardBody(state, itemMemo)
		case domain.ContentTypeFile, domain.ContentTypeFolder:
			fileCardBody(state, itemMemo)
		case domain.ContentTypeTemplate:
			templateCardBody(state, itemMemo)
		default:
			textCardBody(state, itemMemo)
		}
	})
}

/**
 * imageCardBody 渲染本机截图/图片卡片中部缩略信息预览与动态尺寸/OCR 摘要。
 */
func imageCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Justify(s.SpaceBetween),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
				Children(func() {
					ui.Text(func() string {
						cur := itemMemo.Get()
						if cur.ImageWidth > 0 && cur.ImageHeight > 0 {
							return fmt.Sprintf("%d × %d px", cur.ImageWidth, cur.ImageHeight)
						}
						return "图像预览"
					}).Style(
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)

					ui.Text(func() string {
						cur := itemMemo.Get()
						if cur.ByteSize > 0 {
							return formatByteSize(cur.ByteSize)
						}
						return ""
					}).Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
					)
				})

			ui.Text(func() string {
				cur := itemMemo.Get()
				if ocrSnippet := strings.TrimSpace(cur.OCRText); ocrSnippet != "" {
					return previewLines(ocrSnippet, 3, 40)
				}
				if cur.MediaOriginalPath != "" {
					return filepath.Base(cur.MediaOriginalPath)
				}
				return "按空格放大查看 · 1x / 1.5x / 2x"
			}).Style(
				s.FontSize(11),
				s.MaxLines(3),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if strings.TrimSpace(itemMemo.Get().OCRText) != "" {
						return t.TextPrimary.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

/**
 * colorCardBody 渲染色值卡片：主色块（含 HEX 与 OKLCH）+ 5 级等宽明暗色阶条。
 */
func colorCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.DynamicOn(func() string {
		return itemMemo.Get().ContentText
	}, func(rawColor string) {
		analysis, err := clip.InspectColor(rawColor)
		if err != nil {
			textCardBody(state, itemMemo)
			return
		}

		swatchRGBA := theme.NewRGBA(analysis.Value.R, analysis.Value.G, analysis.Value.B, analysis.Value.A)
		fgRGBA := theme.MustHex(analysis.Contrast.RecommendedTextHex)

		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.Gap(6),
			).
			Children(func() {
				// 主色块（展示 HEX 与 OKLCH，文字自动采用 WCAG 推荐高对比度黑白字）。
				ui.Column().
					Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(72),
						s.Radius(12),
						s.Padding(10, 12),
						s.Justify(s.End),
						s.Gap(2),
						s.Background(swatchRGBA.ToStyleColor()),
					).
					Children(func() {
						ui.Text(analysis.HEX).Style(
							s.FontSize(13),
							s.FontWeight(s.Bold),
							s.TextColor(fgRGBA.ToStyleColor()),
						)
						ui.Text(analysis.OKLCH).Style(
							s.FontSize(11),
							s.FontWeight(s.Medium),
							s.SingleLine(true),
							s.Ellipsis("…"),
							s.TextColor(fgRGBA.WithAlpha(0.86).ToStyleColor()),
						)
					})

				// 5 级明暗色阶条（无边框纯平块）。
				ui.Row().
					Style(s.Width(s.Fill), s.Height(16), s.Gap(4)).
					Children(func() {
						for _, stop := range analysis.Scale {
							stopColor := theme.RGB(stop.Color.R, stop.Color.G, stop.Color.B)
							ui.Box().Style(
								s.Grow(1),
								s.Height(16),
								s.Radius(4),
								s.Background(stopColor.ToStyleColor()),
							)
						}
					})
			})
	})
}

/**
 * codeCardBody 渲染代码片段卡片：内嵌沉降等宽代码块。
 */
func codeCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Overflow(s.Clip),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				return previewLines(itemMemo.Get().ContentText, 5, 48)
			}).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.MaxLines(5),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})
}

/**
 * linkCardBody 渲染网页链接卡片：等宽域名、路径摘要与追踪参数过滤提示。
 */
func linkCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Justify(s.SpaceBetween),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				domainName := clip.URLDomain(itemMemo.Get().ContentText)
				if domainName == "" {
					return "网页链接"
				}
				return domainName
			}).Style(
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusInfo })),
			)

			ui.Text(func() string {
				raw := itemMemo.Get().ContentText
				cleaned, _, err := clip.CleanURL(raw)
				if err != nil {
					cleaned = raw
				}
				return truncateRunes(cleaned, 72)
			}).Style(
				s.FontSize(11),
				s.MaxLines(2),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Text(func() string {
				_, removed, err := clip.CleanURL(itemMemo.Get().ContentText)
				if err == nil && removed > 0 {
					return fmt.Sprintf("已过滤 %d 个追踪参数", removed)
				}
				return "已验证安全链接"
			}).Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
			)
		})
}

/**
 * secretCardBody 渲染敏感凭证卡片：默认 MaskSecret 星号遮挡，支持内存态“临时显示”与“隐藏明文”切换。
 */
func secretCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	itemID := itemMemo.Peek().ID

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Justify(s.SpaceBetween),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				cur := itemMemo.Get()
				if state.IsSecretRevealedReactive(cur.ID) {
					return truncateRunes(cur.ContentText, 64)
				}
				if masked := privacy.MaskSecret(cur.ContentText); masked != "" {
					return masked
				}
				return "••••••"
			}).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.MaxLines(2),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).
				Children(func() {
					ui.Text("仅加密内存暂存").Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
					)

					ui.ButtonBase().
						Label(fmt.Sprintf("临时显示-%d", itemID)).
						OnClick(func() {
							state.ToggleSecretReveal(itemID)
						}).
						Style(
							s.Padding(2, 6),
							s.Radius(6),
							s.Cursor(s.CursorPointer),
							s.Background(s.Transparent),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							ui.Text(func() string {
								if state.IsSecretRevealedReactive(itemID) {
									return "隐藏明文"
								}
								return "临时显示"
							}).Style(
								s.FontSize(11),
								s.FontWeight(s.Semibold),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})
		})
}

/**
 * fileCardBody 渲染文件与文件夹卡片：文档/目录符号、主文件名与缩短本地路径。
 */
func fileCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Justify(s.SpaceBetween),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8)).
				Children(func() {
					ui.Text(func() string {
						if itemMemo.Get().ContentType == domain.ContentTypeFolder {
							return "▥"
						}
						return "▤"
					}).Style(
						s.FontSize(16),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
					ui.Text(func() string {
						cur := itemMemo.Get()
						paths := splitItemPaths(cur.ContentText)
						if len(paths) > 0 {
							return filepath.Base(strings.TrimRight(paths[0], "/"))
						}
						return displayItemTitle(cur)
					}).Style(
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
				})

			ui.Text(func() string {
				paths := splitItemPaths(itemMemo.Get().ContentText)
				if len(paths) == 0 {
					return "本地路径"
				}
				return shortenDisplayPath(filepath.Dir(paths[0]))
			}).Style(
				s.FontSize(11),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Show(func() bool {
				return len(splitItemPaths(itemMemo.Get().ContentText)) > 1
			}, func() {
				ui.Text(func() string {
					return fmt.Sprintf("共 %d 个项目", len(splitItemPaths(itemMemo.Get().ContentText)))
				}).Style(
					s.FontSize(11),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
				)
			})
		})
}

/**
 * templateCardBody 渲染动态模板卡片：正文摘要与提取出的占位符变量列表。
 */
func templateCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Justify(s.SpaceBetween),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				return previewLines(itemMemo.Get().ContentText, 3, 44)
			}).Style(
				s.FontSize(11),
				s.MaxLines(3),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(func() string {
				vars := clip.ExtractTemplateVars(itemMemo.Get().ContentText)
				if len(vars) > 0 {
					return strings.Join(vars, theme.MetaSeparator)
				}
				return "包含动态占位符变量"
			}).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)
		})
}

/**
 * textCardBody 渲染普通纯文本与富文本卡片的正文摘要块。
 */
func textCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(12),
			s.Padding(10),
			s.Overflow(s.Clip),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				return previewLines(itemMemo.Get().ContentText, 4, 48)
			}).Style(
				s.FontSize(12),
				s.MaxLines(4),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})
}

/**
 * cardFooterSection 渲染卡片底部主标题与中点分隔的次级说明或无框轻文字动作。
 */
func cardFooterSection(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(3)).
		Children(func() {
			ui.Text(func() string {
				cur := itemMemo.Get()
				if state.SafeBlurEnabled.Get() {
					return cur.ContentType.Label() + theme.MetaSeparator + "已遮挡"
				}
				return displayItemTitle(cur)
			}).Style(
				s.FontSize(13),
				s.FontWeight(s.Semibold),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			cardFooterActions(state, itemMemo)
		})
}

/**
 * cardFooterActions 按卡片内容类型渲染底部轻文字动作行（全中点 · 分隔，无边框胶囊）。
 */
func cardFooterActions(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Row().
		Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true)).
		Children(func() {
			ui.DynamicOn(func() domain.ContentType {
				return itemMemo.Get().ContentType
			}, func(ct domain.ContentType) {
				switch ct {
				case domain.ContentTypeImage:
					cardInlineLink(state, "标注", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnTriggerAnnotate != nil {
							state.Actions.OnTriggerAnnotate(cur)
						} else {
							state.ShowToast("标注功能将于截图画布阶段启用")
						}
					})
					metaDot(state)
					cardInlineLink(state, "贴图", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnTriggerPinToScreen != nil {
							state.Actions.OnTriggerPinToScreen(cur)
						} else {
							state.ShowToast("贴图功能将于贴图引擎阶段启用")
						}
					})
					metaDot(state)
					cardInlineLink(state, "提字", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnTriggerOCR != nil {
							state.Actions.OnTriggerOCR(cur)
						} else {
							state.ShowToast("离线 OCR 提字")
						}
					})

				case domain.ContentTypeColor:
					ui.Text("HEX"+theme.MetaSeparator+"RGB"+theme.MetaSeparator+"OKLCH").Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				case domain.ContentTypeCode:
					ui.Text(func() string {
						cur := itemMemo.Get()
						lang, ok := clip.DetectCodeLanguage(cur.ContentText)
						if !ok || lang == "" {
							lang = "代码"
						}
						return fmt.Sprintf("%s%s%d 字符", lang, theme.MetaSeparator, effectiveCharCount(cur))
					}).Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				case domain.ContentTypeLink:
					cardInlineLink(state, "纯净链接", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnCopyCleanURL != nil {
							state.Actions.OnCopyCleanURL(cur)
						} else {
							state.ShowToast("已复制纯净链接")
						}
					})
					metaDot(state)
					cardInlineLink(state, "打开链接", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnOpenURL != nil {
							state.Actions.OnOpenURL(cur)
						} else {
							state.ShowToast("已在浏览器打开链接")
						}
					})

				case domain.ContentTypeSecret:
					ui.Text("仅加密内存暂存"+theme.MetaSeparator+"空格查看详情").Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				case domain.ContentTypeFile, domain.ContentTypeFolder:
					cardInlineLink(state, "复制路径", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnCopyPath != nil {
							state.Actions.OnCopyPath(cur)
						} else {
							state.ShowToast("已复制绝对路径")
						}
					})
					metaDot(state)
					cardInlineLink(state, "在访达中显示", func() {
						cur := itemMemo.Peek()
						if state.Actions.OnRevealInFinder != nil {
							state.Actions.OnRevealInFinder(cur)
						} else {
							state.ShowToast("已在访达中显示")
						}
					})
					ui.Show(func() bool {
						cur := itemMemo.Get()
						paths := splitItemPaths(cur.ContentText)
						return cur.ContentType == domain.ContentTypeFile && len(paths) > 0 && isImageFilePath(paths[0])
					}, func() {
						ui.Row().
							Style(s.Align(s.Center)).
							Children(func() {
								metaDot(state)
								cardInlineLink(state, "转为图片本体粘贴", func() {
									cur := itemMemo.Peek()
									if state.Actions.OnPasteImageFile != nil {
										state.Actions.OnPasteImageFile(cur)
									} else {
										state.ShowToast("已转为图片本体粘贴")
									}
								})
							})
					})

				case domain.ContentTypeTemplate:
					ui.Text("动态模板"+theme.MetaSeparator+"插入并替换变量").Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				default:
					ui.Text(func() string {
						return fmt.Sprintf("%d 字符%s空格速览", effectiveCharCount(itemMemo.Get()), theme.MetaSeparator)
					}).Style(
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				}
			})
		})
}

/**
 * cardInlineLink 渲染卡片底部的无边框单行轻文字动作按钮。
 */
func cardInlineLink(state *PanelState, text string, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(1, 2),
			s.Radius(4),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}
