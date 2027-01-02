package ocr

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

var (
	/** ErrNilRecognizer 表示服务未配置有效的 macvision.Recognizer 离线识别引擎。 */
	ErrNilRecognizer = errors.New("ocr: nil recognizer")
	/** ErrEmptyImage 表示输入的图像字节流为空或剪贴板记录缺少可读取的图片来源。 */
	ErrEmptyImage = errors.New("ocr: empty image bytes")
)

/**
 * DefaultLanguages 返回系统原生离线 OCR 的默认优先识别语言列表（简繁中文与英文）。
 * 每次调用均返回新切片副本，防止调用方修改共享默认值。
 * @returns 默认 BCP 47 语言标签切片。
 */
func DefaultLanguages() []string {
	return []string{"zh-Hans", "zh-Hant", "en-US"}
}

/**
 * Options 配置离线 OCR 与二维码解析领域服务的外部依赖。
 */
type Options struct {
	/** Recognizer 为底层离线识别引擎（允许为空，构造时校验并规范化，调用识别接口时返回结构化错误）。 */
	Recognizer macvision.Recognizer
	/** Repo 为可选的统一本地资料库仓储，配置后 AnalyzeClipItem 将自动回写 OCR 文本至 FTS5 索引。 */
	Repo domain.ClipRepository
	/** QRURLOpener 为可选的二维码链接打开回调；仅当 AnalyzeOptions.AutoOpenURL 显式开启时对合法 http/https 链接触发。 */
	QRURLOpener func(rawURL string) error
	/** DefaultLanguages 可选的默认 OCR 语言覆盖列表；留空时默认使用 ["zh-Hans", "zh-Hant", "en-US"]。 */
	DefaultLanguages []string
}

/**
 * AnalyzeOptions 控制单次综合图像识别（离线 OCR + 二维码解析）与剪贴板联动回写行为。
 */
type AnalyzeOptions struct {
	/** Languages 指定本次 OCR 优先识别语言；为空时使用服务默认语言列表。 */
	Languages []string
	/** AutoOpenURL 是否自动打开识别出的合法 http/https 二维码链接；默认关闭（false）。 */
	AutoOpenURL bool
	/** ImageBytes 在 AnalyzeClipItem 中直接传入内存图像字节流；非空时优先于读取 item.MediaOriginalPath。 */
	ImageBytes []byte
	/** SkipOCR 为 true 时跳过文字识别，仅执行二维码解析。 */
	SkipOCR bool
	/** SkipQR 为 true 时跳过二维码解析，仅执行离线文字识别。 */
	SkipQR bool
}

/**
 * AnalysisResult 封装单次图像综合分析的聚合结果，含排版整理后的 OCR、去重二维码统计及资料库回写状态。
 */
type AnalysisResult struct {
	/** OCR 为离线文字识别结果（含多栏/表格排版整理后的 FullText 与分块定位框）。 */
	OCR domain.OCRResult `json:"ocr"`
	/** QRCodes 为去重且经过安全协议判定的二维码解析结果列表。 */
	QRCodes []domain.QRCodeItem `json:"qr_codes,omitempty"`
	/** URLCount 为识别出的可安全打开的 http/https 链接二维码数量。 */
	URLCount int `json:"url_count"`
	/** TextQRCount 为识别出的纯文本二维码数量（含非 http/https 协议降级项）。 */
	TextQRCount int `json:"text_qr_count"`
	/** UpdatedClipID 为本次自动回写 OCR 文本至 SQLite 与 FTS5 的 ClipItem 主键 ID；未回写时为 0。 */
	UpdatedClipID int64 `json:"updated_clip_id,omitempty"`
	/** AutoOpenedURLs 记录在显式开启 AutoOpenURL 后已触发打开回调的合法链接列表。 */
	AutoOpenedURLs []string `json:"auto_opened_urls,omitempty"`
}

