/**
 * @file internal/ui/image_viewer.go
 * @description 独立无边框毛玻璃看图预览窗视图（F-05）。
 * 严格遵循 DESIGN.md 无边框毛玻璃设计语言：顶栏隐形拖拽与中点元信息行，
 * 中部支持滚轮缩放、拖拽平移、1:1、适配窗口、水平/垂直翻转、逆顺时针 90° 旋转与左右切图，
 * 底部悬浮 rounded-full 毛玻璃胶囊工具条并支持一键展开二次标注。
 */
package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	imageViewerMinZoom  = 0.25
	imageViewerMaxZoom  = 4.0
	imageViewerZoomStep = 0.25
)

/**
 * ImageTransformState 描述看图预览窗当前对图片施加的累积旋转与翻转变换状态。
 */
type ImageTransformState struct {
	/** RotationDeg 为顺时针累积旋转角度（规范化为 0 / 90 / 180 / 270）。 */
	RotationDeg int
	/** FlipH 表示是否处于水平翻转状态。 */
	FlipH bool
	/** FlipV 表示是否处于垂直翻转状态。 */
	FlipV bool
}

/**
 * IsIdentity 判断当前是否存在待保存的旋转或翻转变换。
 * @returns 无任何旋转或翻转时返回 true。
 */
func (tr ImageTransformState) IsIdentity() bool {
	return tr.RotationDeg%360 == 0 && !tr.FlipH && !tr.FlipV
}

/**
 * ImageViewerActions 定义独立看图预览窗向业务编排层抛出的交互回调集合。
 */
type ImageViewerActions struct {
	/** OnAnnotate 点击「二次标注」展开完整画布标注工具栏时触发。 */
	OnAnnotate func(item domain.ClipItem)
	/** OnPin 点击「贴图」将当前图片贴到桌面时触发。 */
	OnPin func(item domain.ClipItem)
	/** OnOCR 点击「提字」对当前图片执行本地离线 OCR 时触发。 */
	OnOCR func(item domain.ClipItem)
	/** OnSaveTransform 将翻转/旋转后的变换持久化（overwrite=true 覆盖原卡，false 另存为新记录）。 */
	OnSaveTransform func(item domain.ClipItem, tr ImageTransformState, overwrite bool)
	/** OnClose 关闭看图预览窗时触发（Esc 或关闭按钮）。 */
	OnClose func()
	/** OnLoadEncryptedMedia 解密私密图片并返回原始字节（role 为 "thumb" 或 "original"），在后台 goroutine 调用，结果只在内存解码。 */
	OnLoadEncryptedMedia func(item domain.ClipItem, role string) ([]byte, error)
}

/**
 * ImageViewerState 持有独立无边框毛玻璃看图预览窗的全部响应式信号状态。
 */
type ImageViewerState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Items 为可供左右切换浏览的历史图片条目切片。 */
	Items *ui.Signal[[]domain.ClipItem]
	/** CurrentIndex 为当前正在预览的图片索引。 */
	CurrentIndex *ui.Signal[int]
	/** SourceImage 为当前图片解码后的原始 NRGBA 像素缓冲（用于零外部依赖的瞬时翻转与 90° 旋转预览）。 */
	SourceImage *ui.Signal[*image.NRGBA]
	/** DisplayBitmap 为当前用于 GPU 绘制的位图（随翻转与旋转实时重建缓存）。 */
	DisplayBitmap *ui.Signal[*ui.Bitmap]
	/** Zoom 为当前逻辑缩放倍率（0.25 至 4.0）。 */
	Zoom *ui.Signal[float64]
	/** FitMode 为 true 表示图像自动适配视口大小，false 表示按 Zoom 倍率（含 1:1）展示。 */
	FitMode *ui.Signal[bool]
	/** PanX 与 PanY 记录图像平移偏移（DIP）。 */
	PanX *ui.Signal[float64]
	PanY *ui.Signal[float64]
	/** Transform 记录当前图片的累计旋转角度与水平/垂直翻转状态。 */
	Transform *ui.Signal[ImageTransformState]
	/** ToastMessage 保存浮窗内轻量操作反馈提示。 */
	ToastMessage *ui.Signal[string]
	/** RedrawTick 每次缩放、平移或变换更新时递增，通过 ui.Watch 驱动画布重绘。 */
	RedrawTick *ui.Signal[int]
	/** Actions 为看图窗外部业务回调集合。 */
	Actions ImageViewerActions

	// purgeGen 在清除私密图片时递增，仅由 UI 线程读写。在途解码凭启动时的值判断结果是否仍可展示。
	purgeGen int

	dragging  bool
	dragLastX float32
	dragLastY float32
}

