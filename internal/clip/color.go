/**
 * Package clip 提供 AmberClipper 的剪贴板内容自动分类、色值转换与对比度检测、
 * 链接追踪参数清洗、低功耗剪贴板监听引擎以及多策略粘贴执行器。
 */
package clip

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * ErrInvalidColor 表示输入文本不符合受支持的 HEX、RGB、HSL 或 OKLCH 色值语法。
 */
var ErrInvalidColor = errors.New("clip: invalid color value")

/**
 * ColorValue 表示规范化后的 sRGB 颜色值（R/G/B 范围 0~255，A 范围 0.0~1.0）。
 */
type ColorValue struct {
	/** R 为红色通道（0~255）。 */
	R uint8 `json:"r"`
	/** G 为绿色通道（0~255）。 */
	G uint8 `json:"g"`
	/** B 为蓝色通道（0~255）。 */
	B uint8 `json:"b"`
	/** A 为不透明度（0.0~1.0）。 */
	A float64 `json:"a"`
	/** SourceFormat 记录解析时的原始格式名（hex / rgb / hsl / oklch）。 */
	SourceFormat string `json:"source_format,omitempty"`
}

/**
 * HSL 表示色相、饱和度、明度与不透明度分量。
 */
type HSL struct {
	/** H 为色相角度（0~360）。 */
	H float64 `json:"h"`
	/** S 为饱和度百分比（0~100）。 */
	S float64 `json:"s"`
	/** L 为明度百分比（0~100）。 */
	L float64 `json:"l"`
	/** A 为不透明度（0.0~1.0）。 */
	A float64 `json:"a"`
}

/**
 * OKLCH 表示 CSS Color Level 4 感知均匀色彩空间分量。
 */
type OKLCH struct {
	/** L 为感知亮度（0.0~1.0）。 */
	L float64 `json:"l"`
	/** C 为色度（>= 0）。 */
	C float64 `json:"c"`
	/** H 为色相角度（0~360）。 */
	H float64 `json:"h"`
	/** A 为不透明度（0.0~1.0）。 */
	A float64 `json:"a"`
}

/**
 * ColorScaleStop 表示 5 级明暗色阶中的单个阶梯色卡（100 / 300 / 500 / 700 / 900）。
 */
type ColorScaleStop struct {
	/** Step 为色阶编号（100 / 300 / 500 / 700 / 900）。 */
	Step int `json:"step"`
	/** Color 为该色阶对应的标准颜色值。 */
	Color ColorValue `json:"color"`
	/** Hex 为该色阶的大写十六进制字符串。 */
	Hex string `json:"hex"`
}

/**
 * ContrastInfo 封装当前色块搭配纯黑（#000000）与纯白（#FFFFFF）文字时的 WCAG 2.1 对比度评估结果。
 */
type ContrastInfo struct {
	/** OnBlack 为色块作为背景、纯黑作为前景文字时的 WCAG 2.1 对比度（1.0~21.0）。 */
	OnBlack float64 `json:"on_black"`
	/** OnWhite 为色块作为背景、纯白作为前景文字时的 WCAG 2.1 对比度（1.0~21.0）。 */
	OnWhite float64 `json:"on_white"`
	/** RecommendedTextHex 为对比度更高的推荐文字色（#000000 或 #FFFFFF）。 */
	RecommendedTextHex string `json:"recommended_text_hex"`
	/** BestRatio 为 OnBlack 与 OnWhite 中的较大值。 */
	BestRatio float64 `json:"best_ratio"`
	/** BlackAA 表示搭配纯黑文字是否满足 WCAG AA 正文标准（>= 4.5:1）。 */
	BlackAA bool `json:"black_aa"`
	/** BlackAAA 表示搭配纯黑文字是否满足 WCAG AAA 增强标准（>= 7.0:1）。 */
	BlackAAA bool `json:"black_aaa"`
	/** BlackAALarge 表示搭配纯黑大号文字是否满足 WCAG AA 标准（>= 3.0:1）。 */
	BlackAALarge bool `json:"black_aa_large"`
	/** WhiteAA 表示搭配纯白文字是否满足 WCAG AA 正文标准（>= 4.5:1）。 */
	WhiteAA bool `json:"white_aa"`
	/** WhiteAAA 表示搭配纯白文字是否满足 WCAG AAA 增强标准（>= 7.0:1）。 */
	WhiteAAA bool `json:"white_aaa"`
	/** WhiteAALarge 表示搭配纯白大号文字是否满足 WCAG AA 标准（>= 3.0:1）。 */
	WhiteAALarge bool `json:"white_aa_large"`
	/** BestLevel 为推荐文字色达到的最高合格等级（AAA / AA / AA Large / Fail）。 */
	BestLevel string `json:"best_level"`
	/** FormattedBestRatio 为面向卡片右上角展示的对比度文本（如 "7.2:1"）。 */
	FormattedBestRatio string `json:"formatted_best_ratio"`
}

