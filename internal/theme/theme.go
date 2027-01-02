package theme

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * Theme 完整封装 AmberClipper 无边框扁平毛玻璃设计系统的语义化 Token。
 * UI 组件必须统一读取本结构体字段，禁止在视图代码中硬编码任何单一主题色值。
 */
type Theme struct {
	ID   string
	Name string
	Pack domain.ThemePack
	Dark bool

	/** Background 为系统底层降级实底色，也用作对比度验收的基准底色。 */
	Background RGBA
	/** MenuBarGlass 为顶部状态栏毛玻璃底色（blur 24px）。 */
	MenuBarGlass RGBA
	/** CapsuleGlass 为上方独立窄搜滤胶囊条毛玻璃底色（blur 40px）。 */
	CapsuleGlass RGBA
	/** PanelGlass 为主悬浮毛玻璃面板底色（blur 64px）。 */
	PanelGlass RGBA
	/** CardDefault 为卡片默认无边框半透明底色。 */
	CardDefault RGBA
	/** CardHover 为卡片悬停时的半透明底色。 */
	CardHover RGBA
	/** FocusedCardBg 为 1 号聚焦卡片的主题微光半透明底色。 */
	FocusedCardBg RGBA
	/** InsetBg 为代码、链接与凭证等内嵌内容的微沉降扁平底色。 */
	InsetBg RGBA
	/** IconHoverBg 为胶囊动作图标与轻文字按钮悬停时的极低透明度圆底。 */
	IconHoverBg RGBA
	/** ShadowColor 为主悬浮面板的极轻环境漫反射阴影色。 */
	ShadowColor RGBA
	/** CapsuleShadowColor 为上方独立搜滤胶囊条的极轻环境漫反射阴影色。 */
	CapsuleShadowColor RGBA

	/** TextPrimary 为标题与正文主文本色。 */
	TextPrimary RGBA
	/** TextSecondary 为次级元信息与来源说明文本色。 */
	TextSecondary RGBA
	/** TextSubtle 为弱提示文本色，经对比度校准确保在毛玻璃与聚焦卡片上同样 >= 4.5:1。 */
	TextSubtle RGBA

	/** AccentText 为用于激活文字、快捷键高亮与主焦点标识的文字色。 */
	AccentText RGBA
	/** AccentSwatch 为用于主色块、样本色卡与聚焦标识的实体焦点色。 */
	AccentSwatch RGBA
	/** AccentSwatchText 为放置在 AccentSwatch 主色块之上的高对比度文字色。 */
	AccentSwatchText RGBA
	/** AccentSwatchOKLCH 为主色块对应的 OKLCH 展示文本。 */
	AccentSwatchOKLCH string
	/** Scale 为主题 5 级明暗色阶（100 / 300 / 500 / 700 / 900）。 */
	Scale [5]RGBA

	/** StatusSuccess 表示对比度合格与成功状态色（绿）。 */
	StatusSuccess RGBA
	/** StatusInfo 表示网页链接与代码函数标识色（蓝或主题复用色）。 */
	StatusInfo RGBA
	/** StatusDanger 表示敏感凭证销毁倒计时与危险提示色（红）。 */
	StatusDanger RGBA
	/** StatusKeyword 表示代码语法关键词高亮色（紫）。 */
	StatusKeyword RGBA
	/** DiffAddBg 表示文本工坊差异对比新增行的低饱和半透明语义底色。 */
	DiffAddBg RGBA
	/** DiffDelBg 表示文本工坊差异对比移除行的低饱和半透明语义底色。 */
	DiffDelBg RGBA
	/** SelectionRingBg 表示图片划词等选区辅助标识的低饱和微光强调底色，不用于承载文字。 */
	SelectionRingBg RGBA
	/**
	 * MultiSelectBg 叠加在卡片底色上标识多选。卡片内有元信息、成功与危险等全部语义文字，
	 * 因此取明度接近卡片、只偏移色相的色阶，保证每种文字仍 >= 4.5:1。
	 */
	MultiSelectBg RGBA

	Typography TypographyTokens
	Spacing    SpacingTokens
	Radius     RadiusTokens
	Blur       BlurTokens
	Layout     LayoutTokens
}

