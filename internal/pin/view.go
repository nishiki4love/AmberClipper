/**
 * @file internal/pin/view.go
 * @description 桌面悬浮贴图窗口的 MyGo 原生 UI 视图实现。
 * 严格遵循 DESIGN.md 第 2、6 节无边框毛玻璃设计规范：零 1px 硬边框、微圆角与轻环境阴影、
 * 任意空白区拖动、8 向隐藏缩放热区、滚轮等比缩放、Option+滚轮调节透明度、悬停单行操作微条、
 * 左上角 28×28 鼠标穿透微型恢复控制点、按需隐形 OCR 划词层，以及代码/文本/色值桌面便利贴深化视图。
 */
package pin

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/syntax"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * PinViewInit 封装构造 PinViewState 时的初始值。
 */
type PinViewInit struct {
	PinID        string
	ContentType  domain.ContentType
	Title        string
	ContentText  string
	SourceApp    string
	Bitmap       ui.ImageSource
	Scale        float64
	Opacity      float64
	ClickThrough bool
	Theme        theme.Theme
}

/**
 * PinViewState 持有单个贴图窗口的全部响应式信号状态。
 * 视图仅在打开时构建一次，所有动态展示与样式均通过信号绑定自动更新。
 */
type PinViewState struct {
	PinID              string
	ContentType        *ui.Signal[domain.ContentType]
	Title              *ui.Signal[string]
	ContentText        *ui.Signal[string]
	SourceApp          *ui.Signal[string]
	Bitmap             *ui.Signal[ui.ImageSource]
	Scale              *ui.Signal[float64]
	Opacity            *ui.Signal[float64]
	ClickThrough       *ui.Signal[bool]
	Hovered            *ui.Signal[bool]
	ZoomHint           *ui.Signal[string]
	CopyHint           *ui.Signal[string]
	OCRSelectMode      *ui.Signal[bool]
	OCRLoading         *ui.Signal[bool]
	OCRBlocks          *ui.Signal[[]domain.OCRTextBlock]
	OCRSelectedIndices *ui.Signal[[]int]
	Theme              *ui.Signal[theme.Theme]
}

/**
 * NewPinViewState 根据初始参数创建贴图视图的响应式状态模型。
 * @param init 初始展示数据与主题配置。
 * @returns 可直接传入 PinView 的响应式状态对象。
 */
func NewPinViewState(init PinViewInit) *PinViewState {
	contentType := init.ContentType
	if !contentType.Valid() {
		contentType = domain.ContentTypeImage
	}
	scale := DefaultScale
	if init.Scale > 0 {
		scale = ClampScale(init.Scale)
	}
	opacity := DefaultOpacity
	if init.Opacity > 0 {
		opacity = ClampOpacity(init.Opacity)
	}
	t := init.Theme
	if t.ID == "" {
		t = theme.WarmJadeAmber
	}

	return &PinViewState{
		PinID:              init.PinID,
		ContentType:        ui.NewSignal(contentType),
		Title:              ui.NewSignal(init.Title),
		ContentText:        ui.NewSignal(init.ContentText),
		SourceApp:          ui.NewSignal(init.SourceApp),
		Bitmap:             ui.NewSignal(init.Bitmap),
		Scale:              ui.NewSignal(scale),
		Opacity:            ui.NewSignal(opacity),
		ClickThrough:       ui.NewSignal(init.ClickThrough),
		Hovered:            ui.NewSignal(false),
		ZoomHint:           ui.NewSignal(""),
		CopyHint:           ui.NewSignal(""),
		OCRSelectMode:      ui.NewSignal(false),
		OCRLoading:         ui.NewSignal(false),
		OCRBlocks:          ui.NewSignalFunc([]domain.OCRTextBlock(nil), ocrBlocksEqual),
		OCRSelectedIndices: ui.NewSignalFunc([]int(nil), slices.Equal),
		Theme:              ui.NewSignal(t),
	}
}

func ocrBlocksEqual(a, b []domain.OCRTextBlock) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

/**
 * PinViewActions 定义贴图视图向管理器或测试桩抛出的全部交互回调。
 */
type PinViewActions struct {
	/** OnEdit 点击悬浮微条「编辑」按钮时触发。 */
	OnEdit func()
	/** OnCopy 点击悬浮微条「复制」按钮时触发。 */
	OnCopy func()
	/** OnCopyText 复制局部划选文字、便利贴正文、单行代码或特定色值格式时触发。 */
	OnCopyText func(text string)
	/** OnClose 点击「关闭」、双击贴图或按下 Esc 时触发。 */
	OnClose func()
	/** OnToggleClickThrough 切换当前贴图窗口的鼠标穿透对照模式时触发。 */
	OnToggleClickThrough func()
	/** OnToggleOCR 切换图片贴图按需隐形 OCR 划词层时触发（点击「划词」或按 O 键）。 */
	OnToggleOCR func()
	/** OnWheelZoom 触发普通滚轮缩放，返回最新倍率与是否已处理。 */
	OnWheelZoom func(deltaY float32) (scale float64, ok bool)
	/** OnWheelOpacity 触发 Option+滚轮调节透明度，返回最新不透明度与是否已处理。 */
	OnWheelOpacity func(deltaY float32) (opacity float64, ok bool)
	/** OnResizeDrag 拖拽 8 个隐藏边角热区时按增量触发等比缩放。 */
	OnResizeDrag func(handle ResizeHandle, dx, dy float64)
	/** ZoomHintDuration 视图本地缩放与复制提示自动隐藏时长；小于等于 0 时默认 900ms。 */
	ZoomHintDuration time.Duration
}

