package capture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

var (
	/** ErrSessionClosed 表示截图交互会话已经关闭，不能继续执行取色或编辑提交。 */
	ErrSessionClosed = errors.New("capture: session is closed")
	/** ErrNoSelection 表示当前会话尚未确定有效选区，无法执行合成输出。 */
	ErrNoSelection = errors.New("capture: no active selection")
	/** ErrNoColorCommitter 表示会话未注入色值提交器，无法将取色结果写入剪贴板与资料库。 */
	ErrNoColorCommitter = errors.New("capture: color committer is nil")
)

/**
 * SessionPhase 表示交互式区域截图会话当前所处的生命周期阶段。
 */
type SessionPhase string

const (
	/** PhaseHover 表示遮罩已冻结并处于光标悬停吸附窗口与实时取色阶段。 */
	PhaseHover SessionPhase = "hover"
	/** PhaseDragging 表示用户正按住左键自由框选区域阶段。 */
	PhaseDragging SessionPhase = "dragging"
	/** PhaseEditing 表示选区已确定，可微调边缘、展示悬浮工具栏并执行矢量标注阶段。 */
	PhaseEditing SessionPhase = "editing"
	/** PhaseClosed 表示会话已完成输出、取色退出或按 Esc 取消关闭。 */
	PhaseClosed SessionPhase = "closed"
)

/**
 * ColorFormat 定义放大镜实时取色展示与按 Q 复制时的色值字符串格式（按 Shift 切换）。
 */
type ColorFormat string

const (
	/** ColorFormatHEX 表示大写十六进制色值格式（如 #D97706）。 */
	ColorFormatHEX ColorFormat = "hex"
	/** ColorFormatRGB 表示标准 CSS RGB 色值格式（如 rgb(217, 119, 6)）。 */
	ColorFormatRGB ColorFormat = "rgb"
)

/**
 * ColorCommitter 定义将采样色值写入系统剪贴板（含防回环）并存入剪贴板色值卡片的契约。
 */
type ColorCommitter interface {
	/** CommitPickedColor 将取色得到的色值字符串写入剪贴板并落库为标准 ContentTypeColor 卡片。 */
	CommitPickedColor(ctx context.Context, colorText string) (domain.ClipItem, error)
}

/**
 * MagnifierSample 封装放大镜在当前光标位置采样得到的坐标、像素色值与局部像素网格。
 */
type MagnifierSample struct {
	/** LogicalX 为光标全局逻辑水平坐标（pt）。 */
	LogicalX float64
	/** LogicalY 为光标全局逻辑垂直坐标（pt）。 */
	LogicalY float64
	/** PixelX 为目标显示器冻结帧内的物理像素水平坐标。 */
	PixelX int
	/** PixelY 为目标显示器冻结帧内的物理像素垂直坐标。 */
	PixelY int
	/** RGBA 为光标中心物理像素的非预乘 RGBA 色值。 */
	RGBA color.NRGBA
	/** HEX 为大写十六进制展示串（如 #D97706）。 */
	HEX string
	/** RGB 为标准 RGB 展示串（如 rgb(217, 119, 6)）。 */
	RGB string
	/** Formatted 为按当前 ColorFormat 选定的展示及复制字符串。 */
	Formatted string
	/** Format 为采样瞬间生效的色值格式。 */
	Format ColorFormat
	/** GridRadius 为放大镜采样半径（如 5 对应 11x11 网格）。 */
	GridRadius int
	/** GridSize 为放大镜网格边长（2*GridRadius + 1）。 */
	GridSize int
	/** Pixels 按行优先存储 GridSize * GridSize 个像素色值，越界像素以透明零值填充。 */
	Pixels []color.NRGBA
}

/**
 * DecodeCapturedFrame 将 maccapture.CapturedDisplay 解码为标准 *image.NRGBA 冻结帧。
 * 优先走零解码开销的 ImageRGBA 路径，若为空则自动回退解码 ImagePNG。
 * @param captured 原生或模拟捕获器返回的显示器帧数据。
 * @returns 标准 *image.NRGBA 图像指针与可能的错误。
 */
