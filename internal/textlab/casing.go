package textlab

import (
	"strings"
	"unicode"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * casingTransforms 注册“大小写与命名”分类下的全部 10 项内置变换。
 */
func casingTransforms() []TransformOp {
	return []TransformOp{
		{
			ID:       "case_upper",
			Category: CategoryCasing,
			name:     locales.TextlabCaseUpper,
			about:    locales.TextlabCaseUpperAbout,
			Run: func(input string) (string, error) {
				return strings.ToUpper(input), nil
			},
		},
		{
			ID:       "case_lower",
			Category: CategoryCasing,
			name:     locales.TextlabCaseLower,
			about:    locales.TextlabCaseLowerAbout,
			Run: func(input string) (string, error) {
				return strings.ToLower(input), nil
			},
		},
		{
			ID:       "case_title",
			Category: CategoryCasing,
			name:     locales.TextlabCaseTitle,
			about:    locales.TextlabCaseTitleAbout,
			Run: func(input string) (string, error) {
				return toTitleCase(input), nil
			},
		},
		{
			ID:       "case_sentence",
			Category: CategoryCasing,
			name:     locales.TextlabCaseSentence,
			about:    locales.TextlabCaseSentenceAbout,
			Run: func(input string) (string, error) {
				return toSentenceCase(input), nil
			},
		},
		{
			ID:       "case_camel",
			Category: CategoryCasing,
			name:     fixedName("camelCase"),
			about:    locales.TextlabCaseCamelAbout,
			Run: func(input string) (string, error) {
				return mapIdentifierLines(input, toCamelCase), nil
			},
		},
		{
			ID:       "case_pascal",
			Category: CategoryCasing,
			name:     fixedName("PascalCase"),
			about:    locales.TextlabCasePascalAbout,
			Run: func(input string) (string, error) {
				return mapIdentifierLines(input, toPascalCase), nil
			},
		},
		{
			ID:       "case_snake",
			Category: CategoryCasing,
			name:     fixedName("snake_case"),
			about:    locales.TextlabCaseSnakeAbout,
			Run: func(input string) (string, error) {
				return mapIdentifierLines(input, func(words []string) string {
					return joinLowerWords(words, "_")
				}), nil
			},
		},
		{
			ID:       "case_screaming_snake",
			Category: CategoryCasing,
			name:     fixedName("SCREAMING_SNAKE"),
			about:    locales.TextlabCaseScreamingSnakeAbout,
			Run: func(input string) (string, error) {
				return mapIdentifierLines(input, func(words []string) string {
					return strings.ToUpper(joinLowerWords(words, "_"))
				}), nil
			},
		},
		{
			ID:       "case_kebab",
			Category: CategoryCasing,
			name:     fixedName("kebab-case"),
			about:    locales.TextlabCaseKebabAbout,
			Run: func(input string) (string, error) {
				return mapIdentifierLines(input, func(words []string) string {
					return joinLowerWords(words, "-")
				}), nil
			},
		},
		{
			ID:       "case_dot",
			Category: CategoryCasing,
			name:     fixedName("dot.case"),
			about:    locales.TextlabCaseDotAbout,
			Run: func(input string) (string, error) {
				return mapIdentifierLines(input, func(words []string) string {
					return joinLowerWords(words, ".")
				}), nil
			},
		},
	}
}

/**
 * toTitleCase 将文本中每个单词的首字母转为大写、其余字母转为小写，保留原始分隔符。
 */
func toTitleCase(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	atWordStart := true
	for _, r := range input {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if atWordStart {
				b.WriteRune(unicode.ToUpper(r))
				atWordStart = false
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
		} else {
			b.WriteRune(r)
			atWordStart = true
		}
	}
	return b.String()
}

/**
 * toSentenceCase 将每句首字母转为大写、句内后续字母转为小写。
 */
func toSentenceCase(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	atSentenceStart := true
	for _, r := range input {
		if unicode.IsLetter(r) {
			if atSentenceStart {
				b.WriteRune(unicode.ToUpper(r))
				atSentenceStart = false
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
			continue
		}
		b.WriteRune(r)
		switch r {
		case '.', '!', '?', '\n', '。', '！', '？':
			atSentenceStart = true
		}
	}
	return b.String()
}

/**
 * mapIdentifierLines 对多行文本逐行切词并套用命名规范格式化，保留空行与换行结构。
 */
func mapIdentifierLines(input string, fn func([]string) string) string {
	s := normalizeNewlines(input)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		words := splitIdentifierWords(line)
		if len(words) == 0 {
			continue
		}
		lines[i] = fn(words)
	}
	return strings.Join(lines, "\n")
}

/**
 * splitIdentifierWords 按空白、标点、下划线、短横线、点号与驼峰/数字边界拆分词元列表。
 */
func splitIdentifierWords(raw string) []string {
	var rawParts []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			rawParts = append(rawParts, buf.String())
			buf.Reset()
		}
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()

	out := make([]string, 0, len(rawParts)*2)
	for _, part := range rawParts {
		rs := []rune(part)
		segStart := 0
		for i := 1; i < len(rs); i++ {
			prev := rs[i-1]
			curr := rs[i]
			var next rune
			if i+1 < len(rs) {
				next = rs[i+1]
			}
			isBoundary := (unicode.IsLower(prev) && unicode.IsUpper(curr)) ||
				(unicode.IsUpper(prev) && unicode.IsUpper(curr) && next != 0 && unicode.IsLower(next)) ||
				(unicode.IsLetter(prev) && unicode.IsDigit(curr)) ||
				(unicode.IsDigit(prev) && unicode.IsLetter(curr))
			if isBoundary {
				out = append(out, string(rs[segStart:i]))
				segStart = i
			}
		}
		out = append(out, string(rs[segStart:]))
	}
	return out
}

func toCamelCase(words []string) string {
	var b strings.Builder
	for i, w := range words {
		lower := strings.ToLower(w)
		if i == 0 {
			b.WriteString(lower)
		} else {
			b.WriteString(capitalizeFirst(lower))
		}
	}
	return b.String()
}

func toPascalCase(words []string) string {
	var b strings.Builder
	for _, w := range words {
		b.WriteString(capitalizeFirst(strings.ToLower(w)))
	}
	return b.String()
}

func joinLowerWords(words []string, sep string) string {
	lowered := make([]string, len(words))
	for i, w := range words {
		lowered[i] = strings.ToLower(w)
	}
	return strings.Join(lowered, sep)
}

func capitalizeFirst(word string) string {
	if word == "" {
		return ""
	}
	rs := []rune(word)
	rs[0] = unicode.ToUpper(rs[0])
	return string(rs)
}
