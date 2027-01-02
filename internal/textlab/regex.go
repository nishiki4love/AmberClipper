package textlab

import (
	"regexp"
	"strings"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * RegexReplaceRequest 定义文本工坊独立正则查找替换栏的输入参数与标志位。
 */
type RegexReplaceRequest struct {
	/** Pattern 为待编译的正则表达式模式。 */
	Pattern string `json:"pattern"`
	/** Replacement 为替换模板（支持 $1、${name} 等标准捕获组引用）。 */
	Replacement string `json:"replacement"`
	/** CaseInsensitive 为 true 时启用大小写不敏感标志 (?i)。 */
	CaseInsensitive bool `json:"case_insensitive"`
	/** Multiline 为 true 时启用多行锚点标志 (?m)，使 ^ 与 $ 匹配每行首尾。 */
	Multiline bool `json:"multiline"`
	/** DotAll 为 true 时启用单行点号标志 (?s)，使 . 匹配换行符。 */
	DotAll bool `json:"dot_all"`
	/** ReplaceAll 为 true 时替换全部命中，为 false 时仅替换首个命中项。 */
	ReplaceAll bool `json:"replace_all"`
}

/**
 * RegexMatchSpan 描述单个正则命中项在原输入文本中的字节区间与原始子串。
 */
type RegexMatchSpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Match string `json:"match"`
}

/**
 * RegexReplaceResult 封装正则查找替换后的输出文本、命中总数与逐项字节区间列表。
 */
type RegexReplaceResult struct {
	Output     string           `json:"output"`
	MatchCount int              `json:"match_count"`
	Matches    []RegexMatchSpan `json:"matches"`
}

/**
 * RegexReplace 执行纯本地 RE2 线性时间正则表达式查找替换（免疫灾难性回溯）。
 * 当 Pattern 为空时直接原样返回输入与 0 命中；当正则语法非法时返回清晰的中文错误提示供界面标红。
 * @param input 待处理的原始文本。
 * @param req 正则模式、替换串与标志位参数。
 * @returns 替换结果与可能的语法编译错误。
 */
func RegexReplace(input string, req RegexReplaceRequest) (RegexReplaceResult, error) {
	if req.Pattern == "" {
		return RegexReplaceResult{
			Output:     input,
			MatchCount: 0,
			Matches:    []RegexMatchSpan{},
		}, nil
	}

	expr := buildFlaggedRegexPattern(req)
	re, err := regexp.Compile(expr)
	if err != nil {
		return RegexReplaceResult{}, failWith("正则表达式语法错误", err, locales.TextlabRegexInvalid)
	}

	allLocs := re.FindAllStringIndex(input, -1)
	matches := make([]RegexMatchSpan, 0, len(allLocs))
	for _, loc := range allLocs {
		matches = append(matches, RegexMatchSpan{
			Start: loc[0],
			End:   loc[1],
			Match: input[loc[0]:loc[1]],
		})
	}

	if len(allLocs) == 0 {
		return RegexReplaceResult{
			Output:     input,
			MatchCount: 0,
			Matches:    matches,
		}, nil
	}

	var output string
	if req.ReplaceAll {
		output = re.ReplaceAllString(input, req.Replacement)
	} else {
		subLoc := re.FindStringSubmatchIndex(input)
		if subLoc != nil {
			expanded := re.ExpandString(nil, req.Replacement, input, subLoc)
			output = input[:subLoc[0]] + string(expanded) + input[subLoc[1]:]
		} else {
			output = input
		}
	}

	return RegexReplaceResult{
		Output:     output,
		MatchCount: len(matches),
		Matches:    matches,
	}, nil
}

/**
 * buildFlaggedRegexPattern 将布尔标志位拼接为 Go RE2 内联标志前缀。
 */
func buildFlaggedRegexPattern(req RegexReplaceRequest) string {
	var flags strings.Builder
	if req.CaseInsensitive {
		flags.WriteByte('i')
	}
	if req.Multiline {
		flags.WriteByte('m')
	}
	if req.DotAll {
		flags.WriteByte('s')
	}
	if flags.Len() == 0 {
		return req.Pattern
	}
	return "(?" + flags.String() + ")" + req.Pattern
}
