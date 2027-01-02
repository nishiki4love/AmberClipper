package smartrule

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** CurrentRuleVersion 表示当前支持的智能分组结构化规则树版本号。 */
	CurrentRuleVersion = 1
	/** maxConditionsPerRule 限制单个智能分组规则树的最大条件条数，防止极端配置影响匹配性能。 */
	maxConditionsPerRule = 32
	/** maxRegexLength 限制单条正则条件表达式的最大字节长度。 */
	maxRegexLength = 1024
)

var urlExtractPattern = regexp.MustCompile(`(?i)\bhttps?://[^\s<>'"()]+`)

/**
 * CompiledCondition 保存经过严格校验并预编译正则缓存的单条规则条件。
 */
type CompiledCondition struct {
	Raw      domain.SmartRuleCondition
	Regex    *regexp.Regexp
	ValueSet map[string]struct{}
	ValueLow string
}

/**
 * CompiledRule 保存经过完整校验与正则预编译的智能分组规则树，可并发安全地反复执行匹配。
 */
type CompiledRule struct {
	Rule       domain.SmartRuleGroup
	Conditions []CompiledCondition
}

/**
 * ParseAndValidate 解析并严格校验智能分组规则 JSON。
 * 支持 v1 结构化规则树格式，并自动兼容旧版扁平规则 {"content_types":["link"]} 无损转换为 v1 规则树。
 * @param raw 原始 JSON 字符串。
 * @returns 校验并归一化后的 domain.SmartRuleGroup，非法时返回包装 domain.ErrInvalidRule 的错误。
 */
func ParseAndValidate(raw string) (domain.SmartRuleGroup, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return domain.SmartRuleGroup{}, fmt.Errorf("%w: empty smart rule json", domain.ErrInvalidRule)
	}

	var probe struct {
		Version      int      `json:"version"`
		Match        string   `json:"match"`
		ContentTypes []string `json:"content_types"`
	}
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return domain.SmartRuleGroup{}, fmt.Errorf("%w: invalid json: %v", domain.ErrInvalidRule, err)
	}

	// 向下兼容旧版系统预置分组扁平 JSON 格式（如 {"content_types":["link"]}）。
	if probe.Version == 0 && probe.Match == "" && len(probe.ContentTypes) > 0 {
		upgraded := domain.SmartRuleGroup{
			Version: CurrentRuleVersion,
			Match:   domain.RuleMatchAll,
			Conditions: []domain.SmartRuleCondition{
				{
					Field:    domain.RuleFieldContentType,
					Operator: domain.RuleOpIn,
					Values:   probe.ContentTypes,
				},
			},
		}
		if err := Validate(upgraded); err != nil {
			return domain.SmartRuleGroup{}, err
		}
		return upgraded, nil
	}

	var group domain.SmartRuleGroup
	if err := json.Unmarshal([]byte(trimmed), &group); err != nil {
		return domain.SmartRuleGroup{}, fmt.Errorf("%w: decode rule group: %v", domain.ErrInvalidRule, err)
	}
	if group.Version == 0 {
		group.Version = CurrentRuleVersion
	}
	if err := Validate(group); err != nil {
		return domain.SmartRuleGroup{}, err
	}
	return group, nil
}

/**
 * MarshalRule 先执行完整校验与归一化，再将智能分组规则树序列化为标准 JSON 字符串。
 * @param rule 待序列化的规则树。
 * @returns 标准 JSON 串，校验失败时返回包装 domain.ErrInvalidRule 的错误。
 */
func MarshalRule(rule domain.SmartRuleGroup) (string, error) {
	if rule.Version == 0 {
		rule.Version = CurrentRuleVersion
	}
	if err := Validate(rule); err != nil {
		return "", err
	}
	data, err := json.Marshal(rule)
	if err != nil {
		return "", fmt.Errorf("%w: marshal rule: %v", domain.ErrInvalidRule, err)
	}
	return string(data), nil
}

