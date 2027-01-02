package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/** expectTexts 检查视图中存在指定的整段文本，并确认没有未追踪的信号读取。 */
func expectTexts(t *testing.T, tt *mygoui.Tester, texts ...string) {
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

/**
 * TestPinboardEditorSwitchesLanguage 验证规则编辑器打开时切换语言：控件、命中数量、行内提示与已显示的保存错误一并更新。
 */
func TestPinboardEditorSwitchesLanguage(t *testing.T) {
	st := NewPinboardEditorState(nil, PinboardEditorActions{})
	tt := mygoui.NewTester(PinboardEditorView(st), 700, 720)
	defer tt.Close()
	st.OpenSpec(PinboardEditorSpec{PinboardID: 7, Name: "Invoices", Mode: PinboardModeSmart, PreviewCount: 1, Conditions: []PinboardRuleCondition{
		{Field: SmartRuleFieldContentType, Operator: SmartRuleOpEquals, Value: "link"},
		{Field: SmartRuleFieldCharCount, Operator: SmartRuleOpBetween, Value: "9"},
	}})
	st.Save()
	expectTexts(t, tt, "编辑分组与规则", "全部满足 (AND)", "预计命中 1 条历史", "链接", "介于",
		"字符数范围请写成「下限-上限」，例如 10-200", "第 2 条条件字符数范围请写成「下限-上限」，例如 10-200")

	i18ntest.Switch(t, tt, "en")
	expectTexts(t, tt, "Edit group and rules", "Match all (AND)", "About 1 matching item", "Link", "Between",
		"Write the range as minimum-maximum, such as 10-200.",
		"Condition 2: Write the range as minimum-maximum, such as 10-200.")
	if _, ok := tt.AccessNamed("Condition 1 type: Link"); !ok {
		t.Error("类型选项缺少英文辅助功能名称")
	}
	i18ntest.AssertNoChinese(t, tt)
	st.SetPreviewResult(1280)
	expectTexts(t, tt, "About 1,280 matching items")
	st.SetPreviewResult(0)
	expectTexts(t, tt, "No matching items")
	// 上层直接写入的提示以信号内容为准。
	st.ValidationError.Set("Couldn’t save")
	expectTexts(t, tt, "Couldn’t save")

	st.SetMode(PinboardModeEncrypted)
	expectTexts(t, tt, "An existing group can’t become private. Create a private group and move the items into it.")
	st.SetMode(PinboardModeManual)
	tt.Frame()
	i18ntest.AssertNoChinese(t, tt)
	mustClick(t, tt, "Delete group")
	expectTexts(t, tt, "Delete group “Invoices”?", "Move items to trash", "Delete group only")
	st.Confirm.Close()

	tt.SetLocale("zh-Hans")
	expectTexts(t, tt, "手动分组", "保存分组", "删除分组")
}

/**
 * TestPinboardRuleTextsInEnglish 验证每种字段与比较方式的示例提示和校验说明都有英文。
 */
func TestPinboardRuleTextsInEnglish(t *testing.T) {
	i18ntest.Use(t, "en")
	fields := []SmartRuleFieldKind{SmartRuleFieldContentType, SmartRuleFieldSourceApp, SmartRuleFieldDomain, SmartRuleFieldRegex, SmartRuleFieldCharCount}
	for _, field := range fields {
		op := defaultRuleOpForField(field)
		for range 6 {
			for _, text := range []string{
				ruleOpLabel(op), ruleValuePlaceholder(field, op),
				validateRuleCondition(PinboardRuleCondition{Field: field, Operator: op}),
				validateRuleCondition(PinboardRuleCondition{Field: field, Operator: op, Value: "secret"}),
				validateRuleCondition(PinboardRuleCondition{Field: field, Operator: op, Value: "a, (b"}),
			} {
				if i18ntest.HasChinese(text) {
					t.Errorf("%s/%s 残留中文: %q", field, op, text)
				}
			}
			op = cycleRuleOp(field, op)
		}
	}
	got := validateRuleCondition(PinboardRuleCondition{Field: SmartRuleFieldDomain, Operator: SmartRuleOpContains, Value: "a.com, b.com"})
	if got != "“Contains” takes a single value. To match several values, use “Equals”." {
		t.Errorf("多值提示为 %q", got)
	}
}

/**
 * TestVaultModalSwitchesLanguage 验证私密分组弹窗的四种状态都能在打开时切换语言，已显示的错误与提示同步更新。
 */
func TestVaultModalSwitchesLanguage(t *testing.T) {
	st := NewVaultModalState(nil, VaultModalActions{})
	tt := mygoui.NewTester(VaultModalView(st), 560, 720)
	defer tt.Close()
	st.OpenMode(VaultModalSetup, "")
	st.SubmitSetup()
	expectTexts(t, tt, "初始化「私密保险箱」", "口令强度", "未输入", "创建私密分组", "口令长度至少需要 6 个字符")

	i18ntest.Switch(t, tt, "en")
	expectTexts(t, tt, "Set up “Private group”", "Passphrase strength", "Not entered", "Create private group", "The passphrase needs at least 6 characters.")
	i18ntest.AssertNoChinese(t, tt)
	st.SetBusy(true, "")
	expectTexts(t, tt, "Deriving the key on this Mac…")

	st.ShowRecoveryKey("AAAA-BBBB")
	st.Dismiss()
	expectTexts(t, tt, "Save your recovery key", "Select “I’ve saved the recovery key offline” before closing.")
	i18ntest.AssertNoChinese(t, tt)

	st.OpenMode(VaultModalUnlock, "Accounts")
	expectTexts(t, tt, "Unlock “Accounts”", "Unlock", "Reset with recovery key")
	i18ntest.AssertNoChinese(t, tt)
	mustClick(t, tt, "Switch between passphrase and recovery key")
	expectTexts(t, tt, "Reset with recovery key", "Reset passphrase", "Unlock with passphrase")
	i18ntest.AssertNoChinese(t, tt)

	st.OpenMode(VaultModalManage, "Accounts")
	st.LockNow()
	expectTexts(t, tt, "Status · Locked", "5 min", "When panel hides", "Private group locked")
	i18ntest.AssertNoChinese(t, tt)

	tt.SetLocale("zh-Hans")
	expectTexts(t, tt, "当前状态 · 已锁定", "5 分钟", "隐藏面板即锁", "私密分组已立即锁定")
}

/**
 * TestSystemPinboardKeepsStoredName 验证英文界面编辑系统分组时显示译名，未改名保存仍写回库内名称，改过名则采用新名称。
 */
func TestSystemPinboardKeepsStoredName(t *testing.T) {
	i18ntest.Use(t, "en")
	st := NewPinboardEditorState(nil, PinboardEditorActions{})
	st.OpenSpec(PinboardEditorSpec{PinboardID: 2, Name: "网页书签", IsSystem: true, Mode: PinboardModeManual})
	if got := st.Name.Peek(); got != "Bookmarks" {
		t.Errorf("输入框显示 %q", got)
	}
	if got := st.Draft().Name; got != "网页书签" {
		t.Errorf("未改名时保存为 %q", got)
	}
	st.Name.Set("Reading list")
	if got := st.Draft().Name; got != "Reading list" {
		t.Errorf("改名后保存为 %q", got)
	}
}
