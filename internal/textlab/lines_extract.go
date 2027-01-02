package textlab

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

var (
	reLineNumberPrefix = regexp.MustCompile(`^\s*\d+[\.\):：]\s+`)
	reExtractEmail     = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._%+\-]{0,63}@[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?)+`)
	reExtractURL       = regexp.MustCompile(`https?://[^\s<>"'\]\)]+`)
	reExtractIPv4      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reExtractColor     = regexp.MustCompile(`#[0-9A-Fa-f]{8}\b|#[0-9A-Fa-f]{6}\b|#[0-9A-Fa-f]{4}\b|#[0-9A-Fa-f]{3}\b|(?i)(?:rgba?|hsla?|oklch)\([^()\r\n]+\)`)
	reExtractNumber    = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
	reExtractDomain    = regexp.MustCompile(`\b(?:[a-zA-Z0-9](?:[a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,24}\b`)
)

/**
 * linesExtractTransforms 注册“行处理与信息提取”分类下的全部 19 项内置变换。
 */
func linesExtractTransforms() []TransformOp {
	return []TransformOp{
		{
			ID:       "lines_sort_asc",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesSortAsc,
			about:    locales.TextlabLinesSortAscAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				sort.Strings(lines)
				return strings.Join(lines, "\n"), nil
			},
		},
		{
			ID:       "lines_sort_desc",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesSortDesc,
			about:    locales.TextlabLinesSortDescAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				sort.Slice(lines, func(i, j int) bool { return lines[i] > lines[j] })
				return strings.Join(lines, "\n"), nil
			},
		},
		{
			ID:       "lines_sort_length",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesSortLength,
			about:    locales.TextlabLinesSortLengthAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				sort.SliceStable(lines, func(i, j int) bool {
					li := utf8.RuneCountInString(lines[i])
					lj := utf8.RuneCountInString(lines[j])
					if li != lj {
						return li < lj
					}
					return lines[i] < lines[j]
				})
				return strings.Join(lines, "\n"), nil
			},
		},
		{
			ID:       "lines_dedupe",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesDedupe,
			about:    locales.TextlabLinesDedupeAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				seen := make(map[string]struct{}, len(lines))
				out := make([]string, 0, len(lines))
				for _, line := range lines {
					if _, dup := seen[line]; dup {
						continue
					}
					seen[line] = struct{}{}
					out = append(out, line)
				}
				return strings.Join(out, "\n"), nil
			},
		},
		{
			ID:       "lines_reverse",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesReverse,
			about:    locales.TextlabLinesReverseAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
					lines[i], lines[j] = lines[j], lines[i]
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		{
			ID:       "lines_add_numbers",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesAddNumbers,
			about:    locales.TextlabLinesAddNumbersAbout,
			Run: func(input string) (string, error) {
				if input == "" {
					return "", nil
				}
				lines := strings.Split(normalizeNewlines(input), "\n")
				for i, line := range lines {
					lines[i] = fmt.Sprintf("%d. %s", i+1, line)
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		{
			ID:       "lines_remove_numbers",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesRemoveNumbers,
			about:    locales.TextlabLinesRemoveNumbersAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				for i, line := range lines {
					lines[i] = reLineNumberPrefix.ReplaceAllString(line, "")
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		{
			ID:       "lines_to_bullets",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesToBullets,
			about:    locales.TextlabLinesToBulletsAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				out := make([]string, 0, len(lines))
				for _, line := range lines {
					trimmed := strings.TrimSpace(line)
					if trimmed == "" {
						continue
					}
					trimmed = strings.TrimLeft(trimmed, "-*• ")
					out = append(out, "- "+trimmed)
				}
				return strings.Join(out, "\n"), nil
			},
		},
		{
			ID:       "lines_to_sql_in",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesToSqlIn,
			about:    locales.TextlabLinesToSqlInAbout,
			Run: func(input string) (string, error) {
				lines := strings.Split(normalizeNewlines(input), "\n")
				items := make([]string, 0, len(lines))
				for _, line := range lines {
					trimmed := strings.TrimSpace(line)
					if trimmed == "" {
						continue
					}
					escaped := strings.ReplaceAll(trimmed, "'", "''")
					items = append(items, "'"+escaped+"'")
				}
				if len(items) == 0 {
					return "()", nil
				}
				return "(" + strings.Join(items, ", ") + ")", nil
			},
		},
		{
			ID:       "lines_split_comma",
			Category: CategoryLinesExtract,
			name:     locales.TextlabLinesSplitComma,
			about:    locales.TextlabLinesSplitCommaAbout,
			Run: func(input string) (string, error) {
				replaced := strings.ReplaceAll(input, "，", ",")
				parts := strings.Split(replaced, ",")
				out := make([]string, 0, len(parts))
				for _, p := range parts {
					if trimmed := strings.TrimSpace(p); trimmed != "" {
						out = append(out, trimmed)
					}
				}
				return strings.Join(out, "\n"), nil
			},
		},
		{
			ID:       "extract_emails",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractEmails,
			about:    locales.TextlabExtractEmailsAbout,
			Run: func(input string) (string, error) {
				return joinUniqueMatches(reExtractEmail.FindAllString(input, -1)), nil
			},
		},
		{
			ID:       "extract_urls",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractUrls,
			about:    locales.TextlabExtractUrlsAbout,
			Run: func(input string) (string, error) {
				raw := reExtractURL.FindAllString(input, -1)
				cleaned := make([]string, 0, len(raw))
				for _, u := range raw {
					u = strings.TrimRight(u, ".,;:!?。，；：！？")
					if clip.IsHTTPURL(u) {
						cleaned = append(cleaned, u)
					}
				}
				return joinUniqueMatches(cleaned), nil
			},
		},
		{
			ID:       "extract_ipv4",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractIpv4,
			about:    locales.TextlabExtractIpv4About,
			Run: func(input string) (string, error) {
				raw := reExtractIPv4.FindAllString(input, -1)
				valid := make([]string, 0, len(raw))
				for _, cand := range raw {
					if ip := net.ParseIP(cand); ip != nil && ip.To4() != nil {
						valid = append(valid, ip.To4().String())
					}
				}
				return joinUniqueMatches(valid), nil
			},
		},
		{
			ID:       "extract_colors",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractColors,
			about:    locales.TextlabExtractColorsAbout,
			Run: func(input string) (string, error) {
				raw := reExtractColor.FindAllString(input, -1)
				valid := make([]string, 0, len(raw))
				for _, cand := range raw {
					if _, err := clip.ParseColor(cand); err == nil {
						valid = append(valid, cand)
					}
				}
				return joinUniqueMatches(valid), nil
			},
		},
		{
			ID:       "extract_numbers",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractNumbers,
			about:    locales.TextlabExtractNumbersAbout,
			Run: func(input string) (string, error) {
				return strings.Join(reExtractNumber.FindAllString(input, -1), "\n"), nil
			},
		},
		{
			ID:       "extract_domains",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractDomains,
			about:    locales.TextlabExtractDomainsAbout,
			Run: func(input string) (string, error) {
				var domains []string
				for _, rawURL := range reExtractURL.FindAllString(input, -1) {
					if u, err := url.Parse(strings.TrimRight(rawURL, ".,;:!?")); err == nil && u.Hostname() != "" {
						domains = append(domains, strings.ToLower(u.Hostname()))
					}
				}
				for _, d := range reExtractDomain.FindAllString(input, -1) {
					domains = append(domains, strings.ToLower(d))
				}
				return joinUniqueMatches(domains), nil
			},
		},
		{
			ID:       "extract_phones",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractPhones,
			about:    locales.TextlabExtractPhonesAbout,
			Run: func(input string) (string, error) {
				matches := privacy.DetectRedactionTargets(input, privacy.RedactionOptions{IncludePhone: true})
				phones := make([]string, 0, len(matches))
				for _, m := range matches {
					if m.Kind == privacy.SecretKindPhone {
						phones = append(phones, m.Value)
					}
				}
				return joinUniqueMatches(phones), nil
			},
		},
		{
			ID:       "extract_first_json",
			Category: CategoryLinesExtract,
			name:     locales.TextlabExtractFirstJson,
			about:    locales.TextlabExtractFirstJsonAbout,
			Run:      extractFirstJSONBlock,
		},
		{
			ID:       "mask_sensitive",
			Category: CategoryLinesExtract,
			name:     locales.TextlabMaskSensitive,
			about:    locales.TextlabMaskSensitiveAbout,
			Run:      maskSensitiveText,
		},
	}
}

func joinUniqueMatches(items []string) string {
	if len(items) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		trimmed := strings.TrimSpace(it)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return strings.Join(out, "\n")
}

/**
 * extractFirstJSONBlock 使用平衡括号与字符串引号状态机扫描文本中的首个合法 JSON 对象或数组并格式化输出。
 */
func extractFirstJSONBlock(input string) (string, error) {
	for start := 0; start < len(input); start++ {
		ch := input[start]
		if ch != '{' && ch != '[' {
			continue
		}
		if end, ok := scanBalancedJSON(input, start); ok {
			candidate := input[start:end]
			if json.Valid([]byte(candidate)) {
				return jsonPretty(candidate)
			}
		}
	}
	return "", usertext.New("未在文本中找到合法的 JSON 对象或数组", locales.TextlabJSONNotFound)
}

func scanBalancedJSON(s string, start int) (int, bool) {
	stack := make([]byte, 0, 16)
	inString := false
	escaped := false

	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) == 0 || stack[len(stack)-1] != c {
				return 0, false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

/**
 * maskSensitiveText 复用 privacy.DetectRedactionTargets 将命中区间原地替换为对应脱敏掩码。
 */
func maskSensitiveText(input string) (string, error) {
	matches := privacy.DetectRedactionTargets(input, privacy.DefaultRedactionOptions())
	if len(matches) == 0 {
		return input, nil
	}
	var b strings.Builder
	b.Grow(len(input))
	cursor := 0
	for _, m := range matches {
		if m.Start < cursor || m.End > len(input) {
			continue
		}
		b.WriteString(input[cursor:m.Start])
		b.WriteString(m.Masked)
		cursor = m.End
	}
	b.WriteString(input[cursor:])
	return b.String(), nil
}