func DecodeCapturedFrame(captured maccapture.CapturedDisplay) (*image.NRGBA, error) {
	pw, ph := effectivePixelDimensions(captured.Display)
	if len(captured.ImageRGBA) > 0 && pw > 0 && ph > 0 {
		stride := captured.Stride
		if stride <= 0 {
			stride = pw * 4
		}
		if stride < pw*4 || len(captured.ImageRGBA) < stride*ph {
			return nil, fmt.Errorf("%w: captured RGBA buffer too small", domain.ErrInvalidArgument)
		}
		// 像素缓冲由原生桥接层为本次调用独立分配，直接接管即可，省去一次约 30 MB 的全屏拷贝。
		return &image.NRGBA{Pix: captured.ImageRGBA[:stride*ph], Stride: stride, Rect: image.Rect(0, 0, pw, ph)}, nil
	}

	if len(captured.ImagePNG) > 0 {
		decoded, err := png.Decode(bytes.NewReader(captured.ImagePNG))
		if err != nil {
			return nil, fmt.Errorf("%w: decode captured png: %v", domain.ErrInvalidArgument, err)
		}
		b := decoded.Bounds()
		dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(dst, dst.Bounds(), decoded, b.Min, draw.Src)
		return dst, nil
	}

	return nil, fmt.Errorf("%w: captured display frame has no pixel data", domain.ErrInvalidArgument)
}

/**
 * Session 封装单次交互式截图的完整状态机、冻结帧、窗口吸附、选区编辑、放大镜采样与矢量标注画布。
 */
type Session struct {
	mu                   sync.RWMutex
	phase                SessionPhase
	display              maccapture.DisplayInfo
	frame                *image.NRGBA
	windows              []maccapture.WindowInfo
	hoveredWindow        *maccapture.WindowInfo
	selection            domain.Rect
	hasSelection         bool
	dragAnchorX          float64
	dragAnchorY          float64
	colorFormat          ColorFormat
	windowMode           domain.WindowCaptureMode
	windowShadowFrame    *image.NRGBA
	windowShadowWindowID uint32
	beautify             domain.BeautifySettings
	sourceApp            string
	sourceBundleID       string
	canvas               *AnnotationCanvas
	committer            ColorCommitter
	capturedAt           time.Time
	/** awaitingFrame 表示遮罩已先行弹出，冻结帧仍在抓取途中。 */
	awaitingFrame bool
}

/**
 * NewSession 创建处于 PhaseHover 初始状态的交互式截图会话。
 * @param display 目标显示器元数据。
 * @param frame 已冻结的显示器物理像素帧。
 * @param windows 目标显示器上的可见窗口列表（按 ZOrder 排列）。
 * @param committer 可选的取色提交器（用于按 Q 或吸管工具直出色值卡片）。
 * @returns 初始化完成的 Session 指针。
 */
func NewSession(display maccapture.DisplayInfo, frame *image.NRGBA, windows []maccapture.WindowInfo, committer ColorCommitter) *Session {
	return &Session{
		phase:       PhaseHover,
		display:     display,
		frame:       frame,
		windows:     slices.Clone(windows),
		colorFormat: ColorFormatHEX,
		windowMode:  domain.WindowCaptureModeRect,
		beautify:    domain.DefaultBeautifySettings(),
		canvas:      NewAnnotationCanvas(),
		committer:   committer,
		capturedAt:  time.Now(),
	}
}

/**
 * newPendingSession 创建尚未拿到冻结帧的会话，供遮罩先行弹出。
 * @param display 目标显示器元数据。
 * @param committer 取色提交器。
 * @returns 等待 attachFrame 补齐画面的会话。
 */
func newPendingSession(display maccapture.DisplayInfo, committer ColorCommitter) *Session {
	s := NewSession(display, nil, nil, committer)
	s.awaitingFrame = true
	return s
}

/**
 * attachFrame 在抓帧完成后补齐冻结帧与窗口列表；会话已关闭时丢弃，避免占用大块像素内存。
 */
func (s *Session) attachFrame(display maccapture.DisplayInfo, frame *image.NRGBA, windows []maccapture.WindowInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == PhaseClosed {
		return ErrSessionClosed
	}
	s.display, s.frame, s.windows = display, frame, windows
	s.awaitingFrame = false
	s.capturedAt = time.Now()
	return nil
}

/**
 * AwaitingFrame 返回冻结帧是否仍在抓取途中；此时可以框选，但不能取色与合成输出。
 * @returns 等待冻结帧时返回 true。
 */
func (s *Session) AwaitingFrame() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.awaitingFrame
}

/**
 * Phase 返回当前会话生命周期阶段。
 * @returns 当前 SessionPhase。
 */
