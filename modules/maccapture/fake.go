package maccapture

import (
	"context"
	"image"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/native"
)

/**
 * CallRecord 记录 FakeCapturer 上发生的一次方法调用，便于单元测试断言调用顺序、参数与返回错误。
 */
type CallRecord struct {
	/** Method 为被调用的 Capturer 接口方法名。 */
	Method string
	/** DisplayID 为本次调用传入的显示器 ID。 */
	DisplayID string
	/** Region 为 OpenRegionGrabber 传入的局部抓帧选区。 */
	Region ScreenRect
	/** WindowID 为 CaptureWindowImage 传入的目标窗口 ID。 */
	WindowID uint32
	/** IncludeShadow 为 CaptureWindowImage 传入的阴影保留开关。 */
	IncludeShadow bool
	/** Bounds 为 PromoteOverlayWindow 传入的叠加窗边界。 */
	Bounds ScreenRect
	/** AcrossSpaces 为 ConfigurePinWindowSpaces 传入的跨空间开关。 */
	AcrossSpaces bool
	/** Text 为 RenderTextRGBA 传入的文本内容。 */
	Text string
	/** FontSize 为 RenderTextRGBA 传入的字号。 */
	FontSize float64
	/** MaxWidth 为 RenderTextRGBA 传入的最大换行宽度。 */
	MaxWidth float64
	/** ColorHex 为 RenderTextRGBA 传入的十六进制颜色值。 */
	ColorHex string
	/** WindowProvided 指示传入的 *mygo.Window 是否为非 nil。 */
	WindowProvided bool
	/** Err 为本次调用返回给上层的错误。 */
	Err error
}

/**
 * FakeCapturer 是 Capturer 接口的纯内存线程安全替身实现。
 * 支持预设录屏权限状态、多显示器（含 Retina 2x 与普通 1x 混接）、光标位置、
 * 窗口 Z-Order 列表、显示器冻结帧与方法级错误注入，使上层业务测试无需真实录屏权限。
 */
type FakeCapturer struct {
	mu                     sync.RWMutex
	screenRecordingGranted bool
	hasRequestResult       bool
	requestResult          bool
	displays               []DisplayInfo
	cursor                 CursorInfo
	frames                 map[string]CapturedDisplay
	virtualScrollCanvases  map[string]*virtualScrollCanvas
	windowCaptures         map[uint32]CapturedWindow
	windows                []WindowInfo
	hasRenderedText        bool
	renderedText           RenderedText
	windowValid            bool
	allowNilWindow         bool
	hasOverlayBounds       bool
	lastOverlayBounds      ScreenRect
	hasPinAcrossSpaces     bool
	lastPinAcrossSpaces    bool
	calls                  []CallRecord
	injectedErrors         map[string]error
}

/** 编译期断言 FakeCapturer 完整实现 Capturer 接口。 */
var _ Capturer = (*FakeCapturer)(nil)

/**
 * DefaultMixedDisplays 返回一套典型的 Retina 2x 内建主屏与 1x 外接副屏混接预设拓扑。
 * @returns 双显示器 DisplayInfo 切片副本。
 */
func DefaultMixedDisplays() []DisplayInfo {
	return []DisplayInfo{
		{
			DisplayID: "1",
			Label:     "内建视网膜显示器",
			LogicalBounds: ScreenRect{
				X:      0,
				Y:      0,
				Width:  1440,
				Height: 900,
			},
			PixelWidth:  2880,
			PixelHeight: 1800,
			ScaleFactor: 2.0,
			IsPrimary:   true,
			IsInternal:  true,
		},
		{
			DisplayID: "2",
			Label:     "外接 1080p 显示器",
			LogicalBounds: ScreenRect{
				X:      1440,
				Y:      0,
				Width:  1920,
				Height: 1080,
			},
			PixelWidth:  1920,
			PixelHeight: 1080,
			ScaleFactor: 1.0,
			IsPrimary:   false,
			IsInternal:  false,
		},
	}
}

/**
 * NewFakeCapturer 创建一个线程安全的 FakeCapturer 实例。
 * 默认处于未授予屏幕录制权限状态，内置一套 Retina 2x 与 1x 混接双屏拓扑以及主屏中心光标。
 * @returns 初始化完成的 FakeCapturer 指针。
 */
func NewFakeCapturer() *FakeCapturer {
	displays := DefaultMixedDisplays()
	return &FakeCapturer{
		displays:              displays,
		cursor:                CursorInfo{X: 720, Y: 450, DisplayID: displays[0].DisplayID},
		frames:                make(map[string]CapturedDisplay),
		virtualScrollCanvases: make(map[string]*virtualScrollCanvas),
		windowCaptures:        make(map[uint32]CapturedWindow),
		windowValid:           true,
		injectedErrors:        make(map[string]error),
	}
}

/**
 * SetScreenRecordingPermission 设置模拟的屏幕录制权限授权状态。
 * @param granted 为 true 表示已授权屏幕录制权限。
 */
func (f *FakeCapturer) SetScreenRecordingPermission(granted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screenRecordingGranted = granted
}

/**
 * SetRequestPermissionResult 预设调用 RequestScreenRecordingPermission 后的授权结果。
 * @param granted 模拟用户在系统弹窗中的授权结果。
 */
func (f *FakeCapturer) SetRequestPermissionResult(granted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hasRequestResult = true
	f.requestResult = granted
}

/**
 * SetDisplays 覆盖当前模拟的活跃显示器列表。
 * @param displays 新的显示器拓扑切片。
 */
func (f *FakeCapturer) SetDisplays(displays []DisplayInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.displays = slices.Clone(displays)
}

