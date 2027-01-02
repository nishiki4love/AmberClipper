package capture

import (
	"fmt"
	"image"
	"math"
	"sort"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** DefaultScrollMaxHeightPx 为滚动长截图单次拼接允许的最大物理像素高度熔断上限。 */
	DefaultScrollMaxHeightPx = 32000
	/** ScrollPreviewMaxWidthPx 为滚动长截图右侧实时预览缩略图的最大像素宽度。 */
	ScrollPreviewMaxWidthPx = 160
	/** ScrollPreviewMaxHeightPx 为滚动长截图侧边实时预览缩略图的最大像素高度。 */
	ScrollPreviewMaxHeightPx = 1200
	/** ScrollBottomStaticFrames 为连续无画面变化自动判定触底完成的帧数阈值。 */
	ScrollBottomStaticFrames = 3
	/** ScrollStaticMADThreshold 为判定相邻两帧有效内容带静止无变化的平均灰度绝对误差阈值。 */
	ScrollStaticMADThreshold = 1.0
	/** ScrollMatchMinNCC 为全分辨率重叠精匹配要求达到的最小归一化互相关系数。 */
	ScrollMatchMinNCC = 0.92
	/** ScrollMatchMaxMAD 为全分辨率重叠精匹配允许的最大平均灰度绝对误差。 */
	ScrollMatchMaxMAD = 12.0
	/** stickyStaticMADThreshold 为自动检测固定顶栏、底栏与滚动条列时的静止行/列差分阈值。 */
	stickyStaticMADThreshold = 1.5
)

/**
 * StitchStatus 表示单帧送入滚动拼接器后的处理状态结论。
 */
type StitchStatus string

const (
	/** StitchStatusInitialized 表示已接收并初始化首帧基准画面。 */
	StitchStatusInitialized StitchStatus = "initialized"
	/** StitchStatusAppended 表示找到高置信度重叠区并成功向长图追加新行。 */
	StitchStatusAppended StitchStatus = "appended"
	/** StitchStatusStatic 表示有效内容带与上一帧几乎完全一致（静止或已触底）。 */
	StitchStatusStatic StitchStatus = "static"
	/** StitchStatusGap 表示未能找到满足阈值的重叠区（发生跳帧、动画或人工干扰），保留已拼接内容等待回滚衔接。 */
	StitchStatusGap StitchStatus = "gap"
	/** StitchStatusRecovered 表示从中断状态重新对齐锚点并恢复拼接。 */
	StitchStatusRecovered StitchStatus = "recovered"
	/** StitchStatusMaxHeightReached 表示已触及最大物理像素高度熔断上限。 */
	StitchStatusMaxHeightReached StitchStatus = "max_height_reached"
)

/**
 * StitchStepResult 封装单帧拼接的结果状态、匹配偏移与置信度统计。
 */
type StitchStepResult struct {
	/** Status 为本帧拼接状态。 */
	Status StitchStatus
	/** AddedRows 为本帧实际追加到长图的新增物理像素行数。 */
	AddedRows int
	/** TotalHeight 为拼接后当前长图总物理像素高度（含固定头尾）。 */
	TotalHeight int
	/** Width 为长图物理像素宽度。 */
	Width int
	/** NCC 为精匹配得到的归一化互相关系数（仅匹配阶段有效）。 */
	NCC float64
	/** MAD 为精匹配或静止检测计算的平均灰度绝对误差。 */
	MAD float64
}

/**
 * ScrollStitcher 实现面向滚动长截图的纯 Go 实时垂直拼接器：
 * 1. 首两次有效滚动对比时自动通过 row-wise SAD 识别并排除固定顶栏、底栏与右侧滚动条列；
 * 2. 采用 2x 下采样粗搜 + 原分辨率多列 NCC（>= 0.92）与 MAD（<= 12.0）两阶段垂直重叠检测；
 * 3. 采用分片行缓冲存储新增像素行，支持 32,000 px 高度熔断与中断回滚锚点续接。
 */