/**
 * ColorAnalysis 汇总色值卡片与空格速览所需的完整四格式字符串、5 级色阶与对比度信息。
 */
type ColorAnalysis struct {
	Value    ColorValue       `json:"value"`
	HEX      string           `json:"hex"`
	RGB      string           `json:"rgb"`
	HSL      string           `json:"hsl"`
	OKLCH    string           `json:"oklch"`
	Scale    []ColorScaleStop `json:"scale"`
	Contrast ContrastInfo     `json:"contrast"`
}

var (
	reHexColor  = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	reFuncColor = regexp.MustCompile(`^(?i)(rgba?|hsla?|oklch)\(\s*([^()]+?)\s*\)$`)
)

/**
 * ParseColor 解析单一色值字符串，支持 HEX（3/4/6/8 位）、RGB/RGBA、HSL/HSLA 与 OKLCH 四类标准格式。
 * @param raw 原始色值文本。
 * @returns 规范化的 ColorValue 与可能的解析错误。
 */
func ParseColor(raw string) (ColorValue, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return ColorValue{}, ErrInvalidColor
	}

	if strings.HasPrefix(trimmed, "#") {
		return parseHexColor(trimmed)
	}

	match := reFuncColor.FindStringSubmatch(trimmed)
	if match == nil {
		return ColorValue{}, ErrInvalidColor
	}

	fn := strings.ToLower(match[1])
	body := match[2]
	switch fn {
	case "rgb", "rgba":
		return parseRGBColor(fn, body)
	case "hsl", "hsla":
		return parseHSLColor(fn, body)
	case "oklch":
		return parseOKLCHColor(body)
	default:
		return ColorValue{}, ErrInvalidColor
	}
}

/**
 * InspectColor 解析色值字符串并一次性生成四格式文本、5 级明暗色阶与 WCAG 2.1 黑白字对比度。
 * @param raw 原始色值文本。
 * @returns 完整的色值分析结果。
 */
func InspectColor(raw string) (ColorAnalysis, error) {
	val, err := ParseColor(raw)
	if err != nil {
		return ColorAnalysis{}, err
	}
	return ColorAnalysis{
		Value:    val,
		HEX:      val.Hex(),
		RGB:      val.RGBString(),
		HSL:      val.HSLString(),
		OKLCH:    val.OKLCHString(),
		Scale:    val.GenerateScale(),
		Contrast: val.EvaluateContrast(),
	}, nil
}

/**
 * Hex 返回大写标准十六进制色值（不透明时返回 #RRGGBB，半透明时返回 #RRGGBBAA）。
 * @returns 十六进制色值字符串。
 */