/**
 * SetCursorLocation 设置当前模拟的光标全局逻辑坐标及所在显示器 ID。
 * 若 DisplayID 为空，将自动根据当前显示器拓扑匹配所在屏幕。
 * @param cursor 目标光标信息。
 */
func (f *FakeCapturer) SetCursorLocation(cursor CursorInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(cursor.DisplayID) == "" {
		cursor.DisplayID = findDisplayIDAtPoint(f.displays, cursor.X, cursor.Y)
	}
	f.cursor = cursor
}

/**
 * SetDisplayFrame 为指定显示器预设冻结帧捕获结果。
 * 若未显式填充 Stride 且 ImageRGBA 非空，会自动按 PixelWidth * 4 推导。
 * @param displayID 目标显示器 ID。
 * @param frame 预设的捕获帧数据。
 */
func (f *FakeCapturer) SetDisplayFrame(displayID string, frame CapturedDisplay) {
	f.mu.Lock()
	defer f.mu.Unlock()
	trimmed := strings.TrimSpace(displayID)
	cloned := cloneCapturedDisplay(frame)
	if cloned.Display.DisplayID == "" {
		if d, ok := findDisplayByID(f.displays, trimmed); ok {
			cloned.Display = d
		} else {
			cloned.Display.DisplayID = trimmed
		}
	}
	if cloned.Stride == 0 && cloned.Display.PixelWidth > 0 && len(cloned.ImageRGBA) > 0 {
		cloned.Stride = cloned.Display.PixelWidth * 4
	}
	f.frames[trimmed] = cloned
}

/**
 * SetWindows 设置当前模拟的屏幕可见窗口列表。
 * @param windows 窗口信息切片（支持带初始 ZOrder）。
 */
func (f *FakeCapturer) SetWindows(windows []WindowInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windows = slices.Clone(windows)
}

/**
 * virtualScrollCanvas 保存单个显示器关联的模拟虚拟长图与当前垂直视口偏移（物理像素），
 * 用于支持滚动长截图在单元测试中的确定性推进与触底验证。
 */
type virtualScrollCanvas struct {
	image   *image.NRGBA
	offsetY int
}

/**
 * SetVirtualScrollCanvas 为指定显示器绑定一张虚拟长图画布与初始垂直视口偏移（物理像素）。
 * 传入 nil 画布时清除该显示器的虚拟滚动画布。
 * @param displayID 目标显示器 ID。
 * @param canvas 完整的虚拟长图（标准 *image.NRGBA），内部执行深拷贝隔离。
 * @param initialOffsetY 初始垂直视口像素偏移（自动钳制为非负值）。
 */
func (f *FakeCapturer) SetVirtualScrollCanvas(displayID string, canvas *image.NRGBA, initialOffsetY int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	trimmed := strings.TrimSpace(displayID)
	if canvas == nil || canvas.Bounds().Empty() {
		delete(f.virtualScrollCanvases, trimmed)
		return
	}
	b := canvas.Bounds()
	w, h := b.Dx(), b.Dy()
	cloned := image.NewNRGBA(image.Rect(0, 0, w, h))
	rowBytes := w * 4
	for y := range h {
		srcOff := canvas.PixOffset(b.Min.X, b.Min.Y+y)
		dstOff := cloned.PixOffset(0, y)
		copy(cloned.Pix[dstOff:dstOff+rowBytes], canvas.Pix[srcOff:srcOff+rowBytes])
	}
	if initialOffsetY < 0 {
		initialOffsetY = 0
	}
	f.virtualScrollCanvases[trimmed] = &virtualScrollCanvas{
		image:   cloned,
		offsetY: initialOffsetY,
	}
}

/**
 * AdvanceVirtualScroll 按物理像素增量推进或回滚指定显示器的虚拟长图视口偏移。
 * 正值表示向下查看更靠后的内容，负值表示向上回滚；结果自动钳制在 [0, maxOffsetY] 区间内。
 * @param displayID 目标显示器 ID。
 * @param deltaOffsetY 垂直视口像素偏移增量。
 * @returns 调整后的最新垂直偏移量。
 */
func (f *FakeCapturer) AdvanceVirtualScroll(displayID string, deltaOffsetY int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	vc, ok := f.virtualScrollCanvases[strings.TrimSpace(displayID)]
	if !ok || vc == nil || vc.image == nil {
		return 0
	}
	next := vc.offsetY + deltaOffsetY
	if next < 0 {
		next = 0
	}
	maxY := max(0, vc.image.Bounds().Dy()-1)
	if next > maxY {
		next = maxY
	}
	vc.offsetY = next
	return vc.offsetY
}

/**
 * SetVirtualScrollOffset 直接设定指定显示器的虚拟长图垂直视口偏移（物理像素）。
 * @param displayID 目标显示器 ID。
 * @param offsetY 目标垂直像素偏移量。
 */
func (f *FakeCapturer) SetVirtualScrollOffset(displayID string, offsetY int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vc, ok := f.virtualScrollCanvases[strings.TrimSpace(displayID)]
	if !ok || vc == nil || vc.image == nil {
		return
	}
	if offsetY < 0 {
		offsetY = 0
	}
	maxY := max(0, vc.image.Bounds().Dy()-1)
	if offsetY > maxY {
		offsetY = maxY
	}
	vc.offsetY = offsetY
}

/**
 * VirtualScrollOffset 读取指定显示器当前的虚拟长图垂直视口像素偏移。
 * @param displayID 目标显示器 ID。
 * @returns 当前垂直像素偏移量。
 */
func (f *FakeCapturer) VirtualScrollOffset(displayID string) int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	vc, ok := f.virtualScrollCanvases[strings.TrimSpace(displayID)]
	if !ok || vc == nil {
		return 0
	}
	return vc.offsetY
}

