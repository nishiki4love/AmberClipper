package privacy

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

/**
 * SecretKind 表示本地敏感凭证检测器支持的 6 类凭证类型。
 */
type SecretKind string

const (
	/** SecretKindPrivateKey 表示 PEM / PGP 格式私钥文本。 */
	SecretKindPrivateKey SecretKind = "private_key"
	/** SecretKindCloudKey 表示 AWS、阿里云、腾讯云等主流云平台访问密钥。 */
	SecretKindCloudKey SecretKind = "cloud_key"
	/** SecretKindAPIKey 表示 GitHub、OpenAI、Stripe、Slack、Google 等服务 API 令牌。 */
	SecretKindAPIKey SecretKind = "api_key"
	/** SecretKindJWT 表示头部包含 alg 声明的三段式 JSON Web Token。 */
	SecretKindJWT SecretKind = "jwt"
	/** SecretKindChineseID 表示通过 GB 11643 校验码验证的中国大陆 18 位居民身份证号。 */
	SecretKindChineseID SecretKind = "chinese_id"
	/** SecretKindBankCard 表示通过 Luhn 算法校验的 16 至 19 位银行卡号。 */
	SecretKindBankCard SecretKind = "bank_card"
)

/**
 * Label 返回敏感凭证类型的简体中文展示标签。
 * @returns 简体中文凭证类别名称。
 */
func (k SecretKind) Label() string {
	switch k {
	case SecretKindPrivateKey:
		return "私钥"
	case SecretKindCloudKey:
		return "云平台密钥"
	case SecretKindAPIKey:
		return "API 密钥"
	case SecretKindJWT:
		return "JWT 令牌"
	case SecretKindChineseID:
		return "身份证号"
	case SecretKindBankCard:
		return "银行卡号"
	default:
		return "敏感凭证"
	}
}

/**
 * SecretMatch 描述文本中命中的一条敏感凭证及其位置与脱敏展示结果。
 */
type SecretMatch struct {
	/** Kind 为命中的敏感凭证类别。 */
	Kind SecretKind
	/** Value 为原始命中的敏感子串。 */
	Value string
	/** Masked 为脱敏后的安全展示文本（如 sk-live-••••••7a9f）。 */
	Masked string
	/** Start 为命中子串在原文本中的起始字节偏移。 */
	Start int
	/** End 为命中子串在原文本中的结束字节偏移（开区间）。 */
	End int
}

