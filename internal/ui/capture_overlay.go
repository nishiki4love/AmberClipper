package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * CaptureOverlayMode 定义截图遮罩与标注画布的运行模式。
 */
type CaptureOverlayMode string

const (
	/** CaptureModeRegionOverlay 表示多屏全屏冻结区域截图遮罩模式（支持悬停窗口吸附、框选、取色与标注输出）。 */
	CaptureModeRegionOverlay CaptureOverlayMode = "region_overlay"
	/** CaptureModeImageEditor 表示对剪贴板历史图片或桌面贴图执行二次标注的独立编辑模式。 */
	CaptureModeImageEditor CaptureOverlayMode = "image_editor"
)

/**
 * CaptureOverlayActions 定义截图标注遮罩与上层服务编排之间的回调契约。
 * 所有回调均为可选注入，未注入时界面交互仍可安全降级与测试。
 */
type CaptureOverlayActions struct {
	/** OnCopy 在区域截图模式执行“复制完成”（↵ / ⌘C / 复制按钮）时触发。 */
	OnCopy func(sess *capture.Session)
	/** OnSave 在区域截图模式执行“保存到本地”（S / 保存按钮）时触发。 */
	OnSave func(sess *capture.Session)
	/** OnPin 在区域或二次标注模式执行“贴到桌面”（R / 贴图按钮）时触发。 */
	OnPin func(sess *capture.Session)
	/** OnOCR 对当前选区触发离线文字与二维码识别。 */
	OnOCR func(sess *capture.Session)
	/** OnPickColor 在放大镜按 Q 或吸管点击取色时触发；exitAfter 为 true 表示取色后退出遮罩。 */
	OnPickColor func(sess *capture.Session, sample capture.MagnifierSample, exitAfter bool)
	/** OnOverwriteOriginal 在二次标注模式点击“覆盖原卡片”时触发。 */
	OnOverwriteOriginal func(sess *capture.Session)
	/** OnSaveAsNew 在二次标注模式点击“另存为新记录”时触发。 */
	OnSaveAsNew func(sess *capture.Session)
	/** OnCancel 在按 Esc 或点击取消按钮关闭会话时触发。 */
	OnCancel func(sess *capture.Session)
	/** OnAutoRedact 点击画布工具栏「敏感打码」时触发，由上层异步调用离线 OCR 与敏感规则批量写入马赛克。 */
	OnAutoRedact func(sess *capture.Session)
	/** OnToggleWindowShadow 在窗口吸附悬停态按空格或点击切换矩形裁切/窗口透明阴影模式时触发。 */
	OnToggleWindowShadow func(sess *capture.Session, mode domain.WindowCaptureMode)
	/** OnBeautifyChange 修改本地截图美化开关、预设、内边距、圆角或阴影时触发，供上层持久化偏好。 */
	OnBeautifyChange func(cfg domain.BeautifySettings)
	/** OnSwitchToScrollCapture 在区域截图工具栏点击「长截图」按钮携带当前选区转入滚动长截图时触发。 */
	OnSwitchToScrollCapture func(sess *capture.Session)
}

/**
 * overlayDragMode 标识当前指针拖拽操作所处的交互子状态。
 */
type overlayDragMode uint8

const (
	dragModeNone overlayDragMode = iota
	dragModeSelecting
	dragModeResizingSelection
	dragModeMovingSelection
	dragModeDrawingAnnotation
	dragModeMovingAnnotation
)

/**
 * annotationPaletteColors 为画布二级属性条提供的克制高辨识度标注色板。
 */
var annotationPaletteColors = []struct {
	hex   string
	label func() string
}{
	{"#D97706", locales.ToolsCaptureColorAmber},
	{"#DC2626", locales.ToolsCaptureColorRed},
	{"#16A34A", locales.ToolsCaptureColorGreen},
	{"#2563EB", locales.ToolsCaptureColorBlue},
	{"#7C3AED", locales.ToolsCaptureColorPurple},
	{"#1F2937", locales.ToolsCaptureColorGray},
}

/**
 * CaptureOverlayState 持有截图标注遮罩与二次标注编辑器的全部响应式状态、
 * 一次性底图纹理缓存以及指针交互草稿。
 */
type CaptureOverlayState struct {
	/** Session 为底层截图选区与矢量标注会话模型。 */
	Session *capture.Session
	/** Theme 为当前生效的语义主题信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Mode 区分区域全屏遮罩与历史图片二次标注模式。 */
	Mode CaptureOverlayMode
	/** Actions 为输出动作与取消回调集合。 */
	Actions CaptureOverlayActions
	/** CanvasKeys 为画布单键映射，须在视图构建前注入；缺省使用默认键位。 */
	CanvasKeys map[domain.CanvasAction]string

	/** Phase 为同步自 Session 的生命周期阶段信号。 */
	Phase *ui.Signal[capture.SessionPhase]
	/** Selection 为当前全局逻辑选区矩形信号。 */
	Selection *ui.Signal[domain.Rect]
	/** HasSelection 指示当前是否已有有效选区。 */
	HasSelection *ui.Signal[bool]
	/** ActiveTool 为当前激活的画布标注工具（1~9 或选择态）。 */
	ActiveTool *ui.Signal[capture.ToolType]
	/** ColorFormat 为当前放大镜与吸管取色展示格式（HEX / RGB）。 */
	ColorFormat *ui.Signal[capture.ColorFormat]

	/** CursorX 记录光标在目标显示器全局逻辑坐标系中的 X 坐标。 */
	CursorX *ui.Signal[float64]
	/** CursorY 记录光标在目标显示器全局逻辑坐标系中的 Y 坐标。 */
	CursorY *ui.Signal[float64]
	/** CursorInside 指示光标当前是否位于画布区域内。 */
	CursorInside *ui.Signal[bool]
	/** LastMagnifier 保存最新一次局部像素放大镜采样快照。 */
	LastMagnifier *ui.Signal[capture.MagnifierSample]

	/** CanUndo 指示画布撤销栈是否非空。 */
	CanUndo *ui.Signal[bool]
	/** CanRedo 指示画布重做栈是否非空。 */
	CanRedo *ui.Signal[bool]
	/** SelectedAnnotationID 记录当前选中的矢量标注 ID。 */
	SelectedAnnotationID *ui.Signal[string]
	/** NextStepNumber 记录下一个自动递增步骤圆章编号。 */
	NextStepNumber *ui.Signal[int]

	/** StrokeColor 为当前标注前景色 HEX。 */
	StrokeColor *ui.Signal[string]
	/** StrokeWidth 为当前标注线宽（pt）。 */
	StrokeWidth *ui.Signal[float64]
	/** Filled 控制矩形与椭圆标注为空心描边或实心填充。 */
	Filled *ui.Signal[bool]
	/** MosaicMode 控制脱敏工具在像素马赛克与高斯模糊间切换。 */
	MosaicMode *ui.Signal[capture.MosaicMode]
	/** MosaicStrength 控制马赛克块大小或高斯模糊强度档位。 */
	MosaicStrength *ui.Signal[int]
	/** FontSize 控制文字标注逻辑字号（pt）。 */
	FontSize *ui.Signal[float64]
	/** TextBackground 控制文字标注是否显示半透明底框。 */
	TextBackground *ui.Signal[bool]
	/** TextDraft 绑定文字标注草稿输入框内容。 */
	TextDraft *ui.Signal[string]
	/** TextEditing 标识当前是否正在文字草稿框内输入，输入态屏蔽画布单键拦截。 */
	TextEditing *ui.Signal[bool]
	/** WindowCaptureMode 表示窗口吸附悬停态当前选中的捕获模式（矩形裁切或窗口透明阴影）。 */
	WindowCaptureMode *ui.Signal[domain.WindowCaptureMode]
	/** HoveredWindowTitle 记录当前光标悬停吸附的目标窗口标题（非空时展示空格切换阴影提示胶囊）。 */
	HoveredWindowTitle *ui.Signal[string]
	/** AutoRedacting 标识当前是否正在后台执行本地一键敏感打码识别。 */
	AutoRedacting *ui.Signal[bool]
	/** AutoRedactedCount 记录最近一次一键敏感打码生成的脱敏块数量。 */
	AutoRedactedCount *ui.Signal[int]
	/** BeautifySettings 保存当前截图画布的本地美化配置（开关、4 预设、内边距、圆角、阴影）。 */
	BeautifySettings *ui.Signal[domain.BeautifySettings]
	/** BeautifyBarOpen 控制画布二级美化属性条是否展开。 */
	BeautifyBarOpen *ui.Signal[bool]
	/** StatusToast 展示轻量无边框操作反馈文案。 */
	StatusToast *ui.Signal[string]

	/** RedrawTick 每次画布内容变更递增，通过 ui.Watch 驱动 canvasEl.Repaint。 */
	RedrawTick *ui.Signal[int]

	/** frameBitmap 为一次性缓存的冻结底图纹理，避免每帧重复上传像素。 */
	frameBitmap *ui.Bitmap
	/** afterFrozen 保存画面冻结前触发的最后一次输出操作，冻结后立即执行。 */
	afterFrozen func()

	/** 内部指针拖拽与草稿状态（仅在主线程事件与 Draw 中读写）。 */
	dragMode         overlayDragMode
	activeHandle     capture.SelectionHandle
	dragStartGlobalX float64
	dragStartGlobalY float64
	dragPrevGlobalX  float64
	dragPrevGlobalY  float64
	dragStartLocalX  float64
	dragStartLocalY  float64
	movingAnnID      string
	draftAnnotation  *capture.Annotation
	pendingTextPos   capture.Point
	hasPendingTextPt bool
	shiftHeld        bool
	lastCanvasW      float32
	lastCanvasH      float32
	textInputEl      ui.Element
}

/**
 * frozenFrameBitmap 将冻结帧转为可绘制位图。
 * 屏幕帧恒为不透明，此时预乘与非预乘像素完全一致，可直接共享内存，
 * 省去约 30 MB 的逐像素转换，这是遮罩首帧延迟的主要来源之一。
 * 含透明像素的图片（二次标注入口）仍走标准转换，保证半透明边缘正确。
 */
func frozenFrameBitmap(frame *image.NRGBA) *ui.Bitmap {
	if frame.Opaque() {
		return ui.NewBitmap(&image.RGBA{Pix: frame.Pix, Stride: frame.Stride, Rect: frame.Rect})
	}
	return ui.NewBitmap(frame)
}

/**
 * NewCaptureOverlayState 初始化截图遮罩或历史图片二次标注模式的完整状态模型。
 * 若处于 CaptureModeImageEditor 且会话尚未确立选区，会自动将选区锁定为整图边界并进入编辑态。
 * @param sess 底层截图与标注会话实例。
 * @param th 语义主题响应式信号（传入 nil 时回退为默认暖玉琥珀）。
 * @param mode 运行模式（区域遮罩或二次标注）。
 * @param actions 输出与取消回调集合。
 * @returns 初始化完成的 CaptureOverlayState 指针。
 */
func NewCaptureOverlayState(
	sess *capture.Session,
	th *ui.Signal[theme.Theme],
	mode CaptureOverlayMode,
	actions CaptureOverlayActions,
) *CaptureOverlayState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	if mode == "" {
		mode = CaptureModeRegionOverlay
	}

	var frameBmp *ui.Bitmap
	var initPhase capture.SessionPhase = capture.PhaseHover
	var initSel domain.Rect
	var initHasSel bool
	var initTool = capture.ToolSelect
	var initFormat = capture.ColorFormatHEX
	var initCanUndo, initCanRedo bool
	var initSelectedAnn string
	var initNextStep = 1
	var initCursorX, initCursorY float64

	if sess != nil {
		if frame := sess.Frame(); frame != nil && !frame.Bounds().Empty() {
			frameBmp = frozenFrameBitmap(frame)
		}
		dispBounds := capture.ScreenRectToDomainRect(sess.Display().LogicalBounds)
		initCursorX = dispBounds.X + dispBounds.Width/2
		initCursorY = dispBounds.Y + dispBounds.Height/2

		if mode == CaptureModeImageEditor {
			if _, ok := sess.Selection(); !ok && dispBounds.Width > 0 && dispBounds.Height > 0 {
				sess.SetSelection(dispBounds)
			}
		}

		initPhase = sess.Phase()
		initSel, initHasSel = sess.Selection()
		initFormat = sess.ColorFormat()
		if canvas := sess.Canvas(); canvas != nil {
			initTool = canvas.ActiveTool()
			initCanUndo = canvas.CanUndo()
			initCanRedo = canvas.CanRedo()
			initSelectedAnn = canvas.SelectedID()
			initNextStep = canvas.NextStepNumber()
		}
	}

	st := &CaptureOverlayState{
		Session:              sess,
		Theme:                th,
		Mode:                 mode,
		Actions:              actions,
		CanvasKeys:           domain.DefaultCanvasShortcuts(),
		Phase:                ui.NewSignal(initPhase),
		Selection:            ui.NewSignal(initSel),
		HasSelection:         ui.NewSignal(initHasSel),
		ActiveTool:           ui.NewSignal(initTool),
		ColorFormat:          ui.NewSignal(initFormat),
		CursorX:              ui.NewSignal(initCursorX),
		CursorY:              ui.NewSignal(initCursorY),
		CursorInside:         ui.NewSignal(false),
		LastMagnifier:        ui.NewSignalFunc(capture.MagnifierSample{}, nil),
		CanUndo:              ui.NewSignal(initCanUndo),
		CanRedo:              ui.NewSignal(initCanRedo),
		SelectedAnnotationID: ui.NewSignal(initSelectedAnn),
		NextStepNumber:       ui.NewSignal(initNextStep),
		StrokeColor:          ui.NewSignal(capture.DefaultAnnotationColor),
		StrokeWidth:          ui.NewSignal(capture.DefaultStrokeWidth),
		Filled:               ui.NewSignal(false),
		MosaicMode:           ui.NewSignal(capture.MosaicPixelate),
		MosaicStrength:       ui.NewSignal(capture.DefaultMosaicStrength),
		FontSize:             ui.NewSignal(capture.DefaultTextFontSize),
		TextBackground:       ui.NewSignal(true),
		TextDraft:            ui.NewSignal(""),
		TextEditing:          ui.NewSignal(false),
		WindowCaptureMode:    ui.NewSignal(domain.WindowCaptureModeRect),
		HoveredWindowTitle:   ui.NewSignal(""),
		AutoRedacting:        ui.NewSignal(false),
		AutoRedactedCount:    ui.NewSignal(0),
		BeautifySettings:     ui.NewSignal(domain.DefaultBeautifySettings()),
		BeautifyBarOpen:      ui.NewSignal(false),
		StatusToast:          ui.NewSignal(""),
		RedrawTick:           ui.NewSignal(0),
		frameBitmap:          frameBmp,
	}

	if sess != nil {
		st.LastMagnifier.Set(sess.SampleMagnifier(initCursorX, initCursorY, 5))
		if hw, ok := sess.HoveredWindow(); ok {
			title := strings.TrimSpace(hw.Title)
			if title == "" {
				title = locales.ToolsCaptureTargetWindow()
			}
			st.HoveredWindowTitle.Set(title)
		}
	}
	return st
}

