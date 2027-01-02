/**
 * @file internal/i18ntest/i18ntest.go
 * @description 测试专用的界面语言辅助。导入本包即把测试进程固定为简体中文，不受开发机语言与 MYGO_LOCALE 影响。
 * 框架在主循环运行前每次取文案都会读取 MYGO_LOCALE，因此改环境变量即可切换，且不会写入本机的用户默认设置。
 * 只允许被 _test.go 文件导入。
 */
package i18ntest

import (
	"os"
	"slices"
	"testing"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

const localeEnv = "MYGO_LOCALE"

func init() { _ = os.Setenv(localeEnv, "zh-Hans") }

/**
 * Use 在当前测试内把界面语言换成 tag，测试结束后自动还原。用于没有 Tester 的代码，不能与 t.Parallel 同用。
 */
func Use(t testing.TB, tag string) {
	t.Helper()
	t.Setenv(localeEnv, tag)
	if got := mygo.App.Locale(); got != tag {
		// 主线程过早读取语言（例如包级变量或 init 里直接取文案）会让框架缓存结果，此后不再理会环境变量。
		t.Fatalf("切换到 %q 后界面语言仍为 %q：检查是否在包初始化阶段取了文案", tag, got)
	}
}

/**
 * Switch 模拟用户在视图打开时切换语言：窗口、目录文案与后台取到的文案一并更新。测试结束后还原。
 */
func Switch(t testing.TB, tt *ui.Tester, tag string) {
	t.Helper()
	tt.SetLocale(tag)
	// 目录语言是全局状态，新建 Tester 会将其清空。此时 tt 往往已经关闭，不能再对它调用 SetLocale。
	t.Cleanup(func() { ui.NewTester(func() {}, 1, 1).Close() })
	if got := i18n.Locale(); got != tag {
		t.Fatalf("切换到 %q 后目录语言仍为 %q", tag, got)
	}
}

/**
 * AssertNoChinese 检查视图中没有残留的中文，覆盖可见文本、辅助功能名称、说明、占位文字与取值。
 * @param allow 允许出现的整段文本，例如用户内容或“简体中文”这样的语言自称。
 */
func AssertNoChinese(t testing.TB, tt *ui.Tester, allow ...string) {
	t.Helper()
	texts := tt.Texts()
	for _, a := range tt.AccessAll() {
		texts = append(texts, a.Name, a.Value, a.Description, a.Placeholder, a.RoleDescription)
	}
	slices.Sort(texts)
	for _, text := range slices.Compact(texts) {
		if HasChinese(text) && !slices.Contains(allow, text) {
			t.Errorf("英文界面残留中文: %q", text)
		}
	}
}

/** HasChinese 报告文本是否含有汉字。 */
func HasChinese(text string) bool {
	return slices.ContainsFunc([]rune(text), func(r rune) bool { return unicode.Is(unicode.Han, r) })
}