/**
 * NewImageViewerState 初始化独立看图预览窗状态模型。
 * @param items 历史图片条目列表。
 * @param initialIndex 初始选中的图片索引。
 * @param th 语义主题信号（nil 时回退暖玉琥珀）。
 * @param actions 外部交互回调集合。
 * @returns 初始化完成的 ImageViewerState 指针。
 */
func NewImageViewerState(
	items []domain.ClipItem,
	initialIndex int,
	th *ui.Signal[theme.Theme],
	actions ImageViewerActions,
) *ImageViewerState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	copied := slices.Clone(items)
	if copied == nil {
		copied = []domain.ClipItem{}
	}
	if initialIndex < 0 {
		initialIndex = 0
	}
	if len(copied) > 0 && initialIndex >= len(copied) {
		initialIndex = len(copied) - 1
	}

	return &ImageViewerState{
		Theme:         th,
		Items:         ui.NewSignalFunc(copied, nil),
		CurrentIndex:  ui.NewSignal(initialIndex),
		SourceImage:   ui.NewSignal[*image.NRGBA](nil),
		DisplayBitmap: ui.NewSignal[*ui.Bitmap](nil),
		Zoom:          ui.NewSignal(1.0),
		FitMode:       ui.NewSignal(true),
		PanX:          ui.NewSignal(0.0),
		PanY:          ui.NewSignal(0.0),
		Transform:     ui.NewSignal(ImageTransformState{}),
		ToastMessage:  ui.NewSignal(""),
		RedrawTick:    ui.NewSignal(0),
		Actions:       actions,
	}
}

/**
 * SetSourceImage 设置当前预览图片的原始 NRGBA 像素数据并按当前变换刷新显示位图。
 * @param img 解码后的 NRGBA 图像指针。
 */
func (st *ImageViewerState) SetSourceImage(img *image.NRGBA) {
	st.SourceImage.Set(img)
	st.rebuildDisplayBitmap()
}

/**
 * SetItems 更新看图窗历史图片序列并定位至目标索引，同时重置缩放、平移与变换态。
 * @param items 新的图片条目切片。
 * @param index 目标选中索引。
 */
func (st *ImageViewerState) SetItems(items []domain.ClipItem, index int) {
	copied := slices.Clone(items)
	if copied == nil {
		copied = []domain.ClipItem{}
	}
	if index < 0 {
		index = 0
	}
	if len(copied) > 0 && index >= len(copied) {
		index = len(copied) - 1
	}
	st.Items.Set(copied)
	st.CurrentIndex.Set(index)
	st.resetViewTransform()
}

/**
 * ClearEncrypted 在私密分组锁定时移除该分组的图片并清掉已解密像素，须在 UI 线程调用。
 * 正在查看的图片被移除时切到相邻图片，没有剩余图片时触发 OnClose 关闭窗口。
 * @param pinboardID 被锁定的分组 ID，0 表示移除全部私密图片。
 */
func (st *ImageViewerState) ClearEncrypted(pinboardID int64) {
	removed := func(it domain.ClipItem) bool {
		return it.IsEncrypted && (pinboardID == 0 || itemPinboardID(it) == pinboardID)
	}
	items := st.Items.Peek()
	if !slices.ContainsFunc(items, removed) {
		return
	}
	st.purgeGen++

	cur, ok := st.CurrentItem()
	currentRemoved := !ok || removed(cur)
	index := 0
	for i, it := range items {
		if i < st.CurrentIndex.Peek() && !removed(it) {
			index++
		}
	}
	rest := slices.DeleteFunc(slices.Clone(items), removed)
	if currentRemoved {
		st.SetItems(rest, index)
	} else {
		// 正在看的是普通图片，保留缩放与旋转，只更新序列。
		st.Items.Set(rest)
		st.CurrentIndex.Set(index)
	}
	if len(rest) == 0 {
		st.Close()
	}
}

/**
 * currentEncrypted 响应式判断当前图片是否为私密条目，用于隐藏会写出明文的动作。
 */
func (st *ImageViewerState) currentEncrypted() bool {
	items, idx := st.Items.Get(), st.CurrentIndex.Get()
	return idx >= 0 && idx < len(items) && items[idx].IsEncrypted
}