/**
 * SyncFromSession 从底层 capture.Session 同步选区、阶段、撤销栈与工具状态并触发画布重绘。
 */
func (st *CaptureOverlayState) SyncFromSession() {
	if st.Session == nil {
		st.bumpRedraw()
		return
	}
	st.Phase.Set(st.Session.Phase())
	sel, ok := st.Session.Selection()
	st.Selection.Set(sel)
	st.HasSelection.Set(ok)
	st.ColorFormat.Set(st.Session.ColorFormat())
	if canvas := st.Session.Canvas(); canvas != nil {
		st.ActiveTool.Set(canvas.ActiveTool())
		st.CanUndo.Set(canvas.CanUndo())
		st.CanRedo.Set(canvas.CanRedo())
		st.SelectedAnnotationID.Set(canvas.SelectedID())
		st.NextStepNumber.Set(canvas.NextStepNumber())
	}
	st.bumpRedraw()
}

/**
 * FrameArrived 在冻结帧补齐后调用：用静止画面替换透出的实时桌面，刷新吸附与取色，
 * 并执行用户在等待期间触发的输出操作。须在 UI 线程调用。
 */
func (st *CaptureOverlayState) FrameArrived() {
	if st.Session == nil || st.Session.Phase() == capture.PhaseClosed {
		return
	}
	if frame := st.Session.Frame(); frame != nil && !frame.Bounds().Empty() {
		st.frameBitmap = frozenFrameBitmap(frame)
	}
	x, y := st.CursorX.Peek(), st.CursorY.Peek()
	st.LastMagnifier.Set(st.Session.SampleMagnifier(x, y, 5))
	if st.CursorInside.Peek() {
		st.Session.HoverAt(x, y)
	}
	st.SyncFromSession()
	if fn := st.afterFrozen; fn != nil {
		st.afterFrozen = nil
		fn()
	}
}

/**
 * whenFrozen 在画面已冻结时立即执行 fn，否则留待 FrameArrived；等待期间只保留最后一次操作。
 */
func (st *CaptureOverlayState) whenFrozen(fn func()) {
	if st.Session != nil && st.Session.AwaitingFrame() {
		st.afterFrozen = fn
		return
	}
	fn()
}

/**
 * bumpRedraw 递增画布重绘计数器，促使受托管的 Draw 画布安排下一帧绘制。
 */
func (st *CaptureOverlayState) bumpRedraw() {
	st.RedrawTick.Set(st.RedrawTick.Peek() + 1)
}

/**
 * SetActiveTool 切换当前画布标注工具，并在切换到高亮工具时自动协调默认色板。
 * @param tool 目标工具枚举。
 */
func (st *CaptureOverlayState) SetActiveTool(tool capture.ToolType) {
	if st.Session != nil && st.Session.Canvas() != nil {
		st.Session.Canvas().SetActiveTool(tool)
	}
	st.ActiveTool.Set(tool)
	if tool != capture.ToolText {
		st.TextEditing.Set(false)
	}
	if tool != capture.ToolSelect {
		st.BeautifyBarOpen.Set(false)
	}
	st.bumpRedraw()
}

/**
 * SetWindowCaptureMode 显式设置窗口吸附捕获模式（矩形裁切或窗口透明阴影）。
 * @param mode 目标窗口捕获模式。
 */
func (st *CaptureOverlayState) SetWindowCaptureMode(mode domain.WindowCaptureMode) {
	if !mode.Valid() {
		mode = domain.WindowCaptureModeRect
	}
	st.WindowCaptureMode.Set(mode)
	if st.Actions.OnToggleWindowShadow != nil {
		st.Actions.OnToggleWindowShadow(st.Session, mode)
	}
	st.bumpRedraw()
}

/**
 * ToggleWindowShadowMode 在窗口吸附悬停态按空格切换「矩形裁切」与「窗口透明阴影」捕获模式。
 * @returns 切换后的最新窗口捕获模式。
 */
func (st *CaptureOverlayState) ToggleWindowShadowMode() domain.WindowCaptureMode {
	next := domain.WindowCaptureModeWindowShadow
	if st.WindowCaptureMode.Peek() == domain.WindowCaptureModeWindowShadow {
		next = domain.WindowCaptureModeRect
	}
	st.WindowCaptureMode.Set(next)
	st.StatusToast.Set(locales.ToolsCaptureWindowMode(next.Label()))
	if st.Actions.OnToggleWindowShadow != nil {
		st.Actions.OnToggleWindowShadow(st.Session, next)
	}
	st.bumpRedraw()
	return next
}

/**
 * TriggerAutoRedact 触发画布工具栏「敏感打码」动作；已绑定 OnAutoRedact 时进入异步执行态。
 */
func (st *CaptureOverlayState) TriggerAutoRedact() {
	if st.AutoRedacting.Peek() {
		return
	}
	// 画面未定格时没有可识别的内容。不排队等待：排队只保留最后一次操作，随后的复制会顶掉打码，输出未打码的图。
	if st.Session != nil && st.Session.AwaitingFrame() {
		return
	}
	if st.Actions.OnAutoRedact != nil {
		st.AutoRedacting.Set(true)
		st.StatusToast.Set(locales.ToolsCaptureRedacting())
		st.Actions.OnAutoRedact(st.Session)
		return
	}
	st.StatusToast.Set(locales.ToolsCaptureRedactReady())
}

/**
 * SetAutoRedactDone 供上层异步敏感打码完成切回主线程后刷新状态与撤销栈提示。
 * @param count 生成的脱敏马赛克块数量。
 * @param errMsg 失败原因（为空表示成功）。
 */
func (st *CaptureOverlayState) SetAutoRedactDone(count int, errMsg string) {
	st.AutoRedacting.Set(false)
	if msg := strings.TrimSpace(errMsg); msg != "" {
		st.StatusToast.Set(locales.ToolsCaptureRedactFailed(msg))
		return
	}
	st.AutoRedactedCount.Set(max(0, count))
	if count > 0 {
		st.StatusToast.Set(locales.ToolsCaptureRedacted(count))
	} else {
		st.StatusToast.Set(locales.ToolsCaptureRedactNone())
	}
	st.SyncFromSession()
}

/**
 * SetBeautifySettings 直接设置画布初始或外部同步的本地截图美化配置。
 * @param cfg 新的美化配置。
 */
func (st *CaptureOverlayState) SetBeautifySettings(cfg domain.BeautifySettings) {
	st.BeautifySettings.Set(cfg.Normalize())
	st.bumpRedraw()
}

/**
 * ToggleBeautify 切换本地截图美化开关并同步展开或收起二级美化属性条。
 * @returns 切换后的美化开关状态。
 */
func (st *CaptureOverlayState) ToggleBeautify() bool {
	cfg := st.BeautifySettings.Peek()
	cfg.Enabled = !cfg.Enabled
	norm := cfg.Normalize()
	st.BeautifySettings.Set(norm)
	st.BeautifyBarOpen.Set(norm.Enabled)
	if norm.Enabled {
		st.ActiveTool.Set(capture.ToolSelect)
		preset := theme.ResolveBeautifyPreset(norm.PresetID)
		st.StatusToast.Set(locales.ToolsCaptureBeautifyOn(beautifyPresetLabel(preset)()))
	} else {
		st.StatusToast.Set(locales.ToolsCaptureBeautifyOff())
	}
	if st.Actions.OnBeautifyChange != nil {
		st.Actions.OnBeautifyChange(norm)
	}
	st.bumpRedraw()
	return norm.Enabled
}

/**
 * SetBeautifyPreset 切换本地截图美化背景预设并自动开启美化效果。
 * @param presetID 预设 ID（warm_amber / ice_mist / smoked_slate / pure_paper）。
 */
func (st *CaptureOverlayState) SetBeautifyPreset(presetID string) {
	st.updateBeautify(func(cfg *domain.BeautifySettings) {
		cfg.Enabled = true
		cfg.PresetID = presetID
	})
}

/**
 * SetBeautifyPadding 调整本地截图美化留白内边距（px）。
 * @param padding 目标内边距像素。
 */
func (st *CaptureOverlayState) SetBeautifyPadding(padding int) {
	st.updateBeautify(func(cfg *domain.BeautifySettings) {
		cfg.Enabled = true
		cfg.Padding = padding
	})
}

/**
 * SetBeautifyCornerRadius 调整本地截图美化主体微圆角半径（px）。
 * @param radius 目标圆角半径像素。
 */
func (st *CaptureOverlayState) SetBeautifyCornerRadius(radius int) {
	st.updateBeautify(func(cfg *domain.BeautifySettings) {
		cfg.Enabled = true
		cfg.CornerRadius = radius
	})
}

/**
 * ToggleBeautifyShadow 切换本地截图美化自然环境投影开关。
 * @returns 切换后的阴影开关状态。
 */
func (st *CaptureOverlayState) ToggleBeautifyShadow() bool {
	next := !st.BeautifySettings.Peek().ShadowEnabled
	st.updateBeautify(func(cfg *domain.BeautifySettings) {
		cfg.Enabled = true
		cfg.ShadowEnabled = next
	})
	return next
}

func (st *CaptureOverlayState) updateBeautify(mutate func(*domain.BeautifySettings)) {
	cfg := st.BeautifySettings.Peek()
	mutate(&cfg)
	norm := cfg.Normalize()
	st.BeautifySettings.Set(norm)
	if st.Actions.OnBeautifyChange != nil {
		st.Actions.OnBeautifyChange(norm)
	}
	st.bumpRedraw()
}

/**
 * ToggleColorFormat 切换放大镜与吸管取色格式（HEX 与 RGB），对应 Shift 快捷键。
 * @returns 切换后的新格式。
 */
func (st *CaptureOverlayState) ToggleColorFormat() capture.ColorFormat {
	var next capture.ColorFormat
	if st.Session != nil {
		next = st.Session.ToggleColorFormat()
		st.LastMagnifier.Set(st.Session.SampleMagnifier(st.CursorX.Peek(), st.CursorY.Peek(), 5))
	} else if st.ColorFormat.Peek() == capture.ColorFormatHEX {
		next = capture.ColorFormatRGB
	} else {
		next = capture.ColorFormatHEX
	}
	st.ColorFormat.Set(next)
	st.StatusToast.Set(locales.ToolsCaptureColorFormat(strings.ToUpper(string(next))))
	st.bumpRedraw()
	return next
}

/**
 * ToggleMosaicMode 在像素马赛克与高斯模糊之间切换，并同步更新当前选中的马赛克标注。
 * @returns 切换后的脱敏模式。
 */
func (st *CaptureOverlayState) ToggleMosaicMode() capture.MosaicMode {
	next := capture.MosaicGaussianBlur
	if st.MosaicMode.Peek() == capture.MosaicGaussianBlur {
		next = capture.MosaicPixelate
	}
	st.SetMosaicMode(next)
	return next
}

/**
 * SetMosaicMode 显式设置马赛克或高斯模糊脱敏模式，若当前选中马赛克标注则同步更新其样式。
 * @param mode 目标脱敏模式。
 */
func (st *CaptureOverlayState) SetMosaicMode(mode capture.MosaicMode) {
	if mode != capture.MosaicGaussianBlur {
		mode = capture.MosaicPixelate
	}
	st.MosaicMode.Set(mode)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		if a.Type == capture.ToolMosaic {
			a.MosaicMode = mode
		}
	})
	st.bumpRedraw()
}

/**
 * SetMosaicStrength 设置马赛克块尺寸或高斯模糊强度档位。
 * @param strength 强度整数值。
 */
func (st *CaptureOverlayState) SetMosaicStrength(strength int) {
	if strength < 4 {
		strength = 4
	}
	st.MosaicStrength.Set(strength)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		if a.Type == capture.ToolMosaic {
			a.MosaicStrength = strength
		}
	})
	st.bumpRedraw()
}

/**
 * ToggleFilled 切换矩形与椭圆的空心描边 / 实心填充模式。
 * @returns 切换后的填充标志。
 */
func (st *CaptureOverlayState) ToggleFilled() bool {
	next := !st.Filled.Peek()
	st.SetFilled(next)
	return next
}

/**
 * SetFilled 显式设置矩形与椭圆是否实心填充，并同步更新当前选中同类标注。
 * @param filled true 为实心，false 为空心。
 */
func (st *CaptureOverlayState) SetFilled(filled bool) {
	st.Filled.Set(filled)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		if a.Type == capture.ToolRect || a.Type == capture.ToolEllipse {
			a.Filled = filled
		}
	})
	st.bumpRedraw()
}

/**
 * SetStrokeColor 更新画布当前标注颜色，并同步应用至当前选中的矢量标注。
 * @param hex 十六进制颜色值。
 */
func (st *CaptureOverlayState) SetStrokeColor(hex string) {
	hex = strings.TrimSpace(hex)
	if hex == "" {
		return
	}
	st.StrokeColor.Set(hex)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		a.Color = hex
	})
	st.bumpRedraw()
}

/**
 * SetStrokeWidth 更新画布当前标注线宽，并同步应用至当前选中的矢量标注。
 * @param w 逻辑线宽（pt）。
 */
func (st *CaptureOverlayState) SetStrokeWidth(w float64) {
	if w <= 0 {
		w = capture.DefaultStrokeWidth
	}
	st.StrokeWidth.Set(w)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		a.StrokeWidth = w
	})
	st.bumpRedraw()
}

/**
 * SetFontSize 更新文字标注字号，并同步应用至当前选中的文字标注。
 * @param sz 逻辑字号（pt）。
 */
