/**
 * @file internal/pin/geometry.go
 * @description 桌面悬浮贴图窗口的几何约束、缩放/不透明度边界钳制与 8 向隐藏热区等比缩放算法。
 */
package pin

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** MinScale 表示贴图窗口允许的最小等比缩放倍率（20%）。 */
	MinScale = 0.20
	/** MaxScale 表示贴图窗口允许的最大等比缩放倍率（400%）。 */
	MaxScale = 4.00
	/** DefaultScale 表示贴图窗口创建时的默认缩放倍率（100%）。 */
	DefaultScale = 1.00
	/** ZoomWheelStep 表示普通滚轮单次步进缩放增量（10%）。 */
	ZoomWheelStep = 0.10

	/** MinOpacity 表示贴图窗口允许的最小不透明度（10%）。 */
	MinOpacity = 0.10
	/** MaxOpacity 表示贴图窗口允许的最大不透明度（100%）。 */
	MaxOpacity = 1.00
	/** DefaultOpacity 表示贴图窗口默认不透明度（100%）。 */
	DefaultOpacity = 1.00
	/** OpacityWheelStep 表示按住 Option 滚动时的单步不透明度调节量（5%）。 */
	OpacityWheelStep = 0.05

	/** DefaultCornerRadius 表示无边框贴图窗口的默认圆角半径（12px，对齐 DESIGN.md rounded-md）。 */
	DefaultCornerRadius = 12
	/** DefaultResizeHitSize 表示贴图四边与四角隐藏缩放热区的默认命中宽度（8 DIPs）。 */
	DefaultResizeHitSize = 8.0
	/** DefaultZoomHintDuration 表示左上角缩放百分比提示自动淡出隐藏的默认时长（900ms）。 */
	DefaultZoomHintDuration = 900 * time.Millisecond

	/** DefaultTextPinWidth 表示文本与代码便利贴默认宽度（DIPs）。 */
	DefaultTextPinWidth = 360.0
	/** DefaultTextPinHeight 表示文本与代码便利贴默认高度（DIPs）。 */
	DefaultTextPinHeight = 220.0
	/** DefaultColorPinWidth 表示色值便利贴默认宽度（DIPs）。 */
	DefaultColorPinWidth = 280.0
	/** DefaultColorPinHeight 表示色值便利贴默认高度（DIPs）。 */
	DefaultColorPinHeight = 180.0

	/** ClickThroughAutoOpacityThreshold 表示进入鼠标穿透对照模式时触发自动半透明降淡的不透明度阈值。 */
	ClickThroughAutoOpacityThreshold = 0.55
	/** ClickThroughDefaultOpacity 表示进入鼠标穿透对照模式后自动切换的半透明不透明度。 */
	ClickThroughDefaultOpacity = 0.45
	/** ClickThroughRestoreHandleSize 表示鼠标穿透态左上角可点击微型恢复控制点的边长（DIPs）。 */
	ClickThroughRestoreHandleSize = 28
)

/**
 * ClickThroughInputRegion 返回鼠标穿透对照模式下仅保留左上角 28×28 微型恢复控制点响应鼠标事件的输入区域。
 * 窗口其余全部像素区域完全穿透到底层应用，便于叠图核对。
 * @returns 仅包含左上角恢复热区的单元素矩形切片。
 */
func ClickThroughInputRegion() []mygo.Rectangle {
	return []mygo.Rectangle{
		{
			X:      0,
			Y:      0,
			Width:  ClickThroughRestoreHandleSize,
			Height: ClickThroughRestoreHandleSize,
		},
	}
}

/**
 * ResizeHandle 标识贴图窗口四边与四角共 8 个隐藏等比缩放热区。
 */
type ResizeHandle string

const (
	/** ResizeNone 表示未命中任何边缘或角落热区。 */
	ResizeNone ResizeHandle = ""
	/** ResizeTop 表示上边缩放热区。 */
	ResizeTop ResizeHandle = "top"
	/** ResizeBottom 表示下边缩放热区。 */
	ResizeBottom ResizeHandle = "bottom"
	/** ResizeLeft 表示左边缩放热区。 */
	ResizeLeft ResizeHandle = "left"
	/** ResizeRight 表示右边缩放热区。 */
	ResizeRight ResizeHandle = "right"
	/** ResizeTopLeft 表示左上角缩放热区。 */
	ResizeTopLeft ResizeHandle = "top_left"
	/** ResizeTopRight 表示右上角缩放热区。 */
	ResizeTopRight ResizeHandle = "top_right"
	/** ResizeBottomLeft 表示左下角缩放热区。 */
	ResizeBottomLeft ResizeHandle = "bottom_left"
	/** ResizeBottomRight 表示右下角缩放热区。 */
	ResizeBottomRight ResizeHandle = "bottom_right"
)

