package clip

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

/**
 * ErrInvalidURL 表示输入文本不是合法的单行 HTTP/HTTPS 网址。
 */
var ErrInvalidURL = errors.New("clip: invalid http url")

/**
 * trackingQueryParams 定义主流广告、统计与分享链路使用的追踪查询参数精确集合（小写匹配）。
 */
var trackingQueryParams = map[string]struct{}{
	"fbclid":    {},
	"gclid":     {},
	"gbraid":    {},
	"wbraid":    {},
	"dclid":     {},
	"msclkid":   {},
	"twclid":    {},
	"ttclid":    {},
	"yclid":     {},
	"spm":       {},
	"vd_source": {},
	"igshid":    {},
	"mc_cid":    {},
	"mc_eid":    {},
	"ref":       {},
	"ref_src":   {},
	"ref_url":   {},
	"si":        {},
	"_hsenc":    {},
	"_hsmi":     {},
	"mkt_tok":   {},
	"vero_id":   {},
}

/**
 * isTrackingParam 判断单个查询参数键名是否属于应清洗的追踪参数（包含全部 utm_* 前缀参数）。
 * @param key 原始查询参数键名。
 * @returns 命中追踪参数规则返回 true。
 */
func isTrackingParam(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	if strings.HasPrefix(lower, "utm_") {
		return true
	}
	_, ok := trackingQueryParams[lower]
	return ok
}

/**
 * IsHTTPURL 判断单行文本是否为合法的 http:// 或 https:// 链接。
 * 拒绝多行文本、含空白字符的句子以及缺少有效主机名的伪链接。
 * @param raw 原始输入字符串。
 * @returns 合法 HTTP/HTTPS URL 返回 true。
 */
func IsHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil {
		return true
	}
	// 普通域名需包含有效点分隔且不以点开头或结尾。
	return strings.Contains(host, ".") && !strings.HasPrefix(host, ".") && !strings.HasSuffix(host, ".")
}

/**
 * URLDomain 从链接中提取规范化主机域名（小写，去除常见 www. 前缀），供链接卡片展示使用。
 * @param raw 原始链接文本。
 * @returns 主机域名；解析失败时返回空字符串。
 */
func URLDomain(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	return strings.TrimPrefix(host, "www.")
}

/**
 * CleanURL 去除链接中的常见追踪查询参数（如 utm_*、fbclid、gclid、msclkid、spm、vd_source、igshid、
 * mc_cid、mc_eid、ref、ref_src、si、yclid 等），保留所有业务参数原有顺序以及锚点片段。
 * @param raw 原始 HTTP/HTTPS 链接。
 * @returns cleaned 为清洗后的纯净链接，removed 为被移除的追踪参数个数，err 为解析错误。
 */
func CleanURL(raw string) (cleaned string, removed int, err error) {
	trimmed := strings.TrimSpace(raw)
	if !IsHTTPURL(trimmed) {
		return "", 0, ErrInvalidURL
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", 0, ErrInvalidURL
	}

	if u.RawQuery == "" {
		return u.String(), 0, nil
	}

	// 按原始顺序遍历查询片段，避免 url.Values.Encode 重排业务查询参数顺序。
	pairs := strings.Split(u.RawQuery, "&")
	kept := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		if pair == "" {
			continue
		}
		rawKey := pair
		if eqIdx := strings.IndexByte(pair, '='); eqIdx >= 0 {
			rawKey = pair[:eqIdx]
		}
		decodedKey, decErr := url.QueryUnescape(rawKey)
		if decErr != nil {
			decodedKey = rawKey
		}
		if isTrackingParam(decodedKey) {
			removed++
			continue
		}
		kept = append(kept, pair)
	}

	u.RawQuery = strings.Join(kept, "&")
	return u.String(), removed, nil
}