func (st *CaptureOverlayState) SetFontSize(sz float64) {
	if sz <= 0 {
		sz = capture.DefaultTextFontSize
	}
	st.FontSize.Set(sz)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		if a.Type == capture.ToolText {
			a.FontSize = sz
		}
	})
	st.bumpRedraw()
}

/**
 * ToggleTextBackground 切换文字标注半透明圆角背景框显示。
 * @returns 切换后的开关状态。
 */
func (st *CaptureOverlayState) ToggleTextBackground() bool {
	next := !st.TextBackground.Peek()
	st.TextBackground.Set(next)
	st.updateSelectedAnnotation(func(a *capture.Annotation) {
		if a.Type == capture.ToolText {
			a.TextBackground = next
		}
	})
	st.bumpRedraw()
	return next
}

/**
 * updateSelectedAnnotation 若当前存在已选中矢量标注，则通过画布记录撤销快照并更新属性。
 */
func (st *CaptureOverlayState) updateSelectedAnnotation(mutate func(*capture.Annotation)) {
	if st.Session == nil || st.Session.Canvas() == nil {
		return
	}
	id := st.Session.Canvas().SelectedID()
	if id == "" {
		return
	}
	if _, ok := st.Session.Canvas().UpdateAnnotation(id, mutate); ok {
		st.SyncFromSession()
	}
}

/**
 * Undo 执行单步矢量标注撤销（⌘Z）。
 * @returns 是否成功撤销。
 */
func (st *CaptureOverlayState) Undo() bool {
	if st.Session == nil || st.Session.Canvas() == nil {
		return false
	}
	ok := st.Session.Canvas().Undo()
	if ok {
		st.SyncFromSession()
	}
	return ok
}

/**
 * Redo 执行单步矢量标注重做（⌘⇧Z）。
 * @returns 是否成功重做。
 */
func (st *CaptureOverlayState) Redo() bool {
	if st.Session == nil || st.Session.Canvas() == nil {
		return false
	}
	ok := st.Session.Canvas().Redo()
	if ok {
		st.SyncFromSession()
	}
	return ok
}

/**
 * DeleteSelectedAnnotation 删除当前选中的矢量标注对象（Delete / Backspace）。
 * @returns 是否找到并删除成功。
 */
func (st *CaptureOverlayState) DeleteSelectedAnnotation() bool {
	if st.Session == nil || st.Session.Canvas() == nil {
		return false
	}
	id := st.Session.Canvas().SelectedID()
	if id == "" {
		return false
	}
	ok := st.Session.Canvas().DeleteAnnotation(id)
	if ok {
		st.SyncFromSession()
	}
	return ok
}

/**
 * NudgeSelection 在区域截图编辑态下按逻辑像素步长微调选区位置（方向键 1px 微调）。
 * @param dx 水平逻辑偏移量（pt）。
 * @param dy 垂直逻辑偏移量（pt）。
 */
func (st *CaptureOverlayState) NudgeSelection(dx, dy float64) {
	if st.Mode != CaptureModeRegionOverlay || st.Session == nil {
		return
	}
	if !st.HasSelection.Peek() {
		return
	}
	st.Session.NudgeSelection(dx, dy)
	st.SyncFromSession()
}

/**
 * PickColorAtCursor 采样当前光标所在像素色值并触发 OnPickColor 回调。
 * @param exitAfter 为 true 时表示按 Q 取色后自动结束遮罩会话。
 * @returns 本次采样得到的 MagnifierSample。
 */
func (st *CaptureOverlayState) PickColorAtCursor(exitAfter bool) capture.MagnifierSample {
	var sample capture.MagnifierSample
	if st.Session != nil && st.Session.AwaitingFrame() {
		st.whenFrozen(func() { st.PickColorAtCursor(exitAfter) })
		return sample
	}
	if st.Session != nil {
		sample = st.Session.SampleMagnifier(st.CursorX.Peek(), st.CursorY.Peek(), 5)
		st.LastMagnifier.Set(sample)
	}
	if sample.Formatted != "" {
		st.StatusToast.Set(locales.ToolsCaptureColorPicked(sample.Formatted))
	}
	if st.Actions.OnPickColor != nil {
		st.Actions.OnPickColor(st.Session, sample, exitAfter)
	}
	if exitAfter && st.Session != nil {
		st.Session.Close()
		st.SyncFromSession()
	} else {
		st.bumpRedraw()
	}
	return sample
}

/**
 * CommitTextAt 将当前文字草稿框内容落点添加到选区画布的指定局部坐标位置。
 * @param localX 选区局部逻辑水平坐标。
 * @param localY 选区局部逻辑垂直坐标。
 * @returns 新建文字标注副本及是否提交成功。
 */
func (st *CaptureOverlayState) CommitTextAt(localX, localY float64) (capture.Annotation, bool) {
	if st.Session == nil || st.Session.Canvas() == nil {
		return capture.Annotation{}, false
	}
	txt := strings.TrimSpace(st.TextDraft.Peek())
	if txt == "" {
		return capture.Annotation{}, false
	}
	ann := st.Session.Canvas().AddAnnotation(capture.Annotation{
		Type:           capture.ToolText,
		Bounds:         domain.Rect{X: localX, Y: localY},
		Text:           txt,
		Color:          st.StrokeColor.Peek(),
		FontSize:       st.FontSize.Peek(),
		TextBackground: st.TextBackground.Peek(),
	})
	st.TextDraft.Set("")
	st.TextEditing.Set(false)
	st.hasPendingTextPt = false
	st.SyncFromSession()
	return ann, true
}

/**
 * TriggerCopy 触发复制完成回调（↵ / ⌘C / 复制按钮）。
 */
func (st *CaptureOverlayState) TriggerCopy() {
	if st.Actions.OnCopy != nil {
		st.whenFrozen(func() { st.Actions.OnCopy(st.Session) })
	}
}

/**
 * TriggerSave 触发保存截图回调（S / 保存按钮）。
 */
func (st *CaptureOverlayState) TriggerSave() {
	if st.Actions.OnSave != nil {
		st.whenFrozen(func() { st.Actions.OnSave(st.Session) })
	}
}

/**
 * TriggerPin 触发贴到桌面回调（R / 贴图按钮）。
 */
func (st *CaptureOverlayState) TriggerPin() {
	if st.Actions.OnPin != nil {
		st.whenFrozen(func() { st.Actions.OnPin(st.Session) })
	}
}

/**
 * TriggerOCR 触发离线 OCR 提字回调。
 */
func (st *CaptureOverlayState) TriggerOCR() {
	if st.Actions.OnOCR != nil {
		st.whenFrozen(func() { st.Actions.OnOCR(st.Session) })
	}
}

/**
 * TriggerSwitchToScrollCapture 触发从区域截图工具栏携当前选区转入滚动长截图。
 */
func (st *CaptureOverlayState) TriggerSwitchToScrollCapture() {
	if st.Actions.OnSwitchToScrollCapture != nil {
		st.Actions.OnSwitchToScrollCapture(st.Session)
		return
	}
	st.StatusToast.Set(locales.ToolsCaptureScrollReady())
}

/**
 * TriggerOverwrite 在二次标注模式触发覆盖原卡片回调。
 */
func (st *CaptureOverlayState) TriggerOverwrite() {
	if st.Actions.OnOverwriteOriginal != nil {
		st.Actions.OnOverwriteOriginal(st.Session)
	}
}

/**
 * TriggerSaveAsNew 在二次标注模式触发另存为新记录回调。
 */
func (st *CaptureOverlayState) TriggerSaveAsNew() {
	if st.Actions.OnSaveAsNew != nil {
		st.Actions.OnSaveAsNew(st.Session)
	}
}

/**
 * TriggerCancel 取消并关闭当前截图会话（Esc / 取消按钮）。
 */
func (st *CaptureOverlayState) TriggerCancel() {
	if st.Session != nil {
		st.Session.Close()
		st.SyncFromSession()
	}
	if st.Actions.OnCancel != nil {
		st.Actions.OnCancel(st.Session)
	}
}

/**
 * CaptureOverlayView 构建多屏冻结截图遮罩与二次标注编辑器的完整 MyGo 原生视图。
 * 视图严格遵循单次构建原则：冻结底图仅转换一次 Bitmap，画布绘制全部在 Draw 中通过 Peek 读取并由 Watch 驱动 Repaint。
 * @param st 截图标注状态模型。
 * @returns 供 MyGo 窗口或 ui.NewTester 使用的视图构建函数。
 */
func CaptureOverlayView(st *CaptureOverlayState) func() {
	return func() {
		onLanguageSwitch(func() { st.StatusToast.Set("") })
		var canvasEl ui.Element

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Focusable().
			AutoFocus().
			OnKey(func(k ui.KeyEvent) bool {
				return st.handleRawKeyDown(k)
			}).
			OnKeyUp(func(k ui.KeyEvent) bool {
				if k.Code == ui.CodeShiftLeft || k.Code == ui.CodeShiftRight {
					st.shiftHeld = false
					return true
				}
				return false
			}).
			Style(
				s.Position(s.Relative),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Overflow(s.Clip),
				s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.Background })),
			).
			Children(func() {
				// 注册截图画布单键与组合键快捷键。
				registerCaptureShortcuts(st)

				// 仅在重绘计数或主题变化时按需重绘画布，避免重建组件树。
				type repaintKey struct {
					tick    int
					themeID string
					lang    string
				}
				ui.Watch(func() repaintKey {
					return repaintKey{
						tick:    st.RedrawTick.Get(),
						themeID: st.Theme.Get().ID,
						// 放大镜提示由画布直接绘制，语言变化时须主动重绘。
						lang: i18n.Locale(),
					}
				}, func(_, _ repaintKey) {
					if canvasEl.Valid() {
						canvasEl.Repaint()
					}
				})

				// 主交互画布：承载冻结底图、遮罩、选区锚点、放大镜与 9 类矢量标注实时渲染。
				canvasEl = ui.Box().
					Label(locales.ToolsCaptureCanvasLabel).
					Style(
						s.Position(s.Absolute),
						s.Insets(0),
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Cursor(s.CursorCrosshair),
					).
					OnHover(func(in bool) {
						st.CursorInside.Set(in)
						st.bumpRedraw()
					}).
					OnPointerMove(func(x, y float32) {
						st.handleCanvasHoverMove(canvasEl, x, y)
					}).
					OnPointer(func(ev ui.PointerEvent) {
						st.handleCanvasPointer(canvasEl, ev)
					}).
					Draw(func(p *ui.Painter, r ui.Rect) {
						st.paintOverlayCanvas(p, r)
					})

				// 轻量状态反馈浮条（顶部居中无边框毛玻璃胶囊）。
				ui.Show(func() bool {
					return strings.TrimSpace(st.StatusToast.Get()) != ""
				}, func() {
					ui.Row().
						Style(
							s.Position(s.Absolute),
							s.Top(14),
							s.Left(14),
							s.Padding(6, 14),
							s.Radius(9999),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
								return t.CapsuleGlass.WithAlpha(0.92)
							})),
							bindSignalShadow(st.Theme),
						).
						Children(func() {
							ui.Text(st.StatusToast).Style(
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
							)
						})
				})

				// 窗口吸附悬停态下的「窗口透明阴影 / 矩形裁切」空格切换胶囊提示。
				ui.Show(func() bool {
					return st.Mode == CaptureModeRegionOverlay &&
						st.Phase.Get() == capture.PhaseHover &&
						strings.TrimSpace(st.HoveredWindowTitle.Get()) != ""
				}, func() {
					ui.Row().
						Style(
							s.Position(s.Absolute),
							s.Top(14),
							s.Left(0),
							s.Right(0),
							s.Justify(s.Center),
						).
						Children(func() {
							ui.ButtonBase().
								Label(locales.ToolsCaptureShadowToggleLabel).
								OnClick(func() {
									st.ToggleWindowShadowMode()
								}).
								Style(
									s.Padding(6, 14),
									s.Radius(9999),
									s.Gap(8),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
										return t.CapsuleGlass.WithAlpha(0.94)
									})),
									bindSignalShadow(st.Theme),
								).
								Children(func() {
									renderSVGIcon(IconWindowShadow, 15, func() s.Color {
										t := st.Theme.Get()
										if st.WindowCaptureMode.Get() == domain.WindowCaptureModeWindowShadow {
											return t.AccentText.ToStyleColor()
										}
										return t.TextSecondary.ToStyleColor()
									})
									ui.Text(func() string {
										return locales.ToolsCaptureWindowHint(
											st.HoveredWindowTitle.Get(),
											st.WindowCaptureMode.Get().Label(),
										)
									}).Style(
										sansFontAttr(),
										s.FontSize(12),
										s.FontWeight(s.Medium),
										s.TextColor(func() s.Color {
											t := st.Theme.Get()
											if st.WindowCaptureMode.Get() == domain.WindowCaptureModeWindowShadow {
												return t.AccentText.ToStyleColor()
											}
											return t.TextPrimary.ToStyleColor()
										}),
									)
								})
						})
				})

				// 选区确立后展示无边框毛玻璃胶囊标注工具栏与轻量化二级属性条。
				ui.Show(func() bool {
					return st.Phase.Get() == capture.PhaseEditing && st.HasSelection.Get()
				}, func() {
					captureFloatingToolbar(st)
				})
			})
	}
}

/**
 * registerCaptureShortcuts 绑定画布单键（默认 1~9、Q、R、S，可自定义）与编辑组合键（↵、⌘C、⌘Z、⌘⇧Z、Delete/Backspace、方向键、Esc）。
 */
