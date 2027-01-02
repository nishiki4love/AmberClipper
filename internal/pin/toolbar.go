/**
 * @file internal/pin/toolbar.go
 * @description 贴图悬停时浮现的单行操作微条。贴图可以很小，按钮随窗口宽度依次退让：文字、图标、只留关闭，任何尺寸都不会被裁切。
 */
package pin

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/lineicon"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** pinToolbarRadius 为微条圆角，等于单行高度的一半，换行后仍是规整的圆角面板。 */
	pinToolbarRadius = 16
	/** pinToolbarPadX 与 pinToolbarPadY 为微条内边距。 */
	pinToolbarPadX, pinToolbarPadY = 10, 4
	/** pinToolbarGap 为按钮间距。 */
	pinToolbarGap = 2
	/** pinToolbarBottom 为微条距贴图底缘的距离，贴图过矮时让出。 */
	pinToolbarBottom = 10
	/** pinIconButtonSize 为图标按钮边长。 */
	pinIconButtonSize = 24
)

/** pinToolbarLevel 为微条的退让程度。 */
type pinToolbarLevel int

const (
	/** pinToolbarText 显示文字按钮。 */
	pinToolbarText pinToolbarLevel = iota
	/** pinToolbarIcons 改为图标按钮，可以换行。 */
	pinToolbarIcons
	/** pinToolbarCloseOnly 只保留关闭，其余动作仍可用键盘触发。 */
	pinToolbarCloseOnly
)

/** pinToolbarActions 为微条各按钮的动作，edit 与 copy 可为 nil。 */
type pinToolbarActions struct {
	toggleOCR, toggleClickThrough, edit, copy, close func()
}

/** pinToolbarItem 为微条中的一个按钮。 */
type pinToolbarItem struct {
	icon      *ui.SVG
	label     func() string
	onClick   func()
	imageOnly bool
	danger    bool
}

/** pinToolbarPlacer 测量文字按钮所需宽度，据此决定退让程度并居中摆放。 */
type pinToolbarPlacer struct {
	state *PinViewState
	bar   ui.Element
	level *ui.Signal[pinToolbarLevel]
	/** textWidth 为文字按钮的实测宽度，0 表示语言或内容类型已变，须以文字按钮重新测量。 */
	textWidth float32
}

/** ContentSize 返回零，容器本身铺满贴图，不由内容决定尺寸。 */
func (p *pinToolbarPlacer) ContentSize() (float32, float32) { return 0, 0 }

/** Place 摆放微条。退让程度变化后框架会在同一帧重新摆放，界面不会闪动。 */
func (p *pinToolbarPlacer) Place(w, h float32) {
	if p.textWidth == 0 && p.level.Peek() == pinToolbarText {
		p.textWidth, _ = p.bar.MeasureWithin(1e30, 1e30)
	}
	if p.textWidth == 0 {
		p.level.Set(pinToolbarText)
		return
	}
	level := pinToolbarCloseOnly
	count := 3
	if p.state.ContentType.Peek() == domain.ContentTypeImage {
		count = 5
	}
	switch {
	case p.textWidth <= w:
		level = pinToolbarText
	case iconToolbarHeight(count, w) <= h:
		level = pinToolbarIcons
	}
	if level != p.level.Peek() {
		p.level.Set(level)
		return
	}
	bw, bh := p.bar.MeasureWithin(w, 1e30)
	p.bar.Place((w-bw)/2, max(min(h-bh-pinToolbarBottom, h-bh), (h-bh)/2, 0), bw, bh)
}

/** iconToolbarHeight 返回图标微条在给定宽度内换行后的高度，连一个按钮都放不下时为无穷大。 */
func iconToolbarHeight(count int, w float32) float32 {
	perRow := int((w - 2*pinToolbarPadX + pinToolbarGap) / (pinIconButtonSize + pinToolbarGap))
	if perRow <= 0 {
		return math.MaxFloat32
	}
	rows := (count + perRow - 1) / perRow
	return float32(rows*(pinIconButtonSize+pinToolbarGap) - pinToolbarGap + 2*pinToolbarPadY)
}