/**
 * PinView 返回单个桌面悬浮贴图窗口的 MyGo 原生视图构造函数，可直接传给 ui.View 或 ui.NewTester。
 * @param state 贴图响应式状态模型。
 * @param actions 视图交互回调集合。
 * @returns 符合 MyGo 规范的单次构建视图函数。
 */
func PinView(state *PinViewState, actions PinViewActions) func() {
	return func() {
		RenderPinView(state, actions)
	}
}

/**
 * RenderPinView 在当前 MyGo 视图上下文中渲染极简无边框圆角贴图窗口。
 * 视图严格不绘制任何 1px 硬边框或重投影，仅以圆角裁剪、轻环境漫反射阴影与半透明毛玻璃微条建立层次。
 * @param state 贴图响应式状态模型。
 * @param actions 视图交互回调集合。
 */
func RenderPinView(state *PinViewState, actions PinViewActions) {
	c := ui.Current()
	hintDuration := actions.ZoomHintDuration
	if hintDuration <= 0 {
		hintDuration = DefaultZoomHintDuration
	}

	var cancelZoomHint func()
	var cancelCopyHint func()
	ui.OnCleanup(func() {
		if cancelZoomHint != nil {
			cancelZoomHint()
			cancelZoomHint = nil
		}
		if cancelCopyHint != nil {
			cancelCopyHint()
			cancelCopyHint = nil
		}
	})

	showTimedZoomHint := func(scale float64) {
		state.ZoomHint.Set(FormatScalePercent(scale))
		if cancelZoomHint != nil {
			cancelZoomHint()
		}
		cancelZoomHint = c.After(hintDuration, func() {
			state.ZoomHint.Set("")
		})
	}

	showTimedCopyHint := func(msg string) {
		state.CopyHint.Set(msg)
		if cancelCopyHint != nil {
			cancelCopyHint()
		}
		cancelCopyHint = c.After(hintDuration, func() {
			state.CopyHint.Set("")
		})
	}

	copyText := func(text, label string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		if actions.OnCopyText != nil {
			actions.OnCopyText(text)
		} else if actions.OnCopy != nil {
			actions.OnCopy()
		}
		if label == "" {
			label = locales.ToolsPinCopied()
		}
		showTimedCopyHint(label)
	}

	triggerClose := func() {
		if actions.OnClose != nil {
			actions.OnClose()
		}
	}

	triggerEscape := func() {
		if state.OCRSelectMode.Peek() {
			state.OCRSelectedIndices.Set(nil)
			state.OCRSelectMode.Set(false)
			return
		}
		triggerClose()
	}

	triggerToggleClickThrough := func() {
		if actions.OnToggleClickThrough != nil {
			actions.OnToggleClickThrough()
			return
		}
		state.ClickThrough.Set(!state.ClickThrough.Peek())
	}

	triggerToggleOCR := func() {
		if state.ContentType.Peek() != domain.ContentTypeImage || state.ClickThrough.Peek() {
			return
		}
		if actions.OnToggleOCR != nil {
			actions.OnToggleOCR()
			return
		}
		next := !state.OCRSelectMode.Peek()
		state.OCRSelectMode.Set(next)
		if !next {
			state.OCRSelectedIndices.Set(nil)
		}
	}

	triggerCopyShortcut := func() {
		if state.OCRSelectMode.Peek() {
			selectedText := JoinSelectedOCRText(state.OCRBlocks.Peek(), state.OCRSelectedIndices.Peek())
			if strings.TrimSpace(selectedText) != "" {
				copyText(selectedText, locales.ToolsPinCopiedSelection())
				return
			}
		}
		if state.ContentType.Peek() != domain.ContentTypeImage {
			copyText(state.ContentText.Peek(), locales.ToolsPinCopiedText())
			return
		}
		if actions.OnCopy != nil {
			actions.OnCopy()
			showTimedCopyHint(locales.ToolsPinCopiedImage())
		}
	}

	handleScroll := func(ev ui.ScrollEvent) bool {
		if ev.DY == 0 {
			return false
		}
		if ev.Mods&ui.Alt != 0 {
			if actions.OnWheelOpacity != nil {
				if nextOpacity, ok := actions.OnWheelOpacity(ev.DY); ok {
					state.Opacity.Set(ClampOpacity(nextOpacity))
				}
				return true
			}
			dir := wheelDirection(ev.DY)
			nextOpacity := ClampOpacity(math.Round((state.Opacity.Peek()+float64(dir)*OpacityWheelStep)*100) / 100)
			state.Opacity.Set(nextOpacity)
			return true
		}

		if actions.OnWheelZoom != nil {
			if nextScale, ok := actions.OnWheelZoom(ev.DY); ok {
				state.Scale.Set(ClampScale(nextScale))
				showTimedZoomHint(nextScale)
			}
			return true
		}
		dir := wheelDirection(ev.DY)
		nextScale := ClampScale(math.Round((state.Scale.Peek()+float64(dir)*ZoomWheelStep)*100) / 100)
		state.Scale.Set(nextScale)
		showTimedZoomHint(nextScale)
		return true
	}

	restoreHovered := ui.NewSignal(false)

	ui.Themed(func() *ui.Theme {
		return state.Theme.Get().ToUITheme()
	}).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Transparent),
		).
		Children(func() {
			// 窗口级快捷键：Esc 优先退出划词态再关闭，O 切换图片划词取字，P 切换鼠标穿透对照，⌘C 复制选中或全文。
			ui.Shortcut(0, ui.KeyEscape, triggerEscape)
			ui.Shortcut(0, ui.KeyO, triggerToggleOCR)
			ui.Shortcut(0, ui.KeyP, triggerToggleClickThrough)
			ui.Shortcut(ui.Super, ui.KeyC, triggerCopyShortcut)

			// 贴图主圆角容器：彻底无边框，承载悬停检测、滚轮缩放/调透明度、键盘动作与轻环境阴影。
			ui.Column().
				Label(locales.ToolsPinSurfaceLabel).
				OnHover(func(in bool) {
					state.Hovered.Set(in)
				}).
				OnScroll(handleScroll).
				OnKey(func(k ui.KeyEvent) bool {
					switch k.Key {
					case ui.KeyEscape:
						triggerEscape()
						return true
					case ui.KeyO:
						if k.Mods == 0 {
							triggerToggleOCR()
							return true
						}
					case ui.KeyP:
						if k.Mods == 0 {
							triggerToggleClickThrough()
							return true
						}
					}
					return false
				}).
				Style(
					s.Position(s.Relative),
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Radius(DefaultCornerRadius),
					s.Overflow(s.Clip),
					s.Background(func() s.Color {
						t := state.Theme.Get()
						if state.ContentType.Get() == domain.ContentTypeImage {
							return s.Transparent
						}
						return t.PanelGlass.WithAlpha(0.92).ToStyleColor()
					}),
					bindPinShadow(state),
				).
				Children(func() {
					// 内容承载区：支持原生窗口拖拽移动（DragWindow）与双击关闭（OnWindowDoubleClick）。
					ui.Column().
						Label(locales.ToolsPinContentLabel).
						DragWindow().
						OnWindowDoubleClick(triggerClose).
						Style(
							s.Width(s.Fill),
							s.Height(s.Fill),
							s.Align(s.Stretch),
							s.Justify(s.Center),
						).
						Children(func() {
							// 图片贴图分支。
							ui.Show(func() bool {
								return state.ContentType.Get() == domain.ContentTypeImage
							}, func() {
								ui.Image(state.Bitmap).
									Fit(ui.Contain).
									Style(
										s.Width(s.Fill),
										s.Height(s.Fill),
										s.Radius(DefaultCornerRadius),
									)
							})

							// 文本、代码、色值、链接与模板便利贴卡片分支。
							ui.Show(func() bool {
								return state.ContentType.Get() != domain.ContentTypeImage
							}, func() {
								renderStickyNoteCard(state, copyText)
							})
						})

					// 图片贴图按需隐形 OCR 划词交互层。
					ui.Show(func() bool {
						return state.ContentType.Get() == domain.ContentTypeImage &&
							state.OCRSelectMode.Get() &&
							!state.ClickThrough.Get()
					}, func() {
						renderOCROverlay(state, actions, showTimedCopyHint)
					})

					// 四边与四角共 8 个隐藏等比缩放热区（非穿透且非划词态下贴合外缘 8px，透明无边框）。
					ui.Show(func() bool {
						return !state.ClickThrough.Get() && !state.OCRSelectMode.Get()
					}, func() {
						renderResizeHotspots(actions.OnResizeDrag, triggerClose)
					})

					// 左上角短暂缩放百分比提示（空字符串或穿透态时隐藏）。
					ui.Show(func() bool {
						return !state.ClickThrough.Get() && strings.TrimSpace(state.ZoomHint.Get()) != ""
					}, func() {
						ui.Row().
							Label(locales.ToolsPinZoomLabel).
							Style(
								s.Position(s.Absolute),
								s.Top(10),
								s.Left(10),
								s.ZIndex(20),
								s.Padding(4, 9),
								s.Radius(9999),
								s.Background(func() s.Color {
									return state.Theme.Get().CapsuleGlass.WithAlpha(0.88).ToStyleColor()
								}),
							).
							Children(func() {
								ui.Text(state.ZoomHint).Style(
									s.FontSize(12),
									s.FontWeight(s.Semibold),
									s.TextColor(func() s.Color {
										return state.Theme.Get().TextPrimary.ToStyleColor()
									}),
								)
							})
					})

					// 复制反馈轻提示（顶部居中极简无边框胶囊）。
					ui.Show(func() bool {
						return strings.TrimSpace(state.CopyHint.Get()) != ""
					}, func() {
						ui.Row().
							Style(
								s.Position(s.Absolute),
								s.Top(10),
								s.Left(0),
								s.Right(0),
								s.ZIndex(45),
								s.Justify(s.Center),
								s.Align(s.Center),
							).
							Children(func() {
								ui.Row().
									Label(locales.ToolsPinNoticeLabel).
									Style(
										s.Padding(4, 10),
										s.Radius(9999),
										s.Background(func() s.Color {
											return state.Theme.Get().CapsuleGlass.WithAlpha(0.92).ToStyleColor()
										}),
									).
									Children(func() {
										ui.Text(state.CopyHint).Style(
											s.FontSize(11),
											s.FontWeight(s.Medium),
											s.TextColor(func() s.Color {
												return state.Theme.Get().AccentText.ToStyleColor()
											}),
										)
									})
							})
					})

					// 鼠标穿透对照模式：左上角 28×28 微型可点击恢复控制点 + 悬停解锁轻提示 + 右上角状态轻标签。
					ui.Show(state.ClickThrough, func() {
						ui.ButtonBase().
							Label(locales.ToolsPinRestoreLabel).
							OnHover(func(in bool) {
								restoreHovered.Set(in)
							}).
							OnClick(func() {
								restoreHovered.Set(false)
								triggerToggleClickThrough()
							}).
							Style(
								s.Position(s.Absolute),
								s.Top(0),
								s.Left(0),
								s.Width(ClickThroughRestoreHandleSize),
								s.Height(ClickThroughRestoreHandleSize),
								s.ZIndex(50),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								s.Background(s.Transparent),
							).
							Children(func() {
								ui.Row().
									Style(
										s.Width(18),
										s.Height(18),
										s.Radius(9999),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Background(func() s.Color {
											t := state.Theme.Get()
											if restoreHovered.Get() {
												return t.AccentSwatch.ToStyleColor()
											}
											return t.CapsuleGlass.WithAlpha(0.86).ToStyleColor()
										}),
									).
									Children(func() {
										ui.Column().
											Style(
												s.Width(6),
												s.Height(6),
												s.Radius(9999),
												s.Background(func() s.Color {
													t := state.Theme.Get()
													if restoreHovered.Get() {
														return t.AccentSwatchText.ToStyleColor()
													}
													return t.AccentText.ToStyleColor()
												}),
											)
									})
							})

						ui.Show(restoreHovered, func() {
							ui.Row().
								Label(locales.ToolsPinRestoreHint).
								Style(
									s.Position(s.Absolute),
									s.Top(4),
									s.Left(32),
									s.ZIndex(50),
									s.Padding(3, 8),
									s.Radius(9999),
									s.Background(func() s.Color {
										return state.Theme.Get().CapsuleGlass.WithAlpha(0.92).ToStyleColor()
									}),
								).
								Children(func() {
									ui.Text(locales.ToolsPinRestoreHint).Style(
										s.FontSize(11),
										s.FontWeight(s.Medium),
										s.TextColor(func() s.Color {
											return state.Theme.Get().TextPrimary.ToStyleColor()
										}),
									)
								})
						})

						ui.Row().
							Label(locales.ToolsPinClickThroughBadge).
							Style(
								s.Position(s.Absolute),
								s.Top(10),
								s.Right(10),
								s.ZIndex(20),
								s.Padding(4, 8),
								s.Radius(9999),
								s.Background(func() s.Color {
									return state.Theme.Get().CapsuleGlass.WithAlpha(0.82).ToStyleColor()
								}),
							).
							Children(func() {
								ui.Text(locales.ToolsPinClickThroughBadge).Style(
									s.FontSize(11),
									s.FontWeight(s.Medium),
									s.TextColor(func() s.Color {
										return state.Theme.Get().AccentText.ToStyleColor()
									}),
								)
							})
					})

					// 鼠标悬停时浮现的精简半透明单行操作微条（穿透态与划词态自动避让隐藏）。
					ui.Show(func() bool {
						return state.Hovered.Get() && !state.ClickThrough.Get() && !state.OCRSelectMode.Get()
					}, func() {
						renderPinToolbar(state, pinToolbarActions{
							toggleOCR:          triggerToggleOCR,
							toggleClickThrough: triggerToggleClickThrough,
							edit:               actions.OnEdit,
							copy:               actions.OnCopy,
							close:              triggerClose,
						})
					})
				})
		})
}

