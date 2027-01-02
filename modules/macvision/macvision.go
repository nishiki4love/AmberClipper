/**
 * Package macvision 提供 AmberClipper 面向 macOS 的原生离线 Vision OCR 与二维码解析能力。
 *
 * 底层仅依赖 macOS 13.0+ 系统内置框架（Vision、CoreGraphics、ImageIO、Foundation），
 * 实现零外部依赖、零网络请求的离线文字识别与多二维码检测，并统一将 Vision 左下角原点坐标
 * 转换为左上角原点坐标；同时提供线程安全的 FakeRecognizer 供上层业务与测试使用。
 */
package macvision

import (
	"context"

	"github.com/egoist/mygo/native"
)

/**
 * EngineAppleVision 表示由 macOS 系统内置 Apple Vision 框架执行的离线识别引擎标识。
 */
const EngineAppleVision = "apple_vision"

/**
 * macvision 模块声明的结构化原生错误码，Go 调用方可通过 errors.Is 精确判定错误类型。
 */
var (
	/** ErrInvalidImage 表示传入的图像字节为空、格式不受支持或无法通过 ImageIO 解码。 */
	ErrInvalidImage = native.NewError("invalid_image")
	/** ErrRecognitionFailed 表示 Apple Vision 文字识别请求执行失败。 */
	ErrRecognitionFailed = native.NewError("recognition_failed")
	/** ErrBarcodeFailed 表示 Apple Vision 二维码与条码检测请求执行失败。 */
	ErrBarcodeFailed = native.NewError("barcode_failed")
)

/**
 * NormalizedRect 描述以图像左上角为原点的归一化矩形区域，各分量取值范围为 [0, 1]。
 */
type NormalizedRect struct {
	/** X 为矩形左边缘相对图像宽度的归一化坐标。 */
	X float64
	/** Y 为矩形上边缘相对图像高度的归一化坐标。 */
	Y float64
	/** Width 为矩形宽度相对图像宽度的归一化比例。 */
	Width float64
	/** Height 为矩形高度相对图像高度的归一化比例。 */
	Height float64
}

/**
 * PixelRect 描述以原图像左上角为原点的像素级矩形区域，单位为像素。
 */
type PixelRect struct {
	/** X 为矩形左边缘在原图像中的像素横坐标。 */
	X float64
	/** Y 为矩形上边缘在原图像中的像素纵坐标。 */
	Y float64
	/** Width 为矩形在原图像中的像素宽度。 */
	Width float64
	/** Height 为矩形在原图像中的像素高度。 */
	Height float64
}

/**
 * TextBlock 表示单条识别出的视觉文本块及其在原图中的左上角原点定位框。
 */
type TextBlock struct {
	/** Text 为该文本块置信度最高的识别字符串。 */
	Text string
	/** Bounds 为左上角原点归一化包围盒。 */
	Bounds NormalizedRect
	/** PixelBounds 为左上角原点原图像素包围盒。 */
	PixelBounds PixelRect
	/** Confidence 为 Vision 输出的识别置信度，取值范围通常为 [0, 1]。 */
	Confidence float64
}

/**
 * RecognizeResult 表示单次离线文字识别的完整结果，含按阅读顺序拼接的全文与结构化文本块。
 */
type RecognizeResult struct {
	/** FullText 为按从上到下、同行从左到右阅读顺序拼接后的完整识别文本。 */
	FullText string
	/** Blocks 为按视觉阅读顺序排列的识别文本块列表。 */
	Blocks []TextBlock
	/** Engine 为执行本次识别的引擎标识（原生实现固定为 apple_vision）。 */
	Engine string
	/** DurationMs 为原生识别实际耗时，单位为毫秒。 */
	DurationMs int64
}

/**
 * BarcodeItem 表示单张图像中检测到的单个二维码或条码及其左上角原点定位框。
 */
type BarcodeItem struct {
	/** Payload 为解码后的二维码或条码有效负载字符串。 */
	Payload string
	/** Symbology 为规范化后的码制标识（如 qr、ean13、code128 等）。 */
	Symbology string
	/** Bounds 为左上角原点归一化包围盒。 */
	Bounds NormalizedRect
	/** PixelBounds 为左上角原点原图像素包围盒。 */
	PixelBounds PixelRect
}

/**
 * Recognizer 定义 macOS 原生离线文字识别与二维码解析契约。
 * 原生实现由 Swift 动态库提供，测试与无 GUI 场景可注入 FakeRecognizer 替身。
 */
//mygo:native
type Recognizer interface {
	/**
	 * RecognizeText 对输入的 PNG/JPEG 等图像字节流执行离线高精度文字识别。
	 * 当 languages 为空时，默认使用 ["zh-Hans", "zh-Hant", "en-US"] 进行识别。
	 * @param ctx 控制取消与超时的上下文对象。
	 * @param imageData 待识别图像的原始字节流。
	 * @param languages 期望优先识别的 BCP 47 语言标签列表，可为空。
	 * @returns 包含阅读顺序全文、文本块定位、引擎标识及耗时的识别结果，或结构化错误。
	 */
	RecognizeText(ctx context.Context, imageData []byte, languages []string) (RecognizeResult, error)

	/**
	 * DetectBarcodes 对输入的 PNG/JPEG 等图像字节流执行离线二维码与常见条码检测。
	 * 支持单张图片中的单个或多个码体，自动过滤空 payload 并统一转换定位框为左上角原点。
	 * @param ctx 控制取消与超时的上下文对象。
	 * @param imageData 待检测图像的原始字节流。
	 * @returns 检测到的有效码体列表或结构化错误。
	 */
	DetectBarcodes(ctx context.Context, imageData []byte) ([]BarcodeItem, error)
}