type ScrollStitcher struct {
	maxHeight int
	width     int
	frameH    int

	stickyDetected bool
	stickyTop      int
	stickyBottom   int
	stickyRight    int
	matchXStart    int
	matchXEnd      int

	/** topHeader 保存首帧 [0, stickyTop) 的固定顶栏像素。 */
	topHeader []byte
	/** strips 按顺序保存全部动态内容带分片（每片宽固定为 width，长度 = rows * width * 4）。 */
	strips [][]byte
	/** dynamicRows 为所有动态内容带分片的累计行数。 */
	dynamicRows int
	/** bottomFooter 保存最新有效帧 [frameH-stickyBottom, frameH) 的固定底栏像素。 */
	bottomFooter []byte

	/** anchorFrame 与 anchorGray 保存最近一次成功衔接帧的像素与灰度缓冲，用于中断回滚重匹配。 */
	anchorFrame *image.NRGBA
	anchorGray  []uint8
	gapActive   bool
	frameCount  int
}

/**
 * NewScrollStitcher 创建一个新的滚动长截图实时拼接器。
 * @param maxHeight 允许的最大物理像素高度上限；<= 0 时使用 DefaultScrollMaxHeightPx（32,000 px）。
 * @returns 初始化完成的 ScrollStitcher 指针。
 */
func NewScrollStitcher(maxHeight int) *ScrollStitcher {
	if maxHeight <= 0 {
		maxHeight = DefaultScrollMaxHeightPx
	}
	return &ScrollStitcher{
		maxHeight: maxHeight,
	}
}

/**
 * AppendFrame 将一帧新抓取的局部选区图像送入垂直拼接管线。
 * @param rawFrame 新抓取的局部选区图像（标准 *image.NRGBA）。
 * @returns 本帧拼接结果状态、新增行数、累计高度与匹配统计，或参数错误。
 */