/**
 * renderStickyNoteCard 渲染文本、代码、色值、链接与模板便利贴的无边框毛玻璃内容。
 * 代码便利贴接入 internal/syntax 实现等宽语法高亮并支持逐行/全文复制；
 * 色值便利贴展示主色块、5 级明暗色阶以及 HEX/RGB/HSL/OKLCH 点击复制。
 */
func renderStickyNoteCard(state *PinViewState, copyText func(text, label string)) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(12, 14),
			s.Gap(8),
			s.Justify(s.SpaceBetween),
		).
		Children(func() {
			// 顶部元信息行：类型 · 来源（中点轻量分隔，无边框）。
			ui.Row().
				Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
				).
				Children(func() {
					ui.Text(func() string {
						ct := state.ContentType.Get().Label()
						src := strings.TrimSpace(state.SourceApp.Get())
						if src == "" {
							return ct
						}
						return ct + theme.MetaSeparator + src
					}).Style(
						s.FontSize(11),
						s.FontWeight(s.Medium),
						s.TextColor(func() s.Color {
							return state.Theme.Get().TextSecondary.ToStyleColor()
						}),
					)
				})

			// 色值专属便利贴分支：主色块 + 5 级明暗色阶 + HEX/RGB/HSL/OKLCH 点击复制。
			ui.Show(func() bool {
				return state.ContentType.Get() == domain.ContentTypeColor
			}, func() {
				renderColorStickyBody(state, copyText)
			})

			// 代码便利贴分支：等宽语法高亮（复用 internal/syntax）+ 逐行点击复制与全文复制。
			ui.Show(func() bool {
				return state.ContentType.Get() == domain.ContentTypeCode
			}, func() {
				renderCodeStickyBody(state, copyText)
			})

			// 文本、富文本、链接与模板通用便利贴分支：支持单行点击摘取与模板占位符高亮。
			ui.Show(func() bool {
				ct := state.ContentType.Get()
				return ct != domain.ContentTypeColor && ct != domain.ContentTypeCode
			}, func() {
				renderTextStickyBody(state, copyText)
			})
		})
}

