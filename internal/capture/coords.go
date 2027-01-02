/**
 * Package capture 提供 AmberClipper 里程碑 2 与里程碑 3 的核心屏幕捕获、多屏坐标换算、
 * 实时放大镜取色、9 工具矢量标注画布、离线高保真合成渲染及统一入史领域服务。
 */
package capture

import (
	"image"
	"math"
	"slices"
	"sort"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

const (
	/** MinSelectionSize 为选区与矢量对象微调允许保留的最小宽高（逻辑点）。 */
	MinSelectionSize = 1.0
	/** coordEpsilon 用于多屏浮点边界比较，避免缩放除法引入微小数位误差。 */
	coordEpsilon = 1e-6
)

/**
 * SelectionHandle 标识选区或矢量对象的八向缩放控制点及整体平移操作。
 */
type SelectionHandle string

const (
	/** HandleNone 表示未命中任何控制点。 */
	HandleNone SelectionHandle = ""
	/** HandleTopLeft 表示左上角控制点。 */
	HandleTopLeft SelectionHandle = "nw"
	/** HandleTop 表示上边缘中点控制点。 */
	HandleTop SelectionHandle = "n"
	/** HandleTopRight 表示右上角控制点。 */
	HandleTopRight SelectionHandle = "ne"
	/** HandleRight 表示右边缘中点控制点。 */
	HandleRight SelectionHandle = "e"
	/** HandleBottomRight 表示右下角控制点。 */
	HandleBottomRight SelectionHandle = "se"
	/** HandleBottom 表示下边缘中点控制点。 */
	HandleBottom SelectionHandle = "s"
	/** HandleBottomLeft 表示左下角控制点。 */
	HandleBottomLeft SelectionHandle = "sw"
	/** HandleLeft 表示左边缘中点控制点。 */
	HandleLeft SelectionHandle = "w"
	/** HandleMove 表示整体平移选区。 */
	HandleMove SelectionHandle = "move"
)

/**
 * ScreenRectToDomainRect 将原生屏幕捕获模块的逻辑矩形转换为领域共享矩形。
 * @param r 原生模块逻辑矩形。
 * @returns 对应的 domain.Rect。
 */
func ScreenRectToDomainRect(r maccapture.ScreenRect) domain.Rect {
	return domain.Rect{
		X:      r.X,
		Y:      r.Y,
		Width:  r.Width,
		Height: r.Height,
	}
}

/**
 * DomainRectToScreenRect 将领域共享矩形转换为原生屏幕捕获模块的逻辑矩形。
 * @param r 领域逻辑矩形。
 * @returns 对应的 maccapture.ScreenRect。
 */
func DomainRectToScreenRect(r domain.Rect) maccapture.ScreenRect {
	return maccapture.ScreenRect{
		X:      r.X,
		Y:      r.Y,
		Width:  r.Width,
		Height: r.Height,
	}
}

/**
 * NormalizeRect 规整矩形坐标，当拖拽产生负宽或负高时自动翻转原点，确保宽高非负。
 * @param r 待规整的矩形。
 * @returns 宽高均大于等于 0 的标准矩形。
 */
func NormalizeRect(r domain.Rect) domain.Rect {
	if r.Width < 0 {
		r.X += r.Width
		r.Width = -r.Width
	}
	if r.Height < 0 {
		r.Y += r.Height
		r.Height = -r.Height
	}
	return r
}

/**
 * ClampRectToBounds 将目标矩形裁剪至边界矩形范围内；若两者无交集则返回零宽高矩形。
 * @param r 待裁剪矩形。
 * @param bounds 允许的最大逻辑边界。
 * @returns 裁剪后的逻辑矩形。
 */
func ClampRectToBounds(r, bounds domain.Rect) domain.Rect {
	r = NormalizeRect(r)
	bounds = NormalizeRect(bounds)

	left := math.Max(r.X, bounds.X)
	top := math.Max(r.Y, bounds.Y)
	right := math.Min(r.X+r.Width, bounds.X+bounds.Width)
	bottom := math.Min(r.Y+r.Height, bounds.Y+bounds.Height)

	if right <= left || bottom <= top {
		return domain.Rect{X: left, Y: top, Width: 0, Height: 0}
	}
	return domain.Rect{
		X:      left,
		Y:      top,
		Width:  right - left,
		Height: bottom - top,
	}
}

/**
 * RectWithinBounds 判断目标矩形是否拥有有效正尺寸且完全位于指定逻辑边界内。
 * @param r 待检测矩形。
 * @param bounds 显示器逻辑边界。
 * @returns 尺寸合法且无越界时返回 true。
 */
func RectWithinBounds(r, bounds domain.Rect) bool {
	if !isFiniteFloat(r.X) || !isFiniteFloat(r.Y) || !isFiniteFloat(r.Width) || !isFiniteFloat(r.Height) {
		return false
	}
	if !isFiniteFloat(bounds.X) || !isFiniteFloat(bounds.Y) || !isFiniteFloat(bounds.Width) || !isFiniteFloat(bounds.Height) {
		return false
	}
	if r.Width <= 0 || r.Height <= 0 || bounds.Width <= 0 || bounds.Height <= 0 {
		return false
	}
	return r.X >= bounds.X-coordEpsilon &&
		r.Y >= bounds.Y-coordEpsilon &&
		r.X+r.Width <= bounds.X+bounds.Width+coordEpsilon &&
		r.Y+r.Height <= bounds.Y+bounds.Height+coordEpsilon
}

/**
 * DisplayScale 计算目标显示器水平与垂直方向的物理像素/逻辑点缩放比例。
 * 优先根据 PixelWidth/LogicalBounds.Width 精确推导，兼容 Retina 2x、1x、分数缩放及竖屏旋转。
 * @param display 显示器元数据。
 * @returns scaleX 与 scaleY 缩放因子（恒为正数）。
 */
func DisplayScale(display maccapture.DisplayInfo) (scaleX, scaleY float64) {
	fallback := display.ScaleFactor
	if !isFiniteFloat(fallback) || fallback <= 0 {
		fallback = 1.0
	}
	scaleX = fallback
	scaleY = fallback
	if display.PixelWidth > 0 && display.LogicalBounds.Width > 0 {
		scaleX = float64(display.PixelWidth) / display.LogicalBounds.Width
	}
	if display.PixelHeight > 0 && display.LogicalBounds.Height > 0 {
		scaleY = float64(display.PixelHeight) / display.LogicalBounds.Height
	}
	return scaleX, scaleY
}

/**
 * effectivePixelDimensions 返回显示器物理像素宽高；当 PixelWidth/Height 缺失时按逻辑边界与缩放倍率推导。
 * @param display 显示器元数据。
 * @returns 物理像素宽度与高度。
 */
func effectivePixelDimensions(display maccapture.DisplayInfo) (int, int) {
	scaleX, scaleY := DisplayScale(display)
	pw := display.PixelWidth
	if pw <= 0 && display.LogicalBounds.Width > 0 {
		pw = int(math.Round(display.LogicalBounds.Width * scaleX))
	}
	ph := display.PixelHeight
	if ph <= 0 && display.LogicalBounds.Height > 0 {
		ph = int(math.Round(display.LogicalBounds.Height * scaleY))
	}
	return max(0, pw), max(0, ph)
}

/**
 * LogicalPointToPixel 将全局逻辑坐标点换算为目标显示器冻结帧内的物理像素坐标，并安全钳制在像素边界内。
 * 支持主屏、负坐标副屏、Retina 2x 与 1x 混接及横竖屏拓扑。
 * @param display 目标显示器元数据。
 * @param logicalX 全局逻辑水平坐标（pt）。
 * @param logicalY 全局逻辑垂直坐标（pt）。
 * @returns 显示器局部物理像素坐标点。
 */
func LogicalPointToPixel(display maccapture.DisplayInfo, logicalX, logicalY float64) image.Point {
	scaleX, scaleY := DisplayScale(display)
	pw, ph := effectivePixelDimensions(display)

	relX := logicalX - display.LogicalBounds.X
	relY := logicalY - display.LogicalBounds.Y

	px := int(math.Floor(relX * scaleX))
	py := int(math.Floor(relY * scaleY))

	if pw > 0 {
		px = clampInt(px, 0, pw-1)
	} else {
		px = 0
	}
	if ph > 0 {
		py = clampInt(py, 0, ph-1)
	} else {
		py = 0
	}
	return image.Pt(px, py)
}

/**
 * PixelPointToLogical 将显示器局部物理像素坐标反向换算为全局逻辑坐标点。
 * @param display 目标显示器元数据。
 * @param px 物理像素 X 坐标。
 * @param py 物理像素 Y 坐标。
 * @returns 对应的全局逻辑坐标 (logicalX, logicalY)。
 */
func PixelPointToLogical(display maccapture.DisplayInfo, px, py int) (float64, float64) {
	scaleX, scaleY := DisplayScale(display)
	return display.LogicalBounds.X + float64(px)/scaleX,
		display.LogicalBounds.Y + float64(py)/scaleY
}

/**
 * LogicalRectToPixelCrop 将全局逻辑坐标选区换算为目标显示器冻结帧上的物理像素裁切矩形。
 * 输出始终钳制在 [0, PixelWidth] x [0, PixelHeight] 区间内，避免越界拷贝。
 * @param display 目标显示器元数据。
 * @param sel 全局逻辑坐标系下的选区矩形。
 * @returns 物理像素坐标系下的裁切矩形。
 */
func LogicalRectToPixelCrop(display maccapture.DisplayInfo, sel domain.Rect) image.Rectangle {
	sel = NormalizeRect(sel)
	scaleX, scaleY := DisplayScale(display)
	pw, ph := effectivePixelDimensions(display)
	if pw <= 0 || ph <= 0 || sel.Width <= 0 || sel.Height <= 0 {
		return image.Rectangle{}
	}

	relX0 := sel.X - display.LogicalBounds.X
	relY0 := sel.Y - display.LogicalBounds.Y
	relX1 := (sel.X + sel.Width) - display.LogicalBounds.X
	relY1 := (sel.Y + sel.Height) - display.LogicalBounds.Y

	x0 := clampInt(int(math.Round(relX0*scaleX)), 0, pw)
	y0 := clampInt(int(math.Round(relY0*scaleY)), 0, ph)
	x1 := clampInt(int(math.Round(relX1*scaleX)), 0, pw)
	y1 := clampInt(int(math.Round(relY1*scaleY)), 0, ph)

	if x1 < x0 {
		x1 = x0
	}
	if y1 < y0 {
		y1 = y0
	}
	return image.Rect(x0, y0, x1, y1)
}

/**
 * PixelCropToLogicalRect 将显示器局部物理像素裁切矩形反向换算为全局逻辑坐标选区。
 * @param display 目标显示器元数据。
 * @param crop 物理像素裁切矩形。
 * @returns 全局逻辑坐标矩形。
 */
func PixelCropToLogicalRect(display maccapture.DisplayInfo, crop image.Rectangle) domain.Rect {
	crop = crop.Canon()
	scaleX, scaleY := DisplayScale(display)
	return domain.Rect{
		X:      display.LogicalBounds.X + float64(crop.Min.X)/scaleX,
		Y:      display.LogicalBounds.Y + float64(crop.Min.Y)/scaleY,
		Width:  float64(crop.Dx()) / scaleX,
		Height: float64(crop.Dy()) / scaleY,
	}
}

/**
 * HitTestWindow 按 ZOrder 升序（0 为最顶层）执行可见窗口悬停命中检测，
 * 并将命中窗口的逻辑边界裁剪至目标显示器可见范围内，防止跨屏窗口选区溢出当前屏幕。
 * @param windows 可见窗口列表。
 * @param displayBounds 当前显示器的全局逻辑边界。
 * @param x 光标全局逻辑水平坐标。
 * @param y 光标全局逻辑垂直坐标。
 * @returns 命中且已裁剪边界的窗口信息，以及是否命中的布尔值。
 */
func HitTestWindow(windows []maccapture.WindowInfo, displayBounds maccapture.ScreenRect, x, y float64) (maccapture.WindowInfo, bool) {
	if len(windows) == 0 || displayBounds.Width <= 0 || displayBounds.Height <= 0 {
		return maccapture.WindowInfo{}, false
	}

	dispRect := NormalizeRect(ScreenRectToDomainRect(displayBounds))
	sorted := slices.Clone(windows)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].ZOrder < sorted[j].ZOrder
	})

	atRightEdge := math.Abs(x-(dispRect.X+dispRect.Width)) <= coordEpsilon
	atBottomEdge := math.Abs(y-(dispRect.Y+dispRect.Height)) <= coordEpsilon

	for _, win := range sorted {
		clipped := ClampRectToBounds(ScreenRectToDomainRect(win.Bounds), dispRect)
		if clipped.Width <= 0 || clipped.Height <= 0 {
			continue
		}
		inX := x >= clipped.X && (x < clipped.X+clipped.Width || (atRightEdge && x <= clipped.X+clipped.Width+coordEpsilon))
		inY := y >= clipped.Y && (y < clipped.Y+clipped.Height || (atBottomEdge && y <= clipped.Y+clipped.Height+coordEpsilon))
		if inX && inY {
			win.Bounds = DomainRectToScreenRect(clipped)
			return win, true
		}
	}
	return maccapture.WindowInfo{}, false
}

