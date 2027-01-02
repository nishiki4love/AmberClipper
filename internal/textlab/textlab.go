/**
 * Package textlab 提供 AmberClipper 纯本地离线文本工坊（F-10）的全部核心能力：
 * 四大类文本变换、零宽字符检测与一键清洗、字符/词/行数统计、独立正则查找替换以及动态模板解析与变量求值。
 * 所有处理均在本地内存离线执行，零外部网络请求，零 UI 框架依赖。
 */
package textlab

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/usertext"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * ErrUnknownTransform 表示请求的文本变换标识未注册。
 */
var ErrUnknownTransform = errors.New("textlab: unknown transform id")

/**
 * TransformCategory 表示本地文本工坊内置变换的四大分类（对齐 Product.md 5.4 节）。
 */
type TransformCategory string

const (
	/** CategoryClean 表示清洗与排版分类。 */
	CategoryClean TransformCategory = "clean"
	/** CategoryCasing 表示大小写与命名规范转换分类。 */
	CategoryCasing TransformCategory = "casing"
	/** CategoryDevFormat 表示开发格式（JSON/SQL/JWT/CSV）与编解码分类。 */
	CategoryDevFormat TransformCategory = "dev_format"
	/** CategoryLinesExtract 表示行处理、信息提取与敏感脱敏分类。 */
	CategoryLinesExtract TransformCategory = "lines_extract"
)

/**
 * AllCategories 返回四大文本变换分类的固定有序切片。
 * @returns 分类枚举切片。
 */
func AllCategories() []TransformCategory {
	return []TransformCategory{
		CategoryClean,
		CategoryCasing,
		CategoryDevFormat,
		CategoryLinesExtract,
	}
}

/**
 * Label 返回分类的展示名称，随界面语言变化。
 * @returns 分类名。
 */
func (c TransformCategory) Label() string {
	switch c {
	case CategoryClean:
		return locales.TextlabCategoryClean()
	case CategoryCasing:
		return locales.TextlabCategoryCasing()
	case CategoryDevFormat:
		return locales.TextlabCategoryDevFormat()
	case CategoryLinesExtract:
		return locales.TextlabCategoryLines()
	default:
		return locales.TextlabCategoryOther()
	}
}

/**
 * TransformOp 描述单个内置本地文本变换操作的元信息与纯函数入口。
 */
type TransformOp struct {
	/** ID 为稳定的英文唯一标识符。 */
	ID string
	/** Category 为所属的四大分类之一。 */
	Category TransformCategory
	/** Name 为界面展示名称，由 AllTransforms、TransformsByCategory 与 FindTransform 按调用时的界面语言填写。 */
	Name string
	/** Description 为简短功能说明，填写时机与 Name 相同。 */
	Description string
	/** Run 执行纯本地文本变换并返回结果或友好错误。 */
	Run func(input string) (string, error)

	// 注册表只保存取文案的函数：注册发生在包初始化阶段，此时取文案会让框架缓存语言。
	name  func() string
	about func() string
}

/** localized 返回按当前界面语言填好名称与说明的副本。 */
func (op TransformOp) localized() TransformOp {
	op.Name, op.Description = op.name(), op.about()
	return op
}

/** fixedName 用于 camelCase 一类各语言写法相同的变换名。 */
func fixedName(name string) func() string {
	return func() string { return name }
}

/**
 * failWith 生成附带底层原因的处理错误。Error() 保持固定的中文，便于写日志；界面经 usertext.Reason 取当前语言的整句。
 */
func failWith(log string, cause error, say func(reason string) string) error {
	return usertext.Wrap(fmt.Errorf("%s: %w", log, cause), func() string { return say(usertext.Reason(cause)) })
}

/**
 * TextStats 汇总输入文本的字符、词数、行数、字节数与隐形零宽字符统计信息。
 */
type TextStats struct {
	/** Chars 为 Unicode 字符总数（rune 数）。 */
	Chars int `json:"chars"`
	/** NonSpaceChars 为不含空白字符的 Unicode 字符数。 */
	NonSpaceChars int `json:"non_space_chars"`
	/** Words 为英文单词数与中日韩表意单字数之和。 */
	Words int `json:"words"`
	/** Lines 为文本行数（空串为 0）。 */
	Lines int `json:"lines"`
	/** Bytes 为 UTF-8 编码字节数。 */
	Bytes int `json:"bytes"`
	/** ZeroWidthCount 为检测到的隐形零宽与软连字符总数。 */
	ZeroWidthCount int `json:"zero_width_count"`
}

var (
	allTransforms   []TransformOp
	transformLookup map[string]TransformOp
)