/**
 * colorStickyFormatItem 描述色值便利贴底部的单个可点击复制格式项。
 */
type colorStickyFormatItem struct {
	Label string
	Value string
}

type colorAnalysisResult struct {
	Analysis clip.ColorAnalysis
	OK       bool
}

/**
 * renderColorStickyBody 渲染色值便利贴的主色块（含对比度）、5 级明暗色阶条以及四格式一键复制列表。
 */
func renderColorStickyBody(state *PinViewState, copyText func(text, label string)) {
	analysisMemo := ui.NewMemoFunc(func() colorAnalysisResult {
		an, err := clip.InspectColor(state.ContentText.Get())
		if err != nil {
			return colorAnalysisResult{}
		}
		return colorAnalysisResult{Analysis: an, OK: true}
	}, func(a, b colorAnalysisResult) bool {
		return a.OK == b.OK && a.Analysis.HEX == b.Analysis.HEX && a.Analysis.RGB == b.Analysis.RGB
	})

	scaleMemo := ui.NewMemoFunc(func() []clip.ColorScaleStop {
		res := analysisMemo.Get()
		if !res.OK {
			return nil
		}
		return res.Analysis.Scale
	}, slices.Equal)

	formatsMemo := ui.NewMemoFunc(func() []colorStickyFormatItem {
		res := analysisMemo.Get()
		if !res.OK {
			raw := strings.TrimSpace(state.ContentText.Get())
			if raw == "" {
				return nil
			}
			return []colorStickyFormatItem{{Label: "HEX", Value: raw}}
		}
		return []colorStickyFormatItem{
			{Label: "HEX", Value: res.Analysis.HEX},
			{Label: "RGB", Value: res.Analysis.RGB},
			{Label: "HSL", Value: res.Analysis.HSL},
			{Label: "OKLCH", Value: res.Analysis.OKLCH},
		}
	}, slices.Equal)

	ui.Column().
		Label(locales.ToolsPinColorLabel).
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Gap(6),
			s.Justify(s.SpaceBetween),
		).
		Children(func() {
			// 主色块：点击直接复制 HEX，展示色值与 WCAG 最佳对比度。
			ui.ButtonBase().
				Label(locales.ToolsPinSwatchLabel).
				OnClick(func() {
					res := analysisMemo.Peek()
					if res.OK {
						copyText(res.Analysis.HEX, locales.ToolsPinCopiedValue(res.Analysis.HEX))
					} else {
						copyText(state.ContentText.Peek(), locales.ToolsPinCopiedColor())
					}
				}).
				Style(
					s.Width(s.Fill),
					s.Height(52),
					s.Radius(10),
					s.Padding(6, 10),
					s.Cursor(s.CursorPointer),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Background(func() s.Color {
						if res := analysisMemo.Get(); res.OK {
							v := res.Analysis.Value
							return theme.NewRGBA(v.R, v.G, v.B, v.A).ToStyleColor()
						}
						if rgba, err := theme.ParseHex(state.ContentText.Get()); err == nil {
							return rgba.ToStyleColor()
						}
						return state.Theme.Get().AccentSwatch.ToStyleColor()
					}),
				).
				Children(func() {
					ui.Text(func() string {
						if res := analysisMemo.Get(); res.OK {
							return res.Analysis.HEX
						}
						return state.ContentText.Get()
					}).Style(
						s.Font(theme.NativeMonoFontStack),
						s.FontSize(13),
						s.FontWeight(s.Semibold),
						s.TextColor(func() s.Color {
							return colorSwatchReadableText(state, analysisMemo).ToStyleColor()
						}),
					)

					ui.Text(func() string {
						if res := analysisMemo.Get(); res.OK {
							return res.Analysis.Contrast.FormattedBestRatio + theme.MetaSeparator + res.Analysis.Contrast.BestLevel
						}
						return ""
					}).Style(
						s.Font(theme.NativeMonoFontStack),
						s.FontSize(10),
						s.FontWeight(s.Medium),
						s.TextColor(func() s.Color {
							return colorSwatchReadableText(state, analysisMemo).ToStyleColor()
						}),
					)
				})

			// 5 级明暗色阶条（100 / 300 / 500 / 700 / 900），每个阶梯点击直接复制其 HEX。
			ui.Row().
				Label(locales.ToolsPinScaleLabel).
				Style(
					s.Width(s.Fill),
					s.Height(16),
					s.Gap(3),
				).
				Children(func() {
					ui.For(scaleMemo, func(st clip.ColorScaleStop) string {
						return fmt.Sprintf("stop-%d", st.Step)
					}, func(st clip.ColorScaleStop) {
						stopHex := st.Hex
						stopColor := theme.NewRGBA(st.Color.R, st.Color.G, st.Color.B, st.Color.A).ToStyleColor()
						ui.ButtonBase().
							Label(func() string { return locales.ToolsPinShadeLabel(st.Step) }).
							OnClick(func() {
								copyText(stopHex, locales.ToolsPinCopiedValue(stopHex))
							}).
							Style(
								s.Grow(1),
								s.Height(16),
								s.Radius(5),
								s.Cursor(s.CursorPointer),
								s.Background(stopColor),
							)
					})
				})

			// HEX / RGB / HSL / OKLCH 四格式紧凑无边框点选复制网格。
			ui.Row().
				Label(locales.ToolsPinFormatsLabel).
				Style(
					s.Width(s.Fill),
					s.Gap(4),
					s.Justify(s.SpaceBetween),
				).
				Children(func() {
					ui.For(formatsMemo, func(it colorStickyFormatItem) string {
						return it.Label
					}, func(it colorStickyFormatItem) {
						label := it.Label
						val := it.Value
						ui.ButtonBase().
							Label(func() string { return locales.ToolsPinCopyFormatLabel(label) }).
							OnClick(func() {
								copyText(val, locales.ToolsPinCopiedValue(label))
							}).
							Style(
								s.Padding(3, 6),
								s.Radius(6),
								s.Cursor(s.CursorPointer),
								s.Background(func() s.Color {
									return state.Theme.Get().InsetBg.ToStyleColor()
								}),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(label).Style(
									s.Font(theme.NativeMonoFontStack),
									s.FontSize(10),
									s.FontWeight(s.Semibold),
									s.TextColor(func() s.Color {
										return state.Theme.Get().TextPrimary.ToStyleColor()
									}),
								)
							})
					})
				})
		})
}

