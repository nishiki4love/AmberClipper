package capture

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * ToolType 定义截图画布的 9 种单键标注工具及选择编辑态，严格对齐 Product.md 3.2 节规范。
 */
type ToolType string

const (
	/** ToolSelect 表示选中与编辑已绘制矢量对象的默认指针模式。 */
	ToolSelect ToolType = "select"
	/** ToolRect 表示矩形标注工具（默认单键 1）。 */
	ToolRect ToolType = "rect"
	/** ToolEllipse 表示椭圆与正圆标注工具（默认单键 2，Shift 锁定正圆）。 */
	ToolEllipse ToolType = "ellipse"
	/** ToolArrow 表示方向箭头标注工具（默认单键 3）。 */
	ToolArrow ToolType = "arrow"
	/** ToolBrush 表示自由手绘平滑画笔工具（默认单键 4）。 */
	ToolBrush ToolType = "brush"
	/** ToolMosaic 表示像素马赛克与高斯模糊脱敏工具（默认单键 5）。 */
	ToolMosaic ToolType = "mosaic"
	/** ToolText 表示多行文字与可选背景框工具（默认单键 6）。 */
	ToolText ToolType = "text"
	/** ToolHighlight 表示半透明荧光高亮色块工具（默认单键 7）。 */
	ToolHighlight ToolType = "highlight"
	/** ToolStep 表示自动递增圆形步骤编号工具（默认单键 8）。 */
	ToolStep ToolType = "step"
	/** ToolEyedropper 表示画布吸管取色工具（默认单键 9）。 */
	ToolEyedropper ToolType = "eyedropper"
)

/**
 * AllDrawingTools 返回按单键 1 至 9 顺序排列的全部 9 种标注工具枚举。
 * @returns 长度为 9 的工具枚举切片。
 */
func AllDrawingTools() []ToolType {
	return []ToolType{
		ToolRect,
		ToolEllipse,
		ToolArrow,
		ToolBrush,
		ToolMosaic,
		ToolText,
		ToolHighlight,
		ToolStep,
		ToolEyedropper,
	}
}

/**
 * ShortcutKey 返回标注工具对应的默认单键快捷键字符（1 至 9）；ToolSelect 返回空字符串。
 * @returns 单键快捷键字符串。
 */
func (t ToolType) ShortcutKey() string {
	switch t {
	case ToolRect:
		return "1"
	case ToolEllipse:
		return "2"
	case ToolArrow:
		return "3"
	case ToolBrush:
		return "4"
	case ToolMosaic:
		return "5"
	case ToolText:
		return "6"
	case ToolHighlight:
		return "7"
	case ToolStep:
		return "8"
	case ToolEyedropper:
		return "9"
	default:
		return ""
	}
}

/**
 * ToolForShortcutKey 根据画布单键字符（"1" 至 "9"）反查对应的标注工具枚举。
 * @param key 键盘单键字符。
 * @returns 匹配到的工具枚举及是否合法。
 */
func ToolForShortcutKey(key string) (ToolType, bool) {
	switch strings.TrimSpace(key) {
	case "1":
		return ToolRect, true
	case "2":
		return ToolEllipse, true
	case "3":
		return ToolArrow, true
	case "4":
		return ToolBrush, true
	case "5":
		return ToolMosaic, true
	case "6":
		return ToolText, true
	case "7":
		return ToolHighlight, true
	case "8":
		return ToolStep, true
	case "9":
		return ToolEyedropper, true
	default:
		return ToolSelect, false
	}
}

/**
 * MosaicMode 定义脱敏工具的底层遮挡算法模式。
 */
type MosaicMode string

const (
	/** MosaicPixelate 表示区块均色像素马赛克脱敏模式。 */
	MosaicPixelate MosaicMode = "pixelate"
	/** MosaicGaussianBlur 表示可分离二维高斯模糊脱敏模式。 */
	MosaicGaussianBlur MosaicMode = "gaussian_blur"
)

/**
 * StepStyle 定义步骤编号徽章的视觉渲染样式。
 */
type StepStyle string

const (
	/** StepStyleFilled 表示实心圆底加高对比度数字（默认）。 */
	StepStyleFilled StepStyle = "filled"
	/** StepStyleOutlined 表示描边圆环加同色数字。 */
	StepStyleOutlined StepStyle = "outlined"
)