func (s *ScrollStitcher) AppendFrame(rawFrame *image.NRGBA) (StitchStepResult, error) {
	if rawFrame == nil || rawFrame.Bounds().Empty() {
		return StitchStepResult{}, fmt.Errorf("%w: scroll frame is empty", domain.ErrInvalidArgument)
	}
	frame := ImageToNRGBA(rawFrame)
	w := frame.Bounds().Dx()
	h := frame.Bounds().Dy()
	gray := nrgbaToGray(frame)

	// 首帧初始化：先将完整首帧作为动态主体存入，待首次发生滚动位移时再拆出固定顶底栏。
	if s.frameCount == 0 {
		s.width = w
		s.frameH = h
		s.matchXStart, s.matchXEnd = computeMatchXRange(w, 0)
		s.strips = [][]byte{copyNRGBARows(frame, 0, h)}
		s.dynamicRows = h
		s.anchorFrame = frame
		s.anchorGray = gray
		s.frameCount = 1
		if s.TotalHeight() >= s.maxHeight {
			return StitchStepResult{
				Status:      StitchStatusMaxHeightReached,
				TotalHeight: s.TotalHeight(),
				Width:       s.width,
			}, nil
		}
		return StitchStepResult{
			Status:      StitchStatusInitialized,
			AddedRows:   h,
			TotalHeight: s.TotalHeight(),
			Width:       s.width,
		}, nil
	}

	if w != s.width || h != s.frameH {
		return StitchStepResult{}, fmt.Errorf("%w: frame size %dx%d mismatches initial %dx%d", domain.ErrInvalidArgument, w, h, s.width, s.frameH)
	}

	if s.TotalHeight() >= s.maxHeight {
		return StitchStepResult{
			Status:      StitchStatusMaxHeightReached,
			TotalHeight: s.TotalHeight(),
			Width:       s.width,
		}, nil
	}

	// 尚未检测粘性头尾时，先用全画幅差分判定是否产生有效位移；一旦产生有效位移，立即检测并拆出粘性头尾。
	if !s.stickyDetected {
		wholeMAD := computeRegionMAD(s.anchorGray, gray, w, 0, h, s.matchXStart, s.matchXEnd)
		if wholeMAD < ScrollStaticMADThreshold {
			return StitchStepResult{
				Status:      StitchStatusStatic,
				TotalHeight: s.TotalHeight(),
				Width:       s.width,
				MAD:         wholeMAD,
			}, nil
		}
		s.detectAndSplitStickyBands(s.anchorFrame, frame, s.anchorGray, gray)
	}

	bandTop := s.stickyTop
	bandBottom := s.frameH - s.stickyBottom
	bandMAD := computeRegionMAD(s.anchorGray, gray, w, bandTop, bandBottom, s.matchXStart, s.matchXEnd)
	if bandMAD < ScrollStaticMADThreshold {
		if s.gapActive {
			s.gapActive = false
			return StitchStepResult{
				Status:      StitchStatusRecovered,
				TotalHeight: s.TotalHeight(),
				Width:       s.width,
				MAD:         bandMAD,
			}, nil
		}
		return StitchStepResult{
			Status:      StitchStatusStatic,
			TotalHeight: s.TotalHeight(),
			Width:       s.width,
			MAD:         bandMAD,
		}, nil
	}

	dy, ncc, mad, matched := findVerticalOverlap(
		s.anchorGray,
		gray,
		w,
		h,
		bandTop,
		bandBottom,
		s.matchXStart,
		s.matchXEnd,
	)
	if !matched || dy <= 0 {
		s.gapActive = true
		return StitchStepResult{
			Status:      StitchStatusGap,
			TotalHeight: s.TotalHeight(),
			Width:       s.width,
			NCC:         ncc,
			MAD:         mad,
		}, nil
	}

	// 计算本次需要从当前帧有效内容带底部截取的新增行范围 [bandBottom - dy, bandBottom)。
	wasGap := s.gapActive
	s.gapActive = false

	remainingBudget := s.maxHeight - s.TotalHeight()
	if remainingBudget <= 0 {
		return StitchStepResult{
			Status:      StitchStatusMaxHeightReached,
			TotalHeight: s.TotalHeight(),
			Width:       s.width,
			NCC:         ncc,
			MAD:         mad,
		}, nil
	}

	appendRows := dy
	reachedLimit := false
	if appendRows >= remainingBudget {
		appendRows = remainingBudget
		reachedLimit = true
	}

	srcStartY := bandBottom - dy
	srcEndY := srcStartY + appendRows
	if srcStartY < bandTop {
		srcStartY = bandTop
	}
	if srcEndY > bandBottom {
		srcEndY = bandBottom
	}
	actualAdded := srcEndY - srcStartY
	if actualAdded > 0 {
		s.strips = append(s.strips, copyNRGBARows(frame, srcStartY, srcEndY))
		s.dynamicRows += actualAdded
	}
	if s.stickyBottom > 0 {
		s.bottomFooter = copyNRGBARows(frame, bandBottom, s.frameH)
	}
	s.anchorFrame = frame
	s.anchorGray = gray
	s.frameCount++

	status := StitchStatusAppended
	if reachedLimit || s.TotalHeight() >= s.maxHeight {
		status = StitchStatusMaxHeightReached
	} else if wasGap {
		status = StitchStatusRecovered
	}
	return StitchStepResult{
		Status:      status,
		AddedRows:   actualAdded,
		TotalHeight: s.TotalHeight(),
		Width:       s.width,
		NCC:         ncc,
		MAD:         mad,
	}, nil
}

/**
 * TotalHeight 返回当前已拼接长图的完整物理像素高度（含固定顶栏、动态内容带与固定底栏）。
 * @returns 物理像素总高度。
 */
func (s *ScrollStitcher) TotalHeight() int {
	return s.stickyTop + s.dynamicRows + s.stickyBottom
}

/**
 * Width 返回当前拼接长图的物理像素宽度。
 * @returns 物理像素宽度。
 */
func (s *ScrollStitcher) Width() int {
	return s.width
}

/**
 * FrameCount 返回已成功并入长图的有效帧总数。
 * @returns 有效帧数。
 */
func (s *ScrollStitcher) FrameCount() int {
	return s.frameCount
}

/**
 * StickyBands 返回自动识别出的固定顶栏高度、固定底栏高度与右侧静止滚动条列宽（物理像素）。
 * @returns (stickyTop, stickyBottom, stickyRight)。
 */
