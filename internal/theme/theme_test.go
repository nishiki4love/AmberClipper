package theme

import (
	"math"
	"testing"

	"github.com/egoist/mygo/style"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestContrastRatioFormula 验证 WCAG 2.1 相对亮度与对比度计算公式的基准数值正确性。
 */
func TestContrastRatioFormula(t *testing.T) {
	white := MustHex("#FFFFFF")
	black := MustHex("#000000")

	if got := ContrastRatio(black, white); math.Abs(got-21.0) > 0.01 {
		t.Fatalf("纯黑与纯白对比度应为 21.0，实际为 %.4f", got)
	}
	if got := ContrastRatio(white, white); math.Abs(got-1.0) > 0.001 {
		t.Fatalf("同色对比度应为 1.0，实际为 %.4f", got)
	}

	amberSwatch := MustHex("#C98A2C")
	deepAmber := MustHex("#2C1D08")
	// DESIGN.md 2.4 规定主色块 #C98A2C 必须使用深琥珀 #2C1D08 以避免纯白字对比度不足。
	// 严格 WCAG 2.1 下 #2C1D08 对 #C98A2C 实测为 5.56:1（远高于 #FFFFFF 的 2.93:1 且稳定达标 AA >= 4.5:1），
	// 纯黑 #000000 对 #C98A2C 实测为 7.16:1。
	deepOnAmber := ContrastRatio(deepAmber, amberSwatch)
	whiteOnAmber := ContrastRatio(white, amberSwatch)
	blackOnAmber := ContrastRatio(black, amberSwatch)
	if deepOnAmber < 5.5 {
		t.Fatalf("深琥珀 #2C1D08 在主色块 #C98A2C 上对比度应 >= 5.5:1，实际为 %.2f:1", deepOnAmber)
	}
	if whiteOnAmber >= MinContrastAA {
		t.Fatalf("纯白 #FFFFFF 在主色块 #C98A2C 上应低于 4.5:1，实际为 %.2f:1", whiteOnAmber)
	}
	if blackOnAmber <= 7.0 {
		t.Fatalf("纯黑在主色块 #C98A2C 上对比度应 > 7:1，实际为 %.2f:1", blackOnAmber)
	}
}

/**
 * TestAllThemesContrastCompliance 强制校验四套主题在基准面、卡片层、聚焦卡片与内嵌块上的全部文字对比度均满足 >= 4.5:1。
 */
func TestAllThemesContrastCompliance(t *testing.T) {
	for _, th := range AllThemes() {
		surfaces := []struct {
			name string
			bg   RGBA
		}{
			{name: "Background", bg: th.Background},
			{name: "CapsuleGlass", bg: th.CapsuleGlass.Over(th.Background)},
			{name: "PanelGlass", bg: th.PanelGlass.Over(th.Background)},
			{name: "CardDefault", bg: th.CardDefault.Over(th.PanelGlass.Over(th.Background))},
			{name: "CardHover", bg: th.CardHover.Over(th.PanelGlass.Over(th.Background))},
			{name: "FocusedCardBg", bg: th.FocusedCardBg.Over(th.PanelGlass.Over(th.Background))},
			{name: "MultiSelectBg", bg: th.MultiSelectBg.Over(th.CardDefault).Over(th.PanelGlass.Over(th.Background))},
			{name: "MultiSelectBg 直接叠加底色", bg: th.MultiSelectBg.Over(th.CardDefault).Over(th.Background)},
			{name: "InsetBg", bg: th.InsetBg.Over(th.CardDefault.Over(th.PanelGlass.Over(th.Background)))},
			{name: "DiffAddBg", bg: th.DiffAddBg.Over(th.InsetBg.Over(th.CardDefault.Over(th.PanelGlass.Over(th.Background))))},
			{name: "DiffDelBg", bg: th.DiffDelBg.Over(th.InsetBg.Over(th.CardDefault.Over(th.PanelGlass.Over(th.Background))))},
		}

		foregrounds := []struct {
			name string
			fg   RGBA
		}{
			{name: "TextPrimary", fg: th.TextPrimary},
			{name: "TextSecondary", fg: th.TextSecondary},
			{name: "TextSubtle", fg: th.TextSubtle},
			{name: "AccentText", fg: th.AccentText},
			{name: "StatusSuccess", fg: th.StatusSuccess},
			{name: "StatusInfo", fg: th.StatusInfo},
			{name: "StatusDanger", fg: th.StatusDanger},
			{name: "StatusKeyword", fg: th.StatusKeyword},
		}

		for _, surf := range surfaces {
			for _, fg := range foregrounds {
				ratio := ContrastRatio(fg.fg, surf.bg)
				if ratio < MinContrastAA {
					t.Errorf("主题 %s 的 %s(%s) 在 %s(%s) 上对比度 %.2f:1 低于 %.1f:1 红线",
						th.ID, fg.name, fg.fg.Hex(), surf.name, surf.bg.Hex(), ratio, MinContrastAA)
				}
			}
		}

		swatchRatio := ContrastRatio(th.AccentSwatchText, th.AccentSwatch)
		if swatchRatio < MinContrastAA {
			t.Errorf("主题 %s 的主色块文字 %s 在主色块 %s 上对比度 %.2f:1 低于 %.1f:1",
				th.ID, th.AccentSwatchText.Hex(), th.AccentSwatch.Hex(), swatchRatio, MinContrastAA)
		}
	}
}

/**
 * TestResolveThemes 验证四套主题在主题包、外观模式与系统深浅色组合下的解析结果。
 */
func TestResolveThemes(t *testing.T) {
	cases := []struct {
		pack       domain.ThemePack
		mode       domain.AppearanceMode
		systemDark bool
		wantID     string
		wantDark   bool
	}{
		{domain.ThemePackAmber, domain.AppearanceModeSystem, false, WarmJadeAmber.ID, false},
		{domain.ThemePackAmber, domain.AppearanceModeSystem, true, SmokedAmber.ID, true},
		{domain.ThemePackAmber, domain.AppearanceModeLight, true, WarmJadeAmber.ID, false},
		{domain.ThemePackAmber, domain.AppearanceModeDark, false, SmokedAmber.ID, true},
		{domain.ThemePackCool, domain.AppearanceModeSystem, false, IceMistIndigo.ID, false},
		{domain.ThemePackCool, domain.AppearanceModeSystem, true, PineInkSage.ID, true},
		{domain.ThemePackCool, domain.AppearanceModeLight, true, IceMistIndigo.ID, false},
		{domain.ThemePackCool, domain.AppearanceModeDark, false, PineInkSage.ID, true},
	}

	for _, tc := range cases {
		got := Resolve(tc.pack, tc.mode, tc.systemDark)
		if got.ID != tc.wantID || got.Dark != tc.wantDark {
			t.Errorf("Resolve(%q, %q, %v) = (%s, dark=%v)，期望 (%s, dark=%v)",
				tc.pack, tc.mode, tc.systemDark, got.ID, got.Dark, tc.wantID, tc.wantDark)
		}
	}
}

/**
 * TestThemeOpacityAndUIThemeConversion 验证面板不透明度调节、style.Color 转换与无边框 ui.Theme 映射。
 */
func TestThemeOpacityAndUIThemeConversion(t *testing.T) {
	half := WarmJadeAmber.ApplyPanelOpacity(50)
	if math.Abs(half.PanelGlass.A-WarmJadeAmber.PanelGlass.A*0.5) > 0.001 {
		t.Errorf("50%% 不透明度缩放异常: got %.3f", half.PanelGlass.A)
	}
	clampedLow := WarmJadeAmber.ApplyPanelOpacity(10)
	if math.Abs(clampedLow.PanelGlass.A-half.PanelGlass.A) > 0.001 {
		t.Errorf("低于 50%% 的不透明度应钳制到 50%%")
	}

	sc := WarmJadeAmber.AccentSwatch.ToStyleColor()
	if !sc.IsSet() || sc.R != 0xC9 || sc.G != 0x8A || sc.B != 0x2C || sc.A != 0xFF {
		t.Errorf("ToStyleColor 转换结果不符合预期: %+v", sc)
	}

	uiTh := SmokedAmber.ToUITheme()
	if !uiTh.Dark {
		t.Error("SmokedAmber 映射的 ui.Theme 应为暗色")
	}
	if uiTh.Border != style.Transparent || uiTh.BorderStrong != style.Transparent {
		t.Error("映射后的 ui.Theme 必须遵守彻底无边框红线，将 Border 设为透明")
	}
	if uiTh.ScrollbarWidth != 4 || uiTh.ScrollbarStyle.ThumbWidth != 4 || uiTh.ScrollbarStyle.Radius != 2 {
		t.Errorf("滚动条样式应为 4px 宽 2px 圆角细滑块，实际 width=%v style=%+v", uiTh.ScrollbarWidth, uiTh.ScrollbarStyle)
	}
	if WarmJadeAmber.VibrancyKind() == SmokedAmber.VibrancyKind() {
		t.Error("浅色与深色主题应映射不同的原生毛玻璃材质枚举")
	}
	if WarmJadeAmber.Typography.NativeSansStack == "" || WarmJadeAmber.Typography.NativeMonoStack == "" {
		t.Error("原生无衬线与等宽字体栈常量不能为空")
	}
}

/**
 * TestBeautifyPresets 验证 4 套本地截图美化预设的完整性、查找回退逻辑与预设标签文字 WCAG AA 对比度合规性。
 */
func TestBeautifyPresets(t *testing.T) {
	presets := AllBeautifyPresets()
	if len(presets) != 4 {
		t.Fatalf("期望内置 4 套美化预设，实际为 %d 套", len(presets))
	}

	wantIDs := []string{
		BeautifyPresetWarmAmber,
		BeautifyPresetIceMist,
		BeautifyPresetSmokedSlate,
		BeautifyPresetPurePaper,
	}
	for i, wantID := range wantIDs {
		p := presets[i]
		if p.ID != wantID {
			t.Errorf("第 %d 套美化预设 ID 为 %q，期望 %q", i, p.ID, wantID)
		}
		if p.Name == "" {
			t.Errorf("美化预设 %q 名称不能为空", p.ID)
		}
		if p.ShadowColor.A <= 0 || p.ShadowColor.A > 0.5 {
			t.Errorf("美化预设 %q 阴影透明度 %.2f 超出自然柔和区间 (0, 0.5]", p.ID, p.ShadowColor.A)
		}

		if got, ok := BeautifyPresetByID("  " + wantID + " "); !ok || got.ID != wantID {
			t.Errorf("BeautifyPresetByID(%q) 查找失败: got=%+v ok=%v", wantID, got, ok)
		}

		// 校验预设文字色在起点色与终点色上均满足 WCAG AA >= 4.5:1。
		if rStart := ContrastRatio(p.LabelColor, p.StartColor); rStart < MinContrastAA {
			t.Errorf("美化预设 %s 的文字色 %s 在起点色 %s 上对比度 %.2f:1 低于 %.1f:1",
				p.ID, p.LabelColor.Hex(), p.StartColor.Hex(), rStart, MinContrastAA)
		}
		if rEnd := ContrastRatio(p.LabelColor, p.EndColor); rEnd < MinContrastAA {
			t.Errorf("美化预设 %s 的文字色 %s 在终点色 %s 上对比度 %.2f:1 低于 %.1f:1",
				p.ID, p.LabelColor.Hex(), p.EndColor.Hex(), rEnd, MinContrastAA)
		}
	}

	if _, ok := BeautifyPresetByID("nonexistent"); ok {
		t.Error("未知预设 ID 不应命中 BeautifyPresetByID")
	}
	if fallback := ResolveBeautifyPreset("unknown"); fallback.ID != BeautifyPresetWarmAmber {
		t.Errorf("未知预设应回退至 %q，实际为 %q", BeautifyPresetWarmAmber, fallback.ID)
	}
}