/**
 * Service 实现 domain.OCRService 领域契约，负责编排离线文字识别、多栏表格排版整理、
 * 多二维码安全解析以及截图记录的 SQLite/FTS5 以文搜图回写。
 * 实例构造完成后内部依赖只读，支持多 goroutine 并发安全调用。
 */
type Service struct {
	recognizer       macvision.Recognizer
	repo             domain.ClipRepository
	qrURLOpener      func(rawURL string) error
	defaultLanguages []string
}

/** 编译期断言 Service 完整实现 domain.OCRService 接口。 */
var _ domain.OCRService = (*Service)(nil)

/**
 * NewService 创建离线 OCR 与二维码解析领域服务实例。
 * 构造阶段会校验并规范化可选依赖（包含带类型 nil 接口处理）与默认语言列表，
 * 若未注入 Recognizer 不会引发 panic，将在执行识别操作时返回 ErrNilRecognizer。
 * @param opts 服务依赖与默认参数选项。
 * @returns 初始化完成的 Service 指针。
 */
func NewService(opts Options) *Service {
	recognizer := opts.Recognizer
	if isNilInterface(recognizer) {
		recognizer = nil
	}
	repo := opts.Repo
	if isNilInterface(repo) {
		repo = nil
	}

	langs := sanitizeLanguages(opts.DefaultLanguages)
	if len(langs) == 0 {
		langs = DefaultLanguages()
	}

	return &Service{
		recognizer:       recognizer,
		repo:             repo,
		qrURLOpener:      opts.QRURLOpener,
		defaultLanguages: langs,
	}
}

/**
 * Ready 判断当前服务是否已绑定有效的底层离线识别引擎。
 * @returns 已绑定有效 Recognizer 时返回 true。
 */
func (s *Service) Ready() bool {
	return s != nil && s.recognizer != nil
}

/**
 * RecognizeImage 对输入的图像字节流执行纯本地离线文字识别，
 * 将原生文本块转换为领域模型并调用多栏/表格排版整理算法重新生成结构化 FullText。
 *
 * 边界框转换策略：
 * 优先保留 macvision 输出的左上角原点归一化边界框（Bounds，分量范围 [0, 1]），
 * 以兼容不同缩放倍率下的贴图划词取字与敏感打码定位；当上游仅填充 PixelBounds 时平滑回退为像素坐标。
 * @param ctx 调用上下文，用于取消与超时控制。
 * @param imageBytes 待识别图像的原始字节流，不可为空。
 * @param languages 期望优先识别的 BCP 47 语言列表；为空时默认使用 ["zh-Hans", "zh-Hant", "en-US"]。
 * @returns 结构化离线 OCR 识别结果或错误。
 */
func (s *Service) RecognizeImage(ctx context.Context, imageBytes []byte, languages []string) (domain.OCRResult, error) {
	ctx = ensureContext(ctx)
	if err := ctx.Err(); err != nil {
		return domain.OCRResult{}, err
	}
	if err := s.validateReady(); err != nil {
		return domain.OCRResult{}, err
	}
	if len(imageBytes) == 0 {
		return domain.OCRResult{}, fmt.Errorf("%w: %w", ErrEmptyImage, macvision.ErrInvalidImage)
	}

	effectiveLangs := sanitizeLanguages(languages)
	if len(effectiveLangs) == 0 {
		effectiveLangs = slices.Clone(s.defaultLanguages)
	}

	startedAt := time.Now()
	raw, err := s.recognizer.RecognizeText(ctx, imageBytes, effectiveLangs)
	if err != nil {
		return domain.OCRResult{}, fmt.Errorf("ocr: recognize text: %w", err)
	}

	blocks := make([]domain.OCRTextBlock, 0, len(raw.Blocks))
	for _, b := range raw.Blocks {
		trimmed := strings.TrimSpace(b.Text)
		if trimmed == "" {
			continue
		}
		blocks = append(blocks, domain.OCRTextBlock{
			Text:       trimmed,
			Bounds:     convertVisionBounds(b.Bounds, b.PixelBounds),
			Confidence: clampUnit(b.Confidence),
		})
	}

	fullText := FormatBlocksLayout(raw.Blocks)
	if fullText == "" {
		fullText = strings.TrimSpace(raw.FullText)
	}

	engine := strings.TrimSpace(raw.Engine)
	if engine == "" {
		engine = EngineAppleVision
	}

	var duration time.Duration
	if raw.DurationMs > 0 {
		duration = time.Duration(raw.DurationMs) * time.Millisecond
	} else {
		duration = time.Since(startedAt)
	}

	return domain.OCRResult{
		FullText: fullText,
		Blocks:   blocks,
		Engine:   engine,
		Duration: duration,
	}, nil
}

