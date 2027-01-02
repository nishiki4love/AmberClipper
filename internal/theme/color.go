package theme

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/style"
)

/**
 * RGBA 表示设计系统中的直通 sRGB 颜色值，R/G/B 取值 0~255，A 取值 0.0~1.0。
 * 通过统一结构体封装，避免在各界面组件中散落硬编码色值字符串。
 */
type RGBA struct {
	R uint8
	G uint8
	B uint8
	A float64
}

/**
 * RGB 构造完全不透明（Alpha=1.0）的 RGBA 颜色。
 */
func RGB(r, g, b uint8) RGBA {
	return RGBA{R: r, G: g, B: b, A: 1.0}
}

/**
 * NewRGBA 构造指定透明度的 RGBA 颜色，并自动将 Alpha 钳制到 [0, 1]。
 */
func NewRGBA(r, g, b uint8, a float64) RGBA {
	return RGBA{R: r, G: g, B: b, A: clamp01(a)}
}

/**
 * ParseHex 解析 #RGB、#RGBA、#RRGGBB 或 #RRGGBBAA 格式的十六进制色值。
 */
func ParseHex(raw string) (RGBA, error) {
	c, err := style.ParseHex(strings.TrimSpace(raw))
	if err != nil {
		return RGBA{}, fmt.Errorf("theme: invalid hex color %q: %w", raw, err)
	}
	return RGBA{
		R: c.R,
		G: c.G,
		B: c.B,
		A: float64(c.A) / 255.0,
	}, nil
}

/**
 * MustHex 解析编译期内置的主题色常量，若格式错误则触发 panic 以便测试阶段立即暴露。
 */
func MustHex(raw string) RGBA {
	c, err := ParseHex(raw)
	if err != nil {
		panic(err)
	}
	return c
}

/**
 * WithAlpha 返回替换透明度后的新颜色副本，原颜色保持不变。
 */
func (c RGBA) WithAlpha(a float64) RGBA {
	c.A = clamp01(a)
	return c
}

/**
 * ToStyleColor 将主题颜色转换为 MyGo 渲染引擎使用的 style.Color。
 */
func (c RGBA) ToStyleColor() style.Color {
	return style.RGBA(c.R, c.G, c.B, float32(clamp01(c.A)))
}

/**
 * Hex 返回大写标准十六进制色值（不透明时返回 #RRGGBB，半透明时返回 #RRGGBBAA）。
 */
func (c RGBA) Hex() string {
	alphaByte := uint8(math.Round(clamp01(c.A) * 255.0))
	if alphaByte == 255 {
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02X%02X%02X%02X", c.R, c.G, c.B, alphaByte)
}

/**
 * Over 按照标准 Porter-Duff Source-Over 规则将当前前景色叠加到背景色 bg 上。
 * 用于在计算半透明毛玻璃或微光聚焦卡片上的文字对比度前还原实际合成底色。
 */
func (c RGBA) Over(bg RGBA) RGBA {
	fa := clamp01(c.A)
	ba := clamp01(bg.A)
	outA := fa + ba*(1.0-fa)
	if outA <= 0 {
		return RGBA{}
	}
	blend := func(fgCh, bgCh uint8) uint8 {
		v := (float64(fgCh)*fa + float64(bgCh)*ba*(1.0-fa)) / outA
		return uint8(math.Round(math.Max(0, math.Min(255, v))))
	}
	return RGBA{
		R: blend(c.R, bg.R),
		G: blend(c.G, bg.G),
		B: blend(c.B, bg.B),
		A: outA,
	}
}

/**
 * RelativeLuminance 按照 WCAG 2.1 标准公式计算 sRGB 颜色的相对亮度（范围 0.0~1.0）。
 */
func RelativeLuminance(c RGBA) float64 {
	r := linearizeSRGB(float64(c.R) / 255.0)
	g := linearizeSRGB(float64(c.G) / 255.0)
	b := linearizeSRGB(float64(c.B) / 255.0)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

/**
 * ContrastRatio 按照 WCAG 2.1 规范计算前景色 fg 与背景色 bg 之间的对比度（范围 1.0~21.0）。
 * 若前景色带透明度，函数会先按 Source-Over 将其与背景合成后再计算对比度。
 */
func ContrastRatio(fg, bg RGBA) float64 {
	effectiveFG := fg
	if effectiveFG.A < 1.0 {
		effectiveFG = fg.Over(bg)
	}
	l1 := RelativeLuminance(effectiveFG)
	l2 := RelativeLuminance(bg)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

/**
 * linearizeSRGB 将归一化 sRGB 通道值转换为线性光强度，严格采用 WCAG 2.1 阈值 0.04045。
 */
func linearizeSRGB(channel float64) float64 {
	if channel <= 0.04045 {
		return channel / 12.92
	}
	return math.Pow((channel+0.055)/1.055, 2.4)
}

/**
 * clamp01 将浮点值限制在 [0, 1] 闭区间内。
 */
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
