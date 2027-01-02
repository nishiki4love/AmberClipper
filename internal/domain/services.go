package domain

import (
	"context"
	"time"
)

/**
 * Rect 表示跨模块共享的二维屏幕或图像区域矩形（以逻辑点或像素为单位）。
 */
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

/**
 * CaptureMode 标识屏幕捕获触发模式，覆盖区域、延时、重复选区与滚动长截图。
 */
type CaptureMode string

const (
	/** CaptureModeRegion 表示交互式区域与窗口吸附截图。 */
	CaptureModeRegion CaptureMode = "region"
	/** CaptureModeDelay3s 表示 3 秒倒计时延时截图。 */
	CaptureModeDelay3s CaptureMode = "delay_3s"
	/** CaptureModeDelay5s 表示 5 秒倒计时延时截图。 */
	CaptureModeDelay5s CaptureMode = "delay_5s"
	/** CaptureModeRepeatLast 表示复用上一次成功选区的重复截图。 */
	CaptureModeRepeatLast CaptureMode = "repeat_last"
	/** CaptureModeScroll 表示滚动长截图。 */
	CaptureModeScroll CaptureMode = "scroll"
)

/**
 * CaptureRequest 描述发起屏幕捕获时的选项参数。
 */
type CaptureRequest struct {
	Mode              CaptureMode       `json:"mode"`
	Delay             time.Duration     `json:"delay,omitempty"`
	PreserveShadow    bool              `json:"preserve_shadow,omitempty"`
	WindowID          uint32            `json:"window_id,omitempty"`
	WindowMode        WindowCaptureMode `json:"window_mode,omitempty"`
	AutoRunOCR        bool              `json:"auto_run_ocr,omitempty"`
	HideMainPanel     bool              `json:"hide_main_panel,omitempty"`
	OverrideRegion    *Rect             `json:"override_region,omitempty"`
	PreferredDisplay  string            `json:"preferred_display,omitempty"`
	AutoSaveDirectory string            `json:"auto_save_directory,omitempty"`
}

/**
 * ScrollCaptureProgress 描述滚动长截图会话的实时状态、帧数、累计高度与缩略图预览信息。
 */
type ScrollCaptureProgress struct {
	State          ScrollCaptureState `json:"state"`
	FrameCount     int                `json:"frame_count"`
	Width          int                `json:"width"`
	TotalHeight    int                `json:"total_height"`
	ManualMode     bool               `json:"manual_mode"`
	WarningMessage string             `json:"warning_message,omitempty"`
	PreviewPNG     []byte             `json:"-"`
}

/**
 * ScrollCaptureCallbacks 定义滚动长截图执行期间向 UI 汇报进度、完成结果与错误的回调钩子。
 */
type ScrollCaptureCallbacks struct {
	OnProgress func(progress ScrollCaptureProgress)
	OnComplete func(result CaptureResult)
	OnError    func(err error)
}

/**
 * ScrollCaptureOptions 描述启动滚动长截图会话时的目标区域、高度上限与交互回调配置。
 */
type ScrollCaptureOptions struct {
	DisplayID  string                 `json:"display_id,omitempty"`
	Region     Rect                   `json:"region"`
	MaxHeight  int                    `json:"max_height,omitempty"`
	AutoScroll bool                   `json:"auto_scroll"`
	Callbacks  ScrollCaptureCallbacks `json:"-"`
}

/**
 * CollageRequest 描述多选图片一键拼图的输入集合与排版偏好。
 */
type CollageRequest struct {
	ItemIDs           []int64         `json:"item_ids,omitempty"`
	ImagePaths        []string        `json:"image_paths,omitempty"`
	Settings          CollageSettings `json:"settings"`
	Columns           int             `json:"columns,omitempty"`
	AutoSaveToHistory bool            `json:"auto_save_to_history"`
}

/**
 * CollageResult 封装多选图片拼图合成后的图像字节流、像素尺寸与可选入库记录。
 */
type CollageResult struct {
	ImagePNG    []byte    `json:"-"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	SourceCount int       `json:"source_count"`
	Item        *ClipItem `json:"item,omitempty"`
}

/**
 * CaptureResult 描述一次屏幕捕获成功后的图像输出与元数据。
 */
type CaptureResult struct {
	ImagePNG   []byte    `json:"-"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	Region     Rect      `json:"region"`
	DisplayID  string    `json:"display_id,omitempty"`
	SavedPath  string    `json:"saved_path,omitempty"`
	CapturedAt time.Time `json:"captured_at"`
}

/**
 * CaptureService 为二期截图模块预留的领域服务接口，负责区域截图、延时捕获、重复选区与滚动长截图。
 */