func (c ColorValue) Hex() string {
	alphaByte := uint8(math.Round(clampUnit(c.A) * 255.0))
	if alphaByte == 255 {
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02X%02X%02X%02X", c.R, c.G, c.B, alphaByte)
}

/**
 * RGBString 将颜色格式化为标准 CSS rgb(...) 或 rgba(...) 字符串。
 * @returns RGB/RGBA 格式色值文本。
 */
func (c ColorValue) RGBString() string {
	a := clampUnit(c.A)
	if isOpaque(a) {
		return fmt.Sprintf("rgb(%d, %d, %d)", c.R, c.G, c.B)
	}
	return fmt.Sprintf("rgba(%d, %d, %d, %s)", c.R, c.G, c.B, formatAlpha(a))
}

/**
 * ToHSL 将当前 sRGB 颜色转换为 HSL 分量。
 * @returns 对应的 HSL 结构体。
 */
func (c ColorValue) ToHSL() HSL {
	r := float64(c.R) / 255.0
	g := float64(c.G) / 255.0
	b := float64(c.B) / 255.0

	maxCh := math.Max(r, math.Max(g, b))
	minCh := math.Min(r, math.Min(g, b))
	delta := maxCh - minCh

	l := (maxCh + minCh) / 2.0
	var h, s float64
	if delta > 1e-9 {
		if l < 0.5 {
			s = delta / (maxCh + minCh)
		} else {
			s = delta / (2.0 - maxCh - minCh)
		}
		switch maxCh {
		case r:
			h = (g - b) / delta
			if g < b {
				h += 6.0
			}
		case g:
			h = (b-r)/delta + 2.0
		default:
			h = (r-g)/delta + 4.0
		}
		h *= 60.0
	}

	return HSL{
		H: normalizeHue(h),
		S: clampRange(s*100.0, 0, 100),
		L: clampRange(l*100.0, 0, 100),
		A: clampUnit(c.A),
	}
}

/**
 * HSLString 将颜色格式化为标准 CSS hsl(...) 或 hsla(...) 字符串。
 * @returns HSL/HSLA 格式色值文本。
 */
func (c ColorValue) HSLString() string {
	hsl := c.ToHSL()
	h := int(math.Round(hsl.H)) % 360
	s := int(math.Round(hsl.S))
	l := int(math.Round(hsl.L))
	if isOpaque(hsl.A) {
		return fmt.Sprintf("hsl(%d, %d%%, %d%%)", h, s, l)
	}
	return fmt.Sprintf("hsla(%d, %d%%, %d%%, %s)", h, s, l, formatAlpha(hsl.A))
}

/**
 * ToOKLCH 依据 CSS Color Level 4（Oklab）矩阵将 sRGB 颜色精确转换为 OKLCH 分量。
 * @returns 对应的 OKLCH 结构体。
 */
func (c ColorValue) ToOKLCH() OKLCH {
	lr := srgbToLinear(float64(c.R) / 255.0)
	lg := srgbToLinear(float64(c.G) / 255.0)
	lb := srgbToLinear(float64(c.B) / 255.0)

	l := 0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb
	m := 0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb
	s := 0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb

	lRoot := math.Cbrt(l)
	mRoot := math.Cbrt(m)
	sRoot := math.Cbrt(s)

	okL := 0.2104542553*lRoot + 0.7936177850*mRoot - 0.0040720468*sRoot
	okA := 1.9779984951*lRoot - 2.4285922050*mRoot + 0.4505937099*sRoot
	okB := 0.0259040371*lRoot + 0.7827717662*mRoot - 0.8086757660*sRoot

	chroma := math.Hypot(okA, okB)
	hue := 0.0
	if chroma > 1e-6 {
		hue = normalizeHue(math.Atan2(okB, okA) * 180.0 / math.Pi)
	} else {
		chroma = 0
	}

	return OKLCH{
		L: clampUnit(okL),
		C: chroma,
		H: hue,
		A: clampUnit(c.A),
	}
}

/**
 * OKLCHString 将颜色格式化为标准 CSS oklch(...) 字符串（对齐 DESIGN.md 2.3 节写法）。
 * @returns OKLCH 格式色值文本。
 */
func (c ColorValue) OKLCHString() string {
	ok := c.ToOKLCH()
	h := int(math.Round(ok.H)) % 360
	if isOpaque(ok.A) {
		return fmt.Sprintf("oklch(%.2f %.2f %d)", ok.L, ok.C, h)
	}
	return fmt.Sprintf("oklch(%.2f %.2f %d / %s)", ok.L, ok.C, h, formatAlpha(ok.A))
}

/**
 * FromHSL 将 HSL 分量（H: 0~360, S: 0~100, L: 0~100, A: 0~1）转换为 sRGB ColorValue。
 * @param h 色相角度。
 * @param s 饱和度百分比。
 * @param l 明度百分比。
 * @param a 不透明度。
 * @returns 转换后的 ColorValue。
 */
func FromHSL(h, s, l, a float64) ColorValue {
	hn := normalizeHue(h) / 360.0
	sn := clampUnit(s / 100.0)
	ln := clampUnit(l / 100.0)

	var r, g, b float64
	if sn == 0 {
		r, g, b = ln, ln, ln
	} else {
		var q float64
		if ln < 0.5 {
			q = ln * (1.0 + sn)
		} else {
			q = ln + sn - ln*sn
		}
		p := 2.0*ln - q
		r = hueToRGB(p, q, hn+1.0/3.0)
		g = hueToRGB(p, q, hn)
		b = hueToRGB(p, q, hn-1.0/3.0)
	}

	return ColorValue{
		R:            uint8(math.Round(clampUnit(r) * 255.0)),
		G:            uint8(math.Round(clampUnit(g) * 255.0)),
		B:            uint8(math.Round(clampUnit(b) * 255.0)),
		A:            clampUnit(a),
		SourceFormat: "hsl",
	}
}

/**
 * FromOKLCH 将 OKLCH 分量转换为 sRGB ColorValue；若超出 sRGB 色域则沿固定亮度与色相收缩色度映射回色域内。
 * @param l 感知亮度（0.0~1.0）。
 * @param c 色度（>= 0）。
 * @param h 色相角度（0~360）。
 * @param a 不透明度（0.0~1.0）。
 * @returns 转换后的 ColorValue。
 */
func FromOKLCH(l, c, h, a float64) ColorValue {
	clampedL := clampUnit(l)
	clampedC := math.Max(0, c)
	normH := normalizeHue(h)

	lr, lg, lb := oklchToLinearSRGB(clampedL, clampedC, normH)
	if !inUnitGamut(lr, lg, lb) {
		// 保持感知亮度 L 与色相 H 不变，通过二分收缩色度 C 实现平滑色域映射。
		lo, hi := 0.0, clampedC
		for i := 0; i < 16; i++ {
			mid := (lo + hi) * 0.5
			tr, tg, tb := oklchToLinearSRGB(clampedL, mid, normH)
			if inUnitGamut(tr, tg, tb) {
				lo = mid
			} else {
				hi = mid
			}
		}
		lr, lg, lb = oklchToLinearSRGB(clampedL, lo, normH)
	}

	return ColorValue{
		R:            uint8(math.Round(linearToSRGB(lr) * 255.0)),
		G:            uint8(math.Round(linearToSRGB(lg) * 255.0)),
		B:            uint8(math.Round(linearToSRGB(lb) * 255.0)),
		A:            clampUnit(a),
		SourceFormat: "oklch",
	}
}

/**
 * GenerateScale 基于 OKLCH 感知均匀亮度空间生成 5 级明暗色阶（100 / 300 / 500 / 700 / 900）。
 * 500 级严格保留原始色值，浅阶与深阶平滑过渡并在极值处自动进行色域映射，确保视觉层级自然递进。
 * @returns 长度为 5 的 ColorScaleStop 切片。
 */
func (c ColorValue) GenerateScale() []ColorScaleStop {
	base := c.ToOKLCH()
	baseL := base.L

	// 为极浅或极深输入提供平滑锚点，避免 100 与 900 级色阶塌陷为相同亮度。
	l100 := clampRange(baseL+(0.96-baseL)*0.82, 0.88, 0.98)
	l300 := clampRange(baseL+(0.96-baseL)*0.45, 0.72, 0.92)
	l700 := clampRange(baseL*0.68, 0.24, 0.62)
	l900 := clampRange(baseL*0.36, 0.14, 0.34)

	if baseL >= 0.90 {
		l100 = 0.98
		l300 = 0.94
		l700 = 0.68
		l900 = 0.42
	} else if baseL <= 0.18 {
		l100 = 0.86
		l300 = 0.56
		l700 = math.Max(0.10, baseL*0.65)
		l900 = math.Max(0.04, baseL*0.35)
	}

	makeStop := func(step int, col ColorValue) ColorScaleStop {
		col.A = 1.0
		return ColorScaleStop{
			Step:  step,
			Color: col,
			Hex:   col.Hex(),
		}
	}

	stop100 := FromOKLCH(l100, base.C*0.28, base.H, 1.0)
	stop300 := FromOKLCH(l300, base.C*0.65, base.H, 1.0)
	stop500 := ColorValue{R: c.R, G: c.G, B: c.B, A: 1.0, SourceFormat: c.SourceFormat}
	stop700 := FromOKLCH(l700, base.C*0.88, base.H, 1.0)
	stop900 := FromOKLCH(l900, base.C*0.58, base.H, 1.0)

	return []ColorScaleStop{
		makeStop(100, stop100),
		makeStop(300, stop300),
		makeStop(500, stop500),
		makeStop(700, stop700),
		makeStop(900, stop900),
	}
}

/**
 * EvaluateContrast 依据 WCAG 2.1 规范计算当前色块搭配纯黑（#000000）与纯白（#FFFFFF）文字的对比度。
 * 若当前色值带透明度，先按浅色白色底板合成得到实际可见色块，再复用 theme.ContrastRatio 计算。
 * @returns 包含黑白对比度、推荐文字色与 AA/AAA 合格标识的 ContrastInfo。
 */
func (c ColorValue) EvaluateContrast() ContrastInfo {
	bg := theme.NewRGBA(c.R, c.G, c.B, clampUnit(c.A))
	if bg.A < 1.0 {
		bg = bg.Over(theme.RGB(255, 255, 255))
	}

	onBlack := theme.ContrastRatio(theme.RGB(0, 0, 0), bg)
	onWhite := theme.ContrastRatio(theme.RGB(255, 255, 255), bg)

	recHex := "#000000"
	bestRatio := onBlack
	if onWhite > onBlack {
		recHex = "#FFFFFF"
		bestRatio = onWhite
	}

	bestLevel := "Fail"
	switch {
	case bestRatio >= 7.0:
		bestLevel = "AAA"
	case bestRatio >= 4.5:
		bestLevel = "AA"
	case bestRatio >= 3.0:
		bestLevel = "AA Large"
	}

	return ContrastInfo{
		OnBlack:            roundTo(onBlack, 2),
		OnWhite:            roundTo(onWhite, 2),
		RecommendedTextHex: recHex,
		BestRatio:          roundTo(bestRatio, 2),
		BlackAA:            onBlack >= 4.5,
		BlackAAA:           onBlack >= 7.0,
		BlackAALarge:       onBlack >= 3.0,
		WhiteAA:            onWhite >= 4.5,
		WhiteAAA:           onWhite >= 7.0,
		WhiteAALarge:       onWhite >= 3.0,
		BestLevel:          bestLevel,
		FormattedBestRatio: fmt.Sprintf("%.1f:1", bestRatio),
	}
}

/**
 * parseHexColor 解析 #RGB、#RGBA、#RRGGBB 或 #RRGGBBAA 十六进制色值。
 */
func parseHexColor(trimmed string) (ColorValue, error) {
	if !reHexColor.MatchString(trimmed) {
		return ColorValue{}, ErrInvalidColor
	}
	hexPart := trimmed[1:]
	var r, g, b, a uint64
	var err error

	switch len(hexPart) {
	case 3, 4:
		r, err = strconv.ParseUint(strings.Repeat(hexPart[0:1], 2), 16, 8)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
		g, err = strconv.ParseUint(strings.Repeat(hexPart[1:2], 2), 16, 8)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
		b, err = strconv.ParseUint(strings.Repeat(hexPart[2:3], 2), 16, 8)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
		a = 255
		if len(hexPart) == 4 {
			a, err = strconv.ParseUint(strings.Repeat(hexPart[3:4], 2), 16, 8)
			if err != nil {
				return ColorValue{}, ErrInvalidColor
			}
		}
	case 6, 8:
		r, err = strconv.ParseUint(hexPart[0:2], 16, 8)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
		g, err = strconv.ParseUint(hexPart[2:4], 16, 8)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
		b, err = strconv.ParseUint(hexPart[4:6], 16, 8)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
		a = 255
		if len(hexPart) == 8 {
			a, err = strconv.ParseUint(hexPart[6:8], 16, 8)
			if err != nil {
				return ColorValue{}, ErrInvalidColor
			}
		}
	default:
		return ColorValue{}, ErrInvalidColor
	}

	return ColorValue{
		R:            uint8(r),
		G:            uint8(g),
		B:            uint8(b),
		A:            float64(a) / 255.0,
		SourceFormat: "hex",
	}, nil
}

/**
 * parseRGBColor 解析 CSS rgb(...) 与 rgba(...)（支持逗号与现代空格斜杠语法）。
 */
func parseRGBColor(fn, body string) (ColorValue, error) {
	channels, alphaStr, err := splitCSSColorArgs(body)
	if err != nil || len(channels) != 3 {
		return ColorValue{}, ErrInvalidColor
	}
	r, err := parseRGBChannel(channels[0])
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}
	g, err := parseRGBChannel(channels[1])
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}
	b, err := parseRGBChannel(channels[2])
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}
	alpha := 1.0
	if alphaStr != "" {
		alpha, err = parseAlphaToken(alphaStr)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
	}
	return ColorValue{
		R:            r,
		G:            g,
		B:            b,
		A:            alpha,
		SourceFormat: fn,
	}, nil
}

