package textlab

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

/**
 * TestRegistryAndStats 验证四大分类注册完整性、零宽字符检测清洗以及中英混排字词行统计。
 */
func TestRegistryAndStats(t *testing.T) {
	cats := AllCategories()
	if len(cats) != 4 {
		t.Fatalf("期望 4 大文本变换分类，实际=%d", len(cats))
	}
	all := AllTransforms()
	if len(all) < 55 {
		t.Fatalf("期望内置变换项完整覆盖 PRD 5.4 清单，实际仅=%d", len(all))
	}
	for _, cat := range cats {
		if cat.Label() == "" || cat.Label() == "其他" {
			t.Errorf("分类 %q 缺少有效中文标签", cat)
		}
		if len(TransformsByCategory(cat)) == 0 {
			t.Errorf("分类 %q 不应为空", cat)
		}
	}
	if _, err := ApplyTransform("non_existent_op", "abc"); !errors.Is(err, ErrUnknownTransform) {
		t.Fatalf("未知变换 ID 应返回 ErrUnknownTransform，实际=%v", err)
	}

	raw := "\uFEFFhello\u200B世界\u200D 2027\n第二行"
	if zw := DetectZeroWidth(raw); zw != 3 {
		t.Fatalf("期望检测到 3 个零宽字符，实际=%d", zw)
	}
	cleaned := StripZeroWidth(raw)
	if cleaned != "hello世界 2027\n第二行" || DetectZeroWidth(cleaned) != 0 {
		t.Fatalf("清除零宽字符结果异常: %q", cleaned)
	}

	stats := ComputeTextStats(raw)
	if stats.Lines != 2 || stats.ZeroWidthCount != 3 || stats.Words != 7 || stats.Bytes != len(raw) {
		t.Fatalf("统计结果不符合预期: %+v", stats)
	}
	if empty := ComputeTextStats(""); empty.Lines != 0 || empty.Chars != 0 {
		t.Fatalf("空串统计应全为 0: %+v", empty)
	}
}

/**
 * TestCleanAndCasingTransforms 逐项验证清洗排版（9 项）与大小写命名（10 项）变换。
 */
func TestCleanAndCasingTransforms(t *testing.T) {
	cases := []struct {
		id    string
		input string
		want  string
	}{
		{"clean_zero_width", "a\u200Bb\uFEFFc", "abc"},
		{"normalize_punctuation", `你好,"世界"!`, `你好，“世界”！`},
		{"strip_markdown", "# 标题\n- **加粗** [文档](https://example.com) `code`", "标题\n加粗 文档 code"},
		{"strip_html", "<p>Hello &amp; <b>World</b></p><script>alert(1)</script>", "Hello & World"},
		{"strip_ansi", "\x1b[32mPASS\x1b[0m ok", "PASS ok"},
		{"trim_whitespace", "  hello  \n  world   \n", "hello\n  world"},
		{"collapse_whitespace", "a   b\t\tc\n\n\n\nd", "a b c\n\nd"},
		{"fullwidth_to_halfwidth", "ＡＢＣ１２３　（！）", "ABC123 (!)"},
		{"pangu_spacing", "使用Go1.27开发AmberClipper工具", "使用 Go1.27 开发 AmberClipper 工具"},
		{"case_upper", "AmberClipper", "AMBERCLIPPER"},
		{"case_lower", "AmberClipper", "amberclipper"},
		{"case_title", "hello amber_clipper world", "Hello Amber_Clipper World"},
		{"case_sentence", "HELLO WORLD. SECOND LINE!", "Hello world. Second line!"},
		{"case_camel", "paste_queue_item\nHTTPServerURL", "pasteQueueItem\nhttpServerUrl"},
		{"case_pascal", "paste-queue-item", "PasteQueueItem"},
		{"case_snake", "PasteQueueItemV2", "paste_queue_item_v_2"},
		{"case_screaming_snake", "pasteQueueItem", "PASTE_QUEUE_ITEM"},
		{"case_kebab", "PasteQueueItem", "paste-queue-item"},
		{"case_dot", "paste_queue_item", "paste.queue.item"},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got, err := ApplyTransform(tc.id, tc.input)
			if err != nil {
				t.Fatalf("ApplyTransform(%q) 报错: %v", tc.id, err)
			}
			if got != tc.want {
				t.Errorf("ApplyTransform(%q) = %q, want %q", tc.id, got, tc.want)
			}
		})
	}
}

/**
 * TestDevFormatTransforms 逐项验证开发格式（JSON/SQL/JWT/CSV/URL参数/追踪清洗）与全部编解码变换。
 */
