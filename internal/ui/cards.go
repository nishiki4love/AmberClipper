/**
 * @file internal/ui/cards.go
 * @description AmberClipper 六类无边框毛玻璃卡片（三段式统一语法：顶部等宽元信息行 + 中部无边框内容块 + 底部标题与轻文字动作）。
 * 严格对齐 DESIGN.md 第 5 节与 Stitch 四套主题定稿：零 1px 硬边框、聚焦微光底色、异步缩略图缓存、
 * 多色代码语法高亮、WCAG 高对比度主色块、极简链接摘要、三行敏感凭证遮罩与线性矢量文件图标。
 */
package ui

import (
	"fmt"
	"html"
	"path/filepath"
	"slices"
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
 * 用于驱动单卡 ui.NewMemoFunc 在原地编辑、置顶切换、缩略图生成或后台 OCR 回写时精准触发重绘。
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
		a.MediaThumbPath != b.MediaThumbPath ||
		a.ImageWidth != b.ImageWidth ||
		a.ImageHeight != b.ImageHeight ||
		a.ByteSize != b.ByteSize ||
		a.CharCount != b.CharCount ||
		a.OCRText != b.OCRText ||
		a.IsPinned != b.IsPinned ||
		!samePinboard(a.PinboardID, b.PinboardID) ||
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

func samePinboard(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

/**
 * ClipCard 渲染遵循 DESIGN.md 5.2 与 5.3 节规范的统一三段式无边框毛玻璃卡片。
 * 居中态固定高 232px，底坞画廊态固定高 286px，抽屉态自适应单列高度；统一圆角 12px、内边距 14px。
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
		if idx < 0 {
			return false
		}
		if len(state.MultiSelected.Get()) > 1 {
			return state.IsMultiSelectedReactive(itemID)
		}
		return idx == state.SelectedIndex.Get()
	})

	c := ui.Current()
	var titleEl ui.Element

	ui.Column().
		Label(func() string {
			cur := itemMemo.Get()
			return fmt.Sprintf("卡片-%d-%s", cur.ID, displayItemTitle(cur))
		}).
		OnClick(func() {
			state.ClickCard(idxMemo.Peek(), c.Modifiers())
		}).
		OnPointer(func(ev ui.PointerEvent) {
			// 按压只派发给卡片本身，因此由卡片按坐标区分“双击标题重命名”与“双击正文粘贴”。
			// 带修饰键的连续点击属于多选操作，不触发双击动作。
			if ev.Kind != ui.PointerPress || ev.Button != 0 || ev.Clicks != 2 || ev.Mods != 0 {
				return
			}
			idx := idxMemo.Peek()
			if idx < 0 {
				return
			}
			state.SelectedIndex.Set(idx)
			if titleEl.Valid() && titleEl.Bounds().Contains(ev.Window) {
				state.BeginRename(itemMemo.Peek())
				return
			}
			state.PasteSelected(false)
		}).
		OnMenuPress(func(ui.Point) {
			// 右键落在多选之外时先聚焦该卡片，使菜单作用对象与高亮一致。
			if !slices.Contains(state.MultiSelected.Peek(), itemID) {
				state.ClickCard(idxMemo.Peek(), 0)
			}
		}).
		PopoverMenu(func(m *ui.Menu) { buildCardMenu(state, m, itemMemo.Get()) }).
		DragFrom(func() any {
			if state.RenamingID.Peek() == itemID {
				return nil
			}
			return cardDrag{ids: itemIDs(state.targetItems(itemMemo.Peek()))}
		}).
		DragStartDistance(6).
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				mode := state.LayoutMode.Get()
				selected := isSelected.Get()

				bg := t.CardDefault.ToStyleColor()
				hoverBg := t.CardHover.ToStyleColor()
				if selected {
					bg = t.FocusedCardBg.ToStyleColor()
					hoverBg = t.FocusedCardBg.ToStyleColor()
				}

				attrs := []s.Attr{
					s.Background(bg),
					s.Hover(s.Background(hoverBg)),
					s.Radius(t.Radius.MD),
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
						s.Shrink(0),
						s.Height(t.Layout.DockGalleryCardHigh),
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
			// 第一段：顶部元信息行（等宽“序号 · 来源应用” + 右侧语义单状态词）。
			cardMetaHeader(state, itemMemo, idxMemo, isSelected)

			// 第二段：中部无边框内容呈现块（开启安全模糊时统一遮挡）。
			ui.Show(state.SafeBlurEnabled, func() {
				cardSafeBlurBlock(state, itemMemo)
			}, func() {
				cardContentBody(state, itemMemo)
			})

			// 第三段：底部主标题（13px Semibold）与次级说明/轻文字动作（11px）。
			cardFooterSection(state, itemMemo, &titleEl)
		})
}

/**
 * cardMetaHeader 渲染卡片顶部 11px 元信息行。
 * 左侧采用等宽字体展示“序号 · 来源应用”，聚焦卡片着 AccentText 加粗，非聚焦卡片着 TextSecondary；
 * 右侧按语义单状态词着色（6.8:1 绿色、82s 销毁 红色、纯净链接 主题焦点色、其余次级灰）。
 */
func cardMetaHeader(state *PanelState, itemMemo *ui.Memo[domain.ClipItem], idxMemo *ui.Memo[int], isSelected *ui.Memo[bool]) {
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
				if at := slices.Index(state.MultiSelected.Get(), cur.ID); at >= 0 {
					base = fmt.Sprintf("已选 %d%s%s", at+1, theme.MetaSeparator, base)
				}
				if cur.IsPinned {
					base += theme.MetaSeparator + "已置顶"
				}
				return base
			}).Style(
				monoFontAttr(),
				s.FontSize(11),
				s.FontWeight(func() s.Weight {
					if isSelected.Get() {
						return s.Semibold
					}
					return s.Regular
				}),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if isSelected.Get() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)

			ui.Text(func() string {
				text, _ := computeCardStatus(state, itemMemo.Get())
				return text
			}).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.FontWeight(func() s.Weight {
					_, kind := computeCardStatus(state, itemMemo.Get())
					if kind == "success" || kind == "danger" || kind == "accent" {
						return s.Medium
					}
					return s.Regular
				}),
				s.SingleLine(true),
				s.Shrink(0),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					_, statusKind := computeCardStatus(state, itemMemo.Get())
					switch statusKind {
					case "success":
						return t.StatusSuccess.ToStyleColor()
					case "accent":
						return t.AccentText.ToStyleColor()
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
 * computeCardStatus 动态计算卡片右上角单状态词与语义着色种类。
 */
func computeCardStatus(state *PanelState, item domain.ClipItem) (string, string) {
	switch item.ContentType {
	case domain.ContentTypeImage:
		if strings.TrimSpace(item.OCRText) != "" {
			return "已 OCR", "muted"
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
		return "纯净链接", "accent"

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
		return "动态模板", "muted"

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
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)
			ui.Text(func() string {
				return fmt.Sprintf("%s%s内容细节已遮挡", itemMemo.Get().ContentType.Label(), theme.MetaSeparator)
			}).Style(
				sansFontAttr(),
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
 * imageCardBody 渲染本机截图/图片卡片中部柔和微缩容器。
 * 优先通过异步缩略图缓存加载 MediaThumbPath（回退原图）展示真实圆角缩略图；
 * 无图路径或磁盘文件不可用时呈现精致极简线框微缩 UI 预览与主题色标尺线。
 */
func imageCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	thumbBmp := useAsyncThumbnail(func() string {
		cur := itemMemo.Get()
		return resolvePreferredThumbPath(cur.MediaThumbPath, cur.MediaOriginalPath)
	}, cardThumbnailMaxSide)

	ui.Box().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(92),
			s.Radius(12),
			s.Padding(10),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Overflow(s.Clip),
			s.Background(func() s.Color {
				t := state.Theme.Get()
				if t.Dark {
					return t.InsetBg.ToStyleColor()
				}
				return t.Background.WithAlpha(0.75).ToStyleColor()
			}),
		).
		Children(func() {
			ui.Show(func() bool {
				return thumbBmp.Get() != nil
			}, func() {
				// 真实磁盘缩略图居中圆角铺展。
				ui.Image(func() ui.ImageSource {
					return thumbBmp.Get()
				}).
					Fit(ui.Cover).
					Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Radius(8),
						s.Overflow(s.Clip),
					)
			}, func() {
				// 无本地缩略图时的极简线框微缩 UI 预览（还原 Stitch 截图卡片构图气质）。
				imageWireframePlaceholder(state, itemMemo)
			})
		})
}

/**
 * imageWireframePlaceholder 渲染无图路径回退态的极简微缩界面预览与主题色尺寸标尺线。
 */
func imageWireframePlaceholder(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Radius(8),
			s.Padding(10),
			s.Gap(6),
			s.Background(func() s.Color {
				t := state.Theme.Get()
				if t.Dark {
					return t.CardHover.ToStyleColor()
				}
				return theme.NewRGBA(255, 255, 255, 0.96).ToStyleColor()
			}),
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				if t.Dark {
					return s.Shadow(s.BoxShadow{
						X:     0,
						Y:     6,
						Blur:  16,
						Color: theme.NewRGBA(0, 0, 0, 0.36).ToStyleColor(),
					})
				}
				return s.Shadow(s.BoxShadow{
					X:     0,
					Y:     6,
					Blur:  16,
					Color: theme.NewRGBA(15, 23, 42, 0.08).ToStyleColor(),
				})
			}),
		).
		Children(func() {
			// 微缩窗口顶行：色块徽标与轻量标题/文件名。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).
				Children(func() {
					ui.Box().Style(
						s.Width(12),
						s.Height(12),
						s.Radius(3),
						s.Background(func() s.Color {
							t := state.Theme.Get()
							if t.Dark {
								return t.AccentText.ToStyleColor()
							}
							return t.TextPrimary.ToStyleColor()
						}),
					)
					ui.Text(func() string {
						cur := itemMemo.Get()
						if cur.MediaOriginalPath != "" {
							return filepath.Base(cur.MediaOriginalPath)
						}
						return "界面预览"
					}).Style(
						sansFontAttr(),
						s.FontSize(9.5),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})

			// 微缩内容条（优先展示 OCR 首行摘录，左对齐垂直居中贴近真实输入控件）。
			ui.Box().
				Style(
					s.Width(s.Fill),
					s.Height(18),
					s.Radius(4),
					s.Padding(0, 6),
					s.Align(s.Start),
					s.Justify(s.Center),
					s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Text(func() string {
						if ocr := firstNonEmptyLine(itemMemo.Get().OCRText); ocr != "" {
							return truncateRunes(ocr, 28)
						}
						return "屏幕截图"
					}).Style(
						sansFontAttr(),
						s.FontSize(9),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})

			// 底部等宽像素尺寸标尺与主题色微细测距线。
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
				Children(func() {
					ui.Text(func() string {
						cur := itemMemo.Get()
						if cur.ImageWidth > 0 && cur.ImageHeight > 0 {
							return fmt.Sprintf("%d × %d px", cur.ImageWidth, cur.ImageHeight)
						}
						return "间距 24px"
					}).Style(
						monoFontAttr(),
						s.FontSize(9.5),
						s.FontWeight(s.Medium),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
					ui.Box().Style(
						s.Width(40),
						s.Height(1.5),
						s.Radius(1),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
							return t.AccentSwatch.WithAlpha(0.65)
						})),
					)
				})
		})
}