/**
 * parseHSLColor 解析 CSS hsl(...) 与 hsla(...)（支持逗号与现代空格斜杠语法）。
 */
func parseHSLColor(fn, body string) (ColorValue, error) {
	channels, alphaStr, err := splitCSSColorArgs(body)
	if err != nil || len(channels) != 3 {
		return ColorValue{}, ErrInvalidColor
	}
	h, err := parseAngleToken(channels[0])
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}
	s, err := parsePercentToken(channels[1], true)
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}
	l, err := parsePercentToken(channels[2], true)
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}
	alpha := 1.0
	if alphaStr != "" {
		alpha, err = parseAlphaToken(alphaStr)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
	}
	out := FromHSL(h, s, l, alpha)
	out.SourceFormat = fn
	return out, nil
}

/**
 * parseOKLCHColor 解析 CSS oklch(L C H [/ A]) 颜色表达式。
 */
func parseOKLCHColor(body string) (ColorValue, error) {
	channels, alphaStr, err := splitCSSColorArgs(body)
	if err != nil || len(channels) != 3 {
		return ColorValue{}, ErrInvalidColor
	}

	lVal, err := parseUnitOrPercent(channels[0])
	if err != nil || lVal < 0 || lVal > 1 {
		return ColorValue{}, ErrInvalidColor
	}

	var cVal float64
	if strings.HasSuffix(channels[1], "%") {
		pct, pErr := parsePercentToken(channels[1], true)
		if pErr != nil || pct < 0 {
			return ColorValue{}, ErrInvalidColor
		}
		// CSS Color 4 约定 oklch 色度 100% 对应 0.4。
		cVal = (pct / 100.0) * 0.4
	} else {
		cVal, err = strconv.ParseFloat(channels[1], 64)
		if err != nil || math.IsNaN(cVal) || math.IsInf(cVal, 0) || cVal < 0 || cVal > 0.6 {
			return ColorValue{}, ErrInvalidColor
		}
	}

	hVal, err := parseAngleToken(channels[2])
	if err != nil {
		return ColorValue{}, ErrInvalidColor
	}

	alpha := 1.0
	if alphaStr != "" {
		alpha, err = parseAlphaToken(alphaStr)
		if err != nil {
			return ColorValue{}, ErrInvalidColor
		}
	}

	out := FromOKLCH(lVal, cVal, hVal, alpha)
	out.SourceFormat = "oklch"
	return out, nil
}