/**
 * CurrentItem 返回当前索引对应的历史图片条目副本（使用 Peek，供事件处理与测试使用）。
 * @returns 当前条目与是否存在标志。
 */
func (st *ImageViewerState) CurrentItem() (domain.ClipItem, bool) {
	items := st.Items.Peek()
	idx := st.CurrentIndex.Peek()
	if idx < 0 || idx >= len(items) {
		return domain.ClipItem{}, false
	}
	return items[idx], true
}

/**
 * ZoomIn 以 25% 步长放大预览图像并退出适配模式。
 */
func (st *ImageViewerState) ZoomIn() {
	next := clampViewerZoom(st.Zoom.Peek() + imageViewerZoomStep)
	st.FitMode.Set(false)
	st.Zoom.Set(next)
	st.bumpRedraw()
}

/**
 * ZoomOut 以 25% 步长缩小预览图像并退出适配模式。
 */
func (st *ImageViewerState) ZoomOut() {
	next := clampViewerZoom(st.Zoom.Peek() - imageViewerZoomStep)
	st.FitMode.Set(false)
	st.Zoom.Set(next)
	st.bumpRedraw()
}

/**
 * SetActualSize 切换为 1:1 原始像素倍率显示并复位平移偏移。
 */
func (st *ImageViewerState) SetActualSize() {
	st.FitMode.Set(false)
	st.Zoom.Set(1.0)
	st.PanX.Set(0)
	st.PanY.Set(0)
	st.ToastMessage.Set(locales.ToolsViewerActualDone())
	st.bumpRedraw()
}

/**
 * SetFitWindow 切换为适配窗口完整显示并复位缩放与平移偏移。
 */
func (st *ImageViewerState) SetFitWindow() {
	st.FitMode.Set(true)
	st.Zoom.Set(1.0)
	st.PanX.Set(0)
	st.PanY.Set(0)
	st.ToastMessage.Set(locales.ToolsViewerFitDone())
	st.bumpRedraw()
}

/**
 * RotateCW 顺时针旋转 90° 并实时刷新预览位图。
 */
func (st *ImageViewerState) RotateCW() {
	tr := st.Transform.Peek()
	tr.RotationDeg = (tr.RotationDeg + 90) % 360
	st.Transform.Set(tr)
	st.rebuildDisplayBitmap()
	st.ToastMessage.Set(locales.ToolsViewerRotatedCW(tr.RotationDeg))
}

/**
 * RotateCCW 逆时针旋转 90° 并实时刷新预览位图。
 */
func (st *ImageViewerState) RotateCCW() {
	tr := st.Transform.Peek()
	tr.RotationDeg = (tr.RotationDeg + 270) % 360
	st.Transform.Set(tr)
	st.rebuildDisplayBitmap()
	st.ToastMessage.Set(locales.ToolsViewerRotatedCCW(tr.RotationDeg))
}

/**
 * ToggleFlipH 切换水平镜像翻转状态并实时刷新预览位图。
 */
func (st *ImageViewerState) ToggleFlipH() {
	tr := st.Transform.Peek()
	tr.FlipH = !tr.FlipH
	st.Transform.Set(tr)
	st.rebuildDisplayBitmap()
	if tr.FlipH {
		st.ToastMessage.Set(locales.ToolsViewerFlippedH())
	} else {
		st.ToastMessage.Set(locales.ToolsViewerUnflippedH())
	}
}

/**
 * ToggleFlipV 切换垂直镜像翻转状态并实时刷新预览位图。
 */
func (st *ImageViewerState) ToggleFlipV() {
	tr := st.Transform.Peek()
	tr.FlipV = !tr.FlipV
	st.Transform.Set(tr)
	st.rebuildDisplayBitmap()
	if tr.FlipV {
		st.ToastMessage.Set(locales.ToolsViewerFlippedV())
	} else {
		st.ToastMessage.Set(locales.ToolsViewerUnflippedV())
	}
}

/**
 * PrevImage 切换至上一张相邻历史图片并重置视图变换。
 * @returns 实际发生切换返回 true。
 */
func (st *ImageViewerState) PrevImage() bool {
	idx := st.CurrentIndex.Peek()
	if idx <= 0 {
		return false
	}
	st.CurrentIndex.Set(idx - 1)
	st.resetViewTransform()
	return true
}

/**
 * NextImage 切换至下一张相邻历史图片并重置视图变换。
 * @returns 实际发生切换返回 true。
 */