/**
 * Point 表示选区局部逻辑坐标系下的二维矢量点（以选区左上角为原点）。
 */
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

const (
	/** DefaultAnnotationColor 为画布标注的默认暖琥珀强调色。 */
	DefaultAnnotationColor = "#D97706"
	/** DefaultHighlightColor 为荧光高亮块的默认柔和琥珀黄。 */
	DefaultHighlightColor = "#F59E0B"
	/** DefaultStrokeWidth 为矩形、椭圆、箭头与画笔的默认逻辑线宽（pt）。 */
	DefaultStrokeWidth = 3.0
	/** DefaultHighlightOpacity 为荧光高亮色块的默认不透明度。 */
	DefaultHighlightOpacity = 0.38
	/** DefaultMosaicBrushSize 为马赛克/模糊自由笔刷的默认逻辑直径（pt）。 */
	DefaultMosaicBrushSize = 20.0
	/** DefaultMosaicStrength 为马赛克块尺寸与高斯模糊强度的默认档位。 */
	DefaultMosaicStrength = 12
	/** DefaultTextFontSize 为文字标注的默认逻辑字号（pt）。 */
	DefaultTextFontSize = 16.0
	/** DefaultStepRadius 为圆形步骤编号徽章的默认逻辑半径（pt）。 */
	DefaultStepRadius = 14.0
)

/**
 * Annotation 表示画布上的单个矢量标注对象，坐标均位于选区局部逻辑坐标系内。
 */
type Annotation struct {
	/** ID 为画布内唯一标识。 */
	ID string `json:"id"`
	/** Type 为标注工具类型。 */
	Type ToolType `json:"type"`
	/** Bounds 为矢量对象在选区内的局部逻辑包围盒。 */
	Bounds domain.Rect `json:"bounds"`
	/** Start 为箭头工具的起点。 */
	Start Point `json:"start,omitempty"`
	/** End 为箭头工具的终点。 */
	End Point `json:"end,omitempty"`
	/** Points 为画笔或自由涂抹型马赛克/高亮的点集轨迹。 */
	Points []Point `json:"points,omitempty"`
	/** Color 为十六进制前景色（如 #D97706）。 */
	Color string `json:"color,omitempty"`
	/** StrokeWidth 为边框或笔迹线宽（pt）。 */
	StrokeWidth float64 `json:"stroke_width,omitempty"`
	/** CornerRadius 为矩形圆角半径（pt）。 */
	CornerRadius float64 `json:"corner_radius,omitempty"`
	/** Filled 指示矩形或椭圆是否采用实心填充。 */
	Filled bool `json:"filled,omitempty"`
	/** Opacity 为标注整体不透明度（0.0 至 1.0），用于高亮等半透明工具。 */
	Opacity float64 `json:"opacity,omitempty"`
	/** MosaicMode 为脱敏模式（像素马赛克或高斯模糊）。 */
	MosaicMode MosaicMode `json:"mosaic_mode,omitempty"`
	/** MosaicBrushSize 为自由涂抹马赛克/模糊笔刷直径（pt）。 */
	MosaicBrushSize float64 `json:"mosaic_brush_size,omitempty"`
	/** MosaicStrength 为脱敏强度（影响马赛克块像素宽度或高斯模糊标准差）。 */
	MosaicStrength int `json:"mosaic_strength,omitempty"`
	/** Text 为文字标注的多行正文内容。 */
	Text string `json:"text,omitempty"`
	/** FontSize 为文字标注逻辑字号（pt）。 */
	FontSize float64 `json:"font_size,omitempty"`
	/** TextBackground 指示文字标注是否绘制半透明圆角背景框。 */
	TextBackground bool `json:"text_background,omitempty"`
	/** TextBackgroundColor 为文字背景框自定义十六进制颜色，留空时自动取高对比度底色。 */
	TextBackgroundColor string `json:"text_background_color,omitempty"`
	/** StepNumber 为自动递增的步骤编号（从 1 开始）。 */
	StepNumber int `json:"step_number,omitempty"`
	/** StepStyle 为步骤徽章样式（实心或描边）。 */
	StepStyle StepStyle `json:"step_style,omitempty"`
	/** StepRadius 为步骤圆形徽章逻辑半径（pt）。 */
	StepRadius float64 `json:"step_radius,omitempty"`
	/** Tag 为可选业务标签（如 auto_redact 标识本地一键敏感打码生成的独立对象）。 */
	Tag string `json:"tag,omitempty"`
}