func (s *Session) Phase() SessionPhase {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.phase
}

/**
 * Display 返回会话绑定的目标显示器元数据。
 * @returns DisplayInfo 结构体。
 */
func (s *Session) Display() maccapture.DisplayInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.display
}

/**
 * Frame 返回会话持有的底层冻结帧像素图像（调用方应只读访问）。
 * @returns *image.NRGBA 指针。
 */
func (s *Session) Frame() *image.NRGBA {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.frame
}

/**
 * Windows 返回会话枚举到的可见窗口列表副本。
 * @returns WindowInfo 切片副本。
 */
func (s *Session) Windows() []maccapture.WindowInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.windows)
}

/**
 * Selection 返回当前已框选的全局逻辑选区矩形及是否有效。
 * @returns 选区矩形与是否已存在有效选区。
 */
func (s *Session) Selection() (domain.Rect, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.selection, s.hasSelection
}

/**
 * HoveredWindow 返回悬停阶段最近一次命中的顶层窗口副本及是否存在。
 * @returns 命中的 WindowInfo 及命中标志。
 */
func (s *Session) HoveredWindow() (maccapture.WindowInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.hoveredWindow == nil {
		return maccapture.WindowInfo{}, false
	}
	return *s.hoveredWindow, true
}

/**
 * Canvas 返回会话内置的 9 工具矢量标注画布实例。
 * @returns *AnnotationCanvas 指针。
 */
func (s *Session) Canvas() *AnnotationCanvas {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.canvas
}

/**
 * ColorFormat 返回当前放大镜取色展示格式（HEX 或 RGB）。
 * @returns 当前 ColorFormat。
 */
func (s *Session) ColorFormat() ColorFormat {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.colorFormat
}

/**
 * ToggleColorFormat 在 HEX 与 RGB 格式间切换（对应快捷键 Shift）并返回切换后的格式。
 * @returns 切换后的新 ColorFormat。
 */
func (s *Session) ToggleColorFormat() ColorFormat {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.colorFormat == ColorFormatHEX {
		s.colorFormat = ColorFormatRGB
	} else {
		s.colorFormat = ColorFormatHEX
	}
	return s.colorFormat
}

/**
 * WindowMode 返回当前窗口吸附捕获模式（矩形裁切或窗口透明阴影）。
 * @returns 当前 domain.WindowCaptureMode。
 */
func (s *Session) WindowMode() domain.WindowCaptureMode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.windowMode
}

/**
 * SetWindowMode 设置当前窗口捕获模式；传入非合法枚举时安全回退为矩形裁切。
 * @param mode 目标窗口捕获模式。
 */
func (s *Session) SetWindowMode(mode domain.WindowCaptureMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !mode.Valid() {
		mode = domain.WindowCaptureModeRect
	}
	s.windowMode = mode
	if mode != domain.WindowCaptureModeWindowShadow {
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
	}
}

/**
 * ToggleWindowShadowMode 在窗口吸附悬停态下按空格切换「矩形裁切」与「窗口透明阴影」模式。
 * 仅当处于 PhaseHover 且当前存在悬停吸附窗口时允许切换；其他状态下保持原模式并返回 false。
 * @returns 切换后的最新窗口捕获模式以及是否实际发生切换。
 */
func (s *Session) ToggleWindowShadowMode() (domain.WindowCaptureMode, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != PhaseHover || s.hoveredWindow == nil {
		return s.windowMode, false
	}
	if s.windowMode == domain.WindowCaptureModeWindowShadow {
		s.windowMode = domain.WindowCaptureModeRect
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
	} else {
		s.windowMode = domain.WindowCaptureModeWindowShadow
	}
	return s.windowMode, true
}

/**
 * SetWindowShadowCapture 绑定通过 CaptureWindowImage 捕获到的独立窗口透明阴影底图。
 * @param windowID 目标窗口 ID。
 * @param img 带原生透明圆角与阴影 Alpha 通道的窗口图像。
 */
func (s *Session) SetWindowShadowCapture(windowID uint32, img *image.NRGBA) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if img == nil || img.Bounds().Empty() {
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
		s.windowMode = domain.WindowCaptureModeRect
		return
	}
	s.windowShadowFrame = ImageToNRGBA(img)
	s.windowShadowWindowID = windowID
	s.windowMode = domain.WindowCaptureModeWindowShadow
}

