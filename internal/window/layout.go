/**
 * @file internal/window/layout.go
 * @description 剪贴板主面板的纯数学几何计算与居中/四边吸附状态机核心。
 * 本文件不依赖任何系统窗口或 GUI 框架，支持无头环境下的确定性计算与单元测试。
 */
package window

import (
	"math"
)

/**
 * 窗口停靠边枚举。
 * 字符串值与领域层保持一致（center/left/right/top/bottom），便于持久化与跨包对齐。
 */
type DockEdge string

const (
	DockCenter DockEdge = "center"
	DockLeft   DockEdge = "left"
	DockRight  DockEdge = "right"
	DockTop    DockEdge = "top"
	DockBottom DockEdge = "bottom"
)

/**
 * 判断当前停靠边是否为有效的四边吸附态（排除居中悬浮态与空值）。
 * @returns {bool} 贴边停靠时返回 true，居中悬浮或非法值返回 false。
 */
func (e DockEdge) IsDocked() bool {
	switch e {
	case DockLeft, DockRight, DockTop, DockBottom:
		return true
	default:
		return false
	}
}

/**
 * 判断停靠边是否为左右竖向抽屉边。
 * @returns {bool} 为左或右吸附时返回 true。
 */
func (e DockEdge) IsVertical() bool {
	return e == DockLeft || e == DockRight
}

/**
 * 判断停靠边是否为上下横向画廊边。
 * @returns {bool} 为上或下吸附时返回 true。
 */
func (e DockEdge) IsHorizontal() bool {
	return e == DockTop || e == DockBottom
}

/**
 * 校验停靠边枚举值是否合法。
 * @returns {bool} 合法时返回 true。
 */
func (e DockEdge) Valid() bool {
	switch e {
	case DockCenter, DockLeft, DockRight, DockTop, DockBottom:
		return true
	default:
		return false
	}
}

/**
 * 主面板内部卡片排版模式。
 */
type PanelLayoutMode string

const (
	/** 居中悬浮态：3×2 六卡网格布局。 */
	LayoutGrid3x2 PanelLayoutMode = "grid_3x2"
	/** 上下吸附态：横向 5 卡滚动/并排画廊布局。 */
	LayoutGallery5 PanelLayoutMode = "gallery_5"
	/** 左右吸附态：纵向单列流式抽屉布局。 */
	LayoutDrawerList PanelLayoutMode = "drawer_list"
)

/**
 * 根据停靠边推导对应的内部卡片布局模式。
 * @param {DockEdge} edge 目标停靠边。
 * @returns {PanelLayoutMode} 映射后的内部排版模式。
 */
func LayoutModeForEdge(edge DockEdge) PanelLayoutMode {
	switch edge {
	case DockLeft, DockRight:
		return LayoutDrawerList
	case DockTop, DockBottom:
		return LayoutGallery5
	default:
		return LayoutGrid3x2
	}
}

/**
 * 二维屏幕坐标点（单位：DIP 逻辑像素，原点位于主屏左上角）。
 */
type Point struct {
	X int
	Y int
}

/**
 * 屏幕矩形区域（单位：DIP 逻辑像素）。
 */
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

/**
 * 返回矩形右边界 X 坐标。
 * @returns {int} X + Width。
 */
func (r Rect) Right() int {
	return r.X + r.Width
}

/**
 * 返回矩形底边界 Y 坐标。
 * @returns {int} Y + Height。
 */
func (r Rect) Bottom() int {
	return r.Y + r.Height
}

/**
 * 返回矩形中心点坐标。
 * @returns {Point} 中心点逻辑坐标。
 */
func (r Rect) Center() Point {
	return Point{
		X: r.X + r.Width/2,
		Y: r.Y + r.Height/2,
	}
}

/**
 * 判断矩形是否为空（宽或高小于等于 0）。
 * @returns {bool} 空矩形返回 true。
 */
func (r Rect) Empty() bool {
	return r.Width <= 0 || r.Height <= 0
}

/**
 * 判断指定点是否落在矩形范围内（左闭右开、上闭下开）。
 * @param {Point} p 待检测的屏幕坐标点。
 * @returns {bool} 命中矩形返回 true。
 */
func (r Rect) ContainsPoint(p Point) bool {
	if r.Empty() {
		return false
	}
	return p.X >= r.X && p.X < r.Right() && p.Y >= r.Y && p.Y < r.Bottom()
}

/**
 * 计算当前矩形与另一矩形的交集面积。
 * @param {Rect} other 另一个矩形。
 * @returns {int} 交集像素面积，不相交时返回 0。
 */
func (r Rect) IntersectArea(other Rect) int {
	if r.Empty() || other.Empty() {
		return 0
	}
	x1 := maxInt(r.X, other.X)
	y1 := maxInt(r.Y, other.Y)
	x2 := minInt(r.Right(), other.Right())
	y2 := minInt(r.Bottom(), other.Bottom())
	if x2 <= x1 || y2 <= y1 {
		return 0
	}
	return (x2 - x1) * (y2 - y1)
}

/**
 * 显示器描述信息，兼容主副屏、Retina 缩放倍率及异形刘海屏可见工作区。
 */
type ScreenInfo struct {
	/** 系统显示器唯一标识。 */
	DisplayID int64
	/** 显示器名称（可选，仅用于调试或日志展示）。 */
	Name string
	/** 显示器完整区域（包含菜单栏、刘海与程序坞）。 */
	Bounds Rect
	/** 显示器可用可见工作区（已避让菜单栏、刘海与程序坞）。 */
	VisibleBounds Rect
	/** 缩放倍率（普通屏为 1.0，Retina 屏通常为 2.0）。 */
	ScaleFactor float64
	/** 是否为主显示器。 */
	IsPrimary bool
}

/**
 * 返回显示器实际用于窗口布局的可见工作区；若 VisibleBounds 为空则回退至 Bounds。
 * @returns {Rect} 可用可见工作区矩形。
 */
func (s ScreenInfo) WorkArea() Rect {
	if !s.VisibleBounds.Empty() {
		return s.VisibleBounds
	}
	return s.Bounds
}

/**
 * 返回规范化后的缩放倍率，确保非法或零值回退为 1.0。
 * @returns {float64} 大于 0 的屏幕缩放倍率。
 */
func (s ScreenInfo) NormalizedScale() float64 {
	if s.ScaleFactor <= 0 {
		return 1.0
	}
	return s.ScaleFactor
}

