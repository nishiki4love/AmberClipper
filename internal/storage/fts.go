package storage

import (
	"strings"
	"unicode"
)

/**
 * TokenizeForFTS 将任意中英文与代码混合文本转换为适合 SQLite FTS5 索引的空格分词串。
 * 设计要点：
 * 1. 连续 CJK 字符按顺序输出全部相邻 2-gram，再补充全部单字，使单字查询命中单字索引、
 *    多字中文短语通过 2-gram 短语匹配实现零误报且倒排表极短；
 * 2. 连续字母数字与下划线保留完整词元，并按驼峰与下划线边界额外拆出子词元，
 *    使完整代码标识符（如 ClipRepository、media_thumb_path）与局部词根均可命中。
 */
func TokenizeForFTS(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	runes := []rune(trimmed)
	tokens := make([]string, 0, len(runes))

	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case isCJK(r):
			start := i
			for i < len(runes) && isCJK(runes[i]) {
				i++
			}
			seq := runes[start:i]
			if len(seq) == 1 {
				tokens = append(tokens, string(seq[0]))
				continue
			}
			for j := 0; j < len(seq)-1; j++ {
				tokens = append(tokens, string(seq[j:j+2]))
			}
			for _, ch := range seq {
				tokens = append(tokens, string(ch))
			}

		case isWordRune(r):
			start := i
			for i < len(runes) && isWordRune(runes[i]) {
				i++
			}
			word := string(runes[start:i])
			lower := strings.ToLower(word)
			tokens = append(tokens, lower)

			leafTokens := splitLeafIdentifierTokens(word)
			if len(leafTokens) > 1 {
				tokens = append(tokens, leafTokens...)
			}

		default:
			i++
		}
	}

	return strings.Join(tokens, " ")
}

/**
 * BuildFTSQuery 将用户输入的检索关键词编译为安全且高性能的 FTS5 MATCH 查询表达式。
 * 返回空字符串表示关键词仅包含标点或空白，无法构建 FTS 词元，调用方可退化为子串过滤。
 */
func BuildFTSQuery(keyword string) string {
	trimmed := strings.TrimSpace(keyword)
	if trimmed == "" {
		return ""
	}

	runes := []rune(trimmed)
	clauses := make([]string, 0, 8)

	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case isCJK(r):
			start := i
			for i < len(runes) && isCJK(runes[i]) {
				i++
			}
			seq := runes[start:i]
			if len(seq) == 1 {
				clauses = append(clauses, quoteFTSTerm(string(seq[0])))
				continue
			}
			/**
			 * 多字中文片段使用 2-gram 顺序短语匹配，既保证严格字序连续，又避开高频单字倒排扫描。
			 */
			bigrams := make([]string, 0, len(seq)-1)
			for j := 0; j < len(seq)-1; j++ {
				bigrams = append(bigrams, string(seq[j:j+2]))
			}
			clauses = append(clauses, quoteFTSTerm(strings.Join(bigrams, " ")))

		case isWordRune(r):
			start := i
			for i < len(runes) && isWordRune(runes[i]) {
				i++
			}
			rawWord := string(runes[start:i])
			word := strings.ToLower(rawWord)
			if word != "" {
				leafTokens := splitLeafIdentifierTokens(rawWord)
				if len(leafTokens) > 1 {
					/**
					 * 多段驼峰/下划线标识符在建索引时已按顺序展开全部叶子词元，
					 * 查询时直接编译为有序短语（前序词元精确匹配、末段词元前缀通配），
					 * 避免 OR 分支重复扫描倒排表及短前缀通配膨胀。
					 */
					phraseTerms := make([]string, 0, len(leafTokens))
					for idx, sub := range leafTokens {
						if idx == len(leafTokens)-1 {
							phraseTerms = append(phraseTerms, quoteFTSTerm(sub)+"*")
						} else {
							phraseTerms = append(phraseTerms, quoteFTSTerm(sub))
						}
					}
					clauses = append(clauses, "("+strings.Join(phraseTerms, " ")+")")
					continue
				}
				clauses = append(clauses, quoteFTSTerm(word)+"*")
			}

		default:
			i++
		}
	}

	if len(clauses) == 0 {
		return ""
	}
	return strings.Join(clauses, " AND ")
}

/**
 * quoteFTSTerm 使用双引号包裹 FTS5 词元并对内部双引号做转义，防止语法注入错误。
 */
func quoteFTSTerm(term string) string {
	escaped := strings.ReplaceAll(term, `"`, `""`)
	return `"` + escaped + `"`
}

/**
 * splitLeafIdentifierTokens 按下划线与驼峰/数字边界顺序拆分代码标识符，返回小写叶子词元序列。
 * 索引构建与查询编译共同复用该函数，确保多段标识符的连续短语匹配完全对称。
 */
func splitLeafIdentifierTokens(word string) []string {
	parts := strings.Split(word, "_")
	out := make([]string, 0, len(parts)*2)

	add := func(tok string) {
		key := strings.ToLower(tok)
		if key != "" {
			out = append(out, key)
		}
	}

	for _, part := range parts {
		if part == "" {
			continue
		}
		rs := []rune(part)
		segStart := 0
		for i := 1; i < len(rs); i++ {
			prev := rs[i-1]
			curr := rs[i]
			var next rune
			if i+1 < len(rs) {
				next = rs[i+1]
			}
			isCamelBoundary := (unicode.IsLower(prev) && unicode.IsUpper(curr)) ||
				(unicode.IsUpper(prev) && unicode.IsUpper(curr) && next != 0 && unicode.IsLower(next)) ||
				(unicode.IsLetter(prev) && unicode.IsDigit(curr)) ||
				(unicode.IsDigit(prev) && unicode.IsLetter(curr))
			if isCamelBoundary {
				add(string(rs[segStart:i]))
				segStart = i
			}
		}
		add(string(rs[segStart:]))
	}
	return out
}

/**
 * isCJK 判断单个 Unicode 码点是否属于中日韩表意文字或假名/谚文区间。
 */
func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

/**
 * isWordRune 判断字符是否属于英文/数字/下划线词元（排除已由 isCJK 处理的文字）。
 */
func isWordRune(r rune) bool {
	if isCJK(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}