/**
 * WarmJadeAmber 为浅色默认品牌主题：暖玉琥珀（Warm Jade Amber）。
 * 弱文本色在 DESIGN.md 基准暖灰 #78716C 上微调至 #756E69，以确保在 1 号聚焦微光卡片上同样满足 >= 4.5:1 对比度。
 */
var WarmJadeAmber = Theme{
	ID:                 "warm_jade_amber",
	Name:               "暖玉琥珀",
	Pack:               domain.ThemePackAmber,
	Dark:               false,
	Background:         MustHex("#FAF8F4"),
	MenuBarGlass:       NewRGBA(255, 255, 255, 0.32),
	CapsuleGlass:       NewRGBA(255, 255, 255, 0.65),
	PanelGlass:         NewRGBA(255, 255, 255, 0.60),
	CardDefault:        NewRGBA(255, 255, 255, 0.65),
	CardHover:          NewRGBA(255, 255, 255, 0.76),
	FocusedCardBg:      MustHex("#FBF5EA").WithAlpha(0.85),
	InsetBg:            MustHex("#FAF8F4").WithAlpha(0.85),
	IconHoverBg:        NewRGBA(255, 255, 255, 0.60),
	ShadowColor:        NewRGBA(31, 29, 26, 0.09),
	CapsuleShadowColor: NewRGBA(31, 29, 26, 0.08),
	TextPrimary:        MustHex("#1F1D1A"),
	TextSecondary:      MustHex("#57534E"),
	TextSubtle:         MustHex("#756E69"),
	AccentText:         MustHex("#855410"),
	AccentSwatch:       MustHex("#C98A2C"),
	AccentSwatchText:   MustHex("#2C1D08"),
	AccentSwatchOKLCH:  "oklch(0.67 0.13 72)",
	Scale: [5]RGBA{
		MustHex("#FBF5EA"),
		MustHex("#E6CB9A"),
		MustHex("#C98A2C"),
		MustHex("#855410"),
		MustHex("#2C1D08"),
	},
	StatusSuccess:   MustHex("#15803D"),
	StatusInfo:      MustHex("#0369A1"),
	StatusDanger:    MustHex("#B91C1C"),
	StatusKeyword:   MustHex("#6D28D9"),
	DiffAddBg:       MustHex("#DCFCE7").WithAlpha(0.55),
	DiffDelBg:       MustHex("#FEF2F2").WithAlpha(0.65),
	SelectionRingBg: MustHex("#C98A2C").WithAlpha(0.22),
	MultiSelectBg:   MustHex("#E6CB9A").WithAlpha(0.18),
	Typography:      DefaultTypography,
	Spacing:         DefaultSpacing,
	Radius:          DefaultRadius,
	Blur:            DefaultBlur,
	Layout:          DefaultLayout,
}

/**
 * SmokedAmber 为深色默认品牌主题：烟熏琥珀（Smoked Amber）。
 * 弱文本色使用经 WCAG 2.1 校准的 #8D96A5，在深岩灰玻璃、悬停卡片与 1 号聚焦卡片上均满足 >= 4.5:1。
 */
