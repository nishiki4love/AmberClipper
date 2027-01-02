package capture

import (
	"fmt"
	"image"
	"image/draw"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TransformOp 定义独立看图预览与二次编辑支持的无损像素级图像变换动作。
 */
type TransformOp string

const (
	/** TransformRotate90CW 表示顺时针旋转 90 度。 */
	TransformRotate90CW TransformOp = "rotate_90_cw"
	/** TransformRotate90CCW 表示逆时针旋转 90 度。 */
	TransformRotate90CCW TransformOp = "rotate_90_ccw"
	/** TransformFlipHorizontal 表示水平镜像翻转。 */
	TransformFlipHorizontal TransformOp = "flip_horizontal"
	/** TransformFlipVertical 表示垂直镜像翻转。 */
	TransformFlipVertical TransformOp = "flip_vertical"
)

/**
 * ImageToNRGBA 将任意 image.Image 无损规范化为原点位于 (0,0) 的独立 *image.NRGBA 副本。
 * @param src 源图像对象。
 * @returns 规范化后的 *image.NRGBA；src 为空或尺寸无效时返回 nil。
 */
func ImageToNRGBA(src image.Image) *image.NRGBA {
	if src == nil || src.Bounds().Empty() {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if nrgba, ok := src.(*image.NRGBA); ok {
		rowBytes := w * 4
		for y := range h {
			srcOff := nrgba.PixOffset(b.Min.X, b.Min.Y+y)
			dstOff := dst.PixOffset(0, y)
			copy(dst.Pix[dstOff:dstOff+rowBytes], nrgba.Pix[srcOff:srcOff+rowBytes])
		}
		return dst
	}
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

/**
 * ApplyTransform 按指定变换动作对图像执行纯 Go 无损像素重排。
 * @param src 源图像。
 * @param op 目标变换操作枚举。
 * @returns 变换后的新 *image.NRGBA 及可能的错误。
 */
func ApplyTransform(src *image.NRGBA, op TransformOp) (*image.NRGBA, error) {
	if src == nil || src.Bounds().Empty() {
		return nil, fmt.Errorf("%w: transform source image is empty", domain.ErrInvalidArgument)
	}
	switch op {
	case TransformRotate90CW:
		return Rotate90CW(src), nil
	case TransformRotate90CCW:
		return Rotate90CCW(src), nil
	case TransformFlipHorizontal:
		return FlipHorizontal(src), nil
	case TransformFlipVertical:
		return FlipVertical(src), nil
	default:
		return nil, fmt.Errorf("%w: unsupported transform op %q", domain.ErrInvalidArgument, op)
	}
}

/**
 * Rotate90CW 将源图像顺时针无损旋转 90 度（原像素 (x, y) 映射到 (H-1-y, x)）。
 * @param src 源图像。
 * @returns 旋转后的新 *image.NRGBA（宽高互换）；源图无效时返回 nil。
 */
func Rotate90CW(src *image.NRGBA) *image.NRGBA {
	if src == nil || src.Bounds().Empty() {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := range h {
		dstX := h - 1 - y
		for x := range w {
			srcOff := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			dstOff := dst.PixOffset(dstX, x)
			copy(dst.Pix[dstOff:dstOff+4], src.Pix[srcOff:srcOff+4])
		}
	}
	return dst
}

/**
 * Rotate90CCW 将源图像逆时针无损旋转 90 度（原像素 (x, y) 映射到 (y, W-1-x)）。
 * @param src 源图像。
 * @returns 旋转后的新 *image.NRGBA（宽高互换）；源图无效时返回 nil。
 */
func Rotate90CCW(src *image.NRGBA) *image.NRGBA {
	if src == nil || src.Bounds().Empty() {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := range h {
		for x := range w {
			dstY := w - 1 - x
			srcOff := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			dstOff := dst.PixOffset(y, dstY)
			copy(dst.Pix[dstOff:dstOff+4], src.Pix[srcOff:srcOff+4])
		}
	}
	return dst
}

/**
 * FlipHorizontal 将源图像沿垂直中轴无损水平镜像翻转（原像素 (x, y) 映射到 (W-1-x, y)）。
 * @param src 源图像。
 * @returns 水平翻转后的新 *image.NRGBA；源图无效时返回 nil。
 */
func FlipHorizontal(src *image.NRGBA) *image.NRGBA {
	if src == nil || src.Bounds().Empty() {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			srcOff := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			dstOff := dst.PixOffset(w-1-x, y)
			copy(dst.Pix[dstOff:dstOff+4], src.Pix[srcOff:srcOff+4])
		}
	}
	return dst
}

/**
 * FlipVertical 将源图像沿水平中轴无损垂直镜像翻转（原像素 (x, y) 映射到 (x, H-1-y)）。
 * @param src 源图像。
 * @returns 垂直翻转后的新 *image.NRGBA；源图无效时返回 nil。
 */
func FlipVertical(src *image.NRGBA) *image.NRGBA {
	if src == nil || src.Bounds().Empty() {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	rowBytes := w * 4
	for y := range h {
		srcOff := src.PixOffset(b.Min.X, b.Min.Y+y)
		dstOff := dst.PixOffset(0, h-1-y)
		copy(dst.Pix[dstOff:dstOff+rowBytes], src.Pix[srcOff:srcOff+rowBytes])
	}
	return dst
}
