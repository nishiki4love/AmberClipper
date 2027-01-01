package theme

import "strings"

/**
 * PinboardSwatch 描述一个可供分组选用的标识色：Token 写入数据库，Label 用于菜单与读屏文案。
 */
type PinboardSwatch struct {
	Token string
	Label string
}

/**
 * pinboardSwatchColors 为每个标识色提供浅色与深色两套取值。
 * 分组色只用于小面积圆点，按 WCAG 图形元素 3:1 校准，文字仍统一使用主题文字色。
 */
var pinboardSwatchColors = map[string]struct{ light, dark RGBA }{
	"amber":  {MustHex("#A9721F"), MustHex("#D6AC63")},
	"indigo": {MustHex("#3B6E9C"), MustHex("#8FB3D4")},
	"sage":   {MustHex("#5A8069"), MustHex("#9BB8A8")},
	"clay":   {MustHex("#A3604A"), MustHex("#D09A86")},
	"plum":   {MustHex("#80648F"), MustHex("#BBA3C7")},
	"slate":  {MustHex("#64707F"), MustHex("#A3AFBD")},
}

/**
 * PinboardSwatches 按固定顺序返回分组可选标识色。
 */
func PinboardSwatches() []PinboardSwatch {
	return []PinboardSwatch{
		{Token: "amber", Label: "琥珀"},
		{Token: "indigo", Label: "静蓝"},
		{Token: "sage", Label: "苔玉"},
		{Token: "clay", Label: "陶土"},
		{Token: "plum", Label: "藕紫"},
		{Token: "slate", Label: "岩灰"},
	}
}

/**
 * PinboardColor 将数据库中的分组色 Token 解析为当前主题下的圆点颜色。
 * 未知 Token 回退为主题中性次级色，避免旧数据或外部导入数据渲染成透明。
 */
func (t Theme) PinboardColor(token string) RGBA {
	swatch, ok := pinboardSwatchColors[strings.ToLower(strings.TrimSpace(token))]
	if !ok {
		return t.TextSecondary
	}
	if t.Dark {
		return swatch.dark
	}
	return swatch.light
}