/**
 * 将逻辑像素尺寸换算为物理像素尺寸（用于高分屏校验或截图标尺对齐）。
 * @param {Rect} r 逻辑坐标矩形。
 * @returns {Rect} 按屏幕 ScaleFactor 换算后的物理像素矩形。
 */
func (s ScreenInfo) ToPhysicalRect(r Rect) Rect {
	scale := s.NormalizedScale()
	return Rect{
		X:      int(math.Round(float64(r.X) * scale)),
		Y:      int(math.Round(float64(r.Y) * scale)),
		Width:  int(math.Round(float64(r.Width) * scale)),
		Height: int(math.Round(float64(r.Height) * scale)),
	}
}

/**
 * 边缘吸附预览状态，在拖动窗口靠近屏幕四边热区时供 UI 绘制半透明吸附提示框。
 */
type SnapPreview struct {
	/** 是否处于吸附热区激活状态。 */
	Active bool
	/** 预测的吸附目标边。 */
	Edge DockEdge
	/** 预测吸附所在显示器 ID。 */
	DisplayID int64
	/** 松手后窗口将贴合的目标矩形区域。 */
	TargetBounds Rect
	/** 吸附后将切换的内部卡片排版模式。 */
	LayoutMode PanelLayoutMode
}

/**
 * 窗口吸附状态机的不可变状态快照，可用于状态持久化与界面响应式绑定。
 */
type DockSnapshot struct {
	/** 当前停靠状态（center/left/right/top/bottom）。 */
	Edge DockEdge
	/** 当前所在显示器 ID。 */
	DisplayID int64
	/** 当前窗口边界（逻辑像素）。 */
	Bounds Rect
	/** 记忆的居中悬浮宽度。 */
	FloatingWidth int
	/** 记忆的居中悬浮高度。 */
	FloatingHeight int
	/** 记忆的左右吸附抽屉宽度。 */
	SideWidth int
	/** 记忆的上下吸附画廊高度。 */
	HorizontalHeight int
	/** 当前对应的内部卡片排版模式。 */
	LayoutMode PanelLayoutMode
}

/**
 * 默认吸附与尺寸约束常量（对齐 Product.md 5.2 节与 DESIGN.md 第 4 节）。
 */
const (
	DefaultSnapThreshold   = 24
	DefaultDetachThreshold = 32

	DefaultCenterWidthRatio      = 0.60
	DefaultCenterHeightRatio     = 0.62
	DefaultCenterPreferredWidth  = 944
	DefaultCenterPreferredHeight = 656
	DefaultCenterMinWidth        = 680
	DefaultCenterMaxWidth        = 1120
	DefaultCenterMinHeight       = 480
	DefaultCenterMaxHeight       = 760

	DefaultSideWidth          = 380
	DefaultSideMinWidth       = 320
	DefaultSideMaxWidth       = 560
	DefaultSideMargin         = 16
	DefaultSideEdgeInset      = 16
	DefaultHorizontalHeight   = 460
	DefaultHorizontalMinH     = 320
	DefaultHorizontalMaxH     = 540
	DefaultHorizontalMargin   = 16
	DefaultHorizontalEdgeGap  = 24
	DefaultMinVisibleTitleBar = 48
)

/**
 * 吸附状态机参数配置，零值字段会自动回退至 DefaultDockConfig。
 */
type DockConfig struct {
	/** 四边吸附触发热区阈值（像素），默认 24。 */
	SnapThreshold int
	/** 已吸附态向屏幕内侧拖离解除吸附的阈值（像素），默认 32。 */
	DetachThreshold int

	/** 居中悬浮默认占屏幕可见区宽度比例（0.56~0.64），默认 0.60。 */
	CenterWidthRatio float64
	/** 居中悬浮默认占屏幕可见区高度比例（0.58~0.66），默认 0.62。 */
	CenterHeightRatio float64
	/** 居中悬浮默认期望宽度（完整容纳双件悬浮 920px 主面板与 24px 外边距），默认 944。 */
	PreferredWidth int
	/** 居中悬浮默认期望高度（完整容纳搜滤胶囊与 3×2 六卡网格及底栏），默认 656。 */
	PreferredHeight int
	/** 居中悬浮最小/最大宽度限制。 */
	MinWidth int
	MaxWidth int
	/** 居中悬浮最小/最大高度限制。 */
	MinHeight int
	MaxHeight int

	/** 左右吸附默认宽度与可调上下限。 */
	DefaultSideWidth int
	MinSideWidth     int
	MaxSideWidth     int
	/** 左右吸附上下呼吸边距与贴边呼吸内缩。 */
	SideVerticalMargin int
	SideEdgeInset      int

	/** 上下吸附默认高度与可调上下限。 */
	DefaultHorizontalHeight int
	MinHorizontalHeight     int
	MaxHorizontalHeight     int
	/** 上下吸附左右呼吸边距与贴边呼吸内缩。 */
	HorizontalSideMargin int
	HorizontalEdgeInset  int
}

/**
 * 返回符合 AmberClipper 规格的默认吸附配置。
 * @returns {DockConfig} 默认配置结构体。
 */
func DefaultDockConfig() DockConfig {
	return DockConfig{
		SnapThreshold:           DefaultSnapThreshold,
		DetachThreshold:         DefaultDetachThreshold,
		CenterWidthRatio:        DefaultCenterWidthRatio,
		CenterHeightRatio:       DefaultCenterHeightRatio,
		PreferredWidth:          DefaultCenterPreferredWidth,
		PreferredHeight:         DefaultCenterPreferredHeight,
		MinWidth:                DefaultCenterMinWidth,
		MaxWidth:                DefaultCenterMaxWidth,
		MinHeight:               DefaultCenterMinHeight,
		MaxHeight:               DefaultCenterMaxHeight,
		DefaultSideWidth:        DefaultSideWidth,
		MinSideWidth:            DefaultSideMinWidth,
		MaxSideWidth:            DefaultSideMaxWidth,
		SideVerticalMargin:      DefaultSideMargin,
		SideEdgeInset:           DefaultSideEdgeInset,
		DefaultHorizontalHeight: DefaultHorizontalHeight,
		MinHorizontalHeight:     DefaultHorizontalMinH,
		MaxHorizontalHeight:     DefaultHorizontalMaxH,
		HorizontalSideMargin:    DefaultHorizontalMargin,
		HorizontalEdgeInset:     DefaultHorizontalEdgeGap,
	}
}