/**
 * Clone 返回当前矢量标注的深拷贝副本，确保历史快照与外部读写互不污染。
 * @returns 独立副本 Annotation。
 */
func (a Annotation) Clone() Annotation {
	out := a
	if len(a.Points) > 0 {
		out.Points = slices.Clone(a.Points)
	}
	return out
}

/**
 * ConstrainSquareRect 按住 Shift 拖拽椭圆或矩形时，以锚点为中心角将包围盒锁定为严格正方形（宽高相等）。
 * 完整支持四个象限的任意方向拖拽。
 * @param anchorX 拖拽起始锚点 X。
 * @param anchorY 拖拽起始锚点 Y。
 * @param curX 当前光标 X。
 * @param curY 当前光标 Y。
 * @returns 宽高完全相等的规整逻辑矩形。
 */
func ConstrainSquareRect(anchorX, anchorY, curX, curY float64) domain.Rect {
	dx := curX - anchorX
	dy := curY - anchorY
	side := math.Max(math.Abs(dx), math.Abs(dy))
	x := anchorX
	if dx < 0 {
		x = anchorX - side
	}
	y := anchorY
	if dy < 0 {
		y = anchorY - side
	}
	return domain.Rect{
		X:      x,
		Y:      y,
		Width:  side,
		Height: side,
	}
}

/**
 * SmoothPoints 使用轻量 Chaikin 折角平滑算法柔化手绘点集，同时保留起止端点并过滤过密冗余点。
 * @param points 原始手绘点集。
 * @returns 平滑后的矢量点集副本。
 */
func SmoothPoints(points []Point) []Point {
	if len(points) <= 2 {
		return slices.Clone(points)
	}

	// 先过滤距离小于 0.5pt 的重复采样点，避免产生零长度退化线段。
	dedup := make([]Point, 0, len(points))
	dedup = append(dedup, points[0])
	for i := 1; i < len(points); i++ {
		prev := dedup[len(dedup)-1]
		if math.Hypot(points[i].X-prev.X, points[i].Y-prev.Y) >= 0.5 || i == len(points)-1 {
			dedup = append(dedup, points[i])
		}
	}
	if len(dedup) <= 2 {
		return dedup
	}

	smoothed := make([]Point, 0, len(dedup)*2)
	smoothed = append(smoothed, dedup[0])
	for i := 0; i < len(dedup)-1; i++ {
		p0 := dedup[i]
		p1 := dedup[i+1]
		q := Point{
			X: 0.75*p0.X + 0.25*p1.X,
			Y: 0.75*p0.Y + 0.25*p1.Y,
		}
		r := Point{
			X: 0.25*p0.X + 0.75*p1.X,
			Y: 0.25*p0.Y + 0.75*p1.Y,
		}
		smoothed = append(smoothed, q, r)
	}
	smoothed = append(smoothed, dedup[len(dedup)-1])
	return smoothed
}

/**
 * canvasSnapshot 保存一次变更前的不可变画布状态与步骤编号计数，供 Undo / Redo 精确恢复。
 */
type canvasSnapshot struct {
	annotations    []Annotation
	selectedID     string
	nextStepNumber int
}

/**
 * AnnotationCanvas 管理截图选区上的矢量标注对象集合、选中编辑态以及多步撤销/重做历史栈。
 * 每次增删改移均记录不可变快照；撤销或删除最新序号标注时自动同步回退 NextStepNumber。
 */
type AnnotationCanvas struct {
	activeTool     ToolType
	annotations    []Annotation
	selectedID     string
	nextStepNumber int
	nextAutoID     int
	undoStack      []canvasSnapshot
	redoStack      []canvasSnapshot
}

/**
 * NewAnnotationCanvas 创建一个空的矢量标注画布实例，初始步骤编号为 1。
 * @returns 初始化完成的 AnnotationCanvas 指针。
 */
func NewAnnotationCanvas() *AnnotationCanvas {
	return &AnnotationCanvas{
		activeTool:     ToolSelect,
		nextStepNumber: 1,
		nextAutoID:     1,
	}
}

