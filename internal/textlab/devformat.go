package textlab

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * devFormatTransforms 注册“开发格式与编解码”分类下的全部 24 项内置变换。
 */
func devFormatTransforms() []TransformOp {
	return []TransformOp{
		{
			ID:       "json_pretty",
			Category: CategoryDevFormat,
			name:     locales.TextlabJsonPretty,
			about:    locales.TextlabJsonPrettyAbout,
			Run:      jsonPretty,
		},
		{
			ID:       "json_minify",
			Category: CategoryDevFormat,
			name:     locales.TextlabJsonMinify,
			about:    locales.TextlabJsonMinifyAbout,
			Run:      jsonMinify,
		},
		{
			ID:       "json_sort_keys",
			Category: CategoryDevFormat,
			name:     locales.TextlabJsonSortKeys,
			about:    locales.TextlabJsonSortKeysAbout,
			Run:      jsonSortKeys,
		},
		{
			ID:       "json_escape",
			Category: CategoryDevFormat,
			name:     locales.TextlabJsonEscape,
			about:    locales.TextlabJsonEscapeAbout,
			Run:      jsonEscape,
		},
		{
			ID:       "json_unescape",
			Category: CategoryDevFormat,
			name:     locales.TextlabJsonUnescape,
			about:    locales.TextlabJsonUnescapeAbout,
			Run:      jsonUnescape,
		},
		{
			ID:       "sql_format",
			Category: CategoryDevFormat,
			name:     locales.TextlabSqlFormat,
			about:    locales.TextlabSqlFormatAbout,
			Run:      sqlFormat,
		},
		{
			ID:       "sql_minify",
			Category: CategoryDevFormat,
			name:     locales.TextlabSqlMinify,
			about:    locales.TextlabSqlMinifyAbout,
			Run:      sqlMinify,
		},
		{
			ID:       "jwt_decode",
			Category: CategoryDevFormat,
			name:     locales.TextlabJwtDecode,
			about:    locales.TextlabJwtDecodeAbout,
			Run:      jwtDecode,
		},
		{
			ID:       "csv_to_json",
			Category: CategoryDevFormat,
			name:     locales.TextlabCsvToJson,
			about:    locales.TextlabCsvToJsonAbout,
			Run:      csvToJSON,
		},
		{
			ID:       "json_to_csv",
			Category: CategoryDevFormat,
			name:     locales.TextlabJsonToCsv,
			about:    locales.TextlabJsonToCsvAbout,
			Run:      jsonToCSV,
		},
		{
			ID:       "url_query_to_json",
			Category: CategoryDevFormat,
			name:     locales.TextlabUrlQueryToJson,
			about:    locales.TextlabUrlQueryToJsonAbout,
			Run:      urlQueryToJSON,
		},
		{
			ID:       "strip_url_trackers",
			Category: CategoryDevFormat,
			name:     locales.TextlabStripUrlTrackers,
			about:    locales.TextlabStripUrlTrackersAbout,
			Run: func(input string) (string, error) {
				cleaned, _, err := clip.CleanURL(input)
				if err != nil {
					return "", failWith("输入内容不是有效的 HTTP/HTTPS 链接", err, locales.TextlabURLInvalid)
				}
				return cleaned, nil
			},
		},
		{
			ID:       "url_encode",
			Category: CategoryDevFormat,
			name:     locales.TextlabUrlEncode,
			about:    locales.TextlabUrlEncodeAbout,
			Run: func(input string) (string, error) {
				return url.QueryEscape(input), nil
			},
		},
		{
			ID:       "url_decode",
			Category: CategoryDevFormat,
			name:     locales.TextlabUrlDecode,
			about:    locales.TextlabUrlDecodeAbout,
			Run: func(input string) (string, error) {
				res, err := url.QueryUnescape(input)
				if err != nil {
					return "", failWith("URL 解码失败", err, locales.TextlabURLDecodeFailed)
				}
				return res, nil
			},
		},
		{
			ID:       "base64_encode",
			Category: CategoryDevFormat,
			name:     locales.TextlabBase64Encode,
			about:    locales.TextlabBase64EncodeAbout,
			Run: func(input string) (string, error) {
				return base64.StdEncoding.EncodeToString([]byte(input)), nil
			},
		},
		{
			ID:       "base64_decode",
			Category: CategoryDevFormat,
			name:     locales.TextlabBase64Decode,
			about:    locales.TextlabBase64DecodeAbout,
			Run:      decodeBase64Std,
		},
		{
			ID:       "base64url_encode",
			Category: CategoryDevFormat,
			name:     locales.TextlabBase64urlEncode,
			about:    locales.TextlabBase64urlEncodeAbout,
			Run: func(input string) (string, error) {
				return base64.RawURLEncoding.EncodeToString([]byte(input)), nil
			},
		},
		{
			ID:       "base64url_decode",
			Category: CategoryDevFormat,
			name:     locales.TextlabBase64urlDecode,
			about:    locales.TextlabBase64urlDecodeAbout,
			Run:      decodeBase64URL,
		},
		{
			ID:       "html_escape",
			Category: CategoryDevFormat,
			name:     locales.TextlabHtmlEscape,
			about:    locales.TextlabHtmlEscapeAbout,
			Run: func(input string) (string, error) {
				return html.EscapeString(input), nil
			},
		},
		{
			ID:       "html_unescape",
			Category: CategoryDevFormat,
			name:     locales.TextlabHtmlUnescape,
			about:    locales.TextlabHtmlUnescapeAbout,
			Run: func(input string) (string, error) {
				return html.UnescapeString(input), nil
			},
		},
		{
			ID:       "hex_encode",
			Category: CategoryDevFormat,
			name:     locales.TextlabHexEncode,
			about:    locales.TextlabHexEncodeAbout,
			Run: func(input string) (string, error) {
				return hex.EncodeToString([]byte(input)), nil
			},
		},
		{
			ID:       "hex_decode",
			Category: CategoryDevFormat,
			name:     locales.TextlabHexDecode,
			about:    locales.TextlabHexDecodeAbout,
			Run:      decodeHexString,
		},
		{
			ID:       "unicode_escape",
			Category: CategoryDevFormat,
			name:     locales.TextlabUnicodeEscape,
			about:    locales.TextlabUnicodeEscapeAbout,
			Run:      unicodeEscape,
		},
		{
			ID:       "unicode_unescape",
			Category: CategoryDevFormat,
			name:     locales.TextlabUnicodeUnescape,
			about:    locales.TextlabUnicodeUnescapeAbout,
			Run:      unicodeUnescape,
		},
	}
}

