package ui

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * OCRWindowActions 定义离线 OCR 与二维码识别结果浮窗的外部动作回调集合。
 */
type OCRWindowActions struct {
	/** OnCopyText 复制指定文本至系统剪贴板（支持编辑后复制、复制全文及二维码单条复制）。 */
	OnCopyText func(text string)
	/** OnSaveAsTextCard 将当前编辑或识别后的文本一键存入统一剪贴板资料库作为纯文本卡片。 */
	OnSaveAsTextCard func(text string)
	/** OnOpenURL 安全打开合法的 http/https 二维码网址。 */
	OnOpenURL func(rawURL string)
	/** OnClose 关闭结果浮窗（Esc 或关闭按钮）。 */
	OnClose func()
}

/**
 * OCRWindowState 持有离线 OCR 与多二维码解析结果浮窗的全部响应式状态。
 */
type OCRWindowState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Actions 为复制、存卡片、打开链接与关闭回调集合。 */
	Actions OCRWindowActions

	/** Loading 指示当前是否正在本地执行离线识别。 */
	Loading *ui.Signal[bool]
	/** ErrorMessage 保存识别失败时的可读错误提示。 */
	ErrorMessage *ui.Signal[string]
	/** Analysis 保存最新的离线 OCR 与二维码聚合分析结果。 */
	Analysis *ui.Signal[ocr.AnalysisResult]
	/** EditableText 绑定可编辑与可划选的多行识别文本输入框。 */
	EditableText *ui.Signal[string]
	/** FallbackNotice 保存从增强 ONNX 自动回退至 Apple Vision 时的可读提示文案。 */
	FallbackNotice *ui.Signal[string]
	fallback       liveText
	/** ToastMessage 保存浮窗内轻量操作反馈文案。 */
	ToastMessage *ui.Signal[string]
}

/**
 * NewOCRWindowState 创建离线 OCR 与二维码结果浮窗状态模型。
 * @param th 语义主题响应式信号（nil 时自动回退为默认暖玉琥珀）。
 * @param actions 外部交互动作回调集合。
 * @returns 初始化完成的 OCRWindowState 指针。
 */
func NewOCRWindowState(th *ui.Signal[theme.Theme], actions OCRWindowActions) *OCRWindowState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &OCRWindowState{
		Theme:          th,
		Actions:        actions,
		Loading:        ui.NewSignal(false),
		ErrorMessage:   ui.NewSignal(""),
		Analysis:       ui.NewSignalFunc(ocr.AnalysisResult{}, nil),
		EditableText:   ui.NewSignal(""),
		FallbackNotice: ui.NewSignal(""),
		ToastMessage:   ui.NewSignal(""),
	}
}

/**
 * SetFallbackNotice 设置引擎回退提示文案（例如增强模型未安装或校验失败时已平滑回退至 Apple Vision）。
 */
func (st *OCRWindowState) SetFallbackNotice(msg string) {
	st.FallbackNotice.Set(strings.TrimSpace(msg))
}

/**
 * SetAnalysis 写入最新的离线 OCR 与二维码聚合分析结果，结束加载态并同步填充可编辑文本框。
 * @param res 离线识别服务返回的聚合分析结果。
 */
func (st *OCRWindowState) SetAnalysis(res ocr.AnalysisResult) {
	copied := res
	copied.QRCodes = slices.Clone(res.QRCodes)
	copied.AutoOpenedURLs = slices.Clone(res.AutoOpenedURLs)
	copied.OCR.Blocks = slices.Clone(res.OCR.Blocks)

	// 若调用方仅填充了 QRCodes 而未预填计数，则自动推导链接与纯文本计数。
	if len(copied.QRCodes) > 0 && copied.URLCount == 0 && copied.TextQRCount == 0 {
		for _, qr := range copied.QRCodes {
			if qr.IsURL && ocr.IsSafeHTTPURL(qr.Payload) {
				copied.URLCount++
			} else {
				copied.TextQRCount++
			}
		}
	}

	st.Loading.Set(false)
	st.ErrorMessage.Set("")
	st.Analysis.Set(copied)
	st.EditableText.Set(copied.OCR.FullText)
	// 若引擎字段内含自动回退后缀，同步提取为显式回退提示。
	if strings.Contains(strings.ToLower(copied.OCR.Engine), "fallback") || strings.Contains(copied.OCR.Engine, "回退") {
		st.fallback.set(st.FallbackNotice, func() string { return formatOCRFallbackHint(copied.OCR.Engine) })
	} else {
		st.FallbackNotice.Set("")
	}
	st.ToastMessage.Set("")
}

/**
 * SetLoading 更新离线识别加载中状态；进入加载态时自动清除旧错误与提示文案。
 * @param loading true 表示正在识别。
 */