func (st *ImageViewerState) NextImage() bool {
	items := st.Items.Peek()
	idx := st.CurrentIndex.Peek()
	if idx < 0 || idx >= len(items)-1 {
		return false
	}
	st.CurrentIndex.Set(idx + 1)
	st.resetViewTransform()
	return true
}

/**
 * SaveTransform 触发旋转/翻转变换保存回调。
 * @param overwrite true 表示覆盖原卡片，false 表示另存为新记录。
 */
func (st *ImageViewerState) SaveTransform(overwrite bool) {
	item, ok := st.CurrentItem()
	if !ok {
		return
	}
	if item.IsEncrypted {
		// 保存变换会把解密后的像素写成普通文件。
		st.ToastMessage.Set(locales.PanelPrivateActionBlocked())
		return
	}
	tr := st.Transform.Peek()
	if st.Actions.OnSaveTransform != nil {
		st.Actions.OnSaveTransform(item, tr, overwrite)
	}
	if overwrite {
		st.ToastMessage.Set(locales.ToolsViewerOverwritten())
	} else {
		st.ToastMessage.Set(locales.ToolsViewerSavedNew())
	}
}

/**
 * Close 关闭独立看图预览窗。
 */
func (st *ImageViewerState) Close() {
	if st.Actions.OnClose != nil {
		st.Actions.OnClose()
	}
}

func (st *ImageViewerState) resetViewTransform() {
	st.FitMode.Set(true)
	st.Zoom.Set(1.0)
	st.PanX.Set(0)
	st.PanY.Set(0)
	st.Transform.Set(ImageTransformState{})
	st.ToastMessage.Set("")
	// 切图或复用列表时立即清零旧像素缓存，杜绝新图加载失败或异步解码前残留上一张画面。
	st.SourceImage.Set(nil)
	st.DisplayBitmap.Set(nil)
	st.bumpRedraw()
}

func (st *ImageViewerState) rebuildDisplayBitmap() {
	src := st.SourceImage.Peek()
	if src == nil || src.Bounds().Empty() {
		st.DisplayBitmap.Set(nil)
		st.bumpRedraw()
		return
	}
	transformed := applyViewerImageTransform(src, st.Transform.Peek())
	st.DisplayBitmap.Set(ui.NewBitmap(transformed))
	st.bumpRedraw()
}

func (st *ImageViewerState) bumpRedraw() {
	st.RedrawTick.Set(st.RedrawTick.Peek() + 1)
}

/**
 * ImageViewerView 构建独立无边框毛玻璃看图预览窗的完整 MyGo 原生视图。
 * 视图严格遵循单次构建与异步解码回写原则，支持全键盘流与底部毛玻璃胶囊工具条。
 * @param st 看图预览窗响应式状态模型。
 * @returns 供 MyGo 窗口或 ui.NewTester 使用的视图构造函数。
 */