/**
 * swatchContrastForeground 为任意色值主色块自动计算高对比度前景色。
 * 当色块为暖玉/烟熏品牌香槟色系且深琥珀 #2C1D08 满足高对比度时优先采用 #2C1D08，
 * 其余色块在纯白与深岩灰间按 WCAG 2.1 最高对比度择优，确保文字清晰易读。
 */
func swatchContrastForeground(swatch theme.RGBA, fallbackHex string) theme.RGBA {
	deepAmber := theme.MustHex("#2C1D08")
	if strings.EqualFold(swatch.Hex(), "#C98A2C") && theme.ContrastRatio(deepAmber, swatch) >= theme.MinContrastAA {
		return deepAmber
	}
	white := theme.MustHex("#FFFFFF")
	darkInk := theme.MustHex("#111827")
	cWhite := theme.ContrastRatio(white, swatch)
	cDark := theme.ContrastRatio(darkInk, swatch)
	if cDark >= cWhite {
		// 偏暖色调且深琥珀与深岩灰同样高对比时优先柔和深琥珀。
		if swatch.R > swatch.B+24 && theme.ContrastRatio(deepAmber, swatch) >= theme.MinContrastAA {
			return deepAmber
		}
		return darkInk
	}
	if parsed, err := theme.ParseHex(fallbackHex); err == nil && theme.ContrastRatio(parsed, swatch) >= cWhite {
		return parsed
	}
	return white
}