/**
 * HasWindowShadowCapture 判断当前会话是否已加载独立的透明阴影窗口底图。
 * @returns 已加载且处于窗口透明阴影模式时返回 true。
 */
func (s *Session) HasWindowShadowCapture() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.windowMode == domain.WindowCaptureModeWindowShadow && s.windowShadowFrame != nil
}

/**
 * ClearWindowShadowCapture 清除独立窗口阴影底图并回退至标准矩形裁切模式。
 */
func (s *Session) ClearWindowShadowCapture() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.windowShadowFrame = nil
	s.windowShadowWindowID = 0
	s.windowMode = domain.WindowCaptureModeRect
}

/**
 * BeautifySettings 返回当前会话生效的本地截图美化配置。
 * @returns 当前 domain.BeautifySettings。
 */
func (s *Session) BeautifySettings() domain.BeautifySettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.beautify
}

/**
 * SetBeautifySettings 更新当前会话的本地截图美化配置（自动执行 Normalize）。
 * @param cfg 新的美化配置。
 */
func (s *Session) SetBeautifySettings(cfg domain.BeautifySettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beautify = cfg.Normalize()
}

/**
 * SourceAppInfo 返回截图冻结瞬间采样到的原前台应用展示名与 Bundle ID。
 * @returns (sourceApp, sourceBundleID)。
 */
func (s *Session) SourceAppInfo() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sourceApp, s.sourceBundleID
}

/**
 * SetSourceAppInfo 设置截图关联的原前台应用信息，供统一资料库保留来源上下文。
 * @param name 原前台应用本地化名称。
 * @param bundleID 原前台应用 Bundle ID。
 */
func (s *Session) SetSourceAppInfo(name, bundleID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sourceApp = name
	s.sourceBundleID = bundleID
}

/**
 * HoverAt 在悬停阶段更新光标位置并执行可见窗口 Z-Order 吸附命中检测。
 * @param logicalX 光标全局逻辑水平坐标。
 * @param logicalY 光标全局逻辑垂直坐标。
 * @returns 命中的顶层裁剪后窗口及是否命中。
 */
func (s *Session) HoverAt(logicalX, logicalY float64) (maccapture.WindowInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != PhaseHover {
		return maccapture.WindowInfo{}, false
	}
	win, ok := HitTestWindow(s.windows, s.display.LogicalBounds, logicalX, logicalY)
	if !ok {
		s.hoveredWindow = nil
		return maccapture.WindowInfo{}, false
	}
	winCopy := win
	s.hoveredWindow = &winCopy
	return win, true
}

/**
 * BeginDrag 在悬停阶段按下左键开始自由框选，状态流转为 PhaseDragging。
 * @param logicalX 起始点全局逻辑 X。
 * @param logicalY 起始点全局逻辑 Y。
 */
func (s *Session) BeginDrag(logicalX, logicalY float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != PhaseHover {
		return
	}
	b := ScreenRectToDomainRect(s.display.LogicalBounds)
	s.dragAnchorX = clampFloat(logicalX, b.X, b.X+b.Width)
	s.dragAnchorY = clampFloat(logicalY, b.Y, b.Y+b.Height)
	s.selection = domain.Rect{X: s.dragAnchorX, Y: s.dragAnchorY, Width: 0, Height: 0}
	s.hasSelection = false
	s.phase = PhaseDragging
}

/**
 * UpdateDrag 在拖拽框选过程中实时更新规整并钳制后的选区矩形。
 * @param logicalX 当前光标全局逻辑 X。
 * @param logicalY 当前光标全局逻辑 Y。
 * @returns 更新后的选区矩形。
 */
func (s *Session) UpdateDrag(logicalX, logicalY float64) domain.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != PhaseDragging {
		return s.selection
	}
	b := ScreenRectToDomainRect(s.display.LogicalBounds)
	cx := clampFloat(logicalX, b.X, b.X+b.Width)
	cy := clampFloat(logicalY, b.Y, b.Y+b.Height)
	sel := NormalizeRect(domain.Rect{
		X:      s.dragAnchorX,
		Y:      s.dragAnchorY,
		Width:  cx - s.dragAnchorX,
		Height: cy - s.dragAnchorY,
	})
	sel = ClampRectToBounds(sel, b)
	s.selection = sel
	s.hasSelection = sel.Width >= MinSelectionSize && sel.Height >= MinSelectionSize
	if s.hasSelection {
		// 自由拖拽框选出自定义区域后自动退出窗口阴影态，切回矩形裁切。
		s.windowMode = domain.WindowCaptureModeRect
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
	}
	return sel
}