func ImageViewerView(st *ImageViewerState) func() {
	return func() {
		onLanguageSwitch(func() { st.ToastMessage.Set("") })
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		// 当前图片切换时在后台异步读取并解码原图（回退缩略图），不阻塞 UI 主线程。
		// 首次挂载且路径为空时保留调用方预注入的 SourceImage（兼容无盘单元测试）；
		// 后续切换或加载失败时显式清空旧像素，杜绝残留上一张图片。
		effectRuns := 0
		ui.Effect(func() {
			items := st.Items.Get()
			idx := st.CurrentIndex.Get()
			effectRuns++
			runIdx := effectRuns

			var load func() ([]byte, error)
			if idx >= 0 && idx < len(items) {
				cur := items[idx]
				path := strings.TrimSpace(cur.MediaOriginalPath)
				if path == "" {
					path = strings.TrimSpace(cur.MediaThumbPath)
				}
				switch {
				case cur.IsEncrypted:
					if loader := st.Actions.OnLoadEncryptedMedia; loader != nil {
						load = func() ([]byte, error) { return loadEncryptedMedia(loader, cur, encryptedRoleOriginal) }
					}
				case path != "":
					load = func() ([]byte, error) { return os.ReadFile(path) }
				}
			}

			var canceled atomic.Bool
			ui.OnCleanup(func() {
				canceled.Store(true)
			})
			gen := st.purgeGen
			apply := func(img *image.NRGBA) {
				if canceled.Load() {
					return
				}
				PostUpdate(c, func() {
					if !canceled.Load() && gen == st.purgeGen {
						st.SetSourceImage(img)
					}
				})
			}

			if load == nil {
				if runIdx > 1 {
					apply(nil)
				}
				return
			}

			go func() {
				raw, err := load()
				if err != nil || len(raw) == 0 || canceled.Load() {
					apply(nil)
					return
				}
				decoded, _, err := image.Decode(bytes.NewReader(raw))
				if err != nil || decoded == nil {
					apply(nil)
					return
				}
				apply(toNRGBAImage(decoded))
			}()
		})

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(12),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				// 注册看图窗键盘流快捷键：左右切图、单键与 ⌘ 缩放、1:1、适配、Esc 关闭。
				ui.Shortcut(0, ui.KeyLeft, func() { st.PrevImage() })
				ui.Shortcut(0, ui.KeyRight, func() { st.NextImage() })
				ui.Shortcut(0, ui.KeyEqual, func() { st.ZoomIn() })
				ui.Shortcut(ui.Shift, ui.KeyEqual, func() { st.ZoomIn() })
				ui.Shortcut(ui.Cmd, ui.KeyEqual, func() { st.ZoomIn() })
				ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, func() { st.ZoomIn() })
				ui.Shortcut(0, ui.KeyMinus, func() { st.ZoomOut() })
				ui.Shortcut(ui.Cmd, ui.KeyMinus, func() { st.ZoomOut() })
				ui.Shortcut(0, ui.Key0, func() { st.SetFitWindow() })
				ui.Shortcut(ui.Cmd, ui.Key0, func() { st.SetFitWindow() })
				ui.Shortcut(0, ui.Key1, func() { st.SetActualSize() })
				ui.Shortcut(ui.Cmd, ui.Key1, func() { st.SetActualSize() })
				ui.Shortcut(0, ui.KeyEscape, func() { st.Close() })

				ui.Column().
					Label(locales.ToolsViewerLabel).
					Style(
						s.Dynamic(func() s.Attr {
							t := st.Theme.Get()
							return s.Of(
								s.Position(s.Relative),
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
								s.Radius(t.Radius.XL),
								s.Padding(16),
								s.Gap(12),
								s.Overflow(s.Clip),
							)
						}),
						bindSignalShadow(st.Theme),
					).
					Children(func() {
						// 顶部隐形拖拽栏 + 中点元信息与快捷动作。
						imageViewerHeader(st)

						// 轻量反馈提示条。
						ui.Show(func() bool {
							return strings.TrimSpace(st.ToastMessage.Get()) != ""
						}, func() {
							ui.Row().
								Style(
									s.Width(s.Fill),
									s.Padding(5, 12),
									s.Radius(10),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
								).
								Children(func() {
									ui.Text(st.ToastMessage).Style(
										sansFontAttr(),
										s.FontSize(11.5),
										s.FontWeight(s.Medium),
										s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
									)
								})
						})

						// 中部图像视口（支持滚轮缩放、拖拽平移与左右悬浮切图按钮）。
						imageViewerCanvasStage(st)

						// 底部居中 rounded-full 毛玻璃胶囊工具条。
						imageViewerBottomCapsule(st)
					})
			})
	}
}

/**
 * imageViewerHeader 渲染看图窗顶栏：隐形窗口拖拽区、等宽中点元信息与无边框动作（二次标注 · 贴图 · 提字 · 关闭）。
 */
