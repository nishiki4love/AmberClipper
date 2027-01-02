package capture

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * ApplyBeautify 执行纯本地离线截图美化后处理管线：
 * 1. 按预设 ID 解析 internal/theme 四套低饱和配色（warm_amber / ice_mist / smoked_slate / pure_paper）；
 * 2. 依据内边距与缩放倍率扩展留白画布，并渲染平滑线性渐变或纯色背景；
 * 3. 若开启自然投影，则在前景圆角底盘下方生成可分离二维高斯衰减环境阴影；
 * 4. 对前景图像应用亚像素抗锯齿微圆角裁切并合成至画布中央（不修改原始 fg）。
 * 当 cfg.Enabled 为 false 时直接返回 fg 的独立副本。
 * @param fg 已完成裁切与矢量标注合成的前景图像。
 * @param cfg 美化偏好配置（内部自动执行 Normalize）。
 * @param scale 显示器逻辑点到物理像素的缩放倍率（<= 0 时按 1.0 处理）。
 * @returns 美化后的新 *image.NRGBA 及可能的错误。
 */
func ApplyBeautify(fg *image.NRGBA, cfg domain.BeautifySettings, scale float64) (*image.NRGBA, error) {
	if fg == nil || fg.Bounds().Empty() {
		return nil, fmt.Errorf("%w: beautify source image is empty", domain.ErrInvalidArgument)
	}
	if !isFiniteFloat(scale) || scale <= 0 {
		scale = 1.0
	}

	normCfg := cfg.Normalize()
	src := ImageToNRGBA(fg)
	if !normCfg.Enabled {
		return src, nil
	}

	preset := theme.ResolveBeautifyPreset(normCfg.PresetID)
	fgW := src.Bounds().Dx()
	fgH := src.Bounds().Dy()
	padPx := max(0, int(math.Round(float64(normCfg.Padding)*scale)))
	cornerR := clampFloat(float64(normCfg.CornerRadius)*scale, 0, math.Min(float64(fgW), float64(fgH))/2.0)

	outW := fgW + padPx*2
	outH := fgH + padPx*2
	dst := image.NewNRGBA(image.Rect(0, 0, outW, outH))

	// 1. 绘制渐变或纯色留白背景。
	renderBeautifyBackground(dst, preset)

	// 2. 若启用自然环境投影且存在可见留白，渲染柔和可分离高斯投影。
	if normCfg.ShadowEnabled && padPx > 0 {
		renderBeautifyShadow(dst, float64(padPx), float64(padPx), float64(fgW), float64(fgH), cornerR, float64(padPx), scale, preset.ShadowColor)
	}

	// 3. 将前景图像按抗锯齿微圆角裁切并合成至居中位置。
	blitRoundedForeground(dst, src, padPx, padPx, cornerR)
	return dst, nil
}

/**
 * renderBeautifyBackground 按预设配置绘制平滑线性渐变或纯色背景。
 */
func renderBeautifyBackground(dst *image.NRGBA, preset theme.BeautifyPreset) {
	w := dst.Bounds().Dx()
	h := dst.Bounds().Dy()

	if !preset.Gradient {
		r, g, b, a := rgbaToBytes(preset.StartColor)
		for y := range h {
			for x := range w {
				off := dst.PixOffset(x, y)
				dst.Pix[off] = r
				dst.Pix[off+1] = g
				dst.Pix[off+2] = b
				dst.Pix[off+3] = a
			}
		}
		return
	}

	rad := preset.AngleDeg * math.Pi / 180.0
	dx := math.Cos(rad)
	dy := math.Sin(rad)

	// 计算画布四角在渐变方向向量上的投影范围，将插值参数严格映射到 [0, 1]。
	corners := [4][2]float64{
		{0, 0},
		{float64(w - 1), 0},
		{0, float64(h - 1)},
		{float64(w - 1), float64(h - 1)},
	}
	minProj := math.MaxFloat64
	maxProj := -math.MaxFloat64
	for _, c := range corners {
		p := c[0]*dx + c[1]*dy
		if p < minProj {
			minProj = p
		}
		if p > maxProj {
			maxProj = p
		}
	}
	span := maxProj - minProj
	if span <= 1e-6 {
		span = 1.0
	}

	sr, sg, sb, sa := float64(preset.StartColor.R), float64(preset.StartColor.G), float64(preset.StartColor.B), clampFloat(preset.StartColor.A, 0, 1)
	er, eg, eb, ea := float64(preset.EndColor.R), float64(preset.EndColor.G), float64(preset.EndColor.B), clampFloat(preset.EndColor.A, 0, 1)

	for y := range h {
		fy := float64(y)
		for x := range w {
			proj := float64(x)*dx + fy*dy
			t := clampFloat((proj-minProj)/span, 0, 1)
			r := uint8(math.Round(sr + (er-sr)*t))
			g := uint8(math.Round(sg + (eg-sg)*t))
			b := uint8(math.Round(sb + (eb-sb)*t))
			a := uint8(math.Round((sa + (ea-sa)*t) * 255.0))
			off := dst.PixOffset(x, y)
			dst.Pix[off] = r
			dst.Pix[off+1] = g
			dst.Pix[off+2] = b
			dst.Pix[off+3] = a
		}
	}
}

/**
 * renderBeautifyShadow 使用单通道圆角掩码配合可分离一维高斯卷积渲染轻盈自然环境投影。
 */
