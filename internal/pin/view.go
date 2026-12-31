/**
 * @file internal/pin/view.go
 * @description 桌面悬浮贴图窗口的 MyGo 原生 UI 视图实现。
 * 严格遵循 DESIGN.md 第 2、6 节无边框毛玻璃设计规范：零 1px 硬边框、微圆角与轻环境阴影、
 * 任意空白区拖动、8 向隐藏缩放热区、滚轮等比缩放、Option+滚轮调节透明度、悬停单行操作微条、
 * 左上角缩放百分比短暂提示，以及双击与 Esc 快捷关闭。
 */
package pin

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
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
	PinID        string
	ContentType  *ui.Signal[domain.ContentType]
	Title        *ui.Signal[string]
	ContentText  *ui.Signal[string]
	SourceApp    *ui.Signal[string]
	Bitmap       *ui.Signal[ui.ImageSource]
	Scale        *ui.Signal[float64]
	Opacity      *ui.Signal[float64]
	ClickThrough *ui.Signal[bool]
	Hovered      *ui.Signal[bool]
	ZoomHint     *ui.Signal[string]
	Theme        *ui.Signal[theme.Theme]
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
		PinID:        init.PinID,
		ContentType:  ui.NewSignal(contentType),
		Title:        ui.NewSignal(init.Title),
		ContentText:  ui.NewSignal(init.ContentText),
		SourceApp:    ui.NewSignal(init.SourceApp),
		Bitmap:       ui.NewSignal(init.Bitmap),
		Scale:        ui.NewSignal(scale),
		Opacity:      ui.NewSignal(opacity),
		ClickThrough: ui.NewSignal(init.ClickThrough),
		Hovered:      ui.NewSignal(false),
		ZoomHint:     ui.NewSignal(""),
		Theme:        ui.NewSignal(t),
	}
}

/**
 * PinViewActions 定义贴图视图向管理器或测试桩抛出的全部交互回调。
 */
