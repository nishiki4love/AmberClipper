package capture

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strconv"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
)

const (
	/** DefaultJPEGQuality 为导出 .jpg 截图时采用的高质量压缩系数。 */
	DefaultJPEGQuality = 92
)

/**
 * TextRasterizer 为多行文字光栅化注入点。
 * 生产环境可注入 maccapture.Capturer.RenderTextRGBA 以支持高清中英文与 Emoji；
 * 为 nil 或调用失败时，合成渲染器自动平滑回退至内置纯 Go 点阵字体渲染器。
 */
type TextRasterizer func(text string, fontSize, maxWidth float64, colorHex string) (*image.NRGBA, error)

/**
 * NewCapturerTextRasterizer 将 maccapture.Capturer.RenderTextRGBA 适配为 TextRasterizer 函数。
 * @param capturer 原生或模拟屏幕捕获器接口。
 * @returns 可直接传给 CompositeImage 的 TextRasterizer；capturer 为 nil 时返回 nil。
 */
func NewCapturerTextRasterizer(capturer maccapture.Capturer) TextRasterizer {
	if capturer == nil {
		return nil
	}
	return func(text string, fontSize, maxWidth float64, colorHex string) (*image.NRGBA, error) {
		res, err := capturer.RenderTextRGBA(text, fontSize, maxWidth, colorHex)
		if err != nil {
			return nil, err
		}
		if res.Width <= 0 || res.Height <= 0 || len(res.ImageRGBA) < res.Width*res.Height*4 {
			return nil, fmt.Errorf("%w: invalid rendered text buffer", domain.ErrInvalidArgument)
		}
		img := &image.NRGBA{
			Pix:    append([]byte(nil), res.ImageRGBA[:res.Width*res.Height*4]...),
			Stride: res.Width * 4,
			Rect:   image.Rect(0, 0, res.Width, res.Height),
		}
		return img, nil
	}
}

/**
 * CompositeImage 执行高保真离线图像合成：
 * 1. 从冻结帧 base 精确裁切物理像素区域 cropPx（绝不原地修改 base）；
 * 2. 按绘制顺序依次渲染马赛克（区块均色真脱敏）、可分离二维高斯模糊、抗锯齿高亮、
 *    圆角矩形、椭圆/正圆、箭头、平滑画笔、序号圆形徽章以及多行文字（含可选背景框）。
 * @param base 原始显示器冻结帧 NRGBA 图像。
 * @param cropPx 物理像素裁切区域（为空矩形时默认裁切整幅 base）。
 * @param annotations 位于选区局部逻辑坐标系下的矢量标注列表。
 * @param scale 显示器缩放因子（逻辑点到物理像素倍率，<= 0 时默认按 1.0 处理）。
 * @param rasterizer 可选外部文本光栅化器，传 nil 或失败时回退内置纯 Go 点阵字体。
 * @returns 合成后的新 *image.NRGBA 图像及可能的错误。
 */
func CompositeImage(base *image.NRGBA, cropPx image.Rectangle, annotations []Annotation, scale float64, rasterizer TextRasterizer) (*image.NRGBA, error) {
	if base == nil {
		return nil, fmt.Errorf("%w: base image is nil", domain.ErrInvalidArgument)
	}
	if !isFiniteFloat(scale) || scale <= 0 {
		scale = 1.0
	}

	crop := cropPx.Canon()
	if crop.Empty() {
		crop = base.Bounds()
	} else {
		crop = crop.Intersect(base.Bounds())
	}
	if crop.Empty() {
		return nil, fmt.Errorf("%w: crop rectangle is empty or out of bounds", domain.ErrInvalidArgument)
	}

	dst := cropNRGBA(base, crop)
	for _, ann := range annotations {
		renderAnnotation(dst, ann, scale, rasterizer)
	}
	return dst, nil
}

/**
 * EncodeImage 将图像按指定格式编码为无损 PNG 或高质量 JPEG（默认 quality=92）字节流。
 * @param img 待编码图像对象。
 * @param format 目标格式（domain.ImageFormatPNG 或 domain.ImageFormatJPG；为空时默认 PNG）。
 * @returns 编码后的图像字节流与可能的错误。
 */
func EncodeImage(img image.Image, format domain.ImageFormat) ([]byte, error) {
	if img == nil {
		return nil, fmt.Errorf("%w: image is nil", domain.ErrInvalidArgument)
	}
	if format == "" {
		format = domain.ImageFormatPNG
	}
	var buf bytes.Buffer
	switch format {
	case domain.ImageFormatPNG:
		if err := png.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("capture: encode png: %w", err)
		}
		return buf.Bytes(), nil
	case domain.ImageFormatJPG:
		opaque := flattenOverWhite(img)
		if err := jpeg.Encode(&buf, opaque, &jpeg.Options{Quality: DefaultJPEGQuality}); err != nil {
			return nil, fmt.Errorf("capture: encode jpg: %w", err)
		}
		return buf.Bytes(), nil
	default:
		return nil, fmt.Errorf("%w: unsupported image format %q", domain.ErrInvalidArgument, format)
	}
}