func registerCaptureShortcuts(st *CaptureOverlayState) {
	canUseSingleKey := func() bool {
		return !st.TextEditing.Peek()
	}

	// 单键切换工具与触发输出动作，键位来自偏好设置。
	bind := func(action domain.CanvasAction, run func()) {
		key, ok := canvasKey(st.CanvasKeys[action])
		if !ok {
			return
		}
		ui.Shortcut(0, key, func() {
			if canUseSingleKey() {
				run()
			}
		})
	}
	for action, tool := range map[domain.CanvasAction]capture.ToolType{
		domain.CanvasActionRect:       capture.ToolRect,
		domain.CanvasActionEllipse:    capture.ToolEllipse,
		domain.CanvasActionArrow:      capture.ToolArrow,
		domain.CanvasActionBrush:      capture.ToolBrush,
		domain.CanvasActionMosaic:     capture.ToolMosaic,
		domain.CanvasActionText:       capture.ToolText,
		domain.CanvasActionHighlight:  capture.ToolHighlight,
		domain.CanvasActionStep:       capture.ToolStep,
		domain.CanvasActionEyedropper: capture.ToolEyedropper,
	} {
		bind(action, func() { st.SetActiveTool(tool) })
	}
	// 像素取色（区域模式默认取色并退出）。
	bind(domain.CanvasActionPickColor, func() {
		exitAfter := st.Mode == CaptureModeRegionOverlay && st.ActiveTool.Peek() != capture.ToolEyedropper
		st.PickColorAtCursor(exitAfter)
	})
	bind(domain.CanvasActionPin, st.TriggerPin)
	// 保存（二次标注模式另存为新记录）。
	bind(domain.CanvasActionSave, func() {
		if st.Mode == CaptureModeImageEditor {
			st.TriggerSaveAsNew()
		} else {
			st.TriggerSave()
		}
	})

	// Enter 与 ⌘C 触发复制完成（二次标注模式执行覆盖原卡片）。
	confirmAction := func() {
		if st.Mode == CaptureModeImageEditor {
			st.TriggerOverwrite()
		} else {
			st.TriggerCopy()
		}
	}
	ui.Shortcut(0, ui.KeyEnter, func() {
		if canUseSingleKey() {
			confirmAction()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyC, func() {
		if canUseSingleKey() {
			confirmAction()
		}
	})

	// ⌘Z / ⌘⇧Z 撤销重做。
	ui.Shortcut(ui.Cmd, ui.KeyZ, func() {
		if canUseSingleKey() {
			st.Undo()
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ, func() {
		if canUseSingleKey() {
			st.Redo()
		}
	})

	// Delete / Backspace 删除当前选中的矢量标注。
	ui.Shortcut(0, ui.KeyDelete, func() {
		if canUseSingleKey() {
			st.DeleteSelectedAnnotation()
		}
	})
	ui.Shortcut(0, ui.KeyBackspace, func() {
		if canUseSingleKey() {
			st.DeleteSelectedAnnotation()
		}
	})

	// 方向键 1px 微调选区位置。
	ui.Shortcut(0, ui.KeyLeft, func() {
		if canUseSingleKey() {
			st.NudgeSelection(-1, 0)
		}
	})
	ui.Shortcut(0, ui.KeyRight, func() {
		if canUseSingleKey() {
			st.NudgeSelection(1, 0)
		}
	})
	ui.Shortcut(0, ui.KeyUp, func() {
		if canUseSingleKey() {
			st.NudgeSelection(0, -1)
		}
	})
	ui.Shortcut(0, ui.KeyDown, func() {
		if canUseSingleKey() {
			st.NudgeSelection(0, 1)
		}
	})

	// 空格在窗口吸附悬停态切换「矩形裁切」与「窗口透明阴影」捕获模式。
	ui.Shortcut(0, ui.KeySpace, func() {
		if canUseSingleKey() && st.Mode == CaptureModeRegionOverlay && st.Phase.Peek() == capture.PhaseHover {
			st.ToggleWindowShadowMode()
		}
	})

	// Esc 退出文字编辑态或取消关闭整个截图遮罩。
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st.TextEditing.Peek() {
			st.TextEditing.Set(false)
			return
		}
		st.TriggerCancel()
	})
}

/**
 * handleRawKeyDown 处理修饰键单独按下事件：
 * 按下 Shift 时记录按住状态（用于椭圆正圆约束），并在非文字编辑且非拖拽绘制中切换放大镜 HEX/RGB 格式。
 */
func (st *CaptureOverlayState) handleRawKeyDown(k ui.KeyEvent) bool {
	if k.Code == ui.CodeShiftLeft || k.Code == ui.CodeShiftRight {
		st.shiftHeld = true
		if !k.Repeat && !st.TextEditing.Peek() && st.dragMode != dragModeDrawingAnnotation {
			st.ToggleColorFormat()
		}
		return true
	}
	return false
}

/**
 * handleCanvasHoverMove 处理未按压鼠标时的悬停移动：实时更新放大镜像素采样并执行窗口吸附命中检测。
 */
func (st *CaptureOverlayState) handleCanvasHoverMove(canvasEl ui.Element, x, y float32) {
	if st.Session == nil {
		return
	}
	bounds := canvasEl.Bounds()
	w, h := bounds.W, bounds.H
	if w <= 0 {
		w = st.lastCanvasW
	}
	if h <= 0 {
		h = st.lastCanvasH
	}
	gx, gy := st.canvasPointToGlobal(x, y, w, h)
	st.CursorX.Set(gx)
	st.CursorY.Set(gy)
	st.CursorInside.Set(true)
	st.LastMagnifier.Set(st.Session.SampleMagnifier(gx, gy, 5))
	if st.Session.Phase() == capture.PhaseHover && st.Mode == CaptureModeRegionOverlay {
		st.Session.HoverAt(gx, gy)
		if hw, ok := st.Session.HoveredWindow(); ok {
			title := strings.TrimSpace(hw.Title)
			if title == "" {
				title = locales.ToolsCaptureTargetWindow()
			}
			st.HoveredWindowTitle.Set(title)
		} else {
			st.HoveredWindowTitle.Set("")
		}
	}
	st.bumpRedraw()
}

/**
 * handleCanvasPointer 统一分发主画布上的悬停吸附、框选、8 向边角微调、选区移动与 9 类矢量标注指针交互。
 */
func (st *CaptureOverlayState) handleCanvasPointer(canvasEl ui.Element, ev ui.PointerEvent) {
	if st.Session == nil {
		return
	}
	bounds := canvasEl.Bounds()
	w, h := bounds.W, bounds.H
	if w <= 0 {
		w = st.lastCanvasW
	}
	if h <= 0 {
		h = st.lastCanvasH
	}
	gx, gy := st.canvasPointToGlobal(ev.X, ev.Y, w, h)
	st.CursorX.Set(gx)
	st.CursorY.Set(gy)
	st.CursorInside.Set(true)
	st.shiftHeld = ev.Mods&ui.Shift != 0

	phase := st.Session.Phase()

	switch ev.Kind {
	case ui.PointerMove:
		st.LastMagnifier.Set(st.Session.SampleMagnifier(gx, gy, 5))
		switch st.dragMode {
		case dragModeNone:
			if phase == capture.PhaseHover && st.Mode == CaptureModeRegionOverlay {
				st.Session.HoverAt(gx, gy)
				if hw, ok := st.Session.HoveredWindow(); ok {
					title := strings.TrimSpace(hw.Title)
					if title == "" {
						title = locales.ToolsCaptureTargetWindow()
					}
					st.HoveredWindowTitle.Set(title)
				} else {
					st.HoveredWindowTitle.Set("")
				}
			}
		case dragModeSelecting:
			st.Session.UpdateDrag(gx, gy)
			st.SyncFromSession()
			return
		case dragModeResizingSelection:
			dx := gx - st.dragPrevGlobalX
			dy := gy - st.dragPrevGlobalY
			st.dragPrevGlobalX = gx
			st.dragPrevGlobalY = gy
			st.Session.ResizeSelection(st.activeHandle, dx, dy)
			st.SyncFromSession()
			return
		case dragModeMovingSelection:
			dx := gx - st.dragPrevGlobalX
			dy := gy - st.dragPrevGlobalY
			st.dragPrevGlobalX = gx
			st.dragPrevGlobalY = gy
			st.Session.NudgeSelection(dx, dy)
			st.SyncFromSession()
			return
		case dragModeMovingAnnotation:
			dx := gx - st.dragPrevGlobalX
			dy := gy - st.dragPrevGlobalY
			st.dragPrevGlobalX = gx
			st.dragPrevGlobalY = gy
			if st.movingAnnID != "" && st.Session.Canvas() != nil {
				st.Session.Canvas().MoveAnnotation(st.movingAnnID, dx, dy)
				st.SyncFromSession()
			}
			return
		case dragModeDrawingAnnotation:
			st.updateDraftAnnotation(gx, gy)
			st.bumpRedraw()
			return
		}
		st.bumpRedraw()

	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		st.LastMagnifier.Set(st.Session.SampleMagnifier(gx, gy, 5))

		if phase == capture.PhaseHover && st.Mode == CaptureModeRegionOverlay {
			st.Session.HoverAt(gx, gy)
			st.Session.BeginDrag(gx, gy)
			st.dragMode = dragModeSelecting
			st.dragStartGlobalX = gx
			st.dragStartGlobalY = gy
			st.dragPrevGlobalX = gx
			st.dragPrevGlobalY = gy
			st.SyncFromSession()
			return
		}

		if phase != capture.PhaseEditing {
			return
		}

		tool := st.ActiveTool.Peek()
		sel, hasSel := st.Session.Selection()
		if !hasSel {
			return
		}

		// 吸管工具点击即取色，不强制关闭编辑会话。
		if tool == capture.ToolEyedropper {
			st.PickColorAtCursor(false)
			return
		}

		// 选择态：优先命中 8 向选区微调锚点 -> 已有标注 -> 选区整体移动。
		if tool == capture.ToolSelect {
			if st.Mode == CaptureModeRegionOverlay {
				if handle := hitTestSelectionHandles(sel, gx, gy, 8.0); handle != capture.HandleNone {
					st.dragMode = dragModeResizingSelection
					st.activeHandle = handle
					st.dragPrevGlobalX = gx
					st.dragPrevGlobalY = gy
					return
				}
			}

			lx := gx - sel.X
			ly := gy - sel.Y
			if canvas := st.Session.Canvas(); canvas != nil {
				if hit, ok := canvas.HitTestAnnotation(lx, ly); ok {
					canvas.SelectAnnotation(hit.ID)
					st.dragMode = dragModeMovingAnnotation
					st.movingAnnID = hit.ID
					st.dragPrevGlobalX = gx
					st.dragPrevGlobalY = gy
					st.SyncFromSession()
					return
				}
				canvas.SelectAnnotation("")
			}

			if st.Mode == CaptureModeRegionOverlay && pointInDomainRect(gx, gy, sel) {
				st.dragMode = dragModeMovingSelection
				st.dragPrevGlobalX = gx
				st.dragPrevGlobalY = gy
			}
			st.SyncFromSession()
			return
		}

		// 标注工具作用于选区局部坐标系。
		lx := clampFloatLocal(gx-sel.X, 0, sel.Width)
		ly := clampFloatLocal(gy-sel.Y, 0, sel.Height)

		switch tool {
		case capture.ToolStep:
			if canvas := st.Session.Canvas(); canvas != nil {
				r := capture.DefaultStepRadius
				canvas.AddAnnotation(capture.Annotation{
					Type:       capture.ToolStep,
					Bounds:     domain.Rect{X: lx - r, Y: ly - r, Width: r * 2, Height: r * 2},
					Color:      st.StrokeColor.Peek(),
					StepRadius: r,
					StepStyle:  capture.StepStyleFilled,
				})
				st.SyncFromSession()
			}
			return

		case capture.ToolText:
			st.pendingTextPos = capture.Point{X: lx, Y: ly}
			st.hasPendingTextPt = true
			if strings.TrimSpace(st.TextDraft.Peek()) != "" {
				st.CommitTextAt(lx, ly)
			} else if st.textInputEl.Valid() {
				st.textInputEl.Focus()
			}
			return

		default:
			st.beginDraftAnnotation(tool, lx, ly)
			st.dragMode = dragModeDrawingAnnotation
			st.dragStartLocalX = lx
			st.dragStartLocalY = ly
			st.bumpRedraw()
		}

	case ui.PointerRelease, ui.PointerCancel:
		switch st.dragMode {
		case dragModeSelecting:
			st.Session.EndDrag()
			st.SyncFromSession()
		case dragModeDrawingAnnotation:
			if ev.Kind == ui.PointerRelease {
				st.commitDraftAnnotation()
			}
			st.draftAnnotation = nil
			st.SyncFromSession()
		}
		st.dragMode = dragModeNone
		st.activeHandle = capture.HandleNone
		st.movingAnnID = ""
		st.bumpRedraw()
	}
}

/**
 * beginDraftAnnotation 初始化鼠标按下瞬间的实时预览矢量草稿对象。
 */
func (st *CaptureOverlayState) beginDraftAnnotation(tool capture.ToolType, lx, ly float64) {
	colorHex := st.StrokeColor.Peek()
	if tool == capture.ToolHighlight && colorHex == capture.DefaultAnnotationColor {
		colorHex = capture.DefaultHighlightColor
	}
	draft := &capture.Annotation{
		Type:            tool,
		Bounds:          domain.Rect{X: lx, Y: ly, Width: 0, Height: 0},
		Color:           colorHex,
		StrokeWidth:     st.StrokeWidth.Peek(),
		CornerRadius:    6,
		Filled:          st.Filled.Peek(),
		Opacity:         1.0,
		MosaicMode:      st.MosaicMode.Peek(),
		MosaicBrushSize: capture.DefaultMosaicBrushSize,
		MosaicStrength:  st.MosaicStrength.Peek(),
	}
	switch tool {
	case capture.ToolArrow:
		draft.Start = capture.Point{X: lx, Y: ly}
		draft.End = capture.Point{X: lx, Y: ly}
	case capture.ToolBrush:
		draft.Points = []capture.Point{{X: lx, Y: ly}}
	case capture.ToolHighlight:
		draft.Opacity = capture.DefaultHighlightOpacity
	}
	st.draftAnnotation = draft
}

/**
 * updateDraftAnnotation 在拖拽过程中更新当前矢量标注草稿（椭圆支持 Shift 锁定正圆）。
 */
func (st *CaptureOverlayState) updateDraftAnnotation(gx, gy float64) {
	if st.draftAnnotation == nil || st.Session == nil {
		return
	}
	sel, ok := st.Session.Selection()
	if !ok {
		return
	}
	lx := clampFloatLocal(gx-sel.X, 0, sel.Width)
	ly := clampFloatLocal(gy-sel.Y, 0, sel.Height)

	d := st.draftAnnotation
	switch d.Type {
	case capture.ToolArrow:
		d.End = capture.Point{X: lx, Y: ly}
		d.Bounds = capture.NormalizeRect(domain.Rect{
			X:      d.Start.X,
			Y:      d.Start.Y,
			Width:  d.End.X - d.Start.X,
			Height: d.End.Y - d.Start.Y,
		})
	case capture.ToolBrush:
		d.Points = append(d.Points, capture.Point{X: lx, Y: ly})
	case capture.ToolEllipse:
		if st.shiftHeld {
			d.Bounds = capture.ConstrainSquareRect(st.dragStartLocalX, st.dragStartLocalY, lx, ly)
		} else {
			d.Bounds = capture.NormalizeRect(domain.Rect{
				X:      st.dragStartLocalX,
				Y:      st.dragStartLocalY,
				Width:  lx - st.dragStartLocalX,
				Height: ly - st.dragStartLocalY,
			})
		}
	default:
		d.Bounds = capture.NormalizeRect(domain.Rect{
			X:      st.dragStartLocalX,
			Y:      st.dragStartLocalY,
			Width:  lx - st.dragStartLocalX,
			Height: ly - st.dragStartLocalY,
		})
	}
}

/**
 * commitDraftAnnotation 在指针抬起时将有效草稿正式写入画布撤销历史栈。
 */
func (st *CaptureOverlayState) commitDraftAnnotation() {
	if st.draftAnnotation == nil || st.Session == nil || st.Session.Canvas() == nil {
		return
	}
	d := st.draftAnnotation.Clone()
	switch d.Type {
	case capture.ToolBrush:
		if len(d.Points) < 2 {
			return
		}
		d.Points = capture.SmoothPoints(d.Points)
	case capture.ToolArrow:
		if math.Hypot(d.End.X-d.Start.X, d.End.Y-d.Start.Y) < 3 {
			return
		}
	default:
		if d.Bounds.Width < 2 || d.Bounds.Height < 2 {
			return
		}
	}
	st.Session.Canvas().AddAnnotation(d)
}

const (
	/** captureToolbarGap 为工具栏与选区外缘、以及两层胶囊之间的间距。 */
	captureToolbarGap = 10
	/** captureToolbarMargin 为工具栏距画布边缘的最小留白。 */
	captureToolbarMargin = 8
	/** captureAttrBarReserve 为属性条预留的高度。属性条收起时也计入避让，展开后主工具栏不会从指针下移走。 */
	captureAttrBarReserve = 40
	/** captureBarRadius 为胶囊圆角。单行时等于半高，与全圆角一致；按钮换成多行后仍是规整的圆角面板。 */
	captureBarRadius = 21
	/** selectionBadgeRoom 为选区尺寸标注占用的高度。 */
	selectionBadgeRoom = 22
)

/**
 * captureToolbarPlacer 按实测尺寸摆放主工具栏与二级属性条。两者在画布放不下时各自换行，
 * 因此任何语言、任何选区位置下全部按钮都留在屏幕内。
 */
type captureToolbarPlacer struct {
	st        *CaptureOverlayState
	main, sub ui.Element
}

/** ContentSize 返回零，容器本身铺满画布，不由内容决定尺寸。 */
func (p *captureToolbarPlacer) ContentSize() (float32, float32) { return 0, 0 }

/**
 * Place 以整组高度选择停靠位置：下方外缘、上方外缘、选区内底缘（Product.md 3.2）。主工具栏始终紧邻选区，
 * 停在下方时属性条排在其下，其余情况排在其上，不遮挡主工具栏。
 */
func (p *captureToolbarPlacer) Place(w, h float32) {
	availW := max(w-2*captureToolbarMargin, 1)
	measure := func(el ui.Element) (float32, float32) {
		bw, _ := el.MeasureWithin(availW, 1e30)
		// 按钮宽度带小数，刚好等宽时取整误差会让组内最后一项换行，多留一点。
		bw = min(float32(math.Ceil(float64(bw)))+1, availW)
		_, bh := el.MeasureWithin(bw, 1e30)
		return bw, bh
	}
	mainW, mainH := measure(p.main)
	subW, subH := measure(p.sub)

	sel := p.st.canvasSelection(float64(w), float64(h))
	bounds := domain.Rect{X: captureToolbarMargin, Y: captureToolbarMargin, Width: float64(availW), Height: max(float64(h)-2*captureToolbarMargin, 1)}
	group := float64(mainH + captureToolbarGap + max(subH, captureAttrBarReserve))
	pos := capture.ComputeToolbarRect(bounds, sel, float64(mainW), group, captureToolbarGap)

	x, mainY := float32(pos.X), float32(pos.Y)
	subY := mainY + mainH + captureToolbarGap
	if pos.Y+group <= sel.Y {
		// 选区左上角外侧是尺寸标注，空间足够时让到它上方。
		pos.Y = max(pos.Y-selectionBadgeRoom, captureToolbarMargin)
	}
	if pos.Y < sel.Y+sel.Height {
		subY = float32(pos.Y+group) - mainH - captureToolbarGap - subH
		mainY = float32(pos.Y+group) - mainH
	}
	p.main.Place(x, mainY, mainW, mainH)
	p.sub.Place(min(x, max(w-captureToolbarMargin-subW, captureToolbarMargin)), subY, subW, subH)
}

/**
 * canvasSelection 返回选区在画布局部坐标中的矩形。画布与显示器逻辑尺寸不一致时按比例换算。
 */
func (st *CaptureOverlayState) canvasSelection(w, h float64) domain.Rect {
	if st.Session == nil {
		return st.Selection.Peek()
	}
	sel, _ := st.Session.Selection()
	disp := capture.ScreenRectToDomainRect(st.Session.Display().LogicalBounds)
	if disp.Width <= 0 || disp.Height <= 0 {
		return sel
	}
	sx, sy := w/disp.Width, h/disp.Height
	return domain.Rect{X: (sel.X - disp.X) * sx, Y: (sel.Y - disp.Y) * sy, Width: sel.Width * sx, Height: sel.Height * sy}
}

/** captureToolbarDot 渲染工具栏内的轻量中点分隔，拒绝实线分割。 */
func captureToolbarDot(th *ui.Signal[theme.Theme]) {
	ui.Text(theme.MetaSeparator).Style(
		s.FontSize(11),
		s.TextColor(bindSignalThemeColor(th, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
	)
}

/** captureToolbarGroup 把相关按钮编为一组，空间不足时整组换行。最宽的一组约 450 点，小于标注窗口的最小宽度。 */
func captureToolbarGroup(buttons func()) {
	ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Shrink(0)).Children(buttons)
}

/**
 * captureFloatingToolbar 渲染符合 DESIGN.md 6.1 节的无边框毛玻璃胶囊主工具栏与轻量化二级属性条，
 * 彻底无边框（零 1px 硬边与实线分割）。位置由 captureToolbarPlacer 按实测尺寸计算。
 */
func captureFloatingToolbar(st *CaptureOverlayState) {
	placer := &captureToolbarPlacer{st: st}
	layer := ui.Box().
		PassThrough(true).
		Style(s.Position(s.Absolute), s.Insets(0), s.Width(s.Fill), s.Height(s.Fill)).
		Placer(placer)
	ui.Watch(st.Selection.Get, func(_, _ domain.Rect) { layer.Relayout() })
	layer.
		Children(func() {
			// 第一层：无边框毛玻璃胶囊主工具栏。
			placer.main = ui.Row().
				Label(locales.ToolsCaptureToolbarLabel).
				Style(
					s.Align(s.Center),
					s.Padding(6, 12),
					s.Radius(captureBarRadius),
					s.Gap(4),
					s.Wrap(true),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
						return t.CapsuleGlass.WithAlpha(0.94)
					})),
					bindSignalShadow(st.Theme),
				).
				Children(func() {
					captureToolbarGroup(func() {
						// 9 类标注工具按钮（单色线性 SVG 图标 + 激活态主题微光圆底，无硬边框）。
						tools := []struct {
							tool  capture.ToolType
							icon  *ui.SVG
							label func() string
						}{
							{capture.ToolRect, IconToolRect, locales.ToolsCaptureToolRect},
							{capture.ToolEllipse, IconToolEllipse, locales.ToolsCaptureToolEllipse},
							{capture.ToolArrow, IconToolArrow, locales.ToolsCaptureToolArrow},
							{capture.ToolBrush, IconToolBrush, locales.ToolsCaptureToolBrush},
							{capture.ToolMosaic, IconToolMosaic, locales.ToolsCaptureToolMosaic},
							{capture.ToolText, IconToolText, locales.ToolsCaptureToolText},
							{capture.ToolHighlight, IconToolHighlight, locales.ToolsCaptureToolHighlight},
							{capture.ToolStep, IconToolStep, locales.ToolsCaptureToolStep},
							{capture.ToolEyedropper, IconToolEyedropper, locales.ToolsCaptureToolEyedropper},
						}
						for _, item := range tools {
							entry := item
							captureToolButton(st, entry.icon, entry.label, func() bool {
								return st.ActiveTool.Get() == entry.tool
							}, func() {
								if st.ActiveTool.Peek() == entry.tool {
									st.SetActiveTool(capture.ToolSelect)
								} else {
									st.SetActiveTool(entry.tool)
								}
							})
						}
						captureToolbarDot(st.Theme)
					})
					captureToolbarGroup(func() {
						// P1 画布效率扩展：本地一键敏感打码与本地截图美化单色线性图标按钮（对齐 DESIGN.md 6.1 紧凑单行胶囊）。
						captureToolButton(st, IconAutoRedact, locales.ToolsCaptureToolAutoRedact, func() bool {
							return st.AutoRedacting.Get()
						}, func() {
							st.TriggerAutoRedact()
						})
						captureToolButton(st, IconBeautify, locales.ToolsCaptureToolBeautify, func() bool {
							return st.BeautifySettings.Get().Enabled
						}, func() {
							st.ToggleBeautify()
						})
						if st.Mode != CaptureModeImageEditor {
							captureToolButton(st, IconUnfoldMore, locales.ToolsCaptureToolScroll, nil, func() {
								st.TriggerSwitchToScrollCapture()
							})
						}
						captureToolbarDot(st.Theme)
					})
					captureToolbarGroup(func() {
						// 撤销 / 重做按钮（配单色细线 SVG）。
						captureActionPillWithIcon(st, IconUndo, locales.CommonUndo, false, func() bool { return !st.CanUndo.Get() }, func() {
							st.Undo()
						})
						captureActionPillWithIcon(st, IconRedo, locales.ToolsCaptureRedo, false, func() bool { return !st.CanRedo.Get() }, func() {
							st.Redo()
						})
						captureToolbarDot(st.Theme)
					})
					captureToolbarGroup(func() {
						// 右侧输出动作按模式区分。
						if st.Mode == CaptureModeImageEditor {
							captureActionPillWithIcon(st, nil, locales.ToolsCaptureOverwrite, true, nil, func() {
								st.TriggerOverwrite()
							})
							captureActionPillWithIcon(st, nil, locales.ToolsCaptureSaveAsNew, false, nil, func() {
								st.TriggerSaveAsNew()
							})
							captureActionPillWithIcon(st, IconPin, locales.ToolsPin, false, nil, func() {
								st.TriggerPin()
							})
							captureActionPillWithIcon(st, IconClose, locales.CommonCancel, false, nil, func() {
								st.TriggerCancel()
							})
						} else {
							captureActionPillWithIcon(st, IconOCR, locales.ToolsCaptureExtractText, false, nil, func() {
								st.TriggerOCR()
							})
							captureActionPillWithIcon(st, IconPin, locales.ToolsPin, false, nil, func() {
								st.TriggerPin()
							})
							captureActionPillWithIcon(st, nil, locales.CommonSave, false, nil, func() {
								st.TriggerSave()
							})
							captureActionPillWithIcon(st, IconCopy, locales.CommonCopy, true, nil, func() {
								st.TriggerCopy()
							})
							captureActionPillWithIcon(st, IconClose, locales.CommonCancel, false, nil, func() {
								st.TriggerCancel()
							})
						}
					})
				})

			// 第二层：轻量化无边框毛玻璃二级属性条（按当前标注工具或美化开关动态展示）。
			placer.sub = ui.Box().PassThrough(true).Children(func() {
				ui.Show(func() bool {
					return st.ActiveTool.Get() != capture.ToolSelect
				}, func() {
					captureSecondaryAttributeBar(st)
				})

				ui.Show(func() bool {
					return st.ActiveTool.Get() == capture.ToolSelect && st.BeautifyBarOpen.Get()
				}, func() {
					captureBeautifyAttributeBar(st)
				})
			})
		})
}