/**
 * SetWindowCapture 为指定窗口 ID 预设独立窗口捕获结果。
 * 若未显式填充 Stride 且 Width 大于 0，将自动按 Width * 4 推导。
 * @param windowID 目标窗口 ID。
 * @param captured 预设的 CapturedWindow 结果。
 */
func (f *FakeCapturer) SetWindowCapture(windowID uint32, captured CapturedWindow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cloned := cloneCapturedWindow(captured)
	if cloned.WindowID == 0 {
		cloned.WindowID = windowID
	}
	if cloned.Stride == 0 && cloned.Width > 0 && len(cloned.ImageRGBA) > 0 {
		cloned.Stride = cloned.Width * 4
	}
	f.windowCaptures[windowID] = cloned
}

/**
 * SetRenderedText 预设 RenderTextRGBA 返回的固定光栅化结果，传入 nil 恢复自动合成行为。
 * @param result 预设的 RenderedText 指针；传 nil 表示取消预设。
 */
func (f *FakeCapturer) SetRenderedText(result *RenderedText) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if result == nil {
		f.hasRenderedText = false
		f.renderedText = RenderedText{}
		return
	}
	f.hasRenderedText = true
	f.renderedText = RenderedText{
		ImageRGBA: slices.Clone(result.ImageRGBA),
		Width:     result.Width,
		Height:    result.Height,
	}
}

/**
 * SetWindowValid 控制模拟窗口句柄是否有效，用于测试 ErrWindowInvalid 分支。
 * @param valid 为 false 时窗口控制类方法将返回 ErrWindowInvalid。
 */
func (f *FakeCapturer) SetWindowValid(valid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windowValid = valid
}

/**
 * SetAllowNilWindow 控制窗口控制方法是否允许传入 nil 窗口指针，便于无 GUI 上层测试。
 * @param allow 为 true 时允许 nil *mygo.Window 通过有效性校验。
 */
func (f *FakeCapturer) SetAllowNilWindow(allow bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allowNilWindow = allow
}

/**
 * SetError 为指定方法名注入模拟错误，传入 nil 时清除该方法的错误注入。
 * @param method Capturer 接口方法名（如 "CaptureDisplayFrame"、"ListDisplays"）。
 * @param err 要返回的错误，传 nil 表示恢复正常行为。
 */
func (f *FakeCapturer) SetError(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.injectedErrors, method)
		return
	}
	f.injectedErrors[method] = err
}

/**
 * CheckScreenRecordingPermission 返回当前模拟的屏幕录制权限状态，不产生副作用。
 * @returns 已授权返回 true，否则返回 false。
 */
func (f *FakeCapturer) CheckScreenRecordingPermission() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordLocked(CallRecord{Method: "CheckScreenRecordingPermission"})
	return f.screenRecordingGranted
}

/**
 * WarmUp 模拟截图预热：仅校验权限状态，不产生任何画面。
 * @returns 未授权时返回 ErrPermissionDenied。
 */
func (f *FakeCapturer) WarmUp(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordLocked(CallRecord{Method: "WarmUp"})
	if !f.screenRecordingGranted {
		return ErrPermissionDenied
	}
	return ctx.Err()
}

/**
 * CopyFrameRows 在模拟捕获器中不可用：模拟帧的像素随 CaptureDisplayFrame 直接返回。
 */
func (f *FakeCapturer) CopyFrameRows(int64, int, *native.Buffer) (int, error) {
	return 0, ErrInvalidArgument
}

/** ReleaseFrame 无需释放任何资源。 */
func (f *FakeCapturer) ReleaseFrame(int64) {}

/**
 * RequestScreenRecordingPermission 模拟触发一次显式屏幕录制权限请求。
 * 若通过 SetRequestPermissionResult 预设了结果，将同步更新当前授权状态。
 * @returns 请求完成后的屏幕录制权限状态。
 */
func (f *FakeCapturer) RequestScreenRecordingPermission() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hasRequestResult {
		f.screenRecordingGranted = f.requestResult
	}
	f.recordLocked(CallRecord{Method: "RequestScreenRecordingPermission"})
	return f.screenRecordingGranted
}

/**
 * ListDisplays 返回当前模拟的活跃显示器列表副本。
 * @returns 显示器信息切片与可能的注入错误。
 */
func (f *FakeCapturer) ListDisplays() ([]DisplayInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["ListDisplays"]; err != nil {
		f.recordLocked(CallRecord{Method: "ListDisplays", Err: err})
		return nil, err
	}
	out := slices.Clone(f.displays)
	f.recordLocked(CallRecord{Method: "ListDisplays"})
	return out, nil
}

/**
 * CursorLocation 返回当前模拟光标的全局逻辑坐标与所在显示器 ID。
 * @returns 光标信息与可能的注入错误。
 */
func (f *FakeCapturer) CursorLocation() (CursorInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.injectedErrors["CursorLocation"]; err != nil {
		f.recordLocked(CallRecord{Method: "CursorLocation", Err: err})
		return CursorInfo{}, err
	}
	cursor := f.cursor
	if strings.TrimSpace(cursor.DisplayID) == "" {
		cursor.DisplayID = findDisplayIDAtPoint(f.displays, cursor.X, cursor.Y)
	}
	f.recordLocked(CallRecord{Method: "CursorLocation", DisplayID: cursor.DisplayID})
	return cursor, nil
}

/**
 * CaptureDisplayFrame 模拟捕获指定显示器的冻结帧图像。
 * 按顺序检查上下文取消、错误注入、权限状态、参数合法性与目标显示器是否存在。
 * @param ctx 支持取消的上下文。
 * @param displayID 目标显示器 ID。
 * @returns 捕获帧的深拷贝结果与可能的错误。
 */