/**
 * 补全配置中的零值或越界参数。
 * @param {DockConfig} cfg 调用方传入的配置。
 * @returns {DockConfig} 规范化后的安全配置。
 */
func normalizeDockConfig(cfg DockConfig) DockConfig {
	def := DefaultDockConfig()
	if cfg.SnapThreshold <= 0 {
		cfg.SnapThreshold = def.SnapThreshold
	}
	if cfg.DetachThreshold <= 0 {
		cfg.DetachThreshold = def.DetachThreshold
	}
	if cfg.CenterWidthRatio <= 0 || cfg.CenterWidthRatio > 1 {
		cfg.CenterWidthRatio = def.CenterWidthRatio
	}
	if cfg.CenterHeightRatio <= 0 || cfg.CenterHeightRatio > 1 {
		cfg.CenterHeightRatio = def.CenterHeightRatio
	}
	if cfg.PreferredWidth <= 0 {
		cfg.PreferredWidth = def.PreferredWidth
	}
	if cfg.PreferredHeight <= 0 {
		cfg.PreferredHeight = def.PreferredHeight
	}
	if cfg.MinWidth <= 0 {
		cfg.MinWidth = def.MinWidth
	}
	if cfg.MaxWidth <= 0 {
		cfg.MaxWidth = def.MaxWidth
	}
	if cfg.MaxWidth < cfg.MinWidth {
		cfg.MaxWidth = cfg.MinWidth
	}
	if cfg.MinHeight <= 0 {
		cfg.MinHeight = def.MinHeight
	}
	if cfg.MaxHeight <= 0 {
		cfg.MaxHeight = def.MaxHeight
	}
	if cfg.MaxHeight < cfg.MinHeight {
		cfg.MaxHeight = cfg.MinHeight
	}
	if cfg.DefaultSideWidth <= 0 {
		cfg.DefaultSideWidth = def.DefaultSideWidth
	}
	if cfg.MinSideWidth <= 0 {
		cfg.MinSideWidth = def.MinSideWidth
	}
	if cfg.MaxSideWidth <= 0 {
		cfg.MaxSideWidth = def.MaxSideWidth
	}
	if cfg.MaxSideWidth < cfg.MinSideWidth {
		cfg.MaxSideWidth = cfg.MinSideWidth
	}
	if cfg.SideVerticalMargin < 0 {
		cfg.SideVerticalMargin = 0
	}
	if cfg.SideEdgeInset < 0 {
		cfg.SideEdgeInset = 0
	}
	if cfg.DefaultHorizontalHeight <= 0 {
		cfg.DefaultHorizontalHeight = def.DefaultHorizontalHeight
	}
	if cfg.MinHorizontalHeight <= 0 {
		cfg.MinHorizontalHeight = def.MinHorizontalHeight
	}
	if cfg.MaxHorizontalHeight <= 0 {
		cfg.MaxHorizontalHeight = def.MaxHorizontalHeight
	}
	if cfg.MaxHorizontalHeight < cfg.MinHorizontalHeight {
		cfg.MaxHorizontalHeight = cfg.MinHorizontalHeight
	}
	if cfg.HorizontalSideMargin < 0 {
		cfg.HorizontalSideMargin = 0
	}
	if cfg.HorizontalEdgeInset < 0 {
		cfg.HorizontalEdgeInset = 0
	}
	return cfg
}

/**
 * 剪贴板主面板居中悬浮与四边吸附状态机。
 * 负责计算居中尺寸、检测 24px 边缘吸附热区、管理 32px 脱离恢复、
 * 切换对应内部布局以及处理多屏切换与外接屏断开越界复位。
 */
type DockStateMachine struct {
	cfg                DockConfig
	screens            []ScreenInfo
	edge               DockEdge
	displayID          int64
	bounds             Rect
	floatingWidth      int
	floatingHeight     int
	hasCustomFloatSize bool
	sideWidth          int
	horizontalHeight   int
	preview            SnapPreview
	autoSnapEnabled    bool
}

/**
 * 创建新的窗口吸附状态机，并默认初始化为主屏居中悬浮态。
 * @param {DockConfig} cfg 吸附阈值与尺寸约束配置。
 * @param {[]ScreenInfo} screens 当前连接的显示器列表。
 * @returns {*DockStateMachine} 初始化完成的状态机实例。
 */
func NewDockStateMachine(cfg DockConfig, screens []ScreenInfo) *DockStateMachine {
	c := normalizeDockConfig(cfg)
	m := &DockStateMachine{
		cfg:              c,
		edge:             DockCenter,
		sideWidth:        clampInt(c.DefaultSideWidth, c.MinSideWidth, c.MaxSideWidth),
		horizontalHeight: clampInt(c.DefaultHorizontalHeight, c.MinHorizontalHeight, c.MaxHorizontalHeight),
		autoSnapEnabled:  true,
	}
	m.screens = cloneScreens(screens)
	if primary, ok := m.primaryScreen(); ok {
		b := m.DefaultCenteredBounds(primary)
		m.displayID = primary.DisplayID
		m.bounds = b
		m.floatingWidth = b.Width
		m.floatingHeight = b.Height
	}
	return m
}

/**
 * 返回当前配置副本。
 * @returns {DockConfig} 生效的配置参数。
 */
func (m *DockStateMachine) Config() DockConfig {
	return m.cfg
}

/**
 * 设置是否启用边缘自动吸附（对应偏好设置中的“边缘自动吸附开关”）。
 * @param {bool} enabled true 启用四边拖动吸附，false 禁用自动吸附。
 */
func (m *DockStateMachine) SetAutoSnapEnabled(enabled bool) {
	m.autoSnapEnabled = enabled
	if !enabled {
		m.preview = SnapPreview{}
	}
}

/**
 * 查询是否已启用边缘自动吸附。
 * @returns {bool} 启用状态。
 */
func (m *DockStateMachine) AutoSnapEnabled() bool {
	return m.autoSnapEnabled
}

/**
 * 返回当前窗口状态快照。
 * @returns {DockSnapshot} 包含停靠边、坐标、记忆尺寸与布局模式的快照。
 */
func (m *DockStateMachine) State() DockSnapshot {
	return DockSnapshot{
		Edge:             m.edge,
		DisplayID:        m.displayID,
		Bounds:           m.bounds,
		FloatingWidth:    m.floatingWidth,
		FloatingHeight:   m.floatingHeight,
		SideWidth:        m.sideWidth,
		HorizontalHeight: m.horizontalHeight,
		LayoutMode:       LayoutModeForEdge(m.edge),
	}
}