func TestDevFormatTransforms(t *testing.T) {
	// JSON 系列
	if got, err := ApplyTransform("json_minify", "{\n  \"b\": 2,\n  \"a\": 1\n}"); err != nil || got != `{"b":2,"a":1}` {
		t.Fatalf("json_minify 异常: got=%q err=%v", got, err)
	}
	if got, err := ApplyTransform("json_pretty", `{"a":1}`); err != nil || !strings.Contains(got, "\n  \"a\": 1\n") {
		t.Fatalf("json_pretty 异常: got=%q err=%v", got, err)
	}
	if got, err := ApplyTransform("json_sort_keys", `{"z":1,"a":{"d":4,"b":2}}`); err != nil || strings.Index(got, `"a"`) > strings.Index(got, `"z"`) {
		t.Fatalf("json_sort_keys 异常: got=%q err=%v", got, err)
	}
	escaped, err := ApplyTransform("json_escape", "line1\n\"quote\"")
	if err != nil || escaped != `"line1\n\"quote\""` {
		t.Fatalf("json_escape 异常: got=%q err=%v", escaped, err)
	}
	if unesc, err := ApplyTransform("json_unescape", escaped); err != nil || unesc != "line1\n\"quote\"" {
		t.Fatalf("json_unescape 异常: got=%q err=%v", unesc, err)
	}

	// SQL 格式化与压缩（保护字符串字面量内的空格）
	sqlRaw := "select id, title from clip_items where title = 'hello   from' and deleted_at is null order by id desc limit 10"
	formattedSQL, err := ApplyTransform("sql_format", sqlRaw)
	if err != nil || !strings.Contains(formattedSQL, "SELECT") || !strings.Contains(formattedSQL, "\nFROM") || !strings.Contains(formattedSQL, "'hello   from'") {
		t.Fatalf("sql_format 异常: got=%q err=%v", formattedSQL, err)
	}
	minifiedSQL, err := ApplyTransform("sql_minify", formattedSQL)
	if err != nil || strings.Contains(minifiedSQL, "\n") || !strings.Contains(minifiedSQL, "'hello   from'") {
		t.Fatalf("sql_minify 异常: got=%q err=%v", minifiedSQL, err)
	}

	// JWT 本地解码
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	p := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"u1","exp":1893456000}`))
	jwtOut, err := ApplyTransform("jwt_decode", "Bearer "+h+"."+p+".sig123")
	if err != nil || !strings.Contains(jwtOut, `"sub": "u1"`) || !strings.Contains(jwtOut, `"timestamps_utc"`) {
		t.Fatalf("jwt_decode 异常: got=%q err=%v", jwtOut, err)
	}

	// CSV <-> JSON 互转
	csvInput := "name,role\nAlice,Dev\nBob,Design"
	jsonFromCSV, err := ApplyTransform("csv_to_json", csvInput)
	if err != nil || !json.Valid([]byte(jsonFromCSV)) || !strings.Contains(jsonFromCSV, `"Alice"`) {
		t.Fatalf("csv_to_json 异常: got=%q err=%v", jsonFromCSV, err)
	}
	csvFromJSON, err := ApplyTransform("json_to_csv", jsonFromCSV)
	if err != nil || csvFromJSON != "name,role\nAlice,Dev\nBob,Design" {
		t.Fatalf("json_to_csv 异常: got=%q err=%v", csvFromJSON, err)
	}

	// URL 参数转 JSON 与追踪参数清洗
	qJSON, err := ApplyTransform("url_query_to_json", "https://example.com/search?q=amber&tag=go&tag=ui")
	if err != nil || !strings.Contains(qJSON, `"q": "amber"`) || !strings.Contains(qJSON, `"ui"`) {
		t.Fatalf("url_query_to_json 异常: got=%q err=%v", qJSON, err)
	}
	cleanURL, err := ApplyTransform("strip_url_trackers", "https://example.com/p?id=42&utm_source=x&fbclid=abc")
	if err != nil || cleanURL != "https://example.com/p?id=42" {
		t.Fatalf("strip_url_trackers 异常: got=%q err=%v", cleanURL, err)
	}

	// 全套编解码往返
	roundTrips := [][3]string{
		{"url_encode", "url_decode", "hello 世界 & 100%"},
		{"base64_encode", "base64_decode", "AmberClipper 纯本地离线"},
		{"base64url_encode", "base64url_decode", "token+payload/with=chars"},
		{"html_escape", "html_unescape", `<div class="a">1 & 2</div>`},
		{"hex_encode", "hex_decode", "Go 1.27"},
		{"unicode_escape", "unicode_unescape", "琥珀 Amber 2027"},
	}
	for _, rt := range roundTrips {
		enc, err := ApplyTransform(rt[0], rt[2])
		if err != nil || enc == rt[2] {
			t.Fatalf("%s 编码异常: enc=%q err=%v", rt[0], enc, err)
		}
		dec, err := ApplyTransform(rt[1], enc)
		if err != nil || dec != rt[2] {
			t.Fatalf("%s -> %s 往返不一致: got=%q want=%q err=%v", rt[0], rt[1], dec, rt[2], err)
		}
	}
}

/**
 * TestLinesExtractAndSensitiveMaskTransforms 验证行处理、多类信息提取与敏感信息脱敏变换。
 */
func TestLinesExtractAndSensitiveMaskTransforms(t *testing.T) {
	if got, _ := ApplyTransform("lines_sort_asc", "c\na\nb"); got != "a\nb\nc" {
		t.Fatalf("lines_sort_asc 异常: %q", got)
	}
	if got, _ := ApplyTransform("lines_sort_desc", "a\nc\nb"); got != "c\nb\na" {
		t.Fatalf("lines_sort_desc 异常: %q", got)
	}
	if got, _ := ApplyTransform("lines_sort_length", "longword\na\nmid"); got != "a\nmid\nlongword" {
		t.Fatalf("lines_sort_length 异常: %q", got)
	}
	if got, _ := ApplyTransform("lines_dedupe", "b\na\nb\nc\na"); got != "b\na\nc" {
		t.Fatalf("lines_dedupe 异常: %q", got)
	}
	if got, _ := ApplyTransform("lines_reverse", "1\n2\n3"); got != "3\n2\n1" {
		t.Fatalf("lines_reverse 异常: %q", got)
	}
	numbered, _ := ApplyTransform("lines_add_numbers", "alpha\nbeta")
	if numbered != "1. alpha\n2. beta" {
		t.Fatalf("lines_add_numbers 异常: %q", numbered)
	}
	if unnumbered, _ := ApplyTransform("lines_remove_numbers", numbered); unnumbered != "alpha\nbeta" {
		t.Fatalf("lines_remove_numbers 异常: %q", unnumbered)
	}
	if bullets, _ := ApplyTransform("lines_to_bullets", "one\n\ntwo"); bullets != "- one\n- two" {
		t.Fatalf("lines_to_bullets 异常: %q", bullets)
	}
	if sqlIn, _ := ApplyTransform("lines_to_sql_in", "a\nb'c\n"); sqlIn != "('a', 'b''c')" {
		t.Fatalf("lines_to_sql_in 异常: %q", sqlIn)
	}
	if splitComma, _ := ApplyTransform("lines_split_comma", "甲，乙, 丙"); splitComma != "甲\n乙\n丙" {
		t.Fatalf("lines_split_comma 异常: %q", splitComma)
	}

	sample := `日志: 访问 https://api.amber.dev/v1/items?ok=1 节点 10.0.0.8 与非法 999.1.1.1，