var SmokedAmber = Theme{
	ID:                 "smoked_amber",
	Name:               "烟熏琥珀",
	Pack:               domain.ThemePackAmber,
	Dark:               true,
	Background:         MustHex("#14171E"),
	MenuBarGlass:       NewRGBA(0, 0, 0, 0.30),
	CapsuleGlass:       NewRGBA(20, 23, 30, 0.78),
	PanelGlass:         NewRGBA(20, 23, 30, 0.76),
	CardDefault:        NewRGBA(255, 255, 255, 0.06),
	CardHover:          NewRGBA(255, 255, 255, 0.09),
	FocusedCardBg:      MustHex("#D6AC63").WithAlpha(0.12),
	InsetBg:            NewRGBA(0, 0, 0, 0.25),
	IconHoverBg:        NewRGBA(255, 255, 255, 0.10),
	ShadowColor:        NewRGBA(0, 0, 0, 0.48),
	CapsuleShadowColor: NewRGBA(0, 0, 0, 0.42),
	TextPrimary:        MustHex("#F3F4F6"),
	TextSecondary:      MustHex("#9CA3AF"),
	TextSubtle:         MustHex("#8D96A5"),
	AccentText:         MustHex("#D6AC63"),
	AccentSwatch:       MustHex("#C98A2C"),
	AccentSwatchText:   MustHex("#2C1D08"),
	AccentSwatchOKLCH:  "oklch(0.67 0.13 72)",
	Scale: [5]RGBA{
		MustHex("#F3E4C8"),
		MustHex("#E6CB9A"),
		MustHex("#D6AC63"),
		MustHex("#C98A2C"),
		MustHex("#855410"),
	},
	StatusSuccess:   MustHex("#4ADE80"),
	StatusInfo:      MustHex("#60A5FA"),
	StatusDanger:    MustHex("#F87171"),
	StatusKeyword:   MustHex("#A78BFA"),
	DiffAddBg:       MustHex("#15803D").WithAlpha(0.22),
	DiffDelBg:       MustHex("#B91C1C").WithAlpha(0.22),
	SelectionRingBg: MustHex("#D6AC63").WithAlpha(0.24),
	MultiSelectBg:   MustHex("#5E3B0A").WithAlpha(0.32),
	Typography:      DefaultTypography,
	Spacing:         DefaultSpacing,
	Radius:          DefaultRadius,
	Blur:            DefaultBlur,
	Layout:          DefaultLayout,
}

/**
 * IceMistIndigo 为浅色可选主题色包：冰雾静蓝（Ice Mist Indigo）。
 * 链接与信息色按 DESIGN.md 2.4 节复用冰海靛蓝 #244B70。
 */
var IceMistIndigo = Theme{
	ID:                 "ice_mist_indigo",
	Name:               "冰雾静蓝",
	Pack:               domain.ThemePackCool,
	Dark:               false,
	Background:         MustHex("#F7F9FC"),
	MenuBarGlass:       NewRGBA(255, 255, 255, 0.32),
	CapsuleGlass:       NewRGBA(255, 255, 255, 0.70),
	PanelGlass:         NewRGBA(255, 255, 255, 0.68),
	CardDefault:        NewRGBA(255, 255, 255, 0.65),
	CardHover:          NewRGBA(255, 255, 255, 0.78),
	FocusedCardBg:      MustHex("#EDF4FA").WithAlpha(0.85),
	InsetBg:            MustHex("#F7F9FC").WithAlpha(0.90),
	IconHoverBg:        NewRGBA(255, 255, 255, 0.60),
	ShadowColor:        NewRGBA(16, 37, 58, 0.10),
	CapsuleShadowColor: NewRGBA(16, 37, 58, 0.08),
	TextPrimary:        MustHex("#111827"),
	TextSecondary:      MustHex("#4B5563"),
	TextSubtle:         MustHex("#666D7A"),
	AccentText:         MustHex("#244B70"),
	AccentSwatch:       MustHex("#3B6E9C"),
	AccentSwatchText:   MustHex("#FFFFFF"),
	AccentSwatchOKLCH:  "oklch(0.53 0.09 245)",
	Scale: [5]RGBA{
		MustHex("#EDF4FA"),
		MustHex("#ACCBE6"),
		MustHex("#3B6E9C"),
		MustHex("#244B70"),
		MustHex("#10253A"),
	},
	StatusSuccess:   MustHex("#15803D"),
	StatusInfo:      MustHex("#244B70"),
	StatusDanger:    MustHex("#B91C1C"),
	StatusKeyword:   MustHex("#6D28D9"),
	DiffAddBg:       MustHex("#DCFCE7").WithAlpha(0.55),
	DiffDelBg:       MustHex("#FEF2F2").WithAlpha(0.65),
	SelectionRingBg: MustHex("#3B6E9C").WithAlpha(0.20),
	MultiSelectBg:   MustHex("#ACCBE6").WithAlpha(0.16),
	Typography:      DefaultTypography,
	Spacing:         DefaultSpacing,
	Radius:          DefaultRadius,
	Blur:            DefaultBlur,
	Layout:          DefaultLayout,
}

