/**
 * @file internal/pin/ocr_overlay.go
 * @description 图片贴图按需隐形 OCR 划词层的坐标换算、框选命中检测、文本拼接与原生交互组件。
 * 严格遵循 DESIGN.md 无边框低饱和视觉规范：选区与高亮块仅使用主题柔和底色（FocusedCardBg / SelectionRingBg），
 * 不绘制任何 1px 硬边框。
 */
package pin

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * ComputeContainImageRect 计算保持原始纵横比（Contain）居中的图片在贴图容器内的实际绘制矩形（单位：DIPs）。
 * @param containerW 容器逻辑宽度。
 * @param containerH 容器逻辑高度。
 * @param imgW 原始图片像素宽度。
 * @param imgH 原始图片像素高度。
 * @returns 图片在容器局部坐标系下的渲染区域。
 */
func ComputeContainImageRect(containerW, containerH, imgW, imgH float64) domain.Rect {
	if containerW <= 0 || containerH <= 0 {
		return domain.Rect{}
	}
	if imgW <= 0 || imgH <= 0 {
		return domain.Rect{X: 0, Y: 0, Width: containerW, Height: containerH}
	}
	scale := math.Min(containerW/imgW, containerH/imgH)
	drawW := imgW * scale
	drawH := imgH * scale
	return domain.Rect{
		X:      (containerW - drawW) / 2.0,
		Y:      (containerH - drawH) / 2.0,
		Width:  drawW,
		Height: drawH,
	}
}

/**
 * OCRBlockToDisplayRect 将 OCRTextBlock 的归一化 [0, 1] 坐标（或像素回退坐标）映射为贴图窗口局部 DIPs 矩形。
 * @param block 单个离线 OCR 文本块。
 * @param imgRect 图片在容器中的实际 Contain 渲染矩形。
 * @param imgW 原图物理像素宽度（用于像素回退坐标换算）。
 * @param imgH 原图物理像素高度（用于像素回退坐标换算）。
 * @returns 窗口局部坐标系下的文本块矩形。
 */
func OCRBlockToDisplayRect(block domain.OCRTextBlock, imgRect domain.Rect, imgW, imgH float64) domain.Rect {
	b := block.Bounds
	if b.Width <= 0 || b.Height <= 0 || imgRect.Width <= 0 || imgRect.Height <= 0 {
		return domain.Rect{}
	}

	const eps = 1e-6
	isNormalized := b.X >= 0 && b.Y >= 0 &&
		b.X <= 1.0+eps && b.Y <= 1.0+eps &&
		b.Width <= 1.0+eps && b.Height <= 1.0+eps &&
		b.X+b.Width <= 1.0+eps && b.Y+b.Height <= 1.0+eps

	if isNormalized {
		return domain.Rect{
			X:      imgRect.X + b.X*imgRect.Width,
			Y:      imgRect.Y + b.Y*imgRect.Height,
			Width:  b.Width * imgRect.Width,
			Height: b.Height * imgRect.Height,
		}
	}

	if imgW <= 0 || imgH <= 0 {
		return domain.Rect{}
	}
	return domain.Rect{
		X:      imgRect.X + (b.X/imgW)*imgRect.Width,
		Y:      imgRect.Y + (b.Y/imgH)*imgRect.Height,
		Width:  (b.Width / imgW) * imgRect.Width,
		Height: (b.Height / imgH) * imgRect.Height,
	}
}

/**
 * HitTestOCRBlockAtPoint 查找窗口局部坐标 (x, y) 命中的 OCR 文本块下标；未命中返回 -1。
 * @param blocks 离线 OCR 识别出的文本块切片。
 * @param imgRect 图片实际 Contain 渲染区域。
 * @param imgW 原图像素宽度。
 * @param imgH 原图像素高度。
 * @param x 指针相对窗口左上角的 X 坐标。
 * @param y 指针相对窗口左上角的 Y 坐标。
 * @returns 命中的块下标，未命中返回 -1。
 */
func HitTestOCRBlockAtPoint(blocks []domain.OCRTextBlock, imgRect domain.Rect, imgW, imgH, x, y float64) int {
	const pad = 2.0
	for i, blk := range blocks {
		r := OCRBlockToDisplayRect(blk, imgRect, imgW, imgH)
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		if x >= r.X-pad && x <= r.X+r.Width+pad && y >= r.Y-pad && y <= r.Y+r.Height+pad {
			return i
		}
	}
	return -1
}

/**
 * HitTestOCRBlocksInRect 返回与拖拽拉框 marquee 相交的全部 OCR 文本块下标（升序去重）。
 * @param blocks 离线 OCR 文本块切片。
 * @param imgRect 图片实际 Contain 渲染区域。
 * @param imgW 原图像素宽度。
 * @param imgH 原图像素高度。
 * @param marquee 拖拽形成的局部选择矩形。
 * @returns 相交文本块的有序下标切片。
 */