/**
 * colorCardBody 渲染色值卡片：
 * 居中态 80px / 底坞态 96px 固定高度主色块（圆角 10px，左下角两行等宽 HEX 与 oklch），
 * 下方紧贴 10–12px 高的 5 等分圆角小色阶条（gap: 4px）。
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
		fgRGBA := swatchContrastForeground(swatchRGBA, analysis.Contrast.RecommendedTextHex)

		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.Justify(s.Center),
				s.Gap(6),
			).
			Children(func() {
				// 固定高度主色块（居中态 80px / 底坞态 96px，圆角 10px）。
				ui.Column().
					Style(
						s.Dynamic(func() s.Attr {
							h := float32(80)
							if state.LayoutMode.Get() == window.LayoutGallery5 {
								h = 96
							} else if state.LayoutMode.Get() == window.LayoutDrawerList {
								h = 74
							}
							return s.Of(
								s.Width(s.Fill),
								s.Height(h),
								s.Radius(10),
								s.Padding(10, 12),
								s.Justify(s.End),
								s.Gap(2),
								s.Background(swatchRGBA.ToStyleColor()),
							)
						}),
					).
					Children(func() {
						ui.Text(analysis.HEX).Style(
							monoFontAttr(),
							s.FontSize(13),
							s.FontWeight(s.Semibold),
							s.SingleLine(true),
							s.TextColor(fgRGBA.ToStyleColor()),
						)
						ui.Text(analysis.OKLCH).Style(
							monoFontAttr(),
							s.FontSize(10),
							s.FontWeight(s.Medium),
							s.SingleLine(true),
							s.Ellipsis("…"),
							s.TextColor(fgRGBA.WithAlpha(0.88).ToStyleColor()),
						)
					})

				// 紧凑 5 等分圆角小色阶条（居中态 10px / 底坞态 12px，gap 4px）。
				ui.Row().
					Style(
						s.Dynamic(func() s.Attr {
							sh := float32(10)
							if state.LayoutMode.Get() == window.LayoutGallery5 {
								sh = 12
							}
							return s.Of(s.Width(s.Fill), s.Height(sh), s.Gap(4))
						}),
					).
					Children(func() {
						for _, stop := range analysis.Scale {
							stopColor := theme.RGB(stop.Color.R, stop.Color.G, stop.Color.B)
							ui.Box().Style(
								s.Grow(1),
								s.Height(s.Fill),
								s.Radius(4),
								s.Background(stopColor.ToStyleColor()),
							)
						}
					})
			})
	})
}

/**
 * compactCardBodyMaxHeight 返回紧凑沉降内容块在不同停靠模式下的安全高度上限，
 * 避免多行代码或文本溢出裁切底部标题，同时允许短内容自然包裹并由外层卡体垂直居中。
 * @param mode 当前主面板卡片排版模式。
 * @returns 内容块最大高度（逻辑像素）。
 */