/**
 * captureBeautifyAttributeBar 渲染本地截图美化的无边框毛玻璃二级属性条：
 * 4 套内置低饱和背景色卡预设、内边距档位、微圆角档位与自然投影开关。
 */
func captureBeautifyAttributeBar(st *CaptureOverlayState) {
	ui.Row().
		Label(locales.ToolsCaptureBeautifyBarLabel).
		Style(
			s.Align(s.Center),
			s.Padding(6, 14),
			s.Radius(captureBarRadius),
			s.Gap(8),
			s.Wrap(true),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
				return t.CapsuleGlass.WithAlpha(0.92)
			})),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			// 4 套内置预设微缩色卡。
			for _, preset := range theme.AllBeautifyPresets() {
				p := preset
				isCurrent := ui.NewMemo(func() bool {
					return st.BeautifySettings.Get().PresetID == p.ID
				})
				ui.ButtonBase().
					Label(func() string { return locales.ToolsCaptureBeautifyPresetLabel(beautifyPresetLabel(p)()) }).
					OnClick(func() {
						st.SetBeautifyPreset(p.ID)
					}).
					Style(
						s.Padding(4, 9),
						s.Radius(9999),
						s.Gap(6),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							t := st.Theme.Get()
							if isCurrent.Get() {
								return t.FocusedCardBg.ToStyleColor()
							}
							return s.Transparent
						}),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() {
						ui.Row().
							Style(s.Width(18), s.Height(12), s.Radius(4), s.Overflow(s.Clip)).
							Children(func() {
								ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.Background(p.StartColor.ToStyleColor()))
								ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.Background(p.EndColor.ToStyleColor()))
							})
						ui.Text(beautifyPresetLabel(p)).Style(
							sansFontAttr(),
							s.FontSize(11),
							s.FontWeight(func() s.Weight {
								if isCurrent.Get() {
									return s.Semibold
								}
								return s.Medium
							}),
							s.TextColor(func() s.Color {
								t := st.Theme.Get()
								if isCurrent.Get() {
									return t.AccentText.ToStyleColor()
								}
								return t.TextSecondary.ToStyleColor()
							}),
						)
					})
			}

			captureToolbarDot(st.Theme)

			for _, pad := range []int{16, 32, 48, 64} {
				val := pad
				captureTogglePill(st, func() string { return locales.ToolsCapturePadding(val) }, func() bool {
					return st.BeautifySettings.Get().Padding == val
				}, func() {
					st.SetBeautifyPadding(val)
				})
			}

			captureToolbarDot(st.Theme)

			for _, rad := range []int{8, 12, 16} {
				val := rad
				captureTogglePill(st, func() string { return locales.ToolsCaptureCorner(val) }, func() bool {
					return st.BeautifySettings.Get().CornerRadius == val
				}, func() {
					st.SetBeautifyCornerRadius(val)
				})
			}

			captureToolbarDot(st.Theme)

			captureTogglePill(st, locales.ToolsCaptureShadow, func() bool {
				return st.BeautifySettings.Get().ShadowEnabled
			}, func() {
				st.ToggleBeautifyShadow()
			})
		})
}