func (st *OCRWindowState) SetLoading(loading bool) {
	st.Loading.Set(loading)
	if loading {
		st.ErrorMessage.Set("")
		st.ToastMessage.Set("")
	}
}

/**
 * SetError 写入离线识别错误信息并结束加载态。
 * @param errMsg 面向用户的简体中文错误说明。
 */
func (st *OCRWindowState) SetError(errMsg string) {
	st.Loading.Set(false)
	st.ErrorMessage.Set(strings.TrimSpace(errMsg))
}

/**
 * Close 关闭 OCR 与二维码结果浮窗并触发 OnClose 回调。
 */
func (st *OCRWindowState) Close() {
	if st.Actions.OnClose != nil {
		st.Actions.OnClose()
	}
}

/**
 * OCRWindowView 构建彻底无边框毛玻璃的离线 OCR 与二维码识别结果浮窗视图。
 * 支持文本划选编辑后复制、复制全文、一键存为纯文本卡片、多二维码分类展示与 Esc 关闭。
 * @param st OCR 结果浮窗状态模型。
 * @returns 供 MyGo 窗口或 ui.NewTester 使用的视图构建函数。
 */
func OCRWindowView(st *OCRWindowState) func() {
	return func() {
		onLanguageSwitch(func() { st.ToastMessage.Set("") })
		// 独立 OCR 浮窗保持顶层根画布透明，让原生 NSVisualEffectView 毛玻璃穿透。
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(12),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				// 按 Esc 关闭结果浮窗。
				ui.Shortcut(0, ui.KeyEscape, func() {
					st.Close()
				})

				// 主无边框毛玻璃面板容器。
				ui.Column().
					Label(locales.ToolsOCRLabel).
					Style(
						s.Dynamic(func() s.Attr {
							t := st.Theme.Get()
							return s.Of(
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
								s.Radius(t.Radius.XL),
								s.Padding(20),
								s.Gap(14),
								s.Overflow(s.Clip),
							)
						}),
						bindSignalShadow(st.Theme),
					).
					Children(func() {
						// 顶部标题与元信息行（中点 · 连接引擎与耗时）。
						ocrHeaderBar(st)

						// 自动回退提示条（仅当从增强 ONNX 回退至 Apple Vision 时出现）。
						ui.Show(func() bool {
							return !st.Loading.Get() && strings.TrimSpace(st.FallbackNotice.Get()) != ""
						}, func() {
							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Padding(6, 12),
									s.Radius(10),
									s.Align(s.Center),
									s.Gap(8),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
								).
								Children(func() {
									renderSVGIcon(IconAlertTriangle, 14, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
									ui.Text(func() string { return st.fallback.text(st.FallbackNotice) }).Style(
										sansFontAttr(),
										s.FontSize(11.5),
										s.FontWeight(s.Medium),
										s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						})

						// 轻量无边框反馈提示条。
						ui.Show(func() bool {
							return strings.TrimSpace(st.ToastMessage.Get()) != ""
						}, func() {
							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Padding(6, 12),
									s.Radius(10),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
								).
								Children(func() {
									ui.Text(st.ToastMessage).Style(
										s.FontSize(12),
										s.FontWeight(s.Medium),
										s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						})

						// 主体区：加载态 / 错误态 / 识别文本与二维码结果。
						ui.Show(st.Loading, func() {
							ocrLoadingBody(st)
						}, func() {
							ui.Show(func() bool {
								return strings.TrimSpace(st.ErrorMessage.Get()) != ""
							}, func() {
								ocrErrorBody(st)
							}, func() {
								ocrResultBody(st)
							})
						})
					})
			})
	}
}

/**
 * ocrHeaderBar 渲染浮窗顶部标题、引擎与耗时元信息及无框关闭按钮。
 */
func ocrHeaderBar(st *OCRWindowState) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
		).
		Children(func() {
			ui.Row().
				Style(s.Grow(1), s.Align(s.Center), s.Gap(10)).
				Children(func() {
					renderSVGIcon(IconOCR, 18, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
						return t.AccentText
					}))
					ui.Column().
						Style(s.Grow(1), s.Gap(2)).
						Children(func() {
							ui.Text(locales.ToolsOCRTitle).Style(
								sansFontAttr(),
								s.FontSize(16),
								s.FontWeight(s.Semibold),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
							ui.Text(func() string {
								if st.Loading.Get() {
									return locales.ToolsOCRSubtitleLoading()
								}
								if errMsg := strings.TrimSpace(st.ErrorMessage.Get()); errMsg != "" {
									return locales.ToolsOCRSubtitleError()
								}
								res := st.Analysis.Get()
								engine := formatOCREngineName(res.OCR.Engine)
								ms := res.OCR.Duration.Milliseconds()
								if ms < 0 {
									ms = 0
								}
								return locales.ToolsOCRSubtitleDone(engine, strconv.FormatInt(ms, 10))
							}).Style(
								monoFontAttr(),
								s.FontSize(11),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
							)
						})
				})

			ocrPillButtonWithIcon(st, IconClose, locales.CommonClose, false, func() {
				st.Close()
			})
		})
}