func cropNRGBA(src *image.NRGBA, crop image.Rectangle) *image.NRGBA {
	w, h := crop.Dx(), crop.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		srcOff := src.PixOffset(crop.Min.X, crop.Min.Y+y)
		dstOff := dst.PixOffset(0, y)
		copy(dst.Pix[dstOff:dstOff+rowBytes], src.Pix[srcOff:srcOff+rowBytes])
	}
	return dst
}

func flattenOverWhite(img image.Image) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// 将预乘 alpha 合成到纯白背景上，避免透明区在 JPG 中呈现黑色。
			invA := 0xffff - a
			fr := uint8((r + invA) >> 8)
			fg := uint8((g + invA) >> 8)
			fb := uint8((bl + invA) >> 8)
			off := out.PixOffset(x, y)
			out.Pix[off] = fr
			out.Pix[off+1] = fg
			out.Pix[off+2] = fb
			out.Pix[off+3] = 0xff
		}
	}
	return out
}

func renderAnnotation(dst *image.NRGBA, ann Annotation, scale float64, rasterizer TextRasterizer) {
	switch ann.Type {
	case ToolMosaic:
		renderMosaic(dst, ann, scale)
	case ToolHighlight:
		renderHighlight(dst, ann, scale)
	case ToolRect:
		renderRectAnnotation(dst, ann, scale)
	case ToolEllipse:
		renderEllipseAnnotation(dst, ann, scale)
	case ToolArrow:
		renderArrowAnnotation(dst, ann, scale)
	case ToolBrush:
		renderBrushAnnotation(dst, ann, scale)
	case ToolStep:
		renderStepAnnotation(dst, ann, scale, rasterizer)
	case ToolText:
		renderTextAnnotation(dst, ann, scale, rasterizer)
	}
}

/**
 * parseAnnotationColor 将标注颜色字符串解析为 NRGBA 并乘以额外不透明度系数。
 */
func parseAnnotationColor(hexStr string, opacity float64) color.NRGBA {
	if opacity <= 0 || opacity > 1 {
		opacity = 1.0
	}
	cv, err := clip.ParseColor(hexStr)
	if err != nil {
		cv = clip.ColorValue{R: 0xD9, G: 0x77, B: 0x06, A: 1.0}
	}
	a := clampFloat(cv.A*opacity, 0, 1)
	return color.NRGBA{
		R: cv.R,
		G: cv.G,
		B: cv.B,
		A: uint8(math.Round(a * 255.0)),
	}
}

/**
 * blendPixelOver 使用标准 Porter-Duff SrcOver 算法在非预乘 NRGBA 缓冲上混合单个抗锯齿像素。
 */
func blendPixelOver(dst *image.NRGBA, x, y int, src color.NRGBA, coverage float64) {
	if coverage <= 0 || src.A == 0 {
		return
	}
	if x < 0 || y < 0 || x >= dst.Bounds().Dx() || y >= dst.Bounds().Dy() {
		return
	}
	sa := (float64(src.A) / 255.0) * clampFloat(coverage, 0, 1)
	if sa <= 0 {
		return
	}

	off := dst.PixOffset(x, y)
	dr := float64(dst.Pix[off]) / 255.0
	dg := float64(dst.Pix[off+1]) / 255.0
	db := float64(dst.Pix[off+2]) / 255.0
	da := float64(dst.Pix[off+3]) / 255.0

	sr := float64(src.R) / 255.0
	sg := float64(src.G) / 255.0
	sb := float64(src.B) / 255.0

	outA := sa + da*(1.0-sa)
	if outA <= 1e-6 {
		dst.Pix[off] = 0
		dst.Pix[off+1] = 0
		dst.Pix[off+2] = 0
		dst.Pix[off+3] = 0
		return
	}
	outR := (sr*sa + dr*da*(1.0-sa)) / outA
	outG := (sg*sa + dg*da*(1.0-sa)) / outA
	outB := (sb*sa + db*da*(1.0-sa)) / outA

	dst.Pix[off] = uint8(math.Round(clampFloat(outR, 0, 1) * 255.0))
	dst.Pix[off+1] = uint8(math.Round(clampFloat(outG, 0, 1) * 255.0))
	dst.Pix[off+2] = uint8(math.Round(clampFloat(outB, 0, 1) * 255.0))
	dst.Pix[off+3] = uint8(math.Round(clampFloat(outA, 0, 1) * 255.0))
}