/**
 * captureSecondaryAttributeBar 渲染轻量二级属性条：调色点、线宽/字号、空心/实心、马赛克/高斯模糊切换与文字草稿框。
 */
func captureSecondaryAttributeBar(st *CaptureOverlayState) {
	ui.Row().
		Label(locales.ToolsCaptureAttrBarLabel).
		Style(
			s.Align(s.Center),
			s.Padding(5, 12),
			s.Radius(captureBarRadius),
			s.Gap(8),
			s.Wrap(true),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
				return t.CapsuleGlass.WithAlpha(0.92)
			})),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			ui.DynamicOn(func() capture.ToolType {
				return st.ActiveTool.Get()
			}, func(tool capture.ToolType) {
				switch tool {
				case capture.ToolMosaic:
					captureTogglePill(st, locales.ToolsCapturePixelate, func() bool {
						return st.MosaicMode.Get() == capture.MosaicPixelate
					}, func() {
						st.SetMosaicMode(capture.MosaicPixelate)
					})
					captureTogglePill(st, locales.ToolsCaptureGaussian, func() bool {
						return st.MosaicMode.Get() == capture.MosaicGaussianBlur
					}, func() {
						st.SetMosaicMode(capture.MosaicGaussianBlur)
					})
					captureToolbarDot(st.Theme)
					for _, opt := range []struct {
						label func() string
						val   int
					}{
						{locales.ToolsCaptureStrengthLight, 8},
						{locales.ToolsCaptureStrengthMedium, 12},
						{locales.ToolsCaptureStrengthStrong, 18},
					} {
						item := opt
						captureTogglePill(st, item.label, func() bool {
							return st.MosaicStrength.Get() == item.val
						}, func() {
							st.SetMosaicStrength(item.val)
						})
					}

				case capture.ToolEyedropper:
					ui.Text(func() string {
						sample := st.LastMagnifier.Get()
						if sample.Formatted == "" {
							return locales.ToolsCaptureMoveToSample()
						}
						return sample.Formatted
					}).Style(
						monoFontAttr(),
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					captureTogglePill(st, locales.ToolsCaptureToggleFormat, nil, func() {
						st.ToggleColorFormat()
					})
					captureTogglePill(st, locales.ToolsCapturePickCurrent, func() bool { return true }, func() {
						st.PickColorAtCursor(false)
					})

				case capture.ToolText:
					captureColorSwatches(st)
					for _, opt := range []struct {
						label func() string
						sz    float64
					}{
						{locales.ToolsCaptureFontSmall, 14},
						{locales.ToolsCaptureFontMedium, 16},
						{locales.ToolsCaptureFontLarge, 22},
					} {
						item := opt
						captureTogglePill(st, item.label, func() bool {
							return st.FontSize.Get() == item.sz
						}, func() {
							st.SetFontSize(item.sz)
						})
					}
					captureTogglePill(st, locales.ToolsCaptureTextBackground, func() bool {
						return st.TextBackground.Get()
					}, func() {
						st.ToggleTextBackground()
					})
					inp := ui.TextInputBase(st.TextDraft).
						Placeholder(locales.ToolsCaptureTextPlaceholder).
						OnSubmit(func() {
							lx, ly := 24.0, 24.0
							if st.hasPendingTextPt {
								lx, ly = st.pendingTextPos.X, st.pendingTextPos.Y
							}
							st.CommitTextAt(lx, ly)
						})
					st.textInputEl = inp.Element
					inp.Element.
						Label(locales.ToolsCaptureTextLabel).
						OnFocus(func(focused bool) {
							st.TextEditing.Set(focused)
						}).
						Style(
							s.Width(160),
							s.Padding(4, 10),
							s.Radius(9999),
							s.FontSize(12),
							s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							s.PlaceholderColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
						)
					captureTogglePill(st, locales.ToolsCapturePlaceText, func() bool { return true }, func() {
						lx, ly := 24.0, 24.0
						if st.hasPendingTextPt {
							lx, ly = st.pendingTextPos.X, st.pendingTextPos.Y
						}
						st.CommitTextAt(lx, ly)
					})

				default:
					// 矩形、椭圆、箭头、画笔、高亮、序号共用无边框色点，按工具按需附加线宽与空心/实心。
					captureColorSwatches(st)
					if tool == capture.ToolRect || tool == capture.ToolEllipse || tool == capture.ToolArrow || tool == capture.ToolBrush {
						captureToolbarDot(st.Theme)
						for _, opt := range []struct {
							label func() string
							w     float64
						}{
							{locales.ToolsCaptureStrokeThin, 2},
							{locales.ToolsCaptureStrokeMedium, 3},
							{locales.ToolsCaptureStrokeThick, 5},
						} {
							item := opt
							captureTogglePill(st, item.label, func() bool {
								return st.StrokeWidth.Get() == item.w
							}, func() {
								st.SetStrokeWidth(item.w)
							})
						}
					}
					if tool == capture.ToolRect || tool == capture.ToolEllipse {
						captureToolbarDot(st.Theme)
						captureTogglePill(st, locales.ToolsCaptureOutline, func() bool {
							return !st.Filled.Get()
						}, func() {
							st.SetFilled(false)
						})
						captureTogglePill(st, locales.ToolsCaptureFilled, func() bool {
							return st.Filled.Get()
						}, func() {
							st.SetFilled(true)
						})
					}
					if tool == capture.ToolStep {
						ui.Text(func() string {
							return locales.ToolsCaptureNextStep(st.NextStepNumber.Get())
						}).Style(
							s.FontSize(11),
							s.FontWeight(s.Medium),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					}
				}
			})
		})
}

/**
 * captureColorSwatches 渲染二级属性条中的无边框圆形调色点组。
 */
func captureColorSwatches(st *CaptureOverlayState) {
	ui.Row().
		Style(s.Align(s.Center), s.Gap(6)).
		Children(func() {
			for _, swatch := range annotationPaletteColors {
				item := swatch
				swatchRGBA := theme.MustHex(item.hex)
				ui.ButtonBase().
					Label(func() string { return locales.ToolsCaptureSwatchLabel(item.label()) }).
					OnClick(func() {
						st.SetStrokeColor(item.hex)
					}).
					Style(
						s.Width(18),
						s.Height(18),
						s.Radius(9),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							if strings.EqualFold(st.StrokeColor.Get(), item.hex) {
								return st.Theme.Get().FocusedCardBg.ToStyleColor()
							}
							return s.Transparent
						}),
					).
					Children(func() {
						ui.Box().Style(
							s.Width(12),
							s.Height(12),
							s.Radius(6),
							s.Background(swatchRGBA.ToStyleColor()),
						)
					})
			}
		})
}

/**
 * captureToolButton 渲染胶囊工具栏中的单色线性 SVG 工具图标按钮，激活态仅使用主题微光圆底，不加外描边。
 * @param st 截图遮罩状态模型。
 * @param icon 预解析的单色线性 *ui.SVG 图标。
 * @param label 无障碍名称与测试定位标识。
 * @param active 动态判断工具是否激活的闭包。
 * @param onClick 点击回调。
 */
func captureToolButton[V ui.StringValue](st *CaptureOverlayState, icon *ui.SVG, label V, active func() bool, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Width(30),
			s.Height(30),
			s.Radius(15),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if active != nil && active() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			renderSVGIcon(icon, 16, func() s.Color {
				t := st.Theme.Get()
				if active != nil && active() {
					return t.AccentText.ToStyleColor()
				}
				return t.TextSecondary.ToStyleColor()
			})
		})
}

/**
 * captureActionPillWithIcon 渲染主工具栏右侧的无边框轻动作按钮，可选携带单色细线 SVG 前置图标。
 */
