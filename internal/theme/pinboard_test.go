package theme

import "testing"

/**
 * TestPinboardColorsContrast 校验分组圆点在四套主题的胶囊条、主面板与内嵌底色上均达到图形元素 3:1。
 */
func TestPinboardColorsContrast(t *testing.T) {
	const minGraphicContrast = 3.0
	for _, th := range AllThemes() {
		surfaces := map[string]RGBA{
			"CapsuleGlass":  th.CapsuleGlass.Over(th.Background),
			"PanelGlass":    th.PanelGlass.Over(th.Background),
			"FocusedCardBg": th.FocusedCardBg.Over(th.PanelGlass.Over(th.Background)),
			"InsetBg":       th.InsetBg.Over(th.PanelGlass.Over(th.Background)),
		}
		for _, sw := range PinboardSwatches() {
			for name, bg := range surfaces {
				if ratio := ContrastRatio(th.PinboardColor(sw.Token), bg); ratio < minGraphicContrast {
					t.Errorf("主题 %s 分组色 %s 在 %s 上对比度 %.2f:1 低于 3:1", th.ID, sw.Token, name, ratio)
				}
			}
		}
	}
}

/**
 * TestPinboardColorFallback 验证未知 Token 回退为主题次级色，大小写与空白不影响解析。
 */
func TestPinboardColorFallback(t *testing.T) {
	if got := WarmJadeAmber.PinboardColor("champagne"); got != WarmJadeAmber.TextSecondary {
		t.Fatalf("未知分组色应回退次级色，实际=%s", got.Hex())
	}
	if got := WarmJadeAmber.PinboardColor(" Sage "); got != WarmJadeAmber.PinboardColor("sage") {
		t.Fatalf("分组色 Token 应忽略大小写与空白，实际=%s", got.Hex())
	}
	if len(PinboardSwatches()) != len(pinboardSwatchColors) {
		t.Fatal("可选色列表与色值表数量不一致")
	}
}