/**
 * ResizeSelection 根据 8 向控制点与逻辑偏移量微调选区，保证最小尺寸并严格钳制在屏幕边界内。
 * @param sel 当前选区矩形。
 * @param bounds 显示器逻辑边界。
 * @param handle 正在拖拽的 8 向控制点（支持 HandleMove 整体平移）。
 * @param dx 水平逻辑偏移量（pt）。
 * @param dy 垂直逻辑偏移量（pt）。
 * @returns 微调并钳制后的新选区矩形。
 */
func ResizeSelection(sel, bounds domain.Rect, handle SelectionHandle, dx, dy float64) domain.Rect {
	bounds = NormalizeRect(bounds)
	sel = NormalizeRect(sel)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return sel
	}

	if handle == HandleMove {
		return NudgeSelection(sel, bounds, dx, dy)
	}

	minW := math.Min(MinSelectionSize, bounds.Width)
	minH := math.Min(MinSelectionSize, bounds.Height)

	// 先将原选区规范到边界内，避免起点越界。
	left := clampFloat(sel.X, bounds.X, bounds.X+bounds.Width-minW)
	top := clampFloat(sel.Y, bounds.Y, bounds.Y+bounds.Height-minH)
	right := clampFloat(sel.X+sel.Width, left+minW, bounds.X+bounds.Width)
	bottom := clampFloat(sel.Y+sel.Height, top+minH, bounds.Y+bounds.Height)

	switch handle {
	case HandleTopLeft:
		left = clampFloat(left+dx, bounds.X, right-minW)
		top = clampFloat(top+dy, bounds.Y, bottom-minH)
	case HandleTop:
		top = clampFloat(top+dy, bounds.Y, bottom-minH)
	case HandleTopRight:
		right = clampFloat(right+dx, left+minW, bounds.X+bounds.Width)
		top = clampFloat(top+dy, bounds.Y, bottom-minH)
	case HandleRight:
		right = clampFloat(right+dx, left+minW, bounds.X+bounds.Width)
	case HandleBottomRight:
		right = clampFloat(right+dx, left+minW, bounds.X+bounds.Width)
		bottom = clampFloat(bottom+dy, top+minH, bounds.Y+bounds.Height)
	case HandleBottom:
		bottom = clampFloat(bottom+dy, top+minH, bounds.Y+bounds.Height)
	case HandleBottomLeft:
		left = clampFloat(left+dx, bounds.X, right-minW)
		bottom = clampFloat(bottom+dy, top+minH, bounds.Y+bounds.Height)
	case HandleLeft:
		left = clampFloat(left+dx, bounds.X, right-minW)
	}

	return domain.Rect{
		X:      left,
		Y:      top,
		Width:  right - left,
		Height: bottom - top,
	}
}