func imageViewerHeader(st *ImageViewerState) {
	ui.Row().
		DragWindow().
		Style(
			s.Width(s.Fill),
			s.Height(36),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
		).
		Children(func() {
			// 左侧等宽元信息：当前/总数 · 来源 · 宽×高 px · 缩放%。
			ui.Text(func() string {
				items := st.Items.Get()
				idx := st.CurrentIndex.Get()
				total := len(items)
				if total == 0 || idx < 0 || idx >= total {
					return locales.ToolsViewerNoImage()
				}
				cur := items[idx]
				w, h := cur.ImageWidth, cur.ImageHeight
				if bmp := st.DisplayBitmap.Get(); bmp != nil {
					w, h = bmp.Size()
				}
				dim := locales.ToolsViewerLocalImage()
				if w > 0 && h > 0 {
					dim = fmt.Sprintf("%d×%d px", w, h)
				}
				zoomText := locales.ToolsViewerFit()
				if !st.FitMode.Get() {
					zoomText = fmt.Sprintf("%d%%", int(math.Round(st.Zoom.Get()*100)))
				}
				say := locales.ToolsViewerMeta
				if tr := st.Transform.Get(); !tr.IsIdentity() {
					say = locales.ToolsViewerMetaTransformed
				}
				return say(strconv.Itoa(idx+1), strconv.Itoa(total), displaySourceName(cur), dim, zoomText)
			}).Style(
				monoFontAttr(),
				s.FontSize(11.5),
				s.FontWeight(s.Medium),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			// 右侧无边框动作组。
			ui.Row().
				Style(s.Align(s.Center), s.Shrink(0), s.Gap(4)).
				Children(func() {
					// 私密图片只读：标注、贴图与提字都会把明文写到分组之外。
					ui.Show(func() bool { return !st.currentEncrypted() }, func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
							viewerTextAction(st, locales.ToolsViewerAnnotate, true, func() {
								if cur, ok := st.CurrentItem(); ok && st.Actions.OnAnnotate != nil {
									st.Actions.OnAnnotate(cur)
								} else {
									st.ToastMessage.Set(locales.ToolsViewerAnnotateReady())
								}
							})
							viewerMetaDot(st)
							viewerTextAction(st, locales.ToolsPin, false, func() {
								if cur, ok := st.CurrentItem(); ok && st.Actions.OnPin != nil {
									st.Actions.OnPin(cur)
								} else {
									st.ToastMessage.Set(locales.ToolsViewerPinned())
								}
							})
							viewerMetaDot(st)
							viewerTextAction(st, locales.ToolsViewerExtract, false, func() {
								if cur, ok := st.CurrentItem(); ok && st.Actions.OnOCR != nil {
									st.Actions.OnOCR(cur)
								} else {
									st.ToastMessage.Set(locales.ToolsViewerExtracting())
								}
							})
							viewerMetaDot(st)
						})
					})
					viewerIconBtn(st, IconClose, 15, locales.ToolsViewerClose, false, nil, func() {
						st.Close()
					})
				})
		})
}

/**
 * imageViewerCanvasStage 渲染中部图像预览画布与左右翻页悬浮按钮。
 */
func imageViewerCanvasStage(st *ImageViewerState) {
	ui.Box().
		Style(
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(240),
			s.Radius(14),
			s.Overflow(s.Clip),
			s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
		).
		Children(func() {
			var canvasEl ui.Element
			type drawKey struct {
				tick    int
				themeID string
				lang    string
			}
			ui.Watch(func() drawKey {
				// 无图时的提示由画布直接绘制，语言变化时须主动重绘。
				return drawKey{tick: st.RedrawTick.Get(), themeID: st.Theme.Get().ID, lang: i18n.Locale()}
			}, func(_, _ drawKey) {
				if canvasEl.Valid() {
					canvasEl.Repaint()
				}
			})

			canvasEl = ui.Box().
				Label(locales.ToolsViewerCanvasLabel).
				OnScroll(func(ev ui.ScrollEvent) bool {
					if ev.DY == 0 {
						return false
					}
					if ev.DY < 0 {
						st.ZoomIn()
					} else {
						st.ZoomOut()
					}
					return true
				}).
				OnPointer(func(ev ui.PointerEvent) {
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button == 0 && !st.FitMode.Peek() {
							st.dragging = true
							st.dragLastX = ev.X
							st.dragLastY = ev.Y
						}
					case ui.PointerMove:
						if st.dragging {
							dx := float64(ev.X - st.dragLastX)
							dy := float64(ev.Y - st.dragLastY)
							st.dragLastX = ev.X
							st.dragLastY = ev.Y
							st.PanX.Set(st.PanX.Peek() + dx)
							st.PanY.Set(st.PanY.Peek() + dy)
							st.bumpRedraw()
						}
					case ui.PointerRelease, ui.PointerCancel:
						st.dragging = false
					}
				}).
				Style(
					s.Position(s.Absolute),
					s.Insets(0),
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Cursor(func() s.CursorShape {
						if st.FitMode.Get() {
							return s.CursorDefault
						}
						return s.CursorGrab
					}),
				).
				Draw(func(p *ui.Painter, r ui.Rect) {
					st.paintImageStage(p, r)
				})

			// 上一张浮动轻按钮。
			ui.Show(func() bool {
				return st.CurrentIndex.Get() > 0
			}, func() {
				ui.Box().
					Style(
						s.Position(s.Absolute),
						s.Left(12),
						s.Top(s.Percent(45)),
						s.Radius(9999),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
							return t.CapsuleGlass.WithAlpha(0.88)
						})),
					).
					Children(func() {
						viewerIconBtn(st, IconChevronLeft, 16, locales.ToolsViewerPrev, false, nil, func() {
							st.PrevImage()
						})
					})
			})

			// 下一张浮动轻按钮。
			ui.Show(func() bool {
				items := st.Items.Get()
				return len(items) > 0 && st.CurrentIndex.Get() < len(items)-1
			}, func() {
				ui.Box().
					Style(
						s.Position(s.Absolute),
						s.Right(12),
						s.Top(s.Percent(45)),
						s.Radius(9999),
						s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
							return t.CapsuleGlass.WithAlpha(0.88)
						})),
					).
					Children(func() {
						viewerIconBtn(st, IconChevronRight, 16, locales.ToolsViewerNext, false, nil, func() {
							st.NextImage()
						})
					})
			})
		})
}

