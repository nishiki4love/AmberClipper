package capture

import (
	"context"
	"fmt"
	"image"
	"math"
	"strings"
	"unicode"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
)

const (
	/** AnnotationTagAutoRedact 标记由画布「本地一键敏感打码」自动生成的矢量马赛克/模糊对象。 */
	AnnotationTagAutoRedact = "auto_redact"
	/** autoRedactExpandPt 为自动生成的敏感打码区域向四周外扩的安全防漏边距（pt）。 */
	autoRedactExpandPt = 3.0
)

/**
 * AutoRedactResult 封装一次本地一键敏感打码的扫描统计、命中敏感项与生成的矢量标注列表。
 */
type AutoRedactResult struct {
	/** Annotations 为本次生成并写入画布的独立 ToolMosaic 矢量标注列表。 */
	Annotations []Annotation
	/** Matches 为离线 OCR 文本块中命中的全部敏感凭证及联系方式详情。 */
	Matches []privacy.SecretMatch
	/** BlocksScanned 为本次离线 OCR 扫描到的文本块总数。 */
	BlocksScanned int
}

/**
 * AutoRedactSession 对当前截图会话的选区底图执行本地一键敏感打码：
 * 1. 提取当前选区未叠加标注的原始底图（避免已有画笔遮挡文字识别）；
 * 2. 调用离线 domain.OCRService 识别全部文本块与定位框；
 * 3. 复用 privacy.DetectRedactionTargets 定位 6 类高危凭证、手机号与邮箱；
 * 4. 按字符视觉宽度权重精确映射命中子串的局部坐标并四周外扩 3pt；
 * 5. 通过 AnnotationCanvas.AddAnnotationsBatch 单批次压入撤销栈，生成可单独选中/编辑/删除的独立矢量打码对象。
 * @param ctx 控制取消与超时的上下文。
 * @param ocrSvc 本地离线 OCR 领域服务。
 * @param session 当前活跃的截图会话。
 * @param opts 敏感打码检测开关（控制是否纳入手机号与邮箱）。
 * @param mode 目标脱敏样式（MosaicPixelate 或 MosaicGaussianBlur）。
 * @returns 敏感打码结果统计与新增矢量对象列表。
 */
func AutoRedactSession(
	ctx context.Context,
	ocrSvc domain.OCRService,
	session *Session,
	opts privacy.RedactionOptions,
	mode MosaicMode,
) (AutoRedactResult, error) {
	if session == nil {
		return AutoRedactResult{}, fmt.Errorf("%w: session is nil", domain.ErrInvalidArgument)
	}
	baseImg, scale, err := session.SelectionBaseImage()
	if err != nil {
		return AutoRedactResult{}, err
	}

	res, err := DetectSensitiveAnnotations(ctx, ocrSvc, baseImg, scale, opts, mode)
	if err != nil {
		return AutoRedactResult{}, err
	}
	if len(res.Annotations) > 0 {
		res.Annotations = session.Canvas().AddAnnotationsBatch(res.Annotations)
	}
	return res, nil
}

/**
 * DetectSensitiveAnnotations 对单张选区图像执行离线 OCR 与敏感规则扫描，返回建议生成的独立 ToolMosaic 矢量标注。
 * 该函数不直接修改画布，便于单独测试坐标映射精度或作为预览使用。
 * @param ctx 控制取消与超时的上下文。
 * @param ocrSvc 本地离线 OCR 领域服务。
 * @param img 选区原始图像。
 * @param scale 显示器逻辑点到物理像素的缩放倍率（<= 0 时按 1.0 处理）。
 * @param opts 敏感打码检测开关。
 * @param mode 脱敏样式（默认 MosaicPixelate）。
 * @returns 检测统计、命中列表及候选矢量标注。
 */