func colorSwatchReadableText(state *PinViewState, analysisMemo *ui.Memo[colorAnalysisResult]) theme.RGBA {
	if res := analysisMemo.Get(); res.OK {
		v := res.Analysis.Value
		return pickReadableTextOn(theme.NewRGBA(v.R, v.G, v.B, v.A))
	}
	if rgba, err := theme.ParseHex(state.ContentText.Get()); err == nil {
		return pickReadableTextOn(rgba)
	}
	return state.Theme.Get().AccentSwatchText
}

type stickyLineItem struct {
	Index int
	Text  string
}

/**
 * renderCodeStickyBody 渲染代码桌面便利贴：复用 internal/syntax 等宽语法高亮，
 * 支持单行点击快速摘取复制，选中行以柔和底色微高亮提示。
 */
func renderCodeStickyBody(state *PinViewState, copyText func(text, label string)) {
	selectedLine := ui.NewSignal(-1)

	linesMemo := ui.NewMemoFunc(func() []stickyLineItem {
		norm := strings.ReplaceAll(state.ContentText.Get(), "\r\n", "\n")
		rawLines := strings.Split(norm, "\n")
		items := make([]stickyLineItem, 0, len(rawLines))
		for i, ln := range rawLines {
			items = append(items, stickyLineItem{Index: i, Text: ln})
		}
		return items
	}, slices.Equal)

	ui.Column().
		Label(locales.ToolsPinCodeLabel).
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(10),
			s.Padding(8, 10),
			s.Gap(4),
			s.Overflow(s.Clip),
			s.Background(func() s.Color {
				return state.Theme.Get().InsetBg.ToStyleColor()
			}),
		).
		Children(func() {
			ui.Show(func() bool {
				return strings.TrimSpace(state.Title.Get()) != ""
			}, func() {
				ui.Text(state.Title).Style(
					s.Font(theme.NativeMonoFontStack),
					s.FontSize(11),
					s.FontWeight(s.Semibold),
					s.TextColor(func() s.Color {
						return state.Theme.Get().TextPrimary.ToStyleColor()
					}),
				)
			})

			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.Overflow(s.Scroll),
					s.Gap(1),
				).
				Children(func() {
					ui.For(linesMemo, func(it stickyLineItem) string {
						return fmt.Sprintf("code-ln-%d", it.Index)
					}, func(it stickyLineItem) {
						idx := it.Index
						lineText := it.Text
						ui.ButtonBase().
							Label(func() string { return locales.ToolsPinCodeLineLabel(idx + 1) }).
							OnClick(func() {
								selectedLine.Set(idx)
								if strings.TrimSpace(lineText) != "" {
									copyText(lineText, locales.ToolsPinCopiedLineNumber(idx+1))
								}
							}).
							Style(
								s.Width(s.Fill),
								s.Padding(1, 4),
								s.Radius(4),
								s.Cursor(s.CursorText),
								s.Justify(s.Start),
								s.Background(func() s.Color {
									if selectedLine.Get() == idx {
										return state.Theme.Get().FocusedCardBg.WithAlpha(0.70).ToStyleColor()
									}
									return s.Transparent
								}),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.RichText(func() {
									ui.Spans(func() []ui.Span {
										return syntax.HighlightCodeSpans(lineText, state.Theme.Get(), 0, 0)
									})
								}).Style(
									s.Font(theme.NativeMonoFontStack),
									s.FontSize(11),
									s.LineHeight(1.42),
								)
							})
					})
				})
		})
}