/**
 * AllResizeHandles 按固定顺序返回全部 8 个边角缩放热区枚举，供视图挂载与测试遍历。
 * @returns 8 个有效缩放热区的有序切片。
 */
func AllResizeHandles() []ResizeHandle {
	return []ResizeHandle{
		ResizeTopLeft,
		ResizeTopRight,
		ResizeBottomLeft,
		ResizeBottomRight,
		ResizeTop,
		ResizeBottom,
		ResizeLeft,
		ResizeRight,
	}
}

/**
 * Valid 判断缩放热区是否为受支持的 8 个边角方向之一。
 * @returns 合法热区返回 true，否则返回 false。
 */
func (h ResizeHandle) Valid() bool {
	switch h {
	case ResizeTop, ResizeBottom, ResizeLeft, ResizeRight,
		ResizeTopLeft, ResizeTopRight, ResizeBottomLeft, ResizeBottomRight:
		return true
	default:
		return false
	}
}

/**
 * Cursor 返回热区对应的鼠标缩放光标形态，用于在无边框窗口边缘提供清晰的手势反馈。
 * @returns 对应的 MyGo 样式光标枚举。
 */
func (h ResizeHandle) Cursor() s.CursorShape {
	switch h {
	case ResizeTop, ResizeBottom:
		return s.CursorResizeNS
	case ResizeLeft, ResizeRight:
		return s.CursorResizeEW
	case ResizeTopLeft, ResizeBottomRight:
		return s.CursorResizeNWSE
	case ResizeTopRight, ResizeBottomLeft:
		return s.CursorResizeNESW
	default:
		return s.CursorDefault
	}
}

/**
 * ClampScale 将缩放倍率严格钳制在 [MinScale, MaxScale]（20% 至 400%）区间内。
 * 对 NaN 或非正异常输入安全回退至下限，对正无穷大回退至上限。
 * @param scale 目标缩放倍率。
 * @returns 钳制后的合法缩放倍率。
 */
func ClampScale(scale float64) float64 {
	if math.IsNaN(scale) || scale <= MinScale {
		return MinScale
	}
	if math.IsInf(scale, 1) || scale >= MaxScale {
		return MaxScale
	}
	return scale
}

/**
 * ClampOpacity 将贴图窗口不透明度严格钳制在 [MinOpacity, MaxOpacity]（0.10 至 1.00）区间内。
 * 对 NaN 或非正异常输入安全回退至下限，对正无穷大回退至上限。
 * @param opacity 目标不透明度。
 * @returns 钳制后的合法不透明度。
 */
func ClampOpacity(opacity float64) float64 {
	if math.IsNaN(opacity) || opacity <= MinOpacity {
		return MinOpacity
	}
	if math.IsInf(opacity, 1) || opacity >= MaxOpacity {
		return MaxOpacity
	}
	return opacity
}

/**
 * FormatScalePercent 将缩放倍率格式化为简洁的整数百分比文案（如 1.25 格式化为 "125%"）。
 * @param scale 当前缩放倍率。
 * @returns 百分比提示文案。
 */
func FormatScalePercent(scale float64) string {
	clamped := ClampScale(scale)
	return fmt.Sprintf("%d%%", int(math.Round(clamped*100)))
}

/**
 * HitTestResizeHandle 根据贴图窗口当前宽高、指针局部坐标与热区宽度判定命中的缩放热区。
 * 四角优先于四边判定；当窗口尺寸极小时自动收敛有效热区厚度，保证中心区域仍可拖动窗口。
 * @param w 窗口宽度（DIPs）。
 * @param h 窗口高度（DIPs）。
 * @param x 指针相对窗口左上角的 X 坐标。
 * @param y 指针相对窗口左上角的 Y 坐标。
 * @param hitSize 期望热区宽度（DIPs），小于等于 0 时无命中。
 * @returns 命中的缩放热区枚举，未命中或越界时返回 ResizeNone。
 */
func HitTestResizeHandle(w, h, x, y, hitSize float64) ResizeHandle {
	if w <= 0 || h <= 0 || hitSize <= 0 {
		return ResizeNone
	}
	if math.IsNaN(x) || math.IsNaN(y) || x < 0 || y < 0 || x > w || y > h {
		return ResizeNone
	}

	// 收敛极小窗口下的有效热区厚度，避免四边热区完全覆盖中心拖拽区。
	eff := math.Min(hitSize, math.Min(w/3.0, h/3.0))
	if eff <= 0 {
		return ResizeNone
	}

	onLeft := x <= eff
	onRight := x >= w-eff
	onTop := y <= eff
	onBottom := y >= h-eff

	switch {
	case onTop && onLeft:
		return ResizeTopLeft
	case onTop && onRight:
		return ResizeTopRight
	case onBottom && onLeft:
		return ResizeBottomLeft
	case onBottom && onRight:
		return ResizeBottomRight
	case onTop:
		return ResizeTop
	case onBottom:
		return ResizeBottom
	case onLeft:
		return ResizeLeft
	case onRight:
		return ResizeRight
	default:
		return ResizeNone
	}
}

