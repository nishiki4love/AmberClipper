package clip

import (
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
)

/**
 * TestRelativeLabelFollowsLanguage 验证同一条关联结果的相对时间在读取时取当前语言。
 */
func TestRelativeLabelFollowsLanguage(t *testing.T) {
	shot := ContextEntry{Offset: -65 * time.Second, Screenshot: true}
	copied := ContextEntry{Offset: 2 * time.Minute}
	check := func(want ...string) {
		t.Helper()
		for i, e := range []ContextEntry{shot, copied, {Screenshot: true}, {}} {
			if got := e.RelativeLabel(); got != want[i] {
				t.Errorf("第 %d 项 = %q，期望 %q", i, got, want[i])
			}
		}
	}
	check("截图前 1 分 5 秒", "复制图片后 2 分钟", "与截图同时", "与复制图片同时")
	i18ntest.Use(t, "en")
	check("1 min 5 sec before", "2 min after", "Same time", "Same time")
}

/**
 * TestStoredTitlesIgnoreLanguage 验证写入资料库的自动标题与分组标识不随界面语言变化，只有操作提示跟随语言。
 */
func TestStoredTitlesIgnoreLanguage(t *testing.T) {
	i18ntest.Use(t, "en")
	for got, want := range map[string]string{
		buildImageTitle(800, 600):                        "图片 800×600",
		buildFileTitle([]string{"/a/b.pdf", "/a/c.pdf"}): "b.pdf 等 2 项",
		buildCodeTitle("", "Go"):                         "Go 代码片段",
		buildSecretTitle(privacy.SecretMatch{Kind: privacy.SecretKindAPIKey, Masked: "sk-•"}): "API 密钥 · sk-•",
		SystemPinboardBookmarks: "网页书签",
	} {
		if got != want {
			t.Errorf("存库文字 = %q，期望 %q", got, want)
		}
	}
	if got := AccessibilityDegradedMessage(); i18ntest.HasChinese(got) {
		t.Errorf("降级提示仍为中文: %q", got)
	}
}