/**
 * renderTextStickyBody 渲染文本、链接与动态模板便利贴，支持动态模板占位符高亮与按行/正文直接点选复制。
 */
func renderTextStickyBody(state *PinViewState, copyText func(text, label string)) {
	selectedLine := ui.NewSignal(-1)

	linesMemo := ui.NewMemoFunc(func() []stickyLineItem {
		norm := strings.ReplaceAll(state.ContentText.Get(), "\r\n", "\n")
		rawLines := strings.Split(norm, "\n")
		items := make([]stickyLineItem, 0, len(rawLines))
		for i, ln := range rawLines {
			items = append(items, stickyLineItem{Index: i, Text: ln})
		}
		return items
	}, slices.Equal)

	ui.Column().
		Label(locales.ToolsPinTextLabel).
		Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.Radius(10),
			s.Padding(10, 12),
			s.Gap(6),
			s.Overflow(s.Clip),
			s.Background(func() s.Color {
				return state.Theme.Get().InsetBg.ToStyleColor()
			}),
		).
		Children(func() {
			ui.Show(func() bool {
				return strings.TrimSpace(state.Title.Get()) != ""
			}, func() {
				ui.Text(state.Title).Style(
					s.FontSize(13),
					s.FontWeight(s.Semibold),
					s.TextColor(func() s.Color {
						return state.Theme.Get().TextPrimary.ToStyleColor()
					}),
				)
			})

			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.Overflow(s.Scroll),
					s.Gap(2),
				).
				Children(func() {
					ui.For(linesMemo, func(it stickyLineItem) string {
						return fmt.Sprintf("txt-ln-%d", it.Index)
					}, func(it stickyLineItem) {
						idx := it.Index
						lineText := it.Text
						ui.ButtonBase().
							Label(func() string { return locales.ToolsPinTextLineLabel(idx + 1) }).
							OnClick(func() {
								selectedLine.Set(idx)
								if strings.TrimSpace(lineText) != "" {
									copyText(lineText, locales.ToolsPinCopiedLine())
								}
							}).
							Style(
								s.Width(s.Fill),
								s.Padding(2, 4),
								s.Radius(4),
								s.Cursor(s.CursorText),
								s.Justify(s.Start),
								s.Background(func() s.Color {
									if selectedLine.Get() == idx {
										return state.Theme.Get().FocusedCardBg.WithAlpha(0.70).ToStyleColor()
									}
									return s.Transparent
								}),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Show(func() bool {
									return state.ContentType.Get() == domain.ContentTypeTemplate
								}, func() {
									ui.RichText(func() {
										ui.Spans(func() []ui.Span {
											return syntax.HighlightTemplateSpans(lineText, state.Theme.Get(), 0, 0)
										})
									}).Style(
										s.FontSize(12),
										s.LineHeight(1.45),
									)
								})
								ui.Show(func() bool {
									return state.ContentType.Get() != domain.ContentTypeTemplate
								}, func() {
									ui.Text(lineText).Style(
										s.FontSize(12),
										s.LineHeight(1.45),
										s.TextColor(func() s.Color {
											t := state.Theme.Get()
											if state.ContentType.Get() == domain.ContentTypeLink {
												return t.StatusInfo.ToStyleColor()
											}
											return t.TextSecondary.ToStyleColor()
										}),
									)
								})
							})
					})
				})
		})
}