/**
 * EndDrag 结束拖拽框选：
 * 若拖出有效矩形则进入 PhaseEditing；若为原地点击且存在悬停吸附窗口则采纳窗口选区并进入 PhaseEditing；
 * 否则回退至 PhaseHover。
 * @returns 确认的选区矩形及是否成功进入编辑态。
 */
func (s *Session) EndDrag() (domain.Rect, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != PhaseDragging {
		return s.selection, s.phase == PhaseEditing && s.hasSelection
	}
	if s.hasSelection && s.selection.Width >= MinSelectionSize && s.selection.Height >= MinSelectionSize {
		s.phase = PhaseEditing
		return s.selection, true
	}
	if s.hoveredWindow != nil {
		b := ScreenRectToDomainRect(s.display.LogicalBounds)
		clipped := ClampRectToBounds(ScreenRectToDomainRect(s.hoveredWindow.Bounds), b)
		if clipped.Width >= MinSelectionSize && clipped.Height >= MinSelectionSize {
			s.selection = clipped
			s.hasSelection = true
			s.phase = PhaseEditing
			return clipped, true
		}
	}
	s.selection = domain.Rect{}
	s.hasSelection = false
	s.phase = PhaseHover
	return domain.Rect{}, false
}

/**
 * SetSelection 直接设定选区（裁剪至显示器逻辑边界）并在有效时流转为 PhaseEditing。
 * @param sel 目标选区矩形。
 * @returns 裁剪后的实际选区。
 */
func (s *Session) SetSelection(sel domain.Rect) domain.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == PhaseClosed {
		return s.selection
	}
	b := ScreenRectToDomainRect(s.display.LogicalBounds)
	clipped := ClampRectToBounds(sel, b)
	if clipped.Width >= MinSelectionSize && clipped.Height >= MinSelectionSize {
		s.selection = clipped
		s.hasSelection = true
		s.phase = PhaseEditing
	}
	return s.selection
}

/**
 * ResizeSelection 在编辑态下通过 8 向控制点微调选区。
 * @param handle 控制点方向。
 * @param dx 水平逻辑偏移量。
 * @param dy 垂直逻辑偏移量。
 * @returns 更新后的选区矩形。
 */
func (s *Session) ResizeSelection(handle SelectionHandle, dx, dy float64) domain.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSelection || s.phase == PhaseClosed {
		return s.selection
	}
	b := ScreenRectToDomainRect(s.display.LogicalBounds)
	next := ResizeSelection(s.selection, b, handle, dx, dy)
	if next != s.selection {
		// 人工调整选区尺寸后平滑回退为矩形裁切模式。
		s.windowMode = domain.WindowCaptureModeRect
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
	}
	s.selection = next
	return s.selection
}

/**
 * NudgeSelection 在编辑态下按逻辑像素步长微调选区位置。
 * @param dx 水平逻辑偏移量。
 * @param dy 垂直逻辑偏移量。
 * @returns 更新后的选区矩形。
 */
func (s *Session) NudgeSelection(dx, dy float64) domain.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSelection || s.phase == PhaseClosed {
		return s.selection
	}
	b := ScreenRectToDomainRect(s.display.LogicalBounds)
	next := NudgeSelection(s.selection, b, dx, dy)
	if next != s.selection {
		s.windowMode = domain.WindowCaptureModeRect
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
	}
	s.selection = next
	return s.selection
}

/**
 * NudgeSelectionPhysical 在编辑态下按物理像素步长微调选区位置。
 * @param dxPx 水平物理像素步长。
 * @param dyPx 垂直物理像素步长。
 * @returns 更新后的选区矩形。
 */
func (s *Session) NudgeSelectionPhysical(dxPx, dyPx int) domain.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSelection || s.phase == PhaseClosed {
		return s.selection
	}
	scaleX, _ := DisplayScale(s.display)
	b := ScreenRectToDomainRect(s.display.LogicalBounds)
	next := NudgeSelectionPhysical(s.selection, b, scaleX, dxPx, dyPx)
	if next != s.selection {
		s.windowMode = domain.WindowCaptureModeRect
		s.windowShadowFrame = nil
		s.windowShadowWindowID = 0
	}
	s.selection = next
	return s.selection
}