func renderRectAnnotation(dst *image.NRGBA, ann Annotation, scale float64) {
	b := NormalizeRect(ann.Bounds)
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	col := parseAnnotationColor(ann.Color, ann.Opacity)
	x0 := b.X * scale
	y0 := b.Y * scale
	w := b.Width * scale
	h := b.Height * scale
	stroke := math.Max(1.0, ann.StrokeWidth*scale)
	radius := clampFloat(ann.CornerRadius*scale, 0, math.Min(w, h)/2.0)

	drawRoundedRect(dst, x0, y0, w, h, radius, stroke, ann.Filled, col)
}

func drawRoundedRect(dst *image.NRGBA, x0, y0, w, h, radius, stroke float64, filled bool, col color.NRGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	cx := x0 + w/2.0
	cy := y0 + h/2.0
	halfW := w / 2.0
	halfH := h / 2.0
	r := clampFloat(radius, 0, math.Min(halfW, halfH))
	halfStroke := stroke / 2.0

	pad := halfStroke + 2.0
	if filled {
		pad = 2.0
	}
	minX := clampInt(int(math.Floor(x0-pad)), 0, dst.Bounds().Dx()-1)
	minY := clampInt(int(math.Floor(y0-pad)), 0, dst.Bounds().Dy()-1)
	maxX := clampInt(int(math.Ceil(x0+w+pad)), 0, dst.Bounds().Dx()-1)
	maxY := clampInt(int(math.Ceil(y0+h+pad)), 0, dst.Bounds().Dy()-1)

	for py := minY; py <= maxY; py++ {
		fy := float64(py) + 0.5
		for px := minX; px <= maxX; px++ {
			fx := float64(px) + 0.5
			sd := sdRoundedBox(fx-cx, fy-cy, halfW, halfH, r)
			var cov float64
			if filled {
				cov = clampFloat(0.5-sd, 0, 1)
			} else {
				dStroke := math.Abs(sd) - halfStroke
				cov = clampFloat(0.5-dStroke, 0, 1)
			}
			if cov > 0 {
				blendPixelOver(dst, px, py, col, cov)
			}
		}
	}
}

