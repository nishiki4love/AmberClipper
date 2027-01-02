package ocr

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * RouterOptions 配置可热切换的离线 OCR 识别路由引擎。
 */
type RouterOptions struct {
	/** AppleVision 为默认系统原生离线识别与二维码检测器（必填）。 */
	AppleVision macvision.Recognizer
	/** ModelManager 负责本地增强 ONNX 模型管理与加载前强制 SHA-256 校验。 */
	ModelManager *ModelManager
	/** ONNXSession 为带懒加载与 60s 空闲卸载能力的增强 ONNX 推理会话。 */
	ONNXSession *ManagedONNXSession
	/** InitialEngine 为初始生效引擎（apple_vision 或 local_onnx，默认 apple_vision）。 */
	InitialEngine string
	/** InitialModelID 为初始增强模型 ID；留空时使用 DefaultONNXModelID。 */
	InitialModelID string
	/** OnFallback 当增强引擎未就绪、校验失败或推理出错而自动回退 Apple Vision 时触发。 */
	OnFallback func(reason string)
}

/**
 * RouterRecognizer 实现 macvision.Recognizer 契约，支持在系统原生 Apple Vision
 * 与本地离线增强 ONNX 模型之间零重启无损热切换：
 * 1. 文字识别按当前引擎路由；选择 local_onnx 时每次加载前强制执行 SHA-256 二次校验；
 * 2. 模型未安装、校验失败、动态库缺失或推理失败时平滑回退至 Apple Vision 并记录最近回退原因；
 * 3. 二维码与条码检测始终复用零常驻内存的 Apple Vision。
 */
type RouterRecognizer struct {
	appleVision macvision.Recognizer
	modelMgr    *ModelManager
	onnxSession *ManagedONNXSession
	onFallback  func(string)

	mu            sync.RWMutex
	activeEngine  string
	activeModelID string
	/** lastFallbackReason 在读取时按当前界面语言生成说明，为空表示没有回退。 */
	lastFallbackReason func() string
}

var _ macvision.Recognizer = (*RouterRecognizer)(nil)

/**
 * NewRouterRecognizer 创建支持热切换与平滑回退的 OCR 路由识别器实例。
 * @param opts 路由引擎依赖与初始配置。
 * @returns 初始化完成的 RouterRecognizer 指针。
 */
func NewRouterRecognizer(opts RouterOptions) *RouterRecognizer {
	engine := strings.TrimSpace(opts.InitialEngine)
	if engine != EngineLocalONNX {
		engine = EngineAppleVision
	}
	modelID := strings.TrimSpace(opts.InitialModelID)
	if modelID == "" {
		modelID = DefaultONNXModelID
	}
	return &RouterRecognizer{
		appleVision:   opts.AppleVision,
		modelMgr:      opts.ModelManager,
		onnxSession:   opts.ONNXSession,
		onFallback:    opts.OnFallback,
		activeEngine:  engine,
		activeModelID: modelID,
	}
}

/**
 * SetEngine 运行期无损热切换默认文字识别引擎（无需重启应用）。
 * 当从 local_onnx 切回 apple_vision 时主动立即释放已加载的模型权重，回收驻留内存。
 * @param engine 目标引擎标识（apple_vision 或 local_onnx）。
 * @param modelID 可选增强模型 ID（为空时保留原配置）。
 */
func (r *RouterRecognizer) SetEngine(engine string, modelID string) {
	norm := strings.TrimSpace(engine)
	if norm != EngineLocalONNX {
		norm = EngineAppleVision
	}

	r.mu.Lock()
	prev := r.activeEngine
	r.activeEngine = norm
	if trimmed := strings.TrimSpace(modelID); trimmed != "" {
		r.activeModelID = trimmed
	}
	if norm == EngineAppleVision {
		r.lastFallbackReason = nil
	}
	session := r.onnxSession
	r.mu.Unlock()

	if prev == EngineLocalONNX && norm == EngineAppleVision && session != nil {
		_ = session.Release()
	}
}

/**
 * ActiveEngine 返回当前配置的期望文字识别引擎标识。
 * @returns apple_vision 或 local_onnx。
 */
func (r *RouterRecognizer) ActiveEngine() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.activeEngine
}

/**
 * ActiveModelID 返回当前配置的增强 OCR 模型标识。
 * @returns 模型 ID 字符串。
 */
