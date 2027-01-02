package capture

import (
	"fmt"
	"image"
	"image/color"
	"math"

	xdraw "golang.org/x/image/draw"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** MaxCollageOutputEdge 为多选拼图输出画布的单边最大物理像素上限，防止超大拼接引发 OOM。 */
	MaxCollageOutputEdge = 16384
	/** MinCollageImages 为触发多图拼图所需的最小有效图像数量。 */
	MinCollageImages = 2
)

/**
 * BuildCollageImage 将多张内存图像按纵向长图、横向对比或宫格模式合成为单张 *image.NRGBA 拼图。
 * 支持自定义间距、外边距、对齐方式与背景色；当计算尺寸超过 MaxCollageOutputEdge（16,384 px）
 * 或宫格缩放对齐时，自动调用 golang.org/x/image/draw.CatmullRom 执行高质量缩放并严格控制内存上限。
 * @param imgs 至少包含 2 张非空源图像的切片。
 * @param req 拼图布局、列数与样式偏好请求。
 * @returns 合成后的 *image.NRGBA 及可能的错误。
 */
func BuildCollageImage(imgs []*image.NRGBA, req domain.CollageRequest) (*image.NRGBA, error) {
	valid := make([]*image.NRGBA, 0, len(imgs))
	for _, img := range imgs {
		if img == nil || img.Bounds().Empty() {
			continue
		}
		valid = append(valid, ImageToNRGBA(img))
	}
	if len(valid) < MinCollageImages {
		return nil, fmt.Errorf("%w: collage requires at least %d valid images, got %d", domain.ErrInvalidArgument, MinCollageImages, len(valid))
	}

	cfg := req.Settings.Normalize()
	bgCol := parseCollageBackground(cfg.BackgroundHex)

	switch cfg.Mode {
	case domain.CollageModeHorizontal:
		return buildHorizontalCollage(valid, cfg, bgCol), nil
	case domain.CollageModeGrid:
		return buildGridCollage(valid, cfg, req.Columns, bgCol), nil
	default:
		return buildVerticalCollage(valid, cfg, bgCol), nil
	}
}

/**
 * buildVerticalCollage 纵向拼接全部图像，支持起始/居中/末尾水平对齐与单边 16,384 px 自动等比钳制。
 */
func buildVerticalCollage(imgs []*image.NRGBA, cfg domain.CollageSettings, bg color.NRGBA) *image.NRGBA {
	maxW := 0
	sumH := 0
	for _, img := range imgs {
		b := img.Bounds()
		if b.Dx() > maxW {
			maxW = b.Dx()
		}
		sumH += b.Dy()
	}

	rawW := maxW + cfg.Padding*2
	rawH := sumH + cfg.Padding*2 + cfg.Spacing*(len(imgs)-1)
	scale := computeCollageGlobalScale(rawW, rawH)

	pad := scaledDimension(cfg.Padding, scale, cfg.Padding > 0)
	gap := scaledDimension(cfg.Spacing, scale, cfg.Spacing > 0)

	scaledImgs := make([]*image.NRGBA, len(imgs))
	finalMaxW := 0
	finalSumH := 0
	for i, img := range imgs {
		if scale < 1.0 {
			tw := max(1, int(math.Floor(float64(img.Bounds().Dx())*scale)))
			th := max(1, int(math.Floor(float64(img.Bounds().Dy())*scale)))
			scaledImgs[i] = scaleNRGBA(img, tw, th)
		} else {
			scaledImgs[i] = img
		}
		if w := scaledImgs[i].Bounds().Dx(); w > finalMaxW {
			finalMaxW = w
		}
		finalSumH += scaledImgs[i].Bounds().Dy()
	}

	outW := min(MaxCollageOutputEdge, max(1, finalMaxW+pad*2))
	outH := min(MaxCollageOutputEdge, max(1, finalSumH+pad*2+gap*(len(scaledImgs)-1)))
	dst := newFilledNRGBA(outW, outH, bg)

	curY := pad
	availW := max(1, outW-pad*2)
	for _, img := range scaledImgs {
		w := img.Bounds().Dx()
		h := img.Bounds().Dy()
		x := pad + alignOffset(availW, w, cfg.Align)
		blitNRGBA(dst, img, x, curY)
		curY += h + gap
	}
	return dst
}

/**
 * buildHorizontalCollage 横向对比拼接全部图像，支持顶部/居中/底部垂直对齐与单边 16,384 px 钳制。
 */
func buildHorizontalCollage(imgs []*image.NRGBA, cfg domain.CollageSettings, bg color.NRGBA) *image.NRGBA {
	sumW := 0
	maxH := 0
	for _, img := range imgs {
		b := img.Bounds()
		sumW += b.Dx()
		if b.Dy() > maxH {
			maxH = b.Dy()
		}
	}

	rawW := sumW + cfg.Padding*2 + cfg.Spacing*(len(imgs)-1)
	rawH := maxH + cfg.Padding*2
	scale := computeCollageGlobalScale(rawW, rawH)

	pad := scaledDimension(cfg.Padding, scale, cfg.Padding > 0)
	gap := scaledDimension(cfg.Spacing, scale, cfg.Spacing > 0)

	scaledImgs := make([]*image.NRGBA, len(imgs))
	finalSumW := 0
	finalMaxH := 0
	for i, img := range imgs {
		if scale < 1.0 {
			tw := max(1, int(math.Floor(float64(img.Bounds().Dx())*scale)))
			th := max(1, int(math.Floor(float64(img.Bounds().Dy())*scale)))
			scaledImgs[i] = scaleNRGBA(img, tw, th)
		} else {
			scaledImgs[i] = img
		}
		finalSumW += scaledImgs[i].Bounds().Dx()
		if h := scaledImgs[i].Bounds().Dy(); h > finalMaxH {
			finalMaxH = h
		}
	}

	outW := min(MaxCollageOutputEdge, max(1, finalSumW+pad*2+gap*(len(scaledImgs)-1)))
	outH := min(MaxCollageOutputEdge, max(1, finalMaxH+pad*2))
	dst := newFilledNRGBA(outW, outH, bg)

	curX := pad
	availH := max(1, outH-pad*2)
	for _, img := range scaledImgs {
		w := img.Bounds().Dx()
		h := img.Bounds().Dy()
		y := pad + alignOffset(availH, h, cfg.Align)
		blitNRGBA(dst, img, curX, y)
		curX += w + gap
	}
	return dst
}