func sdRoundedBox(dx, dy, bx, by, r float64) float64 {
	qx := math.Abs(dx) - bx + r
	qy := math.Abs(dy) - by + r
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

func renderEllipseAnnotation(dst *image.NRGBA, ann Annotation, scale float64) {
	b := NormalizeRect(ann.Bounds)
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	col := parseAnnotationColor(ann.Color, ann.Opacity)
	rx := (b.Width * scale) / 2.0
	ry := (b.Height * scale) / 2.0
	if rx <= 0 || ry <= 0 {
		return
	}
	cx := b.X*scale + rx
	cy := b.Y*scale + ry
	stroke := math.Max(1.0, ann.StrokeWidth*scale)
	halfStroke := stroke / 2.0

	pad := halfStroke + 2.0
	if ann.Filled {
		pad = 2.0
	}
	minX := clampInt(int(math.Floor(cx-rx-pad)), 0, dst.Bounds().Dx()-1)
	minY := clampInt(int(math.Floor(cy-ry-pad)), 0, dst.Bounds().Dy()-1)
	maxX := clampInt(int(math.Ceil(cx+rx+pad)), 0, dst.Bounds().Dx()-1)
	maxY := clampInt(int(math.Ceil(cy+ry+pad)), 0, dst.Bounds().Dy()-1)

	for py := minY; py <= maxY; py++ {
		fy := float64(py) + 0.5
		for px := minX; px <= maxX; px++ {
			fx := float64(px) + 0.5
			sd := sdEllipse(fx-cx, fy-cy, rx, ry)
			var cov float64
			if ann.Filled {
				cov = clampFloat(0.5-sd, 0, 1)
			} else {
				dStroke := math.Abs(sd) - halfStroke
				cov = clampFloat(0.5-dStroke, 0, 1)
			}
			if cov > 0 {
				blendPixelOver(dst, px, py, col, cov)
			}
		}
	}
}

/**
 * sdEllipse 计算点 (px, py) 到中心在原点、半轴为 (rx, ry) 椭圆的近似欧氏有向距离。
 */
func sdEllipse(px, py, rx, ry float64) float64 {
	if math.Abs(rx-ry) <= 1e-6 {
		return math.Hypot(px, py) - rx
	}
	nx := px / rx
	ny := py / ry
	k0 := math.Hypot(nx, ny)
	if k0 <= 1e-9 {
		return -math.Min(rx, ry)
	}
	k1 := math.Hypot(nx/rx, ny/ry)
	if k1 <= 1e-9 {
		return 0
	}
	return k0 * (k0 - 1.0) / k1
}

func renderArrowAnnotation(dst *image.NRGBA, ann Annotation, scale float64) {
	ax, ay := ann.Start.X*scale, ann.Start.Y*scale
	bx, by := ann.End.X*scale, ann.End.Y*scale
	dx, dy := bx-ax, by-ay
	dist := math.Hypot(dx, dy)
	if dist <= 1e-3 {
		return
	}

	col := parseAnnotationColor(ann.Color, ann.Opacity)
	stroke := math.Max(1.5, ann.StrokeWidth*scale)
	halfStroke := stroke / 2.0

	ux, uy := dx/dist, dy/dist
	nx, ny := -uy, ux

	headLen := math.Max(12.0*scale, stroke*3.8)
	if headLen > dist*0.65 {
		headLen = dist * 0.65
	}
	headHalfW := headLen * 0.45

	shaftEndX := bx - ux*(headLen*0.72)
	shaftEndY := by - uy*(headLen*0.72)

	baseX := bx - ux*headLen
	baseY := by - uy*headLen
	v1x, v1y := bx, by
	v2x, v2y := baseX+nx*headHalfW, baseY+ny*headHalfW
	v3x, v3y := baseX-nx*headHalfW, baseY-ny*headHalfW

	minFX := math.Min(math.Min(ax, bx), math.Min(v2x, v3x)) - halfStroke - 2
	maxFX := math.Max(math.Max(ax, bx), math.Max(v2x, v3x)) + halfStroke + 2
	minFY := math.Min(math.Min(ay, by), math.Min(v2y, v3y)) - halfStroke - 2
	maxFY := math.Max(math.Max(ay, by), math.Max(v2y, v3y)) + halfStroke + 2

	minX := clampInt(int(math.Floor(minFX)), 0, dst.Bounds().Dx()-1)
	minY := clampInt(int(math.Floor(minFY)), 0, dst.Bounds().Dy()-1)
	maxX := clampInt(int(math.Ceil(maxFX)), 0, dst.Bounds().Dx()-1)
	maxY := clampInt(int(math.Ceil(maxFY)), 0, dst.Bounds().Dy()-1)

	for py := minY; py <= maxY; py++ {
		fy := float64(py) + 0.5
		for px := minX; px <= maxX; px++ {
			fx := float64(px) + 0.5
			sdShaft := pointToSegmentDist(fx, fy, ax, ay, shaftEndX, shaftEndY) - halfStroke
			sdHead := sdTriangle(fx, fy, v1x, v1y, v2x, v2y, v3x, v3y)
			sd := math.Min(sdShaft, sdHead)
			cov := clampFloat(0.5-sd, 0, 1)
			if cov > 0 {
				blendPixelOver(dst, px, py, col, cov)
			}
		}
	}
}

func sdTriangle(px, py, ax, ay, bx, by, cx, cy float64) float64 {
	d1 := pointToSegmentDist(px, py, ax, ay, bx, by)
	d2 := pointToSegmentDist(px, py, bx, by, cx, cy)
	d3 := pointToSegmentDist(px, py, cx, cy, ax, ay)
	minD := math.Min(d1, math.Min(d2, d3))

	c1 := (bx-ax)*(py-ay) - (by-ay)*(px-ax)
	c2 := (cx-bx)*(py-by) - (cy-by)*(px-bx)
	c3 := (ax-cx)*(py-cy) - (ay-cy)*(px-cx)
	inside := (c1 >= 0 && c2 >= 0 && c3 >= 0) || (c1 <= 0 && c2 <= 0 && c3 <= 0)
	if inside {
		return -minD
	}
	return minD
}

func renderBrushAnnotation(dst *image.NRGBA, ann Annotation, scale float64) {
	if len(ann.Points) == 0 {
		return
	}
	col := parseAnnotationColor(ann.Color, ann.Opacity)
	radius := math.Max(0.75, (ann.StrokeWidth*scale)/2.0)
	pts := SmoothPoints(ann.Points)
	scaled := make([]Point, len(pts))
	for i, p := range pts {
		scaled[i] = Point{X: p.X * scale, Y: p.Y * scale}
	}
	drawPolylineStroke(dst, scaled, radius, col)
}

func drawPolylineStroke(dst *image.NRGBA, pts []Point, radius float64, col color.NRGBA) {
	if len(pts) == 0 {
		return
	}
	pb := boundsFromPoints(pts)
	pad := radius + 2.0
	minX := clampInt(int(math.Floor(pb.X-pad)), 0, dst.Bounds().Dx()-1)
	minY := clampInt(int(math.Floor(pb.Y-pad)), 0, dst.Bounds().Dy()-1)
	maxX := clampInt(int(math.Ceil(pb.X+pb.Width+pad)), 0, dst.Bounds().Dx()-1)
	maxY := clampInt(int(math.Ceil(pb.Y+pb.Height+pad)), 0, dst.Bounds().Dy()-1)

	for py := minY; py <= maxY; py++ {
		fy := float64(py) + 0.5
		for px := minX; px <= maxX; px++ {
			fx := float64(px) + 0.5
			minDist := math.MaxFloat64
			if len(pts) == 1 {
				minDist = math.Hypot(fx-pts[0].X, fy-pts[0].Y)
			} else {
				for i := 0; i < len(pts)-1; i++ {
					d := pointToSegmentDist(fx, fy, pts[i].X, pts[i].Y, pts[i+1].X, pts[i+1].Y)
					if d < minDist {
						minDist = d
					}
				}
			}
			cov := clampFloat(0.5-(minDist-radius), 0, 1)
			if cov > 0 {
				blendPixelOver(dst, px, py, col, cov)
			}
		}
	}
}

func renderHighlight(dst *image.NRGBA, ann Annotation, scale float64) {
	op := ann.Opacity
	if op <= 0 || op > 1 {
		op = DefaultHighlightOpacity
	}
	col := parseAnnotationColor(ann.Color, op)
	if len(ann.Points) > 0 {
		radius := math.Max(4.0*scale, (ann.StrokeWidth*scale)/2.0)
		scaled := make([]Point, len(ann.Points))
		for i, p := range ann.Points {
			scaled[i] = Point{X: p.X * scale, Y: p.Y * scale}
		}
		drawPolylineStroke(dst, scaled, radius, col)
		return
	}
	b := NormalizeRect(ann.Bounds)
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	radius := ann.CornerRadius * scale
	drawRoundedRect(dst, b.X*scale, b.Y*scale, b.Width*scale, b.Height*scale, radius, 0, true, col)
}

/**
 * renderMosaic 对目标矩形或自由笔刷区域执行不可逆脱敏（区块均色马赛克或可分离二维高斯模糊）。
 */
func renderMosaic(dst *image.NRGBA, ann Annotation, scale float64) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}

	roi, maskFn := buildMosaicROIAndMask(dst.Bounds(), ann, scale)
	if roi.Empty() {
		return
	}

	strength := ann.MosaicStrength
	if strength <= 0 {
		strength = DefaultMosaicStrength
	}

	if ann.MosaicMode == MosaicGaussianBlur {
		applyGaussianBlur(dst, roi, maskFn, float64(strength)*0.35*scale)
		return
	}
	blockSize := max(4, int(math.Round(float64(strength)*scale)))
	applyPixelateMosaic(dst, roi, maskFn, blockSize)
}