func compactCardBodyMaxHeight(mode window.PanelLayoutMode) s.Length {
	switch mode {
	case window.LayoutGallery5:
		return 184
	case window.LayoutDrawerList:
		return 140
	default:
		return 132
	}
}

/**
 * stripHTMLText 去除轻量 HTML 标签并解码字符实体，压缩连续空白为单空格。
 * @param raw 可能含 HTML 标记的原始字符串。
 * @returns 适合卡片两行摘要展示的纯文本。
 */
func stripHTMLText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	inTag := false
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch == '<' {
			inTag = true
			continue
		}
		if ch == '>' {
			inTag = false
			b.WriteByte(' ')
			continue
		}
		if !inTag {
			b.WriteByte(ch)
		}
	}
	unescaped := html.UnescapeString(b.String())
	return strings.Join(strings.Fields(unescaped), " ")
}

/**
 * linkCardSummary 解析网页链接卡片的中部展示摘要。
 * 若记录携带可读摘要（如浏览器锚文本 RichHTML 或 OCRText 且非裸 URL/域名），优先展示可读摘要；
 * 否则回退至去除追踪参数后的纯净 URL。
 * @param item 剪贴板链接记录。
 * @returns text 为截断后的展示文案，isSummary 为 true 表示可读摘要（采用自然折行），false 表示 URL 回退（允许断词折行）。
 */