/**
 * splitCSSColorArgs 拆解传统逗号分隔或现代空格加斜杠分隔的 CSS 颜色函数参数。
 */
func splitCSSColorArgs(body string) (channels []string, alpha string, err error) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return nil, "", ErrInvalidColor
	}

	if strings.Contains(trimmed, ",") {
		if strings.Contains(trimmed, "/") {
			return nil, "", ErrInvalidColor
		}
		parts := strings.Split(trimmed, ",")
		if len(parts) != 3 && len(parts) != 4 {
			return nil, "", ErrInvalidColor
		}
		cleaned := make([]string, 0, len(parts))
		for _, p := range parts {
			t := strings.TrimSpace(p)
			if t == "" {
				return nil, "", ErrInvalidColor
			}
			cleaned = append(cleaned, t)
		}
		if len(cleaned) == 4 {
			return cleaned[:3], cleaned[3], nil
		}
		return cleaned, "", nil
	}

	if strings.Contains(trimmed, "/") {
		halves := strings.Split(trimmed, "/")
		if len(halves) != 2 {
			return nil, "", ErrInvalidColor
		}
		chFields := strings.Fields(halves[0])
		aFields := strings.Fields(halves[1])
		if len(chFields) != 3 || len(aFields) != 1 {
			return nil, "", ErrInvalidColor
		}
		return chFields, aFields[0], nil
	}

	fields := strings.Fields(trimmed)
	if len(fields) != 3 {
		return nil, "", ErrInvalidColor
	}
	return fields, "", nil
}