func jsonPretty(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", usertext.New("JSON 内容为空", locales.TextlabJSONEmpty)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err != nil {
		return "", failWith("JSON 语法无效", err, locales.TextlabJSONInvalid)
	}
	return buf.String(), nil
}

func jsonMinify(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", usertext.New("JSON 内容为空", locales.TextlabJSONEmpty)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(trimmed)); err != nil {
		return "", failWith("JSON 语法无效", err, locales.TextlabJSONInvalid)
	}
	return buf.String(), nil
}

func jsonSortKeys(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", usertext.New("JSON 内容为空", locales.TextlabJSONEmpty)
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return "", failWith("JSON 语法无效", err, locales.TextlabJSONInvalid)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(val); err != nil {
		return "", failWith("JSON 重编码失败", err, locales.TextlabJSONReencodeFailed)
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func jsonEscape(input string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(input); err != nil {
		return "", failWith("JSON 转义失败", err, locales.TextlabJSONEscapeFailed)
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func jsonUnescape(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, `"`) {
		trimmed = `"` + trimmed + `"`
	}
	var out string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return "", failWith("JSON 反转义失败", err, locales.TextlabJSONUnescapeFailed)
	}
	return out, nil
}

/**
 * sqlToken 表示 SQL 轻量词法切分后的单个词元（字面量字符串或普通片段）。
 */
type sqlToken struct {
	text    string
	isQuote bool
}

var sqlClauseKeywords = []string{
	"LEFT OUTER JOIN",
	"RIGHT OUTER JOIN",
	"FULL OUTER JOIN",
	"LEFT JOIN",
	"RIGHT JOIN",
	"INNER JOIN",
	"OUTER JOIN",
	"CROSS JOIN",
	"GROUP BY",
	"ORDER BY",
	"INSERT INTO",
	"DELETE FROM",
	"CREATE TABLE",
	"ALTER TABLE",
	"UNION ALL",
	"SELECT",
	"FROM",
	"WHERE",
	"HAVING",
	"LIMIT",
	"OFFSET",
	"VALUES",
	"UPDATE",
	"SET",
	"JOIN",
	"UNION",
	"AND",
	"OR",
}

func sqlMinify(input string) (string, error) {
	tokens := tokenizeSQL(input)
	if len(tokens) == 0 {
		return "", nil
	}
	var b strings.Builder
	for i, tok := range tokens {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(tok.text)
	}
	res := strings.ReplaceAll(b.String(), " ,", ",")
	res = strings.ReplaceAll(res, "( ", "(")
	res = strings.ReplaceAll(res, " )", ")")
	return strings.TrimSpace(res), nil
}

func sqlFormat(input string) (string, error) {
	tokens := tokenizeSQL(input)
	if len(tokens) == 0 {
		return "", nil
	}

	var b strings.Builder
	for i := 0; i < len(tokens); {
		if !tokens[i].isQuote {
			if kw, consumed := matchSQLClause(tokens, i); consumed > 0 {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				if kw == "AND" || kw == "OR" {
					b.WriteString("  ")
				}
				b.WriteString(kw)
				i += consumed
				continue
			}
		}
		if b.Len() > 0 {
			last := b.String()[b.Len()-1]
			if last != '\n' && last != '(' && tokens[i].text != "," && tokens[i].text != ")" && tokens[i].text != ";" {
				b.WriteByte(' ')
			}
		}
		b.WriteString(tokens[i].text)
		i++
	}
	return strings.TrimSpace(b.String()), nil
}

func tokenizeSQL(input string) []sqlToken {
	var tokens []sqlToken
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, sqlToken{text: buf.String()})
			buf.Reset()
		}
	}

	rs := []rune(normalizeNewlines(input))
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\'' || r == '"' || r == '`' {
			flush()
			quote := r
			var qb strings.Builder
			qb.WriteRune(quote)
			i++
			for i < len(rs) {
				qb.WriteRune(rs[i])
				if rs[i] == quote {
					if i+1 < len(rs) && rs[i+1] == quote {
						i++
						qb.WriteRune(rs[i])
					} else {
						break
					}
				}
				i++
			}
			tokens = append(tokens, sqlToken{text: qb.String(), isQuote: true})
			continue
		}
		if unicode.IsSpace(r) {
			flush()
			continue
		}
		if r == ',' || r == '(' || r == ')' || r == ';' {
			flush()
			tokens = append(tokens, sqlToken{text: string(r)})
			continue
		}
		buf.WriteRune(r)
	}
	flush()
	return tokens
}