func buildMosaicROIAndMask(imgBounds image.Rectangle, ann Annotation, scale float64) (image.Rectangle, func(x, y int) bool) {
	if len(ann.Points) > 0 {
		brushSize := ann.MosaicBrushSize
		if brushSize <= 0 {
			brushSize = DefaultMosaicBrushSize
		}
		radius := math.Max(2.0, (brushSize*scale)/2.0)
		scaled := make([]Point, len(ann.Points))
		for i, p := range ann.Points {
			scaled[i] = Point{X: p.X * scale, Y: p.Y * scale}
		}
		pb := boundsFromPoints(scaled)
		roi := image.Rect(
			int(math.Floor(pb.X-radius)),
			int(math.Floor(pb.Y-radius)),
			int(math.Ceil(pb.X+pb.Width+radius)),
			int(math.Ceil(pb.Y+pb.Height+radius)),
		).Intersect(imgBounds)
		return roi, func(x, y int) bool {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			if len(scaled) == 1 {
				return math.Hypot(fx-scaled[0].X, fy-scaled[0].Y) <= radius
			}
			for i := 0; i < len(scaled)-1; i++ {
				if pointToSegmentDist(fx, fy, scaled[i].X, scaled[i].Y, scaled[i+1].X, scaled[i+1].Y) <= radius {
					return true
				}
			}
			return false
		}
	}

	b := NormalizeRect(ann.Bounds)
	if b.Width <= 0 || b.Height <= 0 {
		return image.Rectangle{}, nil
	}
	roi := image.Rect(
		int(math.Floor(b.X*scale)),
		int(math.Floor(b.Y*scale)),
		int(math.Ceil((b.X+b.Width)*scale)),
		int(math.Ceil((b.Y+b.Height)*scale)),
	).Intersect(imgBounds)
	return roi, func(x, y int) bool {
		return x >= roi.Min.X && x < roi.Max.X && y >= roi.Min.Y && y < roi.Max.Y
	}
}

/**
 * applyPixelateMosaic 将 ROI 内按 blockSize x blockSize 分块计算真实均值并回填，彻底抹除原始高频细节。
 */