/**
 * PineInkSage 为深色可选主题色包：松墨青灰（Pine Ink Sage）。
 * 链接与信息色按 DESIGN.md 2.4 节复用鼠尾草浅苔玉 #9BB8A8。
 */
var PineInkSage = Theme{
	ID:                 "pine_ink_sage",
	Name:               "松墨青灰",
	Pack:               domain.ThemePackCool,
	Dark:               true,
	Background:         MustHex("#131B18"),
	MenuBarGlass:       NewRGBA(0, 0, 0, 0.30),
	CapsuleGlass:       NewRGBA(19, 27, 24, 0.78),
	PanelGlass:         NewRGBA(19, 27, 24, 0.78),
	CardDefault:        NewRGBA(255, 255, 255, 0.06),
	CardHover:          NewRGBA(255, 255, 255, 0.09),
	FocusedCardBg:      MustHex("#7DA38E").WithAlpha(0.12),
	InsetBg:            NewRGBA(0, 0, 0, 0.25),
	IconHoverBg:        NewRGBA(255, 255, 255, 0.10),
	ShadowColor:        NewRGBA(0, 0, 0, 0.48),
	CapsuleShadowColor: NewRGBA(0, 0, 0, 0.42),
	TextPrimary:        MustHex("#ECF2EF"),
	TextSecondary:      MustHex("#A3B3AC"),
	TextSubtle:         MustHex("#859A90"),
	AccentText:         MustHex("#9BB8A8"),
	AccentSwatch:       MustHex("#7DA38E"),
	AccentSwatchText:   MustHex("#1A2921"),
	AccentSwatchOKLCH:  "oklch(0.68 0.05 158)",
	Scale: [5]RGBA{
		MustHex("#C5D7CD"),
		MustHex("#9BB8A8"),
		MustHex("#7DA38E"),
		MustHex("#5E8771"),
		MustHex("#3B5949"),
	},
	StatusSuccess:   MustHex("#4ADE80"),
	StatusInfo:      MustHex("#9BB8A8"),
	StatusDanger:    MustHex("#F87171"),
	StatusKeyword:   MustHex("#A78BFA"),
	DiffAddBg:       MustHex("#15803D").WithAlpha(0.22),
	DiffDelBg:       MustHex("#B91C1C").WithAlpha(0.22),
	SelectionRingBg: MustHex("#7DA38E").WithAlpha(0.24),
	MultiSelectBg:   MustHex("#3B5949").WithAlpha(0.15),
	Typography:      DefaultTypography,
	Spacing:         DefaultSpacing,
	Radius:          DefaultRadius,
	Blur:            DefaultBlur,
	Layout:          DefaultLayout,
}

/**
 * AllThemes 按偏好设置色卡预览顺序返回全部四套主题定义。
 */
func AllThemes() []Theme {
	return []Theme{
		WarmJadeAmber,
		SmokedAmber,
		IceMistIndigo,
		PineInkSage,
	}
}

/**
 * Resolve 根据用户所选主题色包、外观模式与当前系统深浅色状态解析最终主题 Token。
 */
func Resolve(pack domain.ThemePack, mode domain.AppearanceMode, systemDark bool) Theme {
	isDark := systemDark
	switch mode {
	case domain.AppearanceModeLight:
		isDark = false
	case domain.AppearanceModeDark:
		isDark = true
	}

	switch pack {
	case domain.ThemePackCool:
		if isDark {
			return PineInkSage
		}
		return IceMistIndigo
	default:
		if isDark {
			return SmokedAmber
		}
		return WarmJadeAmber
	}
}

/**
 * ApplyPanelOpacity 根据用户配置的面板不透明度百分比（50~100）按比例缩放毛玻璃面板与胶囊条透明度。
 */