func renderBeautifyShadow(dst *image.NRGBA, x0, y0, w, h, cornerR, padPx, scale float64, shadowRGBA theme.RGBA) {
	outW := dst.Bounds().Dx()
	outH := dst.Bounds().Dy()
	if outW <= 0 || outH <= 0 || shadowRGBA.A <= 0 {
		return
	}

	offsetY := math.Min(padPx*0.35, 10.0*scale)
	sigma := clampFloat(padPx*0.30, 3.0*scale, 22.0*scale)
	rad := clampInt(int(math.Ceil(sigma*2.4)), 2, 40)
	kernel := buildGaussianKernel(sigma, rad)

	// 构建单通道圆角矩形覆盖掩码（仅 1 字节/浮点每像素，内存开销低于 4 通道卷积）。
	cx := x0 + w/2.0
	cy := y0 + offsetY + h/2.0
	halfW := w / 2.0
	halfH := h / 2.0

	mask := make([]float64, outW*outH)
	minY := clampInt(int(math.Floor(y0+offsetY-2)), 0, outH-1)
	maxY := clampInt(int(math.Ceil(y0+offsetY+h+2)), 0, outH-1)
	minX := clampInt(int(math.Floor(x0-2)), 0, outW-1)
	maxX := clampInt(int(math.Ceil(x0+w+2)), 0, outW-1)

	for py := minY; py <= maxY; py++ {
		fy := float64(py) + 0.5
		rowBase := py * outW
		for px := minX; px <= maxX; px++ {
			fx := float64(px) + 0.5
			sd := sdRoundedBox(fx-cx, fy-cy, halfW, halfH, cornerR)
			if cov := clampFloat(0.5-sd, 0, 1); cov > 0 {
				mask[rowBase+px] = cov
			}
		}
	}

	// 水平高斯卷积。
	horiz := make([]float64, outW*outH)
	for y := range outH {
		rowBase := y * outW
		for x := range outW {
			var acc float64
			for k := -rad; k <= rad; k++ {
				sx := x + k
				if sx >= 0 && sx < outW {
					acc += mask[rowBase+sx] * kernel[k+rad]
				}
			}
			horiz[rowBase+x] = acc
		}
	}

	// 垂直高斯卷积并按预设阴影色混合回背景画布。
	shadowCol := color.NRGBA{
		R: shadowRGBA.R,
		G: shadowRGBA.G,
		B: shadowRGBA.B,
		A: uint8(math.Round(clampFloat(shadowRGBA.A, 0, 1) * 255.0)),
	}
	for y := range outH {
		for x := range outW {
			var acc float64
			for k := -rad; k <= rad; k++ {
				sy := y + k
				if sy >= 0 && sy < outH {
					acc += horiz[sy*outW+x] * kernel[k+rad]
				}
			}
			if acc > 1e-4 {
				blendPixelOver(dst, x, y, shadowCol, acc)
			}
		}
	}
}

/**
 * blitRoundedForeground 将前景图像按微圆角抗锯齿边界合成到目标画布 (ox, oy) 位置，
 * 同时完整保留前景自身的半透明像素（兼容窗口透明阴影截图）。
 */
func blitRoundedForeground(dst, src *image.NRGBA, ox, oy int, cornerR float64) {
	sw := src.Bounds().Dx()
	sh := src.Bounds().Dy()
	cx := float64(sw) / 2.0
	cy := float64(sh) / 2.0
	halfW := float64(sw) / 2.0
	halfH := float64(sh) / 2.0

	for y := range sh {
		fy := float64(y) + 0.5
		dy := oy + y
		if dy < 0 || dy >= dst.Bounds().Dy() {
			continue
		}
		for x := range sw {
			dx := ox + x
			if dx < 0 || dx >= dst.Bounds().Dx() {
				continue
			}

			cov := 1.0
			if cornerR > 0 {
				// 仅在四角区域计算圆角 SDF，内部像素直接全覆盖跳过开方运算。
				inCornerX := float64(x) < cornerR+1 || float64(x) >= float64(sw)-cornerR-1
				inCornerY := float64(y) < cornerR+1 || float64(y) >= float64(sh)-cornerR-1
				if inCornerX && inCornerY {
					fx := float64(x) + 0.5
					sd := sdRoundedBox(fx-cx, fy-cy, halfW, halfH, cornerR)
					cov = clampFloat(0.5-sd, 0, 1)
				}
			}
			if cov <= 0 {
				continue
			}

			sOff := src.PixOffset(x, y)
			c := color.NRGBA{
				R: src.Pix[sOff],
				G: src.Pix[sOff+1],
				B: src.Pix[sOff+2],
				A: src.Pix[sOff+3],
			}
			if c.A == 0 {
				continue
			}
			if c.A == 255 && cov >= 0.999 {
				dOff := dst.PixOffset(dx, dy)
				dst.Pix[dOff] = c.R
				dst.Pix[dOff+1] = c.G
				dst.Pix[dOff+2] = c.B
				dst.Pix[dOff+3] = 255
			} else {
				blendPixelOver(dst, dx, dy, c, cov)
			}
		}
	}
}

func rgbaToBytes(c theme.RGBA) (r, g, b, a byte) {
	return c.R, c.G, c.B, uint8(math.Round(clampFloat(c.A, 0, 1) * 255.0))
}
