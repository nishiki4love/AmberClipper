package textlab

import (
	"html"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/width"

	"github.com/nishiki4love/AmberClipper/locales"
)

var (
	reANSI           = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	reHTMLScript     = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
	reHTMLBlockBreak = regexp.MustCompile(`(?i)</?(?:br|p|div|li|tr|h[1-6]|blockquote|hr)\b[^>]*>`)
	reHTMLTagStrip   = regexp.MustCompile(`(?s)<[^>]+>`)

	reMDCodeFence  = regexp.MustCompile("(?m)^\\s*```[A-Za-z0-9_+.-]*\\s*$")
	reMDHeading    = regexp.MustCompile(`(?m)^\s{0,3}#{1,6}\s+`)
	reMDBlockquote = regexp.MustCompile(`(?m)^\s{0,3}>\s?`)
	reMDListMarker = regexp.MustCompile(`(?m)^(\s*)(?:[-*+]|\d+\.)\s+`)
	reMDImage      = regexp.MustCompile(`!\[([^\]]*)\]\([^)]+\)`)
	reMDLink       = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	reMDInlineCode = regexp.MustCompile("`([^`]+)`")
	reMDBoldItalic = regexp.MustCompile(`\*{3}([^*]+)\*{3}|_{3}([^_]+)_{3}`)
	reMDBold       = regexp.MustCompile(`\*{2}([^*]+)\*{2}|_{2}([^_]+)_{2}`)
	reMDItalic     = regexp.MustCompile(`\*([^*\n]+)\*|_([^_\n]+)_`)
	reMDStrike     = regexp.MustCompile(`~~([^~]+)~~`)
	reMDHR         = regexp.MustCompile(`(?m)^\s*(?:---+|\*\*\*+|___+)\s*$`)

	reMultiSpaces     = regexp.MustCompile(`[ \t\f\v]+`)
	reMultiBlankLines = regexp.MustCompile(`\n{3,}`)
)

/**
 * cleanTransforms 注册“清洗与排版”分类下的全部 9 项内置本地文本变换。
 */
func cleanTransforms() []TransformOp {
	return []TransformOp{
		{
			ID:       "clean_zero_width",
			Category: CategoryClean,
			name:     locales.TextlabCleanZeroWidth,
			about:    locales.TextlabCleanZeroWidthAbout,
			Run: func(input string) (string, error) {
				return StripZeroWidth(input), nil
			},
		},
		{
			ID:       "normalize_punctuation",
			Category: CategoryClean,
			name:     locales.TextlabNormalizePunctuation,
			about:    locales.TextlabNormalizePunctuationAbout,
			Run: func(input string) (string, error) {
				return normalizePunctuation(input), nil
			},
		},
		{
			ID:       "strip_markdown",
			Category: CategoryClean,
			name:     locales.TextlabStripMarkdown,
			about:    locales.TextlabStripMarkdownAbout,
			Run: func(input string) (string, error) {
				return stripMarkdown(input), nil
			},
		},
		{
			ID:       "strip_html",
			Category: CategoryClean,
			name:     locales.TextlabStripHtml,
			about:    locales.TextlabStripHtmlAbout,
			Run: func(input string) (string, error) {
				return stripHTML(input), nil
			},
		},
		{
			ID:       "strip_ansi",
			Category: CategoryClean,
			name:     locales.TextlabStripAnsi,
			about:    locales.TextlabStripAnsiAbout,
			Run: func(input string) (string, error) {
				return reANSI.ReplaceAllString(input, ""), nil
			},
		},
		{
			ID:       "trim_whitespace",
			Category: CategoryClean,
			name:     locales.TextlabTrimWhitespace,
			about:    locales.TextlabTrimWhitespaceAbout,
			Run: func(input string) (string, error) {
				return trimWhitespace(input), nil
			},
		},
		{
			ID:       "collapse_whitespace",
			Category: CategoryClean,
			name:     locales.TextlabCollapseWhitespace,
			about:    locales.TextlabCollapseWhitespaceAbout,
			Run: func(input string) (string, error) {
				return collapseWhitespace(input), nil
			},
		},
		{
			ID:       "fullwidth_to_halfwidth",
			Category: CategoryClean,
			name:     locales.TextlabFullwidthToHalfwidth,
			about:    locales.TextlabFullwidthToHalfwidthAbout,
			Run: func(input string) (string, error) {
				return fullwidthToHalfwidth(input), nil
			},
		},
		{
			ID:       "pangu_spacing",
			Category: CategoryClean,
			name:     locales.TextlabPanguSpacing,
			about:    locales.TextlabPanguSpacingAbout,
			Run: func(input string) (string, error) {
				return applyPanguSpacing(input), nil
			},
		},
	}
}

/**
 * normalizePunctuation 依据字符是否紧邻中文上下文规范标点与成对引号。
 */
