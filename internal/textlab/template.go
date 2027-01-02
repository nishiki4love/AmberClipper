package textlab

import (
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TemplateVarKind 区分动态模板中的内置自动求值变量与交互填参输入变量。
 */
type TemplateVarKind string

const (
	/** TemplateVarBuiltin 表示无需手动输入的内置变量（date / datetime / uuid / clipboard）。 */
	TemplateVarBuiltin TemplateVarKind = "builtin"
	/** TemplateVarInput 表示粘贴时由用户填参的交互输入变量（input:字段名|默认值 或自定义变量）。 */
	TemplateVarInput TemplateVarKind = "input"
)

/**
 * TemplateField 描述动态模板中解析出的单个去重变量定义。
 */
type TemplateField struct {
	/** Key 为变量规范化主键（内置为 date/datetime/uuid/clipboard，交互输入为字段名）。 */
	Key string `json:"key"`
	/** Label 为展示给用户的表单标签名。 */
	Label string `json:"label"`
	/** DefaultValue 为可选默认值（来源于 {{input:字段名|默认值}} 竖线右侧）。 */
	DefaultValue string `json:"default_value,omitempty"`
	/** RawPlaceholder 为首次出现时的原始占位符字面量。 */
	RawPlaceholder string `json:"raw_placeholder"`
	/** Kind 区分内置变量与交互输入变量。 */
	Kind TemplateVarKind `json:"kind"`
}

/**
 * TemplateSpec 汇总解析后的全部模板变量定义（已按首次出现顺序去重）。
 */
type TemplateSpec struct {
	Raw           string          `json:"raw"`
	Fields        []TemplateField `json:"fields"`
	BuiltinFields []TemplateField `json:"builtin_fields"`
	InputFields   []TemplateField `json:"input_fields"`
}

/**
 * HasInteractiveFields 判断模板是否包含需要用户弹窗填参的交互变量。
 * @returns 存在至少一个交互输入字段时返回 true。
 */
func (s TemplateSpec) HasInteractiveFields() bool {
	return len(s.InputFields) > 0
}

/**
 * TemplateEvalContext 为动态模板渲染提供可注入时钟、UUID 生成器与当前系统剪贴板文本上下文。
 * 测试可注入固定时钟与确定性 UUID 发生器以获得完全可预测的输出。
 */
type TemplateEvalContext struct {
	/** Now 返回当前时间；nil 时默认使用 time.Now。 */
	Now func() time.Time
	/** UUIDGen 生成 RFC 4122 UUID 字符串；nil 时默认使用 uuid.NewString。 */
	UUIDGen func() string
	/** ClipboardText 提供 {{clipboard}} 变量的当前系统剪贴板纯文本内容。 */
	ClipboardText string
}

/**
 * reTemplateToken 与 internal/clip.Classify 保持完全一致的占位符语法，
 * 覆盖内置变量（date/datetime/uuid/clipboard）、交互输入（input:字段|默认）与简洁自定义变量，
 * 同时避免误命中 JSX 内联样式 style={{ color: 'red' }}。
 */
var reTemplateToken = regexp.MustCompile(`\{\{\s*((?:date|datetime|uuid|clipboard)|input:[^}\r\n]+|[A-Za-z_\p{Han}][A-Za-z0-9_.\-\p{Han}]{0,31})\s*\}\}`)

/**
 * ParseTemplate 解析动态模板文本中的全部 {{...}} 占位符，按首次出现顺序去重并归类为内置变量与交互输入字段。
 * 同名交互字段仅生成一个表单项，渲染时自动联动替换所有出现处。
 * @param raw 原始模板文本。
 * @returns 结构化的 TemplateSpec。
 */
func ParseTemplate(raw string) TemplateSpec {
	spec := TemplateSpec{
		Raw:           raw,
		Fields:        []TemplateField{},
		BuiltinFields: []TemplateField{},
		InputFields:   []TemplateField{},
	}
	submatches := reTemplateToken.FindAllStringSubmatch(raw, -1)
	if len(submatches) == 0 {
		return spec
	}

	seen := make(map[string]int, len(submatches))
	for _, sm := range submatches {
		placeholder := sm[0]
		body := strings.TrimSpace(sm[1])
		field := parseSingleTemplateField(placeholder, body)

		dedupKey := string(field.Kind) + ":" + field.Key
		if idx, exists := seen[dedupKey]; exists {
			// 若首次出现未指定默认值而后文补齐了默认值，则补充默认提示。
			if spec.Fields[idx].DefaultValue == "" && field.DefaultValue != "" {
				spec.Fields[idx].DefaultValue = field.DefaultValue
				updateFieldDefault(spec.InputFields, field.Key, field.DefaultValue)
			}
			continue
		}

		seen[dedupKey] = len(spec.Fields)
		spec.Fields = append(spec.Fields, field)
		if field.Kind == TemplateVarBuiltin {
			spec.BuiltinFields = append(spec.BuiltinFields, field)
		} else {
			spec.InputFields = append(spec.InputFields, field)
		}
	}
	return spec
}

/**
 * RenderTemplate 使用用户填写的交互变量映射与求值上下文渲染动态模板全文。
 * 同名交互字段统一替换为同一值；未传入值时自动回退模板声明的默认值；内置变量实时求值。
 * @param raw 原始模板文本。
 * @param vals 用户填写的变量值映射（键为字段名 Key）。
 * @param evalCtx 时钟、UUID 与当前剪贴板文本上下文。
 * @returns 渲染完成的最终文本及可能的错误。
 */
func RenderTemplate(raw string, vals map[string]string, evalCtx TemplateEvalContext) (string, error) {
	nowFn := evalCtx.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	uuidGen := evalCtx.UUIDGen
	if uuidGen == nil {
		uuidGen = uuid.NewString
	}

	// 同一次渲染内缓存生成的 UUID 与交互字段默认值，确保同名占位符替换一致。
	spec := ParseTemplate(raw)
	defaultByKey := make(map[string]string, len(spec.InputFields))
	for _, f := range spec.InputFields {
		defaultByKey[f.Key] = f.DefaultValue
	}

	var generatedUUID string
	out := reTemplateToken.ReplaceAllStringFunc(raw, func(match string) string {
		sm := reTemplateToken.FindStringSubmatch(match)
		if len(sm) < 2 {
			return match
		}
		body := strings.TrimSpace(sm[1])
		field := parseSingleTemplateField(match, body)

		if field.Kind == TemplateVarBuiltin {
			switch field.Key {
			case "date":
				return now.Format("2006-01-02")
			case "datetime":
				return now.Format("2006-01-02 15:04:05")
			case "uuid":
				if generatedUUID == "" {
					generatedUUID = uuidGen()
				}
				return generatedUUID
			case "clipboard":
				return evalCtx.ClipboardText
			}
		}

		if vals != nil {
			if v, ok := vals[field.Key]; ok {
				return v
			}
		}
		if field.DefaultValue != "" {
			return field.DefaultValue
		}
		return defaultByKey[field.Key]
	})

	return out, nil
}

/**
 * BuiltinVarLabel 返回模板内置变量的展示名称，随界面语言变化；key 不是内置变量时返回空字符串。
 * TemplateField.Label 在解析时取值，长期显示的视图应在绑定里改用本函数。
 */
func BuiltinVarLabel(key string) string {
	switch key {
	case "date":
		return locales.TextlabVarDate()
	case "datetime":
		return locales.TextlabVarDatetime()
	case "uuid":
		return locales.TextlabVarUUID()
	case "clipboard":
		return locales.TextlabVarClipboard()
	default:
		return ""
	}
}

func parseSingleTemplateField(rawPlaceholder string, body string) TemplateField {
	if label := BuiltinVarLabel(body); label != "" {
		return TemplateField{
			Key:            body,
			Label:          label,
			RawPlaceholder: rawPlaceholder,
			Kind:           TemplateVarBuiltin,
		}
	}

	if strings.HasPrefix(body, "input:") {
		rest := strings.TrimPrefix(body, "input:")
		name := rest
		defVal := ""
		if pipeIdx := strings.IndexByte(rest, '|'); pipeIdx >= 0 {
			name = rest[:pipeIdx]
			defVal = rest[pipeIdx+1:]
		}
		name = strings.TrimSpace(name)
		return TemplateField{
			Key:            name,
			Label:          name,
			DefaultValue:   strings.TrimSpace(defVal),
			RawPlaceholder: rawPlaceholder,
			Kind:           TemplateVarInput,
		}
	}

	return TemplateField{
		Key:            body,
		Label:          body,
		RawPlaceholder: rawPlaceholder,
		Kind:           TemplateVarInput,
	}
}

func updateFieldDefault(fields []TemplateField, key string, defVal string) {
	for i := range fields {
		if fields[i].Key == key {
			fields[i].DefaultValue = defVal
			return
		}
	}
}
