/**
 * Package maccapture 提供 AmberClipper 面向 macOS 的原生屏幕捕获与叠加窗口控制能力。
 *
 * 涵盖屏幕录制权限静默检测与显式请求、多显示器与 Retina 缩放枚举、全局光标定位、
 * 基于 ScreenCaptureKit 的显示器冻结帧捕获、可见窗口 Z-Order 枚举、
 * 截图叠加窗层级提升、贴图跨空间配置以及 CoreText 多行文本 RGBA 光栅化。
 * 同时提供线程安全的 FakeCapturer 供单元测试完全脱离屏幕录制权限运行。
 */
package maccapture

import (
	"context"
	"io"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/native"
)

/**
 * maccapture 模块声明的结构化原生错误码，Go 调用方可通过 errors.Is 精确判定。
 */
var (
	/** ErrPermissionDenied 表示当前进程未获授 macOS 屏幕录制权限。 */
	ErrPermissionDenied = native.NewError("permission_denied")
	/** ErrDisplayNotFound 表示指定的显示器 ID 不存在或当前未处于活跃状态。 */
	ErrDisplayNotFound = native.NewError("display_not_found")
	/** ErrCaptureFailed 表示系统屏幕帧捕获、像素提取或图像光栅化执行失败。 */
	ErrCaptureFailed = native.NewError("capture_failed")
	/** ErrInvalidArgument 表示调用入参为空、范围非法或颜色格式无效。 */
	ErrInvalidArgument = native.NewError("invalid_argument")
	/** ErrWindowInvalid 表示传入的 MyGo 窗口无效、尚未就绪或已销毁。 */
	ErrWindowInvalid = native.NewError("window_invalid")
	/** ErrWindowNotFound 表示请求捕获的 CoreGraphics 窗口 ID 不存在或已关闭。 */
	ErrWindowNotFound = native.NewError("window_not_found")
	/** ErrWindowCaptureFallback 表示系统策略或版本限制导致无法捕获独立窗口透明图像，调用方应平滑回退矩形裁切。 */
	ErrWindowCaptureFallback = native.NewError("window_capture_fallback")
)

/**
 * ScreenRect 描述屏幕全局逻辑坐标系下的矩形区域。
 * 坐标原点固定为主显示器左上角，X 轴向右递增，Y 轴向下递增，单位为逻辑点（pt），
 * 与 mygo.Screen 及 CGWindowListCopyWindowInfo 坐标系保持一致。
 */
type ScreenRect struct {
	/** X 为矩形左上角在全局逻辑坐标系中的水平位置（pt）。 */
	X float64
	/** Y 为矩形左上角在全局逻辑坐标系中的垂直位置（pt）。 */
	Y float64
	/** Width 为矩形逻辑宽度（pt）。 */
	Width float64
	/** Height 为矩形逻辑高度（pt）。 */
	Height float64
}

/**
 * DisplayInfo 描述单个活跃显示器的拓扑边界、物理像素与缩放因子信息。
 */
type DisplayInfo struct {
	/** DisplayID 为 CoreGraphics 显示器 ID 的十进制字符串标识。 */
	DisplayID string
	/** Label 为显示器的本地化名称（如内建视网膜显示器或外接显示器型号）。 */
	Label string
	/** LogicalBounds 为显示器在主屏左上角逻辑坐标系下的边界矩形。 */
	LogicalBounds ScreenRect
	/** PixelWidth 为显示器渲染帧缓冲的物理像素宽度。 */
	PixelWidth int
	/** PixelHeight 为显示器渲染帧缓冲的物理像素高度。 */
	PixelHeight int
	/** ScaleFactor 为 Retina 缩放倍率（如 2.0 或 1.0）。 */
	ScaleFactor float64
	/** IsPrimary 指示该显示器是否为主显示器（原点所在屏幕）。 */
	IsPrimary bool
	/** IsInternal 指示该显示器是否为机身内建屏幕。 */
	IsInternal bool
}

/**
 * CursorInfo 描述采样瞬间系统光标的全局逻辑坐标与所在显示器。
 */
type CursorInfo struct {
	/** X 为光标在主屏左上角逻辑坐标系下的水平位置（pt）。 */
	X float64
	/** Y 为光标在主屏左上角逻辑坐标系下的垂直位置（pt）。 */
	Y float64
	/** DisplayID 为光标当前所在活跃显示器的 DisplayID。 */
	DisplayID string
}