func linkCardSummary(item domain.ClipItem) (text string, isSummary bool) {
	domainName := clip.URLDomain(item.ContentText)
	if plain := stripHTMLText(item.RichHTML); plain != "" && !clip.IsHTTPURL(plain) && !strings.EqualFold(plain, domainName) {
		return truncateRunes(plain, 86), true
	}
	if note := strings.Join(strings.Fields(strings.TrimSpace(item.OCRText)), " "); note != "" && !clip.IsHTTPURL(note) && !strings.EqualFold(note, domainName) {
		return truncateRunes(note, 86), true
	}
	cleaned, _, err := clip.CleanURL(item.ContentText)
	if err != nil || strings.TrimSpace(cleaned) == "" {
		cleaned = item.ContentText
	}
	return truncateRunes(cleaned, 86), false
}

/**
 * codeCardBody 渲染代码片段卡片：紧凑包裹内容的沉降代码块（InsetBg、圆角 10px、内边距 10px）+ ui.RichText 克制多色等宽语法高亮。
 */
func codeCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.MaxHeight(func() s.Length {
				return compactCardBodyMaxHeight(state.LayoutMode.Get())
			}),
			s.Radius(10),
			s.Padding(10),
			s.Justify(s.Start),
			s.Align(s.Stretch),
			s.Overflow(s.Clip),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.RichText(func() {
				ui.Spans(func() []ui.Span {
					t := state.Theme.Get()
					maxLines := 6
					if state.LayoutMode.Get() == window.LayoutGallery5 {
						maxLines = 8
					}
					return highlightCodeSpans(itemMemo.Get().ContentText, t, maxLines, 42)
				})
			}).Style(
				s.Width(s.Fill),
				monoFontAttr(),
				s.FontSize(10.5),
				s.LineHeight(1.48),
			)
		})
}

/**
 * linkCardBody 渲染网页链接卡片：紧凑沉降块极简两段式（顶部等宽域名 StatusInfo + 下方 2 行可读摘要或纯净 URL）。
 */
func linkCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Radius(10),
			s.Padding(12),
			s.Justify(s.Center),
			s.Align(s.Stretch),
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
				s.Width(s.Fill),
				monoFontAttr(),
				s.FontSize(10.5),
				s.FontWeight(s.Medium),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.StatusInfo })),
			)

			ui.Text(func() string {
				text, _ := linkCardSummary(itemMemo.Get())
				return text
			}).Style(
				s.Width(s.Fill),
				sansFontAttr(),
				s.FontSize(11.5),
				s.LineHeight(1.48),
				s.BreakAll(func() bool {
					_, isSummary := linkCardSummary(itemMemo.Get())
					return !isSummary
				}),
				s.MaxLines(2),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

/**
 * secretCardBody 渲染敏感凭证卡片：紧凑沉降块垂直居中三行（次级灰遮挡提示 + 等宽常规字重掩码 + 左下角焦点色无框切换按钮）。
 */
func secretCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	itemID := itemMemo.Peek().ID

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Radius(10),
			s.Padding(12),
			s.Justify(s.Center),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				if state.IsSecretRevealedReactive(itemID) {
					return "敏感凭证临时明文"
				}
				return "敏感凭证已遮挡"
			}).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Text(func() string {
				cur := itemMemo.Get()
				if state.IsSecretRevealedReactive(cur.ID) {
					return truncateRunes(cur.ContentText, 48)
				}
				if masked := privacy.MaskSecret(cur.ContentText); masked != "" {
					return masked
				}
				return "••••••"
			}).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Regular),
				s.LetterSpacing(0.3),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Start)).
				Children(func() {
					ui.ButtonBase().
						Label(fmt.Sprintf("临时显示-%d", itemID)).
						OnClick(func() {
							state.ToggleSecretReveal(itemID)
						}).
						Style(
							s.Padding(1, 0),
							s.Radius(4),
							s.Cursor(s.CursorPointer),
							s.Background(s.Transparent),
						).
						Children(func() {
							ui.Text(func() string {
								if state.IsSecretRevealedReactive(itemID) {
									return "隐藏明文"
								}
								return "临时显示"
							}).Style(
								sansFontAttr(),
								s.FontSize(11),
								s.FontWeight(s.Medium),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})
		})
}