/**
 * SampleMagnifier 采样当前光标位置的物理像素色值、HEX/RGB 文本以及局部像素放大网格（如 gridRadius=5 对应 11x11）。
 * @param logicalX 光标全局逻辑水平坐标。
 * @param logicalY 光标全局逻辑垂直坐标。
 * @param gridRadius 采样网格半径（传负值时默认使用 5，对应 11x11 像素网格）。
 * @returns 包含坐标、色值串与像素网格的 MagnifierSample。
 */
func (s *Session) SampleMagnifier(logicalX, logicalY float64, gridRadius int) MagnifierSample {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if gridRadius < 0 {
		gridRadius = 5
	}
	pt := LogicalPointToPixel(s.display, logicalX, logicalY)
	gridSize := gridRadius*2 + 1
	pixels := make([]color.NRGBA, gridSize*gridSize)

	var center color.NRGBA
	if s.frame != nil && !s.frame.Bounds().Empty() {
		fb := s.frame.Bounds()
		cx := clampInt(pt.X, fb.Min.X, fb.Max.X-1)
		cy := clampInt(pt.Y, fb.Min.Y, fb.Max.Y-1)
		pt = image.Pt(cx, cy)
		center = s.frame.NRGBAAt(cx, cy)

		for dy := -gridRadius; dy <= gridRadius; dy++ {
			sy := cy + dy
			rowBase := (dy + gridRadius) * gridSize
			for dx := -gridRadius; dx <= gridRadius; dx++ {
				sx := cx + dx
				if sx >= fb.Min.X && sx < fb.Max.X && sy >= fb.Min.Y && sy < fb.Max.Y {
					pixels[rowBase+(dx+gridRadius)] = s.frame.NRGBAAt(sx, sy)
				}
			}
		}
	}

	hexStr := fmt.Sprintf("#%02X%02X%02X", center.R, center.G, center.B)
	rgbStr := fmt.Sprintf("rgb(%d, %d, %d)", center.R, center.G, center.B)
	formatted := hexStr
	if s.colorFormat == ColorFormatRGB {
		formatted = rgbStr
	}

	return MagnifierSample{
		LogicalX:   logicalX,
		LogicalY:   logicalY,
		PixelX:     pt.X,
		PixelY:     pt.Y,
		RGBA:       center,
		HEX:        hexStr,
		RGB:        rgbStr,
		Formatted:  formatted,
		Format:     s.colorFormat,
		GridRadius: gridRadius,
		GridSize:   gridSize,
		Pixels:     pixels,
	}
}

/**
 * withSourceContext 把截图开始时的前台应用附加到取色调用，供入库时记录产生色值的应用。
 */
func (s *Session) withSourceContext(ctx context.Context) context.Context {
	app, bundleID := s.SourceAppInfo()
	if ctx == nil || (app == "" && bundleID == "") || domain.IsSelfApp(app, bundleID) {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, sourceContext{app: app, bundleID: bundleID})
}

/**
 * PickColorAt 读取光标处像素色值，调用注入的 ColorCommitter 写入剪贴板（含防回环）并存入标准色值卡片，
 * 提交成功后立即关闭当前截图会话（对应放大镜按 Q 取色退出）。
 * @param ctx 上下文对象。
 * @param logicalX 光标全局逻辑水平坐标。
 * @param logicalY 光标全局逻辑垂直坐标。
 * @returns 入库生成的 domain.ClipItem 与可能的错误。
 */
func (s *Session) PickColorAt(ctx context.Context, logicalX, logicalY float64) (domain.ClipItem, error) {
	s.mu.RLock()
	phase := s.phase
	committer := s.committer
	s.mu.RUnlock()

	if phase == PhaseClosed {
		return domain.ClipItem{}, ErrSessionClosed
	}
	if committer == nil {
		return domain.ClipItem{}, ErrNoColorCommitter
	}

	sample := s.SampleMagnifier(logicalX, logicalY, 0)
	item, err := committer.CommitPickedColor(s.withSourceContext(ctx), sample.Formatted)
	if err != nil {
		return domain.ClipItem{}, err
	}

	s.Close()
	return item, nil
}