/**
 * DetectQRCodes 从输入图像字节流中离线检测并解析单个或多个二维码。
 * 该方法会自动过滤空白 payload 与完全重复项，并使用严格 URL 协议校验区分可打开链接与纯文本，
 * 防止 javascript:、file:、data: 等非 http/https 协议被误判为自动跳转链接。
 * @param ctx 调用上下文，用于取消与超时控制。
 * @param imageBytes 待检测图像的原始字节流，不可为空。
 * @returns 去重且完成安全链接判定的二维码切片，或结构化错误。
 */
func (s *Service) DetectQRCodes(ctx context.Context, imageBytes []byte) ([]domain.QRCodeItem, error) {
	ctx = ensureContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.validateReady(); err != nil {
		return nil, err
	}
	if len(imageBytes) == 0 {
		return nil, fmt.Errorf("%w: %w", ErrEmptyImage, macvision.ErrInvalidImage)
	}

	barcodes, err := s.recognizer.DetectBarcodes(ctx, imageBytes)
	if err != nil {
		return nil, fmt.Errorf("ocr: detect barcodes: %w", err)
	}

	items := make([]domain.QRCodeItem, 0, len(barcodes))
	seen := make(map[string]struct{}, len(barcodes))
	for _, bc := range barcodes {
		payload := strings.TrimSpace(bc.Payload)
		if payload == "" {
			continue
		}
		if _, duplicated := seen[payload]; duplicated {
			continue
		}
		seen[payload] = struct{}{}

		items = append(items, domain.QRCodeItem{
			Payload: payload,
			IsURL:   IsSafeHTTPURL(payload),
			Bounds:  convertVisionBounds(bc.Bounds, bc.PixelBounds),
		})
	}
	return items, nil
}

/**
 * AnalyzeImage 并发执行离线文字识别与二维码解析，汇总链接/纯文本二维码计数并按需触发安全自动打开。
 * 当其中一项返回空结果（例如纯二维码图无文字、或纯文本截图无二维码）时不会中断另一项执行；
 * 仅当 opts.AutoOpenURL 为 true 且服务注入了 QRURLOpener 时，才会对 IsURL 为 true 的合法 http/https 链接触发打开。
 * @param ctx 调用上下文，用于取消与超时控制。
 * @param imageBytes 待分析图像的原始字节流，不可为空。
 * @param opts 单次分析与自动打开控制选项。
 * @returns 聚合分析结果及可能发生的识别或打开错误。
 */