/**
 * ocrLoadingBody 渲染纯本地离线识别中的柔和占位状态。
 */
func ocrLoadingBody(st *OCRWindowState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(10),
			s.Padding(20),
			s.Radius(14),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Spinner()
			ui.Text(locales.ToolsOCRRecognizing).Style(
				sansFontAttr(),
				s.FontSize(13),
				s.FontWeight(s.Medium),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
		})
}

/**
 * ocrErrorBody 渲染无边框错误提示区块。
 */
func ocrErrorBody(st *OCRWindowState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(8),
			s.Padding(20),
			s.Radius(14),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			ui.Text(locales.ToolsOCRFailed).Style(
				s.FontSize(14),
				s.FontWeight(s.Semibold),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.StatusDanger })),
			)
			ui.Text(st.ErrorMessage).Style(
				s.FontSize(12),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

/**
 * ocrResultBody 渲染可编辑识别文本区、文本复制/入史动作栏以及按需显示的二维码结果区块。
 */
func ocrResultBody(st *OCRWindowState) {
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Grow(1)).
		Children(func() {
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(14)).
				Children(func() {
					// 可编辑/可划选多行文本区域（彻底无边框微沉降平面）。
					area := ui.TextAreaBase(st.EditableText).
						Placeholder(locales.ToolsOCRPlaceholder).
						Lines(7, 14)
					area.Element.
						Label(locales.ToolsOCRTextLabel).
						Style(
							s.Width(s.Fill),
							s.MinHeight(156),
							s.Padding(12, 14),
							s.Radius(12),
							s.FontSize(13),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
						)

					// 文本操作行：复制编辑/全文、恢复原文（仅修改后显示）、存为纯文本卡片。
					ui.Row().
						Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Wrap(true),
							s.Gap(8),
						).
						Children(func() {
							ui.Row().
								Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
								Children(func() {
									ocrPillButtonWithIcon(st, IconCopy, locales.ToolsOCRCopyAll, true, func() {
										txt := st.EditableText.Peek()
										if st.Actions.OnCopyText != nil {
											st.Actions.OnCopyText(txt)
										}
										if txt != st.Analysis.Peek().OCR.FullText {
											st.ToastMessage.Set(locales.ToolsOCRCopiedEdited())
										} else {
											st.ToastMessage.Set(locales.ToolsOCRCopiedAll())
										}
									})

									ocrPillButton(st, locales.ToolsOCRSaveCard, false, func() {
										txt := st.EditableText.Peek()
										if st.Actions.OnSaveAsTextCard != nil {
											st.Actions.OnSaveAsTextCard(txt)
										}
										st.ToastMessage.Set(locales.ToolsOCRSavedCard())
									})

									ui.Show(func() bool {
										return st.EditableText.Get() != st.Analysis.Get().OCR.FullText
									}, func() {
										ocrPillButton(st, locales.ToolsOCRRestore, false, func() {
											st.EditableText.Set(st.Analysis.Peek().OCR.FullText)
											st.ToastMessage.Set(locales.ToolsOCRRestored())
										})
									})
								})

							ui.Text(locales.ToolsOCREscHint).Style(
								s.FontSize(11),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
							)
						})

					// 二维码结果区块：仅当检出二维码时渲染。
					ui.Show(func() bool {
						return len(st.Analysis.Get().QRCodes) > 0
					}, func() {
						ocrQRCodeSection(st)
					})
				})
		})
}

/**
 * ocrQRCodeSection 渲染检出的单个或多个二维码列表，以中点 · 汇总数量，并仅对合法 http/https 链接显示「打开链接」。
 */