func captureActionPillWithIcon[V ui.StringValue](st *CaptureOverlayState, icon *ui.SVG, text V, primary bool, disabled func() bool, onClick func()) {
	colorFn := func() s.Color {
		t := st.Theme.Get()
		if disabled != nil && disabled() {
			return t.TextSubtle.WithAlpha(0.55).ToStyleColor()
		}
		if primary {
			return t.AccentText.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}

	btn := ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(5, 10),
			s.Radius(9999),
			s.Gap(5),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if primary {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			if icon != nil {
				renderSVGIcon(icon, 14, colorFn)
			}
			ui.Text(text).Style(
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
	if disabled != nil {
		btn.Disabled(disabled)
	}
}

/**
 * captureTogglePill 渲染二级属性条中的无边框切换轻按钮。
 */
func captureTogglePill[V ui.StringValue](st *CaptureOverlayState, text V, active func() bool, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(4, 10),
			s.Radius(9999),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if active != nil && active() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				s.FontSize(11),
				s.FontWeight(func() s.Weight {
					if active != nil && active() {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if active != nil && active() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

/**
 * paintOverlayCanvas 在 Draw 回调中高性能绘制冻结底图、选区外半透明暗遮罩、选区锚点、尺寸标签、
 * 高倍局部像素放大镜与全部 9 类矢量标注实时预览。
 * 严格遵守 MyGo 规则：本方法内所有信号读取全部使用 Peek，绝不调用 Get。
 */
func (st *CaptureOverlayState) paintOverlayCanvas(p *ui.Painter, r ui.Rect) {
	st.lastCanvasW = r.W
	st.lastCanvasH = r.H
	t := st.Theme.Peek()

	// 1. 绘制缓存的冻结底图纹理。
	if st.frameBitmap != nil {
		p.Image(st.frameBitmap, r, ui.FillBox)
	} else if st.Session != nil && (st.Session.AwaitingFrame() || st.Session.Frame() != nil) {
		// 画面冻结前（含帧已补齐、位图尚未上屏的间隙）透出实时桌面；保留极低不透明度，避免系统把全透明区域的点击穿透给下层应用。
		p.Fill(r, s.RGBA(0, 0, 0, 0.02), 0)
	} else {
		p.Fill(r, t.Background.ToStyleColor(), 0)
	}

	if st.Session == nil {
		return
	}

	disp := capture.ScreenRectToDomainRect(st.Session.Display().LogicalBounds)
	phase := st.Phase.Peek()
	sel, hasSel := st.Session.Selection()
	scrimColor := s.RGBA(12, 14, 18, 0.44)

	// 2. 绘制半透明暗遮罩与窗口悬停吸附高亮。
	if st.Mode == CaptureModeRegionOverlay {
		if hasSel && sel.Width > 0 && sel.Height > 0 {
			sr := st.globalRectToCanvas(sel, disp, r)
			paintOutsideScrim(p, r, sr, scrimColor)
		} else if hoverWin, ok := st.Session.HoveredWindow(); ok && phase == capture.PhaseHover {
			hr := st.globalRectToCanvas(capture.ScreenRectToDomainRect(hoverWin.Bounds), disp, r)
			paintOutsideScrim(p, r, hr, scrimColor)
			radius := float32(4)
			if st.WindowCaptureMode.Peek() == domain.WindowCaptureModeWindowShadow {
				radius = 12
			}
			p.Border(hr, t.AccentSwatch.WithAlpha(0.88).ToStyleColor(), 2, radius)
		} else {
			p.Fill(r, scrimColor, 0)
		}
	}

	// 3. 在选区裁剪范围内绘制全部已提交矢量标注及拖拽预览草稿（开启本地美化时叠加实时美化预览）。
	if hasSel && sel.Width > 0 && sel.Height > 0 {
		sr := st.globalRectToCanvas(sel, disp, r)
		contentRect := sr
		contentRadius := float32(0)
		beautify := st.BeautifySettings.Peek()

		if phase == capture.PhaseEditing && beautify.Enabled {
			contentRect, contentRadius = st.paintBeautifyPreview(p, r, sr, sel, beautify)
		}

		scaleX := float32(1.0)
		scaleY := float32(1.0)
		if sel.Width > 0 {
			scaleX = contentRect.W / float32(sel.Width)
		}
		if sel.Height > 0 {
			scaleY = contentRect.H / float32(sel.Height)
		}

		p.Clip(contentRect, contentRadius, func() {
			if canvas := st.Session.Canvas(); canvas != nil {
				selectedID := canvas.SelectedID()
				for _, ann := range canvas.Annotations() {
					st.paintAnnotation(p, ann, contentRect, scaleX, scaleY, ann.ID == selectedID, t)
				}
			}
			if st.draftAnnotation != nil {
				st.paintAnnotation(p, *st.draftAnnotation, contentRect, scaleX, scaleY, false, t)
			}
		})

		// 4. 区域模式下绘制选区柔和轮廓、8 个微调锚点与选区尺寸微胶囊。
		if st.Mode == CaptureModeRegionOverlay {
			p.Border(sr, t.AccentSwatch.WithAlpha(0.90).ToStyleColor(), 1.5, 2)
			paintSelectionHandles(p, sr, t)
			paintSelectionSizeBadge(p, sr, sel, r, t)
		}
	}

	// 5. 在悬停、框选或吸管模式下绘制光标处高倍局部像素放大镜。
	showMagnifier := st.CursorInside.Peek() && !st.Session.AwaitingFrame() &&
		(phase == capture.PhaseHover || phase == capture.PhaseDragging || st.ActiveTool.Peek() == capture.ToolEyedropper)
	if showMagnifier {
		cx, cy := st.globalPointToCanvas(st.CursorX.Peek(), st.CursorY.Peek(), disp, r)
		sample := st.LastMagnifier.Peek()
		if sample.GridSize > 0 {
			paintMagnifier(p, cx, cy, r, sample, st.CanvasKeys[domain.CanvasActionPickColor], t)
		}
	}
}

/**
 * paintBeautifyPreview 在画布编辑态实时绘制本地截图美化预览（4 套预设背景、留白内边距、微圆角前景与自然投影）。
 * 本方法在 Draw 回调中运行，严格不读写任何响应式信号 Get。
 * @param p MyGo 绘制器。
 * @param full 整个画布矩形。
 * @param sr 当前选区对应的画布矩形。
 * @param sel 当前选区全局逻辑矩形。
 * @param cfg 已通过 Peek 读取的美化配置。
 * @returns 美化后前景截图所在的画布矩形与圆角半径。
 */
func (st *CaptureOverlayState) paintBeautifyPreview(
	p *ui.Painter,
	full, sr ui.Rect,
	sel domain.Rect,
	cfg domain.BeautifySettings,
) (ui.Rect, float32) {
	preset := theme.ResolveBeautifyPreset(cfg.PresetID)
	scaleX := float32(1.0)
	scaleY := float32(1.0)
	if sel.Width > 0 {
		scaleX = sr.W / float32(sel.Width)
	}
	if sel.Height > 0 {
		scaleY = sr.H / float32(sel.Height)
	}
	avgScale := (scaleX + scaleY) / 2
	if avgScale <= 0 {
		avgScale = 1
	}

	pad := float32(cfg.Padding) * avgScale
	maxPadX := sr.W * 0.28
	maxPadY := sr.H * 0.28
	if pad > maxPadX {
		pad = maxPadX
	}
	if pad > maxPadY {
		pad = maxPadY
	}
	if pad < 0 {
		pad = 0
	}

	// 将美化背景限制在选区自身范围内（内部缩进呈现清晰留白与微圆角投影），同时兼容全屏遮罩与独立二次标注窗。
	outer := sr
	inner := ui.Rect{
		X: outer.X + pad,
		Y: outer.Y + pad,
		W: maxFloat32(8, outer.W-pad*2),
		H: maxFloat32(8, outer.H-pad*2),
	}
	outerRad := float32(12)
	innerRad := float32(cfg.CornerRadius) * avgScale
	if innerRad > inner.W/2 {
		innerRad = inner.W / 2
	}
	if innerRad > inner.H/2 {
		innerRad = inner.H / 2
	}

	// 1. 绘制预设纯色或平滑分段渐变背景。
	if preset.Gradient {
		const bands = 16
		p.Clip(outer, outerRad, func() {
			bandH := outer.H / float32(bands)
			for i := 0; i < bands; i++ {
				tFrac := float64(i) / float64(bands-1)
				c := lerpThemeRGBA(preset.StartColor, preset.EndColor, tFrac)
				y := outer.Y + float32(i)*bandH
				h := bandH + 1
				if i == bands-1 {
					h = outer.Y + outer.H - y
				}
				p.Fill(ui.Rect{X: outer.X, Y: y, W: outer.W, H: h}, c.ToStyleColor(), 0)
			}
		})
	} else {
		p.Fill(outer, preset.StartColor.ToStyleColor(), outerRad)
	}

	// 2. 绘制柔和多层自然环境投影（避免厚重硬边）。
	if cfg.ShadowEnabled && pad >= 4 {
		sh := preset.ShadowColor
		layers := []struct {
			spread float32
			dy     float32
			alpha  float64
		}{
			{spread: 6, dy: 8, alpha: sh.A * 0.28},
			{spread: 3, dy: 5, alpha: sh.A * 0.42},
			{spread: 1, dy: 2, alpha: sh.A * 0.55},
		}
		for _, l := range layers {
			srShadow := ui.Rect{
				X: inner.X - l.spread,
				Y: inner.Y + l.dy - l.spread*0.4,
				W: inner.W + l.spread*2,
				H: inner.H + l.spread*2,
			}
			p.Fill(srShadow, sh.WithAlpha(l.alpha).ToStyleColor(), innerRad+l.spread*0.5)
		}
	}

	// 3. 在微圆角裁剪内重绘选区对应的冻结底图像素。
	if st.frameBitmap != nil && sr.W > 0 && sr.H > 0 {
		fx := inner.W / sr.W
		fy := inner.H / sr.H
		mappedFrame := ui.Rect{
			X: inner.X - (sr.X-full.X)*fx,
			Y: inner.Y - (sr.Y-full.Y)*fy,
			W: full.W * fx,
			H: full.H * fy,
		}
		p.Clip(inner, innerRad, func() {
			p.Image(st.frameBitmap, mappedFrame, ui.FillBox)
		})
	}

	return inner, innerRad
}

/**
 * lerpThemeRGBA 对两个 RGBA 主题色按比例 t 执行线性插值，用于美化渐变背景实时预览。
 */
func lerpThemeRGBA(a, b theme.RGBA, t float64) theme.RGBA {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	lerpU8 := func(x, y uint8) uint8 {
		return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t))
	}
	return theme.NewRGBA(
		lerpU8(a.R, b.R),
		lerpU8(a.G, b.G),
		lerpU8(a.B, b.B),
		a.A+(b.A-a.A)*t,
	)
}

/**
 * paintOutsideScrim 在选区外部的上下左右四个区域铺设柔雾暗遮罩，保持选区内部 100% 原始画面亮度。
 */
func paintOutsideScrim(p *ui.Painter, full, hole ui.Rect, scrim s.Color) {
	if hole.Y > full.Y {
		p.Fill(ui.Rect{X: full.X, Y: full.Y, W: full.W, H: hole.Y - full.Y}, scrim, 0)
	}
	holeBottom := hole.Y + hole.H
	fullBottom := full.Y + full.H
	if holeBottom < fullBottom {
		p.Fill(ui.Rect{X: full.X, Y: holeBottom, W: full.W, H: fullBottom - holeBottom}, scrim, 0)
	}
	if hole.X > full.X {
		p.Fill(ui.Rect{X: full.X, Y: hole.Y, W: hole.X - full.X, H: hole.H}, scrim, 0)
	}
	holeRight := hole.X + hole.W
	fullRight := full.X + full.W
	if holeRight < fullRight {
		p.Fill(ui.Rect{X: holeRight, Y: hole.Y, W: fullRight - holeRight, H: hole.H}, scrim, 0)
	}
}

/**
 * paintSelectionHandles 绘制选区四角与四边中点共 8 个柔和圆形微调锚点。
 */
func paintSelectionHandles(p *ui.Painter, sr ui.Rect, t theme.Theme) {
	pts := [8][2]float32{
		{sr.X, sr.Y},
		{sr.X + sr.W/2, sr.Y},
		{sr.X + sr.W, sr.Y},
		{sr.X + sr.W, sr.Y + sr.H/2},
		{sr.X + sr.W, sr.Y + sr.H},
		{sr.X + sr.W/2, sr.Y + sr.H},
		{sr.X, sr.Y + sr.H},
		{sr.X, sr.Y + sr.H/2},
	}
	const radius = float32(4.0)
	accent := t.AccentSwatch.ToStyleColor()
	core := t.Background.ToStyleColor()
	for _, pt := range pts {
		outer := ui.Rect{X: pt[0] - radius, Y: pt[1] - radius, W: radius * 2, H: radius * 2}
		inner := ui.Rect{X: pt[0] - radius + 1.5, Y: pt[1] - radius + 1.5, W: (radius - 1.5) * 2, H: (radius - 1.5) * 2}
		p.Fill(outer, accent, radius)
		p.Fill(inner, core, radius-1.5)
	}
}

/**
 * paintSelectionSizeBadge 在选区左上角外缘（靠顶时自动内移）绘制无边框毛玻璃尺寸标签（如 420 × 280）。
 */
func paintSelectionSizeBadge(p *ui.Painter, sr ui.Rect, sel domain.Rect, full ui.Rect, t theme.Theme) {
	label := fmt.Sprintf("%d × %d", int(math.Round(sel.Width)), int(math.Round(sel.Height)))
	layout := p.ShapeText(label, s.Of(s.FontSize(11), s.FontWeight(s.Semibold)), 0)
	padX, padY := float32(8), float32(4)
	boxW := layout.Width + padX*2
	boxH := layout.Height + padY*2
	bx := sr.X
	by := sr.Y - boxH - 6
	if by < full.Y+6 {
		by = sr.Y + 6
	}
	if bx+boxW > full.X+full.W-6 {
		bx = full.X + full.W - boxW - 6
	}
	p.Fill(ui.Rect{X: bx, Y: by, W: boxW, H: boxH}, t.CapsuleGlass.WithAlpha(0.90).ToStyleColor(), boxH/2)
	p.Text(layout, bx+padX, by+padY, t.TextPrimary.ToStyleColor())
}

/**
 * paintMagnifier 绘制光标处 11×11 高倍局部像素放大镜、十字准星与 HEX/RGB 信息栏，自动避让屏幕边缘。
 */
func paintMagnifier(p *ui.Painter, cx, cy float32, full ui.Rect, sample capture.MagnifierSample, pickKey string, t theme.Theme) {
	const cellSize = float32(10)
	gridN := sample.GridSize
	gridSide := float32(gridN) * cellSize
	infoH := float32(46)
	magW := gridSide
	magH := gridSide + infoH

	mx := cx + 18
	my := cy + 18
	if mx+magW > full.X+full.W-10 {
		mx = cx - magW - 18
	}
	if my+magH > full.Y+full.H-10 {
		my = cy - magH - 18
	}
	mx = float32(clampFloatLocal(float64(mx), float64(full.X+8), float64(full.X+full.W-magW-8)))
	my = float32(clampFloatLocal(float64(my), float64(full.Y+8), float64(full.Y+full.H-magH-8)))

	// 放大镜外容器无边框毛玻璃底。
	p.Fill(ui.Rect{X: mx, Y: my, W: magW, H: magH}, t.CapsuleGlass.WithAlpha(0.94).ToStyleColor(), 12)

	// 逐像素绘制高倍网格。
	p.Clip(ui.Rect{X: mx, Y: my, W: gridSide, H: gridSide}, 10, func() {
		for row := 0; row < gridN; row++ {
			for col := 0; col < gridN; col++ {
				idx := row*gridN + col
				if idx >= len(sample.Pixels) {
					continue
				}
				px := sample.Pixels[idx]
				cellRect := ui.Rect{
					X: mx + float32(col)*cellSize,
					Y: my + float32(row)*cellSize,
					W: cellSize,
					H: cellSize,
				}
				p.Fill(cellRect, s.RGBA(px.R, px.G, px.B, float32(px.A)/255.0), 0)
			}
		}
		// 中心十字准星与中心像素高亮框。
		mid := sample.GridRadius
		centerX := mx + float32(mid)*cellSize
		centerY := my + float32(mid)*cellSize
		crossColor := t.AccentSwatch.WithAlpha(0.85).ToStyleColor()
		p.Line(mx, centerY+cellSize/2, mx+gridSide, centerY+cellSize/2, 1, crossColor)
		p.Line(centerX+cellSize/2, my, centerX+cellSize/2, my+gridSide, 1, crossColor)
		p.Border(ui.Rect{X: centerX, Y: centerY, W: cellSize, H: cellSize}, crossColor, 1.5, 0)
	})

	// 底部坐标与色值信息区。
	infoY := my + gridSide + 6
	swatchRect := ui.Rect{X: mx + 8, Y: infoY + 2, W: 14, H: 14}
	p.Fill(swatchRect, s.RGBA(sample.RGBA.R, sample.RGBA.G, sample.RGBA.B, 1), 4)

	valText := sample.Formatted
	if valText == "" {
		valText = sample.HEX
	}
	valLayout := p.ShapeText(valText, s.Of(s.FontSize(11), s.FontWeight(s.Semibold)), 0)
	p.Text(valLayout, mx+28, infoY+1, t.TextPrimary.ToStyleColor())

	coordText := locales.ToolsCapturePickHint(strconv.Itoa(sample.PixelX), strconv.Itoa(sample.PixelY), pickKey)
	coordLayout := p.ShapeText(coordText, s.Of(s.FontSize(10)), 0)
	p.Text(coordLayout, mx+8, infoY+22, t.TextSecondary.ToStyleColor())
}

/**
 * paintAnnotation 在画布裁剪区内实时绘制单条矢量标注对象及选中态虚线包围框。
 */
func (st *CaptureOverlayState) paintAnnotation(
	p *ui.Painter,
	ann capture.Annotation,
	selRect ui.Rect,
	scaleX, scaleY float32,
	selected bool,
	t theme.Theme,
) {
	col := parseAnnotationStyleColor(ann.Color, ann.Opacity)
	box := ui.Rect{
		X: selRect.X + float32(ann.Bounds.X)*scaleX,
		Y: selRect.Y + float32(ann.Bounds.Y)*scaleY,
		W: float32(ann.Bounds.Width) * scaleX,
		H: float32(ann.Bounds.Height) * scaleY,
	}
	strokeW := float32(ann.StrokeWidth) * (scaleX + scaleY) / 2
	if strokeW < 1 {
		strokeW = 1
	}

	switch ann.Type {
	case capture.ToolRect:
		rad := float32(ann.CornerRadius)
		if ann.Filled {
			p.Fill(box, col, rad)
		} else {
			p.Border(box, col, strokeW, rad)
		}

	case capture.ToolEllipse:
		path := buildEllipsePath(box)
		if ann.Filled {
			p.FillPath(path, col)
		} else {
			p.StrokePath(path, strokeW, col)
		}

	case capture.ToolArrow:
		x0 := selRect.X + float32(ann.Start.X)*scaleX
		y0 := selRect.Y + float32(ann.Start.Y)*scaleY
		x1 := selRect.X + float32(ann.End.X)*scaleX
		y1 := selRect.Y + float32(ann.End.Y)*scaleY
		p.Line(x0, y0, x1, y1, strokeW, col)
		head := buildArrowHeadPath(x0, y0, x1, y1, strokeW)
		if head != nil {
			p.FillPath(head, col)
		}

	case capture.ToolBrush:
		if len(ann.Points) >= 2 {
			pts := make([][2]float32, len(ann.Points))
			for i, pt := range ann.Points {
				pts[i] = [2]float32{
					selRect.X + float32(pt.X)*scaleX,
					selRect.Y + float32(pt.Y)*scaleY,
				}
			}
			p.StrokePolyline(pts, strokeW, col)
		}

	case capture.ToolMosaic:
		st.paintMosaicPreview(p, ann, box, selRect)

	case capture.ToolHighlight:
		p.Fill(box, col, 4)

	case capture.ToolText:
		fs := float32(ann.FontSize)
		if fs <= 0 {
			fs = float32(capture.DefaultTextFontSize)
		}
		layout := p.ShapeText(ann.Text, s.Of(s.FontSize(fs), s.FontWeight(s.Medium)), 0)
		padX, padY := float32(6), float32(4)
		if ann.TextBackground {
			bgRect := ui.Rect{X: box.X, Y: box.Y, W: layout.Width + padX*2, H: layout.Height + padY*2}
			p.Fill(bgRect, t.CapsuleGlass.WithAlpha(0.88).ToStyleColor(), 6)
		}
		p.Text(layout, box.X+padX, box.Y+padY, col)

	case capture.ToolStep:
		r := float32(ann.StepRadius) * (scaleX + scaleY) / 2
		if r < 8 {
			r = 8
		}
		cx := box.X + box.W/2
		cy := box.Y + box.H/2
		circleRect := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
		if ann.StepStyle == capture.StepStyleOutlined {
			p.Border(circleRect, col, 2.2, r)
		} else {
			p.Fill(circleRect, col, r)
		}
		numText := fmt.Sprintf("%d", max(1, ann.StepNumber))
		numLayout := p.ShapeText(numText, s.Of(s.FontSize(r*1.05), s.FontWeight(s.Bold)), 0)
		textColor := t.AccentSwatchText.ToStyleColor()
		if ann.StepStyle == capture.StepStyleOutlined {
			textColor = col
		}
		p.Text(numLayout, cx-numLayout.Width/2, cy-numLayout.Height/2, textColor)
	}

	if selected {
		pad := float32(4)
		selBox := ui.Rect{X: box.X - pad, Y: box.Y - pad, W: box.W + pad*2, H: box.H + pad*2}
		p.StrokeDashed(selBox, t.AccentSwatch.WithAlpha(0.92).ToStyleColor(), 4, 1.5)
	}
}

/**
 * paintMosaicPreview 结合冻结底图实时绘制像素马赛克或高斯模糊预览区块，避免每帧全图卷积拖慢帧率。
 */
func (st *CaptureOverlayState) paintMosaicPreview(p *ui.Painter, ann capture.Annotation, box, selRect ui.Rect) {
	if box.W <= 1 || box.H <= 1 {
		return
	}
	block := float32(max(8, ann.MosaicStrength))
	if ann.MosaicMode == capture.MosaicGaussianBlur {
		// 高斯模糊模式采用大步长柔和色块 + 雾面半透明叠加快速模拟。
		step := block * 1.4
		for y := box.Y; y < box.Y+box.H; y += step {
			for x := box.X; x < box.X+box.W; x += step {
				cw := minFloat32(step, box.X+box.W-x)
				ch := minFloat32(step, box.Y+box.H-y)
				c := st.sampleFrameColorAtCanvas(x+cw/2, y+ch/2, selRect)
				p.Fill(ui.Rect{X: x, Y: y, W: cw, H: ch}, s.RGBA(c.R, c.G, c.B, 0.84), 3)
			}
		}
		return
	}

	for y := box.Y; y < box.Y+box.H; y += block {
		for x := box.X; x < box.X+box.W; x += block {
			cw := minFloat32(block, box.X+box.W-x)
			ch := minFloat32(block, box.Y+box.H-y)
			c := st.sampleFrameColorAtCanvas(x+cw/2, y+ch/2, selRect)
			p.Fill(ui.Rect{X: x, Y: y, W: cw, H: ch}, s.RGBA(c.R, c.G, c.B, 1), 0)
		}
	}
}

/**
 * sampleFrameColorAtCanvas 按画布坐标快速采样冻结帧对应像素颜色，用于实时脱敏预览。
 */
func (st *CaptureOverlayState) sampleFrameColorAtCanvas(x, y float32, _ ui.Rect) color.NRGBA {
	if st.Session == nil || st.Session.Frame() == nil {
		return color.NRGBA{R: 120, G: 120, B: 128, A: 255}
	}
	gx, gy := st.canvasPointToGlobal(x, y, st.lastCanvasW, st.lastCanvasH)
	pt := capture.LogicalPointToPixel(st.Session.Display(), gx, gy)
	fb := st.Session.Frame().Bounds()
	if fb.Empty() {
		return color.NRGBA{R: 120, G: 120, B: 128, A: 255}
	}
	px := max(fb.Min.X, min(fb.Max.X-1, pt.X))
	py := max(fb.Min.Y, min(fb.Max.Y-1, pt.Y))
	return st.Session.Frame().NRGBAAt(px, py)
}

/**
 * canvasPointToGlobal 将画布元素内部 DIP 坐标线性映射到目标显示器的全局逻辑坐标系。
 */
func (st *CaptureOverlayState) canvasPointToGlobal(x, y, canvasW, canvasH float32) (float64, float64) {
	if st.Session == nil {
		return float64(x), float64(y)
	}
	disp := st.Session.Display().LogicalBounds
	if canvasW <= 0 || canvasH <= 0 || disp.Width <= 0 || disp.Height <= 0 {
		return disp.X + float64(x), disp.Y + float64(y)
	}
	return disp.X + (float64(x)/float64(canvasW))*disp.Width,
		disp.Y + (float64(y)/float64(canvasH))*disp.Height
}

/**
 * globalPointToCanvas 将显示器全局逻辑坐标转换为画布元素 DIP 坐标。
 */
func (st *CaptureOverlayState) globalPointToCanvas(gx, gy float64, disp domain.Rect, r ui.Rect) (float32, float32) {
	if disp.Width <= 0 || disp.Height <= 0 {
		return r.X + float32(gx), r.Y + float32(gy)
	}
	return r.X + float32((gx-disp.X)/disp.Width)*r.W,
		r.Y + float32((gy-disp.Y)/disp.Height)*r.H
}

/**
 * globalRectToCanvas 将全局逻辑矩形映射为画布元素 DIP 矩形。
 */
func (st *CaptureOverlayState) globalRectToCanvas(rect, disp domain.Rect, r ui.Rect) ui.Rect {
	x0, y0 := st.globalPointToCanvas(rect.X, rect.Y, disp, r)
	x1, y1 := st.globalPointToCanvas(rect.X+rect.Width, rect.Y+rect.Height, disp, r)
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

/**
 * CountdownOverlayState 持有延时截图（3 秒 / 5 秒）无边框毛玻璃倒计时胶囊的响应式状态。
 */
type CountdownOverlayState struct {
	/** SecondsRemaining 表示剩余倒计时秒数。 */
	SecondsRemaining *ui.Signal[int]
	/** Theme 为当前语义主题信号。 */
	Theme *ui.Signal[theme.Theme]
	/** OnCancel 在用户点击取消或按 Esc 时触发。 */
	OnCancel func()
}

/**
 * NewCountdownOverlayState 创建延时截图倒计时胶囊状态模型。
 * @param seconds 初始倒计时秒数（如 3 或 5）。
 * @param th 语义主题响应式信号（nil 时回退为暖玉琥珀）。
 * @param onCancel 取消回调。
 * @returns 初始化完成的 CountdownOverlayState 指针。
 */
func NewCountdownOverlayState(seconds int, th *ui.Signal[theme.Theme], onCancel func()) *CountdownOverlayState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	if seconds < 0 {
		seconds = 0
	}
	return &CountdownOverlayState{
		SecondsRemaining: ui.NewSignal(seconds),
		Theme:            th,
		OnCancel:         onCancel,
	}
}

/**
 * SetSeconds 更新剩余倒计时秒数。
 * @param sec 剩余秒数。
 */
func (st *CountdownOverlayState) SetSeconds(sec int) {
	if sec < 0 {
		sec = 0
	}
	st.SecondsRemaining.Set(sec)
}

/**
 * Cancel 触发取消延时截图回调。
 */
func (st *CountdownOverlayState) Cancel() {
	if st.OnCancel != nil {
		st.OnCancel()
	}
}

/**
 * CountdownOverlayView 渲染延时截图屏幕角落的无边框毛玻璃倒计时胶囊视图。
 * 支持点击无框「取消」按钮或按 Esc 立即中止倒计时。
 * @param st 倒计时状态模型。
 * @returns 供 MyGo 窗口或 ui.NewTester 使用的视图构建函数。
 */
func CountdownOverlayView(st *CountdownOverlayState) func() {
	return func() {
		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Background(s.Transparent),
			).
			Children(func() {
				ui.Shortcut(0, ui.KeyEscape, func() {
					st.Cancel()
				})

				ui.Row().
					Label(locales.ToolsCountdownLabel).
					Style(
						s.Align(s.Center),
						s.Padding(10, 14),
						s.Radius(9999),
						s.Gap(10),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
							return t.CapsuleGlass.WithAlpha(0.94)
						})),
						bindSignalShadow(st.Theme),
					).
					Children(func() {
						ui.Text(func() string {
							sec := st.SecondsRemaining.Get()
							if sec <= 0 {
								return locales.ToolsCountdownNow()
							}
							return locales.ToolsCountdownSeconds(sec)
						}).Style(
							// 小窗与胶囊等大，文字换行会被裁掉。
							s.SingleLine(true),
							s.FontSize(13),
							s.FontWeight(s.Semibold),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)

						captureToolbarDot(st.Theme)

						ui.ButtonBase().
							Label(locales.CommonCancel).
							OnClick(func() {
								st.Cancel()
							}).
							Style(
								s.Padding(4, 10),
								s.Radius(9999),
								s.Cursor(s.CursorPointer),
								s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(locales.CommonCancel).Style(
									s.FontSize(12),
									s.FontWeight(s.Medium),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
								)
							})
					})
			})
	}
}