/**
 * ActiveTool 返回当前激活的画布工具枚举。
 * @returns 当前 ToolType。
 */
func (c *AnnotationCanvas) ActiveTool() ToolType {
	return c.activeTool
}

/**
 * SetActiveTool 切换当前画布激活工具。
 * @param tool 目标工具枚举。
 */
func (c *AnnotationCanvas) SetActiveTool(tool ToolType) {
	c.activeTool = tool
}

/**
 * NextStepNumber 返回下一次放置 ToolStep 序号标注将自动分配的编号（从 1 开始递增）。
 * @returns 下一个可用步骤编号。
 */
func (c *AnnotationCanvas) NextStepNumber() int {
	return c.nextStepNumber
}

/**
 * SelectedID 返回当前选中标注的唯一 ID；无选中项时返回空字符串。
 * @returns 当前选中的标注 ID。
 */
func (c *AnnotationCanvas) SelectedID() string {
	return c.selectedID
}

/**
 * SelectedAnnotation 返回当前选中矢量标注的深拷贝副本及是否存在标志。
 * @returns 选中标注副本及是否找到。
 */
func (c *AnnotationCanvas) SelectedAnnotation() (Annotation, bool) {
	if c.selectedID == "" {
		return Annotation{}, false
	}
	for _, ann := range c.annotations {
		if ann.ID == c.selectedID {
			return ann.Clone(), true
		}
	}
	return Annotation{}, false
}

/**
 * Annotations 返回画布上全部矢量标注按绘制先后顺序排列的深拷贝切片。
 * @returns 矢量标注切片副本。
 */
func (c *AnnotationCanvas) Annotations() []Annotation {
	return cloneAnnotations(c.annotations)
}

/**
 * AddAnnotation 向画布新增一条矢量标注，自动补齐默认样式与递增步骤编号并压入撤销历史栈。
 * @param ann 待添加的标注对象。
 * @returns 规整并分配 ID/序号后的标注副本。
 */
func (c *AnnotationCanvas) AddAnnotation(ann Annotation) Annotation {
	c.pushUndoSnapshot()

	item := ann.Clone()
	if strings.TrimSpace(item.ID) == "" {
		item.ID = fmt.Sprintf("ann-%d", c.nextAutoID)
		c.nextAutoID++
	}
	item = c.normalizeAnnotation(item, true)
	c.annotations = append(c.annotations, item)
	c.selectedID = item.ID
	return item.Clone()
}

/**
 * AddAnnotationsBatch 将多条矢量标注作为单个撤销原子批次加入画布：
 * 仅压入一次撤销快照，按一次 Undo() 即可整批撤回；同时每条标注作为独立矢量对象落盘，
 * 支持用户单独选中、移动、调整大小、修改样式或删除。
 * @param anns 待批量添加的矢量标注切片。
 * @returns 规整并分配独立 ID 后的标注副本切片。
 */
func (c *AnnotationCanvas) AddAnnotationsBatch(anns []Annotation) []Annotation {
	if len(anns) == 0 {
		return nil
	}
	c.pushUndoSnapshot()

	added := make([]Annotation, 0, len(anns))
	for _, ann := range anns {
		item := ann.Clone()
		if strings.TrimSpace(item.ID) == "" {
			item.ID = fmt.Sprintf("ann-%d", c.nextAutoID)
			c.nextAutoID++
		}
		item = c.normalizeAnnotation(item, true)
		c.annotations = append(c.annotations, item)
		added = append(added, item.Clone())
	}
	if len(added) > 0 {
		c.selectedID = added[len(added)-1].ID
	}
	return added
}

/**
 * HitTestAnnotation 按从顶层（后绘制）到底层（先绘制）顺序对画布坐标执行矢量命中检测。
 * @param x 选区局部逻辑水平坐标。
 * @param y 选区局部逻辑垂直坐标。
 * @returns 命中的最顶层标注副本及是否命中。
 */
func (c *AnnotationCanvas) HitTestAnnotation(x, y float64) (Annotation, bool) {
	for i := len(c.annotations) - 1; i >= 0; i-- {
		if hitTestSingleAnnotation(c.annotations[i], x, y) {
			return c.annotations[i].Clone(), true
		}
	}
	return Annotation{}, false
}

