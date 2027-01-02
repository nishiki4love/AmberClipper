package usertext

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TestReasonFollowsLanguage 验证展示文案按调用时的语言生成，日志文本与错误比较不受影响。
 */
func TestReasonFollowsLanguage(t *testing.T) {
	sentinel := New("record: 未知", locales.CommonUnknown)
	wrapped := fmt.Errorf("outer: %w", sentinel)
	cause := Wrap(fmt.Errorf("读取失败: %w", io.EOF), locales.CommonRetry)

	check := func(lang string, want ...string) {
		t.Helper()
		i18ntest.Use(t, lang)
		for i, err := range []error{sentinel, wrapped, cause, io.EOF, nil} {
			if got := Reason(err); got != want[i] {
				t.Errorf("%s 第 %d 项 = %q，期望 %q", lang, i, got, want[i])
			}
		}
		if sentinel.Error() != "record: 未知" || !errors.Is(wrapped, sentinel) || !errors.Is(cause, io.EOF) {
			t.Error("日志文本与错误比较不应随语言变化")
		}
	}
	check("zh-Hans", "未知", "outer: 未知", "重试", "EOF", "")
	check("en", "Unknown", "outer: Unknown", "Retry", "EOF", "")
	if Wrap(nil, locales.CommonRetry) != nil {
		t.Error("没有错误时应返回 nil")
	}
}