/**
 * bindSignalThemeColor 为独立 *ui.Signal[theme.Theme] 视图提供响应式颜色选择器，杜绝硬编码主题色值。
 */
func bindSignalThemeColor(th *ui.Signal[theme.Theme], pick func(theme.Theme) theme.RGBA) func() s.Color {
	return func() s.Color {
		return pick(th.Get()).ToStyleColor()
	}
}

/**
 * bindSignalShadow 为独立 *ui.Signal[theme.Theme] 视图提供符合 DESIGN.md 的轻环境漫反射悬浮阴影。
 */
func bindSignalShadow(th *ui.Signal[theme.Theme]) s.Attr {
	return s.Dynamic(func() s.Attr {
		t := th.Get()
		if t.Dark {
			return s.Shadow(s.BoxShadow{X: 0, Y: 18, Blur: 42, Color: t.ShadowColor.ToStyleColor()})
		}
		return s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 36, Color: t.ShadowColor.ToStyleColor()})
	})
}

/**
 * parseAnnotationStyleColor 解析标注 HEX 颜色并应用不透明度，异常时安全回退至默认琥珀色。
 */
func parseAnnotationStyleColor(hexStr string, opacity float64) s.Color {
	rgba, err := theme.ParseHex(hexStr)
	if err != nil {
		rgba = theme.MustHex(capture.DefaultAnnotationColor)
	}
	if opacity <= 0 || opacity > 1 {
		opacity = 1
	}
	return rgba.WithAlpha(opacity).ToStyleColor()
}

/**
 * buildEllipsePath 使用四段三次贝塞尔曲线在给定包围盒内构造平滑椭圆路径。
 */
func buildEllipsePath(box ui.Rect) *ui.Path {
	const kappa = float32(0.5522847498)
	rx := box.W / 2
	ry := box.H / 2
	cx := box.X + rx
	cy := box.Y + ry
	ox := rx * kappa
	oy := ry * kappa

	p := &ui.Path{}
	p.MoveTo(cx, cy-ry)
	p.CubeTo(cx+ox, cy-ry, cx+rx, cy-oy, cx+rx, cy)
	p.CubeTo(cx+rx, cy+oy, cx+ox, cy+ry, cx, cy+ry)
	p.CubeTo(cx-ox, cy+ry, cx-rx, cy+oy, cx-rx, cy)
	p.CubeTo(cx-rx, cy-oy, cx-ox, cy-ry, cx, cy-ry)
	p.Close()
	return p
}

/**
 * buildArrowHeadPath 计算方向箭头末端的实心三角形矢量路径。
 */
func buildArrowHeadPath(x0, y0, x1, y1, strokeW float32) *ui.Path {
	dx := float64(x1 - x0)
	dy := float64(y1 - y0)
	length := math.Hypot(dx, dy)
	if length < 2 {
		return nil
	}
	ux := dx / length
	uy := dy / length
	headLen := math.Max(10, float64(strokeW)*3.6)
	headHalfW := headLen * 0.45

	bx := float64(x1) - ux*headLen
	by := float64(y1) - uy*headLen
	px := -uy * headHalfW
	py := ux * headHalfW

	path := &ui.Path{}
	path.MoveTo(x1, y1)
	path.LineTo(float32(bx+px), float32(by+py))
	path.LineTo(float32(bx-px), float32(by-py))
	path.Close()
	return path
}

/**
 * hitTestSelectionHandles 检测全局逻辑坐标是否命中选区 8 向微调控制点。
 */
func hitTestSelectionHandles(sel domain.Rect, gx, gy, tol float64) capture.SelectionHandle {
	handles := []struct {
		h capture.SelectionHandle
		x float64
		y float64
	}{
		{capture.HandleTopLeft, sel.X, sel.Y},
		{capture.HandleTop, sel.X + sel.Width/2, sel.Y},
		{capture.HandleTopRight, sel.X + sel.Width, sel.Y},
		{capture.HandleRight, sel.X + sel.Width, sel.Y + sel.Height/2},
		{capture.HandleBottomRight, sel.X + sel.Width, sel.Y + sel.Height},
		{capture.HandleBottom, sel.X + sel.Width/2, sel.Y + sel.Height},
		{capture.HandleBottomLeft, sel.X, sel.Y + sel.Height},
		{capture.HandleLeft, sel.X, sel.Y + sel.Height/2},
	}
	for _, item := range handles {
		if math.Hypot(gx-item.x, gy-item.y) <= tol {
			return item.h
		}
	}
	return capture.HandleNone
}

/**
 * pointInDomainRect 判断点是否位于逻辑矩形内部。
 */
func pointInDomainRect(x, y float64, r domain.Rect) bool {
	return x >= r.X && x <= r.X+r.Width && y >= r.Y && y <= r.Y+r.Height
}

/**
 * clampFloatLocal 将浮点数安全钳位到闭区间 [lo, hi]。
 */
func clampFloatLocal(v, lo, hi float64) float64 {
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

/**
 * minFloat32 返回两个 float32 中的较小值。
 */
func minFloat32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}