/**
 * buildGridCollage 按宫格均匀单元格排版多张图像，单格内保持原图纵横比等比适配并按对齐方式居中或靠边放置。
 */
func buildGridCollage(imgs []*image.NRGBA, cfg domain.CollageSettings, requestedCols int, bg color.NRGBA) *image.NRGBA {
	n := len(imgs)
	cols := requestedCols
	if cols <= 0 {
		cols = int(math.Ceil(math.Sqrt(float64(n))))
	}
	if cols > n {
		cols = n
	}
	if cols < 1 {
		cols = 1
	}
	rows := (n + cols - 1) / cols

	cellW := 0
	cellH := 0
	for _, img := range imgs {
		b := img.Bounds()
		if b.Dx() > cellW {
			cellW = b.Dx()
		}
		if b.Dy() > cellH {
			cellH = b.Dy()
		}
	}

	rawW := cellW*cols + cfg.Padding*2 + cfg.Spacing*(cols-1)
	rawH := cellH*rows + cfg.Padding*2 + cfg.Spacing*(rows-1)
	scale := computeCollageGlobalScale(rawW, rawH)

	pad := scaledDimension(cfg.Padding, scale, cfg.Padding > 0)
	gap := scaledDimension(cfg.Spacing, scale, cfg.Spacing > 0)
	if scale < 1.0 {
		cellW = max(1, int(math.Floor(float64(cellW)*scale)))
		cellH = max(1, int(math.Floor(float64(cellH)*scale)))
	}

	outW := min(MaxCollageOutputEdge, max(1, cellW*cols+pad*2+gap*(cols-1)))
	outH := min(MaxCollageOutputEdge, max(1, cellH*rows+pad*2+gap*(rows-1)))
	dst := newFilledNRGBA(outW, outH, bg)

	for idx, img := range imgs {
		r := idx / cols
		c := idx % cols
		cellX := pad + c*(cellW+gap)
		cellY := pad + r*(cellH+gap)

		sw := img.Bounds().Dx()
		sh := img.Bounds().Dy()
		fitScale := math.Min(float64(cellW)/float64(sw), float64(cellH)/float64(sh))
		if fitScale > 1.0 {
			fitScale = 1.0
		}
		tw := max(1, int(math.Round(float64(sw)*fitScale)))
		th := max(1, int(math.Round(float64(sh)*fitScale)))

		tile := img
		if tw != sw || th != sh {
			tile = scaleNRGBA(img, tw, th)
		}

		ox := cellX + alignOffset(cellW, tw, cfg.Align)
		oy := cellY + alignOffset(cellH, th, cfg.Align)
		blitNRGBA(dst, tile, ox, oy)
	}
	return dst
}

func computeCollageGlobalScale(rawW, rawH int) float64 {
	maxEdge := max(rawW, rawH)
	if maxEdge <= MaxCollageOutputEdge || maxEdge <= 0 {
		return 1.0
	}
	return float64(MaxCollageOutputEdge) / float64(maxEdge)
}

func scaledDimension(v int, scale float64, keepNonZero bool) int {
	if v <= 0 {
		return 0
	}
	if scale >= 1.0 {
		return v
	}
	out := int(math.Floor(float64(v) * scale))
	if keepNonZero && out < 1 {
		return 1
	}
	return out
}

func alignOffset(containerSize, itemSize int, align string) int {
	slack := containerSize - itemSize
	if slack <= 0 {
		return 0
	}
	switch align {
	case domain.CollageAlignStart:
		return 0
	case domain.CollageAlignEnd:
		return slack
	default:
		return slack / 2
	}
}

func parseCollageBackground(hexStr string) color.NRGBA {
	cv, err := clip.ParseColor(hexStr)
	if err != nil {
		return color.NRGBA{R: 0xFA, G: 0xF8, B: 0xF4, A: 0xFF}
	}
	return color.NRGBA{
		R: cv.R,
		G: cv.G,
		B: cv.B,
		A: uint8(math.Round(clampFloat(cv.A, 0, 1) * 255.0)),
	}
}

func newFilledNRGBA(w, h int, bg color.NRGBA) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	total := len(dst.Pix)
	if total < 4 {
		return dst
	}
	dst.Pix[0], dst.Pix[1], dst.Pix[2], dst.Pix[3] = bg.R, bg.G, bg.B, bg.A
	for filled := 4; filled < total; filled *= 2 {
		copy(dst.Pix[filled:], dst.Pix[:filled])
	}
	return dst
}

/**
 * scaleNRGBA 使用 golang.org/x/image/draw.CatmullRom 执行高质量图像缩放，
 * 确保拼图缩放后文字与界面线条保持清晰锐利。
 */
func scaleNRGBA(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	dstW = max(1, dstW)
	dstH = max(1, dstH)
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}