func applyPixelateMosaic(dst *image.NRGBA, roi image.Rectangle, maskFn func(x, y int) bool, blockSize int) {
	if blockSize < 2 {
		blockSize = 2
	}
	// 先拷贝源像素快照，避免相邻分块读写互相影响。
	snapshot := cropNRGBA(dst, dst.Bounds())

	startBX := (roi.Min.X / blockSize) * blockSize
	startBY := (roi.Min.Y / blockSize) * blockSize

	for by := startBY; by < roi.Max.Y; by += blockSize {
		for bx := startBX; bx < roi.Max.X; bx += blockSize {
			x0 := max(roi.Min.X, bx)
			y0 := max(roi.Min.Y, by)
			x1 := min(roi.Max.X, bx+blockSize)
			y1 := min(roi.Max.Y, by+blockSize)

			var sumR, sumG, sumB, sumA, count uint64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					off := snapshot.PixOffset(x, y)
					sumR += uint64(snapshot.Pix[off])
					sumG += uint64(snapshot.Pix[off+1])
					sumB += uint64(snapshot.Pix[off+2])
					sumA += uint64(snapshot.Pix[off+3])
					count++
				}
			}
			if count == 0 {
				continue
			}
			avgR := uint8(sumR / count)
			avgG := uint8(sumG / count)
			avgB := uint8(sumB / count)
			avgA := uint8(sumA / count)

			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					if maskFn != nil && !maskFn(x, y) {
						continue
					}
					off := dst.PixOffset(x, y)
					dst.Pix[off] = avgR
					dst.Pix[off+1] = avgG
					dst.Pix[off+2] = avgB
					dst.Pix[off+3] = avgA
				}
			}
		}
	}
}

/**
 * applyGaussianBlur 使用可分离一维水平 + 垂直卷积对目标 ROI 执行真正二维高斯模糊脱敏。
 */
func applyGaussianBlur(dst *image.NRGBA, roi image.Rectangle, maskFn func(x, y int) bool, sigma float64) {
	if sigma < 1.5 {
		sigma = 1.5
	}
	rad := clampInt(int(math.Ceil(sigma*2.5)), 2, 32)
	kernel := buildGaussianKernel(sigma, rad)

	imgBounds := dst.Bounds()
	padROI := image.Rect(
		max(imgBounds.Min.X, roi.Min.X-rad),
		max(imgBounds.Min.Y, roi.Min.Y-rad),
		min(imgBounds.Max.X, roi.Max.X+rad),
		min(imgBounds.Max.Y, roi.Max.Y+rad),
	)
	pw, ph := padROI.Dx(), padROI.Dy()
	if pw <= 0 || ph <= 0 {
		return
	}

	// 水平卷积写入浮点缓冲，避免两趟整数舍入损失精度。
	horiz := make([]float64, pw*ph*4)
	for ly := 0; ly < ph; ly++ {
		sy := padROI.Min.Y + ly
		for lx := 0; lx < pw; lx++ {
			sx := padROI.Min.X + lx
			var r, g, b, a float64
			for k := -rad; k <= rad; k++ {
				sampleX := clampInt(sx+k, imgBounds.Min.X, imgBounds.Max.X-1)
				off := dst.PixOffset(sampleX, sy)
				w := kernel[k+rad]
				r += float64(dst.Pix[off]) * w
				g += float64(dst.Pix[off+1]) * w
				b += float64(dst.Pix[off+2]) * w
				a += float64(dst.Pix[off+3]) * w
			}
			hOff := (ly*pw + lx) * 4
			horiz[hOff] = r
			horiz[hOff+1] = g
			horiz[hOff+2] = b
			horiz[hOff+3] = a
		}
	}

	// 垂直卷积回写到目标 ROI 掩码覆盖像素。
	for sy := roi.Min.Y; sy < roi.Max.Y; sy++ {
		ly := sy - padROI.Min.Y
		for sx := roi.Min.X; sx < roi.Max.X; sx++ {
			if maskFn != nil && !maskFn(sx, sy) {
				continue
			}
			lx := sx - padROI.Min.X
			var r, g, b, a float64
			for k := -rad; k <= rad; k++ {
				sampleLY := clampInt(ly+k, 0, ph-1)
				hOff := (sampleLY*pw + lx) * 4
				w := kernel[k+rad]
				r += horiz[hOff] * w
				g += horiz[hOff+1] * w
				b += horiz[hOff+2] * w
				a += horiz[hOff+3] * w
			}
			off := dst.PixOffset(sx, sy)
			dst.Pix[off] = uint8(math.Round(clampFloat(r, 0, 255)))
			dst.Pix[off+1] = uint8(math.Round(clampFloat(g, 0, 255)))
			dst.Pix[off+2] = uint8(math.Round(clampFloat(b, 0, 255)))
			dst.Pix[off+3] = uint8(math.Round(clampFloat(a, 0, 255)))
		}
	}
}

func buildGaussianKernel(sigma float64, rad int) []float64 {
	kernel := make([]float64, 2*rad+1)
	twoSigmaSq := 2.0 * sigma * sigma
	var sum float64
	for i := -rad; i <= rad; i++ {
		v := math.Exp(-float64(i*i) / twoSigmaSq)
		kernel[i+rad] = v
		sum += v
	}
	for i := range kernel {
		kernel[i] /= sum
	}
	return kernel
}