/**
 * CapturedDisplay 表示单次显示器冻结帧捕获的图像结果与元数据。
 * ImageRGBA 固定采用标准非预乘 8 位 sRGB RGBA 字节序（每像素 4 字节：R、G、B、A），
 * 行步长为 Stride（通常为 PixelWidth * 4），可直接构造 Go image.NRGBA 实现零误差像素读取。
 * 原生捕获只返回 FrameToken，像素由 CaptureFrame 分条读入 ImageRGBA；替身可直接填充 ImageRGBA 或 ImagePNG。
 */
type CapturedDisplay struct {
	/** Display 为本次捕获目标显示器的完整元数据。 */
	Display DisplayInfo
	/** ImageRGBA 为标准非预乘 RGBA（NRGBA）像素缓冲，按自顶向下逐行排列。 */
	ImageRGBA []byte
	/** Stride 为 ImageRGBA 每行占用的字节跨度。 */
	Stride int
	/** ImagePNG 为可选的 PNG 编码字节流；快速原生捕获路径优先返回 ImageRGBA 并将此项留空。 */
	ImagePNG []byte
	/** CapturedAt 为冻结帧捕获完成的时间戳。 */
	CapturedAt time.Time
	/** FrameToken 为原生侧暂存画面的句柄，0 表示像素已随结果返回。业务代码应通过 CaptureFrame 取得完整画面。 */
	FrameToken int64
}

/**
 * WindowInfo 描述屏幕上单个可见应用窗口的标识、归属与几何信息。
 */
type WindowInfo struct {
	/** WindowID 为 CoreGraphics 全局窗口编号（CGWindowID）。 */
	WindowID uint32
	/** DisplayID 为窗口主要所在或被过滤匹配到的显示器 ID。 */
	DisplayID string
	/** Title 为窗口标题；若无屏幕录制权限，系统可能返回空字符串。 */
	Title string
	/** OwnerName 为窗口所属应用的展示名称。 */
	OwnerName string
	/** BundleID 为窗口所属应用的 Bundle 标识符。 */
	BundleID string
	/** Bounds 为窗口在主屏左上角逻辑坐标系下的边界矩形。 */
	Bounds ScreenRect
	/** ZOrder 为前到后层叠顺序索引，0 表示最顶层窗口。 */
	ZOrder int
}

/**
 * RenderedText 表示 CoreText 多行文本光栅化输出的标准 RGBA 图像缓冲。
 * ImageRGBA 采用标准非预乘 8 位 sRGB RGBA 字节序（每像素 4 字节，行步长 Width * 4），
 * 可直接封装为 Go image.NRGBA 参与离线标注合成。
 */
type RenderedText struct {
	/** ImageRGBA 为标准非预乘 RGBA（NRGBA）像素数据，透明背景，长度等于 Width * Height * 4。 */
	ImageRGBA []byte
	/** Width 为输出图像的像素宽度。 */
	Width int
	/** Height 为输出图像的像素高度。 */
	Height int
}

/**
 * CapturedWindow 表示单次独立窗口透明阴影捕获的图像结果与元数据。
 * ImageRGBA 采用标准非预乘 8 位 sRGB RGBA（NRGBA）字节序，保留圆角透明背景与原生软阴影 Alpha 通道。
 */
type CapturedWindow struct {
	/** WindowID 为目标窗口的 CoreGraphics 窗口编号。 */
	WindowID uint32
	/** DisplayID 为窗口主要所在显示器的 DisplayID。 */
	DisplayID string
	/** WindowBounds 为目标窗口在主屏左上角全局逻辑坐标系中的原始窗口边界（不含外扩阴影）。 */
	WindowBounds ScreenRect
	/** ScaleFactor 为捕获窗口所采用的 Retina 缩放倍率。 */
	ScaleFactor float64
	/** ImageRGBA 为标准非预乘 RGBA（NRGBA）像素缓冲，自顶向下逐行排列。 */
	ImageRGBA []byte
	/** Stride 为 ImageRGBA 每行占用的字节跨度（通常等于 Width * 4）。 */
	Stride int
	/** Width 为输出图像的物理像素宽度（含外扩透明阴影区）。 */
	Width int
	/** Height 为输出图像的物理像素高度（含外扩透明阴影区）。 */
	Height int
	/** HasShadow 指示本次捕获结果是否包含 macOS 原生窗口软阴影。 */
	HasShadow bool
	/** CapturedAt 为窗口图像捕获完成的时间戳。 */
	CapturedAt time.Time
}