/**
 * SelectAnnotation 按 ID 选中已有标注；传入空字符串时取消当前选中状态。
 * @param id 目标标注 ID。
 * @returns 选中的标注副本及是否成功找到。
 */
func (c *AnnotationCanvas) SelectAnnotation(id string) (Annotation, bool) {
	if strings.TrimSpace(id) == "" {
		c.selectedID = ""
		return Annotation{}, false
	}
	for _, ann := range c.annotations {
		if ann.ID == id {
			c.selectedID = ann.ID
			return ann.Clone(), true
		}
	}
	return Annotation{}, false
}

/**
 * MoveAnnotation 按逻辑偏移量平移指定矢量标注，同步移动其包围盒、起止端点与自由点集。
 * @param id 目标标注 ID。
 * @param dx 水平逻辑偏移量（pt）。
 * @param dy 垂直逻辑偏移量（pt）。
 * @returns 移动后的标注副本及是否成功找到。
 */
func (c *AnnotationCanvas) MoveAnnotation(id string, dx, dy float64) (Annotation, bool) {
	idx := c.indexOfID(id)
	if idx < 0 {
		return Annotation{}, false
	}
	c.pushUndoSnapshot()

	item := c.annotations[idx].Clone()
	item.Bounds.X += dx
	item.Bounds.Y += dy
	if item.Type == ToolArrow {
		item.Start.X += dx
		item.Start.Y += dy
		item.End.X += dx
		item.End.Y += dy
	}
	for i := range item.Points {
		item.Points[i].X += dx
		item.Points[i].Y += dy
	}
	c.annotations[idx] = item
	c.selectedID = item.ID
	return item.Clone(), true
}

/**
 * ResizeAnnotation 根据 8 向控制点调整指定矢量标注的尺寸，并等比缩放箭头端点、画笔点集或步骤圆半径。
 * 当 canvasBounds 宽高均大于 0 时将结果钳制在该画布边界内，否则允许自由缩放并保留最小尺寸。
 * @param id 目标标注 ID。
 * @param handle 8 向控制点。
 * @param dx 水平逻辑偏移量。
 * @param dy 垂直逻辑偏移量。
 * @param canvasBounds 可选画布边界约束。
 * @returns 调整后的标注副本及是否成功找到。
 */
func (c *AnnotationCanvas) ResizeAnnotation(id string, handle SelectionHandle, dx, dy float64, canvasBounds domain.Rect) (Annotation, bool) {
	idx := c.indexOfID(id)
	if idx < 0 {
		return Annotation{}, false
	}
	c.pushUndoSnapshot()

	item := c.annotations[idx].Clone()
	oldBounds := NormalizeRect(item.Bounds)

	var newBounds domain.Rect
	if canvasBounds.Width > 0 && canvasBounds.Height > 0 {
		newBounds = ResizeSelection(oldBounds, canvasBounds, handle, dx, dy)
	} else {
		unbounded := domain.Rect{
			X:      -1e6,
			Y:      -1e6,
			Width:  2e6,
			Height: 2e6,
		}
		newBounds = ResizeSelection(oldBounds, unbounded, handle, dx, dy)
	}

	item.Bounds = newBounds
	if item.Type == ToolArrow {
		item.Start = rescalePoint(item.Start, oldBounds, newBounds)
		item.End = rescalePoint(item.End, oldBounds, newBounds)
	}
	if len(item.Points) > 0 {
		for i := range item.Points {
			item.Points[i] = rescalePoint(item.Points[i], oldBounds, newBounds)
		}
	}
	if item.Type == ToolStep {
		item.StepRadius = math.Max(4.0, math.Min(newBounds.Width, newBounds.Height)/2.0)
	}

	c.annotations[idx] = item
	c.selectedID = item.ID
	return item.Clone(), true
}

/**
 * UpdateAnnotation 通过自定义回调修改指定标注的颜色、线宽、圆角、填充、文字或马赛克参数并记录撤销快照。
 * @param id 目标标注 ID。
 * @param mutate 对标注副本执行属性变更的回调函数。
 * @returns 更新后的标注副本及是否成功找到。
 */