func normalizePunctuation(input string) string {
	s := normalizeNewlines(input)
	runes := []rune(s)
	hasCJK := false
	for _, r := range runes {
		if isCJKRune(r) {
			hasCJK = true
			break
		}
	}

	var b strings.Builder
	b.Grow(len(s))
	doubleQuoteOpen := true
	singleQuoteOpen := true
	lastWasCJKContext := false

	for i, r := range runes {
		var prev, next rune
		if i > 0 {
			prev = runes[i-1]
		}
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		nearCJK := isCJKRune(prev) || isCJKRune(next) || (hasCJK && lastWasCJKContext && (prev == '"' || prev == '”' || prev == '’' || prev == ')' || prev == '）'))

		switch r {
		case '"', '“', '”':
			if hasCJK && (nearCJK || !doubleQuoteOpen && lastWasCJKContext) {
				if doubleQuoteOpen {
					b.WriteRune('“')
				} else {
					b.WriteRune('”')
				}
				doubleQuoteOpen = !doubleQuoteOpen
				lastWasCJKContext = true
			} else {
				b.WriteRune('"')
				lastWasCJKContext = false
			}
		case '‘', '’':
			if hasCJK && (nearCJK || !singleQuoteOpen && lastWasCJKContext) {
				if singleQuoteOpen {
					b.WriteRune('‘')
				} else {
					b.WriteRune('’')
				}
				singleQuoteOpen = !singleQuoteOpen
				lastWasCJKContext = true
			} else {
				b.WriteRune('\'')
				lastWasCJKContext = false
			}
		case ',':
			if nearCJK {
				b.WriteRune('，')
			} else {
				b.WriteRune(',')
			}
		case ';':
			if nearCJK {
				b.WriteRune('；')
			} else {
				b.WriteRune(';')
			}
		case '!':
			if nearCJK {
				b.WriteRune('！')
			} else {
				b.WriteRune('!')
			}
		case '?':
			if nearCJK {
				b.WriteRune('？')
			} else {
				b.WriteRune('?')
			}
		case ':':
			if (isCJKRune(prev) || lastWasCJKContext) && !unicode.IsDigit(next) {
				b.WriteRune('：')
			} else {
				b.WriteRune(':')
			}
		case '(':
			if nearCJK {
				b.WriteRune('（')
			} else {
				b.WriteRune('(')
			}
		case ')':
			if nearCJK {
				b.WriteRune('）')
			} else {
				b.WriteRune(')')
			}
		default:
			b.WriteRune(r)
			if isCJKRune(r) {
				lastWasCJKContext = true
			} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
				lastWasCJKContext = false
			}
		}
	}
	return b.String()
}

/**
 * stripMarkdown 剥离常见 Markdown 格式标记并保留干净正文。
 */
func stripMarkdown(input string) string {
	s := normalizeNewlines(input)
	s = reMDCodeFence.ReplaceAllString(s, "")
	s = reMDHR.ReplaceAllString(s, "")
	s = reMDImage.ReplaceAllString(s, "$1")
	s = reMDLink.ReplaceAllString(s, "$1")
	s = reMDHeading.ReplaceAllString(s, "")
	s = reMDBlockquote.ReplaceAllString(s, "")
	s = reMDListMarker.ReplaceAllString(s, "$1")
	s = reMDInlineCode.ReplaceAllString(s, "$1")
	s = reMDBoldItalic.ReplaceAllString(s, "$1$2")
	s = reMDBold.ReplaceAllString(s, "$1$2")
	s = reMDItalic.ReplaceAllString(s, "$1$2")
	s = reMDStrike.ReplaceAllString(s, "$1")
	s = reMultiBlankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

/**
 * stripHTML 去除 HTML 脚本、样式与标签，并将常见实体还原为纯文本。
 */
func stripHTML(input string) string {
	s := reHTMLScript.ReplaceAllString(input, "")
	s = reHTMLBlockBreak.ReplaceAllString(s, "\n")
	s = reHTMLTagStrip.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = normalizeNewlines(s)
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		cleaned = append(cleaned, strings.TrimSpace(line))
	}
	joined := strings.Join(cleaned, "\n")
	joined = reMultiBlankLines.ReplaceAllString(joined, "\n\n")
	return strings.TrimSpace(joined)
}

/**
 * trimWhitespace 去除文本整体首尾空白及每行行尾空白。
 */
func trimWhitespace(input string) string {
	s := normalizeNewlines(input)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(line, unicode.IsSpace)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

/**
 * collapseWhitespace 合并行内连续空白并压缩多余连续空行。
 */
func collapseWhitespace(input string) string {
	s := normalizeNewlines(input)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		collapsed := reMultiSpaces.ReplaceAllString(strings.TrimSpace(line), " ")
		lines[i] = collapsed
	}
	joined := strings.Join(lines, "\n")
	joined = reMultiBlankLines.ReplaceAllString(joined, "\n\n")
	return strings.TrimSpace(joined)
}

/**
 * fullwidthToHalfwidth 使用 golang.org/x/text/width 将全角字符与全角空格规整为半角。
 */
func fullwidthToHalfwidth(input string) string {
	narrowed := width.Narrow.String(input)
	return strings.ReplaceAll(narrowed, "\u3000", " ")
}

/**
 * applyPanguSpacing 在中文字符与 ASCII 字母/数字之间自动插入单个半角空格，提升中英混排可读性。
 */
func applyPanguSpacing(input string) string {
	runes := []rune(input)
	if len(runes) < 2 {
		return input
	}

	isASCIIAlphaNum := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}

	var b strings.Builder
	b.Grow(len(input) + 16)
	for i, curr := range runes {
		if i > 0 {
			prev := runes[i-1]
			if (isCJKRune(prev) && isASCIIAlphaNum(curr)) || (isASCIIAlphaNum(prev) && isCJKRune(curr)) {
				b.WriteByte(' ')
			}
		}
		b.WriteRune(curr)
	}
	return b.String()
}
