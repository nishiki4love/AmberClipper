/**
 * @file internal/ui/syntax.go
 * @description 委托共享包 internal/syntax 提供离线词法高亮与动态模板变量高亮，
 * 与桌面代码便利贴（internal/pin）保持完全一致的词法解析与低饱和主题着色语义。
 */
package ui

import (
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/syntax"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * highlightCodeSpans 委托 internal/syntax.HighlightCodeSpans 将代码文本切分为克制多色等宽 ui.Span 序列。
 * @param raw 原始代码文本。
 * @param t 当前语义主题 Token。
 * @param maxLines 最多保留行数，<= 0 表示不裁剪行数。
 * @param maxLineRunes 单行最大字符数，<= 0 表示不截断。
 * @returns 带主题颜色的 ui.Span 切片。
 */
func highlightCodeSpans(raw string, t theme.Theme, maxLines, maxLineRunes int) []ui.Span {
	return syntax.HighlightCodeSpans(raw, t, maxLines, maxLineRunes)
}

/**
 * highlightTemplateSpans 委托 internal/syntax.HighlightTemplateSpans 将动态模板中的 {{...}} 占位符高亮为 AccentText。
 * @param raw 原始模板正文。
 * @param t 当前语义主题 Token。
 * @param maxLines 最多保留行数，<= 0 表示不裁剪。
 * @param maxLineRunes 单行最大字符数。
 * @returns 带主题焦点色高亮占位符的 ui.Span 切片。
 */
func highlightTemplateSpans(raw string, t theme.Theme, maxLines, maxLineRunes int) []ui.Span {
	return syntax.HighlightTemplateSpans(raw, t, maxLines, maxLineRunes)
}