/**
 * ComputeProportionalResize 基于起始边界、原始基准宽高与拖拽位移，计算严格保持原始宽高比的缩放结果。
 * 缩放倍率始终受 [MinScale, MaxScale]（20% 至 400%）约束，并根据所拖拽热区固定对应对侧锚点，
 * 避免缩放时窗口发生意外漂移。
 * @param start 拖拽开始或当前帧的窗口矩形。
 * @param baseW 贴图原始 100% 基准宽度。
 * @param baseH 贴图原始 100% 基准高度。
 * @param handle 当前拖拽的 8 向缩放热区。
 * @param dx 水平方向拖拽位移（向右为正）。
 * @param dy 垂直方向拖拽位移（向下为正）。
 * @returns 计算得到的新窗口矩形以及实际生效的缩放倍率。
 */
func ComputeProportionalResize(start domain.Rect, baseW, baseH float64, handle ResizeHandle, dx, dy float64) (domain.Rect, float64) {
	if baseW <= 0 || baseH <= 0 {
		return start, DefaultScale
	}
	if !handle.Valid() {
		curScale := ClampScale(start.Width / baseW)
		return start, curScale
	}

	var targetScale float64
	switch handle {
	case ResizeRight:
		targetScale = (start.Width + dx) / baseW
	case ResizeLeft:
		targetScale = (start.Width - dx) / baseW
	case ResizeBottom:
		targetScale = (start.Height + dy) / baseH
	case ResizeTop:
		targetScale = (start.Height - dy) / baseH
	case ResizeBottomRight:
		targetScale = dominantCornerScale(start, baseW, baseH, dx, dy)
	case ResizeBottomLeft:
		targetScale = dominantCornerScale(start, baseW, baseH, -dx, dy)
	case ResizeTopRight:
		targetScale = dominantCornerScale(start, baseW, baseH, dx, -dy)
	case ResizeTopLeft:
		targetScale = dominantCornerScale(start, baseW, baseH, -dx, -dy)
	}

	scale := ClampScale(targetScale)
	newW := baseW * scale
	newH := baseH * scale

	out := domain.Rect{
		X:      start.X,
		Y:      start.Y,
		Width:  newW,
		Height: newH,
	}

	// 按热区对侧锚点定位新左上角，保持对边或对角静止不动。
	switch handle {
	case ResizeRight:
		out.X = start.X
		out.Y = start.Y + (start.Height-newH)/2.0
	case ResizeLeft:
		out.X = start.X + start.Width - newW
		out.Y = start.Y + (start.Height-newH)/2.0
	case ResizeBottom:
		out.X = start.X + (start.Width-newW)/2.0
		out.Y = start.Y
	case ResizeTop:
		out.X = start.X + (start.Width-newW)/2.0
		out.Y = start.Y + start.Height - newH
	case ResizeBottomRight:
		out.X = start.X
		out.Y = start.Y
	case ResizeBottomLeft:
		out.X = start.X + start.Width - newW
		out.Y = start.Y
	case ResizeTopRight:
		out.X = start.X
		out.Y = start.Y + start.Height - newH
	case ResizeTopLeft:
		out.X = start.X + start.Width - newW
		out.Y = start.Y + start.Height - newH
	}

	return out, scale
}

/**
 * dominantCornerScale 在四角拖拽时根据相对变化幅度更大的轴计算目标等比倍率，
 * 使沿任意方向拖拉角点都能获得符合直觉且严格等比的尺寸响应。
 * @param start 起始矩形。
 * @param baseW 基准宽。
 * @param baseH 基准高。
 * @param growW 沿宽度增大方向的有效位移。
 * @param growH 沿高度增大方向的有效位移。
 * @returns 目标缩放倍率。
 */
func dominantCornerScale(start domain.Rect, baseW, baseH, growW, growH float64) float64 {
	relX := math.Abs(growW) / baseW
	relY := math.Abs(growH) / baseH
	if relX >= relY {
		return (start.Width + growW) / baseW
	}
	return (start.Height + growH) / baseH
}

/**
 * wheelDirection 将滚轮纵轴增量归一为步进方向（+1 放大/增亮，-1 缩小/变淡，0 无变化）。
 * @param deltaY 滚轮垂直位移。
 * @returns 方向步进值。
 */
func wheelDirection(deltaY float32) int {
	if deltaY > 0 {
		return 1
	}
	if deltaY < 0 {
		return -1
	}
	return 0
}