func (c *AnnotationCanvas) UpdateAnnotation(id string, mutate func(*Annotation)) (Annotation, bool) {
	idx := c.indexOfID(id)
	if idx < 0 || mutate == nil {
		return Annotation{}, false
	}
	c.pushUndoSnapshot()

	item := c.annotations[idx].Clone()
	origID := item.ID
	origType := item.Type
	mutate(&item)
	item.ID = origID
	item.Type = origType
	item = c.normalizeAnnotation(item, false)
	c.annotations[idx] = item
	c.recomputeNextStepNumber()
	return item.Clone(), true
}

/**
 * DeleteAnnotation 删除指定 ID 的矢量标注并压入撤销历史栈。
 * 当删除的是最新序号标注（ToolStep）时，自动同步回退 NextStepNumber 以保证后续编号连续。
 * @param id 待删除的标注 ID。
 * @returns 找到并成功删除返回 true，否则返回 false。
 */
func (c *AnnotationCanvas) DeleteAnnotation(id string) bool {
	idx := c.indexOfID(id)
	if idx < 0 {
		return false
	}
	c.pushUndoSnapshot()

	removed := c.annotations[idx]
	c.annotations = append(c.annotations[:idx], c.annotations[idx+1:]...)
	if c.selectedID == id {
		c.selectedID = ""
	}
	if removed.Type == ToolStep {
		c.recomputeNextStepNumber()
	}
	return true
}

/**
 * Clear 清空画布上全部标注并重置步骤编号计数（支持通过 Undo 恢复）。
 */
func (c *AnnotationCanvas) Clear() {
	if len(c.annotations) == 0 && c.nextStepNumber == 1 {
		return
	}
	c.pushUndoSnapshot()
	c.annotations = nil
	c.selectedID = ""
	c.nextStepNumber = 1
}

/**
 * CanUndo 判断当前是否存在可回退的撤销历史记录。
 * @returns 可撤销返回 true。
 */
func (c *AnnotationCanvas) CanUndo() bool {
	return len(c.undoStack) > 0
}

/**
 * CanRedo 判断当前是否存在可恢复的重做历史记录。
 * @returns 可重做返回 true。
 */
func (c *AnnotationCanvas) CanRedo() bool {
	return len(c.redoStack) > 0
}

/**
 * Undo 执行单步撤销（对应 ⌘Z），恢复上一次不可变快照及同步的 NextStepNumber。
 * @returns 成功撤销返回 true，历史栈为空返回 false。
 */
func (c *AnnotationCanvas) Undo() bool {
	if len(c.undoStack) == 0 {
		return false
	}
	c.redoStack = append(c.redoStack, c.captureSnapshot())
	snap := c.undoStack[len(c.undoStack)-1]
	c.undoStack = c.undoStack[:len(c.undoStack)-1]
	c.restoreSnapshot(snap)
	return true
}

/**
 * Redo 执行单步重做（对应 ⌘⇧Z），恢复被撤销的画布状态及同步的 NextStepNumber。
 * @returns 成功重做返回 true，重做栈为空返回 false。
 */
func (c *AnnotationCanvas) Redo() bool {
	if len(c.redoStack) == 0 {
		return false
	}
	c.undoStack = append(c.undoStack, c.captureSnapshot())
	snap := c.redoStack[len(c.redoStack)-1]
	c.redoStack = c.redoStack[:len(c.redoStack)-1]
	c.restoreSnapshot(snap)
	return true
}

func (c *AnnotationCanvas) captureSnapshot() canvasSnapshot {
	return canvasSnapshot{
		annotations:    cloneAnnotations(c.annotations),
		selectedID:     c.selectedID,
		nextStepNumber: c.nextStepNumber,
	}
}

func (c *AnnotationCanvas) restoreSnapshot(snap canvasSnapshot) {
	c.annotations = cloneAnnotations(snap.annotations)
	c.selectedID = snap.selectedID
	c.nextStepNumber = max(1, snap.nextStepNumber)
}

func (c *AnnotationCanvas) pushUndoSnapshot() {
	c.undoStack = append(c.undoStack, c.captureSnapshot())
	c.redoStack = nil
}

func (c *AnnotationCanvas) indexOfID(id string) int {
	for i, ann := range c.annotations {
		if ann.ID == id {
			return i
		}
	}
	return -1
}

/**
 * recomputeNextStepNumber 依据画布现存最大步骤编号重新计算下一个递增编号，
 * 确保撤销或删除最新序号标注后编号计数同步回退且不与保留序号冲突。
 */