func (f *FakeCapturer) CaptureDisplayFrame(ctx context.Context, displayID string) (CapturedDisplay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	trimmed := strings.TrimSpace(displayID)
	rec := CallRecord{Method: "CaptureDisplayFrame", DisplayID: trimmed}

	if ctx != nil {
		if err := ctx.Err(); err != nil {
			rec.Err = err
			f.recordLocked(rec)
			return CapturedDisplay{}, err
		}
	}
	if err := f.injectedErrors["CaptureDisplayFrame"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return CapturedDisplay{}, err
	}
	if !f.screenRecordingGranted {
		rec.Err = ErrPermissionDenied
		f.recordLocked(rec)
		return CapturedDisplay{}, ErrPermissionDenied
	}
	if trimmed == "" {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return CapturedDisplay{}, ErrInvalidArgument
	}

	display, foundDisplay := findDisplayByID(f.displays, trimmed)
	if preset, ok := f.frames[trimmed]; ok {
		frame := cloneCapturedDisplay(preset)
		if foundDisplay {
			frame.Display = display
		}
		if frame.CapturedAt.IsZero() {
			frame.CapturedAt = time.Now()
		}
		f.recordLocked(rec)
		return frame, nil
	}
	if !foundDisplay {
		rec.Err = ErrDisplayNotFound
		f.recordLocked(rec)
		return CapturedDisplay{}, ErrDisplayNotFound
	}

	// 未预设帧时，快速合成一张符合目标像素尺寸的纯色标准 NRGBA 图像，保证像素契约一致。
	pixelW := max(1, display.PixelWidth)
	pixelH := max(1, display.PixelHeight)
	rgba := makeSolidNRGBA(pixelW, pixelH, 0xF5, 0xF2, 0xEB, 0xFF)
	frame := CapturedDisplay{
		Display:    display,
		ImageRGBA:  rgba,
		Stride:     pixelW * 4,
		CapturedAt: time.Now(),
	}
	f.recordLocked(rec)
	return frame, nil
}

/**
 * OpenRegionGrabber 为指定显示器的局部选区打开纯内存模拟抓帧句柄。
 * 校验录屏权限、显示器存在性与选区交集有效性，支持绑定虚拟长图画布或普通帧裁切。
 * @param displayID 目标显示器 ID。
 * @param region 全局逻辑坐标系下的目标抓帧选区。
 * @returns 实现 RegionGrabber 接口的模拟句柄及可能的错误。
 */
func (f *FakeCapturer) OpenRegionGrabber(displayID string, region ScreenRect) (RegionGrabber, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	trimmed := strings.TrimSpace(displayID)
	rec := CallRecord{
		Method:    "OpenRegionGrabber",
		DisplayID: trimmed,
		Region:    region,
	}

	if err := f.injectedErrors["OpenRegionGrabber"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return nil, err
	}
	if !f.screenRecordingGranted {
		rec.Err = ErrPermissionDenied
		f.recordLocked(rec)
		return nil, ErrPermissionDenied
	}
	if trimmed == "" || !isValidScreenRect(region) {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return nil, ErrInvalidArgument
	}

	display, ok := findDisplayByID(f.displays, trimmed)
	if !ok {
		rec.Err = ErrDisplayNotFound
		f.recordLocked(rec)
		return nil, ErrDisplayNotFound
	}

	clipped, hasOverlap := intersectScreenRect(region, display.LogicalBounds)
	if !hasOverlap || clipped.Width < 1.0 || clipped.Height < 1.0 {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return nil, ErrInvalidArgument
	}

	f.recordLocked(rec)
	return &fakeRegionGrabber{
		parent:    f,
		displayID: trimmed,
		display:   display,
		region:    clipped,
	}, nil
}

/**
 * CaptureWindowImage 模拟独立窗口透明阴影捕获，支持预设覆盖与自动合成带透明外缘软阴影的 NRGBA 图像。
 * @param ctx 支持取消的上下文。
 * @param windowID 目标 CoreGraphics 窗口 ID。
 * @param includeShadow 是否保留原生软阴影 Alpha 通道。
 * @returns 独立窗口捕获结果及可能的错误。
 */
func (f *FakeCapturer) CaptureWindowImage(ctx context.Context, windowID uint32, includeShadow bool) (CapturedWindow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:        "CaptureWindowImage",
		WindowID:      windowID,
		IncludeShadow: includeShadow,
	}

	if ctx != nil {
		if err := ctx.Err(); err != nil {
			rec.Err = err
			f.recordLocked(rec)
			return CapturedWindow{}, err
		}
	}
	if err := f.injectedErrors["CaptureWindowImage"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return CapturedWindow{}, err
	}
	if !f.screenRecordingGranted {
		rec.Err = ErrPermissionDenied
		f.recordLocked(rec)
		return CapturedWindow{}, ErrPermissionDenied
	}
	if windowID == 0 {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return CapturedWindow{}, ErrInvalidArgument
	}

	if preset, ok := f.windowCaptures[windowID]; ok {
		out := cloneCapturedWindow(preset)
		if out.CapturedAt.IsZero() {
			out.CapturedAt = time.Now()
		}
		f.recordLocked(rec)
		return out, nil
	}

	var matchedWin WindowInfo
	foundWin := false
	for _, w := range f.windows {
		if w.WindowID == windowID {
			matchedWin = w
			foundWin = true
			break
		}
	}
	if !foundWin {
		rec.Err = ErrWindowNotFound
		f.recordLocked(rec)
		return CapturedWindow{}, ErrWindowNotFound
	}

	displayID := matchedWin.DisplayID
	if displayID == "" {
		displayID = findPrimaryDisplayIDForRect(f.displays, matchedWin.Bounds)
	}
	scale := 1.0
	if d, ok := findDisplayByID(f.displays, displayID); ok && d.ScaleFactor > 0 {
		scale = d.ScaleFactor
	}

	bodyW := max(8, int(math.Round(matchedWin.Bounds.Width*scale)))
	bodyH := max(8, int(math.Round(matchedWin.Bounds.Height*scale)))
	// 防止测试中超大窗口耗费过多分配，将默认合成尺寸钳制在合理单测上限内。
	bodyW = min(bodyW, 2048)
	bodyH = min(bodyH, 2048)

	rgba, outW, outH := synthesizeFakeWindowNRGBA(bodyW, bodyH, includeShadow)
	out := CapturedWindow{
		WindowID:     windowID,
		DisplayID:    displayID,
		WindowBounds: matchedWin.Bounds,
		ScaleFactor:  scale,
		ImageRGBA:    rgba,
		Stride:       outW * 4,
		Width:        outW,
		Height:       outH,
		HasShadow:    includeShadow,
		CapturedAt:   time.Now(),
	}
	f.recordLocked(rec)
	return out, nil
}