func (s *ScrollStitcher) StickyBands() (top, bottom, right int) {
	return s.stickyTop, s.stickyBottom, s.stickyRight
}

/**
 * BuildFinalImage 将固定顶栏、所有已拼接动态分片与固定底栏合成为完整的 *image.NRGBA 长图。
 * @returns 合成后的完整长图；尚无帧时返回 nil。
 */
func (s *ScrollStitcher) BuildFinalImage() *image.NRGBA {
	totalH := s.TotalHeight()
	if s.width <= 0 || totalH <= 0 {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, s.width, totalH))
	dstOff := 0
	if len(s.topHeader) > 0 {
		copy(out.Pix[dstOff:dstOff+len(s.topHeader)], s.topHeader)
		dstOff += len(s.topHeader)
	}
	for _, strip := range s.strips {
		if len(strip) == 0 {
			continue
		}
		copy(out.Pix[dstOff:dstOff+len(strip)], strip)
		dstOff += len(strip)
	}
	if len(s.bottomFooter) > 0 {
		copy(out.Pix[dstOff:dstOff+len(s.bottomFooter)], s.bottomFooter)
	}
	return out
}

/**
 * BuildPreviewImage 生成宽不超过 maxWidth（默认 160 px）的低内存实时缩略预览图，
 * 供滚动长截图右侧悬浮预览侧边条展示。
 * @param maxWidth 预览图最大像素宽度（<= 0 时使用 ScrollPreviewMaxWidthPx）。
 * @returns 缩放后的缩略预览 *image.NRGBA；尚无帧时返回 nil。
 */
func (s *ScrollStitcher) BuildPreviewImage(maxWidth int) *image.NRGBA {
	totalH := s.TotalHeight()
	if s.width <= 0 || totalH <= 0 {
		return nil
	}
	if maxWidth <= 0 {
		maxWidth = ScrollPreviewMaxWidthPx
	}

	dstW := min(maxWidth, s.width)
	scale := float64(dstW) / float64(s.width)
	dstH := max(1, int(math.Round(float64(totalH)*scale)))
	if dstH > ScrollPreviewMaxHeightPx {
		dstH = ScrollPreviewMaxHeightPx
	}

	// 直接按最近邻隔行隔列采样分片像素，避免滚动期间每帧完整分配超大中间画布。
	preview := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	rowBytes := s.width * 4
	for py := range dstH {
		srcY := min(totalH-1, int(math.Floor(float64(py)*float64(totalH)/float64(dstH))))
		srcRow := s.rowBytesAt(srcY, rowBytes)
		if srcRow == nil {
			continue
		}
		dstRowOff := preview.PixOffset(0, py)
		for px := range dstW {
			srcX := min(s.width-1, int(math.Floor(float64(px)*float64(s.width)/float64(dstW))))
			sOff := srcX * 4
			dOff := dstRowOff + px*4
			copy(preview.Pix[dOff:dOff+4], srcRow[sOff:sOff+4])
		}
	}
	return preview
}

/**
 * Release 主动清空内部大像素缓冲引用，协助 GC 迅速回收滚动长图内存。
 */
func (s *ScrollStitcher) Release() {
	s.topHeader = nil
	s.strips = nil
	s.bottomFooter = nil
	s.anchorFrame = nil
	s.anchorGray = nil
	s.dynamicRows = 0
	s.stickyTop = 0
	s.stickyBottom = 0
	s.frameCount = 0
}

/**
 * detectAndSplitStickyBands 比较首帧与首次滚动后的第二帧，使用 row-wise SAD 识别顶部与底部固定栏，
 * 并检测右侧固定滚动条列；随后将首帧已入栈的整帧分片重切为 topHeader + 首帧动态带 + bottomFooter。
 */