func DetectSensitiveAnnotations(
	ctx context.Context,
	ocrSvc domain.OCRService,
	img *image.NRGBA,
	scale float64,
	opts privacy.RedactionOptions,
	mode MosaicMode,
) (AutoRedactResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AutoRedactResult{}, err
	}
	if ocrSvc == nil {
		return AutoRedactResult{}, fmt.Errorf("%w: ocr service is nil", domain.ErrInvalidArgument)
	}
	if img == nil || img.Bounds().Empty() {
		return AutoRedactResult{}, fmt.Errorf("%w: redact target image is empty", domain.ErrInvalidArgument)
	}
	if !isFiniteFloat(scale) || scale <= 0 {
		scale = 1.0
	}
	if mode != MosaicGaussianBlur {
		mode = MosaicPixelate
	}

	pngBytes, err := EncodeImage(img, domain.ImageFormatPNG)
	if err != nil {
		return AutoRedactResult{}, err
	}

	ocrRes, err := ocrSvc.RecognizeImage(ctx, pngBytes, nil)
	if err != nil {
		return AutoRedactResult{}, err
	}

	pxW := float64(img.Bounds().Dx())
	pxH := float64(img.Bounds().Dy())
	logicalW := pxW / scale
	logicalH := pxH / scale
	canvasBounds := domain.Rect{X: 0, Y: 0, Width: logicalW, Height: logicalH}

	result := AutoRedactResult{
		BlocksScanned: len(ocrRes.Blocks),
	}

	for _, block := range ocrRes.Blocks {
		if strings.TrimSpace(block.Text) == "" {
			continue
		}
		matches := privacy.DetectRedactionTargets(block.Text, opts)
		if len(matches) == 0 {
			continue
		}

		blockRect := ocrBlockToLogicalRect(block.Bounds, pxW, pxH, scale)
		if blockRect.Width <= 0 || blockRect.Height <= 0 {
			continue
		}

		for _, m := range matches {
			subRect := mapSecretSpanToRect(block.Text, blockRect, m.Start, m.End)
			expanded := domain.Rect{
				X:      subRect.X - autoRedactExpandPt,
				Y:      subRect.Y - autoRedactExpandPt,
				Width:  subRect.Width + autoRedactExpandPt*2,
				Height: subRect.Height + autoRedactExpandPt*2,
			}
			clamped := ClampRectToBounds(expanded, canvasBounds)
			if clamped.Width <= 0 || clamped.Height <= 0 {
				continue
			}

			result.Matches = append(result.Matches, m)
			result.Annotations = append(result.Annotations, Annotation{
				Type:           ToolMosaic,
				Bounds:         clamped,
				MosaicMode:     mode,
				MosaicStrength: DefaultMosaicStrength,
				Tag:            AnnotationTagAutoRedact,
			})
		}
	}

	return result, nil
}

/**
 * ocrBlockToLogicalRect 将 OCRTextBlock 的归一化 [0, 1] 边界框或像素边界框统一换算为选区局部逻辑坐标矩形。
 */
func ocrBlockToLogicalRect(bounds domain.Rect, pxW, pxH, scale float64) domain.Rect {
	b := NormalizeRect(bounds)
	if b.Width <= 0 || b.Height <= 0 {
		return domain.Rect{}
	}
	// internal/ocr 优先输出左上角原点归一化坐标 [0, 1]，若超过 1.0 则视为像素坐标系回退。
	isNormalized := b.X >= 0 && b.Y >= 0 && b.X <= 1.0+coordEpsilon && b.Y <= 1.0+coordEpsilon &&
		b.Width <= 1.0+coordEpsilon && b.Height <= 1.0+coordEpsilon &&
		b.X+b.Width <= 1.0+coordEpsilon && b.Y+b.Height <= 1.0+coordEpsilon
	if isNormalized {
		logicalW := pxW / scale
		logicalH := pxH / scale
		return domain.Rect{
			X:      b.X * logicalW,
			Y:      b.Y * logicalH,
			Width:  b.Width * logicalW,
			Height: b.Height * logicalH,
		}
	}
	return domain.Rect{
		X:      b.X / scale,
		Y:      b.Y / scale,
		Width:  b.Width / scale,
		Height: b.Height / scale,
	}
}

/**
 * mapSecretSpanToRect 按字符视觉宽度权重将字节区间 [startByte, endByte) 映射为文本块内的精确水平子矩形。
 * CJK 与全角字符按 1.8 权重计算，窄 ASCII 字符按 0.6 权重计算，常规字符按 1.0 权重计算。
 */
func mapSecretSpanToRect(text string, blockRect domain.Rect, startByte, endByte int) domain.Rect {
	if startByte < 0 {
		startByte = 0
	}
	if endByte > len(text) {
		endByte = len(text)
	}
	if startByte >= endByte || len(text) == 0 {
		return blockRect
	}

	var totalW, prefixW, matchW float64
	for idx, r := range text {
		w := visualRuneWeight(r)
		totalW += w
		if idx < startByte {
			prefixW += w
		} else if idx < endByte {
			matchW += w
		}
	}
	if totalW <= 1e-6 || matchW <= 1e-6 {
		return blockRect
	}

	startRatio := clampFloat(prefixW/totalW, 0, 1)
	widthRatio := clampFloat(matchW/totalW, 0, 1-startRatio)
	subW := math.Max(4.0, blockRect.Width*widthRatio)
	subX := blockRect.X + blockRect.Width*startRatio
	if subX+subW > blockRect.X+blockRect.Width {
		subW = math.Max(1.0, (blockRect.X+blockRect.Width)-subX)
	}

	return domain.Rect{
		X:      subX,
		Y:      blockRect.Y,
		Width:  subW,
		Height: blockRect.Height,
	}
}

/**
 * visualRuneWeight 估算单个 Unicode 字符在等比无衬线字体下的相对视觉排版宽度权重。
 */
func visualRuneWeight(r rune) float64 {
	if unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF01 && r <= 0xFF60) {
		return 1.8
	}
	switch r {
	case 'i', 'l', 'I', 'j', 't', 'f', 'r', '1', '.', ',', ':', ';', '!', '|', '\'', ' ':
		return 0.6
	default:
		return 1.0
	}
}
