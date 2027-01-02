package ocr

import (
	"context"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * TestFallbackReasonAndModelNameFollowLanguage 验证回退原因与模型名称在读取时取当前语言，切换后无需重新识别。
 */
func TestFallbackReasonAndModelNameFollowLanguage(t *testing.T) {
	mgr := NewModelManager(ModelManagerOptions{DataDir: t.TempDir()})
	router := NewRouterRecognizer(RouterOptions{AppleVision: macvision.NewFakeRecognizer()})
	router.SetEngine(EngineLocalONNX, DefaultONNXModelID)
	if _, err := router.RecognizeText(context.Background(), []byte("img"), nil); err != nil {
		t.Fatal(err)
	}
	check := func(lang, reason, name string) {
		t.Helper()
		i18ntest.Use(t, lang)
		if got := router.LastFallbackReason(); got != reason {
			t.Errorf("%s 回退原因=%q，期望 %q", lang, got, reason)
		}
		st, ok := mgr.Status(DefaultONNXModelID)
		if !ok || st.Spec.Name != name || mgr.Catalog()[0].Name != name || mgr.ListStatuses()[0].Spec.Name != name {
			t.Errorf("%s 模型名称=%q，期望 %q", lang, st.Spec.Name, name)
		}
		if lang == "en" && i18ntest.HasChinese(st.Spec.Description) {
			t.Errorf("模型说明没有英文: %q", st.Spec.Description)
		}
	}
	check("zh-Hans", "增强引擎未配置，已回退至系统 Apple Vision", "多语种增强识别模型（PP-OCRv5）")
	check("en", "The enhanced engine isn’t set up. Used Apple Vision instead.", "Enhanced multilingual model (PP-OCRv5)")
}