/**
 * parseRGBChannel 解析 0~255 数值或 0%~100% 百分比格式的单个 RGB 通道。
 */
func parseRGBChannel(token string) (uint8, error) {
	if strings.HasSuffix(token, "%") {
		pct, err := parsePercentToken(token, true)
		if err != nil {
			return 0, err
		}
		return uint8(math.Round((pct / 100.0) * 255.0)), nil
	}
	v, err := strconv.ParseFloat(token, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 255 {
		return 0, ErrInvalidColor
	}
	return uint8(math.Round(v)), nil
}

/**
 * parseAlphaToken 解析 0~1 小数或 0%~100% 百分比格式的不透明度。
 */
func parseAlphaToken(token string) (float64, error) {
	v, err := parseUnitOrPercent(token)
	if err != nil || v < 0 || v > 1 {
		return 0, ErrInvalidColor
	}
	return v, nil
}

/**
 * parseUnitOrPercent 解析 0~1 浮点或 0%~100% 百分比并统一归一化到 [0, 1]。
 */
func parseUnitOrPercent(token string) (float64, error) {
	if strings.HasSuffix(token, "%") {
		pct, err := parsePercentToken(token, true)
		if err != nil {
			return 0, err
		}
		return pct / 100.0, nil
	}
	v, err := strconv.ParseFloat(token, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, ErrInvalidColor
	}
	return v, nil
}

/**
 * parsePercentToken 解析带 % 后缀的数值并校验 [0, 100] 区间。
 */
func parsePercentToken(token string, requireSuffix bool) (float64, error) {
	if requireSuffix && !strings.HasSuffix(token, "%") {
		return 0, ErrInvalidColor
	}
	numStr := strings.TrimSuffix(token, "%")
	v, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return 0, ErrInvalidColor
	}
	return v, nil
}