/**
 * Validate 对智能分组规则树执行全量结构、字段运算符兼容性、正则语法与数值边界校验。
 * @param rule 待校验的规则树。
 * @returns 合法返回 nil，非法返回包装 domain.ErrInvalidRule 的详细错误。
 */
func Validate(rule domain.SmartRuleGroup) error {
	_, err := CompileRule(rule)
	return err
}

/**
 * CompileRule 校验并编译智能分组规则树，预编译其中全部正则表达式以实现热路径零重复编译。
 * @param rule 待编译的规则树。
 * @returns 不可变且并发安全的 CompiledRule 指针。
 */
func CompileRule(rule domain.SmartRuleGroup) (*CompiledRule, error) {
	if rule.Version == 0 {
		rule.Version = CurrentRuleVersion
	}
	if rule.Version != CurrentRuleVersion {
		return nil, fmt.Errorf("%w: unsupported rule version %d", domain.ErrInvalidRule, rule.Version)
	}
	if !rule.Match.Valid() {
		return nil, fmt.Errorf("%w: invalid match mode %q", domain.ErrInvalidRule, rule.Match)
	}
	if len(rule.Conditions) == 0 {
		return nil, fmt.Errorf("%w: rule must contain at least one condition", domain.ErrInvalidRule)
	}
	if len(rule.Conditions) > maxConditionsPerRule {
		return nil, fmt.Errorf("%w: too many conditions (%d > %d)", domain.ErrInvalidRule, len(rule.Conditions), maxConditionsPerRule)
	}

	compiled := make([]CompiledCondition, 0, len(rule.Conditions))
	for i, cond := range rule.Conditions {
		cc, err := compileCondition(cond)
		if err != nil {
			return nil, fmt.Errorf("%w: condition[%d]: %v", domain.ErrInvalidRule, i, err)
		}
		compiled = append(compiled, cc)
	}

	return &CompiledRule{
		Rule:       rule,
		Conditions: compiled,
	}, nil
}

/**
 * compileCondition 校验单条条件的字段、运算符与取值，并在需要时预编译正则表达式。
 */
func compileCondition(cond domain.SmartRuleCondition) (CompiledCondition, error) {
	if !cond.Field.Valid() {
		return CompiledCondition{}, fmt.Errorf("unknown field %q", cond.Field)
	}
	if !cond.Operator.Valid() {
		return CompiledCondition{}, fmt.Errorf("unknown operator %q", cond.Operator)
	}

	cc := CompiledCondition{
		Raw:      cond,
		ValueLow: strings.ToLower(strings.TrimSpace(cond.Value)),
	}

	switch cond.Field {
	case domain.RuleFieldContentType:
		switch cond.Operator {
		case domain.RuleOpIn:
			set, err := normalizeContentTypeSet(cond.Values)
			if err != nil {
				return CompiledCondition{}, err
			}
			cc.ValueSet = set
		case domain.RuleOpEq:
			ct := domain.ContentType(cc.ValueLow)
			if !ct.Valid() {
				return CompiledCondition{}, fmt.Errorf("invalid content_type %q", cond.Value)
			}
			cc.ValueSet = map[string]struct{}{string(ct): {}}
		default:
			return CompiledCondition{}, fmt.Errorf("operator %q not supported for content_type", cond.Operator)
		}

	case domain.RuleFieldSourceApp, domain.RuleFieldDomain:
		switch cond.Operator {
		case domain.RuleOpIn:
			set := normalizeStringSet(cond.Values)
			if len(set) == 0 {
				return CompiledCondition{}, fmt.Errorf("operator in requires non-empty values")
			}
			cc.ValueSet = set
		case domain.RuleOpEq, domain.RuleOpContains:
			if cc.ValueLow == "" {
				return CompiledCondition{}, fmt.Errorf("operator %q requires non-empty value", cond.Operator)
			}
		case domain.RuleOpMatches:
			re, err := compileBoundedRegex(cond.Value)
			if err != nil {
				return CompiledCondition{}, err
			}
			cc.Regex = re
		default:
			return CompiledCondition{}, fmt.Errorf("operator %q not supported for %s", cond.Operator, cond.Field)
		}

	case domain.RuleFieldRegex:
		switch cond.Operator {
		case domain.RuleOpMatches:
			re, err := compileBoundedRegex(cond.Value)
			if err != nil {
				return CompiledCondition{}, err
			}
			cc.Regex = re
		case domain.RuleOpContains:
			if strings.TrimSpace(cond.Value) == "" {
				return CompiledCondition{}, fmt.Errorf("contains requires non-empty value")
			}
		default:
			return CompiledCondition{}, fmt.Errorf("operator %q not supported for regex", cond.Operator)
		}

	case domain.RuleFieldCharCount:
		switch cond.Operator {
		case domain.RuleOpGTE:
			if cond.Min == nil || *cond.Min < 0 {
				return CompiledCondition{}, fmt.Errorf("gte requires non-negative min")
			}
		case domain.RuleOpLTE:
			if cond.Max == nil || *cond.Max < 0 {
				return CompiledCondition{}, fmt.Errorf("lte requires non-negative max")
			}
		case domain.RuleOpBetween:
			if cond.Min == nil || cond.Max == nil || *cond.Min < 0 || *cond.Max < 0 || *cond.Min > *cond.Max {
				return CompiledCondition{}, fmt.Errorf("between requires 0 <= min <= max")
			}
		default:
			return CompiledCondition{}, fmt.Errorf("operator %q not supported for char_count", cond.Operator)
		}
	}

	return cc, nil
}