/**
 * fakeRegionGrabber 是 RegionGrabber 接口的内存替身，支持上下文取消、关闭后拦截与虚拟长图切片抓取。
 */
type fakeRegionGrabber struct {
	mu        sync.Mutex
	parent    *FakeCapturer
	displayID string
	display   DisplayInfo
	region    ScreenRect
	closed    bool
}

var _ RegionGrabber = (*fakeRegionGrabber)(nil)

func (g *fakeRegionGrabber) Grab(ctx context.Context) (CapturedDisplay, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return CapturedDisplay{}, err
		}
	}

	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return CapturedDisplay{}, native.ErrClosed
	}
	parent := g.parent
	displayID := g.displayID
	display := g.display
	region := g.region
	g.mu.Unlock()

	return parent.grabRegionFrame(ctx, displayID, display, region)
}

func (g *fakeRegionGrabber) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	parent := g.parent
	displayID := g.displayID
	g.mu.Unlock()

	parent.mu.Lock()
	parent.recordLocked(CallRecord{Method: "RegionGrabber.Close", DisplayID: displayID})
	parent.mu.Unlock()
	return nil
}

func (f *FakeCapturer) grabRegionFrame(ctx context.Context, displayID string, display DisplayInfo, region ScreenRect) (CapturedDisplay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:    "RegionGrabber.Grab",
		DisplayID: displayID,
		Region:    region,
	}

	if ctx != nil {
		if err := ctx.Err(); err != nil {
			rec.Err = err
			f.recordLocked(rec)
			return CapturedDisplay{}, err
		}
	}
	if err := f.injectedErrors["RegionGrabber.Grab"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return CapturedDisplay{}, err
	}
	if !f.screenRecordingGranted {
		rec.Err = ErrPermissionDenied
		f.recordLocked(rec)
		return CapturedDisplay{}, ErrPermissionDenied
	}

	scaleX := display.ScaleFactor
	if scaleX <= 0 {
		scaleX = 1.0
	}
	scaleY := scaleX
	if display.LogicalBounds.Width > 0 && display.PixelWidth > 0 {
		scaleX = float64(display.PixelWidth) / display.LogicalBounds.Width
	}
	if display.LogicalBounds.Height > 0 && display.PixelHeight > 0 {
		scaleY = float64(display.PixelHeight) / display.LogicalBounds.Height
	}

	pixelW := max(1, int(math.Round(region.Width*scaleX)))
	pixelH := max(1, int(math.Round(region.Height*scaleY)))

	var rgba []byte
	if vc, ok := f.virtualScrollCanvases[displayID]; ok && vc != nil && vc.image != nil {
		canvasW := vc.image.Bounds().Dx()
		canvasH := vc.image.Bounds().Dy()
		cropW := min(pixelW, canvasW)
		cropH := min(pixelH, canvasH)
		maxStartY := max(0, canvasH-cropH)
		startY := min(max(0, vc.offsetY), maxStartY)

		rgba = make([]byte, cropW*cropH*4)
		rowBytes := cropW * 4
		for y := range cropH {
			srcOff := vc.image.PixOffset(0, startY+y)
			dstOff := y * rowBytes
			copy(rgba[dstOff:dstOff+rowBytes], vc.image.Pix[srcOff:srcOff+rowBytes])
		}
		pixelW = cropW
		pixelH = cropH
	} else {
		rgba = makeSolidNRGBA(pixelW, pixelH, 0xF5, 0xF2, 0xEB, 0xFF)
	}

	outDisplay := display
	outDisplay.LogicalBounds = region
	outDisplay.PixelWidth = pixelW
	outDisplay.PixelHeight = pixelH

	f.recordLocked(rec)
	return CapturedDisplay{
		Display:    outDisplay,
		ImageRGBA:  rgba,
		Stride:     pixelW * 4,
		CapturedAt: time.Now(),
	}, nil
}

/**
 * ListVisibleWindows 返回按指定显示器过滤并过滤掉幽灵窗口的可见窗口列表。
 * 保持从前到后的 ZOrder 顺序，并在过滤后连续重排为 0..N-1。
 * @param displayID 目标显示器 ID，传空字符串返回全部显示器的可见窗口。
 * @returns 可见窗口切片副本与可能的错误。
 */