func ocrQRCodeSection(st *OCRWindowState) {
	ui.Column().
		Label(locales.ToolsOCRQRLabel).
		Style(
			s.Width(s.Fill),
			s.Padding(14),
			s.Radius(14),
			s.Gap(10),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			// 中点分隔统计行（如：二维码 2 · 链接 1 · 文本 1）。
			ui.Text(func() string {
				res := st.Analysis.Get()
				urlCnt := 0
				textCnt := 0
				for _, qr := range res.QRCodes {
					if qr.IsURL && ocr.IsSafeHTTPURL(qr.Payload) {
						urlCnt++
					} else {
						textCnt++
					}
				}
				return locales.ToolsOCRQRSummary(len(res.QRCodes), urlCnt, textCnt)
			}).Style(
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			// 逐项展示二维码内容与操作轻按钮。
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(8)).
				Children(func() {
					ui.For(func() []domain.QRCodeItem {
						return st.Analysis.Get().QRCodes
					}, func(item domain.QRCodeItem) string {
						return item.Payload
					}, func(item domain.QRCodeItem) {
						qr := item
						safeURL := qr.IsURL && ocr.IsSafeHTTPURL(qr.Payload)
						ui.Row().
							Style(
								s.Width(s.Fill),
								s.Padding(10, 12),
								s.Radius(10),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(10),
								s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
							).
							Children(func() {
								ui.Column().
									Style(s.Grow(1), s.Gap(2)).
									Children(func() {
										kindLabel := locales.ToolsOCRPlainText
										if safeURL {
											kindLabel = locales.ToolsOCRLink
										}
										ui.Text(kindLabel).Style(
											s.FontSize(11),
											s.FontWeight(s.Medium),
											s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
												if safeURL {
													return t.StatusInfo
												}
												return t.TextSecondary
											})),
										)
										ui.Text(qr.Payload).Style(
											s.FontSize(12),
											s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
										)
									})

								ui.Row().
									Style(s.Align(s.Center), s.Gap(6)).
									Children(func() {
										ui.ButtonBase().
											Label(func() string { return locales.ToolsOCRCopyQRLabel(qr.Payload) }).
											OnClick(func() {
												if st.Actions.OnCopyText != nil {
													st.Actions.OnCopyText(qr.Payload)
												}
												st.ToastMessage.Set(locales.ToolsOCRCopiedQR())
											}).
											Style(
												s.Padding(5, 10),
												s.Radius(8),
												s.Cursor(s.CursorPointer),
												s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
												s.Hover(s.Background(s.Palette.SurfaceHover)),
											).
											Children(func() {
												ui.Text(locales.CommonCopy).Style(
													s.FontSize(11),
													s.FontWeight(s.Medium),
													s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
												)
											})

										if safeURL {
											ui.ButtonBase().
												Label(func() string { return locales.ToolsOCROpenLinkLabel(qr.Payload) }).
												OnClick(func() {
													if st.Actions.OnOpenURL != nil {
														st.Actions.OnOpenURL(qr.Payload)
													}
												}).
												Style(
													s.Padding(5, 10),
													s.Radius(8),
													s.Cursor(s.CursorPointer),
													s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
													s.Hover(s.Background(s.Palette.SurfaceHover)),
												).
												Children(func() {
													ui.Text(locales.ToolsOCROpenLink).Style(
														s.FontSize(11),
														s.FontWeight(s.Semibold),
														s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
													)
												})
										}
									})
							})
					})
				})
		})
}

/**
 * ocrPillButton 渲染 OCR 浮窗内的无边框轻操作按钮。
 */
func ocrPillButton[V ui.StringValue](st *OCRWindowState, label V, primary bool, onClick func()) {
	ocrPillButtonWithIcon(st, nil, label, primary, onClick)
}

/**
 * ocrPillButtonWithIcon 渲染可选携带单色线性 SVG 图标的 OCR 浮窗无边框轻操作按钮。
 */
func ocrPillButtonWithIcon[V ui.StringValue](st *OCRWindowState, icon *ui.SVG, label V, primary bool, onClick func()) {
	colorFn := func() s.Color {
		t := st.Theme.Get()
		if primary {
			return t.AccentText.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}

	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(6, 12),
			s.Radius(10),
			s.Gap(5),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if primary {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			if icon != nil {
				renderSVGIcon(icon, 14, colorFn)
			}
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

/**
 * formatOCREngineName 将引擎标识转换为清晰的界面展示名称，支持 Apple Vision、本地增强 ONNX 与回退标记。
 */
func formatOCREngineName(engine string) string {
	raw := strings.TrimSpace(engine)
	low := strings.ToLower(raw)
	switch {
	case low == "", low == "apple_vision", low == "vision":
		return locales.ToolsOCREngineVision()
	case strings.Contains(low, "fallback") && strings.Contains(low, "vision"):
		return locales.ToolsOCREngineFallback()
	case strings.Contains(low, "local_onnx"), strings.Contains(low, "onnx"):
		return locales.ToolsOCREngineONNX()
	default:
		return raw
	}
}

/**
 * formatOCRFallbackHint 从含回退标记的引擎字符串生成面向用户的回退说明。
 */
func formatOCRFallbackHint(engine string) string {
	raw := strings.TrimSpace(engine)
	if idx := strings.Index(raw, ":"); idx >= 0 && idx+1 < len(raw) {
		reason := strings.TrimSpace(raw[idx+1:])
		if reason != "" {
			return locales.ToolsOCRFallbackReason(reason)
		}
	}
	return locales.ToolsOCRFallback()
}
