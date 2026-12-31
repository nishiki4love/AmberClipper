/**
 * Package ocr 提供 AmberClipper 的纯本地离线文字识别（OCR）与二维码解析领域编排能力。
 *
 * 本包基于 modules/macvision 原生视觉识别契约构建，实现：
 * 1. domain.OCRService 领域接口与多栏/表格排版整理；
 * 2. 单图多二维码离线解析、安全 http/https 协议校验与默认关闭的自动跳转控制；
 * 3. 与 SQLite + FTS5 资料库的联动回写，支撑截图“以文搜图”闭环。
 */
package ocr

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

const (
	/** lineOverlapRatioThreshold 为判定两个文本块属于同一视觉行的最小纵坐标重叠比例阈值。 */
	lineOverlapRatioThreshold = 0.45
	/** columnGapHeightFactor 为同一视觉行内相邻文本块插入制表符（\t）的水平间隙字高倍率阈值。 */
	columnGapHeightFactor = 1.8
	/** paragraphGapHeightFactor 为相邻视觉行间插入空行分段的垂直间距行高倍率阈值。 */
	paragraphGapHeightFactor = 1.5
)

/**
 * layoutBlock 表示归一化到统一坐标系（像素或归一化坐标）的待排版文本块。
 */
type layoutBlock struct {
	text    string
	left    float64
	right   float64
	top     float64
	bottom  float64
	width   float64
	height  float64
	centerY float64
	order   int
}

/**
 * visualLine 表示按纵坐标重叠度聚类后的单个视觉文本行。
 */
type visualLine struct {
	blocks     []layoutBlock
	sumTop     float64
	sumBottom  float64
	sumCenterY float64
	minTop     float64
	firstOrder int
}

/**
 * avgTop 返回该视觉行内全部文本块的平均上边界坐标。
 * @returns 行平均上边界坐标。
 */
func (l *visualLine) avgTop() float64 {
	if len(l.blocks) == 0 {
		return 0
	}
	return l.sumTop / float64(len(l.blocks))
}

/**
 * avgBottom 返回该视觉行内全部文本块的平均下边界坐标。
 * @returns 行平均下边界坐标。
 */
func (l *visualLine) avgBottom() float64 {
	if len(l.blocks) == 0 {
		return 0
	}
	return l.sumBottom / float64(len(l.blocks))
}

/**
 * avgHeight 返回该视觉行的平均字高（平均下边界减平均上边界）。
 * @returns 行平均字高，非负值。
 */
func (l *visualLine) avgHeight() float64 {
	h := l.avgBottom() - l.avgTop()
	if h < 0 {
		return 0
	}
	return h
}

/**
 * avgCenterY 返回该视觉行内全部文本块的平均垂直中心坐标。
 * @returns 行平均垂直中心坐标。
 */
func (l *visualLine) avgCenterY() float64 {
	if len(l.blocks) == 0 {
		return 0
	}
	return l.sumCenterY / float64(len(l.blocks))
}

/**
 * add 将一个文本块加入该视觉行并增量更新纵坐标统计量。
 * @param b 待加入的排版文本块。
 */
func (l *visualLine) add(b layoutBlock) {
	if len(l.blocks) == 0 {
		l.minTop = b.top
		l.firstOrder = b.order
	} else {
		if b.top < l.minTop {
			l.minTop = b.top
		}
		if b.order < l.firstOrder {
			l.firstOrder = b.order
		}
	}
	l.blocks = append(l.blocks, b)
	l.sumTop += b.top
	l.sumBottom += b.bottom
	l.sumCenterY += b.centerY
}