func (s *ScrollStitcher) detectAndSplitStickyBands(prevFrame, currFrame *image.NRGBA, prevGray, currGray []uint8) {
	s.stickyDetected = true
	w, h := s.width, s.frameH
	maxBand := h / 3
	if maxBand < 1 {
		return
	}

	xStart, xEnd := computeMatchXRange(w, 0)

	top := 0
	for y := 0; y < maxBand; y++ {
		if rowGrayMAD(prevGray, currGray, w, y, xStart, xEnd) < stickyStaticMADThreshold {
			top++
		} else {
			break
		}
	}

	bottom := 0
	for y := h - 1; y >= h-maxBand && y >= top+16; y-- {
		if rowGrayMAD(prevGray, currGray, w, y, xStart, xEnd) < stickyStaticMADThreshold {
			bottom++
		} else {
			break
		}
	}

	// 确保动态带至少保留 16 行或总高度的 1/3。
	if h-top-bottom < max(16, h/3) {
		top = 0
		bottom = 0
	}

	// 检测右侧静止滚动条列（最多探测右侧 min(24, w/8) 列）。
	rightScan := min(24, w/8)
	stickyRight := 0
	bandTop := top
	bandBottom := h - bottom
	for offset := 0; offset < rightScan; offset++ {
		colX := w - 1 - offset
		if colGrayMAD(prevGray, currGray, w, colX, bandTop, bandBottom) < stickyStaticMADThreshold {
			stickyRight++
		} else {
			break
		}
	}

	s.stickyTop = top
	s.stickyBottom = bottom
	s.stickyRight = stickyRight
	s.matchXStart, s.matchXEnd = computeMatchXRange(w, stickyRight)

	// 重切首帧存储：将固定顶栏留存一次，动态带留作首段分片，底栏留待末帧输出。
	if top > 0 {
		s.topHeader = copyNRGBARows(prevFrame, 0, top)
	}
	s.strips = [][]byte{copyNRGBARows(prevFrame, top, h-bottom)}
	s.dynamicRows = h - top - bottom
	if bottom > 0 {
		s.bottomFooter = copyNRGBARows(currFrame, h-bottom, h)
	}
}

func (s *ScrollStitcher) rowBytesAt(y, rowBytes int) []byte {
	if y < s.stickyTop {
		off := y * rowBytes
		if off+rowBytes <= len(s.topHeader) {
			return s.topHeader[off : off+rowBytes]
		}
		return nil
	}
	y -= s.stickyTop
	if y < s.dynamicRows {
		for _, strip := range s.strips {
			rows := len(strip) / rowBytes
			if y < rows {
				off := y * rowBytes
				return strip[off : off+rowBytes]
			}
			y -= rows
		}
		return nil
	}
	y -= s.dynamicRows
	if y < s.stickyBottom {
		off := y * rowBytes
		if off+rowBytes <= len(s.bottomFooter) {
			return s.bottomFooter[off : off+rowBytes]
		}
	}
	return nil
}

/**
 * findVerticalOverlap 在两帧有效动态带内执行两阶段重叠检测：
 * 阶段 1：2x 下采样粗搜，筛出间距不小于 6px 的 Top-3 候选垂直偏移；
 * 阶段 2：在每个候选 ±4px 邻域内做全分辨率多列 NCC + MAD 精匹配，校验 NCC >= 0.92 且 MAD <= 12.0。
 * @returns (垂直滚动位移 dy, 最佳 NCC, 最佳 MAD, 是否满足高置信度匹配)。
 */