func (c *AnnotationCanvas) recomputeNextStepNumber() {
	maxStep := 0
	for _, ann := range c.annotations {
		if ann.Type == ToolStep && ann.StepNumber > maxStep {
			maxStep = ann.StepNumber
		}
	}
	c.nextStepNumber = maxStep + 1
}

func (c *AnnotationCanvas) normalizeAnnotation(item Annotation, isNew bool) Annotation {
	item.Bounds = NormalizeRect(item.Bounds)
	if strings.TrimSpace(item.Color) == "" {
		if item.Type == ToolHighlight {
			item.Color = DefaultHighlightColor
		} else {
			item.Color = DefaultAnnotationColor
		}
	}
	if item.StrokeWidth <= 0 {
		item.StrokeWidth = DefaultStrokeWidth
	}
	if item.Opacity <= 0 || item.Opacity > 1 {
		if item.Type == ToolHighlight {
			item.Opacity = DefaultHighlightOpacity
		} else {
			item.Opacity = 1.0
		}
	}

	switch item.Type {
	case ToolArrow:
		item.Bounds = boundsFromPoints([]Point{item.Start, item.End})
	case ToolBrush:
		if len(item.Points) > 0 {
			item.Bounds = boundsFromPoints(item.Points)
		}
	case ToolMosaic:
		if item.MosaicMode != MosaicGaussianBlur {
			item.MosaicMode = MosaicPixelate
		}
		if item.MosaicBrushSize <= 0 {
			item.MosaicBrushSize = DefaultMosaicBrushSize
		}
		if item.MosaicStrength <= 0 {
			item.MosaicStrength = DefaultMosaicStrength
		}
		if len(item.Points) > 0 && (item.Bounds.Width <= 0 || item.Bounds.Height <= 0) {
			half := item.MosaicBrushSize / 2.0
			pb := boundsFromPoints(item.Points)
			item.Bounds = domain.Rect{
				X:      pb.X - half,
				Y:      pb.Y - half,
				Width:  pb.Width + item.MosaicBrushSize,
				Height: pb.Height + item.MosaicBrushSize,
			}
		}
	case ToolText:
		if item.FontSize <= 0 {
			item.FontSize = DefaultTextFontSize
		}
		if item.Bounds.Width <= 0 || item.Bounds.Height <= 0 {
			w, h := estimateTextLogicalSize(item.Text, item.FontSize)
			if item.Bounds.Width <= 0 {
				item.Bounds.Width = w
			}
			if item.Bounds.Height <= 0 {
				item.Bounds.Height = h
			}
		}
	case ToolStep:
		if item.StepStyle != StepStyleOutlined {
			item.StepStyle = StepStyleFilled
		}
		if item.StepRadius <= 0 {
			if item.Bounds.Width > 0 && item.Bounds.Height > 0 {
				item.StepRadius = math.Min(item.Bounds.Width, item.Bounds.Height) / 2.0
			} else {
				item.StepRadius = DefaultStepRadius
			}
		}
		if item.Bounds.Width <= 0 || item.Bounds.Height <= 0 {
			d := item.StepRadius * 2.0
			item.Bounds.Width = d
			item.Bounds.Height = d
		}
		if isNew && item.StepNumber <= 0 {
			item.StepNumber = c.nextStepNumber
		}
		if item.StepNumber >= c.nextStepNumber {
			c.nextStepNumber = item.StepNumber + 1
		}
	}
	return item
}

func cloneAnnotations(src []Annotation) []Annotation {
	if len(src) == 0 {
		return nil
	}
	out := make([]Annotation, len(src))
	for i, a := range src {
		out[i] = a.Clone()
	}
	return out
}