/**
 * 返回当前吸附预览状态。
 * @returns {SnapPreview} 吸附预览框描述。
 */
func (m *DockStateMachine) Preview() SnapPreview {
	return m.preview
}

/**
 * 返回当前停靠边。
 * @returns {DockEdge} 当前停靠状态。
 */
func (m *DockStateMachine) Edge() DockEdge {
	return m.edge
}

/**
 * 返回当前内部排版模式。
 * @returns {PanelLayoutMode} 卡片排版模式。
 */
func (m *DockStateMachine) LayoutMode() PanelLayoutMode {
	return LayoutModeForEdge(m.edge)
}

/**
 * 返回当前窗口边界。
 * @returns {Rect} 当前逻辑坐标与尺寸。
 */
func (m *DockStateMachine) Bounds() Rect {
	return m.bounds
}

/**
 * 返回当前所在显示器 ID。
 * @returns {int64} 显示器 ID。
 */
func (m *DockStateMachine) DisplayID() int64 {
	return m.displayID
}

/**
 * 返回当前停靠状态下适用的最小/最大窗口尺寸限制，供原生窗口约束使用。
 * @returns {minW, minH, maxW, maxH int} 逻辑像素约束，0 表示不限上限。
 */
func (m *DockStateMachine) SizeLimits() (minW, minH, maxW, maxH int) {
	switch m.edge {
	case DockLeft, DockRight:
		return m.cfg.MinSideWidth, m.cfg.MinHorizontalHeight, m.cfg.MaxSideWidth, 0
	case DockTop, DockBottom:
		return m.cfg.MinWidth, m.cfg.MinHorizontalHeight, 0, m.cfg.MaxHorizontalHeight
	default:
		return m.cfg.MinWidth, m.cfg.MinHeight, m.cfg.MaxWidth, m.cfg.MaxHeight
	}
}

/**
 * 按当前屏幕可见工作区计算默认居中悬浮矩形（不采纳用户自定义浮动尺寸）。
 * 宽度取可见区比例与默认期望宽度（944px）之较大值并受 MinWidth/MaxWidth 约束，
 * 高度取可见区比例与默认期望高度（656px）之较大值并受 MinHeight/MaxHeight 约束；
 * 若屏幕可见区小于期望尺寸，则安全收缩至可见区以内。
 * @param {ScreenInfo} screen 目标显示器信息。
 * @returns {Rect} 居中悬浮矩形。
 */
func (m *DockStateMachine) DefaultCenteredBounds(screen ScreenInfo) Rect {
	wa := screen.WorkArea()
	if wa.Empty() {
		return Rect{X: 0, Y: 0, Width: m.cfg.PreferredWidth, Height: m.cfg.PreferredHeight}
	}
	rawW := maxInt(int(math.Round(float64(wa.Width)*m.cfg.CenterWidthRatio)), m.cfg.PreferredWidth)
	rawH := maxInt(int(math.Round(float64(wa.Height)*m.cfg.CenterHeightRatio)), m.cfg.PreferredHeight)

	w := clampToWorkArea(rawW, m.cfg.MinWidth, m.cfg.MaxWidth, wa.Width)
	h := clampToWorkArea(rawH, m.cfg.MinHeight, m.cfg.MaxHeight, wa.Height)

	return Rect{
		X:      wa.X + (wa.Width-w)/2,
		Y:      wa.Y + (wa.Height-h)/2,
		Width:  w,
		Height: h,
	}
}

/**
 * 计算目标屏幕的居中悬浮矩形：若用户曾自定义悬浮尺寸则优先沿用并受限于该屏可见工作区。
 * @param {ScreenInfo} screen 目标显示器信息。
 * @returns {Rect} 居中悬浮矩形。
 */
func (m *DockStateMachine) CenteredBounds(screen ScreenInfo) Rect {
	if !m.hasCustomFloatSize || m.floatingWidth <= 0 || m.floatingHeight <= 0 {
		return m.DefaultCenteredBounds(screen)
	}
	wa := screen.WorkArea()
	if wa.Empty() {
		return Rect{Width: m.floatingWidth, Height: m.floatingHeight}
	}
	w := clampToWorkArea(m.floatingWidth, m.cfg.MinWidth, m.cfg.MaxWidth, wa.Width)
	h := clampToWorkArea(m.floatingHeight, m.cfg.MinHeight, m.cfg.MaxHeight, wa.Height)
	return Rect{
		X:      wa.X + (wa.Width-w)/2,
		Y:      wa.Y + (wa.Height-h)/2,
		Width:  w,
		Height: h,
	}
}

/**
 * 计算指定屏幕与停靠边对应的目标窗口矩形。
 * @param {ScreenInfo} screen 目标显示器。
 * @param {DockEdge} edge 目标停靠边。
 * @returns {Rect} 目标停靠矩形。
 */
func (m *DockStateMachine) DockedBounds(screen ScreenInfo, edge DockEdge) Rect {
	wa := screen.WorkArea()
	if wa.Empty() {
		return m.CenteredBounds(screen)
	}
	switch edge {
	case DockLeft:
		inset := safeInset(m.cfg.SideEdgeInset, wa.Width)
		vMargin := safeInset(m.cfg.SideVerticalMargin, wa.Height)
		maxAvailW := maxInt(1, wa.Width-inset*2)
		w := clampToWorkArea(m.sideWidth, m.cfg.MinSideWidth, m.cfg.MaxSideWidth, maxAvailW)
		h := maxInt(1, wa.Height-vMargin*2)
		return Rect{
			X:      wa.X + inset,
			Y:      wa.Y + vMargin,
			Width:  w,
			Height: h,
		}
	case DockRight:
		inset := safeInset(m.cfg.SideEdgeInset, wa.Width)
		vMargin := safeInset(m.cfg.SideVerticalMargin, wa.Height)
		maxAvailW := maxInt(1, wa.Width-inset*2)
		w := clampToWorkArea(m.sideWidth, m.cfg.MinSideWidth, m.cfg.MaxSideWidth, maxAvailW)
		h := maxInt(1, wa.Height-vMargin*2)
		return Rect{
			X:      wa.Right() - inset - w,
			Y:      wa.Y + vMargin,
			Width:  w,
			Height: h,
		}
	case DockTop:
		inset := safeInset(m.cfg.HorizontalEdgeInset, wa.Height)
		hMargin := safeInset(m.cfg.HorizontalSideMargin, wa.Width)
		maxAvailH := maxInt(1, wa.Height-inset*2)
		h := clampToWorkArea(m.horizontalHeight, m.cfg.MinHorizontalHeight, m.cfg.MaxHorizontalHeight, maxAvailH)
		w := maxInt(1, wa.Width-hMargin*2)
		return Rect{
			X:      wa.X + hMargin,
			Y:      wa.Y + inset,
			Width:  w,
			Height: h,
		}
	case DockBottom:
		inset := safeInset(m.cfg.HorizontalEdgeInset, wa.Height)
		hMargin := safeInset(m.cfg.HorizontalSideMargin, wa.Width)
		maxAvailH := maxInt(1, wa.Height-inset*2)
		h := clampToWorkArea(m.horizontalHeight, m.cfg.MinHorizontalHeight, m.cfg.MaxHorizontalHeight, maxAvailH)
		w := maxInt(1, wa.Width-hMargin*2)
		return Rect{
			X:      wa.X + hMargin,
			Y:      wa.Bottom() - inset - h,
			Width:  w,
			Height: h,
		}
	default:
		return m.CenteredBounds(screen)
	}
}

