package storage

import (
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/**
 * TestSystemPinboardNamesHaveTranslation 验证每个预置分组写入库内的中文名都能在展示时换成英文。
 */
func TestSystemPinboardNamesHaveTranslation(t *testing.T) {
	i18ntest.Use(t, "en")
	for _, seed := range defaultSystemPinboards {
		if !i18ntest.HasChinese(seed.name) {
			t.Errorf("库内名称不应随语言变化: %q", seed.name)
		}
		if got := (domain.Pinboard{Name: seed.name, IsSystem: true}).DisplayName(); i18ntest.HasChinese(got) {
			t.Errorf("系统分组 %q 没有英文显示名", seed.name)
		}
	}
}