/**
 * NudgeSelection 按指定逻辑偏移量平移选区（用于方向键逐像素微调），
 * 保持选区宽高不变并将其整体钳制在显示器边界内。
 * @param sel 当前选区矩形。
 * @param bounds 显示器逻辑边界。
 * @param dx 水平逻辑偏移量（pt，方向键单步常为 ±1）。
 * @param dy 垂直逻辑偏移量（pt，方向键单步常为 ±1）。
 * @returns 平移并钳制后的新选区矩形。
 */
func NudgeSelection(sel, bounds domain.Rect, dx, dy float64) domain.Rect {
	bounds = NormalizeRect(bounds)
	sel = NormalizeRect(sel)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return sel
	}

	w := math.Min(sel.Width, bounds.Width)
	h := math.Min(sel.Height, bounds.Height)
	x := clampFloat(sel.X+dx, bounds.X, bounds.X+bounds.Width-w)
	y := clampFloat(sel.Y+dy, bounds.Y, bounds.Y+bounds.Height-h)

	return domain.Rect{
		X:      x,
		Y:      y,
		Width:  w,
		Height: h,
	}
}

/**
 * NudgeSelectionPhysical 按物理像素步长平移选区（在 Retina 2x 屏上 1 物理像素对应 0.5 逻辑点）。
 * @param sel 当前选区矩形。
 * @param bounds 显示器逻辑边界。
 * @param scale 显示器缩放倍率（<= 0 时默认按 1.0 处理）。
 * @param dxPx 水平物理像素步长。
 * @param dyPx 垂直物理像素步长。
 * @returns 平移后的新选区矩形。
 */