/**
 * FormatBlocksLayout 将离线 OCR 输出的文本块切片整理为保留多栏、表格与段落结构的纯文本。
 *
 * 排版规则如下：
 * 1. 优先在全部文本块均具备有效 PixelBounds 时使用像素坐标系（保持横纵等比例），否则统一使用归一化 Bounds；
 * 2. 依据文本块纵坐标重叠比例将位于同一水平带的块聚类为视觉行，并按行中心自上而下排序；
 * 3. 同一视觉行内按横坐标升序排列：相邻块水平间隙超过平均字高 1.8 倍时插入制表符（\t）保留列对齐，
 *    否则结合前块尾字符与后块首字符是否为 CJK 字符智能决定是否补充空格；
 * 4. 相邻两行垂直间距超过平均行高 1.5 倍时插入空行分段。
 *
 * 函数为纯函数，不会修改传入的 blocks 切片。
 * @param blocks macvision 识别出的原始文本块列表。
 * @returns 整理后的结构化全文字符串；无有效文本块时返回空字符串。
 */
func FormatBlocksLayout(blocks []macvision.TextBlock) string {
	if len(blocks) == 0 {
		return ""
	}

	usePixel := shouldUsePixelBounds(blocks)
	items := make([]layoutBlock, 0, len(blocks))
	for idx, raw := range blocks {
		text := strings.TrimSpace(raw.Text)
		if text == "" {
			continue
		}

		var x, y, w, h float64
		if usePixel {
			x = raw.PixelBounds.X
			y = raw.PixelBounds.Y
			w = raw.PixelBounds.Width
			h = raw.PixelBounds.Height
		} else {
			x = raw.Bounds.X
			y = raw.Bounds.Y
			w = raw.Bounds.Width
			h = raw.Bounds.Height
		}
		if w < 0 {
			w = 0
		}
		if h < 0 {
			h = 0
		}

		items = append(items, layoutBlock{
			text:    text,
			left:    x,
			right:   x + w,
			top:     y,
			bottom:  y + h,
			width:   w,
			height:  h,
			centerY: y + h/2,
			order:   idx,
		})
	}

	if len(items) == 0 {
		return ""
	}

	sort.SliceStable(items, func(i, j int) bool {
		if math.Abs(items[i].centerY-items[j].centerY) > 1e-6 {
			return items[i].centerY < items[j].centerY
		}
		if math.Abs(items[i].top-items[j].top) > 1e-6 {
			return items[i].top < items[j].top
		}
		if math.Abs(items[i].left-items[j].left) > 1e-6 {
			return items[i].left < items[j].left
		}
		return items[i].order < items[j].order
	})

	lines := clusterVisualLines(items)

	sort.SliceStable(lines, func(i, j int) bool {
		ci, cj := lines[i].avgCenterY(), lines[j].avgCenterY()
		if math.Abs(ci-cj) > 1e-6 {
			return ci < cj
		}
		if math.Abs(lines[i].minTop-lines[j].minTop) > 1e-6 {
			return lines[i].minTop < lines[j].minTop
		}
		return lines[i].firstOrder < lines[j].firstOrder
	})

	globalAvgLineHeight := computeGlobalAvgLineHeight(lines)

	var out strings.Builder
	for i := range lines {
		line := &lines[i]
		sort.SliceStable(line.blocks, func(a, b int) bool {
			if math.Abs(line.blocks[a].left-line.blocks[b].left) > 1e-6 {
				return line.blocks[a].left < line.blocks[b].left
			}
			if math.Abs(line.blocks[a].right-line.blocks[b].right) > 1e-6 {
				return line.blocks[a].right < line.blocks[b].right
			}
			return line.blocks[a].order < line.blocks[b].order
		})

		if i > 0 {
			prevLine := &lines[i-1]
			out.WriteString(lineBreakSeparator(prevLine, line, globalAvgLineHeight))
		}
		out.WriteString(formatSingleLine(line))
	}

	return out.String()
}

/**
 * shouldUsePixelBounds 判断是否应当统一采用 PixelBounds 进行排版计算。
 * 仅当所有非空文本块均提供正宽高的像素包围盒时返回 true，避免混用像素与归一化两种量纲。
 * @param blocks 原始文本块切片。
 * @returns 可安全统一采用像素坐标时返回 true，否则返回 false。
 */
func shouldUsePixelBounds(blocks []macvision.TextBlock) bool {
	hasNonEmpty := false
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) == "" {
			continue
		}
		hasNonEmpty = true
		if b.PixelBounds.Width <= 0 || b.PixelBounds.Height <= 0 {
			return false
		}
	}
	return hasNonEmpty
}