func findVerticalOverlap(
	prevGray, currGray []uint8,
	width, height int,
	bandTop, bandBottom int,
	xStart, xEnd int,
) (dy int, bestNCC float64, bestMAD float64, ok bool) {
	bandH := bandBottom - bandTop
	if bandH < 12 || xEnd <= xStart {
		return 0, 0, 255, false
	}

	tplH := clampInt(bandH/5, 16, 96)
	if tplH > bandH/2 {
		tplH = max(6, bandH/2)
	}
	prevY0 := bandBottom - tplH
	maxDy := prevY0 - bandTop
	if maxDy <= 0 {
		return 0, 0, 255, false
	}

	// 阶段 1：2x 下采样粗搜全部候选 currY0 ∈ [bandTop, prevY0-1]。
	type coarseCand struct {
		currY0 int
		mad    float64
	}
	cands := make([]coarseCand, 0, maxDy/2+1)
	stepY := 2
	if maxDy < 24 {
		stepY = 1
	}
	stepX := max(2, (xEnd-xStart)/48)

	for currY0 := bandTop; currY0 < prevY0; currY0 += stepY {
		var sumDiff uint64
		var cnt uint64
		for ty := 0; ty < tplH; ty += 2 {
			pRow := (prevY0 + ty) * width
			cRow := (currY0 + ty) * width
			for x := xStart; x < xEnd; x += stepX {
				d := int(prevGray[pRow+x]) - int(currGray[cRow+x])
				if d < 0 {
					d = -d
				}
				sumDiff += uint64(d)
				cnt++
			}
		}
		if cnt == 0 {
			continue
		}
		cands = append(cands, coarseCand{
			currY0: currY0,
			mad:    float64(sumDiff) / float64(cnt),
		})
	}
	if len(cands) == 0 {
		return 0, 0, 255, false
	}

	sort.Slice(cands, func(i, j int) bool {
		return cands[i].mad < cands[j].mad
	})

	// 挑选彼此间隔 >= 6px 的 Top-3 候选点用于原分辨率精细验证。
	topK := make([]int, 0, 3)
	for _, c := range cands {
		tooClose := false
		for _, kept := range topK {
			if absIntDiff(c.currY0-kept) < 6 {
				tooClose = true
				break
			}
		}
		if !tooClose {
			topK = append(topK, c.currY0)
			if len(topK) >= 3 {
				break
			}
		}
	}

	// 构造原分辨率多列采样索引（最多 64 列均匀覆盖有效宽度）。
	sampleCols := buildSampleColumns(xStart, xEnd, 64)
	bestNCC = -1.0
	bestMAD = 255.0
	bestCurrY0 := -1
	visited := make(map[int]struct{}, len(topK)*9)

	for _, center := range topK {
		lo := max(bandTop, center-4)
		hi := min(prevY0-1, center+4)
		for currY0 := lo; currY0 <= hi; currY0++ {
			if _, seen := visited[currY0]; seen {
				continue
			}
			visited[currY0] = struct{}{}

			ncc, mad, valid := evalTemplateNCCAndMAD(prevGray, currGray, width, prevY0, currY0, tplH, sampleCols)
			if !valid {
				continue
			}
			if ncc > bestNCC+1e-6 || (math.Abs(ncc-bestNCC) <= 1e-6 && mad < bestMAD) {
				bestNCC = ncc
				bestMAD = mad
				bestCurrY0 = currY0
			}
		}
	}

	if bestCurrY0 < 0 || bestNCC < ScrollMatchMinNCC || bestMAD > ScrollMatchMaxMAD {
		return 0, bestNCC, bestMAD, false
	}
	return prevY0 - bestCurrY0, bestNCC, bestMAD, true
}

/**
 * evalTemplateNCCAndMAD 在原分辨率多采样列上精确计算模板条与目标窗口的归一化互相关（NCC）与平均绝对误差（MAD）。
 */
func evalTemplateNCCAndMAD(
	prevGray, currGray []uint8,
	width, prevY0, currY0, tplH int,
	cols []int,
) (ncc float64, mad float64, valid bool) {
	n := float64(tplH * len(cols))
	if n <= 0 {
		return -1, 255, false
	}

	var sumA, sumB, sumAA, sumBB, sumAB, sumAbs float64
	for ty := range tplH {
		pRow := (prevY0 + ty) * width
		cRow := (currY0 + ty) * width
		for _, x := range cols {
			a := float64(prevGray[pRow+x])
			b := float64(currGray[cRow+x])
			sumA += a
			sumB += b
			sumAA += a * a
			sumBB += b * b
			sumAB += a * b
			sumAbs += math.Abs(a - b)
		}
	}

	mad = sumAbs / n
	meanA := sumA / n
	meanB := sumB / n
	varA := sumAA/n - meanA*meanA
	varB := sumBB/n - meanB*meanB
	if varA < 1.0 || varB < 1.0 {
		// 纯色无纹理区域无法提供可靠互相关特征，拒绝误匹配以避免白屏拼接错位。
		return 0, mad, false
	}
	cov := sumAB/n - meanA*meanB
	denom := math.Sqrt(varA * varB)
	if denom <= 1e-9 {
		return 0, mad, false
	}
	ncc = cov / denom
	return ncc, mad, true
}

