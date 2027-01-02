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
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * QuickLookOverlay 渲染居中放大的无边框毛玻璃空格速览浮窗。
 * 随 QuickLookOpen 信号动态挂载与销毁，关闭时自动清理临时明文敏感凭证。
 * @param state 主面板状态模型。
 */
func QuickLookOverlay(state *PanelState) {
	ui.Show(state.QuickLookOpen, func() {
		ui.Overlay(func() {
			sidebar := nearbySidebarVisible(state)
			size := ui.Current().Size()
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
						Label(locales.QuicklookLabel).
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
								maxW, padRight, minH := t.Layout.QuickLookWidth, float32(20), float32(0)
								if sidebar.Get() {
									// 侧边提示脱离文档流，正文以右内边距为它让出位置。
									maxW = quickLookContextWidth
									padRight += nearbySidebarWidth + 16
									minH = min(nearbySidebarMinHeight, (size.Get().Height-48)*0.88)
								}
								return s.Of(
									s.Position(s.Relative),
									s.Width(s.Fill),
									s.MaxWidth(maxW),
									s.MinHeight(minH),
									s.MaxHeight(s.Percent(88)),
									s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
									s.Radius(t.Radius.XL),
									s.Padding(20, padRight, 20, 20),
									s.Gap(14),
									s.Overflow(s.Clip),
								)
							}),
							bindPanelShadow(state),
						).
						Children(func() {
							type lookKey struct {
								id                int64
								encrypted, locked bool
								// 同步换掉内容后整体重建，图片、链接与色值视图都按打开时的副本渲染。
								hash, media string
							}
							ui.DynamicOn(func() lookKey {
								it := state.QuickLookItem.Get()
								if it == nil {
									return lookKey{}
								}
								return lookKey{
									id: it.ID, encrypted: it.IsEncrypted, locked: state.ItemLockedReactive(*it),
									hash: it.ContentHash, media: it.MediaOriginalPath,
								}
							}, func(key lookKey) {
								if key.id == 0 {
									return
								}
								cur := state.QuickLookItem.Peek()
								if cur == nil {
									return
								}
								quickLookCardBody(state, *cur, key.locked)
							})
							ui.Show(sidebar, func() { nearbyContextSidebar(state) })
						})
				})
		})
	})
}

/**
 * quickLookCardBody 渲染单条记录的完整空格速览头部、按内容类型定制的主体与底部操作栏。
 */
