package theme

import "strings"

/**
 * 截图本地美化预设唯一标识常量，与 domain.BeautifySettings.PresetID 保持一致。
 */
const (
	/** BeautifyPresetWarmAmber 表示浅暖玉琥珀渐变预设。 */
	BeautifyPresetWarmAmber = "warm_amber"
	/** BeautifyPresetIceMist 表示冷调冰雾浅蓝渐变预设。 */
	BeautifyPresetIceMist = "ice_mist"
	/** BeautifyPresetSmokedSlate 表示沉静烟熏岩灰暗色渐变预设。 */
	BeautifyPresetSmokedSlate = "smoked_slate"
	/** BeautifyPresetPurePaper 表示极简素纸纯色留白预设。 */
	BeautifyPresetPurePaper = "pure_paper"
)

/**
 * BeautifyPreset 描述本地截图美化的一套背景与自然投影预设。
 * 供截图画布美化渲染管线与工具栏微缩色卡共用，避免色值散落硬编码。
 */
type BeautifyPreset struct {
	/** ID 为持久化预设标识（warm_amber / ice_mist / smoked_slate / pure_paper）。 */
	ID string
	/** Name 为界面展示的简体中文预设名称。 */
	Name string
	/** StartColor 为背景渐变起点色（纯色模式即为整底色）。 */
	StartColor RGBA
	/** EndColor 为背景渐变终点色。 */
	EndColor RGBA
	/** Gradient 指示背景是否启用线性渐变，false 时为纯色背景。 */
	Gradient bool
	/** AngleDeg 为线性渐变角度（度，常规 135° 自左上向右下）。 */
	AngleDeg float64
	/** ShadowColor 为截图主体在当前背景上的自然环境漫反射投影色。 */
	ShadowColor RGBA
	/** LabelColor 为叠加在当前预设背景上的高对比度文字色（满足 WCAG AA >= 4.5:1）。 */
	LabelColor RGBA
	/** Dark 标识该预设是否属于深色背景系。 */
	Dark bool
}

var (
	/** BeautifyWarmAmber 为默认浅暖玉微光渐变预设，呼应暖玉琥珀品牌色温。 */
	BeautifyWarmAmber = BeautifyPreset{
		ID:          BeautifyPresetWarmAmber,
		Name:        "暖玉微光",
		StartColor:  MustHex("#FBF5EA"),
		EndColor:    MustHex("#E6CB9A"),
		Gradient:    true,
		AngleDeg:    135,
		ShadowColor: NewRGBA(44, 29, 8, 0.16),
		LabelColor:  MustHex("#2C1D08"),
		Dark:        false,
	}

	/** BeautifyIceMist 为北欧清冷冰雾浅蓝渐变预设，适合代码与界面展示。 */
	BeautifyIceMist = BeautifyPreset{
		ID:          BeautifyPresetIceMist,
		Name:        "冰雾浅蓝",
		StartColor:  MustHex("#EDF4FA"),
		EndColor:    MustHex("#ACCBE6"),
		Gradient:    true,
		AngleDeg:    135,
		ShadowColor: NewRGBA(16, 37, 58, 0.16),
		LabelColor:  MustHex("#10253A"),
		Dark:        false,
	}

	/** BeautifySmokedSlate 为低饱和烟熏岩灰深色渐变预设，凸显暗色或高对比界面。 */
	BeautifySmokedSlate = BeautifyPreset{
		ID:          BeautifyPresetSmokedSlate,
		Name:        "烟熏岩灰",
		StartColor:  MustHex("#252B37"),
		EndColor:    MustHex("#14171E"),
		Gradient:    true,
		AngleDeg:    135,
		ShadowColor: NewRGBA(0, 0, 0, 0.42),
		LabelColor:  MustHex("#F3F4F6"),
		Dark:        true,
	}

	/** BeautifyPurePaper 为克制素纸纯白留白预设，适合文档配图与轻量分享。 */
	BeautifyPurePaper = BeautifyPreset{
		ID:          BeautifyPresetPurePaper,
		Name:        "素纸纯白",
		StartColor:  MustHex("#FAF8F4"),
		EndColor:    MustHex("#FAF8F4"),
		Gradient:    false,
		AngleDeg:    0,
		ShadowColor: NewRGBA(31, 29, 26, 0.12),
		LabelColor:  MustHex("#1F1D1A"),
		Dark:        false,
	}
)

/**
 * AllBeautifyPresets 按工具栏色卡顺序返回全部 4 套本地截图美化预设。
 * @returns 包含 4 套美化预设的新切片副本。
 */
func AllBeautifyPresets() []BeautifyPreset {
	return []BeautifyPreset{
		BeautifyWarmAmber,
		BeautifyIceMist,
		BeautifySmokedSlate,
		BeautifyPurePaper,
	}
}

/**
 * BeautifyPresetByID 按预设 ID 查找对应的本地美化预设（忽略首尾空白与大小写）。
 * @param id 预设标识符。
 * @returns 命中的美化预设及是否找到的标志。
 */
func BeautifyPresetByID(id string) (BeautifyPreset, bool) {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case BeautifyPresetWarmAmber:
		return BeautifyWarmAmber, true
	case BeautifyPresetIceMist:
		return BeautifyIceMist, true
	case BeautifyPresetSmokedSlate:
		return BeautifySmokedSlate, true
	case BeautifyPresetPurePaper:
		return BeautifyPurePaper, true
	default:
		return BeautifyPreset{}, false
	}
}

/**
 * ResolveBeautifyPreset 解析目标美化预设，遇到未知或空 ID 时安全回退至默认暖玉微光预设。
 * @param id 预设标识符。
 * @returns 可直接用于渲染与展示的美化预设结构体。
 */
func ResolveBeautifyPreset(id string) BeautifyPreset {
	if preset, ok := BeautifyPresetByID(id); ok {
		return preset
	}
	return BeautifyWarmAmber
}