/**
 * Match 判断单条剪贴板记录是否命中当前预编译规则树。
 * 强制跳过敏感凭证（IsSecret）与已加密记录（IsEncrypted），确保隐私边界不被越权自动归类。
 * @param item 待评估的剪贴板记录。
 * @returns 命中返回 true，否则返回 false。
 */
func (r *CompiledRule) Match(item domain.ClipItem) bool {
	if r == nil || len(r.Conditions) == 0 {
		return false
	}
	if item.IsSecret || item.ContentType == domain.ContentTypeSecret || item.IsEncrypted {
		return false
	}

	switch r.Rule.Match {
	case domain.RuleMatchAny:
		for _, cond := range r.Conditions {
			if evalCondition(cond, item) {
				return true
			}
		}
		return false
	default:
		for _, cond := range r.Conditions {
			if !evalCondition(cond, item) {
				return false
			}
		}
		return true
	}
}

/**
 * evalCondition 评估单条预编译条件并在配置 Negate 时执行逻辑取反。
 */
func evalCondition(cond CompiledCondition, item domain.ClipItem) bool {
	matched := evalConditionRaw(cond, item)
	if cond.Raw.Negate {
		return !matched
	}
	return matched
}

func evalConditionRaw(cond CompiledCondition, item domain.ClipItem) bool {
	switch cond.Raw.Field {
	case domain.RuleFieldContentType:
		_, ok := cond.ValueSet[strings.ToLower(string(item.ContentType))]
		return ok

	case domain.RuleFieldSourceApp:
		candidates := make([]string, 0, 2)
		if app := strings.TrimSpace(item.SourceApp); app != "" {
			candidates = append(candidates, app)
		}
		if bundle := strings.TrimSpace(item.SourceBundleID); bundle != "" {
			candidates = append(candidates, bundle)
		}
		return matchTextCandidates(cond, candidates, false)

	case domain.RuleFieldDomain:
		hosts := extractItemDomains(item)
		return matchTextCandidates(cond, hosts, true)

	case domain.RuleFieldRegex:
		if cond.Raw.Operator == domain.RuleOpContains {
			needle := cond.ValueLow
			return strings.Contains(strings.ToLower(item.ContentText), needle) ||
				strings.Contains(strings.ToLower(item.Title), needle)
		}
		if cond.Regex == nil {
			return false
		}
		return cond.Regex.MatchString(item.ContentText) || cond.Regex.MatchString(item.Title)

	case domain.RuleFieldCharCount:
		n := item.CharCount
		if n <= 0 && item.ContentText != "" {
			n = utf8.RuneCountInString(item.ContentText)
		}
		switch cond.Raw.Operator {
		case domain.RuleOpGTE:
			return cond.Raw.Min != nil && n >= *cond.Raw.Min
		case domain.RuleOpLTE:
			return cond.Raw.Max != nil && n <= *cond.Raw.Max
		case domain.RuleOpBetween:
			return cond.Raw.Min != nil && cond.Raw.Max != nil && n >= *cond.Raw.Min && n <= *cond.Raw.Max
		}
	}
	return false
}