func quickLookCardBody(state *PanelState, initial domain.ClipItem, locked bool) {
	itemID := initial.ID

	// 顶部元信息与通用动作栏。抽屉态只有 380 宽，动作放不进一行时换行，并省去行首行尾会悬空的中点。
	// 英文动作名较长，右侧又有关联记录时，整组动作落到下一行，避免压住侧栏。
	compact := compactWindow()
	actionDot := func() {
		ui.Show(func() bool { return !compact.Get() }, func() { metaDot(state) })
	}
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
			s.Wrap(true),
		).
		Children(func() {
			ui.Text(func() string {
				return displaySourceName(initial) + theme.MetaSeparator + initial.ContentType.Label()
			}).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Row().
				Style(s.Align(s.Center), s.Gap(4), s.Wrap(compact)).
				Children(func() {
					if initial.ContentType != domain.ContentTypeSecret && !initial.IsSecret && !initial.IsEncrypted {
						borderlessActionButton(state, locales.QuicklookPin, true, func() {
							if cur := state.QuickLookItem.Peek(); cur != nil {
								state.PinItemToScreen(*cur)
							}
						})
						actionDot()
					}
					borderlessActionButton(state, locales.PanelMenuAddToGroup, false, nil).
						PopoverMenuButton(func(m *ui.Menu) {
							styleMenu(state, m)
							if cur := state.QuickLookItem.Peek(); cur != nil {
								buildAssignMenu(state, m, []domain.ClipItem{*cur})
							}
						})
					actionDot()
					borderlessActionButton(state, locales.QuicklookTogglePin, false, func() {
						cur := state.QuickLookItem.Peek()
						if cur == nil {
							return
						}
						if state.Actions.OnTogglePin != nil {
							state.Actions.OnTogglePin(*cur)
						} else {
							state.ShowToast(locales.QuicklookPinToggled())
						}
					})
					actionDot()
					borderlessActionButton(state, locales.PanelMenuDelete, false, func() {
						cur := state.QuickLookItem.Peek()
						if cur == nil {
							return
						}
						if state.Actions.OnDelete != nil {
							state.Actions.OnDelete(*cur)
						}
						state.CloseQuickLook()
					})
					actionDot()
					ui.ButtonBase().
						Label(locales.QuicklookClose).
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
							ui.Text(locales.QuicklookClose).Style(
								sansFontAttr(),
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})
		})

	quickLookReturnBar(state)

	// 中部可滚动内容主体，依据内容类型定制。
	sidebar := nearbySidebarVisible(state)
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Grow(1), s.MaxHeight(440)).
		Children(func() {
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(12)).
				Children(func() {
					if locked {
						lockedItemBlock(state)
						return
					}
					// 侧边提示已经遮挡的内容，点开后同样保持遮挡。直接从卡片打开的速览维持原有行为。
					ui.Show(func() bool { return state.SafeBlurEnabled.Get() && state.quickLookOrigin.Get() != nil }, func() {
						nearbyBlurBlock(state)
					}, func() {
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
					ui.Show(func() bool { return len(state.NearbyContext.Get()) > 0 && !sidebar.Get() }, func() {
						nearbyContextFold(state)
					})
				})
		})

	// 底部快捷粘贴、文本工坊、顺序队列、便利贴与退出提示栏。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(10),
			s.Wrap(true),
		).
		Children(func() {
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
				Children(func() {
					borderlessPillButton(state, locales.QuicklookPaste, func() bool { return true }, func() {
						if cur := state.QuickLookItem.Peek(); cur != nil {
							state.pasteItem(*cur, false)
						}
					})
					borderlessPillButton(state, locales.PanelMenuPastePlain, nil, func() {
						if cur := state.QuickLookItem.Peek(); cur != nil {
							state.pasteItem(*cur, true)
						}
					})

					if !initial.IsEncrypted && (initial.ContentType == domain.ContentTypeText ||
						initial.ContentType == domain.ContentTypeRichText ||
						initial.ContentType == domain.ContentTypeCode ||
						initial.ContentType == domain.ContentTypeLink ||
						initial.ContentType == domain.ContentTypeTemplate) {
						borderlessPillButton(state, locales.QuicklookTextWorkshop, nil, func() {
							if cur := state.QuickLookItem.Peek(); cur != nil {
								state.CloseQuickLook()
								state.OpenTextWorkshopForItem(*cur)
							}
						})
					}

					if initial.ContentType != domain.ContentTypeSecret && !initial.IsSecret && !initial.IsEncrypted {
						borderlessPillButton(state, locales.QuicklookEnqueue, nil, func() {
							if cur := state.QuickLookItem.Peek(); cur != nil {
								state.EnqueueItem(*cur)
							}
						})
					}
				})

			ui.Text(locales.QuicklookExitHint).Style(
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
				quickLookChangeBar(state)
				ui.Text(locales.QuicklookEditTitle).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)

				titleInput := ui.TextInputBase(state.QuickLookDraftTitle).
					Placeholder(locales.QuicklookTitlePlaceholder)
				titleInput.Element.
					Label(locales.QuicklookTitleLabel).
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

				ui.Text(locales.QuicklookEditBody).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
				)

				contentArea := ui.TextAreaBase(state.QuickLookDraftContent).
					Placeholder(locales.QuicklookBodyPlaceholder).
					Lines(6, 14)
				contentArea.Element.
					Label(locales.QuicklookBodyLabel).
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
						borderlessPillButton(state, locales.QuicklookSave, func() bool { return true }, func() {
							state.SaveQuickLookEdit()
						})
						borderlessPillButton(state, locales.QuicklookCancelEdit, nil, func() {
							state.CancelQuickLookEdit()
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
								return panelItemTitle(*cur, false)
							}
							return panelItemTitle(initial, false)
						}).Style(
							s.FontSize(16),
							s.FontWeight(s.Semibold),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)

						borderlessPillButton(state, locales.QuicklookEdit, nil, func() {
							state.EnterQuickLookEdit()
						})
					})

				if initial.ContentType == domain.ContentTypeCode {
					lang, ok := clip.DetectCodeLanguage(initial.ContentText)
					ui.Text(func() string {
						name := lang
						if !ok || name == "" {
							name = locales.CardCode()
						}
						return locales.QuicklookCodeSummary(name, countTextLines(initial.ContentText), effectiveCharCount(initial))
					}).
						Style(
							s.FontSize(11),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
				} else if initial.ContentType == domain.ContentTypeTemplate {
					if vars := clip.ExtractTemplateVars(initial.ContentText); len(vars) > 0 {
						ui.Text(func() string { return locales.QuicklookVariables(strings.Join(vars, theme.MetaSeparator)) }).Style(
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
			ui.Text(func() string { return panelItemTitle(item, false) }).Style(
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
	imgBmp := useItemThumbnail(state, func() domain.ClipItem {
		if live := state.QuickLookItem.Get(); live != nil {
			return *live
		}
		return item
	}, encryptedRoleOriginal, quickLookImageMaxSide)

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

			ui.Text(func() string {
				size := locales.QuicklookLocalImage()
				if item.ImageWidth > 0 && item.ImageHeight > 0 {
					size = fmt.Sprintf("%d × %d px", item.ImageWidth, item.ImageHeight)
				}
				return locales.QuicklookZoom(size, fmt.Sprintf("%.1f", state.QuickLookZoom.Get()))
			}).Style(
				monoFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
			)

			if item.MediaOriginalPath != "" && !item.IsEncrypted {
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
			ui.Text(locales.QuicklookOCRTitle).Style(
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
				if ocrText == "" && cur.IsEncrypted {
					return locales.QuicklookOCRPrivate()
				}
				if ocrText == "" {
					return locales.QuicklookOCREmpty()
				}
				return ocrText
			}).Style(
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})

	// 图片二次加工入口：标注 · 贴图 · 提字。私密图片不提供，避免明文写到分组之外。
	if item.IsEncrypted {
		return
	}
	ui.Row().
		Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
		Children(func() {
			borderlessPillButton(state, locales.QuicklookAnnotate, nil, func() { state.AnnotateItem(item) })
			borderlessPillButton(state, locales.QuicklookPin, nil, func() { state.PinItemToScreen(item) })
			borderlessPillButton(state, locales.QuicklookExtractText, nil, func() { state.RecognizeItemText(item) })
		})
}

/**
 * quickLookLinkView 渲染链接速览：完整地址、纯净链接预览、浏览器打开与复制纯净链接。
 */
func quickLookLinkView(state *PanelState, item domain.ClipItem) {
	domainName := func() string {
		if host := clip.URLDomain(item.ContentText); host != "" {
			return host
		}
		return locales.CardWebLink()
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
			ui.Text(locales.QuicklookFullLink).Style(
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
				ui.Text(func() string { return locales.QuicklookCleanLink(removed) }).Style(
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
			borderlessPillButton(state, locales.QuicklookOpenInBrowser, nil, func() {
				if state.Actions.OnOpenURL != nil {
					state.Actions.OnOpenURL(item)
				} else {
					state.ShowToast(locales.QuicklookOpenedInBrowser())
				}
			})
			borderlessPillButton(state, locales.QuicklookCopyCleanLink, nil, func() {
				if state.Actions.OnCopyCleanURL != nil {
					state.Actions.OnCopyCleanURL(item)
				} else {
					state.ShowToast(locales.QuicklookCleanLinkCopied())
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
			ui.Text(func() string {
				return locales.QuicklookBestText(fgRGBA.Hex(), analysis.Contrast.FormattedBestRatio, analysis.Contrast.BestLevel)
			}).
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
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Radius(10),
			s.Justify(s.SpaceBetween),
			s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(func() string {
				return locales.QuicklookBlackContrast(fmt.Sprintf("%.2f", analysis.Contrast.OnBlack),
					contrastPassLabel(analysis.Contrast.BlackAAA, analysis.Contrast.BlackAA))
			}).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					if analysis.Contrast.BlackAA {
						return t.StatusSuccess
					}
					return t.TextSecondary
				})),
			)
			ui.Text(func() string {
				return locales.QuicklookWhiteContrast(fmt.Sprintf("%.2f", analysis.Contrast.OnWhite),
					contrastPassLabel(analysis.Contrast.WhiteAAA, analysis.Contrast.WhiteAA))
			}).Style(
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

						borderlessPillButton(state, func() string { return locales.QuicklookCopyFormat(fmtItem.name) }, nil, func() {
							if state.Actions.OnCopyColor != nil {
								state.Actions.OnCopyColor(item, fmtItem.name, fmtItem.val)
							} else {
								if c := ui.Current(); c != nil {
									c.WriteClipboard(fmtItem.val)
								}
							}
							state.ShowToast(locales.QuicklookFormatCopied(fmtItem.name, fmtItem.val))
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
			title := func() string {
				if firstPath != "" {
					return filepath.Base(strings.TrimRight(firstPath, "/"))
				}
				return panelItemTitle(item, false)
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
			ui.Text(locales.QuicklookFullPath).Style(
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
			borderlessPillButton(state, locales.QuicklookCopyFullPath, nil, func() {
				if state.Actions.OnCopyPath != nil {
					state.Actions.OnCopyPath(item)
				} else {
					state.ShowToast(locales.CardPathCopied())
				}
			})
			borderlessPillButton(state, locales.CommonShowInFinder, nil, func() {
				if state.Actions.OnRevealInFinder != nil {
					state.Actions.OnRevealInFinder(item)
				} else {
					state.ShowToast(locales.CardShownInFinder())
				}
			})
			if item.ContentType == domain.ContentTypeFile && len(paths) > 0 && isImageFilePath(paths[0]) {
				borderlessPillButton(state, locales.CardPasteAsImage, func() bool { return true }, func() {
					if state.Actions.OnPasteImageFile != nil {
						state.Actions.OnPasteImageFile(item)
					} else {
						state.ShowToast(locales.CardPastedAsImage())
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
			ui.Text(func() string { return panelItemTitle(item, false) }).Style(
				s.FontSize(15),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text(func() string {
				if cd := privacy.FormatCountdown(item.ExpiresAt, state.Now.Get()); cd != "" {
					return cd
				}
				return locales.CardMemoryOnly()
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

			ui.Text(locales.QuicklookSecretNote).Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
			)
		})

	ui.Row().
		Style(s.Align(s.Center), s.Gap(8)).
		Children(func() {
			ui.ButtonBase().
				Label(locales.QuicklookRevealLabel).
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
							return locales.CardHideSecret()
						}
						return locales.CardRevealSecret()
					}).Style(
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
				})
		})
}

/**
 * contrastPassLabel 将 WCAG 对比度合格布尔值转换为当前语言的等级描述。
 */
func contrastPassLabel(aaa, aa bool) string {
	switch {
	case aaa:
		return locales.QuicklookPassAAA()
	case aa:
		return locales.QuicklookPassAA()
	default:
		return locales.QuicklookPassNone()
	}
}