func buildSampleColumns(xStart, xEnd, maxCols int) []int {
	span := xEnd - xStart
	if span <= 0 {
		return nil
	}
	if span <= maxCols {
		cols := make([]int, span)
		for i := range span {
			cols[i] = xStart + i
		}
		return cols
	}
	cols := make([]int, maxCols)
	for i := range maxCols {
		cols[i] = xStart + (i*(span-1))/(maxCols-1)
	}
	return cols
}

func computeMatchXRange(width, stickyRight int) (int, int) {
	if width <= 16 {
		return 0, width
	}
	margin := width / 10
	xStart := margin
	xEnd := width - max(margin, stickyRight+2)
	if xEnd-xStart < 16 {
		xStart = 0
		xEnd = max(16, width-stickyRight)
		if xEnd > width {
			xEnd = width
		}
	}
	return xStart, xEnd
}

func nrgbaToGray(img *image.NRGBA) []uint8 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	gray := make([]uint8, w*h)
	for y := range h {
		rowDst := y * w
		for x := range w {
			off := img.PixOffset(b.Min.X+x, b.Min.Y+y)
			r := int(img.Pix[off])
			g := int(img.Pix[off+1])
			bl := int(img.Pix[off+2])
			// 使用整数近似 BT.601 亮度公式：(77R + 150G + 29B) >> 8。
			gray[rowDst+x] = uint8((77*r + 150*g + 29*bl) >> 8)
		}
	}
	return gray
}

func copyNRGBARows(img *image.NRGBA, yStart, yEnd int) []byte {
	b := img.Bounds()
	w := b.Dx()
	rows := yEnd - yStart
	if w <= 0 || rows <= 0 {
		return nil
	}
	rowBytes := w * 4
	out := make([]byte, rows*rowBytes)
	for i := range rows {
		srcOff := img.PixOffset(b.Min.X, b.Min.Y+yStart+i)
		dstOff := i * rowBytes
		copy(out[dstOff:dstOff+rowBytes], img.Pix[srcOff:srcOff+rowBytes])
	}
	return out
}

func rowGrayMAD(a, b []uint8, width, y, xStart, xEnd int) float64 {
	if xEnd <= xStart {
		return 0
	}
	row := y * width
	var sum uint64
	for x := xStart; x < xEnd; x++ {
		d := int(a[row+x]) - int(b[row+x])
		if d < 0 {
			d = -d
		}
		sum += uint64(d)
	}
	return float64(sum) / float64(xEnd-xStart)
}

func colGrayMAD(a, b []uint8, width, x, yStart, yEnd int) float64 {
	if yEnd <= yStart {
		return 0
	}
	var sum uint64
	for y := yStart; y < yEnd; y++ {
		off := y*width + x
		d := int(a[off]) - int(b[off])
		if d < 0 {
			d = -d
		}
		sum += uint64(d)
	}
	return float64(sum) / float64(yEnd-yStart)
}

func computeRegionMAD(a, b []uint8, width, yStart, yEnd, xStart, xEnd int) float64 {
	if yEnd <= yStart || xEnd <= xStart {
		return 0
	}
	stepX := max(1, (xEnd-xStart)/64)
	stepY := max(1, (yEnd-yStart)/64)
	var sum uint64
	var cnt uint64
	for y := yStart; y < yEnd; y += stepY {
		row := y * width
		for x := xStart; x < xEnd; x += stepX {
			d := int(a[row+x]) - int(b[row+x])
			if d < 0 {
				d = -d
			}
			sum += uint64(d)
			cnt++
		}
	}
	if cnt == 0 {
		return 0
	}
	return float64(sum) / float64(cnt)
}

func absIntDiff(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