/**
 * EyedropperAt 供编辑态吸管工具（单键 9）吸取画面指定点像素色值并写入剪贴板与色值历史，不强制关闭编辑会话。
 * @param ctx 上下文对象。
 * @param logicalX 采样点全局逻辑水平坐标。
 * @param logicalY 采样点全局逻辑垂直坐标。
 * @returns 入库色值卡片、放大镜采样结果与可能的错误。
 */
func (s *Session) EyedropperAt(ctx context.Context, logicalX, logicalY float64) (domain.ClipItem, MagnifierSample, error) {
	s.mu.RLock()
	phase := s.phase
	committer := s.committer
	s.mu.RUnlock()

	if phase == PhaseClosed {
		return domain.ClipItem{}, MagnifierSample{}, ErrSessionClosed
	}
	if committer == nil {
		return domain.ClipItem{}, MagnifierSample{}, ErrNoColorCommitter
	}

	sample := s.SampleMagnifier(logicalX, logicalY, 0)
	item, err := committer.CommitPickedColor(s.withSourceContext(ctx), sample.Formatted)
	if err != nil {
		return domain.ClipItem{}, sample, err
	}
	return item, sample, nil
}

/**
 * SelectionBaseImage 返回当前选区未叠加标注的干净基础图像与显示器缩放倍率，
 * 供本地一键敏感打码等需要扫描原始像素的场景直接复用。
 * @returns 干净选区 *image.NRGBA、缩放倍率与可能的错误。
 */
func (s *Session) SelectionBaseImage() (*image.NRGBA, float64, error) {
	s.mu.RLock()
	if s.phase == PhaseClosed {
		s.mu.RUnlock()
		return nil, 0, ErrSessionClosed
	}
	if !s.hasSelection && s.windowShadowFrame == nil {
		s.mu.RUnlock()
		return nil, 0, ErrNoSelection
	}
	frame := s.frame
	shadowFrame := s.windowShadowFrame
	windowMode := s.windowMode
	display := s.display
	sel := s.selection
	s.mu.RUnlock()

	scaleX, _ := DisplayScale(display)
	if windowMode == domain.WindowCaptureModeWindowShadow && shadowFrame != nil {
		return ImageToNRGBA(shadowFrame), scaleX, nil
	}
	cropPx := LogicalRectToPixelCrop(display, sel)
	base, err := CompositeImage(frame, cropPx, nil, scaleX, nil)
	if err != nil {
		return nil, 0, err
	}
	return base, scaleX, nil
}

/**
 * CompositeSelection 将当前选区冻结帧（或独立透明阴影窗口底图）与画布全部矢量标注离线合成，
 * 并在启用本地美化时自动套用预设渐变/纯色留白、微圆角与自然投影后处理。
 * @param rasterizer 可选外部文本光栅化器（为空时使用纯 Go 内置点阵字体）。
 * @returns 合成后的 *image.NRGBA 图像及可能的错误。
 */
func (s *Session) CompositeSelection(rasterizer TextRasterizer) (*image.NRGBA, error) {
	s.mu.RLock()
	if s.phase == PhaseClosed {
		s.mu.RUnlock()
		return nil, ErrSessionClosed
	}
	if !s.hasSelection && s.windowShadowFrame == nil {
		s.mu.RUnlock()
		return nil, ErrNoSelection
	}
	frame := s.frame
	shadowFrame := s.windowShadowFrame
	windowMode := s.windowMode
	beautifyCfg := s.beautify
	display := s.display
	sel := s.selection
	anns := s.canvas.Annotations()
	s.mu.RUnlock()

	scaleX, _ := DisplayScale(display)
	var (
		out *image.NRGBA
		err error
	)
	if windowMode == domain.WindowCaptureModeWindowShadow && shadowFrame != nil {
		out, err = CompositeImage(shadowFrame, shadowFrame.Bounds(), anns, scaleX, rasterizer)
	} else {
		cropPx := LogicalRectToPixelCrop(display, sel)
		out, err = CompositeImage(frame, cropPx, anns, scaleX, rasterizer)
	}
	if err != nil {
		return nil, err
	}
	if beautifyCfg.Enabled {
		return ApplyBeautify(out, beautifyCfg, scaleX)
	}
	return out, nil
}

/**
 * Close 关闭当前截图会话，流转至 PhaseClosed（对应 Esc 取消或提交完成），并释放大像素帧引用。
 */
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase = PhaseClosed
	s.frame = nil
	s.windowShadowFrame = nil
}
