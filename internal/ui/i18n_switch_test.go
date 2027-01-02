/**
 * @file internal/ui/i18n_switch_test.go
 * @description 界面打开期间切换语言时，焦点、输入草稿、滚动位置与选中项保持不变。
 */
package ui

import (
	"fmt"
	"math"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * TestLanguageSwitchKeepsInput 逐个在输入框里写到一半时切换语言：焦点留在同一元素，已输入的内容不丢，随后可以接着写。
 */
func TestLanguageSwitchKeepsInput(t *testing.T) {
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	panel := func(open func(st *PanelState)) func() func() {
		return func() func() {
			st := acceptancePanel(acceptanceThemes[0], window.DockCenter)
			if open != nil {
				open(st)
			}
			return PanelView(st)
		}
	}
	// 口令框不向辅助功能暴露内容，改从状态里读取。
	var secret func() string
	value := func(a mygoui.AccessInfo) string {
		if a.Password {
			return secret()
		}
		return a.Value
	}
	for _, c := range []struct {
		name, field string
		view        func() func()
	}{
		{"搜索", "搜索剪贴板", panel(nil)},
		{"速览编辑", "速览标题输入", panel(func(st *PanelState) { st.OpenQuickLook(st.Items.Peek()[0]); st.EnterQuickLookEdit() })},
		{"分组名称", "分组名称输入", panel(func(st *PanelState) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 7, Name: "Invoices", Mode: PinboardModeManual})
		})},
		{"私密口令", "", panel(func(st *PanelState) {
			st.VaultModal.OpenMode(VaultModalUnlock, "Accounts")
			secret = st.VaultModal.PassphraseDraft.Peek
		})},
		{"同步服务器", "WebDAV 用户名输入", panel(func(st *PanelState) {
			acceptanceSync(st, domain.SyncTransportWebDAV)
			st.OpenSettings(SettingsTabSync)
		})},
		{"模板变量", "", func() func() {
			st := NewTemplateModalState(th, TemplateModalActions{})
			st.OpenTemplate("Reply", "{{input:Name|Ada}}", nil, nil)
			return TemplateModalView(st)
		}},
		{"文本工坊", "搜索文本变换", func() func() { return TextWorkshopView(NewTextWorkshopState("one two", 7, th, TextWorkshopActions{})) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			tt := mygoui.NewTester(c.view(), 944, 656)
			defer tt.Close()
			tt.Advance(time.Second)
			if c.field != "" {
				if err := tt.Focus(c.field); err != nil {
					t.Fatalf("%v，当前为 %q", err, sceneTexts(tt))
				}
			} else {
				focusFirstField(t, tt)
			}
			tt.Type("draft")
			tt.Advance(time.Second)
			before := focusedField(t, tt)
			draft := value(before)

			i18ntest.Switch(t, tt, "en")
			tt.Advance(time.Second)
			after := focusedField(t, tt)
			if after.ID != before.ID || value(after) != draft || draft == "" {
				t.Fatalf("切换后焦点或草稿变化: %d %q -> %d %q", before.ID, draft, after.ID, value(after))
			}
			tt.Type("s")
			tt.Frame()
			if got := value(focusedField(t, tt)); len([]rune(got)) != len([]rune(draft))+1 {
				t.Errorf("切换后无法接着输入: %q -> %q", draft, got)
			}
			if u := tt.Untracked(); len(u) > 0 {
				t.Errorf("未追踪的信号读取: %v", u)
			}
		})
	}
}

/** focusFirstField 点击第一个可编辑的输入框。 */
func focusFirstField(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	var last mygoui.AccessInfo
	for _, a := range tt.AccessAll() {
		if a.Role == mygoui.RoleTextField && !a.ReadOnly && !a.Offscreen {
			last = a // 弹窗位于界面树末尾，最后一个输入框属于最上层。
		}
	}
	if last.ID == 0 {
		t.Fatal("没有找到输入框")
	}
	tt.ClickAt(mygoui.Point{X: last.Bounds.X + last.Bounds.W/2, Y: last.Bounds.Y + last.Bounds.H/2})
	tt.Frame()
}

func focusedField(t *testing.T, tt *mygoui.Tester) mygoui.AccessInfo {
	t.Helper()
	for _, a := range tt.AccessAll() {
		if a.Focused {
			return a
		}
	}
	t.Fatal("没有元素持有焦点")
	return mygoui.AccessInfo{}
}

/**
 * TestLanguageSwitchKeepsPlace 验证列表滚动位置、多选、筛选条与设置页的滚动位置不受语言切换影响。
 */
func TestLanguageSwitchKeepsPlace(t *testing.T) {
	st := acceptancePanel(acceptanceThemes[0], window.DockCenter)
	items := make([]domain.ClipItem, 60)
	for i := range items {
		items[i] = domain.ClipItem{ID: int64(i + 1), ContentType: domain.ContentTypeText, Title: fmt.Sprintf("item-%02d", i+1), ContentText: "x",
			SourceApp: "Notes", CreatedAt: acceptanceNow, LastCopiedAt: acceptanceNow}
	}
	st.SetItems(items, len(items))
	st.FilterBarExpanded.Set(true)
	tt := mygoui.NewTester(PanelView(st), 944, 656)
	defer tt.Close()
	tt.Frame()
	st.HandleCardSelect(20, false, false)
	st.HandleCardSelect(22, true, false)
	tt.Advance(time.Second)
	tt.Scroll(mygoui.Point{X: 470, Y: 400}, 0, 1500)
	tt.Advance(time.Second)
	visible := func() map[string]float32 {
		out := map[string]float32{}
		for _, it := range items {
			if r, ok := tt.Find(it.Title); ok && r.H > 0 {
				out[it.Title] = r.Y
			}
		}
		return out
	}
	before, selected := visible(), len(st.MultiSelected.Peek())
	if len(before) == 0 || before["item-01"] >= 0 || selected != 2 {
		t.Fatalf("准备阶段有误: 可见 %v，已选 %d", before, selected)
	}
	i18ntest.Switch(t, tt, "en")
	tt.Advance(time.Second)
	after := visible()
	for title, y := range before {
		if math.Abs(float64(after[title]-y)) > 2 {
			t.Errorf("%s 的位置 %.0f -> %.0f", title, y, after[title])
		}
	}
	if len(st.MultiSelected.Peek()) != selected || !st.FilterBarExpanded.Peek() {
		t.Error("选中项或筛选条状态丢失")
	}

	st.OpenSettings(SettingsTabShortcuts)
	tt.SetLocale("zh-Hans")
	tt.Advance(time.Second)
	tt.Scroll(mygoui.Point{X: 600, Y: 400}, 0, 9000)
	tt.Advance(time.Second)
	bottom, _ := tt.Find("AmberClipper v0.1.0")
	tt.SetLocale("en")
	tt.Advance(time.Second)
	if r, ok := tt.Find("AmberClipper v0.1.0"); !ok || bottom.H == 0 || math.Abs(float64(r.Y-bottom.Y)) > 40 || st.SettingsTab.Peek() != SettingsTabShortcuts {
		t.Errorf("设置页没有停在原处: %v -> %v", bottom, r)
	}
}