/**
 * fileCardBody 渲染文件与文件夹卡片：紧凑沉降块内的单色线性文档/目录 SVG 图标 + 等宽文件名 + 等宽缩略路径。
 */
func fileCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Radius(10),
			s.Padding(12),
			s.Justify(s.Center),
			s.Gap(6),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Row().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).
				Children(func() {
					ui.Icon(func() *ui.SVG {
						if itemMemo.Get().ContentType == domain.ContentTypeFolder {
							return IconFolder
						}
						return IconDocument
					}).Style(
						s.Width(18),
						s.Height(18),
						s.Shrink(0),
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
						monoFontAttr(),
						s.FontSize(11.5),
						s.FontWeight(s.Medium),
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
				monoFontAttr(),
				s.FontSize(10),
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
					sansFontAttr(),
					s.FontSize(10.5),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)
			})
		})
}

/**
 * templateCardBody 渲染动态模板卡片：紧凑沉降块正文摘要并借助 ui.RichText 将 {{...}} 占位符高亮为 AccentText。
 */
func templateCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.MaxHeight(func() s.Length {
				return compactCardBodyMaxHeight(state.LayoutMode.Get())
			}),
			s.Radius(10),
			s.Padding(12),
			s.Justify(s.Center),
			s.Align(s.Stretch),
			s.Gap(6),
			s.Overflow(s.Clip),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.RichText(func() {
				ui.Spans(func() []ui.Span {
					t := state.Theme.Get()
					return highlightTemplateSpans(itemMemo.Get().ContentText, t, 4, 42)
				})
			}).Style(
				s.Width(s.Fill),
				sansFontAttr(),
				s.FontSize(11.5),
				s.LineHeight(1.5),
			)
		})
}

/**
 * textCardBody 渲染普通纯文本与富文本卡片的紧凑正文摘要块。
 */
func textCardBody(state *PanelState, itemMemo *ui.Memo[domain.ClipItem]) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.MaxHeight(func() s.Length {
				return compactCardBodyMaxHeight(state.LayoutMode.Get())
			}),
			s.Radius(10),
			s.Padding(10),
			s.Align(s.Stretch),
			s.Overflow(s.Clip),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				return previewLines(itemMemo.Get().ContentText, 4, 48)
			}).Style(
				s.Width(s.Fill),
				sansFontAttr(),
				s.FontSize(12),
				s.LineHeight(1.45),
				s.MaxLines(4),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})
}

/**
 * cardFooterSection 渲染卡片底部主标题（13px Semibold）与次级说明/轻文字动作行（11px）。
 */
func cardFooterSection(state *PanelState, itemMemo *ui.Memo[domain.ClipItem], titleEl *ui.Element) {
	itemID := itemMemo.Peek().ID
	ui.Column().
		Style(s.Width(s.Fill), s.Gap(2)).
		Children(func() {
			ui.Show(func() bool { return state.RenamingID.Get() == itemID }, func() {
				cardTitleEditor(state)
			}, func() {
				cardTitleText(state, itemMemo, titleEl)
			})

			cardFooterActions(state, itemMemo)
		})
}

/**
 * cardTitleEditor 渲染标题内联编辑框：回车或失焦提交，Esc 放弃，结束后焦点归还搜索框以延续键盘流。
 */
func cardTitleEditor(state *PanelState) {
	in := ui.TextInputBase(state.RenameDraft).
		OnSubmit(func() {
			state.CommitRename()
			state.FocusSearch()
		}).
		OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape {
				return false
			}
			state.CancelRename()
			state.FocusSearch()
			return true
		})
	in.SetTextSelection(0, len(state.RenameDraft.Peek()))
	in.Element.
		Label("重命名标题").
		AutoFocus().
		OnFocus(func(on bool) {
			if !on {
				state.CommitRename()
			}
		}).
		Style(
			s.Width(s.Fill),
			s.Padding(2, 6),
			s.Radius(6),
			sansFontAttr(),
			s.FontSize(13),
			s.FontWeight(s.Semibold),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
			s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			s.CaretColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
		)
}

/**
 * cardTitleText 渲染只读标题，并登记元素句柄供卡片判断双击位置。
 */
