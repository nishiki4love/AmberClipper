package syntax

import (
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

func hasToken(tokens []Token, text string, kind TokenKind) bool {
	for _, tok := range tokens {
		if tok.Kind == kind && strings.Contains(tok.Text, text) {
			return true
		}
	}
	return false
}

/**
 * TestTokenizeCodeMultiLanguages 验证共享词法高亮器覆盖 Go、TS、Python、JSON、SQL、Shell、Swift、Rust、HTML 与 CSS。
 */
func TestTokenizeCodeMultiLanguages(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		wantText  string
		wantKind  TokenKind
		wantText2 string
		wantKind2 TokenKind
	}{
		{
			name:      "Go",
			src:       "func compute(n int) int {\n\t// 注释\n\treturn n + 42\n}",
			wantText:  "func",
			wantKind:  TokenKeyword,
			wantText2: "compute",
			wantKind2: TokenIdentifier,
		},
		{
			name:      "TypeScript",
			src:       "const fetchUser = async (id: number) => { return \"ok\"; }",
			wantText:  "async",
			wantKind:  TokenKeyword,
			wantText2: "\"ok\"",
			wantKind2: TokenLiteral,
		},
		{
			name:      "Python",
			src:       "# python comment\ndef greet(name):\n    return None",
			wantText:  "# python comment",
			wantKind:  TokenComment,
			wantText2: "None",
			wantKind2: TokenLiteral,
		},
		{
			name:      "JSON",
			src:       `{"name": "AmberClipper", "enabled": true, "count": 12}`,
			wantText:  `"name"`,
			wantKind:  TokenIdentifier,
			wantText2: "true",
			wantKind2: TokenLiteral,
		},
		{
			name:      "SQL",
			src:       "-- 查询记录\nSELECT id, title FROM clip_items WHERE deleted_at IS NULL;",
			wantText:  "SELECT",
			wantKind:  TokenKeyword,
			wantText2: "-- 查询记录",
			wantKind2: TokenComment,
		},
		{
			name:      "Shell",
			src:       "echo $HOME # 打印目录",
			wantText:  "echo",
			wantKind:  TokenKeyword,
			wantText2: "$HOME",
			wantKind2: TokenIdentifier,
		},
		{
			name:      "Swift",
			src:       "final actor PinStore { func load() throws -> Bool { return true } }",
			wantText:  "actor",
			wantKind:  TokenKeyword,
			wantText2: "PinStore",
			wantKind2: TokenIdentifier,
		},
		{
			name:      "Rust",
			src:       "pub fn stitch(mut count: usize) -> bool { /* ok */ true }",
			wantText:  "pub",
			wantKind:  TokenKeyword,
			wantText2: "/* ok */",
			wantKind2: TokenComment,
		},
		{
			name:      "HTML_CSS",
			src:       "<div class=\"card\">color: #C98A2C; padding: 12px;</div>",
			wantText:  "div",
			wantKind:  TokenIdentifier,
			wantText2: "#C98A2C",
			wantKind2: TokenLiteral,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			toks := TokenizeCode(tc.src)
			if len(toks) == 0 {
				t.Fatalf("词法扫描结果不应为空")
			}
			// 拼接全部 Token 必须严格等于原文（归一化 CRLF 后）。
			var rebuilt strings.Builder
			for _, tok := range toks {
				rebuilt.WriteString(tok.Text)
			}
			if rebuilt.String() != tc.src {
				t.Fatalf("Token 重建原文不一致: got=%q want=%q", rebuilt.String(), tc.src)
			}
			if !hasToken(toks, tc.wantText, tc.wantKind) {
				t.Fatalf("未匹配期望 Token (%q, %s)，实际: %+v", tc.wantText, tc.wantKind, toks)
			}
			if !hasToken(toks, tc.wantText2, tc.wantKind2) {
				t.Fatalf("未匹配第二期望 Token (%q, %s)，实际: %+v", tc.wantText2, tc.wantKind2, toks)
			}
		})
	}
}

/**
 * TestTemplateTokensAndThemeSpans 验证动态模板占位符扫描、行数截断与四套主题 Span 生成。
 */
func TestTemplateTokensAndThemeSpans(t *testing.T) {
	raw := "你好 {{input:姓名|访客}}，日期 {{date}}，未闭合 {{open"
	toks := TokenizeTemplate(raw)
	if !hasToken(toks, "{{input:姓名|访客}}", TokenTemplateVar) || !hasToken(toks, "{{date}}", TokenTemplateVar) {
		t.Fatalf("模板占位符扫描结果异常: %+v", toks)
	}
	if !hasToken(toks, "{{open", TokenPlain) {
		t.Fatalf("未闭合双大括号应保持 TokenPlain: %+v", toks)
	}

	preview := PreviewLines("line1\nline234567\nline3", 2, 6)
	if preview != "line1\nline23…" {
		t.Fatalf("PreviewLines 截断异常: got=%q", preview)
	}

	for _, th := range theme.AllThemes() {
		codeSpans := HighlightCodeSpans("func hello() { return true }", th, 0, 0)
		if len(codeSpans) < 3 {
			t.Fatalf("主题 %s 生成代码 Span 数量过少: %d", th.ID, len(codeSpans))
		}
		tplSpans := HighlightTemplateSpans("Hi {{uuid}}", th, 0, 0)
		if len(tplSpans) < 2 {
			t.Fatalf("主题 %s 生成模板 Span 数量过少: %d", th.ID, len(tplSpans))
		}
	}

	// 空文本安全返回单空格 Span，防止 ui.RichText 空切片异常。
	emptySpans := HighlightCodeSpans("", theme.WarmJadeAmber, 0, 0)
	if len(emptySpans) != 1 || emptySpans[0].Text != " " {
		t.Fatalf("空文本应返回安全兜底 Span: %+v", emptySpans)
	}
}
