/**
 * Package syntax 提供 AmberClipper 共享的纯 Go 离线词法高亮与动态模板变量扫描能力。
 *
 * 本包不依赖 internal/ui，供桌面代码便利贴（internal/pin）与主面板/速览（internal/ui）
 * 统一复用，严格遵循 DESIGN.md 低饱和克制着色策略：
 * 关键字着 StatusKeyword、声明/函数/标签名着 StatusInfo、字面量与模板变量着 AccentText、
 * 注释着 TextSubtle、普通符号着 TextPrimary。
 */
package syntax

import (
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * TokenKind 标识离线词法扫描器输出的语法单元语义分类。
 */
type TokenKind string

const (
	/** TokenPlain 表示普通文本、空白与常规标点运算符。 */
	TokenPlain TokenKind = "plain"
	/** TokenKeyword 表示编程语言关键字、控制流与 SQL 保留字。 */
	TokenKeyword TokenKind = "keyword"
	/** TokenIdentifier 表示函数调用名、声明标识符、HTML 标签名与 CSS 属性名。 */
	TokenIdentifier TokenKind = "identifier"
	/** TokenLiteral 表示字符串、数值、布尔与空值字面量以及 CSS 颜色值。 */
	TokenLiteral TokenKind = "literal"
	/** TokenComment 表示单行注释与块级注释。 */
	TokenComment TokenKind = "comment"
	/** TokenTemplateVar 表示动态模板中的 {{...}} 占位符变量。 */
	TokenTemplateVar TokenKind = "template_var"
)

/**
 * Token 表示词法扫描器产出的单个不可变语法片段。
 */
type Token struct {
	/** Text 为该词法单元在原文中的原始字符序列。 */
	Text string
	/** Kind 为该词法单元对应的语义类别。 */
	Kind TokenKind
}

/**
 * codeKeywords 涵盖 Go / JS / TS / Python / JSON / SQL / Shell / Swift / Rust / CSS 等常用关键字。
 */
var codeKeywords = map[string]bool{
	// Go / JS / TS / Swift / Rust 通用控制流与声明
	"const": true, "let": true, "var": true, "func": true, "function": true,
	"return": true, "if": true, "else": true, "for": true, "range": true,
	"switch": true, "case": true, "default": true, "break": true, "continue": true,
	"type": true, "struct": true, "interface": true, "package": true, "import": true,
	"export": true, "from": true, "class": true, "extends": true, "implements": true,
	"async": true, "await": true, "try": true, "catch": true, "finally": true,
	"throw": true, "throws": true, "rethrows": true, "new": true, "defer": true,
	"go": true, "select": true, "chan": true, "map": true, "guard": true,
	"enum": true, "protocol": true, "extension": true, "actor": true, "final": true,
	"private": true, "public": true, "internal": true, "static": true, "override": true,
	"fn": true, "pub": true, "mut": true, "impl": true, "trait": true, "mod": true,
	"use": true, "match": true, "loop": true, "while": true, "where": true,
	"in": true, "of": true, "typeof": true, "instanceof": true, "readonly": true,
	"enum_case": false,
	// Python
	"def": true, "elif": true, "with": true, "as": true, "pass": true,
	"yield": true, "lambda": true, "raise": true, "except": true, "and": true,
	"or": true, "not": true, "is": true, "global": true, "nonlocal": true,
	// Shell
	"then": true, "fi": true, "do": true, "done": true, "esac": true,
	"echo": true, "local": true, "shift": true, "exit": true, "source": true,
	// SQL（大写与小写常用关键字）
	"SELECT": true, "FROM": true, "WHERE": true, "INSERT": true, "INTO": true,
	"VALUES": true, "UPDATE": true, "SET": true, "DELETE": true, "CREATE": true,
	"TABLE": true, "INDEX": true, "ALTER": true, "DROP": true, "JOIN": true,
	"LEFT": true, "RIGHT": true, "INNER": true, "OUTER": true, "ON": true,
	"ORDER": true, "GROUP": true, "BY": true, "HAVING": true, "LIMIT": true,
	"OFFSET": true, "AS": true, "AND": true, "OR": true, "NOT": true,
	"DISTINCT": true, "UNION": true, "EXISTS": true,
	"select_sql": false,
}

/**
 * codeLiterals 涵盖常见布尔值、空值与特殊常量字面量。
 */
var codeLiterals = map[string]bool{
	"null": true, "nil": true, "true": true, "false": true,
	"True": true, "False": true, "None": true, "undefined": true,
	"NULL": true, "TRUE": true, "FALSE": true, "NaN": true, "Infinity": true,
	"self": true, "Self": true, "this": true, "super": true,
}

/**
 * codeDeclKeywords 记录其后紧跟的标识符应归类为 TokenIdentifier 的声明引导词。
 */
var codeDeclKeywords = map[string]bool{
	"const": true, "let": true, "var": true, "func": true, "function": true,
	"type": true, "class": true, "def": true, "fn": true, "package": true,
	"struct": true, "enum": true, "protocol": true, "trait": true, "interface": true,
	"mod": true, "extension": true, "actor": true,
}

/**
 * PreviewLines 规范化换行符并按最大行数与单行最大字符数安全截断预览文本。
 * @param text 原始文本。
 * @param maxLines 最多保留行数（<= 0 表示不限制行数）。
 * @param maxLineRunes 单行最大码点数（<= 0 表示不截断单行）。
 * @returns 截断后的展示文本。
 */
func PreviewLines(text string, maxLines, maxLineRunes int) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	if maxLines <= 0 && maxLineRunes <= 0 {
		return norm
	}
	lines := strings.Split(norm, "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	if maxLineRunes > 0 {
		for i, line := range lines {
			runes := []rune(line)
			if len(runes) > maxLineRunes {
				lines[i] = string(runes[:maxLineRunes]) + "…"
			}
		}
	}
	return strings.Join(lines, "\n")
}