/**
 * clusterVisualLines 基于纵坐标重叠比例将按垂直中心有序的文本块聚类为多个视觉行。
 * 当某文本块与多个已有行存在重叠时，选择重叠比例最高且中心距离最近的目标行。
 * @param items 已按垂直中心预排序的排版文本块列表。
 * @returns 聚类后的视觉行列表。
 */
func clusterVisualLines(items []layoutBlock) []visualLine {
	lines := make([]visualLine, 0, len(items))
	for _, b := range items {
		bestIdx := -1
		bestRatio := -1.0
		bestCenterDist := math.MaxFloat64

		for i := range lines {
			matched, ratio := matchesVisualLine(b, &lines[i])
			if !matched {
				continue
			}
			centerDist := math.Abs(b.centerY - lines[i].avgCenterY())
			if ratio > bestRatio+1e-6 || (math.Abs(ratio-bestRatio) <= 1e-6 && centerDist < bestCenterDist) {
				bestIdx = i
				bestRatio = ratio
				bestCenterDist = centerDist
			}
		}

		if bestIdx >= 0 {
			lines[bestIdx].add(b)
		} else {
			var nl visualLine
			nl.add(b)
			lines = append(lines, nl)
		}
	}
	return lines
}

/**
 * matchesVisualLine 判断单个文本块与已有视觉行是否具有足够的纵坐标重叠度。
 * @param b 待匹配的排版文本块。
 * @param line 候选视觉行。
 * @returns 第一个返回值表示是否归入该行，第二个返回值为归一化重叠比例。
 */
func matchesVisualLine(b layoutBlock, line *visualLine) (bool, float64) {
	lineTop := line.avgTop()
	lineBottom := line.avgBottom()
	lineHeight := line.avgHeight()
	minHeight := math.Min(b.height, lineHeight)

	if minHeight <= 0 {
		if math.Abs(b.top-lineTop) <= 1e-6 && math.Abs(b.bottom-lineBottom) <= 1e-6 {
			return true, 1.0
		}
		return false, 0
	}

	overlapTop := math.Max(b.top, lineTop)
	overlapBottom := math.Min(b.bottom, lineBottom)
	overlap := overlapBottom - overlapTop
	if overlap <= 0 {
		return false, 0
	}

	ratio := overlap / minHeight
	return ratio >= lineOverlapRatioThreshold, ratio
}

/**
 * computeGlobalAvgLineHeight 计算全部有效视觉行的全局平均行高，用作局部行高缺失时的回退值。
 * @param lines 视觉行切片。
 * @returns 全局平均行高。
 */
