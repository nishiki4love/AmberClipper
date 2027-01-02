package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/**
 * TestFooterBarSwitchesLanguage 验证底部指令条在显示中切换语言：文案、数量与辅助功能名称一并更新，切回中文逐字不变。
 */
func TestFooterBarSwitchesLanguage(t *testing.T) {
	st := NewPanelState(nil, Actions{})
	st.SafeBlurEnabled.Set(true)
	st.TrashCount.Set(3)
	st.Items.Set([]domain.ClipItem{{ID: 1}})
	st.Total.Set(1)
	tt := mygoui.NewTester(func() { FooterBar(st) }, 900, 60)
	defer tt.Close()

	check := func(texts ...string) {
		t.Helper()
		tt.Frame()
		for _, text := range texts {
			if !tt.HasExactText(text) {
				t.Errorf("缺少 %q，当前为 %q", text, tt.Texts())
			}
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("未追踪的信号读取: %v", u)
		}
	}
	chinese := []string{"粘贴", "纯文本", "空格", "速览", "文本工坊", "安全模糊", "回收站 3", "共 1 条"}
	check(chinese...)
	if _, ok := tt.AccessNamed("底栏回收站入口"); !ok {
		t.Error("缺少回收站按钮的中文名称")
	}

	i18ntest.Switch(t, tt, "en")
	check("Paste", "Plain", "Space", "Quick Look", "Workshop", "Privacy blur", "Trash 3", "1 item")
	if _, ok := tt.AccessNamed("Show or hide trash"); !ok {
		t.Error("缺少回收站按钮的英文名称")
	}
	i18ntest.AssertNoChinese(t, tt)
	// 切换之后的数据变化继续使用新语言，千位分隔也随语言变化。
	st.Total.Set(1280)
	check("Showing 1 of 1,280")
	st.QueueCount.Set(2)
	check("Queue 2")

	tt.SetLocale("zh-Hans")
	st.QueueCount.Set(0)
	check(append(chinese[:7:7], "已显示 1 / 1280 条")...)
}