/**
 * parseAngleToken 解析角度值（支持无单位度、deg、rad、grad、turn）。
 */
func parseAngleToken(token string) (float64, error) {
	lower := strings.ToLower(strings.TrimSpace(token))
	scale := 1.0
	switch {
	case strings.HasSuffix(lower, "deg"):
		lower = strings.TrimSuffix(lower, "deg")
	case strings.HasSuffix(lower, "grad"):
		lower = strings.TrimSuffix(lower, "grad")
		scale = 0.9
	case strings.HasSuffix(lower, "rad"):
		lower = strings.TrimSuffix(lower, "rad")
		scale = 180.0 / math.Pi
	case strings.HasSuffix(lower, "turn"):
		lower = strings.TrimSuffix(lower, "turn")
		scale = 360.0
	}
	v, err := strconv.ParseFloat(lower, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, ErrInvalidColor
	}
	return normalizeHue(v * scale), nil
}

/**
 * oklchToLinearSRGB 将 OKLCH 转换为线性 sRGB 三通道（不执行边界截断以便色域检测）。
 */
func oklchToLinearSRGB(l, c, hDeg float64) (float64, float64, float64) {
	hRad := hDeg * math.Pi / 180.0
	okA := c * math.Cos(hRad)
	okB := c * math.Sin(hRad)

	lRoot := l + 0.3963377774*okA + 0.2158037573*okB
	mRoot := l - 0.1055613458*okA - 0.0638541728*okB
	sRoot := l - 0.0894841775*okA - 1.2914855480*okB

	lLin := lRoot * lRoot * lRoot
	mLin := mRoot * mRoot * mRoot
	sLin := sRoot * sRoot * sRoot

	r := +4.0767416621*lLin - 3.3077115913*mLin + 0.2309699292*sLin
	g := -1.2684380046*lLin + 2.6097574011*mLin - 0.3413193965*sLin
	b := -0.0041960863*lLin - 0.7034186147*mLin + 1.7076147010*sLin
	return r, g, b
}