func renderStepAnnotation(dst *image.NRGBA, ann Annotation, scale float64, rasterizer TextRasterizer) {
	b := NormalizeRect(ann.Bounds)
	r := ann.StepRadius * scale
	if r <= 0 {
		r = math.Min(b.Width, b.Height) * scale / 2.0
	}
	if r <= 0 {
		r = DefaultStepRadius * scale
	}
	cx := (b.X + b.Width/2.0) * scale
	cy := (b.Y + b.Height/2.0) * scale

	badgeCol := parseAnnotationColor(ann.Color, ann.Opacity)
	stroke := math.Max(2.0, ann.StrokeWidth*scale)

	if ann.StepStyle == StepStyleOutlined {
		// 描边样式先铺纯白柔和底盘，再绘彩色圆环，保证底图复杂时清晰可读。
		drawCircle(dst, cx, cy, r, 0, true, color.NRGBA{R: 255, G: 255, B: 255, A: 242})
		drawCircle(dst, cx, cy, r, stroke, false, badgeCol)
	} else {
		drawCircle(dst, cx, cy, r, 0, true, badgeCol)
	}

	numStr := strconv.Itoa(max(1, ann.StepNumber))
	textHex := "#FFFFFF"
	if ann.StepStyle == StepStyleOutlined {
		textHex = ann.Color
	} else if cv, err := clip.ParseColor(ann.Color); err == nil {
		textHex = cv.EvaluateContrast().RecommendedTextHex
	}

	fontSizePx := math.Max(10.0, r*1.15)
	if len(numStr) >= 2 {
		fontSizePx = math.Max(9.0, r*0.92)
	}
	textImg := rasterizeTextWithFallback(numStr, fontSizePx, 0, textHex, rasterizer)
	if textImg != nil {
		ox := int(math.Round(cx - float64(textImg.Bounds().Dx())/2.0))
		oy := int(math.Round(cy - float64(textImg.Bounds().Dy())/2.0))
		blitNRGBA(dst, textImg, ox, oy)
	}
}

func drawCircle(dst *image.NRGBA, cx, cy, r, stroke float64, filled bool, col color.NRGBA) {
	halfStroke := stroke / 2.0
	pad := halfStroke + 2.0
	if filled {
		pad = 2.0
	}
	minX := clampInt(int(math.Floor(cx-r-pad)), 0, dst.Bounds().Dx()-1)
	minY := clampInt(int(math.Floor(cy-r-pad)), 0, dst.Bounds().Dy()-1)
	maxX := clampInt(int(math.Ceil(cx+r+pad)), 0, dst.Bounds().Dx()-1)
	maxY := clampInt(int(math.Ceil(cy+r+pad)), 0, dst.Bounds().Dy()-1)

	for py := minY; py <= maxY; py++ {
		fy := float64(py) + 0.5
		for px := minX; px <= maxX; px++ {
			fx := float64(px) + 0.5
			sd := math.Hypot(fx-cx, fy-cy) - r
			var cov float64
			if filled {
				cov = clampFloat(0.5-sd, 0, 1)
			} else {
				cov = clampFloat(0.5-(math.Abs(sd)-halfStroke), 0, 1)
			}
			if cov > 0 {
				blendPixelOver(dst, px, py, col, cov)
			}
		}
	}
}

func renderTextAnnotation(dst *image.NRGBA, ann Annotation, scale float64, rasterizer TextRasterizer) {
	if strings.TrimSpace(ann.Text) == "" {
		return
	}
	fontSize := ann.FontSize
	if fontSize <= 0 {
		fontSize = DefaultTextFontSize
	}
	fontSizePx := fontSize * scale
	maxWidthPx := 0.0
	if ann.Bounds.Width > 0 {
		maxWidthPx = ann.Bounds.Width * scale
	}

	textImg := rasterizeTextWithFallback(ann.Text, fontSizePx, maxWidthPx, ann.Color, rasterizer)
	if textImg == nil {
		return
	}

	ox := int(math.Round(ann.Bounds.X * scale))
	oy := int(math.Round(ann.Bounds.Y * scale))
	tw := float64(textImg.Bounds().Dx())
	th := float64(textImg.Bounds().Dy())

	if ann.TextBackground {
		pad := math.Max(4.0, 6.0*scale)
		bgCol := color.NRGBA{R: 0x1F, G: 0x1A, B: 0x14, A: 215}
		if strings.TrimSpace(ann.TextBackgroundColor) != "" {
			bgCol = parseAnnotationColor(ann.TextBackgroundColor, 0.88)
		} else if cv, err := clip.ParseColor(ann.Color); err == nil && cv.EvaluateContrast().RecommendedTextHex == "#FFFFFF" {
			// 深色文字配浅色柔白背景框，浅色文字配深色半透明底框。
			bgCol = color.NRGBA{R: 0xFF, G: 0xFD, B: 0xF8, A: 224}
		}
		drawRoundedRect(dst, float64(ox)-pad, float64(oy)-pad, tw+pad*2, th+pad*2, 6.0*scale, 0, true, bgCol)
	}

	blitNRGBA(dst, textImg, ox, oy)
}