/**
 * renderPinToolbar 渲染操作微条。
 * @param state 贴图响应式状态模型。
 * @param do 各按钮的动作。
 */
func renderPinToolbar(state *PinViewState, do pinToolbarActions) {
	call := func(fn func()) func() {
		return func() {
			if fn != nil {
				fn()
			}
		}
	}
	items := []pinToolbarItem{
		{icon: lineicon.OCR, label: locales.ToolsPinSelectText, onClick: do.toggleOCR, imageOnly: true},
		{icon: lineicon.Brush, label: locales.CommonEdit, onClick: call(do.edit), imageOnly: true},
		{icon: lineicon.Pointer, label: locales.ToolsPinClickThrough, onClick: do.toggleClickThrough},
		{icon: lineicon.Copy, label: locales.CommonCopy, onClick: call(do.copy)},
		{icon: lineicon.Close, label: locales.CommonClose, onClick: do.close, danger: true},
	}

	placer := &pinToolbarPlacer{state: state, level: ui.NewSignal(pinToolbarText)}
	layer := ui.Box().
		PassThrough(true).
		Style(s.Position(s.Absolute), s.Insets(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(30)).
		Placer(placer)
	// 文字宽度取决于语言与按钮数量。
	type textKey struct {
		sample  string
		content domain.ContentType
	}
	ui.Watch(func() textKey {
		return textKey{locales.ToolsPinClickThrough() + locales.CommonClose(), state.ContentType.Get()}
	}, func(_, _ textKey) {
		placer.textWidth = 0
		layer.Relayout()
	})
	layer.Children(func() {
		placer.bar = ui.Row().
			Label(locales.ToolsPinToolbarLabel).
			Style(
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Wrap(func() bool { return placer.level.Get() != pinToolbarText }),
				s.Gap(pinToolbarGap),
				s.Padding(pinToolbarPadY, pinToolbarPadX),
				s.Radius(pinToolbarRadius),
				s.Background(func() s.Color {
					return state.Theme.Get().CapsuleGlass.WithAlpha(0.90).ToStyleColor()
				}),
				bindPinToolbarShadow(state),
			).
			Children(func() {
				ui.DynamicOn(func() pinToolbarLevel { return placer.level.Get() }, func(level pinToolbarLevel) {
					for i, item := range items {
						if level == pinToolbarCloseOnly && !item.danger {
							continue
						}
						render := func() {
							pinToolbarButton(state, item, level != pinToolbarText)
							if level == pinToolbarText && i < len(items)-1 {
								pinToolbarDot(state)
							}
						}
						if item.imageOnly {
							ui.Show(func() bool { return state.ContentType.Get() == domain.ContentTypeImage }, render)
						} else {
							render()
						}
					}
				})
			})
	})
}

/**
 * pinToolbarButton 渲染微条中的单个无边框轻按钮。图标形态以悬停提示说明用途，辅助功能名称始终是完整文案。
 */
func pinToolbarButton(state *PinViewState, item pinToolbarItem, iconOnly bool) {
	color := func() s.Color {
		t := state.Theme.Get()
		if item.danger {
			return t.StatusDanger.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}
	btn := ui.ButtonBase().
		Label(item.label).
		OnClick(item.onClick).
		Style(
			s.Radius(8),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Shrink(0),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
		)
	if iconOnly {
		btn.Tooltip(item.label).
			Style(s.Width(pinIconButtonSize), s.Height(pinIconButtonSize)).
			Children(func() {
				ui.Icon(item.icon).Style(s.Width(15), s.Height(15), s.Shrink(0), s.TextColor(color))
			})
		return
	}
	btn.Style(s.Padding(4, 8)).Children(func() {
		ui.Text(item.label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true), s.TextColor(color))
	})
}

/** pinToolbarDot 渲染按钮之间的轻量中点分隔符，对齐 DESIGN.md 元信息分隔规范。 */
func pinToolbarDot(state *PinViewState) {
	ui.Text("·").Style(
		s.FontSize(11),
		s.TextColor(func() s.Color {
			return state.Theme.Get().TextSubtle.ToStyleColor()
		}),
	)
}