/**
 * inUnitGamut 判断线性 sRGB 三个通道是否均落在 [0, 1] 合法色域内（含微小浮点容差）。
 */
func inUnitGamut(r, g, b float64) bool {
	const eps = 1e-6
	return r >= -eps && r <= 1+eps && g >= -eps && g <= 1+eps && b >= -eps && b <= 1+eps
}

/**
 * srgbToLinear 将归一化 sRGB 通道转换为线性光强度。
 */
func srgbToLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

/**
 * linearToSRGB 将线性光强度转换回归一化 sRGB 通道并钳制到 [0, 1]。
 */
func linearToSRGB(c float64) float64 {
	clamped := clampUnit(c)
	if clamped <= 0.0031308 {
		return 12.92 * clamped
	}
	return clampUnit(1.055*math.Pow(clamped, 1.0/2.4) - 0.055)
}

/**
 * hueToRGB 是 HSL 转 RGB 的标准分段辅助函数。
 */
func hueToRGB(p, q, t float64) float64 {
	if t < 0 {
		t += 1
	}
	if t > 1 {
		t -= 1
	}
	switch {
	case t < 1.0/6.0:
		return p + (q-p)*6.0*t
	case t < 0.5:
		return q
	case t < 2.0/3.0:
		return p + (q-p)*(2.0/3.0-t)*6.0
	default:
		return p
	}
}

/**
 * normalizeHue 将任意角度规范化到 [0, 360) 区间。
 */
func normalizeHue(h float64) float64 {
	m := math.Mod(h, 360.0)
	if m < 0 {
		m += 360.0
	}
	if m >= 360.0 || math.Abs(m) < 1e-9 {
		return 0
	}
	return m
}

/**
 * clampUnit 将浮点值钳制到 [0, 1]。
 */
func clampUnit(v float64) float64 {
	return clampRange(v, 0, 1)
}

/**
 * clampRange 将浮点值钳制到 [minV, maxV]。
 */
func clampRange(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

/**
 * isOpaque 判断不透明度是否可视为完全不透明。
 */
func isOpaque(a float64) bool {
	return a >= 0.999
}

/**
 * formatAlpha 将不透明度格式化为最多两位小数的精简数字字符串。
 */
func formatAlpha(a float64) string {
	s := fmt.Sprintf("%.2f", clampUnit(a))
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" {
		return "0"
	}
	return s
}

/**
 * roundTo 将浮点值按指定小数位四舍五入。
 */
func roundTo(v float64, decimals int) float64 {
	pow := math.Pow(10, float64(decimals))
	return math.Round(v*pow) / pow
}