func HitTestOCRBlocksInRect(blocks []domain.OCRTextBlock, imgRect domain.Rect, imgW, imgH float64, marquee domain.Rect) []int {
	m := normalizePinRect(marquee)
	if m.Width <= 0 || m.Height <= 0 {
		return nil
	}
	out := make([]int, 0, len(blocks))
	for i, blk := range blocks {
		r := OCRBlockToDisplayRect(blk, imgRect, imgW, imgH)
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		if rectsOverlap(r, m) {
			out = append(out, i)
		}
	}
	return out
}

/**
 * ToggleOCRSelectionIndex 在已选中的文本块下标切片中切换 idx 的选中状态并返回新的升序副本。
 * @param selected 当前已选中下标列表。
 * @param idx 目标切换的文本块下标。
 * @returns 更新后的有序下标切片。
 */
func ToggleOCRSelectionIndex(selected []int, idx int) []int {
	if idx < 0 {
		return slices.Clone(selected)
	}
	out := make([]int, 0, len(selected)+1)
	found := false
	for _, v := range selected {
		if v == idx {
			found = true
			continue
		}
		out = append(out, v)
	}
	if !found {
		out = append(out, idx)
	}
	sort.Ints(out)
	return out
}

/**
 * JoinSelectedOCRText 按阅读顺序（自上而下分行、同行从左到右）将选中的 OCR 文本块拼接为可复制纯文本。
 * @param blocks 全部 OCR 文本块。
 * @param selectedIndices 已选中的文本块下标切片。
 * @returns 拼接后的可读文本字符串。
 */