func computeGlobalAvgLineHeight(lines []visualLine) float64 {
	var sum float64
	var count int
	for i := range lines {
		if h := lines[i].avgHeight(); h > 0 {
			sum += h
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

/**
 * lineBreakSeparator 根据相邻两行的垂直间距与平均行高返回普通换行符（\n）或分段空行（\n\n）。
 * @param prevLine 上一行。
 * @param currLine 当前行。
 * @param fallbackHeight 全局平均行高回退值。
 * @returns 应插入的行间分隔符。
 */
func lineBreakSeparator(prevLine, currLine *visualLine, fallbackHeight float64) string {
	vGap := currLine.avgTop() - prevLine.avgBottom()
	avgHeight := averagePositiveHeight(prevLine.avgHeight(), currLine.avgHeight(), fallbackHeight)
	if avgHeight > 0 && vGap > avgHeight*paragraphGapHeightFactor {
		return "\n\n"
	}
	return "\n"
}

/**
 * formatSingleLine 将已完成左到右排序的单行文本块拼接为一行文本。
 * 相邻块水平间隙超过平均字高 1.8 倍时插入 \t，否则按中英文字符边界智能决定是否补充空格。
 * @param line 单个已排序的视觉行。
 * @returns 拼接后的单行字符串。
 */
func formatSingleLine(line *visualLine) string {
	if len(line.blocks) == 0 {
		return ""
	}
	lineHeight := line.avgHeight()
	var sb strings.Builder
	for i, b := range line.blocks {
		if i > 0 {
			prev := line.blocks[i-1]
			sb.WriteString(inlineSeparator(prev, b, lineHeight))
		}
		sb.WriteString(b.text)
	}
	return sb.String()
}

/**
 * inlineSeparator 计算同行相邻两文本块之间应当插入的分隔符（\t、单个空格或空串）。
 * @param prev 左侧前序文本块。
 * @param curr 右侧当前文本块。
 * @param lineAvgHeight 当前行平均字高，用于块高为 0 时的回退参考。
 * @returns 分隔符字符串。
 */
func inlineSeparator(prev, curr layoutBlock, lineAvgHeight float64) string {
	hGap := curr.left - prev.right
	avgHeight := averagePositiveHeight(prev.height, curr.height, lineAvgHeight)
	if avgHeight > 0 && hGap > avgHeight*columnGapHeightFactor {
		return "\t"
	}
	if shouldInsertSpaceBetween(prev.text, curr.text) {
		return " "
	}
	return ""
}

/**
 * averagePositiveHeight 计算两个高度值的正数均值；若两者均不大于 0 则回退至 fallback。
 * @param a 第一个高度值。
 * @param b 第二个高度值。
 * @param fallback 回退高度值。
 * @returns 有效的平均高度。
 */
func averagePositiveHeight(a, b, fallback float64) float64 {
	switch {
	case a > 0 && b > 0:
		return (a + b) / 2
	case a > 0:
		return a
	case b > 0:
		return b
	default:
		return fallback
	}
}

/**
 * shouldInsertSpaceBetween 根据前块尾字符与后块首字符的语言类别及标点特征，
 * 智能判定两个相邻文本块拼接时是否需要插入单个 ASCII 空格。
 * 中文及全角标点之间不插多余空格，英文词间保留空格。
 * @param prevText 前一个非空文本块内容。
 * @param currText 后一个非空文本块内容。
 * @returns 需要插入空格时返回 true，否则返回 false。
 */
func shouldInsertSpaceBetween(prevText, currText string) bool {
	prevLast, prevSize := utf8.DecodeLastRuneInString(prevText)
	currFirst, currSize := utf8.DecodeRuneInString(currText)
	if prevSize == 0 || currSize == 0 {
		return false
	}
	if unicode.IsSpace(prevLast) || unicode.IsSpace(currFirst) {
		return false
	}
	if isCJKOrFullWidthPunct(prevLast) || isCJKOrFullWidthPunct(currFirst) {
		return false
	}
	if isOpeningASCIIPunct(prevLast) || isClosingASCIIPunct(currFirst) {
		return false
	}
	return true
}

/**
 * isCJKOrFullWidthPunct 判断单个码点是否属于中日韩文字（汉字、假名、谚文）或常见全角标点。
 * @param r 待判断的 Unicode 码点。
 * @returns 属于 CJK 文字或全角标点时返回 true。
 */
func isCJKOrFullWidthPunct(r rune) bool {
	if unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) {
		return true
	}
	if (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF01 && r <= 0xFF60) {
		return true
	}
	switch r {
	case '“', '”', '‘', '’', '…', '·':
		return true
	default:
		return false
	}
}

/**
 * isOpeningASCIIPunct 判断字符是否为不应对后文补空格的 ASCII 左括号或路径斜杠。
 * @param r 待判断的 Unicode 码点。
 * @returns 属于前置粘连标点时返回 true。
 */
func isOpeningASCIIPunct(r rune) bool {
	switch r {
	case '(', '[', '{', '/':
		return true
	default:
		return false
	}
}

/**
 * isClosingASCIIPunct 判断字符是否为不应对前文补空格的 ASCII 结尾或附着标点。
 * @param r 待判断的 Unicode 码点。
 * @returns 属于后置附着标点时返回 true。
 */
func isClosingASCIIPunct(r rune) bool {
	switch r {
	case ',', '.', ';', ':', '!', '?', ')', ']', '}', '%':
		return true
	default:
		return false
	}
}