/**
 * matchTextCandidates 对候选文本集合执行 eq/in/contains/matches 匹配。
 * 当 domainSubdomain 为 true 时，eq 与 in 同时支持匹配目标域名的子域名（如 docs.github.com 命中 github.com）。
 */
func matchTextCandidates(cond CompiledCondition, candidates []string, domainSubdomain bool) bool {
	if len(candidates) == 0 {
		return false
	}
	for _, raw := range candidates {
		low := strings.ToLower(strings.TrimSpace(raw))
		if low == "" {
			continue
		}
		switch cond.Raw.Operator {
		case domain.RuleOpEq:
			if low == cond.ValueLow || (domainSubdomain && strings.HasSuffix(low, "."+cond.ValueLow)) {
				return true
			}
		case domain.RuleOpIn:
			if _, ok := cond.ValueSet[low]; ok {
				return true
			}
			if domainSubdomain {
				for target := range cond.ValueSet {
					if strings.HasSuffix(low, "."+target) {
						return true
					}
				}
			}
		case domain.RuleOpContains:
			if strings.Contains(low, cond.ValueLow) {
				return true
			}
		case domain.RuleOpMatches:
			if cond.Regex != nil && cond.Regex.MatchString(raw) {
				return true
			}
		}
	}
	return false
}

/**
 * extractItemDomains 从条目的正文或链接中提取去重后的小写主机域名列表。
 */
func extractItemDomains(item domain.ClipItem) []string {
	text := strings.TrimSpace(item.ContentText)
	if text == "" {
		return nil
	}
	seen := make(map[string]struct{}, 2)
	out := make([]string, 0, 2)
	addHost := func(h string) {
		h = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(h, ".")))
		if h == "" {
			return
		}
		if _, ok := seen[h]; ok {
			return
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}

	if parsed, err := url.Parse(text); err == nil && parsed.Host != "" {
		addHost(parsed.Hostname())
	}
	for _, rawURL := range urlExtractPattern.FindAllString(text, 8) {
		cleaned := strings.TrimRight(rawURL, ".,;:!?)]}")
		if parsed, err := url.Parse(cleaned); err == nil && parsed.Host != "" {
			addHost(parsed.Hostname())
		}
	}
	return out
}

func normalizeContentTypeSet(values []string) (map[string]struct{}, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("in requires non-empty content_type values")
	}
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		ct := domain.ContentType(strings.ToLower(strings.TrimSpace(v)))
		if !ct.Valid() {
			return nil, fmt.Errorf("invalid content_type %q", v)
		}
		set[string(ct)] = struct{}{}
	}
	return set, nil
}

func normalizeStringSet(values []string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		low := strings.ToLower(strings.TrimSpace(v))
		if low != "" {
			set[low] = struct{}{}
		}
	}
	return set
}

func compileBoundedRegex(expr string) (*regexp.Regexp, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, fmt.Errorf("empty regex expression")
	}
	if len(expr) > maxRegexLength {
		return nil, fmt.Errorf("regex expression exceeds %d bytes", maxRegexLength)
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid regex %q: %v", expr, err)
	}
	return re, nil
}