func boundsFromPoints(pts []Point) domain.Rect {
	if len(pts) == 0 {
		return domain.Rect{}
	}
	minX, maxX := pts[0].X, pts[0].X
	minY, maxY := pts[0].Y, pts[0].Y
	for _, p := range pts[1:] {
		if p.X < minX {
			minX = p.X
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	return domain.Rect{
		X:      minX,
		Y:      minY,
		Width:  maxX - minX,
		Height: maxY - minY,
	}
}

func rescalePoint(p Point, oldB, newB domain.Rect) Point {
	var nx, ny float64
	if oldB.Width > coordEpsilon {
		nx = newB.X + ((p.X-oldB.X)/oldB.Width)*newB.Width
	} else {
		nx = newB.X + (p.X - oldB.X)
	}
	if oldB.Height > coordEpsilon {
		ny = newB.Y + ((p.Y-oldB.Y)/oldB.Height)*newB.Height
	} else {
		ny = newB.Y + (p.Y - oldB.Y)
	}
	return Point{X: nx, Y: ny}
}

func estimateTextLogicalSize(text string, fontSize float64) (float64, float64) {
	lines := strings.Split(text, "\n")
	maxRunes := 1
	for _, line := range lines {
		if n := len([]rune(line)); n > maxRunes {
			maxRunes = n
		}
	}
	w := math.Max(fontSize*2, float64(maxRunes)*fontSize*0.65+12)
	h := math.Max(fontSize*1.4, float64(len(lines))*fontSize*1.35+8)
	return w, h
}

func hitTestSingleAnnotation(ann Annotation, x, y float64) bool {
	tol := math.Max(6.0, ann.StrokeWidth/2.0+4.0)
	b := NormalizeRect(ann.Bounds)

	switch ann.Type {
	case ToolRect:
		inOuter := x >= b.X-tol && x <= b.X+b.Width+tol && y >= b.Y-tol && y <= b.Y+b.Height+tol
		if !inOuter {
			return false
		}
		if ann.Filled || b.Width <= 2*tol || b.Height <= 2*tol {
			return true
		}
		// 空心矩形仅命中边框附近，允许在框内继续绘制其他标注。
		inInner := x > b.X+tol && x < b.X+b.Width-tol && y > b.Y+tol && y < b.Y+b.Height-tol
		return !inInner

	case ToolEllipse:
		rx := b.Width / 2.0
		ry := b.Height / 2.0
		if rx <= 0 || ry <= 0 {
			return false
		}
		cx := b.X + rx
		cy := b.Y + ry
		dx := x - cx
		dy := y - cy
		outerNorm := (dx*dx)/((rx+tol)*(rx+tol)) + (dy*dy)/((ry+tol)*(ry+tol))
		if outerNorm > 1.0 {
			return false
		}
		if ann.Filled || rx <= tol || ry <= tol {
			return true
		}
		innerRX := rx - tol
		innerRY := ry - tol
		innerNorm := (dx*dx)/(innerRX*innerRX) + (dy*dy)/(innerRY*innerRY)
		return innerNorm >= 1.0

	case ToolArrow:
		return pointToSegmentDist(x, y, ann.Start.X, ann.Start.Y, ann.End.X, ann.End.Y) <= tol

	case ToolBrush:
		return hitTestPolyline(ann.Points, x, y, tol)

	case ToolMosaic:
		if len(ann.Points) > 0 {
			brushTol := math.Max(6.0, ann.MosaicBrushSize/2.0+2.0)
			return hitTestPolyline(ann.Points, x, y, brushTol)
		}
		return x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height

	case ToolHighlight, ToolText:
		return x >= b.X-2 && x <= b.X+b.Width+2 && y >= b.Y-2 && y <= b.Y+b.Height+2

	case ToolStep:
		r := ann.StepRadius
		if r <= 0 {
			r = math.Min(b.Width, b.Height) / 2.0
		}
		cx := b.X + b.Width/2.0
		cy := b.Y + b.Height/2.0
		return math.Hypot(x-cx, y-cy) <= r+4.0

	default:
		return false
	}
}

func hitTestPolyline(pts []Point, x, y, tol float64) bool {
	if len(pts) == 0 {
		return false
	}
	if len(pts) == 1 {
		return math.Hypot(x-pts[0].X, y-pts[0].Y) <= tol
	}
	for i := 0; i < len(pts)-1; i++ {
		if pointToSegmentDist(x, y, pts[i].X, pts[i].Y, pts[i+1].X, pts[i+1].Y) <= tol {
			return true
		}
	}
	return false
}

func pointToSegmentDist(px, py, ax, ay, bx, by float64) float64 {
	abx := bx - ax
	aby := by - ay
	lenSq := abx*abx + aby*aby
	if lenSq <= 1e-9 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*abx + (py-ay)*aby) / lenSq
	t = clampFloat(t, 0, 1)
	cx := ax + t*abx
	cy := ay + t*aby
	return math.Hypot(px-cx, py-cy)
}