func (f *FakeCapturer) ListVisibleWindows(displayID string) ([]WindowInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	trimmed := strings.TrimSpace(displayID)
	rec := CallRecord{Method: "ListVisibleWindows", DisplayID: trimmed}

	if err := f.injectedErrors["ListVisibleWindows"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return nil, err
	}

	var targetDisplay DisplayInfo
	hasTarget := false
	if trimmed != "" {
		d, ok := findDisplayByID(f.displays, trimmed)
		if !ok {
			rec.Err = ErrDisplayNotFound
			f.recordLocked(rec)
			return nil, ErrDisplayNotFound
		}
		targetDisplay = d
		hasTarget = true
	}

	candidates := slices.Clone(f.windows)
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].ZOrder < candidates[j].ZOrder
	})

	out := make([]WindowInfo, 0, len(candidates))
	for _, w := range candidates {
		// 与原生逻辑保持一致，过滤宽高小于 16pt 的幽灵窗口。
		if w.Bounds.Width < 16 || w.Bounds.Height < 16 {
			continue
		}
		if hasTarget {
			matchesID := w.DisplayID == trimmed
			intersects := rectIntersectsMinSize(w.Bounds, targetDisplay.LogicalBounds, 16)
			if !matchesID && !intersects {
				continue
			}
			w.DisplayID = trimmed
		} else if w.DisplayID == "" {
			w.DisplayID = findPrimaryDisplayIDForRect(f.displays, w.Bounds)
		}
		w.ZOrder = len(out)
		out = append(out, w)
	}

	f.recordLocked(rec)
	return out, nil
}

/**
 * PromoteOverlayWindow 记录叠加窗层级提升调用并校验窗口句柄与边界合法性。
 * @param win 目标 MyGo 窗口句柄。
 * @param bounds 目标全局逻辑边界。
 * @returns 窗口无效、边界非法或注入错误时返回错误。
 */
func (f *FakeCapturer) PromoteOverlayWindow(win *mygo.Window, bounds ScreenRect) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:         "PromoteOverlayWindow",
		Bounds:         bounds,
		WindowProvided: win != nil,
	}
	if err := f.injectedErrors["PromoteOverlayWindow"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	if !f.windowValid || (win == nil && !f.allowNilWindow) {
		rec.Err = ErrWindowInvalid
		f.recordLocked(rec)
		return ErrWindowInvalid
	}
	if !isValidScreenRect(bounds) {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return ErrInvalidArgument
	}

	f.hasOverlayBounds = true
	f.lastOverlayBounds = bounds
	f.recordLocked(rec)
	return nil
}

/**
 * ConfigurePinWindowSpaces 记录贴图窗跨空间配置调用并校验窗口句柄合法性。
 * @param win 目标 MyGo 贴图窗口句柄。
 * @param acrossSpaces 是否允许贴图窗口跨桌面与全屏空间显示。
 * @returns 窗口无效或注入错误时返回错误。
 */
func (f *FakeCapturer) ConfigurePinWindowSpaces(win *mygo.Window, acrossSpaces bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:         "ConfigurePinWindowSpaces",
		AcrossSpaces:   acrossSpaces,
		WindowProvided: win != nil,
	}
	if err := f.injectedErrors["ConfigurePinWindowSpaces"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return err
	}
	if !f.windowValid || (win == nil && !f.allowNilWindow) {
		rec.Err = ErrWindowInvalid
		f.recordLocked(rec)
		return ErrWindowInvalid
	}

	f.hasPinAcrossSpaces = true
	f.lastPinAcrossSpaces = acrossSpaces
	f.recordLocked(rec)
	return nil
}

/**
 * RenderTextRGBA 校验文本光栅化参数并返回预设或确定性合成的标准非预乘 RGBA 缓冲。
 * @param text 待渲染的非空文本。
 * @param fontSize 字号（必须大于 0）。
 * @param maxWidth 自动换行最大宽度（必须大于等于 0）。
 * @param colorHex 十六进制颜色字符串。
 * @returns 光栅化结果与可能的错误。
 */
func (f *FakeCapturer) RenderTextRGBA(text string, fontSize float64, maxWidth float64, colorHex string) (RenderedText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := CallRecord{
		Method:   "RenderTextRGBA",
		Text:     text,
		FontSize: fontSize,
		MaxWidth: maxWidth,
		ColorHex: colorHex,
	}
	if err := f.injectedErrors["RenderTextRGBA"]; err != nil {
		rec.Err = err
		f.recordLocked(rec)
		return RenderedText{}, err
	}
	if text == "" || !isPositiveFinite(fontSize) || !isNonNegativeFinite(maxWidth) {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return RenderedText{}, ErrInvalidArgument
	}
	r, g, b, a, ok := parseColorHex(colorHex)
	if !ok {
		rec.Err = ErrInvalidArgument
		f.recordLocked(rec)
		return RenderedText{}, ErrInvalidArgument
	}

	if f.hasRenderedText {
		out := RenderedText{
			ImageRGBA: slices.Clone(f.renderedText.ImageRGBA),
			Width:     f.renderedText.Width,
			Height:    f.renderedText.Height,
		}
		f.recordLocked(rec)
		return out, nil
	}

	// 估算合理尺寸并生成带目标前景色像素的非预乘 RGBA 测试图。
	lines := strings.Split(text, "\n")
	maxRunes := 1
	for _, line := range lines {
		if n := len([]rune(line)); n > maxRunes {
			maxRunes = n
		}
	}
	width := int(math.Ceil(float64(maxRunes) * fontSize * 0.6))
	if width < 4 {
		width = 4
	}
	if maxWidth > 0 && width > int(math.Ceil(maxWidth)) {
		width = max(4, int(math.Ceil(maxWidth)))
	}
	height := max(4, int(math.Ceil(float64(len(lines))*fontSize*1.35)))
	rgba := makeSolidNRGBA(width, height, r, g, b, a)

	f.recordLocked(rec)
	return RenderedText{
		ImageRGBA: rgba,
		Width:     width,
		Height:    height,
	}, nil
}