func blitNRGBA(dst, src *image.NRGBA, ox, oy int) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	for y := 0; y < sh; y++ {
		dy := oy + y
		if dy < 0 || dy >= dst.Bounds().Dy() {
			continue
		}
		for x := 0; x < sw; x++ {
			dx := ox + x
			if dx < 0 || dx >= dst.Bounds().Dx() {
				continue
			}
			sOff := src.PixOffset(src.Bounds().Min.X+x, src.Bounds().Min.Y+y)
			c := color.NRGBA{
				R: src.Pix[sOff],
				G: src.Pix[sOff+1],
				B: src.Pix[sOff+2],
				A: src.Pix[sOff+3],
			}
			if c.A > 0 {
				blendPixelOver(dst, dx, dy, c, 1.0)
			}
		}
	}
}

/**
 * rasterizeTextWithFallback 优先调用外部原生 CoreText 光栅化器；
 * 若未注入或调用失败，则平滑回退至内置纯 Go 5x7 点阵字体渲染器，保证无头测试 100% 确定性绘制。
 */
func rasterizeTextWithFallback(text string, fontSizePx, maxWidthPx float64, colorHex string, rasterizer TextRasterizer) *image.NRGBA {
	if rasterizer != nil {
		if img, err := rasterizer(text, fontSizePx, maxWidthPx, colorHex); err == nil && img != nil && !img.Bounds().Empty() {
			return img
		}
	}
	return renderBitmapText(text, fontSizePx, maxWidthPx, parseAnnotationColor(colorHex, 1.0))
}

/**
 * renderBitmapText 使用内置 5x7 像素点阵字库将多行文本确定性渲染为透明底 NRGBA 图像。
 */
func renderBitmapText(text string, fontSizePx, maxWidthPx float64, col color.NRGBA) *image.NRGBA {
	if text == "" {
		return nil
	}
	pixelScale := max(1, int(math.Round(fontSizePx/7.0)))
	glyphW := 5 * pixelScale
	glyphH := 7 * pixelScale
	charAdv := 6 * pixelScale
	lineAdv := 9 * pixelScale

	rawLines := strings.Split(text, "\n")
	var lines [][]rune
	maxCols := 0
	if maxWidthPx > 0 {
		maxCols = max(1, int(math.Floor(maxWidthPx/float64(charAdv))))
	}
	for _, raw := range rawLines {
		runes := []rune(raw)
		if maxCols > 0 && len(runes) > maxCols {
			for len(runes) > maxCols {
				lines = append(lines, runes[:maxCols])
				runes = runes[maxCols:]
			}
		}
		lines = append(lines, runes)
	}

	longest := 1
	for _, ln := range lines {
		if len(ln) > longest {
			longest = len(ln)
		}
	}
	imgW := max(glyphW, longest*charAdv)
	imgH := max(glyphH, len(lines)*lineAdv)
	out := image.NewNRGBA(image.Rect(0, 0, imgW, imgH))

	for rowIdx, ln := range lines {
		baseY := rowIdx * lineAdv
		for colIdx, r := range ln {
			baseX := colIdx * charAdv
			glyph := lookupBitmapGlyph(r)
			for gy := 0; gy < 7; gy++ {
				bits := glyph[gy]
				for gx := 0; gx < 5; gx++ {
					if (bits & (1 << (4 - gx))) == 0 {
						continue
					}
					for sy := 0; sy < pixelScale; sy++ {
						for sx := 0; sx < pixelScale; sx++ {
							px := baseX + gx*pixelScale + sx
							py := baseY + gy*pixelScale + sy
							if px >= 0 && px < imgW && py >= 0 && py < imgH {
								off := out.PixOffset(px, py)
								out.Pix[off] = col.R
								out.Pix[off+1] = col.G
								out.Pix[off+2] = col.B
								out.Pix[off+3] = col.A
							}
						}
					}
				}
			}
		}
	}
	return out
}

/**
 * lookupBitmapGlyph 返回常用数字、英文字母、标点及兜底方框的 5x7 点阵位图。
 */
func lookupBitmapGlyph(r rune) [7]uint8 {
	if r >= 'a' && r <= 'z' {
		r = r - 'a' + 'A'
	}
	if g, ok := bitmapFont5x7[r]; ok {
		return g
	}
	if r == ' ' || r == '\t' {
		return [7]uint8{}
	}
	// 非 ASCII（如中文或 Emoji）在无 CoreText 回退模式下渲染稳定实心字形占位块，确保像素断言可见。
	return [7]uint8{0x1F, 0x11, 0x15, 0x15, 0x15, 0x11, 0x1F}
}

var bitmapFont5x7 = map[rune][7]uint8{
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	'!': {0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04},
	'#': {0x0A, 0x0A, 0x1F, 0x0A, 0x1F, 0x0A, 0x0A},
	'/': {0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
}