func init() {
	ops := make([]TransformOp, 0, 64)
	ops = append(ops, cleanTransforms()...)
	ops = append(ops, casingTransforms()...)
	ops = append(ops, devFormatTransforms()...)
	ops = append(ops, linesExtractTransforms()...)

	allTransforms = ops
	transformLookup = make(map[string]TransformOp, len(ops))
	for _, op := range ops {
		transformLookup[op.ID] = op
	}
}

/**
 * AllTransforms 返回文本工坊内置全部变换项的只读副本（按四大分类有序排列）。
 * @returns 全部 TransformOp 切片。
 */
func AllTransforms() []TransformOp {
	out := make([]TransformOp, len(allTransforms))
	for i, op := range allTransforms {
		out[i] = op.localized()
	}
	return out
}

/**
 * TransformsByCategory 返回指定分类下的全部内置文本变换项。
 * @param cat 目标分类；传空串时返回全部变换项。
 * @returns 匹配的 TransformOp 切片。
 */
func TransformsByCategory(cat TransformCategory) []TransformOp {
	if cat == "" {
		return AllTransforms()
	}
	out := make([]TransformOp, 0, 16)
	for _, op := range allTransforms {
		if op.Category == cat {
			out = append(out, op.localized())
		}
	}
	return out
}

/**
 * FindTransform 按唯一 ID 查找内置文本变换定义。视图需要随语言切换更新名称时，在绑定里按 ID 重新查找即可。
 * @param id 变换唯一标识。
 * @returns 命中的 TransformOp 与布尔标志。
 */
func FindTransform(id string) (TransformOp, bool) {
	op, ok := transformLookup[strings.TrimSpace(id)]
	if !ok {
		return TransformOp{}, false
	}
	return op.localized(), true
}

/**
 * ApplyTransform 按 ID 查找并执行对应的本地文本变换函数。
 * @param id 变换唯一标识。
 * @param input 输入文本。
 * @returns 变换后的文本及可能的错误。
 */
func ApplyTransform(id string, input string) (string, error) {
	op, ok := FindTransform(id)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownTransform, id)
	}
	return op.Run(input)
}

/**
 * isZeroWidthRune 判断字符是否属于常见隐形零宽字符、字节序标记或软连字符。
 */
func isZeroWidthRune(r rune) bool {
	switch r {
	case '\u200B', // ZERO WIDTH SPACE
		'\u200C', // ZERO WIDTH NON-JOINER
		'\u200D', // ZERO WIDTH JOINER
		'\u200E', // LEFT-TO-RIGHT MARK
		'\u200F', // RIGHT-TO-LEFT MARK
		'\u2060', // WORD JOINER
		'\uFEFF', // ZERO WIDTH NO-BREAK SPACE / BOM
		'\u00AD', // SOFT HYPHEN
		'\u180E': // MONGOLIAN VOWEL SEPARATOR
		return true
	default:
		return false
	}
}

/**
 * DetectZeroWidth 统计文本中包含的隐形零宽字符数量，用于卡片与文本工坊顶栏提示一键清洗。
 * @param text 待检测文本。
 * @returns 零宽字符个数。
 */
func DetectZeroWidth(text string) int {
	count := 0
	for _, r := range text {
		if isZeroWidthRune(r) {
			count++
		}
	}
	return count
}

/**
 * StripZeroWidth 移除文本中的全部隐形零宽字符与 BOM 标记，保持其余内容完整不变。
 * @param text 原始文本。
 * @returns 清洗后的纯净文本。
 */
func StripZeroWidth(text string) string {
	if DetectZeroWidth(text) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if !isZeroWidthRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

/**
 * ComputeTextStats 统计文本的字符数、非空白字符数、词数（兼容中英混排）、行数、字节数与零宽字符数。
 * @param text 待统计文本。
 * @returns 完整的 TextStats 结构体。
 */
func ComputeTextStats(text string) TextStats {
	stats := TextStats{
		Chars: utf8.RuneCountInString(text),
		Bytes: len(text),
	}
	if text == "" {
		return stats
	}

	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	stats.Lines = strings.Count(normalized, "\n") + 1

	inLatinWord := false
	for _, r := range text {
		if isZeroWidthRune(r) {
			stats.ZeroWidthCount++
		}
		if !unicode.IsSpace(r) {
			stats.NonSpaceChars++
		}
		if isCJKRune(r) {
			stats.Words++
			inLatinWord = false
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			if !inLatinWord {
				stats.Words++
				inLatinWord = true
			}
		} else {
			inLatinWord = false
		}
	}
	return stats
}

/**
 * isCJKRune 判断码点是否属于中日韩表意文字、假名或谚文。
 */
func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

/**
 * normalizeNewlines 将 CRLF 与 CR 统一规整为 LF。
 */
func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}