func (t Theme) ApplyPanelOpacity(opacityPercent int) Theme {
	if opacityPercent < domain.MinPanelOpacity {
		opacityPercent = domain.MinPanelOpacity
	} else if opacityPercent > domain.MaxPanelOpacity {
		opacityPercent = domain.MaxPanelOpacity
	}
	factor := float64(opacityPercent) / float64(domain.MaxPanelOpacity)
	out := t
	out.PanelGlass = t.PanelGlass.WithAlpha(clamp01(t.PanelGlass.A * factor))
	out.CapsuleGlass = t.CapsuleGlass.WithAlpha(clamp01(t.CapsuleGlass.A * factor))
	return out
}

/**
 * VibrancyKind 返回当前主题对应的 macOS 原生 NSVisualEffectView 材质枚举。
 * 浅色主题采用高通透 Popover 材质，深色主题采用沉静 HUD 材质。
 * @returns 对应的 mygo.Vibrancy 枚举值。
 */
func (t Theme) VibrancyKind() mygo.Vibrancy {
	if t.Dark {
		return mygo.VibrancyHUD
	}
	return mygo.VibrancyPopover
}

/**
 * ToUITheme 将当前语义主题映射为 MyGo 原生 UI 引擎使用的 *ui.Theme。
 * 遵循彻底无边框视觉红线，将内建控件边框统一设为透明。
 */
func (t Theme) ToUITheme() *ui.Theme {
	var base *ui.Theme
	if t.Dark {
		base = ui.DarkTheme()
	} else {
		base = ui.LightTheme()
	}
	copied := *base
	copied.Dark = t.Dark
	copied.Background = t.PanelGlass.ToStyleColor()
	copied.Surface = t.CardDefault.ToStyleColor()
	copied.SurfaceHover = t.IconHoverBg.ToStyleColor()
	copied.SurfacePressed = t.FocusedCardBg.ToStyleColor()
	copied.Border = style.Transparent
	copied.BorderStrong = style.Transparent
	copied.Text = t.TextPrimary.ToStyleColor()
	copied.TextMuted = t.TextSecondary.ToStyleColor()
	copied.Accent = t.AccentSwatch.ToStyleColor()
	copied.AccentHover = t.Scale[3].ToStyleColor()
	copied.AccentPressed = t.Scale[4].ToStyleColor()
	copied.AccentText = t.AccentSwatchText.ToStyleColor()
	copied.Danger = t.StatusDanger.ToStyleColor()
	copied.Success = t.StatusSuccess.ToStyleColor()
	copied.Selection = t.FocusedCardBg.ToStyleColor()
	copied.Focus = t.AccentSwatch.WithAlpha(0.35).ToStyleColor()
	thumbAlpha := 0.16
	hoverAlpha := 0.32
	activeAlpha := 0.48
	if t.Dark {
		thumbAlpha = 0.20
		hoverAlpha = 0.38
		activeAlpha = 0.52
	}
	thumbColor := t.TextSecondary.WithAlpha(thumbAlpha).ToStyleColor()
	hoverColor := t.TextSecondary.WithAlpha(hoverAlpha).ToStyleColor()
	activeColor := t.TextSecondary.WithAlpha(activeAlpha).ToStyleColor()
	copied.ScrollbarWidth = 4
	copied.Scrollbar = thumbColor
	copied.ScrollbarStyle = ui.ScrollbarStyle{
		TrackWidth: 8,
		ThumbWidth: 4,
		Radius:     2,
		MinLength:  28,
		Thumb:      thumbColor,
		Hover:      hoverColor,
		Active:     activeColor,
	}
	copied.MenuHighlight = t.FocusedCardBg.ToStyleColor()
	copied.MenuHighlightText = t.TextPrimary.ToStyleColor()
	copied.Radius = t.Radius.Default
	copied.FontSize = t.Typography.BodyMD.FontSize
	copied.Spacing = t.Spacing.GutterXS
	return &copied
}