/**
 * Calls 返回按时间顺序记录的全部方法调用历史副本。
 * @returns CallRecord 切片副本。
 */
func (f *FakeCapturer) Calls() []CallRecord {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return slices.Clone(f.calls)
}

/**
 * CallCount 返回指定方法名的历史调用总次数（含失败调用）。
 * @param method Capturer 接口方法名。
 * @returns 调用次数。
 */
func (f *FakeCapturer) CallCount(method string) int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	count := 0
	for _, c := range f.calls {
		if c.Method == method {
			count++
		}
	}
	return count
}

/**
 * LastOverlayBounds 返回最近一次成功调用 PromoteOverlayWindow 设置的叠加窗边界。
 * @returns 最近边界及是否曾设置过的布尔标志。
 */
func (f *FakeCapturer) LastOverlayBounds() (ScreenRect, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.lastOverlayBounds, f.hasOverlayBounds
}

/**
 * LastPinAcrossSpaces 返回最近一次成功调用 ConfigurePinWindowSpaces 设置的跨空间开关。
 * @returns 最近开关值及是否曾设置过的布尔标志。
 */
func (f *FakeCapturer) LastPinAcrossSpaces() (bool, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.lastPinAcrossSpaces, f.hasPinAcrossSpaces
}

/**
 * ResetCalls 清空调用历史与窗口配置记录，保留权限、显示器、光标与帧预设。
 */
func (f *FakeCapturer) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
	f.hasOverlayBounds = false
	f.lastOverlayBounds = ScreenRect{}
	f.hasPinAcrossSpaces = false
	f.lastPinAcrossSpaces = false
}

func (f *FakeCapturer) recordLocked(rec CallRecord) {
	f.calls = append(f.calls, rec)
}

/**
 * cloneCapturedDisplay 深拷贝捕获帧数据，防止调用方修改字节切片污染内部预设。
 * @param src 原始 CapturedDisplay。
 * @returns 深拷贝后的 CapturedDisplay。
 */
func cloneCapturedDisplay(src CapturedDisplay) CapturedDisplay {
	dst := src
	dst.ImageRGBA = slices.Clone(src.ImageRGBA)
	dst.ImagePNG = slices.Clone(src.ImagePNG)
	return dst
}

func cloneCapturedWindow(src CapturedWindow) CapturedWindow {
	dst := src
	dst.ImageRGBA = slices.Clone(src.ImageRGBA)
	return dst
}

func intersectScreenRect(a, b ScreenRect) (ScreenRect, bool) {
	left := math.Max(a.X, b.X)
	top := math.Max(a.Y, b.Y)
	right := math.Min(a.X+a.Width, b.X+b.Width)
	bottom := math.Min(a.Y+a.Height, b.Y+b.Height)
	if right <= left || bottom <= top {
		return ScreenRect{}, false
	}
	return ScreenRect{
		X:      left,
		Y:      top,
		Width:  right - left,
		Height: bottom - top,
	}, true
}

/**
 * synthesizeFakeWindowNRGBA 合成用于单元测试的独立窗口 NRGBA 像素缓冲。
 * includeShadow 为 true 时在外缘扩展透明柔边阴影区域（0 < A < 255），
 * 外角保持全透明（A == 0），内部窗口本体保持全不透明（A == 255）。
 */
func synthesizeFakeWindowNRGBA(bodyW, bodyH int, includeShadow bool) ([]byte, int, int) {
	pad := 0
	if includeShadow {
		pad = 12
	}
	outW := bodyW + pad*2
	outH := bodyH + pad*2
	buf := make([]byte, outW*outH*4)

	cx := float64(pad) + float64(bodyW)/2.0
	cy := float64(pad) + float64(bodyH)/2.0
	halfW := float64(bodyW) / 2.0
	halfH := float64(bodyH) / 2.0
	cornerR := math.Min(8.0, math.Min(halfW, halfH)/2.0)

	for y := range outH {
		fy := float64(y) + 0.5
		for x := range outW {
			fx := float64(x) + 0.5
			qx := math.Abs(fx-cx) - halfW + cornerR
			qy := math.Abs(fy-cy) - halfH + cornerR
			sd := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - cornerR

			off := (y*outW + x) * 4
			if sd <= 0 {
				// 窗口本体区域：温润浅米色不透明像素。
				buf[off] = 0xFA
				buf[off+1] = 0xF8
				buf[off+2] = 0xF4
				buf[off+3] = 0xFF
			} else if includeShadow && sd < float64(pad)-1.0 {
				// 外扩软阴影渐变区域：半透明衰减阴影，最外圈与四角保持全透明。
				ratio := 1.0 - sd/float64(pad-1)
				alpha := uint8(math.Round(ratio * ratio * 96.0))
				if alpha > 0 {
					buf[off] = 0x1F
					buf[off+1] = 0x1A
					buf[off+2] = 0x14
					buf[off+3] = alpha
				}
			}
		}
	}
	return buf, outW, outH
}

/**
 * makeSolidNRGBA 使用倍增拷贝快速填充指定 RGBA 颜色的像素缓冲，兼顾大尺寸与竞态检测性能。
 * @param width 像素宽度。
 * @param height 像素高度。
 * @param r 红色通道值。
 * @param g 绿色通道值。
 * @param b 蓝色通道值。
 * @param a 透明度通道值。
 * @returns 长度为 width * height * 4 的 NRGBA 字节切片。
 */
