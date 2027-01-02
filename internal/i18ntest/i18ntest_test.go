package i18ntest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TestCatalogsComplete 验证两种语言的消息一一对应，英文没有残留中文，且都不使用长破折号。
 */
func TestCatalogsComplete(t *testing.T) {
	read := func(lang string) map[string]any {
		raw, err := os.ReadFile("../../locales/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		all := map[string]any{}
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(err)
		}
		for key := range all {
			if strings.HasPrefix(key, "@") {
				delete(all, key)
			}
		}
		return all
	}
	zh, en := read("zh-Hans"), read("en")
	for key, text := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("%s 缺少英文", key)
		}
		if strings.Contains(text.(string), "—") {
			t.Errorf("%s 中文使用了长破折号", key)
		}
	}
	for key, text := range en {
		if _, ok := zh[key]; !ok {
			t.Errorf("%s 在源语言中不存在", key)
		}
		if s := text.(string); HasChinese(s) || strings.Contains(s, "—") {
			t.Errorf("%s 英文含中文或长破折号: %q", key, s)
		}
	}
}

/**
 * TestDefaultLanguageIsPinned 验证默认语言固定为简体中文，切换在测试结束后还原。
 */
func TestDefaultLanguageIsPinned(t *testing.T) {
	check := func(want string) {
		t.Helper()
		if got := locales.CommonCancel(); got != want {
			t.Errorf("文案=%q 期望=%q", got, want)
		}
	}
	check("取消")
	t.Run("Use", func(t *testing.T) { Use(t, "en"); check("Cancel") })
	check("取消")
	t.Run("Switch", func(t *testing.T) {
		tt := ui.NewTester(func() { ui.Text(locales.CommonCancel) }, 200, 100)
		defer tt.Close()
		Switch(t, tt, "en")
		check("Cancel")
		AssertNoChinese(t, tt)
	})
	check("取消")
}