/**
 * paintImageStage 在 Draw 回调内仅用 Peek 绘制当前图片（适配或自定义倍率+平移），无图时呈现安静占位提示。
 */
func (st *ImageViewerState) paintImageStage(p *ui.Painter, r ui.Rect) {
	t := st.Theme.Peek()
	bmp := st.DisplayBitmap.Peek()
	if bmp == nil {
		label := locales.ToolsViewerUnavailable()
		if cur, ok := st.CurrentItem(); ok && cur.Title != "" {
			label = locales.ToolsViewerNoPixels(cur.DisplayTitle())
		}
		layout := p.ShapeText(label, s.Of(s.FontSize(12), s.FontWeight(s.Medium)), 0)
		p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+(r.H-layout.Height)/2, t.TextSecondary.ToStyleColor())
		return
	}
	bw, bh := bmp.Size()
	if bw <= 0 || bh <= 0 {
		return
	}

	imgW := float32(bw)
	imgH := float32(bh)
	var drawW, drawH float32
	if st.FitMode.Peek() {
		pad := float32(24)
		availW := maxFloat32(32, r.W-pad*2)
		availH := maxFloat32(32, r.H-pad*2)
		scale := minFloat32(availW/imgW, availH/imgH)
		if scale > 1.0 {
			scale = 1.0
		}
		drawW = imgW * scale
		drawH = imgH * scale
	} else {
		zoom := float32(st.Zoom.Peek())
		drawW = imgW * zoom
		drawH = imgH * zoom
	}

	dst := ui.Rect{
		X: r.X + (r.W-drawW)/2 + float32(st.PanX.Peek()),
		Y: r.Y + (r.H-drawH)/2 + float32(st.PanY.Peek()),
		W: drawW,
		H: drawH,
	}
	p.Clip(r, 12, func() {
		p.Image(bmp, dst, ui.FillBox)
	})
}

/**
 * imageViewerBottomCapsule 渲染底部居中的 rounded-full 毛玻璃胶囊看图工具条。
 */
func imageViewerBottomCapsule(st *ImageViewerState) {
	ui.Row().
		Style(s.Width(s.Fill), s.Justify(s.Center)).
		Children(func() {
			ui.Row().
				Label(locales.ToolsViewerToolbarLabel).
				Style(
					s.Align(s.Center),
					s.Padding(6, 14),
					s.Radius(9999),
					s.Gap(4),
					s.Wrap(true),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
						return t.CapsuleGlass.WithAlpha(0.94)
					})),
					bindSignalShadow(st.Theme),
				).
				Children(func() {
					viewerIconBtn(st, IconZoomOut, 15, locales.ToolsViewerZoomOut, false, nil, func() { st.ZoomOut() })
					ui.Text(func() string {
						if st.FitMode.Get() {
							return locales.ToolsViewerFit()
						}
						return fmt.Sprintf("%d%%", int(math.Round(st.Zoom.Get()*100)))
					}).Style(
						monoFontAttr(),
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.Width(42),
						s.TextAlign(s.Center),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					viewerIconBtn(st, IconZoomIn, 15, locales.ToolsViewerZoomIn, false, nil, func() { st.ZoomIn() })

					viewerPillBtn(st, "1:1", func() bool {
						return !st.FitMode.Get() && math.Abs(st.Zoom.Get()-1.0) < 0.01
					}, func() { st.SetActualSize() })

					viewerIconBtn(st, IconZoomFit, 15, locales.ToolsViewerFitWindow, false, func() bool {
						return st.FitMode.Get()
					}, func() { st.SetFitWindow() })

					viewerMetaDot(st)

					viewerIconBtn(st, IconFlipH, 15, locales.ToolsViewerFlipH, false, func() bool {
						return st.Transform.Get().FlipH
					}, func() { st.ToggleFlipH() })

					viewerIconBtn(st, IconFlipV, 15, locales.ToolsViewerFlipV, false, func() bool {
						return st.Transform.Get().FlipV
					}, func() { st.ToggleFlipV() })

					viewerIconBtn(st, IconRotateCCW, 15, locales.ToolsViewerRotateCCW, false, nil, func() { st.RotateCCW() })
					viewerIconBtn(st, IconRotateCW, 15, locales.ToolsViewerRotateCW, false, nil, func() { st.RotateCW() })

					// 当存在未保存的翻转或旋转变换时，按需呈现覆盖保存与另存新卡按钮。
					ui.Show(func() bool {
						return !st.Transform.Get().IsIdentity() && !st.currentEncrypted()
					}, func() {
						ui.Row().
							Style(s.Align(s.Center), s.Gap(4)).
							Children(func() {
								viewerMetaDot(st)
								viewerPillBtn(st, locales.ToolsViewerOverwrite, func() bool { return true }, func() {
									st.SaveTransform(true)
								})
								viewerPillBtn(st, locales.ToolsViewerSaveAsNew, nil, func() {
									st.SaveTransform(false)
								})
							})
					})
				})
		})
}