func NudgeSelectionPhysical(sel, bounds domain.Rect, scale float64, dxPx, dyPx int) domain.Rect {
	if !isFiniteFloat(scale) || scale <= 0 {
		scale = 1.0
	}
	return NudgeSelection(sel, bounds, float64(dxPx)/scale, float64(dyPx)/scale)
}

/**
 * ComputeToolbarRect 计算悬浮标注工具栏的自动避让定位矩形（对齐 DESIGN.md 6.1 与 Product.md 3.2）：
 * 1. 默认悬浮于选区下方外缘（sel.Bottom + gap）；
 * 2. 若下方越出显示器边界，则自动翻转至选区上方外缘（sel.Top - gap - barH）；
 * 3. 若上下外缘均越界（如全屏或极高选区），则退守选区内部底缘（sel.Bottom - gap - barH）；
 * 4. 水平方向以选区中轴居中对齐，并严格钳制在显示器左右边界内。
 * @param displayBounds 当前显示器逻辑边界。
 * @param sel 当前选区逻辑矩形。
 * @param barW 工具栏宽度（pt）。
 * @param barH 工具栏高度（pt）。
 * @param gap 工具栏与选区边缘间距（pt）。
 * @returns 避让计算后的工具栏全局逻辑矩形。
 */
func ComputeToolbarRect(displayBounds, sel domain.Rect, barW, barH, gap float64) domain.Rect {
	displayBounds = NormalizeRect(displayBounds)
	sel = NormalizeRect(sel)
	if gap < 0 {
		gap = 0
	}

	dispLeft := displayBounds.X
	dispTop := displayBounds.Y
	dispRight := displayBounds.X + displayBounds.Width
	dispBottom := displayBounds.Y + displayBounds.Height

	// 垂直避让优先级：下方外缘 -> 上方外缘 -> 选区内部底缘。
	belowY := sel.Y + sel.Height + gap
	aboveY := sel.Y - gap - barH
	insideBottomY := sel.Y + sel.Height - gap - barH

	var y float64
	switch {
	case belowY+barH <= dispBottom+coordEpsilon && belowY >= dispTop-coordEpsilon:
		y = belowY
	case aboveY >= dispTop-coordEpsilon && aboveY+barH <= dispBottom+coordEpsilon:
		y = aboveY
	default:
		maxY := math.Max(dispTop, dispBottom-barH)
		y = clampFloat(insideBottomY, dispTop, maxY)
	}

	// 水平方向以选区居中为基准，钳制在当前显示器可见范围内。
	centerX := sel.X + (sel.Width-barW)/2.0
	maxX := math.Max(dispLeft, dispRight-barW)
	x := clampFloat(centerX, dispLeft, maxX)

	return domain.Rect{
		X:      x,
		Y:      y,
		Width:  barW,
		Height: barH,
	}
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clampFloat(v, lo, hi float64) float64 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