type PinViewActions struct {
	/** OnEdit 点击悬浮微条「编辑」按钮时触发。 */
	OnEdit func()
	/** OnCopy 点击悬浮微条「复制」按钮时触发。 */
	OnCopy func()
	/** OnClose 点击「关闭」、双击贴图或按下 Esc 时触发。 */
	OnClose func()
	/** OnWheelZoom 触发普通滚轮缩放，返回最新倍率与是否已处理。 */
	OnWheelZoom func(deltaY float32) (scale float64, ok bool)
	/** OnWheelOpacity 触发 Option+滚轮调节透明度，返回最新不透明度与是否已处理。 */
	OnWheelOpacity func(deltaY float32) (opacity float64, ok bool)
	/** OnResizeDrag 拖拽 8 个隐藏边角热区时按增量触发等比缩放。 */
	OnResizeDrag func(handle ResizeHandle, dx, dy float64)
	/** ZoomHintDuration 视图本地缩放提示自动隐藏时长；小于等于 0 时默认 900ms。 */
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
	ui.OnCleanup(func() {
		if cancelZoomHint != nil {
			cancelZoomHint()
			cancelZoomHint = nil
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

	triggerClose := func() {
		if actions.OnClose != nil {
			actions.OnClose()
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

	ui.Themed(func() *ui.Theme {
		return state.Theme.Get().ToUITheme()
	}).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Transparent),
		).
		Children(func() {
			// 窗口级 Esc 快捷键关闭贴图。
			ui.Shortcut(0, ui.KeyEscape, triggerClose)

			// 贴图主圆角容器：彻底无边框，承载悬停检测、滚轮缩放/调透明度、Esc 按键与轻环境阴影。
			ui.Column().
				Label("pin-surface").
				OnHover(func(in bool) {
					state.Hovered.Set(in)
				}).
				OnScroll(handleScroll).
				OnKey(func(k ui.KeyEvent) bool {
					if k.Key == ui.KeyEscape {
						triggerClose()
						return true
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
						Label("pin-content").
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

							// 文本、代码、色值等便利贴卡片分支。
							ui.Show(func() bool {
								return state.ContentType.Get() != domain.ContentTypeImage
							}, func() {
								renderStickyNoteCard(state)
							})
						})

					// 四边与四角共 8 个隐藏等比缩放热区（贴合外缘 8px，透明无边框）。
					renderResizeHotspots(actions.OnResizeDrag, triggerClose)

					// 左上角短暂缩放百分比提示（空字符串时自动隐藏）。
					ui.Show(func() bool {
						return strings.TrimSpace(state.ZoomHint.Get()) != ""
					}, func() {
						ui.Row().
							Label("pin-zoom-hint").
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

					// 鼠标穿透模式轻提示（仅在穿透激活时展示于右上角，无边框）。
					ui.Show(state.ClickThrough, func() {
						ui.Row().
							Label("pin-click-through-badge").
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
								ui.Text("穿透对照").Style(
									s.FontSize(11),
									s.FontWeight(s.Medium),
									s.TextColor(func() s.Color {
										return state.Theme.Get().AccentText.ToStyleColor()
									}),
								)
							})
					})

					// 鼠标悬停时浮现的精简半透明单行操作微条：编辑 · 复制 · 关闭。
					ui.Show(state.Hovered, func() {
						ui.Row().
							Style(
								s.Position(s.Absolute),
								s.Bottom(10),
								s.Left(0),
								s.Right(0),
								s.ZIndex(30),
								s.Justify(s.Center),
								s.Align(s.Center),
							).
							Children(func() {
								ui.Row().
									Label("pin-toolbar").
									Style(
										s.Align(s.Center),
										s.Gap(2),
										s.Padding(4, 10),
										s.Radius(9999),
										s.Background(func() s.Color {
											return state.Theme.Get().CapsuleGlass.WithAlpha(0.90).ToStyleColor()
										}),
										bindPinToolbarShadow(state),
									).
									Children(func() {
										pinToolbarButton(state, "编辑", false, func() {
											if actions.OnEdit != nil {
												actions.OnEdit()
											}
										})
										pinToolbarDot(state)
										pinToolbarButton(state, "复制", false, func() {
											if actions.OnCopy != nil {
												actions.OnCopy()
											}
										})
										pinToolbarDot(state)
										pinToolbarButton(state, "关闭", true, triggerClose)
									})
							})
					})
				})
		})
}

/**
 * renderStickyNoteCard 渲染文本、代码、色值、链接等非图片贴图的无边框毛玻璃便利贴内容。
 * 所有颜色与对比度严格来源于当前主题 Token，色值条目自动计算色块上的高对比度文字色。
 * @param state 贴图响应式状态模型。
 */
func renderStickyNoteCard(state *PinViewState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(14),
			s.Gap(10),
			s.Justify(s.SpaceBetween),
		).
		Children(func() {
			// 顶部元信息行：类型 · 来源（中点轻量分隔，无边框胶囊）。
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

			// 色值专属大色块预览分支。
			ui.Show(func() bool {
				return state.ContentType.Get() == domain.ContentTypeColor
			}, func() {
				ui.Column().
					Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.Radius(10),
						s.Padding(12),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Background(func() s.Color {
							if rgba, err := theme.ParseHex(state.ContentText.Get()); err == nil {
								return rgba.ToStyleColor()
							}
							return state.Theme.Get().AccentSwatch.ToStyleColor()
						}),
					).
					Children(func() {
						ui.Text(state.ContentText).Style(
							s.FontSize(14),
							s.FontWeight(s.Semibold),
							s.TextColor(func() s.Color {
								swatch, err := theme.ParseHex(state.ContentText.Get())
								if err != nil {
									return state.Theme.Get().AccentSwatchText.ToStyleColor()
								}
								return pickReadableTextOn(swatch).ToStyleColor()
							}),
						)
					})
			})

			// 文本、代码、链接与模板通用微沉降无边框内容块。
			ui.Show(func() bool {
				return state.ContentType.Get() != domain.ContentTypeColor
			}, func() {
				ui.Column().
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

						ui.Text(state.ContentText).Style(
							s.FontSize(12),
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
			Label("pin-resize-" + string(handle)).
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
 * pinToolbarButton 渲染贴图悬浮微条中的单个无边框轻按钮。
 * @param state 贴图响应式状态模型。
 * @param label 按钮展示文案及无障碍标签。
 * @param danger 是否采用警示强调色（用于「关闭」按钮）。
 * @param onClick 点击回调。
 */
func pinToolbarButton(state *PinViewState, label string, danger bool, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(4, 8),
			s.Radius(8),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
		).
		Children(func() {
			ui.Text(label).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if danger {
						return t.StatusDanger.ToStyleColor()
					}
					return t.TextPrimary.ToStyleColor()
				}),
			)
		})
}

/**
 * pinToolbarDot 渲染操作微条按钮之间的轻量中点分隔符（"·"），对齐 DESIGN.md 元信息分隔规范。
 * @param state 贴图响应式状态模型。
 */
func pinToolbarDot(state *PinViewState) {
	ui.Text("·").Style(
		s.FontSize(11),
		s.TextColor(func() s.Color {
			return state.Theme.Get().TextSubtle.ToStyleColor()
		}),
	)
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