func (s *Service) AnalyzeImage(ctx context.Context, imageBytes []byte, opts AnalyzeOptions) (AnalysisResult, error) {
	ctx = ensureContext(ctx)
	if err := ctx.Err(); err != nil {
		return AnalysisResult{}, err
	}
	if err := s.validateReady(); err != nil {
		return AnalysisResult{}, err
	}
	if len(imageBytes) == 0 {
		return AnalysisResult{}, fmt.Errorf("%w: %w", ErrEmptyImage, macvision.ErrInvalidImage)
	}

	var (
		ocrRes domain.OCRResult
		ocrErr error
		qrList []domain.QRCodeItem
		qrErr  error
		wg     sync.WaitGroup
	)

	if !opts.SkipOCR {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ocrRes, ocrErr = s.RecognizeImage(ctx, imageBytes, opts.Languages)
		}()
	}

	if !opts.SkipQR {
		wg.Add(1)
		go func() {
			defer wg.Done()
			qrList, qrErr = s.DetectQRCodes(ctx, imageBytes)
		}()
	}

	wg.Wait()

	res := AnalysisResult{
		OCR:     ocrRes,
		QRCodes: qrList,
	}
	for _, qr := range res.QRCodes {
		if qr.IsURL {
			res.URLCount++
		} else {
			res.TextQRCount++
		}
	}

	var errs []error
	if ocrErr != nil {
		errs = append(errs, ocrErr)
	}
	if qrErr != nil {
		errs = append(errs, qrErr)
	}

	if ctx.Err() == nil && qrErr == nil && opts.AutoOpenURL && s.qrURLOpener != nil {
		for _, qr := range res.QRCodes {
			if !qr.IsURL || !IsSafeHTTPURL(qr.Payload) {
				continue
			}
			if openErr := s.qrURLOpener(qr.Payload); openErr != nil {
				errs = append(errs, fmt.Errorf("ocr: auto open qr url %q: %w", qr.Payload, openErr))
				continue
			}
			res.AutoOpenedURLs = append(res.AutoOpenedURLs, qr.Payload)
		}
	}

	if len(errs) > 0 {
		return res, errors.Join(errs...)
	}
	return res, nil
}

/**
 * AnalyzeClipItem 对统一本地资料库中的图片/截图条目执行离线 OCR 与二维码解析，
 * 并在识别到非空文本且已注入 ClipRepository 且 item.ID 大于 0 时自动调用 UpdateOCRText 回写 SQLite 与 FTS5 索引。
 * 图片字节优先取自 opts.ImageBytes；若未传入，则从 item.MediaOriginalPath 对应的本地原图文件读取。
 * @param ctx 调用上下文，用于取消与超时控制。
 * @param item 待分析的剪贴板或截图条目。
 * @param opts 分析选项（可附带内存图像字节覆盖与自动跳转开关）。
 * @returns 聚合分析结果（含回写成功的 UpdatedClipID）及可能的读写或识别错误。
 */
func (s *Service) AnalyzeClipItem(ctx context.Context, item domain.ClipItem, opts AnalyzeOptions) (AnalysisResult, error) {
	ctx = ensureContext(ctx)
	if err := ctx.Err(); err != nil {
		return AnalysisResult{}, err
	}
	if err := s.validateReady(); err != nil {
		return AnalysisResult{}, err
	}

	imageBytes := opts.ImageBytes
	if len(imageBytes) == 0 {
		mediaPath := strings.TrimSpace(item.MediaOriginalPath)
		if mediaPath == "" {
			return AnalysisResult{}, fmt.Errorf("%w: %w: missing image bytes and media_original_path", ErrEmptyImage, domain.ErrInvalidArgument)
		}
		data, err := os.ReadFile(mediaPath)
		if err != nil {
			return AnalysisResult{}, fmt.Errorf("ocr: read clip media %q: %w", mediaPath, err)
		}
		if len(data) == 0 {
			return AnalysisResult{}, fmt.Errorf("%w: %w: media file %q is empty", ErrEmptyImage, macvision.ErrInvalidImage, mediaPath)
		}
		imageBytes = data
	}

	res, err := s.AnalyzeImage(ctx, imageBytes, opts)
	if err != nil {
		return res, err
	}

	if strings.TrimSpace(res.OCR.FullText) != "" && s.repo != nil && item.ID > 0 {
		written, updateErr := s.writeBack(ctx, item, res.OCR.FullText)
		if updateErr != nil {
			return res, fmt.Errorf("ocr: update clip %d ocr text: %w", item.ID, updateErr)
		}
		if written {
			res.UpdatedClipID = item.ID
		}
	}

	return res, nil
}

/**
 * hashedOCRWriter 为可选的仓储能力：只在条目内容未变时回写识别文本。
 */
type hashedOCRWriter interface {
	UpdateOCRTextIfHash(ctx context.Context, id int64, contentHash, ocrText string) error
}

