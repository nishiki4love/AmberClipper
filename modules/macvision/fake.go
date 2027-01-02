package macvision

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

/**
 * CallRecord 记录 FakeRecognizer 上发生的一次接口调用，便于单元测试断言入参与错误状态。
 */
type CallRecord struct {
	/** Method 为被调用的 Recognizer 方法名（RecognizeText 或 DetectBarcodes）。 */
	Method string
	/** ImageLen 为本次调用传入图像字节流的长度。 */
	ImageLen int
	/** Languages 为 RecognizeText 传入的语言列表副本。 */
	Languages []string
	/** Err 为本次调用返回给上层的错误。 */
	Err error
}

/**
 * FakeRecognizer 是 Recognizer 接口的纯内存线程安全替身实现。
 * 支持预设识别文本块、多二维码结果、异步延迟模拟、上下文取消响应与按方法错误注入，
 * 供 internal/ocr 与端到端测试脱离 macOS 原生动态库独立运行。
 */
type FakeRecognizer struct {
	mu              sync.RWMutex
	recognizeResult RecognizeResult
	barcodes        []BarcodeItem
	delay           time.Duration
	injectedErrors  map[string]error
	calls           []CallRecord
}

/** 编译期断言 FakeRecognizer 完整实现 Recognizer 接口。 */
var _ Recognizer = (*FakeRecognizer)(nil)

/**
 * NewFakeRecognizer 创建一个默认引擎为 apple_vision 且结果为空的 FakeRecognizer 实例。
 * @returns 初始化完成的 FakeRecognizer 指针。
 */
func NewFakeRecognizer() *FakeRecognizer {
	return &FakeRecognizer{
		recognizeResult: RecognizeResult{
			Engine: EngineAppleVision,
		},
		injectedErrors: make(map[string]error),
	}
}

/**
 * SetRecognizeResult 预设 RecognizeText 返回的完整识别结果。
 * 若未指定 Engine，则默认填充 apple_vision；若未指定 FullText 但存在 Blocks，则自动按块拼接全文。
 * @param result 要预设的识别结果，内部会对切片执行深拷贝。
 */
func (f *FakeRecognizer) SetRecognizeResult(result RecognizeResult) {
	f.mu.Lock()
	defer f.mu.Unlock()

	copied := cloneRecognizeResult(result)
	if copied.Engine == "" {
		copied.Engine = EngineAppleVision
	}
	if copied.FullText == "" && len(copied.Blocks) > 0 {
		copied.FullText = joinTextBlocks(copied.Blocks)
	}
	f.recognizeResult = copied
}

/**
 * SetTextBlocks 按文本块列表快速预设识别结果，并自动派生对应的 FullText。
 * @param blocks 预设的文本块列表。
 */
func (f *FakeRecognizer) SetTextBlocks(blocks []TextBlock) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cloned := slices.Clone(blocks)
	engine := f.recognizeResult.Engine
	if engine == "" {
		engine = EngineAppleVision
	}
	f.recognizeResult = RecognizeResult{
		FullText:   joinTextBlocks(cloned),
		Blocks:     cloned,
		Engine:     engine,
		DurationMs: f.recognizeResult.DurationMs,
	}
}

/**
 * SetBarcodes 预设 DetectBarcodes 返回的单个或多个二维码及条码结果。
 * @param items 预设的码体列表，内部会执行深拷贝隔离。
 */
func (f *FakeRecognizer) SetBarcodes(items []BarcodeItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.barcodes = slices.Clone(items)
}

/**
 * SetDelay 设置模拟识别耗时延迟，用于在测试中验证异步取消与超时行为。
 * 传入小于等于 0 的时长将关闭延迟。
 * @param delay 模拟延迟时长。
 */
func (f *FakeRecognizer) SetDelay(delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if delay < 0 {
		delay = 0
	}
	f.delay = delay
}

/**
 * SetError 为指定方法名注入模拟错误，传入 nil 时清除该方法的错误注入。
 * @param method Recognizer 接口方法名（如 "RecognizeText"、"DetectBarcodes"）。
 * @param err 要返回的错误，传 nil 表示恢复正常返回。
 */
func (f *FakeRecognizer) SetError(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.injectedErrors, method)
		return
	}
	f.injectedErrors[method] = err
}

/**
 * SetRecognizeError 为 RecognizeText 注入或清除模拟错误。
 * @param err 要返回的错误，传 nil 表示清除注入。
 */
func (f *FakeRecognizer) SetRecognizeError(err error) {
	f.SetError("RecognizeText", err)
}

/**
 * SetBarcodeError 为 DetectBarcodes 注入或清除模拟错误。
 * @param err 要返回的错误，传 nil 表示清除注入。
 */
func (f *FakeRecognizer) SetBarcodeError(err error) {
	f.SetError("DetectBarcodes", err)
}

/**
 * RecognizeText 执行模拟离线文字识别，支持延迟等待、上下文取消、错误注入与空图像校验。
 * @param ctx 调用上下文，用于取消与超时控制。
 * @param imageData 待识别图像字节流，为空时返回 ErrInvalidImage。
 * @param languages 请求的识别语言列表。
 * @returns 深拷贝后的预设识别结果或错误。
 */