/**
 * renderResizeHotspots 挂载贴图四边与四角共 8 个透明隐藏等比缩放热区。
 * 每个热区记录指针按下起点，拖动时以增量回调 onResizeDrag；若在边缘双击则同样触发 onClose。
 * @param onResizeDrag 等比缩放回调。
 * @param onClose 双击关闭回调。
 */
func renderResizeHotspots(onResizeDrag func(handle ResizeHandle, dx, dy float64), onClose func()) {
	const edge = DefaultResizeHitSize

	addHandle := func(handle ResizeHandle, posAttrs ...s.Attr) {
		dragging := false
		var lastX, lastY float32

		attrs := make([]s.Attr, 0, len(posAttrs)+4)
		attrs = append(attrs,
			s.Position(s.Absolute),
			s.ZIndex(10),
			s.Background(s.Transparent),
			s.Cursor(handle.Cursor()),
		)
		attrs = append(attrs, posAttrs...)

		ui.Column().
			Label(locales.ToolsPinResizeLabel).
			Style(attrs...).
			OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button != 0 {
						return
					}
					if ev.Clicks >= 2 {
						dragging = false
						if onClose != nil {
							onClose()
						}
						return
					}
					dragging = true
					lastX = ev.Window.X
					lastY = ev.Window.Y
				case ui.PointerMove:
					if !dragging {
						return
					}
					dx := float64(ev.Window.X - lastX)
					dy := float64(ev.Window.Y - lastY)
					if dx == 0 && dy == 0 {
						return
					}
					lastX = ev.Window.X
					lastY = ev.Window.Y
					if onResizeDrag != nil {
						onResizeDrag(handle, dx, dy)
					}
				case ui.PointerRelease, ui.PointerCancel:
					dragging = false
				}
			})
	}

	// 四边隐藏热区（避开四角交叉区）。
	addHandle(ResizeTop, s.Top(0), s.Left(edge), s.Right(edge), s.Height(edge))
	addHandle(ResizeBottom, s.Bottom(0), s.Left(edge), s.Right(edge), s.Height(edge))
	addHandle(ResizeLeft, s.Left(0), s.Top(edge), s.Bottom(edge), s.Width(edge))
	addHandle(ResizeRight, s.Right(0), s.Top(edge), s.Bottom(edge), s.Width(edge))

	// 四角隐藏热区（层级略高，确保角点优先命中）。
	addHandle(ResizeTopLeft, s.Top(0), s.Left(0), s.Width(edge), s.Height(edge), s.ZIndex(12))
	addHandle(ResizeTopRight, s.Top(0), s.Right(0), s.Width(edge), s.Height(edge), s.ZIndex(12))
	addHandle(ResizeBottomLeft, s.Bottom(0), s.Left(0), s.Width(edge), s.Height(edge), s.ZIndex(12))
	addHandle(ResizeBottomRight, s.Bottom(0), s.Right(0), s.Width(edge), s.Height(edge), s.ZIndex(12))
}