/**
 * writeBack 回写识别文本。识别耗时较长，期间图片可能已被打码覆盖，此时旧结果不得写回，
 * 否则被遮住的文字会重新可见、可搜。这不算识别失败，结果仍然交给界面展示。
 * @returns 是否已经写入资料库。
 */
func (s *Service) writeBack(ctx context.Context, item domain.ClipItem, text string) (bool, error) {
	writer, ok := s.repo.(hashedOCRWriter)
	if !ok || strings.TrimSpace(item.ContentHash) == "" {
		err := s.repo.UpdateOCRText(ctx, item.ID, text)
		return err == nil, err
	}
	err := writer.UpdateOCRTextIfHash(ctx, item.ID, item.ContentHash, text)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

/**
 * IsSafeHTTPURL 使用 net/url.ParseRequestURI 严格校验字符串是否为可安全自动打开的 http 或 https 链接。
 * 仅当协议为 http 或 https、且 Host 与 Hostname 均非空时返回 true，
 * 拦截 javascript:、file:、data:、mailto: 等危险或非网页协议。
 * @param raw 待判定的原始字符串。
 * @returns 为合法可打开 http/https 链接时返回 true，否则返回 false。
 */
func IsSafeHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	parsed, err := url.ParseRequestURI(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	return parsed.Host != "" && parsed.Hostname() != ""
}

/**
 * validateReady 校验服务实例及底层 Recognizer 均已正确初始化。
 * @returns 未就绪时返回包装 ErrNilRecognizer 与 domain.ErrInvalidArgument 的错误。
 */
func (s *Service) validateReady() error {
	if s == nil || s.recognizer == nil {
		return fmt.Errorf("%w: %w", ErrNilRecognizer, domain.ErrInvalidArgument)
	}
	return nil
}

/**
 * convertVisionBounds 将 macvision 的归一化/像素定位框转换为领域模型 domain.Rect。
 * 优先保留归一化边界框（各分量钳位到 [0, 1] 防止浮点误差越界）；若归一化框全零则回退使用像素边界框。
 * @param norm 左上角原点归一化包围盒。
 * @param px 左上角原点像素包围盒。
 * @returns 转换后的 domain.Rect。
 */
func convertVisionBounds(norm macvision.NormalizedRect, px macvision.PixelRect) domain.Rect {
	if norm.Width > 0 || norm.Height > 0 || norm.X != 0 || norm.Y != 0 {
		x := clampUnit(norm.X)
		y := clampUnit(norm.Y)
		w := clampUnit(norm.Width)
		h := clampUnit(norm.Height)
		if x+w > 1 {
			w = 1 - x
		}
		if y+h > 1 {
			h = 1 - y
		}
		return domain.Rect{
			X:      x,
			Y:      y,
			Width:  w,
			Height: h,
		}
	}
	return domain.Rect{
		X:      px.X,
		Y:      px.Y,
		Width:  px.Width,
		Height: px.Height,
	}
}

/**
 * clampUnit 将浮点值钳位到闭区间 [0, 1]。
 * @param v 原始浮点数值。
 * @returns 钳位到 [0, 1] 后的数值。
 */
func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

/**
 * sanitizeLanguages 清洗并去重语言标签列表，保留首次出现顺序。
 * @param langs 原始语言标签切片。
 * @returns 清洗后的非空语言标签切片。
 */
func sanitizeLanguages(langs []string) []string {
	if len(langs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(langs))
	out := make([]string, 0, len(langs))
	for _, raw := range langs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

/**
 * ensureContext 将 nil 上下文归一化为 context.Background()，避免下游空指针异常。
 * @param ctx 传入上下文。
 * @returns 非空上下文对象。
 */
func ensureContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

/**
 * isNilInterface 判断接口值本身为 nil 或持有带类型的空指针/映射/切片/函数。
 * @param v 待检测的接口值。
 * @returns 接口无有效底层实例时返回 true。
 */
func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}