/**
 * 检测给定拖动矩形与可选光标位置是否落入当前目标屏的四边 24px 吸附热区。
 * 当窗口同时靠近相邻两条边（例如屏幕角落）时，优先选择距离更近的一条边。
 * @param {Rect} dragBounds 当前拖动中的窗口矩形。
 * @param {*Point} cursor 当前光标坐标（可为 nil，为 nil 时按最大重叠屏判定）。
 * @returns {SnapPreview} 吸附预览信息；未触发热区时 Active 为 false。
 */
func (m *DockStateMachine) DetectSnap(dragBounds Rect, cursor *Point) SnapPreview {
	if !m.autoSnapEnabled {
		return SnapPreview{}
	}
	screen, ok := m.resolveScreen(dragBounds, cursor)
	if !ok {
		return SnapPreview{}
	}
	wa := screen.WorkArea()
	if wa.Empty() {
		return SnapPreview{}
	}

	type edgeCandidate struct {
		edge DockEdge
		dist int
	}
	// 各边距离：<= SnapThreshold 即命中热区（拖出边界形成负值同样视为紧贴该边）。
	candidates := []edgeCandidate{
		{edge: DockLeft, dist: dragBounds.X - wa.X},
		{edge: DockRight, dist: wa.Right() - dragBounds.Right()},
		{edge: DockTop, dist: dragBounds.Y - wa.Y},
		{edge: DockBottom, dist: wa.Bottom() - dragBounds.Bottom()},
	}

	bestEdge := DockEdge("")
	bestScore := math.MaxInt
	for _, c := range candidates {
		if c.dist <= m.cfg.SnapThreshold {
			score := c.dist
			if score < 0 {
				// 略微拖过边缘时优先紧贴该边，但避免极端负值干扰。
				score = 0
			}
			if bestEdge == "" || score < bestScore {
				bestEdge = c.edge
				bestScore = score
			}
		}
	}

	if bestEdge == "" {
		return SnapPreview{}
	}

	return SnapPreview{
		Active:       true,
		Edge:         bestEdge,
		DisplayID:    screen.DisplayID,
		TargetBounds: m.DockedBounds(screen, bestEdge),
		LayoutMode:   LayoutModeForEdge(bestEdge),
	}
}

/**
 * 处理窗口拖动过程中的实时位置更新。
 * 1. 若当前处于贴边吸附态，检测是否向屏幕中央拖离超过 DetachThreshold（32px）或跨入其他屏幕；
 *    超过阈值时立即解除吸附并恢复记忆的悬浮尺寸。
 * 2. 若处于居中悬浮态（含刚解除吸附），计算是否命中四边 24px 吸附热区并更新 SnapPreview。
 * @param {Rect} dragBounds 拖动过程中的实时窗口边界。
 * @param {*Point} cursor 当前光标坐标（可为 nil）。
 * @returns {SnapPreview, bool} 返回最新吸附预览与本次移动是否触发了解除吸附。
 */
func (m *DockStateMachine) OnDragMove(dragBounds Rect, cursor *Point) (SnapPreview, bool) {
	detached := false
	targetScreen, hasTarget := m.resolveScreen(dragBounds, cursor)

	if m.edge.IsDocked() {
		curScreen, hasCur := m.screenByID(m.displayID)
		if !hasCur && hasTarget {
			curScreen = targetScreen
			hasCur = true
		}

		// 跨屏拖动或向内拖离超过 32px 时解除吸附。
		movedToOtherScreen := hasTarget && hasCur && targetScreen.DisplayID != curScreen.DisplayID
		inwardDelta := 0
		if hasCur {
			inwardDelta = m.inwardDetachDistance(curScreen, m.edge, dragBounds)
		}

		if movedToOtherScreen || inwardDelta > m.cfg.DetachThreshold {
			detached = true
			m.edge = DockCenter
			if hasTarget {
				m.displayID = targetScreen.DisplayID
			}
			restored := m.restoredFloatingRect(dragBounds, targetScreen, hasTarget)
			m.bounds = restored
			// 解除吸附后立即检测新位置是否靠近目标屏某边缘。
			m.preview = m.DetectSnap(restored, cursor)
			return m.preview, detached
		}

		// 尚未超过脱离阈值：保持吸附态，不显示额外预览框。
		m.preview = SnapPreview{}
		return m.preview, false
	}

	// 悬浮态拖动：记录拖动位置并实时检测吸附热区。
	m.bounds = dragBounds
	if hasTarget {
		m.displayID = targetScreen.DisplayID
	}
	m.preview = m.DetectSnap(dragBounds, cursor)
	return m.preview, false
}

/**
 * 处理窗口拖动结束（鼠标松手）事件。
 * 若命中吸附预览则贴边停靠并切换内部排版模式；否则停留在当前屏幕悬浮态并记忆悬浮尺寸。
 * @param {Rect} dragBounds 松手时的窗口边界。
 * @param {*Point} cursor 松手时的光标坐标（可为 nil）。
 * @returns {DockSnapshot} 提交后的最终状态快照。
 */