type CaptureService interface {
	/** CaptureRegion 启动多屏区域与窗口吸附截图流程。 */
	CaptureRegion(ctx context.Context, req CaptureRequest) (CaptureResult, error)
	/** CaptureDelayed 按指定延时倒计时后冻结屏幕并捕获画面。 */
	CaptureDelayed(ctx context.Context, delay time.Duration, req CaptureRequest) (CaptureResult, error)
	/** RepeatLastCapture 复用上次记录的选区直接捕获画面；若目标显示器越界则按规范回退。 */
	RepeatLastCapture(ctx context.Context) (CaptureResult, error)
	/** StartScrollCapture 启动滚动长截图与实时拼接流程。 */
	StartScrollCapture(ctx context.Context, req CaptureRequest) (CaptureResult, error)
	/** LastRegion 返回上一次成功截图的屏幕选区坐标，尚无记录时返回 false。 */
	LastRegion() (Rect, bool)
}

/**
 * PinWindowOptions 定义创建桌面悬浮贴图窗口时的配置选项。
 */
type PinWindowOptions struct {
	Title                string  `json:"title,omitempty"`
	InitialBounds        *Rect   `json:"initial_bounds,omitempty"`
	Opacity              float64 `json:"opacity,omitempty"`
	ShowAcrossSpaces     bool    `json:"show_across_spaces,omitempty"`
	EnableClickThrough   bool    `json:"enable_click_through,omitempty"`
	EnableOCRTextOverlay bool    `json:"enable_ocr_text_overlay,omitempty"`
}

/**
 * PinWindowInfo 描述当前活跃的桌面悬浮贴图窗口状态。
 */
type PinWindowInfo struct {
	PinID        string      `json:"pin_id"`
	ClipItemID   int64       `json:"clip_item_id,omitempty"`
	ContentType  ContentType `json:"content_type"`
	Bounds       Rect        `json:"bounds"`
	Opacity      float64     `json:"opacity"`
	ClickThrough bool        `json:"click_through"`
	CreatedAt    time.Time   `json:"created_at"`
}

/**
 * PinService 为二期桌面悬浮贴图模块预留的领域服务接口，支持图片贴图与文本/代码/色值便利贴。
 */
type PinService interface {
	/** PinImage 将原始 PNG 图像数据贴到桌面生成置顶悬浮窗。 */
	PinImage(ctx context.Context, pngData []byte, opts PinWindowOptions) (PinWindowInfo, error)
	/** PinClipItem 将剪贴板中的图片、文本、代码或色值条目贴到桌面。 */
	PinClipItem(ctx context.Context, item ClipItem, opts PinWindowOptions) (PinWindowInfo, error)
	/** UpdatePinImage 在二次标注保存后实时刷新已有贴图窗口内容。 */
	UpdatePinImage(ctx context.Context, pinID string, pngData []byte) error
	/** SetClickThrough 切换指定贴图窗口的鼠标穿透对照模式。 */
	SetClickThrough(ctx context.Context, pinID string, enabled bool) error
	/** SetOpacity 调节指定贴图窗口的不透明度（0.1 至 1.0）。 */
	SetOpacity(ctx context.Context, pinID string, opacity float64) error
	/** ClosePin 关闭指定桌面悬浮贴图窗口。 */
	ClosePin(ctx context.Context, pinID string) error
	/** ListPins 返回当前全部活跃的桌面贴图窗口列表。 */
	ListPins() []PinWindowInfo
}

/**
 * OCRTextBlock 表示离线 OCR 识别出的单块文字及其在原图中的归一化或像素边界框。
 * 该边界框同时复用于贴图划词取字与一键敏感打码定位。
 */
type OCRTextBlock struct {
	Text       string  `json:"text"`
	Bounds     Rect    `json:"bounds"`
	Confidence float64 `json:"confidence"`
}

/**
 * OCRResult 封装纯本地离线文字识别的全文与分块坐标结果。
 */
type OCRResult struct {
	FullText string         `json:"full_text"`
	Blocks   []OCRTextBlock `json:"blocks"`
	Engine   string         `json:"engine"`
	Duration time.Duration  `json:"duration"`
}

/**
 * QRCodeItem 表示从图像中离线解析出的单个二维码 payload 及定位框。
 */
type QRCodeItem struct {
	Payload string `json:"payload"`
	IsURL   bool   `json:"is_url"`
	Bounds  Rect   `json:"bounds"`
}

/**
 * OCRService 为二期离线识别模块预留的领域服务接口，封装 macOS Vision 原生 OCR 与二维码解析。
 */
type OCRService interface {
	/** RecognizeImage 对输入的图像字节流执行纯本地离线文字识别。 */
	RecognizeImage(ctx context.Context, imageBytes []byte, languages []string) (OCRResult, error)
	/** DetectQRCodes 从输入图像中离线检测并解析一个或多个二维码。 */
	DetectQRCodes(ctx context.Context, imageBytes []byte) ([]QRCodeItem, error)
}