func matchSQLClause(tokens []sqlToken, idx int) (string, int) {
	for _, clause := range sqlClauseKeywords {
		parts := strings.Fields(clause)
		if idx+len(parts) > len(tokens) {
			continue
		}
		matched := true
		for j, p := range parts {
			if tokens[idx+j].isQuote || !strings.EqualFold(tokens[idx+j].text, p) {
				matched = false
				break
			}
		}
		if matched {
			return clause, len(parts)
		}
	}
	return "", 0
}

func jwtDecode(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	trimmed = strings.TrimPrefix(trimmed, "Bearer ")
	trimmed = strings.TrimPrefix(trimmed, "bearer ")
	trimmed = strings.TrimSpace(trimmed)

	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return "", usertext.New("无效的 JWT 格式：应包含以点号分隔的 Header.Payload.Signature", locales.TextlabJWTFormatInvalid)
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[0], "="))
	if err != nil {
		return "", failWith("JWT Header Base64URL 解码失败", err, locales.TextlabJWTHeaderDecodeFailed)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", failWith("JWT Payload Base64URL 解码失败", err, locales.TextlabJWTPayloadDecodeFailed)
	}

	var headerObj any
	if err := json.Unmarshal(headerBytes, &headerObj); err != nil {
		return "", failWith("JWT Header 不是合法 JSON", err, locales.TextlabJWTHeaderInvalid)
	}
	var payloadObj any
	if err := json.Unmarshal(payloadBytes, &payloadObj); err != nil {
		return "", failWith("JWT Payload 不是合法 JSON", err, locales.TextlabJWTPayloadInvalid)
	}

	out := map[string]any{
		"header":  headerObj,
		"payload": payloadObj,
	}
	if len(parts) == 3 {
		out["signature"] = parts[2]
	}

	// 附带可读 UTC 时间提示（exp / iat / nbf），方便本地排查令牌有效期。
	if pm, ok := payloadObj.(map[string]any); ok {
		timeHints := map[string]string{}
		for _, k := range []string{"iat", "nbf", "exp"} {
			if rawVal, exists := pm[k]; exists {
				if num, ok := rawVal.(float64); ok {
					timeHints[k] = time.Unix(int64(num), 0).UTC().Format(time.RFC3339)
				}
			}
		}
		if len(timeHints) > 0 {
			out["timestamps_utc"] = timeHints
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func csvToJSON(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", usertext.New("CSV 内容为空", locales.TextlabCSVEmpty)
	}
	reader := csv.NewReader(strings.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return "", failWith("CSV 解析失败", err, locales.TextlabCSVInvalid)
	}
	if len(rows) < 2 {
		return "", usertext.New("CSV 至少需要包含表头行与一行数据", locales.TextlabCSVTooShort)
	}

	headers := rows[0]
	result := make([]map[string]string, 0, len(rows)-1)
	for _, row := range rows[1:] {
		obj := make(map[string]string, len(headers))
		for i, h := range headers {
			key := strings.TrimSpace(h)
			if key == "" {
				key = fmt.Sprintf("col_%d", i+1)
			}
			val := ""
			if i < len(row) {
				val = row[i]
			}
			obj[key] = val
		}
		result = append(result, obj)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func jsonToCSV(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", usertext.New("JSON 内容为空", locales.TextlabJSONEmpty)
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()

	var rows []map[string]any
	if err := dec.Decode(&rows); err != nil {
		return "", failWith("JSON 转 CSV 需要对象数组格式（[{...}]）", err, locales.TextlabJSONNotObjectArray)
	}
	if len(rows) == 0 {
		return "", usertext.New("JSON 数组为空", locales.TextlabJSONArrayEmpty)
	}

	keySet := make(map[string]struct{})
	for _, r := range rows {
		for k := range r {
			keySet[k] = struct{}{}
		}
	}
	headers := make([]string, 0, len(keySet))
	for k := range keySet {
		headers = append(headers, k)
	}
	sort.Strings(headers)

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(headers); err != nil {
		return "", err
	}
	for _, r := range rows {
		record := make([]string, len(headers))
		for i, h := range headers {
			val, ok := r[h]
			if !ok || val == nil {
				record[i] = ""
				continue
			}
			switch v := val.(type) {
			case string:
				record[i] = v
			case json.Number:
				record[i] = v.String()
			case bool:
				record[i] = strconv.FormatBool(v)
			default:
				encoded, err := json.Marshal(v)
				if err != nil {
					record[i] = fmt.Sprint(v)
				} else {
					record[i] = string(encoded)
				}
			}
		}
		if err := w.Write(record); err != nil {
			return "", err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func urlQueryToJSON(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", usertext.New("URL 或查询参数为空", locales.TextlabURLEmpty)
	}
	rawQuery := trimmed
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return "", failWith("URL 解析失败", err, locales.TextlabURLParseFailed)
		}
		rawQuery = parsed.RawQuery
	} else if idx := strings.IndexByte(trimmed, '?'); idx >= 0 {
		rawQuery = trimmed[idx+1:]
	}
	rawQuery = strings.TrimPrefix(rawQuery, "?")
	if hashIdx := strings.IndexByte(rawQuery, '#'); hashIdx >= 0 {
		rawQuery = rawQuery[:hashIdx]
	}

	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", failWith("查询参数解析失败", err, locales.TextlabQueryParseFailed)
	}

	out := make(map[string]any, len(vals))
	for k, list := range vals {
		if len(list) == 1 {
			out[k] = list[0]
		} else {
			out[k] = list
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func decodeBase64Std(input string) (string, error) {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, input)
	if rem := len(cleaned) % 4; rem != 0 {
		cleaned += strings.Repeat("=", 4-rem)
	}
	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return "", failWith("Base64 解码失败", err, locales.TextlabBase64DecodeFailed)
	}
	return string(raw), nil
}

func decodeBase64URL(input string) (string, error) {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, input)
	cleaned = strings.TrimRight(cleaned, "=")
	raw, err := base64.RawURLEncoding.DecodeString(cleaned)
	if err != nil {
		return "", failWith("Base64URL 解码失败", err, locales.TextlabBase64URLDecodeFailed)
	}
	return string(raw), nil
}

func decodeHexString(input string) (string, error) {
	cleaned := strings.TrimSpace(input)
	cleaned = strings.TrimPrefix(cleaned, "0x")
	cleaned = strings.TrimPrefix(cleaned, "0X")
	cleaned = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, cleaned)
	raw, err := hex.DecodeString(cleaned)
	if err != nil {
		return "", failWith("Hex 解码失败", err, locales.TextlabHexDecodeFailed)
	}
	return string(raw), nil
}

func unicodeEscape(input string) (string, error) {
	var b strings.Builder
	b.Grow(len(input) * 2)
	for _, r := range input {
		if r <= 0x7F {
			b.WriteRune(r)
		} else if r <= 0xFFFF {
			fmt.Fprintf(&b, `\u%04x`, r)
		} else {
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	return b.String(), nil
}

func unicodeUnescape(input string) (string, error) {
	var b strings.Builder
	b.Grow(len(input))
	for i := 0; i < len(input); {
		if input[i] == '\\' && i+1 < len(input) {
			if input[i+1] == 'u' && i+6 <= len(input) {
				if v, err := strconv.ParseUint(input[i+2:i+6], 16, 32); err == nil {
					b.WriteRune(rune(v))
					i += 6
					continue
				}
			}
			if input[i+1] == 'U' && i+10 <= len(input) {
				if v, err := strconv.ParseUint(input[i+2:i+10], 16, 32); err == nil {
					b.WriteRune(rune(v))
					i += 10
					continue
				}
			}
		}
		b.WriteByte(input[i])
		i++
	}
	return b.String(), nil
}
