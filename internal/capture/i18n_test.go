package capture

import (
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TestScrollWarningFollowsLanguage 验证长截图提示在推送进度时取当前语言，没有提示时为空。
 */
func TestScrollWarningFollowsLanguage(t *testing.T) {
	s := &ScrollSession{}
	if got := s.buildProgressLocked(false).WarningMessage; got != "" {
		t.Errorf("没有提示时应为空，实际为 %q", got)
	}
	s.warning = func() string { return locales.DomainScrollHeightLimit(30000) }
	check := func(lang, want string) {
		t.Helper()
		i18ntest.Use(t, lang)
		if got := s.buildProgressLocked(false).WarningMessage; got != want {
			t.Errorf("%s 提示=%q，期望 %q", lang, got, want)
		}
	}
	check("zh-Hans", "已达到单次长图高度上限（30000 px），自动完成拼接")
	check("en", "Reached the height limit (30,000 px). The scrolling capture is complete.")
}