func (m *DockStateMachine) OnDragEnd(dragBounds Rect, cursor *Point) DockSnapshot {
	// 若仍处于已吸附态且未拖离超过阈值，平滑吸附回原边位置。
	if m.edge.IsDocked() {
		curScreen, hasCur := m.screenByID(m.displayID)
		targetScreen, hasTarget := m.resolveScreen(dragBounds, cursor)
		movedToOther := hasTarget && hasCur && targetScreen.DisplayID != curScreen.DisplayID
		inwardDelta := 0
		if hasCur {
			inwardDelta = m.inwardDetachDistance(curScreen, m.edge, dragBounds)
		}
		if !movedToOther && inwardDelta <= m.cfg.DetachThreshold && hasCur {
			m.bounds = m.DockedBounds(curScreen, m.edge)
			m.preview = SnapPreview{}
			return m.State()
		}
		// 若松手时刚好越过脱离阈值，先执行脱离恢复再做吸附判定。
		m.edge = DockCenter
		dragBounds = m.restoredFloatingRect(dragBounds, targetScreen, hasTarget)
	}

	preview := m.DetectSnap(dragBounds, cursor)
	if preview.Active {
		m.edge = preview.Edge
		m.displayID = preview.DisplayID
		m.bounds = preview.TargetBounds
		m.preview = SnapPreview{}
		return m.State()
	}

	screen, ok := m.resolveScreen(dragBounds, cursor)
	if ok {
		m.displayID = screen.DisplayID
		m.bounds = clampFloatingIntoWorkArea(dragBounds, screen.WorkArea(), m.cfg)
	} else {
		m.bounds = dragBounds
	}
	m.edge = DockCenter
	if m.bounds.Width > 0 && m.bounds.Height > 0 {
		m.floatingWidth = m.bounds.Width
		m.floatingHeight = m.bounds.Height
	}
	m.preview = SnapPreview{}
	return m.State()
}

/**
 * 主动将窗口切换至指定停靠边（如通过快捷动作或菜单切换）。
 * @param {DockEdge} edge 目标停靠边。
 * @param {int64} displayID 目标显示器 ID；为 0 或未找到时沿用当前屏或主屏。
 * @returns {DockSnapshot} 切换后的状态快照。
 */
func (m *DockStateMachine) SnapToEdge(edge DockEdge, displayID int64) DockSnapshot {
	if !edge.Valid() {
		edge = DockCenter
	}
	screen, ok := m.screenByID(displayID)
	if !ok {
		screen, ok = m.screenByID(m.displayID)
	}
	if !ok {
		screen, ok = m.primaryScreen()
	}
	if !ok {
		m.edge = edge
		m.preview = SnapPreview{}
		return m.State()
	}

	m.edge = edge
	m.displayID = screen.DisplayID
	if edge == DockCenter {
		m.bounds = m.CenteredBounds(screen)
		m.floatingWidth = m.bounds.Width
		m.floatingHeight = m.bounds.Height
	} else {
		m.bounds = m.DockedBounds(screen, edge)
	}
	m.preview = SnapPreview{}
	return m.State()
}

/**
 * 处理用户拖动边缘缩放窗口后的新边界，更新对应形态的记忆尺寸并施加宽高约束。
 * @param {Rect} newBounds 缩放后的窗口边界。
 * @returns {DockSnapshot} 约束并持久化记忆尺寸后的状态快照。
 */
func (m *DockStateMachine) Resize(newBounds Rect) DockSnapshot {
	screen, ok := m.screenByID(m.displayID)
	if !ok {
		screen, ok = m.primaryScreen()
	}
	if !ok {
		m.bounds = newBounds
		return m.State()
	}

	wa := screen.WorkArea()
	switch m.edge {
	case DockLeft, DockRight:
		maxAvailW := maxInt(1, wa.Width-safeInset(m.cfg.SideEdgeInset, wa.Width)*2)
		m.sideWidth = clampToWorkArea(newBounds.Width, m.cfg.MinSideWidth, m.cfg.MaxSideWidth, maxAvailW)
		m.bounds = m.DockedBounds(screen, m.edge)
	case DockTop, DockBottom:
		maxAvailH := maxInt(1, wa.Height-safeInset(m.cfg.HorizontalEdgeInset, wa.Height)*2)
		m.horizontalHeight = clampToWorkArea(newBounds.Height, m.cfg.MinHorizontalHeight, m.cfg.MaxHorizontalHeight, maxAvailH)
		m.bounds = m.DockedBounds(screen, m.edge)
	default:
		w := clampToWorkArea(newBounds.Width, m.cfg.MinWidth, m.cfg.MaxWidth, wa.Width)
		h := clampToWorkArea(newBounds.Height, m.cfg.MinHeight, m.cfg.MaxHeight, wa.Height)
		adjusted := Rect{
			X:      newBounds.X,
			Y:      newBounds.Y,
			Width:  w,
			Height: h,
		}
		m.bounds = clampFloatingIntoWorkArea(adjusted, wa, m.cfg)
		m.floatingWidth = m.bounds.Width
		m.floatingHeight = m.bounds.Height
		m.hasCustomFloatSize = true
	}
	m.preview = SnapPreview{}
	return m.State()
}

/**
 * 一键复位居中（双击拖拽区空白处或按 ⌘\ 触发）。
 * 始终在光标所在屏（若未传入光标则在当前屏或主屏）恢复默认居中尺寸与 grid_3x2 布局。
 * @param {*Point} cursor 当前光标坐标（可为 nil）。
 * @returns {DockSnapshot} 复位后的状态快照。
 */
func (m *DockStateMachine) ResetToCenter(cursor *Point) DockSnapshot {
	var (
		screen ScreenInfo
		ok     bool
	)
	if cursor != nil {
		screen, ok = m.screenForPoint(*cursor)
	}
	if !ok {
		screen, ok = m.screenByID(m.displayID)
	}
	if !ok {
		screen, ok = m.primaryScreen()
	}

	m.edge = DockCenter
	m.hasCustomFloatSize = false
	m.preview = SnapPreview{}
	if ok {
		m.displayID = screen.DisplayID
		m.bounds = m.DefaultCenteredBounds(screen)
		m.floatingWidth = m.bounds.Width
		m.floatingHeight = m.bounds.Height
	}
	return m.State()
}

/**
 * 按光标所在屏幕准备呼出位置。
 * 当光标切换至另一块屏幕时，若 followCursor 为 true，自动跟随至目标屏并保留当前停靠形态。
 * @param {Point} cursor 当前光标屏幕坐标。
 * @param {bool} followCursor 是否允许跟随光标跨屏呼出。
 * @returns {DockSnapshot} 呼出前的最新状态快照。
 */
