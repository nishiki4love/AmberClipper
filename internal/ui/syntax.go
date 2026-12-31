/**
 * @file internal/ui/syntax.go
 * @description 轻量级离线多色语法高亮与动态模板变量高亮扫描器。
 * 严格遵循 DESIGN.md 与 Stitch 设计稿的克制着色策略：
 * 关键字着 StatusKeyword（紫）、函数与标识符声明着 StatusInfo（蓝/主题复用色）、
 * 字面量与模板占位符着 AccentText（主题焦点色）、普通符号着 TextPrimary。
 */
package ui

import (
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/** codeKeywords 涵盖 Go / TypeScript / JavaScript / Python / Swift / SQL 等常用关键字。 */
var codeKeywords = map[string]bool{
	"const": true, "let": true, "var": true, "func": true, "function": true,
	"return": true, "if": true, "else": true, "for": true, "range": true,
	"switch": true, "case": true, "default": true, "break": true, "continue": true,
	"type": true, "struct": true, "interface": true, "package": true, "import": true,
	"export": true, "from": true, "class": true, "extends": true, "async": true,
	"await": true, "try": true, "catch": true, "throw": true, "new": true,
	"defer": true, "go": true, "select": true, "chan": true, "map": true,
	"def": true, "elif": true, "with": true, "as": true, "pass": true,
	"yield": true, "lambda": true, "fn": true, "pub": true, "mut": true,
	"SELECT": true, "FROM": true, "WHERE": true, "INSERT": true, "UPDATE": true,
	"DELETE": true, "JOIN": true, "ORDER": true, "GROUP": true, "BY": true,
}

/** codeLiterals 涵盖常见布尔与空值字面量，渲染为主题焦点强调色。 */
var codeLiterals = map[string]bool{
	"null": true, "nil": true, "true": true, "false": true,
	"True": true, "False": true, "None": true, "undefined": true,
}

/** codeDeclKeywords 记录其后紧跟的标识符应高亮为声明名（StatusInfo）的引导关键字。 */
var codeDeclKeywords = map[string]bool{
	"const": true, "let": true, "var": true, "func": true, "function": true,
	"type": true, "class": true, "def": true, "fn": true, "package": true,
}

/**
 * highlightCodeSpans 将代码文本切分为克制多色等宽 ui.Span 序列，供 ui.RichText 渲染。
 * @param raw 原始代码文本。
 * @param t 当前语义主题 Token。
 * @param maxLines 最多保留行数，<= 0 表示不裁剪行数。
 * @param maxLineRunes 单行最大字符数，<= 0 表示不截断。
 * @returns 带主题颜色与等宽字体的 ui.Span 切片。
 */
func highlightCodeSpans(raw string, t theme.Theme, maxLines, maxLineRunes int) []ui.Span {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if maxLines > 0 {
		text = previewLines(text, maxLines, maxLineRunes)
	}
	if text == "" {
		return []ui.Span{{
			Text:  " ",
			Style: s.TextColor(t.TextPrimary.ToStyleColor()),
		}}
	}

	kwStyle := s.TextColor(t.StatusKeyword.ToStyleColor())
	idStyle := s.TextColor(t.StatusInfo.ToStyleColor())
	litStyle := s.TextColor(t.AccentText.ToStyleColor())
	cmtStyle := s.TextColor(t.TextSubtle.ToStyleColor())
	plainStyle := s.TextColor(t.TextPrimary.ToStyleColor())

	runes := []rune(text)
	n := len(runes)
	spans := make([]ui.Span, 0, 32)
	prevWasDecl := false

	appendSpan := func(str string, st s.Attr) {
		if str == "" {
			return
		}
		spans = append(spans, ui.Span{Text: str, Style: st})
	}

	i := 0
	for i < n {
		r := runes[i]

		// 1. 单行注释（// 或 #）。
		if (r == '/' && i+1 < n && runes[i+1] == '/') || (r == '#' && (i == 0 || runes[i-1] == '\n' || runes[i-1] == ' ' || runes[i-1] == '\t')) {
			start := i
			for i < n && runes[i] != '\n' {
				i++
			}
			appendSpan(string(runes[start:i]), cmtStyle)
			prevWasDecl = false
			continue
		}

		// 2. 字符串字面量（"..." / '...' / `...`）。
		if r == '"' || r == '\'' || r == '`' {
			quote := r
			start := i
			i++
			for i < n {
				if runes[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if runes[i] == quote {
					i++
					break
				}
				if runes[i] == '\n' && quote != '`' {
					break
				}
				i++
			}
			appendSpan(string(runes[start:i]), litStyle)
			prevWasDecl = false
			continue
		}

		// 3. 数值字面量。
		if unicode.IsDigit(r) && (i == 0 || !isIdentPart(runes[i-1])) {
			start := i
			for i < n && (unicode.IsDigit(runes[i]) || runes[i] == '.' || runes[i] == '_' ||
				runes[i] == 'x' || runes[i] == 'X' ||
				(runes[i] >= 'a' && runes[i] <= 'f') || (runes[i] >= 'A' && runes[i] <= 'F')) {
				i++
			}
			appendSpan(string(runes[start:i]), litStyle)
			prevWasDecl = false
			continue
		}

		// 4. 标识符 / 关键字 / 函数名。
		if isIdentStart(r) {
			start := i
			for i < n && isIdentPart(runes[i]) {
				i++
			}
			word := string(runes[start:i])
			nextNonSpace := rune(0)
			for j := i; j < n; j++ {
				if runes[j] != ' ' && runes[j] != '\t' {
					nextNonSpace = runes[j]
					break
				}
			}
			switch {
			case codeKeywords[word]:
				appendSpan(word, kwStyle)
				prevWasDecl = codeDeclKeywords[word]
			case codeLiterals[word]:
				appendSpan(word, litStyle)
				prevWasDecl = false
			case prevWasDecl || nextNonSpace == '(':
				appendSpan(word, idStyle)
				prevWasDecl = false
			default:
				appendSpan(word, plainStyle)
				prevWasDecl = false
			}
			continue
		}

		// 5. 空白与标点符号合并为普通文本段。
		start := i
		i++
		for i < n {
			nr := runes[i]
			if isIdentStart(nr) || unicode.IsDigit(nr) || nr == '"' || nr == '\'' || nr == '`' || nr == '#' ||
				(nr == '/' && i+1 < n && runes[i+1] == '/') {
				break
			}
			if nr == '\n' || nr == ';' || nr == '=' || nr == '(' || nr == ')' || nr == '{' || nr == '}' {
				prevWasDecl = false
			}
			i++
		}
		seg := string(runes[start:i])
		if strings.TrimSpace(seg) != "" {
			prevWasDecl = false
		}
		appendSpan(seg, plainStyle)
	}

	return spans
}

/**
 * highlightTemplateSpans 将动态模板文本中的 {{...}} 占位符高亮为 AccentText，普通文字保持 TextPrimary。
 * @param raw 原始模板正文。
 * @param t 当前语义主题 Token。
 * @param maxLines 最多保留行数，<= 0 表示不裁剪。
 * @param maxLineRunes 单行最大字符数。
 * @returns 带主题焦点色高亮占位符的 ui.Span 切片。
 */
func highlightTemplateSpans(raw string, t theme.Theme, maxLines, maxLineRunes int) []ui.Span {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if maxLines > 0 {
		text = previewLines(text, maxLines, maxLineRunes)
	}
	if text == "" {
		return []ui.Span{{
			Text:  " ",
			Style: s.TextColor(t.TextPrimary.ToStyleColor()),
		}}
	}

	plainStyle := s.TextColor(t.TextPrimary.ToStyleColor())
	varStyle := s.Of(
		s.Font(theme.NativeMonoFontStack),
		s.FontWeight(s.Semibold),
		s.TextColor(t.AccentText.ToStyleColor()),
	)

	spans := make([]ui.Span, 0, 12)
	rest := text
	for len(rest) > 0 {
		openIdx := strings.Index(rest, "{{")
		if openIdx < 0 {
			spans = append(spans, ui.Span{Text: rest, Style: plainStyle})
			break
		}
		if openIdx > 0 {
			spans = append(spans, ui.Span{Text: rest[:openIdx], Style: plainStyle})
		}
		closeRel := strings.Index(rest[openIdx+2:], "}}")
		if closeRel < 0 {
			spans = append(spans, ui.Span{Text: rest[openIdx:], Style: plainStyle})
			break
		}
		endIdx := openIdx + 2 + closeRel + 2
		spans = append(spans, ui.Span{Text: rest[openIdx:endIdx], Style: varStyle})
		rest = rest[endIdx:]
	}
	return spans
}

/**
 * isIdentStart 判断字符是否可作为程序标识符首字符。
 */
func isIdentStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

/**
 * isIdentPart 判断字符是否可作为程序标识符续接字符。
 */
func isIdentPart(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}