/**
 * TokenizeCode 将多语言代码文本扫描为有序的语义 Token 切片。
 * 支持 Go、JS/TS、Python、JSON、SQL、Shell、Swift、Rust、HTML 与 CSS 常见语法结构。
 * @param raw 原始代码字符串。
 * @returns 非空相邻同类型已合并的 Token 切片。
 */
func TokenizeCode(raw string) []Token {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if text == "" {
		return nil
	}

	runes := []rune(text)
	n := len(runes)
	tokens := make([]Token, 0, 32)
	prevWasDecl := false

	appendTok := func(str string, kind TokenKind) {
		if str == "" {
			return
		}
		if len(tokens) > 0 && tokens[len(tokens)-1].Kind == kind {
			tokens[len(tokens)-1].Text += str
			return
		}
		tokens = append(tokens, Token{Text: str, Kind: kind})
	}

	i := 0
	for i < n {
		r := runes[i]

		// 1. 块注释 /* ... */。
		if r == '/' && i+1 < n && runes[i+1] == '*' {
			start := i
			i += 2
			for i < n {
				if runes[i] == '*' && i+1 < n && runes[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			appendTok(string(runes[start:i]), TokenComment)
			prevWasDecl = false
			continue
		}

		// 2. HTML 注释 <!-- ... -->。
		if r == '<' && i+3 < n && runes[i+1] == '!' && runes[i+2] == '-' && runes[i+3] == '-' {
			start := i
			i += 4
			for i < n {
				if runes[i] == '-' && i+2 < n && runes[i+1] == '-' && runes[i+2] == '>' {
					i += 3
					break
				}
				i++
			}
			appendTok(string(runes[start:i]), TokenComment)
			prevWasDecl = false
			continue
		}

		// 3. 单行注释（//、SQL 的 -- 空格、以及 Shell/Python 的 #）。
		isSlashComment := r == '/' && i+1 < n && runes[i+1] == '/'
		isSQLComment := r == '-' && i+1 < n && runes[i+1] == '-' && (i+2 >= n || runes[i+2] == ' ' || runes[i+2] == '\t' || runes[i+2] == '\n')
		isHashComment := r == '#' && isHashCommentStart(runes, i)
		if isSlashComment || isSQLComment || isHashComment {
			start := i
			for i < n && runes[i] != '\n' {
				i++
			}
			appendTok(string(runes[start:i]), TokenComment)
			prevWasDecl = false
			continue
		}

		// 4. CSS 十六进制色值字面量（如 #C98A2C）。
		if r == '#' && i+1 < n && isHexDigit(runes[i+1]) {
			start := i
			i++
			for i < n && isHexDigit(runes[i]) {
				i++
			}
			appendTok(string(runes[start:i]), TokenLiteral)
			prevWasDecl = false
			continue
		}

		// 5. HTML 标签名（如 <div、</span）。
		if r == '<' && i+1 < n && (isHTMLTagStart(runes[i+1]) || (runes[i+1] == '/' && i+2 < n && isHTMLTagStart(runes[i+2]))) {
			if runes[i+1] == '/' {
				appendTok("</", TokenPlain)
				i += 2
			} else {
				appendTok("<", TokenPlain)
				i++
			}
			start := i
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '-' || runes[i] == ':') {
				i++
			}
			appendTok(string(runes[start:i]), TokenIdentifier)
			prevWasDecl = false
			continue
		}

		// 6. 字符串字面量（"..." / '...' / `...`），支持 JSON 键名识别为 TokenIdentifier。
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
			kind := TokenLiteral
			if quote == '"' && nextNonSpaceRune(runes, i) == ':' {
				kind = TokenIdentifier
			}
			appendTok(string(runes[start:i]), kind)
			prevWasDecl = false
			continue
		}

		// 7. 数值字面量（含十六进制与常见 CSS 单位后缀如 px/rem/%）。
		if unicode.IsDigit(r) && (i == 0 || !isIdentPart(runes[i-1])) {
			start := i
			for i < n && (unicode.IsDigit(runes[i]) || runes[i] == '.' || runes[i] == '_' ||
				runes[i] == 'x' || runes[i] == 'X' ||
				(runes[i] >= 'a' && runes[i] <= 'f') || (runes[i] >= 'A' && runes[i] <= 'F')) {
				i++
			}
			if i < n && (runes[i] == '%' || (runes[i] == 'p' && i+1 < n && runes[i+1] == 'x')) {
				if runes[i] == '%' {
					i++
				} else {
					i += 2
				}
			}
			appendTok(string(runes[start:i]), TokenLiteral)
			prevWasDecl = false
			continue
		}

		// 8. 标识符 / 关键字 / 函数名 / CSS 属性名 / Shell 变量。
		if isIdentStart(r) {
			start := i
			for i < n && (isIdentPart(runes[i]) || (runes[i] == '-' && i+1 < n && unicode.IsLetter(runes[i+1]) && nextColonOnLine(runes, i))) {
				i++
			}
			word := string(runes[start:i])
			nextNS := nextNonSpaceRune(runes, i)
			switch {
			case codeKeywords[word]:
				appendTok(word, TokenKeyword)
				prevWasDecl = codeDeclKeywords[word]
			case codeLiterals[word]:
				appendTok(word, TokenLiteral)
				prevWasDecl = false
			case strings.HasPrefix(word, "$") && len(word) > 1:
				appendTok(word, TokenIdentifier)
				prevWasDecl = false
			case prevWasDecl || nextNS == '(' || (nextNS == ':' && strings.ContainsRune(word, '-')):
				appendTok(word, TokenIdentifier)
				prevWasDecl = false
			default:
				appendTok(word, TokenPlain)
				prevWasDecl = false
			}
			continue
		}

		// 9. 普通标点与空白符号。
		start := i
		i++
		for i < n {
			nr := runes[i]
			if isIdentStart(nr) || unicode.IsDigit(nr) || nr == '"' || nr == '\'' || nr == '`' || nr == '#' || nr == '<' ||
				(nr == '/' && i+1 < n && (runes[i+1] == '/' || runes[i+1] == '*')) ||
				(nr == '-' && i+1 < n && runes[i+1] == '-') {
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
		appendTok(seg, TokenPlain)
	}

	return tokens
}

/**
 * TokenizeTemplate 扫描动态模板文本，将 {{...}} 占位符识别为 TokenTemplateVar，其余保持 TokenPlain。
 * @param raw 原始模板正文。
 * @returns 有序的 Token 切片。
 */
func TokenizeTemplate(raw string) []Token {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if text == "" {
		return nil
	}

	tokens := make([]Token, 0, 12)
	rest := text
	for len(rest) > 0 {
		openIdx := strings.Index(rest, "{{")
		if openIdx < 0 {
			tokens = append(tokens, Token{Text: rest, Kind: TokenPlain})
			break
		}
		if openIdx > 0 {
			tokens = append(tokens, Token{Text: rest[:openIdx], Kind: TokenPlain})
		}
		closeRel := strings.Index(rest[openIdx+2:], "}}")
		if closeRel < 0 {
			tokens = append(tokens, Token{Text: rest[openIdx:], Kind: TokenPlain})
			break
		}
		endIdx := openIdx + 2 + closeRel + 2
		tokens = append(tokens, Token{Text: rest[openIdx:endIdx], Kind: TokenTemplateVar})
		rest = rest[endIdx:]
	}
	return tokens
}

/**
 * HighlightCodeSpans 将代码文本按语义主题 Token 映射为可直接传入 ui.RichText 的着色 ui.Span 切片。
 * @param raw 原始代码文本。
 * @param t 当前语义主题。
 * @param maxLines 最多保留行数（<= 0 表示不限制）。
 * @param maxLineRunes 单行最大字符数（<= 0 表示不截断）。
 * @returns 带主题前景色样式的 ui.Span 切片。
 */
func HighlightCodeSpans(raw string, t theme.Theme, maxLines, maxLineRunes int) []ui.Span {
	text := PreviewLines(raw, maxLines, maxLineRunes)
	if text == "" {
		return []ui.Span{{
			Text:  " ",
			Style: s.TextColor(t.TextPrimary.ToStyleColor()),
		}}
	}
	return TokensToSpans(TokenizeCode(text), t)
}

/**
 * HighlightTemplateSpans 将动态模板文本中的 {{...}} 占位符着色为 AccentText 等宽强调样式。
 * @param raw 原始模板文本。
 * @param t 当前语义主题。
 * @param maxLines 最多保留行数（<= 0 表示不限制）。
 * @param maxLineRunes 单行最大字符数（<= 0 表示不截断）。
 * @returns 带主题样式的 ui.Span 切片。
 */
func HighlightTemplateSpans(raw string, t theme.Theme, maxLines, maxLineRunes int) []ui.Span {
	text := PreviewLines(raw, maxLines, maxLineRunes)
	if text == "" {
		return []ui.Span{{
			Text:  " ",
			Style: s.TextColor(t.TextPrimary.ToStyleColor()),
		}}
	}
	return TokensToSpans(TokenizeTemplate(text), t)
}

/**
 * TokensToSpans 将词法 Token 切片转换为指定语义主题下的 MyGo ui.Span 切片。
 * @param tokens 词法单元切片。
 * @param t 当前语义主题。
 * @returns 对应的 ui.Span 切片。
 */
func TokensToSpans(tokens []Token, t theme.Theme) []ui.Span {
	if len(tokens) == 0 {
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
	varStyle := s.Of(
		s.Font(theme.NativeMonoFontStack),
		s.FontWeight(s.Semibold),
		s.TextColor(t.AccentText.ToStyleColor()),
	)

	spans := make([]ui.Span, 0, len(tokens))
	for _, tok := range tokens {
		if tok.Text == "" {
			continue
		}
		var attr s.Attr
		switch tok.Kind {
		case TokenKeyword:
			attr = kwStyle
		case TokenIdentifier:
			attr = idStyle
		case TokenLiteral:
			attr = litStyle
		case TokenComment:
			attr = cmtStyle
		case TokenTemplateVar:
			attr = varStyle
		default:
			attr = plainStyle
		}
		spans = append(spans, ui.Span{Text: tok.Text, Style: attr})
	}
	if len(spans) == 0 {
		return []ui.Span{{Text: " ", Style: plainStyle}}
	}
	return spans
}

func isIdentStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

func isIdentPart(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func isHTMLTagStart(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isHexDigit(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func isHashCommentStart(runes []rune, idx int) bool {
	if idx == 0 {
		return true
	}
	prev := runes[idx-1]
	if prev != '\n' && prev != ' ' && prev != '\t' {
		return false
	}
	// 排除 CSS 色值（如 "color: #C98A2C;"），若 # 后为 3/4/6/8 位纯十六进制且紧跟分隔符则交由色值分支处理。
	hexLen := 0
	for j := idx + 1; j < len(runes) && isHexDigit(runes[j]); j++ {
		hexLen++
	}
	if hexLen == 3 || hexLen == 4 || hexLen == 6 || hexLen == 8 {
		end := idx + 1 + hexLen
		if end >= len(runes) || runes[end] == ';' || runes[end] == ',' || runes[end] == ')' || runes[end] == ' ' || runes[end] == '\n' {
			return false
		}
	}
	return true
}

func nextNonSpaceRune(runes []rune, start int) rune {
	for j := start; j < len(runes); j++ {
		if runes[j] != ' ' && runes[j] != '\t' {
			return runes[j]
		}
	}
	return 0
}

func nextColonOnLine(runes []rune, start int) bool {
	for j := start; j < len(runes) && runes[j] != '\n'; j++ {
		if runes[j] == ':' {
			return true
		}
		if runes[j] == ';' || runes[j] == '{' || runes[j] == '}' {
			return false
		}
	}
	return false
}
