package privacy

import (
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/**
 * TestCountdownFollowsLanguage 验证销毁倒计时按当前语言生成，中文保持原样。
 */
func TestCountdownFollowsLanguage(t *testing.T) {
	now := time.Now()
	later := now.Add(82 * time.Second)
	check := func(lang, want, due string) {
		t.Helper()
		i18ntest.Use(t, lang)
		if got := FormatCountdown(&later, now); got != want {
			t.Errorf("%s 倒计时=%q，期望 %q", lang, got, want)
		}
		if got := FormatCountdown(&now, later); got != due {
			t.Errorf("%s 到期提示=%q，期望 %q", lang, got, due)
		}
	}
	check("zh-Hans", "82s 销毁", "即将销毁")
	check("en", "Expires in 82s", "Expiring now")
}

/**
 * TestSecretTitlesDisplayInEnglish 验证凭证类型名写入标题时固定为中文，展示时每一种都能换成英文。
 */
func TestSecretTitlesDisplayInEnglish(t *testing.T) {
	i18ntest.Use(t, "en")
	for _, kind := range []SecretKind{
		SecretKindPrivateKey, SecretKindCloudKey, SecretKindAPIKey, SecretKindJWT,
		SecretKindChineseID, SecretKindBankCard, SecretKindPhone, SecretKindEmail, "?",
	} {
		stored := kind.Label()
		if !i18ntest.HasChinese(stored) && kind != SecretKindJWT {
			t.Errorf("%s 的存储名称随语言变成了 %q", kind, stored)
		}
		item := domain.ClipItem{ContentType: domain.ContentTypeSecret, Title: stored + " · ****"}
		if got := item.DisplayTitle(); i18ntest.HasChinese(got) {
			t.Errorf("%s 的英文标题仍为 %q", kind, got)
		}
	}
}