/**
 * bindPinShadow 生成符合 DESIGN.md 2.2 与 6.1 节的贴图轻环境微阴影，拒绝厚重纯黑轮廓。
 * @param state 贴图响应式状态模型。
 * @returns 动态阴影样式属性。
 */
func bindPinShadow(state *PinViewState) s.Attr {
	return s.Dynamic(func() s.Attr {
		t := state.Theme.Get()
		return s.Shadow(s.BoxShadow{
			X:     0,
			Y:     12,
			Blur:  32,
			Color: t.ShadowColor.ToStyleColor(),
		})
	})
}

/**
 * bindPinToolbarShadow 为悬浮操作微条提供极轻环境漫反射微影。
 * @param state 贴图响应式状态模型。
 * @returns 动态阴影样式属性。
 */
func bindPinToolbarShadow(state *PinViewState) s.Attr {
	return s.Dynamic(func() s.Attr {
		t := state.Theme.Get()
		return s.Shadow(s.BoxShadow{
			X:     0,
			Y:     6,
			Blur:  18,
			Color: t.ShadowColor.ToStyleColor(),
		})
	})
}

/**
 * pickReadableTextOn 根据 WCAG 2.1 对比度自动在深色墨字与浅色字之间选择高对比度前景色。
 * @param bg 目标色块底色。
 * @returns 满足高对比度可读性的前景色。
 */
func pickReadableTextOn(bg theme.RGBA) theme.RGBA {
	darkInk := theme.MustHex("#1F1D1A")
	lightInk := theme.MustHex("#F8FAFC")
	if theme.ContrastRatio(darkInk, bg) >= theme.ContrastRatio(lightInk, bg) {
		return darkInk
	}
	return lightInk
}