func (m *DockStateMachine) PrepareShowAtCursor(cursor Point, followCursor bool) DockSnapshot {
	if !followCursor {
		return m.State()
	}
	target, ok := m.screenForPoint(cursor)
	if !ok {
		return m.State()
	}
	if target.DisplayID == m.displayID {
		return m.State()
	}
	m.displayID = target.DisplayID
	if m.edge.IsDocked() {
		m.bounds = m.DockedBounds(target, m.edge)
	} else {
		m.bounds = m.CenteredBounds(target)
		m.floatingWidth = m.bounds.Width
		m.floatingHeight = m.bounds.Height
	}
	m.preview = SnapPreview{}
	return m.State()
}

/**
 * 同步最新显示器列表并执行多屏切换与外接屏断开越界容错。
 * 当目标显示器已断开，或记忆的窗口坐标完全超出所有可用屏幕工作区时，自动平滑复位至主屏居中。
 * @param {[]ScreenInfo} screens 最新连接的显示器集合。
 * @returns {DockSnapshot, bool} 返回校准后的状态快照以及本次是否发生了位置或形态修复。
 */
func (m *DockStateMachine) ReconcileScreens(screens []ScreenInfo) (DockSnapshot, bool) {
	m.screens = cloneScreens(screens)
	m.preview = SnapPreview{}

	primary, hasPrimary := m.primaryScreen()
	if !hasPrimary {
		return m.State(), false
	}

	oldEdge := m.edge
	oldDisplay := m.displayID
	oldBounds := m.bounds

	// 检查当前窗口矩形是否与任一可用屏存在有效交集。
	intersectsAny := false
	for _, s := range m.screens {
		if m.bounds.IntersectArea(s.WorkArea()) > 0 {
			intersectsAny = true
			break
		}
	}

	curScreen, hasCur := m.screenByID(m.displayID)

	// 情况 1：记忆的目标屏已断开，或当前坐标超出所有可用屏幕 -> 复位至主屏居中。
	if !hasCur || !intersectsAny {
		m.edge = DockCenter
		m.displayID = primary.DisplayID
		m.hasCustomFloatSize = false
		m.bounds = m.DefaultCenteredBounds(primary)
		m.floatingWidth = m.bounds.Width
		m.floatingHeight = m.bounds.Height
		changed := m.edge != oldEdge || m.displayID != oldDisplay || m.bounds != oldBounds
		return m.State(), changed
	}

	// 情况 2：目标屏仍在且为吸附态 -> 按新工作区重算贴边边界（应对分辨率或程序坞高度变化）。
	if m.edge.IsDocked() {
		m.bounds = m.DockedBounds(curScreen, m.edge)
		changed := m.bounds != oldBounds
		return m.State(), changed
	}

	// 情况 3：目标屏仍在且为居中悬浮态 -> 若窗口在分辨率缩小后越出工作区，拉回安全可见范围。
	wa := curScreen.WorkArea()
	clamped := clampFloatingIntoWorkArea(m.bounds, wa, m.cfg)
	if clamped.Width > wa.Width || clamped.Height > wa.Height {
		clamped = m.CenteredBounds(curScreen)
	}
	m.bounds = clamped
	m.floatingWidth = m.bounds.Width
	m.floatingHeight = m.bounds.Height
	changed := m.bounds != oldBounds
	return m.State(), changed
}

/**
 * 从持久化快照恢复状态机，并立即针对当前屏幕集合做越界容错校验。
 * @param {DockSnapshot} snap 持久化的窗口状态快照。
 * @returns {DockSnapshot, bool} 返回恢复后的快照及是否触发了容错复位。
 */
func (m *DockStateMachine) RestoreSnapshot(snap DockSnapshot) (DockSnapshot, bool) {
	if snap.Edge.Valid() {
		m.edge = snap.Edge
	} else {
		m.edge = DockCenter
	}
	m.displayID = snap.DisplayID
	m.bounds = snap.Bounds
	if snap.FloatingWidth > 0 && snap.FloatingHeight > 0 {
		m.floatingWidth = snap.FloatingWidth
		m.floatingHeight = snap.FloatingHeight
		m.hasCustomFloatSize = true
	}
	if snap.SideWidth > 0 {
		m.sideWidth = clampInt(snap.SideWidth, m.cfg.MinSideWidth, m.cfg.MaxSideWidth)
	}
	if snap.HorizontalHeight > 0 {
		m.horizontalHeight = clampInt(snap.HorizontalHeight, m.cfg.MinHorizontalHeight, m.cfg.MaxHorizontalHeight)
	}
	return m.ReconcileScreens(m.screens)
}

/**
 * 计算窗口从已吸附锚点向屏幕中央方向拖离的距离。
 * @param {ScreenInfo} screen 当前停靠屏。
 * @param {DockEdge} edge 当前停靠边。
 * @param {Rect} dragBounds 实时拖动矩形。
 * @returns {int} 向内拖离像素值（<= 0 表示未向内拖离）。
 */
func (m *DockStateMachine) inwardDetachDistance(screen ScreenInfo, edge DockEdge, dragBounds Rect) int {
	anchor := m.DockedBounds(screen, edge)
	switch edge {
	case DockLeft:
		return dragBounds.X - anchor.X
	case DockRight:
		return anchor.Right() - dragBounds.Right()
	case DockTop:
		return dragBounds.Y - anchor.Y
	case DockBottom:
		return anchor.Bottom() - dragBounds.Bottom()
	default:
		return 0
	}
}

/**
 * 在解除贴边吸附时，将窗口恢复为记忆的悬浮尺寸，并锚定于当前拖动位置附近，避免窗口跳变。
 * @param {Rect} dragBounds 触发脱离瞬间的窗口矩形。
 * @param {ScreenInfo} targetScreen 目标屏幕。
 * @param {bool} hasTarget 目标屏幕是否有效。
 * @returns {Rect} 恢复悬浮尺寸后的窗口矩形。
 */