func makeSolidNRGBA(width, height int, r, g, b, a byte) []byte {
	total := width * height * 4
	if total <= 0 {
		return nil
	}
	buf := make([]byte, total)
	buf[0], buf[1], buf[2], buf[3] = r, g, b, a
	for filled := 4; filled < total; filled *= 2 {
		copy(buf[filled:], buf[:filled])
	}
	return buf
}

/**
 * findDisplayByID 按 DisplayID 查找活跃显示器信息。
 * @param displays 显示器切片。
 * @param id 目标 DisplayID。
 * @returns 匹配到的 DisplayInfo 及是否找到。
 */
func findDisplayByID(displays []DisplayInfo, id string) (DisplayInfo, bool) {
	for _, d := range displays {
		if d.DisplayID == id {
			return d, true
		}
	}
	return DisplayInfo{}, false
}

/**
 * findDisplayIDAtPoint 查找包含全局逻辑坐标点的显示器 ID；未命中时回退至主显示器。
 * @param displays 显示器切片。
 * @param x 水平逻辑坐标。
 * @param y 垂直逻辑坐标。
 * @returns 匹配到的 DisplayID，无显示器时返回空字符串。
 */
func findDisplayIDAtPoint(displays []DisplayInfo, x, y float64) string {
	for _, d := range displays {
		b := d.LogicalBounds
		if x >= b.X && x < b.X+b.Width && y >= b.Y && y < b.Y+b.Height {
			return d.DisplayID
		}
	}
	for _, d := range displays {
		if d.IsPrimary {
			return d.DisplayID
		}
	}
	if len(displays) > 0 {
		return displays[0].DisplayID
	}
	return ""
}

/**
 * findPrimaryDisplayIDForRect 返回与指定矩形相交面积最大的显示器 ID。
 * @param displays 显示器切片。
 * @param rect 目标矩形。
 * @returns 面积最大显示器的 DisplayID；若无相交则返回空字符串。
 */
func findPrimaryDisplayIDForRect(displays []DisplayInfo, rect ScreenRect) string {
	bestID := ""
	bestArea := 0.0
	for _, d := range displays {
		area := intersectionArea(rect, d.LogicalBounds)
		if area > bestArea {
			bestArea = area
			bestID = d.DisplayID
		}
	}
	return bestID
}

/**
 * rectIntersectsMinSize 判断两个矩形的交集宽高是否均达到最小阈值。
 * @param a 矩形 A。
 * @param b 矩形 B。
 * @param minSize 交集最小宽高（pt）。
 * @returns 满足最小交集要求返回 true。
 */
func rectIntersectsMinSize(a, b ScreenRect, minSize float64) bool {
	left := math.Max(a.X, b.X)
	top := math.Max(a.Y, b.Y)
	right := math.Min(a.X+a.Width, b.X+b.Width)
	bottom := math.Min(a.Y+a.Height, b.Y+b.Height)
	return (right-left) >= minSize && (bottom-top) >= minSize
}

/**
 * intersectionArea 计算两个逻辑矩形的相交面积。
 * @param a 矩形 A。
 * @param b 矩形 B。
 * @returns 相交面积（无交集时为 0）。
 */
func intersectionArea(a, b ScreenRect) float64 {
	left := math.Max(a.X, b.X)
	top := math.Max(a.Y, b.Y)
	right := math.Min(a.X+a.Width, b.X+b.Width)
	bottom := math.Min(a.Y+a.Height, b.Y+b.Height)
	if right <= left || bottom <= top {
		return 0
	}
	return (right - left) * (bottom - top)
}

/**
 * isValidScreenRect 校验矩形各分量均为有限数且宽高严格大于 0。
 * @param r 待校验的 ScreenRect。
 * @returns 合法返回 true。
 */
func isValidScreenRect(r ScreenRect) bool {
	return isFinite(r.X) && isFinite(r.Y) && isPositiveFinite(r.Width) && isPositiveFinite(r.Height)
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func isPositiveFinite(v float64) bool {
	return isFinite(v) && v > 0
}

func isNonNegativeFinite(v float64) bool {
	return isFinite(v) && v >= 0
}

/**
 * parseColorHex 解析十六进制颜色字符串（支持 #RGB、#RRGGBB、#RRGGBBAA，可省略 #）。
 * @param raw 十六进制颜色字符串。
 * @returns RGBA 分量值与解析是否成功。
 */
func parseColorHex(raw string) (byte, byte, byte, byte, bool) {
	hex := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	switch len(hex) {
	case 3:
		r, err1 := strconv.ParseUint(hex[0:1]+hex[0:1], 16, 8)
		g, err2 := strconv.ParseUint(hex[1:2]+hex[1:2], 16, 8)
		b, err3 := strconv.ParseUint(hex[2:3]+hex[2:3], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return 0, 0, 0, 0, false
		}
		return byte(r), byte(g), byte(b), 0xFF, true
	case 6:
		r, err1 := strconv.ParseUint(hex[0:2], 16, 8)
		g, err2 := strconv.ParseUint(hex[2:4], 16, 8)
		b, err3 := strconv.ParseUint(hex[4:6], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return 0, 0, 0, 0, false
		}
		return byte(r), byte(g), byte(b), 0xFF, true
	case 8:
		r, err1 := strconv.ParseUint(hex[0:2], 16, 8)
		g, err2 := strconv.ParseUint(hex[2:4], 16, 8)
		b, err3 := strconv.ParseUint(hex[4:6], 16, 8)
		a, err4 := strconv.ParseUint(hex[6:8], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return 0, 0, 0, 0, false
		}
		return byte(r), byte(g), byte(b), byte(a), true
	default:
		return 0, 0, 0, 0, false
	}
}