/**
 * RegionGrabber 表示绑定到目标显示器局部逻辑选区的高频抓帧会话句柄。
 * 在滚动长截图期间复用排除本进程窗口的原生过滤器与局部 sourceRect，
 * 使用完毕后必须调用 Close 释放底层捕获资源。
 */
type RegionGrabber interface {
	io.Closer

	/**
	 * Grab 捕获当前局部选区的一帧静态像素缓冲（标准非预乘 RGBA）。
	 * @param ctx 支持取消与超时的上下文。
	 * @returns 包含局部选区像素缓冲、行步长与局部边界元数据的 CapturedDisplay。
	 */
	Grab(ctx context.Context) (CapturedDisplay, error)
}

/**
 * Capturer 定义 macOS 原生屏幕捕获、窗口探测、窗口层级控制与文本光栅化契约。
 * 在 macOS 上由 Swift 动态库实现，单元测试可注入 FakeCapturer 脱离录屏权限运行。
 */
//mygo:native
type Capturer interface {
	/**
	 * CheckScreenRecordingPermission 调用 CGPreflightScreenCaptureAccess 静默检测屏幕录制权限，绝不触发系统弹窗。
	 * @returns 已获授屏幕录制权限返回 true，否则返回 false。
	 */
	CheckScreenRecordingPermission() bool

	/**
	 * RequestScreenRecordingPermission 在主线程显式调用 CGRequestScreenCaptureAccess 请求屏幕录制权限。
	 * 仅应在用户主动触发截图或点击授权引导按钮时调用。
	 * @returns 当前是否已获授屏幕录制权限。
	 */
	//mygo:mainthread
	RequestScreenRecordingPermission() bool

	/**
	 * ListDisplays 枚举当前全部活跃显示器，输出左上角原点逻辑边界、物理像素尺寸与 Retina 缩放倍率。
	 * @returns 活跃显示器切片（主显示器优先排在首位）及可能的错误。
	 */
	ListDisplays() ([]DisplayInfo, error)

	/**
	 * CursorLocation 获取当前鼠标光标的全局逻辑坐标及所在显示器 ID。
	 * @returns 光标位置信息及可能的查询错误。
	 */
	CursorLocation() (CursorInfo, error)

	/**
	 * WarmUp 预先枚举可共享内容并缓存各显示器的截图过滤器，缩短启动后首次截图的等待。
	 * 只读取显示器与应用清单，不截取任何画面；未授权时直接返回 ErrPermissionDenied，绝不弹窗。
	 * @param ctx 支持取消的上下文。
	 * @returns 预热失败的原因；调用方可忽略，首次截图会自行重新枚举。
	 */
	WarmUp(ctx context.Context) error

	/**
	 * CaptureDisplayFrame 极速捕获目标显示器的静态冻结帧，并排除当前进程自身窗口。
	 * 未授予屏幕录制权限时立即返回 ErrPermissionDenied；displayID 为空返回 ErrInvalidArgument；
	 * 目标显示器不存在返回 ErrDisplayNotFound。
	 * @param ctx 支持取消与超时的上下文。
	 * @param displayID 目标显示器的 DisplayID。
	 * @returns 包含标准非预乘 RGBA 像素缓冲与行步长的冻结帧结果。
	 */
	CaptureDisplayFrame(ctx context.Context, displayID string) (CapturedDisplay, error)

	/**
	 * CopyFrameRows 将暂存画面从 firstRow 起的若干整行转换为 RGBA 写入 into。
	 * 分条读取避免整张画面经过桥接层时产生数十 MB 临时分配。
	 * @param token CaptureDisplayFrame 返回的 FrameToken。
	 * @param firstRow 起始行，自顶向下从 0 计。
	 * @param into 至少能容纳一整行的缓冲区。
	 * @returns 本次写入的行数；句柄无效返回 ErrInvalidArgument。
	 */
	CopyFrameRows(token int64, firstRow int, into *native.Buffer) (int, error)

	/**
	 * ReleaseFrame 释放暂存画面，重复调用安全。
	 * @param token CaptureDisplayFrame 返回的 FrameToken。
	 */
	ReleaseFrame(token int64)

	/**
	 * OpenRegionGrabber 为指定显示器的局部逻辑选区打开可复用抓帧句柄（面向滚动长截图高频采集）。
	 * 内部缓存排除本进程窗口的捕获过滤器与局部 sourceRect，避免每帧重复全屏拷贝与 IPC 枚举。
	 * 未授予屏幕录制权限时静默返回 ErrPermissionDenied；参数非法返回 ErrInvalidArgument；
	 * 目标显示器不存在返回 ErrDisplayNotFound。
	 * @param displayID 目标显示器的 DisplayID。
	 * @param region 全局逻辑坐标系下的目标抓帧选区矩形。
	 * @returns 局部抓帧句柄与可能的错误。
	 */
	OpenRegionGrabber(displayID string, region ScreenRect) (RegionGrabber, error)

	/**
	 * CaptureWindowImage 使用 ScreenCaptureKit 独立窗口过滤器捕获单个应用窗口的透明背景图像。
	 * includeShadow 为 true 时保留 macOS 原生窗口圆角透明区与柔和投影 Alpha 通道；
	 * 未授予屏幕录制权限时返回 ErrPermissionDenied，目标窗口不存在返回 ErrWindowNotFound，
	 * 受系统限制无法单窗捕获时返回 ErrWindowCaptureFallback 供上层平滑回退矩形裁切。
	 * @param ctx 支持取消与超时的上下文。
	 * @param windowID 目标 CoreGraphics 窗口 ID。
	 * @param includeShadow 是否保留 macOS 原生窗口投影。
	 * @returns 携带非预乘 RGBA 像素缓冲与窗口元数据的 CapturedWindow。
	 */
	CaptureWindowImage(ctx context.Context, windowID uint32, includeShadow bool) (CapturedWindow, error)

	/**
	 * ListVisibleWindows 枚举屏幕上的可见应用窗口，自动过滤自身进程、非 0 层级及宽高小于 16pt 的幽灵窗口。
	 * 保持从前到后的 Z-Order（0 为最顶层）；传入非空 displayID 时按目标显示器过滤，传入空字符串返回全部显示器窗口。
	 * @param displayID 目标显示器 ID，传空字符串表示不过滤特定显示器。
	 * @returns 过滤后的可见窗口列表及可能的错误。
	 */
	ListVisibleWindows(displayID string) ([]WindowInfo, error)

	/**
	 * PromoteOverlayWindow 在主线程将截图叠加窗的 NSWindow 提升至屏幕保护层并覆盖菜单栏与 Dock。
	 * 同时配置跨空间与全屏辅助行为、隐藏系统标题栏并精准设置窗口全局逻辑边界。
	 * @param win 目标 MyGo 窗口句柄。
	 * @param bounds 目标全局逻辑坐标边界（主屏左上角原点）。
	 * @returns 窗口无效或边界参数非法时返回错误。
	 */
	//mygo:mainthread
	PromoteOverlayWindow(win *mygo.Window, bounds ScreenRect) error

	/**
	 * ConfigurePinWindowSpaces 在主线程按 acrossSpaces 开关配置贴图置顶窗的 macOS 空间跟随行为。
	 * acrossSpaces 为 true 时启用跨桌面空间与全屏辅助显示；为 false 时切换为跟随激活空间。
	 * @param win 目标 MyGo 贴图窗口句柄。
	 * @param acrossSpaces 是否允许贴图窗口跟随所有桌面与全屏空间。
	 * @returns 窗口无效时返回错误。
	 */
	//mygo:mainthread
	ConfigurePinWindowSpaces(win *mygo.Window, acrossSpaces bool) error

	/**
	 * RenderTextRGBA 使用 CoreText 与 PingFang SC / SF Pro 字体将多行文本光栅化为标准非预乘 RGBA 缓冲。
	 * @param text 待渲染的非空文本内容（支持显式换行符）。
	 * @param fontSize 字体像素/逻辑大小，必须大于 0。
	 * @param maxWidth 自动换行最大宽度，大于 0 时按该宽度折行，等于 0 时按文本自然宽度排版。
	 * @param colorHex 十六进制颜色值（支持 #RGB、#RRGGBB、#RRGGBBAA，可省略前导 #）。
	 * @returns 光栅化后的 RGBA 像素缓冲与图像宽高。
	 */
	RenderTextRGBA(text string, fontSize float64, maxWidth float64, colorHex string) (RenderedText, error)
}