联系 dev@amber.dev 手机 13812345678，主题色 #C98A2C 与 oklch(0.66 0.13 78)，
密钥 sk-live-9a8b7c6d5e4f3a2b1c0d7a9f 载荷 {"code":200,"msg":"ok"} 耗时 -12.5ms`

	if got, _ := ApplyTransform("extract_emails", sample); got != "dev@amber.dev" {
		t.Fatalf("extract_emails 异常: %q", got)
	}
	if got, _ := ApplyTransform("extract_urls", sample); got != "https://api.amber.dev/v1/items?ok=1" {
		t.Fatalf("extract_urls 异常: %q", got)
	}
	if got, _ := ApplyTransform("extract_ipv4", sample); got != "10.0.0.8" {
		t.Fatalf("extract_ipv4 异常: %q", got)
	}
	if got, _ := ApplyTransform("extract_colors", sample); !strings.Contains(got, "#C98A2C") || !strings.Contains(got, "oklch(0.66 0.13 78)") {
		t.Fatalf("extract_colors 异常: %q", got)
	}
	if got, _ := ApplyTransform("extract_numbers", sample); !strings.Contains(got, "-12.5") || !strings.Contains(got, "200") {
		t.Fatalf("extract_numbers 异常: %q", got)
	}
	if got, _ := ApplyTransform("extract_domains", sample); !strings.Contains(got, "api.amber.dev") {
		t.Fatalf("extract_domains 异常: %q", got)
	}
	if got, _ := ApplyTransform("extract_phones", sample); got != "13812345678" {
		t.Fatalf("extract_phones 异常: %q", got)
	}
	if got, err := ApplyTransform("extract_first_json", sample); err != nil || !strings.Contains(got, `"code": 200`) {
		t.Fatalf("extract_first_json 异常: got=%q err=%v", got, err)
	}
	masked, err := ApplyTransform("mask_sensitive", sample)
	if err != nil || strings.Contains(masked, "13812345678") || strings.Contains(masked, "dev@amber.dev") || strings.Contains(masked, "9a8b7c6d5e4f") {
		t.Fatalf("mask_sensitive 应脱敏密钥、手机号与邮箱: %q (err=%v)", masked, err)
	}
}

/**
 * TestRegexReplace 验证正则查找替换的全量/单次替换、标志位、捕获组展开、偏移区间与非法语法报错。
 */
func TestRegexReplace(t *testing.T) {
	input := "Item-1: Alpha\nitem-2: Beta"

	resAll, err := RegexReplace(input, RegexReplaceRequest{
		Pattern:         `^(item)-(\d+)`,
		Replacement:     `[$2:$1]`,
		CaseInsensitive: true,
		Multiline:       true,
		ReplaceAll:      true,
	})
	if err != nil {
		t.Fatalf("RegexReplace 全量替换失败: %v", err)
	}
	if resAll.MatchCount != 2 || resAll.Output != "[1:Item]: Alpha\n[2:item]: Beta" {
		t.Fatalf("全量替换结果异常: %+v", resAll)
	}
	for _, sp := range resAll.Matches {
		if input[sp.Start:sp.End] != sp.Match {
			t.Errorf("匹配偏移区间不准确: %+v", sp)
		}
	}

	resSingle, err := RegexReplace(input, RegexReplaceRequest{
		Pattern:         `item-\d+`,
		Replacement:     `X`,
		CaseInsensitive: true,
		ReplaceAll:      false,
	})
	if err != nil || resSingle.MatchCount != 2 || resSingle.Output != "X: Alpha\nitem-2: Beta" {
		t.Fatalf("单次替换结果异常: %+v err=%v", resSingle, err)
	}

	if _, err := RegexReplace(input, RegexReplaceRequest{Pattern: `([unclosed`}); err == nil {
		t.Fatalf("非法正则表达式必须返回语法错误")
	}
}

/**
 * TestTemplateParseAndRender 验证动态模板变量解析、同名交互字段去重联动、内置变量求值与 JSX 抗误判。
 */
func TestTemplateParseAndRender(t *testing.T) {
	raw := "发布单 {{uuid}} · 日期 {{date}} {{datetime}}\n负责人：{{input:负责人|Robin}}，复核：{{input:负责人}}，备注：{{clipboard}}\n自定义：{{环境}}"
	spec := ParseTemplate(raw)

	if len(spec.BuiltinFields) != 4 {
		t.Fatalf("期望 4 个内置变量，实际=%+v", spec.BuiltinFields)
	}
	if len(spec.InputFields) != 2 {
		t.Fatalf("同名交互字段应去重为 2 个输入项（负责人 + 环境），实际=%+v", spec.InputFields)
	}
	if spec.InputFields[0].Key != "负责人" || spec.InputFields[0].DefaultValue != "Robin" {
		t.Fatalf("交互字段解析异常: %+v", spec.InputFields[0])
	}

	fixedTime := time.Date(2027, 1, 1, 12, 34, 56, 0, time.UTC)
	evalCtx := TemplateEvalContext{
		Now:           func() time.Time { return fixedTime },
		UUIDGen:       func() string { return "00000000-0000-4000-8000-000000000001" },
		ClipboardText: "来自剪贴板的日志",
	}

	// 未传负责人时使用默认值 Robin，显式传入环境时联动替换。
	renderedDefault, err := RenderTemplate(raw, map[string]string{"环境": "Production"}, evalCtx)
	if err != nil {
		t.Fatalf("RenderTemplate 默认值渲染失败: %v", err)
	}
	wantDefault := "发布单 00000000-0000-4000-8000-000000000001 · 日期 2027-01-01 2027-01-01 12:34:56\n负责人：Robin，复核：Robin，备注：来自剪贴板的日志\n自定义：Production"
	if renderedDefault != wantDefault {
		t.Fatalf("默认值渲染结果不符:\ngot:  %q\nwant: %q", renderedDefault, wantDefault)
	}

	// 显式覆写同名交互字段时，两处同时联动替换。
	renderedOverride, err := RenderTemplate(raw, map[string]string{"负责人": "Alice", "环境": "Staging"}, evalCtx)
	if err != nil || !strings.Contains(renderedOverride, "负责人：Alice，复核：Alice") {
		t.Fatalf("同名字段联动替换失败: got=%q err=%v", renderedOverride, err)
	}

	// 确认 JSX 内联对象不被误判为动态模板变量。
	jsx := `<div style={{ color: 'red' }}>ok</div>`
	if jsxSpec := ParseTemplate(jsx); len(jsxSpec.Fields) != 0 {
		t.Fatalf("JSX 内联样式不应解析为动态模板字段: %+v", jsxSpec.Fields)
	}
}