var (
	/** PEM 私钥区块或单行头正则（严格匹配 PRIVATE KEY，排除 PUBLIC KEY）。 */
	rePEMPrivateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9]+ )?PRIVATE KEY(?: BLOCK)?-----.*?-----END (?:[A-Z0-9]+ )?PRIVATE KEY(?: BLOCK)?-----`)
	rePEMPrivateKeyHead  = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )?PRIVATE KEY(?: BLOCK)?-----`)

	/** 主流云平台访问密钥正则：AWS (AKIA/ASIA)、阿里云 (LTAI)、腾讯云 (AKID)。 */
	reAWSKey     = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reAliyunKey  = regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,24}\b`)
	reTencentKey = regexp.MustCompile(`\bAKID[A-Za-z0-9]{32}\b`)

	/** 主流服务 API 密钥正则：GitHub、OpenAI / Stripe、Google API、Slack。 */
	reGitHubToken     = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b`)
	reGitHubFineToken = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`)
	rePrefixedSKToken = regexp.MustCompile(`\b(?:sk|rk)[-_](?:live|test|proj)[-_][A-Za-z0-9_-]{12,}\b`)
	reGenericSKToken  = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`)
	reGoogleAPIKey    = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)
	reSlackToken      = regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`)

	/** JWT 三段式候选正则，命中后需进一步执行 Base64URL 与 JSON 头部 alg 校验。 */
	reJWTCandidate = regexp.MustCompile(`\b([A-Za-z0-9_-]{6,})\.([A-Za-z0-9_-]{4,})\.([A-Za-z0-9_-]{4,})\b`)

	/** 中国大陆 18 位身份证号候选正则，命中后需执行出生日期与 GB 11643 校验码验证。 */
	reChineseIDCandidate = regexp.MustCompile(`(?:^|[^0-9A-Za-z])([1-9]\d{5}(?:18|19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[\dXx])(?:$|[^0-9A-Za-z])`)

	/** 16 至 19 位银行卡号候选正则（允许空格或连字符分组），命中后需执行 MII 前缀与 Luhn 算法校验。 */
	reBankCardCandidate = regexp.MustCompile(`(?:^|[^0-9A-Za-z])([2-6](?:[ -]?\d){15,18})(?:$|[^0-9A-Za-z])`)
)

/**
 * knownMaskPrefixes 定义脱敏展示时保留可读前缀的常见密钥头，按长度降序排列以确保最长前缀优先命中。
 */
var knownMaskPrefixes = []string{
	"github_pat_",
	"sk-live-",
	"sk_live_",
	"sk-test-",
	"sk_test_",
	"sk-proj-",
	"rk-live-",
	"rk_live_",
	"rk-test-",
	"rk_test_",
	"xoxb-",
	"xoxp-",
	"xoxa-",
	"xoxr-",
	"xoxs-",
	"ghp_",
	"gho_",
	"ghu_",
	"ghs_",
	"ghr_",
	"AKIA",
	"ASIA",
	"LTAI",
	"AKID",
	"AIza",
	"sk-",
}

/**
 * DetectSecret 检测输入文本中是否包含任意已知类型的敏感凭证，返回优先级最高的首个命中结果。
 * @param text 待检测的剪贴板纯文本。
 * @returns 命中的 SecretMatch 与布尔标志。
 */
func DetectSecret(text string) (SecretMatch, bool) {
	matches := DetectAllSecrets(text)
	if len(matches) == 0 {
		return SecretMatch{}, false
	}
	return matches[0], true
}

/**
 * DetectAllSecrets 扫描文本中全部非重叠的敏感凭证命中项，按高确定性类别与出现位置排序。
 * 该接口同时服务于剪贴板敏感分类及二期截图画布一键敏感打码定位。
 * @param text 待扫描的纯文本。
 * @returns 去重且无区间重叠的敏感凭证命中切片。
 */
func DetectAllSecrets(text string) []SecretMatch {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	var candidates []SecretMatch
	addMatch := func(kind SecretKind, start, end int) {
		val := text[start:end]
		candidates = append(candidates, SecretMatch{
			Kind:   kind,
			Value:  val,
			Masked: MaskSecret(val),
			Start:  start,
			End:    end,
		})
	}

	// 1. PEM 私钥（优先完整区块，其次独立私钥头）
	pemFound := false
	for _, loc := range rePEMPrivateKeyBlock.FindAllStringIndex(text, -1) {
		addMatch(SecretKindPrivateKey, loc[0], loc[1])
		pemFound = true
	}
	if !pemFound {
		for _, loc := range rePEMPrivateKeyHead.FindAllStringIndex(text, -1) {
			addMatch(SecretKindPrivateKey, loc[0], loc[1])
		}
	}

	// 2. 云平台密钥
	for _, loc := range reAWSKey.FindAllStringIndex(text, -1) {
		addMatch(SecretKindCloudKey, loc[0], loc[1])
	}
	for _, loc := range reAliyunKey.FindAllStringIndex(text, -1) {
		val := text[loc[0]:loc[1]]
		if hasMixedAlphaNum(val[4:]) {
			addMatch(SecretKindCloudKey, loc[0], loc[1])
		}
	}
	for _, loc := range reTencentKey.FindAllStringIndex(text, -1) {
		addMatch(SecretKindCloudKey, loc[0], loc[1])
	}

	// 3. 服务与 API 密钥
	for _, re := range []*regexp.Regexp{
		reGitHubToken,
		reGitHubFineToken,
		rePrefixedSKToken,
		reGoogleAPIKey,
		reSlackToken,
	} {
		for _, loc := range re.FindAllStringIndex(text, -1) {
			addMatch(SecretKindAPIKey, loc[0], loc[1])
		}
	}
	for _, loc := range reGenericSKToken.FindAllStringIndex(text, -1) {
		val := text[loc[0]:loc[1]]
		if hasMixedAlphaNum(val[3:]) {
			addMatch(SecretKindAPIKey, loc[0], loc[1])
		}
	}

	// 4. JWT（需三段 Base64URL 且头部 JSON 包含非空 alg 字段）
	for _, sub := range reJWTCandidate.FindAllStringSubmatchIndex(text, -1) {
		headerPart := text[sub[2]:sub[3]]
		payloadPart := text[sub[4]:sub[5]]
		sigPart := text[sub[6]:sub[7]]
		if isValidJWTParts(headerPart, payloadPart, sigPart) {
			addMatch(SecretKindJWT, sub[0], sub[1])
		}
	}

	// 5. 中国大陆 18 位身份证号（GB 11643 校验码 + 合法出生日期）
	for _, sub := range reChineseIDCandidate.FindAllStringSubmatchIndex(text, -1) {
		idStr := text[sub[2]:sub[3]]
		if IsValidChineseID(idStr) {
			addMatch(SecretKindChineseID, sub[2], sub[3])
		}
	}

	// 6. 银行卡号（16~19 位 + Luhn 算法校验）
	for _, sub := range reBankCardCandidate.FindAllStringSubmatchIndex(text, -1) {
		rawCard := text[sub[2]:sub[3]]
		if isValidBankCard(rawCard) {
			addMatch(SecretKindBankCard, sub[2], sub[3])
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	// 按优先级与区间长度消除重叠命中（例如避免 18 位身份证号被重复识别为银行卡号）。
	sort.Slice(candidates, func(i, j int) bool {
		pi := secretKindPriority(candidates[i].Kind)
		pj := secretKindPriority(candidates[j].Kind)
		if pi != pj {
			return pi < pj
		}
		if candidates[i].Start != candidates[j].Start {
			return candidates[i].Start < candidates[j].Start
		}
		return (candidates[i].End - candidates[i].Start) > (candidates[j].End - candidates[j].Start)
	})

	selected := make([]SecretMatch, 0, len(candidates))
	for _, c := range candidates {
		overlapped := false
		for _, kept := range selected {
			if c.Start < kept.End && kept.Start < c.End {
				overlapped = true
				break
			}
		}
		if !overlapped {
			selected = append(selected, c)
		}
	}

	sort.Slice(selected, func(i, j int) bool {
		if selected[i].Start != selected[j].Start {
			return selected[i].Start < selected[j].Start
		}
		return secretKindPriority(selected[i].Kind) < secretKindPriority(selected[j].Kind)
	})
	return selected
}

/**
 * MaskSecret 对敏感凭证原始文本执行安全掩码格式化，供敏感凭证卡片默认遮挡展示。
 * 保留非敏感类型前缀与末尾 4 位特征字符（例如 sk-live-••••••7a9f），确保中间凭据正文不外泄。
 * @param raw 原始敏感凭证文本。
 * @returns 脱敏后的展示字符串。
 */
func MaskSecret(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	// PEM 私钥仅保留首行标记头并掩码全部密钥体。
	if loc := rePEMPrivateKeyHead.FindStringIndex(trimmed); loc != nil {
		return trimmed[loc[0]:loc[1]] + " ••••••"
	}

	// 已知密钥前缀：保留前缀 + 6 个圆点 + 末尾 4 位，契合 DESIGN.md 5.3 规范。
	for _, prefix := range knownMaskPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			rest := trimmed[len(prefix):]
			restRunes := []rune(rest)
			if len(restRunes) > 6 {
				return prefix + "••••••" + string(restRunes[len(restRunes)-4:])
			}
			return prefix + "••••••"
		}
	}

	// 常规凭证（JWT、身份证号、银行卡号及通用密钥）：按长度分级掩码。
	runes := []rune(trimmed)
	n := len(runes)
	switch {
	case n <= 4:
		return "••••"
	case n <= 8:
		return string(runes[:2]) + "••••" + string(runes[n-2:])
	default:
		head := 4
		if strings.Count(trimmed, ".") == 2 && n >= 16 {
			head = 6
		}
		return string(runes[:head]) + "••••••" + string(runes[n-4:])
	}
}

/**
 * IsValidChineseID 依据 GB 11643-1999 规范校验中国大陆 18 位居民身份证号。
 * 同时检查长度、前 17 位全数字、合法公历出生日期与加权校验码，大幅降低长串数字误报。
 * @param id 待校验的 18 位身份证号字符串。
 * @returns 格式、日期与校验码均合法时返回 true。
 */
func IsValidChineseID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if len(trimmed) != 18 {
		return false
	}
	if trimmed[0] < '1' || trimmed[0] > '9' {
		return false
	}

	weights := [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	checkMap := [11]byte{'1', '0', 'X', '9', '8', '7', '6', '5', '4', '3', '2'}

	sum := 0
	for i := 0; i < 17; i++ {
		ch := trimmed[i]
		if ch < '0' || ch > '9' {
			return false
		}
		sum += int(ch-'0') * weights[i]
	}

	// 校验出生日期是否真实存在于公历中（例如拒绝 20230230）。
	year, err1 := strconv.Atoi(trimmed[6:10])
	month, err2 := strconv.Atoi(trimmed[10:12])
	day, err3 := strconv.Atoi(trimmed[12:14])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	if year < 1800 || year > 2100 || month < 1 || month > 12 || day < 1 || day > 31 {
		return false
	}
	birth := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if birth.Year() != year || int(birth.Month()) != month || birth.Day() != day {
		return false
	}

	expected := checkMap[sum%11]
	actual := byte(unicode.ToUpper(rune(trimmed[17])))
	return actual == expected
}

/**
 * IsValidLuhn 对纯数字字符串执行 Luhn（模 10）校验算法。
 * @param digits 仅包含 ASCII 数字 0~9 的字符串。
 * @returns 非空且满足 Luhn 校验和且非全相同数字时返回 true。
 */
func IsValidLuhn(digits string) bool {
	if len(digits) < 2 {
		return false
	}

	allSame := true
	first := digits[0]
	sum := 0
	double := false

	for i := len(digits) - 1; i >= 0; i-- {
		ch := digits[i]
		if ch < '0' || ch > '9' {
			return false
		}
		if ch != first {
			allSame = false
		}
		d := int(ch - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}

	if allSame {
		return false
	}
	return sum%10 == 0
}

/**
 * isValidBankCard 剥离银行卡号中的空格与连字符后校验位数（16~19 位）、常见发卡机构前缀与 Luhn 校验和。
 * @param raw 候选卡号字符串。
 * @returns 合法银行卡号返回 true。
 */
func isValidBankCard(raw string) bool {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch {
		case ch >= '0' && ch <= '9':
			b.WriteByte(ch)
		case ch == ' ' || ch == '-':
			continue
		default:
			return false
		}
	}

	digits := b.String()
	if len(digits) < 16 || len(digits) > 19 {
		return false
	}
	if digits[0] < '2' || digits[0] > '6' {
		return false
	}
	return IsValidLuhn(digits)
}

/**
 * isValidJWTParts 校验三段式 JWT 是否均满足 Base64URL 编码且头部 JSON 包含非空 alg 字段。
 * @param header Base64URL 编码的头部。
 * @param payload Base64URL 编码的载荷。
 * @param sig Base64URL 编码的签名。
 * @returns 确认为有效 JWT 时返回 true。
 */
func isValidJWTParts(header, payload, sig string) bool {
	headerBytes, err := base64.RawURLEncoding.DecodeString(header)
	if err != nil || len(headerBytes) == 0 {
		return false
	}
	if _, err := base64.RawURLEncoding.DecodeString(payload); err != nil {
		return false
	}
	if _, err := base64.RawURLEncoding.DecodeString(sig); err != nil {
		return false
	}

	var headerObj map[string]any
	if err := json.Unmarshal(headerBytes, &headerObj); err != nil {
		return false
	}
	algVal, ok := headerObj["alg"]
	if !ok {
		return false
	}
	algStr, ok := algVal.(string)
	return ok && strings.TrimSpace(algStr) != ""
}

/**
 * hasMixedAlphaNum 判断密钥主体是否同时包含字母与数字，用于降低通用前缀（如 sk- / LTAI）对普通英文短语的误报。
 * @param s 密钥主体子串。
 * @returns 同时包含至少一个字母与一个数字时返回 true。
 */
func hasMixedAlphaNum(s string) bool {
	hasLetter := false
	hasDigit := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			hasLetter = true
		}
		if hasLetter && hasDigit {
			return true
		}
	}
	return false
}

/**
 * secretKindPriority 定义敏感凭证重叠裁决时的优先级顺序（数值越小优先级越高）。
 * @param kind 敏感凭证类型。
 * @returns 优先级序号。
 */
func secretKindPriority(kind SecretKind) int {
	switch kind {
	case SecretKindPrivateKey:
		return 1
	case SecretKindCloudKey:
		return 2
	case SecretKindAPIKey:
		return 3
	case SecretKindJWT:
		return 4
	case SecretKindChineseID:
		return 5
	case SecretKindBankCard:
		return 6
	default:
		return 99
	}
}