func (m *DockStateMachine) restoredFloatingRect(dragBounds Rect, targetScreen ScreenInfo, hasTarget bool) Rect {
	w := m.floatingWidth
	h := m.floatingHeight
	if hasTarget {
		def := m.DefaultCenteredBounds(targetScreen)
		wa := targetScreen.WorkArea()
		if w <= 0 {
			w = def.Width
		}
		if h <= 0 {
			h = def.Height
		}
		w = clampToWorkArea(w, m.cfg.MinWidth, m.cfg.MaxWidth, wa.Width)
		h = clampToWorkArea(h, m.cfg.MinHeight, m.cfg.MaxHeight, wa.Height)
	} else {
		if w <= 0 {
			w = m.cfg.MinWidth
		}
		if h <= 0 {
			h = m.cfg.MinHeight
		}
	}

	// 以拖动矩形的顶部水平中心为锚点还原尺寸，贴合用户按住顶部拖拽栏拖出的直觉。
	centerX := dragBounds.X + dragBounds.Width/2
	return Rect{
		X:      centerX - w/2,
		Y:      dragBounds.Y,
		Width:  w,
		Height: h,
	}
}

/**
 * 根据可选光标坐标或窗口矩形解析目标显示器。
 * @param {Rect} bounds 窗口矩形。
 * @param {*Point} cursor 光标坐标（可为 nil）。
 * @returns {ScreenInfo, bool} 匹配的显示器及是否存在。
 */
func (m *DockStateMachine) resolveScreen(bounds Rect, cursor *Point) (ScreenInfo, bool) {
	if cursor != nil {
		if s, ok := m.screenForPoint(*cursor); ok {
			return s, true
		}
	}
	if s, ok := m.screenForRect(bounds); ok {
		return s, true
	}
	return m.primaryScreen()
}

/**
 * 查找包含或距离指定屏幕坐标点最近的显示器。
 * @param {Point} p 屏幕坐标点。
 * @returns {ScreenInfo, bool} 命中的显示器。
 */
func (m *DockStateMachine) screenForPoint(p Point) (ScreenInfo, bool) {
	if len(m.screens) == 0 {
		return ScreenInfo{}, false
	}
	for _, s := range m.screens {
		if s.Bounds.ContainsPoint(p) || s.WorkArea().ContainsPoint(p) {
			return s, true
		}
	}
	best := m.screens[0]
	bestDist := math.MaxFloat64
	for _, s := range m.screens {
		b := s.WorkArea()
		if !s.Bounds.Empty() {
			b = s.Bounds
		}
		dx := math.Max(math.Max(float64(b.X-p.X), 0), float64(p.X-b.Right()))
		dy := math.Max(math.Max(float64(b.Y-p.Y), 0), float64(p.Y-b.Bottom()))
		d := dx*dx + dy*dy
		if d < bestDist {
			bestDist = d
			best = s
		}
	}
	return best, true
}

/**
 * 查找与给定矩形交集面积最大的显示器；若均无交集则按矩形中心点就近匹配。
 * @param {Rect} r 窗口矩形。
 * @returns {ScreenInfo, bool} 命中的显示器。
 */
func (m *DockStateMachine) screenForRect(r Rect) (ScreenInfo, bool) {
	if len(m.screens) == 0 {
		return ScreenInfo{}, false
	}
	bestIdx := -1
	bestArea := 0
	for i, s := range m.screens {
		area := r.IntersectArea(s.WorkArea())
		if area == 0 && !s.Bounds.Empty() {
			area = r.IntersectArea(s.Bounds)
		}
		if area > bestArea {
			bestArea = area
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return m.screens[bestIdx], true
	}
	return m.screenForPoint(r.Center())
}

/**
 * 按显示器 ID 查找屏幕信息。
 * @param {int64} id 显示器 ID。
 * @returns {ScreenInfo, bool} 匹配结果。
 */
func (m *DockStateMachine) screenByID(id int64) (ScreenInfo, bool) {
	if id == 0 {
		return ScreenInfo{}, false
	}
	for _, s := range m.screens {
		if s.DisplayID == id {
			return s, true
		}
	}
	return ScreenInfo{}, false
}

/**
 * 返回主显示器；若列表均未标记主屏则回退为第一块屏幕。
 * @returns {ScreenInfo, bool} 主屏信息。
 */
func (m *DockStateMachine) primaryScreen() (ScreenInfo, bool) {
	if len(m.screens) == 0 {
		return ScreenInfo{}, false
	}
	for _, s := range m.screens {
		if s.IsPrimary {
			return s, true
		}
	}
	return m.screens[0], true
}

/**
 * 复制显示器切片以隔离外部修改。
 * @param {[]ScreenInfo} in 输入切片。
 * @returns {[]ScreenInfo} 深拷贝结果。
 */
func cloneScreens(in []ScreenInfo) []ScreenInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]ScreenInfo, len(in))
	copy(out, in)
	return out
}

/**
 * 将悬浮窗口位置约束在可见工作区内，保证窗口尺寸不超屏且顶部拖拽栏始终可见。
 * @param {Rect} r 原始窗口矩形。
 * @param {Rect} wa 屏幕可见工作区。
 * @param {DockConfig} cfg 吸附配置。
 * @returns {Rect} 约束后的安全矩形。
 */
func clampFloatingIntoWorkArea(r Rect, wa Rect, cfg DockConfig) Rect {
	if wa.Empty() {
		return r
	}
	w := clampToWorkArea(r.Width, cfg.MinWidth, cfg.MaxWidth, wa.Width)
	h := clampToWorkArea(r.Height, cfg.MinHeight, cfg.MaxHeight, wa.Height)
	x := clampInt(r.X, wa.X, maxInt(wa.X, wa.Right()-w))
	y := clampInt(r.Y, wa.Y, maxInt(wa.Y, wa.Bottom()-h))
	return Rect{X: x, Y: y, Width: w, Height: h}
}

/**
 * 在配置上下限与屏幕可用维度之间裁剪尺寸，确保小屏下不溢出屏幕。
 * @param {int} v 期望值。
 * @param {int} minV 配置最小值。
 * @param {int} maxV 配置最大值。
 * @param {int} avail 屏幕可用最大维度。
 * @returns {int} 裁剪后的安全尺寸。
 */
func clampToWorkArea(v, minV, maxV, avail int) int {
	if avail <= 0 {
		return clampInt(v, minV, maxV)
	}
	upper := minInt(maxV, avail)
	lower := minInt(minV, upper)
	return clampInt(v, lower, upper)
}

/**
 * 根据可用维度计算安全的呼吸边距，避免小屏幕下左右或上下边距之和吞没窗口空间。
 * @param {int} inset 期望边距。
 * @param {int} avail 可用总长度。
 * @returns {int} 安全边距。
 */
func safeInset(inset, avail int) int {
	if inset <= 0 || avail <= 0 {
		return 0
	}
	if inset*2 >= avail {
		return 0
	}
	return inset
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
