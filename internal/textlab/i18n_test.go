package textlab

import (
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
)

/**
 * TestTransformsInEnglish 验证全部变换、分类与模板变量都有英文，且名称互不重复；同一 ID 在切换语言后重新查找即得到新名称。
 */
func TestTransformsInEnglish(t *testing.T) {
	op, _ := FindTransform("lines_dedupe")
	if op.Name != "按行去重" || op.Description != "保持首次出现顺序移除重复行" {
		t.Errorf("中文名称应逐字不变: %q %q", op.Name, op.Description)
	}

	i18ntest.Use(t, "en")
	if op, _ = FindTransform("lines_dedupe"); op.Name != "Remove duplicate lines" {
		t.Errorf("切换语言后名称为 %q", op.Name)
	}
	seen := map[string]string{}
	for _, op := range AllTransforms() {
		if op.Name == "" || op.Description == "" || i18ntest.HasChinese(op.Name+op.Description) {
			t.Errorf("%s 缺少英文: %q %q", op.ID, op.Name, op.Description)
		}
		if other := seen[op.Name]; other != "" {
			t.Errorf("%s 与 %s 的英文名称相同: %q", op.ID, other, op.Name)
		}
		seen[op.Name] = op.ID
	}
	for _, cat := range append(AllCategories(), "?") {
		if label := cat.Label(); label == "" || i18ntest.HasChinese(label) {
			t.Errorf("分类 %q 的英文名称为 %q", cat, label)
		}
	}
	for _, f := range ParseTemplate("{{date}}{{datetime}}{{uuid}}{{clipboard}}{{input:姓名}}").Fields {
		if f.Kind == TemplateVarBuiltin && (f.Label == "" || i18ntest.HasChinese(f.Label)) {
			t.Errorf("内置变量 %s 的英文名称为 %q", f.Key, f.Label)
		}
		if f.Kind == TemplateVarInput && f.Label != "姓名" {
			t.Errorf("用户自定义的字段名不应改变: %q", f.Label)
		}
	}
}

/**
 * TestTransformErrorsFollowLanguage 验证处理失败的说明随语言变化，日志文本保持中文，底层原因两边一致。
 */
func TestTransformErrorsFollowLanguage(t *testing.T) {
	failing := map[string]string{
		"json_pretty": "{", "json_minify": "", "json_sort_keys": "[", "json_unescape": `"\x"`, "jwt_decode": "abc",
		"csv_to_json": "a,b", "json_to_csv": "{}", "strip_url_trackers": "not a url", "url_decode": "%zz",
		"url_query_to_json": "", "base64_decode": "%", "base64url_decode": "%", "hex_decode": "zz", "extract_first_json": "none",
	}
	errs := map[string]error{}
	for id, input := range failing {
		_, err := ApplyTransform(id, input)
		if err == nil {
			t.Fatalf("%s 应处理失败", id)
		}
		if usertext.Reason(err) != err.Error() {
			t.Errorf("%s 的中文说明应与原文一致: %q / %q", id, usertext.Reason(err), err)
		}
		errs[id] = err
	}
	_, regexErr := RegexReplace("a", RegexReplaceRequest{Pattern: "("})
	errs["regex"] = regexErr

	i18ntest.Use(t, "en")
	for id, err := range errs {
		if got := usertext.Reason(err); i18ntest.HasChinese(got) || strings.Contains(got, "{reason}") {
			t.Errorf("%s 的英文说明为 %q", id, got)
		}
		if !i18ntest.HasChinese(err.Error()) {
			t.Errorf("%s 的日志文本不应随语言变化: %q", id, err)
		}
	}
	if got := usertext.Reason(errs["json_pretty"]); got != "Invalid JSON: unexpected end of JSON input" {
		t.Errorf("JSON 错误说明为 %q", got)
	}
	if got := usertext.Reason(errs["json_to_csv"]); !strings.HasPrefix(got, "JSON to CSV needs an array of objects ([{...}]): ") {
		t.Errorf("花括号应原样显示: %q", got)
	}
}