func JoinSelectedOCRText(blocks []domain.OCRTextBlock, selectedIndices []int) string {
	if len(blocks) == 0 || len(selectedIndices) == 0 {
		return ""
	}
	seen := make(map[int]struct{}, len(selectedIndices))
	chosen := make([]domain.OCRTextBlock, 0, len(selectedIndices))
	for _, idx := range selectedIndices {
		if idx < 0 || idx >= len(blocks) {
			continue
		}
		if _, dup := seen[idx]; dup {
			continue
		}
		seen[idx] = struct{}{}
		if strings.TrimSpace(blocks[idx].Text) != "" {
			chosen = append(chosen, blocks[idx])
		}
	}
	if len(chosen) == 0 {
		return ""
	}

	sort.SliceStable(chosen, func(i, j int) bool {
		bi, bj := chosen[i].Bounds, chosen[j].Bounds
		ci := bi.Y + bi.Height/2.0
		cj := bj.Y + bj.Height/2.0
		minH := math.Min(bi.Height, bj.Height)
		if minH > 0 && math.Abs(ci-cj) > minH*0.5 {
			return ci < cj
		}
		if math.Abs(bi.X-bj.X) > 1e-6 {
			return bi.X < bj.X
		}
		return bi.Y < bj.Y
	})

	var sb strings.Builder
	for i, blk := range chosen {
		text := strings.TrimSpace(blk.Text)
		if i > 0 {
			prev := chosen[i-1].Bounds
			curr := blk.Bounds
			prevMid := prev.Y + prev.Height/2.0
			currMid := curr.Y + curr.Height/2.0
			minH := math.Min(prev.Height, curr.Height)
			if minH > 0 && math.Abs(currMid-prevMid) > minH*0.55 {
				sb.WriteByte('\n')
			} else {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(text)
	}
	return sb.String()
}

/**
 * ocrDisplayBlockItem 封装单个带窗口局部坐标的 OCR 文本块展示项，供 ui.For 高效绑定。
 */
type ocrDisplayBlockItem struct {
	Index int
	Text  string
	Rect  domain.Rect
}

/**
 * renderOCROverlay 渲染图片贴图按需叠加的隐形 OCR 划词交互层：
 * 1. 支持单击点选、⌘/⇧ 多选以及指针拖框批量框选文本块；
 * 2. 选中文本块以低饱和主题 FocusedCardBg 柔和着色（零硬边框），底部浮现精简复制与退出微条；
 * 3. 完整支持 ⌘C 复制选中文本与 Esc 优先退出划词模式。
 * @param state 贴图响应式视图状态。
 * @param actions 视图交互回调集合。
 * @param showCopyHint 复制后短暂提示回调。
 */
func renderOCROverlay(state *PinViewState, actions PinViewActions, showCopyHint func(string)) {
	c := ui.Current()
	dragging := false
	var startX, startY float64
	marquee := ui.NewSignal(domain.Rect{})
	hasMarquee := ui.NewSignal(false)

	resolveImgMetrics := func() (domain.Rect, float64, float64) {
		sz := c.Size().Peek()
		cw, ch := float64(sz.Width), float64(sz.Height)
		var iw, ih float64
		if bmp, ok := state.Bitmap.Peek().(*ui.Bitmap); ok && bmp != nil {
			bw, bh := bmp.Size()
			iw, ih = float64(bw), float64(bh)
		}
		return ComputeContainImageRect(cw, ch, iw, ih), iw, ih
	}

	displayBlocksMemo := ui.NewMemoFunc(func() []ocrDisplayBlockItem {
		blocks := state.OCRBlocks.Get()
		if len(blocks) == 0 {
			return nil
		}
		sz := c.Size().Get()
		cw, ch := float64(sz.Width), float64(sz.Height)
		var iw, ih float64
		if bmp, ok := state.Bitmap.Get().(*ui.Bitmap); ok && bmp != nil {
			bw, bh := bmp.Size()
			iw, ih = float64(bw), float64(bh)
		}
		imgRect := ComputeContainImageRect(cw, ch, iw, ih)
		items := make([]ocrDisplayBlockItem, 0, len(blocks))
		for i, blk := range blocks {
			r := OCRBlockToDisplayRect(blk, imgRect, iw, ih)
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			items = append(items, ocrDisplayBlockItem{
				Index: i,
				Text:  blk.Text,
				Rect:  r,
			})
		}
		return items
	}, slices.Equal)

	copySelected := func() {
		text := JoinSelectedOCRText(state.OCRBlocks.Peek(), state.OCRSelectedIndices.Peek())
		if strings.TrimSpace(text) == "" {
			return
		}
		if actions.OnCopyText != nil {
			actions.OnCopyText(text)
		} else if actions.OnCopy != nil {
			actions.OnCopy()
		}
		if showCopyHint != nil {
			showCopyHint(locales.ToolsPinCopiedSelection())
		}
	}

	exitOCRMode := func() {
		dragging = false
		hasMarquee.Set(false)
		marquee.Set(domain.Rect{})
		state.OCRSelectedIndices.Set(nil)
		state.OCRSelectMode.Set(false)
	}

	ui.Column().
		Label(locales.ToolsPinOCRLabel).
		OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				dragging = true
				startX = float64(ev.Window.X)
				startY = float64(ev.Window.Y)
				hasMarquee.Set(false)
				marquee.Set(domain.Rect{X: startX, Y: startY})
			case ui.PointerMove:
				if !dragging {
					return
				}
				curX := float64(ev.Window.X)
				curY := float64(ev.Window.Y)
				if math.Hypot(curX-startX, curY-startY) < 4.0 {
					return
				}
				rect := normalizePinRect(domain.Rect{
					X:      startX,
					Y:      startY,
					Width:  curX - startX,
					Height: curY - startY,
				})
				marquee.Set(rect)
				hasMarquee.Set(true)
				imgRect, iw, ih := resolveImgMetrics()
				hits := HitTestOCRBlocksInRect(state.OCRBlocks.Peek(), imgRect, iw, ih, rect)
				state.OCRSelectedIndices.Set(hits)
			case ui.PointerRelease, ui.PointerCancel:
				if !dragging {
					return
				}
				dragging = false
				wasMarquee := hasMarquee.Peek()
				hasMarquee.Set(false)
				marquee.Set(domain.Rect{})
				if !wasMarquee && ev.Kind == ui.PointerRelease {
					imgRect, iw, ih := resolveImgMetrics()
					hitIdx := HitTestOCRBlockAtPoint(state.OCRBlocks.Peek(), imgRect, iw, ih, float64(ev.Window.X), float64(ev.Window.Y))
					if hitIdx < 0 {
						state.OCRSelectedIndices.Set(nil)
						return
					}
					if ev.Mods&(ui.Super|ui.Shift) != 0 {
						state.OCRSelectedIndices.Set(ToggleOCRSelectionIndex(state.OCRSelectedIndices.Peek(), hitIdx))
					} else {
						state.OCRSelectedIndices.Set([]int{hitIdx})
					}
				}
			}
		}).
		Style(
			s.Position(s.Absolute),
			s.Top(0),
			s.Left(0),
			s.Right(0),
			s.Bottom(0),
			s.ZIndex(25),
			s.Cursor(s.CursorText),
			s.Background(s.Transparent),
		).
		Children(func() {
			// 隐形 OCR 文本块层：悬停浅微光提示可划选，选中着主题 FocusedCardBg（零硬边框）。
			ui.For(displayBlocksMemo, func(item ocrDisplayBlockItem) string {
				return fmt.Sprintf("ocr-blk-%d", item.Index)
			}, func(item ocrDisplayBlockItem) {
				idx := item.Index
				rect := item.Rect
				ui.Column().
					Label(func() string { return locales.ToolsPinOCRBlockLabel(idx + 1) }).
					Style(
						s.Position(s.Absolute),
						s.Left(float32(rect.X)),
						s.Top(float32(rect.Y)),
						s.Width(float32(math.Max(rect.Width, 6))),
						s.Height(float32(math.Max(rect.Height, 6))),
						s.Radius(4),
						s.Background(func() s.Color {
							t := state.Theme.Get()
							if slices.Contains(state.OCRSelectedIndices.Get(), idx) {
								return t.FocusedCardBg.WithAlpha(0.72).ToStyleColor()
							}
							return s.Transparent
						}),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					)
			})

			// 拖拽拉框选区预览（柔和微光底色，禁止 1px 硬描边）。
			ui.Show(hasMarquee, func() {
				ui.Column().
					Label(locales.ToolsPinMarqueeLabel).
					Style(
						s.Position(s.Absolute),
						s.Left(func() s.Length { return s.Px(float32(marquee.Get().X)) }),
						s.Top(func() s.Length { return s.Px(float32(marquee.Get().Y)) }),
						s.Width(func() s.Length { return s.Px(float32(marquee.Get().Width)) }),
						s.Height(func() s.Length { return s.Px(float32(marquee.Get().Height)) }),
						s.Radius(4),
						s.Background(func() s.Color {
							return state.Theme.Get().SelectionRingBg.WithAlpha(0.45).ToStyleColor()
						}),
					)
			})

			// 底部居中划词操作微条（加载中 / 选中复制 / 退出划词）。
			ui.Row().
				Style(
					s.Position(s.Absolute),
					s.Bottom(10),
					s.Left(0),
					s.Right(0),
					s.ZIndex(35),
					s.Justify(s.Center),
					s.Align(s.Center),
				).
				Children(func() {
					ui.Row().
						Label(locales.ToolsPinOCRBarLabel).
						Style(
							s.Align(s.Center),
							s.Justify(s.Center),
							// 贴图较窄时提示与按钮分行排列，「退出划词」不会被裁掉。
							s.Wrap(true),
							s.MaxWidth(s.Fill),
							s.Gap(4),
							s.Padding(4, 10),
							s.Radius(pinToolbarRadius),
							s.Background(func() s.Color {
								return state.Theme.Get().CapsuleGlass.WithAlpha(0.92).ToStyleColor()
							}),
							bindPinToolbarShadow(state),
						).
						Children(func() {
							ui.Show(state.OCRLoading, func() {
								ui.Text(locales.ToolsPinRecognizing).Style(
									s.FontSize(12),
									s.FontWeight(s.Medium),
									s.TextColor(func() s.Color {
										return state.Theme.Get().TextSecondary.ToStyleColor()
									}),
								)
							})

							ui.Show(func() bool {
								return !state.OCRLoading.Get() && len(state.OCRSelectedIndices.Get()) > 0
							}, func() {
								ui.ButtonBase().
									Label(locales.ToolsPinCopySelectionLabel).
									OnClick(copySelected).
									Style(
										s.Padding(4, 8),
										s.Radius(8),
										s.Cursor(s.CursorPointer),
										s.Background(s.Transparent),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									).
									Children(func() {
										ui.Text(func() string {
											return locales.ToolsPinCopySelection(len(state.OCRSelectedIndices.Get()))
										}).Style(
											s.FontSize(12),
											s.FontWeight(s.Semibold),
											s.TextColor(func() s.Color {
												return state.Theme.Get().AccentText.ToStyleColor()
											}),
										)
									})
								pinToolbarDot(state)
							})

							ui.Show(func() bool {
								return !state.OCRLoading.Get() && len(state.OCRSelectedIndices.Get()) == 0
							}, func() {
								ui.Text(func() string {
									if len(state.OCRBlocks.Get()) == 0 {
										return locales.ToolsPinNoText()
									}
									return locales.ToolsPinSelectHint()
								}).Style(
									s.FontSize(11),
									s.TextColor(func() s.Color {
										return state.Theme.Get().TextSecondary.ToStyleColor()
									}),
								)
								pinToolbarDot(state)
							})

							pinToolbarButton(state, pinToolbarItem{label: locales.ToolsPinExitSelect, onClick: exitOCRMode}, false)
						})
				})
		})
}

func normalizePinRect(r domain.Rect) domain.Rect {
	if r.Width < 0 {
		r.X += r.Width
		r.Width = -r.Width
	}
	if r.Height < 0 {
		r.Y += r.Height
		r.Height = -r.Height
	}
	return r
}

func rectsOverlap(a, b domain.Rect) bool {
	return a.X < b.X+b.Width && a.X+a.Width > b.X && a.Y < b.Y+b.Height && a.Y+a.Height > b.Y
}
