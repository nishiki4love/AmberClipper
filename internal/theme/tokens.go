package theme

/**
 * TextStyle 定义 DESIGN.md 第 3 节中的单个排版层级规格。
 */
type TextStyle struct {
	FontFamily    string
	FontSize      float32
	FontWeight    int
	LineHeight    float32
	LetterSpacing float32
}

/**
 * TypographyTokens 聚合全部排版字阶与字体栈定义。
 */
type TypographyTokens struct {
	SansStack string
	MonoStack string
	DisplayMD TextStyle
	TitleLG   TextStyle
	TitleMD   TextStyle
	BodyMD    TextStyle
	BodySM    TextStyle
	LabelMD   TextStyle
	LabelSM   TextStyle
	MonoSM    TextStyle
	MonoXS    TextStyle
}

/**
 * SpacingTokens 聚合 DESIGN.md 第 4.3 节定义的内外间距常数（单位 px）。
 */
type SpacingTokens struct {
	GutterXS     float32
	GutterSM     float32
	GutterMD     float32
	GutterLG     float32
	GutterXL     float32
	PanelPad     float32
	CardPad      float32
	CardGap      float32
	DualStackGap float32
}

/**
 * RadiusTokens 聚合 DESIGN.md 第 4.3 节定义的圆角阶梯常数（单位 px）。
 */
type RadiusTokens struct {
	XS      float32
	SM      float32
	Default float32
	MD      float32
	LG      float32
	XL      float32
	Full    float32
}

/**
 * BlurTokens 定义顶部菜单栏、窄搜滤胶囊条与主毛玻璃面板的模糊半径（单位 px）。
 */
type BlurTokens struct {
	MenuBar float32
	Capsule float32
	Panel   float32
}

/**
 * LayoutTokens 定义居中悬浮、底坞画廊、侧边抽屉与速览弹窗的标准尺寸（单位 px）。
 */
type LayoutTokens struct {
	MenuBarHeight       float32
	CapsuleWidth        float32
	CenterPanelWidth    float32
	CenterCardHeight    float32
	DockGalleryWidth    float32
	DockGalleryCardHigh float32
	DockBottomMargin    float32
	DrawerWidth         float32
	QuickLookWidth      float32
	MotionStateChangeMS int
}

const (
	/** MetaSeparator 为 DESIGN.md 强制要求的轻量次级元信息中点分隔符。 */
	MetaSeparator = " · "
	/** MinContrastAA 为 DESIGN.md 2.4 节规定的文字最低 WCAG AA 对比度阈值。 */
	MinContrastAA = 4.5
)

var (
	/** DefaultTypography 完整映射 DESIGN.md 第 3 节排版字阶。 */
	DefaultTypography = TypographyTokens{
		SansStack: "'Instrument Sans', -apple-system, BlinkMacSystemFont, \"PingFang SC\", \"Hiragino Sans GB\", \"Microsoft YaHei\", sans-serif",
		MonoStack: "'Spline Sans Mono', ui-monospace, SFMono-Regular, Menlo, monospace",
		DisplayMD: TextStyle{FontFamily: "Wix Madefor Display", FontSize: 22, FontWeight: 700, LineHeight: 28, LetterSpacing: -0.3},
		TitleLG:   TextStyle{FontFamily: "Wix Madefor Display", FontSize: 16, FontWeight: 600, LineHeight: 22, LetterSpacing: -0.1},
		TitleMD:   TextStyle{FontFamily: "Instrument Sans", FontSize: 14, FontWeight: 600, LineHeight: 20, LetterSpacing: 0},
		BodyMD:    TextStyle{FontFamily: "Instrument Sans", FontSize: 13, FontWeight: 400, LineHeight: 19, LetterSpacing: 0},
		BodySM:    TextStyle{FontFamily: "Instrument Sans", FontSize: 12, FontWeight: 400, LineHeight: 17, LetterSpacing: 0},
		LabelMD:   TextStyle{FontFamily: "Instrument Sans", FontSize: 12, FontWeight: 500, LineHeight: 16, LetterSpacing: 0},
		LabelSM:   TextStyle{FontFamily: "Instrument Sans", FontSize: 12, FontWeight: 500, LineHeight: 14, LetterSpacing: 0},
		MonoSM:    TextStyle{FontFamily: "Spline Sans Mono", FontSize: 12, FontWeight: 500, LineHeight: 15, LetterSpacing: 0},
		MonoXS:    TextStyle{FontFamily: "Spline Sans Mono", FontSize: 12, FontWeight: 500, LineHeight: 14, LetterSpacing: 0},
	}

	/** DefaultSpacing 完整映射 DESIGN.md 第 4.1 与 4.3 节间距体系。 */
	DefaultSpacing = SpacingTokens{
		GutterXS:     4,
		GutterSM:     8,
		GutterMD:     12,
		GutterLG:     16,
		GutterXL:     24,
		PanelPad:     20,
		CardPad:      14,
		CardGap:      14,
		DualStackGap: 14,
	}

	/** DefaultRadius 完整映射 DESIGN.md 第 4.3 节圆角阶梯。 */
	DefaultRadius = RadiusTokens{
		XS:      4,
		SM:      6,
		Default: 8,
		MD:      12,
		LG:      16,
		XL:      20,
		Full:    9999,
	}

	/** DefaultBlur 完整映射 DESIGN.md 第 2.2 节毛玻璃模糊阶梯。 */
	DefaultBlur = BlurTokens{
		MenuBar: 24,
		Capsule: 40,
		Panel:   64,
	}

	/** DefaultLayout 完整映射 DESIGN.md 第 4 节双件悬浮与三态布局尺寸。 */
	DefaultLayout = LayoutTokens{
		MenuBarHeight:       28,
		CapsuleWidth:        820,
		CenterPanelWidth:    920,
		CenterCardHeight:    232,
		DockGalleryWidth:    1200,
		DockGalleryCardHigh: 286,
		DockBottomMargin:    28,
		DrawerWidth:         380,
		QuickLookWidth:      640,
		MotionStateChangeMS: 100,
	}
)