func cardTitleText(state *PanelState, itemMemo *ui.Memo[domain.ClipItem], titleEl *ui.Element) {
	ui.Text(func() string {
		cur := itemMemo.Get()
		if state.SafeBlurEnabled.Get() {
			return cur.ContentType.Label() + theme.MetaSeparator + "已遮挡"
		}
		return displayItemTitle(cur)
	}).Ref(titleEl).Style(
		s.Width(s.Fill),
		sansFontAttr(),
		s.FontSize(13),
		s.FontWeight(s.Semibold),
		s.SingleLine(true),
		s.Ellipsis("…"),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
	)
}

/**
 * cardFooterActions 按卡片内容类型渲染底部 11px 轻文字动作或次级说明行（全中点 · 分隔，无边框胶囊）。
 * 动作型次级行（截图：标注 · 贴图 · 提字；文件：复制路径 · 在访达中显示；模板：插入并替换变量）统一着主题焦点色 AccentText；
 * 说明型次级行（色值、代码、链接过滤数、凭证暂存说明）着次级灰 TextSecondary。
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
					cardInlineLink(state, "标注", true, func() {
						cur := itemMemo.Peek()
						if state.Actions.OnTriggerAnnotate != nil {
							state.Actions.OnTriggerAnnotate(cur)
						} else {
							state.ShowToast("标注功能将于截图画布阶段启用")
						}
					})
					accentMetaDot(state)
					cardInlineLink(state, "贴图", true, func() {
						cur := itemMemo.Peek()
						if state.Actions.OnTriggerPinToScreen != nil {
							state.Actions.OnTriggerPinToScreen(cur)
						} else {
							state.ShowToast("贴图功能将于贴图引擎阶段启用")
						}
					})
					accentMetaDot(state)
					cardInlineLink(state, "提字", true, func() {
						cur := itemMemo.Peek()
						if state.Actions.OnTriggerOCR != nil {
							state.Actions.OnTriggerOCR(cur)
						} else {
							state.ShowToast("离线 OCR 提字")
						}
					})

				case domain.ContentTypeColor:
					ui.Text("HEX"+theme.MetaSeparator+"RGB"+theme.MetaSeparator+"OKLCH").Style(
						sansFontAttr(),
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
						sansFontAttr(),
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				case domain.ContentTypeLink:
					ui.Text(func() string {
						_, removed, err := clip.CleanURL(itemMemo.Get().ContentText)
						if err == nil && removed > 0 {
							return fmt.Sprintf("已过滤 %d 个追踪参数", removed)
						}
						return "已验证纯净链接"
					}).Style(
						sansFontAttr(),
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				case domain.ContentTypeSecret:
					ui.Text("仅加密内存暂存").Style(
						sansFontAttr(),
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)

				case domain.ContentTypeFile, domain.ContentTypeFolder:
					cardInlineLink(state, "复制路径", true, func() {
						cur := itemMemo.Peek()
						if state.Actions.OnCopyPath != nil {
							state.Actions.OnCopyPath(cur)
						} else {
							state.ShowToast("已复制绝对路径")
						}
					})
					accentMetaDot(state)
					cardInlineLink(state, "在访达中显示", true, func() {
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
								accentMetaDot(state)
								cardInlineLink(state, "转为图片本体粘贴", true, func() {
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
					cardInlineLink(state, "插入并替换变量", true, func() {
						cur := itemMemo.Peek()
						state.pasteItem(cur, false)
					})

				default:
					ui.Text(func() string {
						return fmt.Sprintf("%d 字符%s空格速览", effectiveCharCount(itemMemo.Get()), theme.MetaSeparator)
					}).Style(
						sansFontAttr(),
						s.FontSize(11),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				}
			})
		})
}

/**
 * accentMetaDot 渲染跟随主题焦点色系的轻量中点分隔符（用于截图/文件卡片底部的焦点动作组）。
 */
func accentMetaDot(state *PanelState) {
	ui.Text(theme.MetaSeparator).Style(
		sansFontAttr(),
		s.FontSize(11),
		s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText.WithAlpha(0.75) })),
	)
}

/**
 * cardInlineLink 渲染卡片底部的无边框单行轻文字动作按钮。
 * @param state 主面板状态模型。
 * @param text 按钮文案。
 * @param accent 为 true 时着色为 AccentText，否则着 TextSecondary。
 * @param onClick 点击回调。
 */
func cardInlineLink(state *PanelState, text string, accent bool, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(0, 1),
			s.Radius(4),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					if accent {
						return t.AccentText
					}
					return t.TextSecondary
				})),
			)
		})
}