func (r *RouterRecognizer) ActiveModelID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.activeModelID
}

/**
 * LastFallbackReason 返回最近一次调用增强引擎失败并平滑回退至 Apple Vision 的原因，文案随界面语言变化；
 * 最近一次正常命中目标引擎时返回空字符串。
 * @returns 回退原因说明。
 */
func (r *RouterRecognizer) LastFallbackReason() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.lastFallbackReason == nil {
		return ""
	}
	return r.lastFallbackReason()
}

/**
 * RecognizeText 按当前选定引擎执行离线文字识别；增强引擎异常时平滑回退 Apple Vision。
 * @param ctx 调用上下文。
 * @param imageData 待识别图像字节流。
 * @param languages 请求的识别语言列表。
 * @returns 识别结果与可能的错误。
 */
func (r *RouterRecognizer) RecognizeText(ctx context.Context, imageData []byte, languages []string) (macvision.RecognizeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return macvision.RecognizeResult{}, err
	}

	r.mu.RLock()
	engine := r.activeEngine
	modelID := r.activeModelID
	r.mu.RUnlock()

	if engine == EngineLocalONNX {
		res, fallbackReason, ok := r.tryRecognizeWithONNX(ctx, modelID, imageData, languages)
		if ok {
			r.setFallbackReason(nil)
			return res, nil
		}
		if ctx.Err() != nil {
			return macvision.RecognizeResult{}, ctx.Err()
		}
		r.setFallbackReason(fallbackReason)
		if r.onFallback != nil && fallbackReason != nil {
			r.onFallback(fallbackReason())
		}
	} else {
		r.setFallbackReason(nil)
	}

	if r.appleVision == nil {
		return macvision.RecognizeResult{}, ErrNilRecognizer
	}
	return r.appleVision.RecognizeText(ctx, imageData, languages)
}

/**
 * DetectBarcodes 始终复用零常驻内存的 Apple Vision 执行离线二维码与条码检测。
 * @param ctx 调用上下文。
 * @param imageData 待检测图像字节流。
 * @returns 检测到的有效码体列表或错误。
 */
func (r *RouterRecognizer) DetectBarcodes(ctx context.Context, imageData []byte) ([]macvision.BarcodeItem, error) {
	if r.appleVision == nil {
		return nil, ErrNilRecognizer
	}
	return r.appleVision.DetectBarcodes(ctx, imageData)
}

func (r *RouterRecognizer) tryRecognizeWithONNX(
	ctx context.Context,
	modelID string,
	imageData []byte,
	languages []string,
) (macvision.RecognizeResult, func() string, bool) {
	if r.modelMgr == nil || r.onnxSession == nil {
		return macvision.RecognizeResult{}, locales.DomainOCRFallbackNotConfigured, false
	}

	// 每次进入增强识别路径前强制执行本地 SHA-256 完整性校验，阻断被篡改模型加载。
	modelPath, err := r.modelMgr.VerifyInstalledForLoad(modelID)
	if err != nil {
		switch {
		case errors.Is(err, ErrModelSourceUnconfigured):
			return macvision.RecognizeResult{}, locales.DomainOCRFallbackNoSource, false
		case errors.Is(err, ErrModelChecksumMismatch):
			return macvision.RecognizeResult{}, locales.DomainOCRFallbackChecksum, false
		case errors.Is(err, ErrModelNotInstalled):
			return macvision.RecognizeResult{}, locales.DomainOCRFallbackNotDownloaded, false
		default:
			return macvision.RecognizeResult{}, locales.DomainOCRFallbackUnavailable, false
		}
	}

	res, err := r.onnxSession.Recognize(ctx, modelPath, imageData, languages)
	if err != nil {
		if ctx.Err() != nil {
			return macvision.RecognizeResult{}, nil, false
		}
		if errors.Is(err, ErrONNXRuntimeUnavailable) {
			return macvision.RecognizeResult{}, locales.DomainOCRFallbackRuntime, false
		}
		return macvision.RecognizeResult{}, locales.DomainOCRFallbackFailed, false
	}
	if res.Engine == "" {
		res.Engine = EngineLocalONNX
	}
	return res, nil, true
}

func (r *RouterRecognizer) setFallbackReason(reason func() string) {
	r.mu.Lock()
	r.lastFallbackReason = reason
	r.mu.Unlock()
}