func (f *FakeRecognizer) RecognizeText(ctx context.Context, imageData []byte, languages []string) (RecognizeResult, error) {
	langCopy := slices.Clone(languages)
	rec := CallRecord{
		Method:    "RecognizeText",
		ImageLen:  len(imageData),
		Languages: langCopy,
	}

	if err := ctx.Err(); err != nil {
		rec.Err = err
		f.recordCall(rec)
		return RecognizeResult{}, err
	}

	delay := f.currentDelay()
	if delay > 0 {
		if err := waitWithContext(ctx, delay); err != nil {
			rec.Err = err
			f.recordCall(rec)
			return RecognizeResult{}, err
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		rec.Err = err
		f.calls = append(f.calls, rec)
		return RecognizeResult{}, err
	}
	if err := f.injectedErrors["RecognizeText"]; err != nil {
		rec.Err = err
		f.calls = append(f.calls, rec)
		return RecognizeResult{}, err
	}
	if len(imageData) == 0 {
		rec.Err = ErrInvalidImage
		f.calls = append(f.calls, rec)
		return RecognizeResult{}, ErrInvalidImage
	}

	out := cloneRecognizeResult(f.recognizeResult)
	if out.Engine == "" {
		out.Engine = EngineAppleVision
	}
	if out.DurationMs == 0 && delay > 0 {
		out.DurationMs = delay.Milliseconds()
	}

	f.calls = append(f.calls, rec)
	return out, nil
}

/**
 * DetectBarcodes 执行模拟离线二维码与条码检测，支持延迟等待、上下文取消、错误注入与空图像校验。
 * @param ctx 调用上下文，用于取消与超时控制。
 * @param imageData 待检测图像字节流，为空时返回 ErrInvalidImage。
 * @returns 深拷贝后的预设码体列表或错误。
 */
func (f *FakeRecognizer) DetectBarcodes(ctx context.Context, imageData []byte) ([]BarcodeItem, error) {
	rec := CallRecord{
		Method:   "DetectBarcodes",
		ImageLen: len(imageData),
	}

	if err := ctx.Err(); err != nil {
		rec.Err = err
		f.recordCall(rec)
		return nil, err
	}

	delay := f.currentDelay()
	if delay > 0 {
		if err := waitWithContext(ctx, delay); err != nil {
			rec.Err = err
			f.recordCall(rec)
			return nil, err
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		rec.Err = err
		f.calls = append(f.calls, rec)
		return nil, err
	}
	if err := f.injectedErrors["DetectBarcodes"]; err != nil {
		rec.Err = err
		f.calls = append(f.calls, rec)
		return nil, err
	}
	if len(imageData) == 0 {
		rec.Err = ErrInvalidImage
		f.calls = append(f.calls, rec)
		return nil, ErrInvalidImage
	}

	out := slices.Clone(f.barcodes)
	f.calls = append(f.calls, rec)
	return out, nil
}

/**
 * Calls 返回按时间顺序记录的全部方法调用历史副本。
 * @returns CallRecord 切片副本。
 */
func (f *FakeRecognizer) Calls() []CallRecord {
	f.mu.RLock()
	defer f.mu.RUnlock()

	out := make([]CallRecord, len(f.calls))
	for i, c := range f.calls {
		c.Languages = slices.Clone(c.Languages)
		out[i] = c
	}
	return out
}

/**
 * CallCount 返回指定方法名的历史调用总次数（含失败与取消调用）。
 * @param method Recognizer 接口方法名。
 * @returns 调用次数。
 */
func (f *FakeRecognizer) CallCount(method string) int {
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
 * ResetCalls 清空调用历史记录，保留当前预设识别结果、延迟与错误注入配置。
 */
func (f *FakeRecognizer) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func (f *FakeRecognizer) currentDelay() time.Duration {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.delay
}

func (f *FakeRecognizer) recordCall(rec CallRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, rec)
}

/**
 * waitWithContext 在指定延迟内阻塞等待，并在上下文提前取消时立即释放计时器返回错误。
 * @param ctx 调用上下文。
 * @param d 等待时长。
 * @returns 正常等待结束返回 nil，上下文取消返回 ctx.Err()。
 */
func waitWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

/**
 * cloneRecognizeResult 深拷贝识别结果，防止调用方修改返回的 Blocks 切片影响内部状态。
 * @param src 原始识别结果。
 * @returns 深拷贝后的识别结果。
 */
func cloneRecognizeResult(src RecognizeResult) RecognizeResult {
	dst := src
	dst.Blocks = slices.Clone(src.Blocks)
	return dst
}

/**
 * joinTextBlocks 将非空文本块按顺序以换行符拼接为默认全文文本。
 * @param blocks 文本块切片。
 * @returns 拼接后的字符串。
 */
func joinTextBlocks(blocks []TextBlock) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if trimmed := strings.TrimSpace(b.Text); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, "\n")
}