func viewerTextAction[V ui.StringValue](st *ImageViewerState, text V, accent bool, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(4, 8),
			s.Radius(8),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
					if accent {
						return t.AccentText
					}
					return t.TextSecondary
				})),
			)
		})
}

func viewerPillBtn[V ui.StringValue](st *ImageViewerState, text V, active func() bool, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(4, 10),
			s.Radius(9999),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if active != nil && active() {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				sansFontAttr(),
				s.FontSize(11.5),
				s.FontWeight(func() s.Weight {
					if active != nil && active() {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if active != nil && active() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

func viewerIconBtn[V ui.StringValue](st *ImageViewerState, icon *ui.SVG, size float32, label V, primary bool, active func() bool, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Width(30),
			s.Height(30),
			s.Radius(15),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if primary || (active != nil && active()) {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			renderSVGIcon(icon, size, func() s.Color {
				t := st.Theme.Get()
				if primary || (active != nil && active()) {
					return t.AccentText.ToStyleColor()
				}
				return t.TextSecondary.ToStyleColor()
			})
		})
}

func viewerMetaDot(st *ImageViewerState) {
	ui.Text(theme.MetaSeparator).Style(
		s.FontSize(11),
		s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
	)
}

func clampViewerZoom(z float64) float64 {
	if z < imageViewerMinZoom {
		return imageViewerMinZoom
	}
	if z > imageViewerMaxZoom {
		return imageViewerMaxZoom
	}
	return math.Round(z*100) / 100
}

func maxFloat32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

func toNRGBAImage(src image.Image) *image.NRGBA {
	if existing, ok := src.(*image.NRGBA); ok {
		return existing
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

/**
 * applyViewerImageTransform 对 NRGBA 预览像素执行无损水平/垂直翻转与 0/90/180/270° 旋转，用于看图窗即时渲染。
 */
func applyViewerImageTransform(src *image.NRGBA, tr ImageTransformState) *image.NRGBA {
	if src == nil || tr.IsIdentity() {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	rot := ((tr.RotationDeg % 360) + 360) % 360

	outW, outH := w, h
	if rot == 90 || rot == 270 {
		outW, outH = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < h; y++ {
		sy := y
		if tr.FlipV {
			sy = h - 1 - y
		}
		for x := 0; x < w; x++ {
			sx := x
			if tr.FlipH {
				sx = w - 1 - x
			}
			var dx, dy int
			switch rot {
			case 90:
				dx = h - 1 - sy
				dy = sx
			case 180:
				dx = w - 1 - sx
				dy = h - 1 - sy
			case 270:
				dx = sy
				dy = w - 1 - sx
			default:
				dx = sx
				dy = sy
			}
			srcOff := (b.Min.Y+y)*src.Stride + (b.Min.X+x)*4
			dstOff := dy*dst.Stride + dx*4
			copy(dst.Pix[dstOff:dstOff+4], src.Pix[srcOff:srcOff+4])
		}
	}
	return dst
}
