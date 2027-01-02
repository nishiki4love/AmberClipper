/**
 * @file internal/ui/scroll_capture.go
 * @description 滚动长截图实时预览侧边条与底部悬浮控制条视图（F-03）。
 * 严格遵循 DESIGN.md 无边框毛玻璃规范与 MyGo 单次构建、响应式信号绑定原则：
 * 顶层根画布保持全透明，仅在选区外缘渲染 148px 实时拼接预览侧边条与 rounded-full 悬浮控制条，
 * 与 window.ScrollCaptureOverlayController.ApplyCaptureInputRegion 坐标完全对齐，确保选区内部穿透滚动。
 */
package ui

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * ScrollCaptureActions 定义滚动长截图界面向底层捕获与拼接编排抛出的全部回调钩子。
 */
type ScrollCaptureActions struct {
	/** OnStart 点击「开始滚动」进入采集态时触发。 */
	OnStart func()
	/** OnPause 点击「暂停」暂停滚动抓帧时触发。 */
	OnPause func()
	/** OnResume 点击「继续滚动」恢复抓帧时触发。 */
	OnResume func()
	/** OnFinishCopy 点击「完成并复制」输出长图并写入剪贴板与资料库时触发。 */
	OnFinishCopy func()
	/** OnSavePNG 点击「另存为 PNG」保存长图文件时触发。 */
	OnSavePNG func()
	/** OnCancel 点击「取消」或按 Esc 中止并关闭会话时触发。 */
	OnCancel func()
	/** OnSelectionChange 在待开始态拖拽框选或调整滚动区域时触发。 */
	OnSelectionChange func(sel domain.Rect)
	/** OnHUDLayout 采集期间控制条的宽度或位置变化时触发，上层据此更新接收点击的区域。 */
	OnHUDLayout func(layout window.ScrollHUDLayout)
}

/**
 * ScrollCaptureUIState 持有滚动长截图实时预览侧边条与悬浮控制条的全部响应式状态。
 * 后台拼接协程必须通过 PostUpdate 或窗口 UpdateUI 切回主线程后调用 ApplyProgress / SetPreviewBitmap。
 */
type ScrollCaptureUIState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** DisplayBounds 为目标显示器逻辑边界（用于计算局部坐标）。 */
	DisplayBounds domain.Rect
	/** Selection 为当前滚动采集选区（全局逻辑坐标）。 */
	Selection *ui.Signal[domain.Rect]
	/** State 为滚动长截图当前运行阶段（idle / auto_running / manual_running / paused / gap_warning / completed / canceled）。 */
	State *ui.Signal[domain.ScrollCaptureState]
	/** FrameCount 为累计已拼接的有效帧数。 */
	FrameCount *ui.Signal[int]
	/** TotalHeight 为当前已拼接长图总高度（像素）。 */
	TotalHeight *ui.Signal[int]
	/** ImageWidth 为当前长图宽度（像素）。 */
	ImageWidth *ui.Signal[int]
	/** ManualMode 标识是否因无辅助功能权限降级为手动缓慢滚动拼接模式。 */
	ManualMode *ui.Signal[bool]
	/** WarningMessage 保存帧匹配中断或高度熔断等轻量提示文案。 */
	WarningMessage *ui.Signal[string]
	/** PreviewBitmap 保存实时拼接缩略图位图信号。 */
	PreviewBitmap *ui.Signal[*ui.Bitmap]
	/** Actions 为滚动控制交互回调集合。 */
	Actions ScrollCaptureActions

	/** hudLayout 为最近一次排版采用的布局，控制条按实测宽度定位。首次排版前为零值。 */
	hudLayout *ui.Signal[window.ScrollHUDLayout]

	/** 待开始态（Idle）内部鼠标框选拖拽状态，仅主线程访问。 */
	dragActive   bool
	dragMoving   bool
	dragStartX   float64
	dragStartY   float64
	dragOrigRect domain.Rect
}

/**
 * NewScrollCaptureUIState 创建滚动长截图 UI 状态模型。
 * @param displayBounds 目标显示器逻辑边界。
 * @param selection 初始框选区域（全局逻辑坐标）。
 * @param th 语义主题信号（nil 时回退暖玉琥珀）。
 * @param actions 控制条回调集合。
 * @returns 初始化完成的 ScrollCaptureUIState 指针。
 */
func NewScrollCaptureUIState(
	displayBounds domain.Rect,
	selection domain.Rect,
	th *ui.Signal[theme.Theme],
	actions ScrollCaptureActions,
) *ScrollCaptureUIState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &ScrollCaptureUIState{
		Theme:          th,
		DisplayBounds:  displayBounds,
		Selection:      ui.NewSignal(selection),
		State:          ui.NewSignal(domain.ScrollCaptureStateIdle),
		FrameCount:     ui.NewSignal(0),
		TotalHeight:    ui.NewSignal(0),
		ImageWidth:     ui.NewSignal(0),
		ManualMode:     ui.NewSignal(false),
		WarningMessage: ui.NewSignal(""),
		PreviewBitmap:  ui.NewSignal[*ui.Bitmap](nil),
		Actions:        actions,
		hudLayout:      ui.NewSignal(window.ScrollHUDLayout{}),
	}
}

/**
 * computeHUDLayout 按当前选区与控制条宽度计算布局。
 */
func (st *ScrollCaptureUIState) computeHUDLayout(sel window.Rect, barW int) window.ScrollHUDLayout {
	return window.ComputeScrollHUDLayout(int(math.Round(st.DisplayBounds.Width)), int(math.Round(st.DisplayBounds.Height)), sel, barW)
}

/**
 * HUDLayout 返回界面当前采用的布局，接收点击的区域须与之一致。尚未排版时按估值计算。
 */
func (st *ScrollCaptureUIState) HUDLayout() window.ScrollHUDLayout {
	if cur := st.hudLayout.Peek(); !cur.ControlBar.Empty() {
		return cur
	}
	return st.computeHUDLayout(st.LocalSelectionRect(), 0)
}

/**
 * ApplyProgress 在 UI 主线程同步底层滚动拼接进度（状态、帧数、累计高度、警告文案与可选缩略图 PNG）。
 * @param progress 最新滚动拼接进度快照。
 */
func (st *ScrollCaptureUIState) ApplyProgress(progress domain.ScrollCaptureProgress) {
	if progress.State.Valid() {
		st.State.Set(progress.State)
	}
	st.FrameCount.Set(max(0, progress.FrameCount))
	st.TotalHeight.Set(max(0, progress.TotalHeight))
	if progress.Width > 0 {
		st.ImageWidth.Set(progress.Width)
	}
	st.ManualMode.Set(progress.ManualMode || progress.State == domain.ScrollCaptureStateManualRunning)
	st.WarningMessage.Set(strings.TrimSpace(progress.WarningMessage))
	if len(progress.PreviewPNG) > 0 {
		if bmp, err := ui.DecodeBitmapScaled(progress.PreviewPNG, 320); err == nil && bmp != nil {
			st.PreviewBitmap.Set(bmp)
		}
	}
}

/**
 * SetPreviewBitmap 直接更新实时预览缩略图位图（便于预解码结果复用或单元测试）。
 * @param bmp 预览位图指针。
 */
func (st *ScrollCaptureUIState) SetPreviewBitmap(bmp *ui.Bitmap) {
	st.PreviewBitmap.Set(bmp)
}

/**
 * Start 触发开始滚动采集动作。
 */
func (st *ScrollCaptureUIState) Start() {
	if st.Actions.OnStart != nil {
		st.Actions.OnStart()
		return
	}
	if st.ManualMode.Peek() {
		st.State.Set(domain.ScrollCaptureStateManualRunning)
	} else {
		st.State.Set(domain.ScrollCaptureStateAutoRunning)
	}
}

/**
 * TogglePause 在暂停与继续滚动之间切换并触发对应回调。
 */
func (st *ScrollCaptureUIState) TogglePause() {
	cur := st.State.Peek()
	if cur == domain.ScrollCaptureStatePaused {
		if st.Actions.OnResume != nil {
			st.Actions.OnResume()
		} else if st.ManualMode.Peek() {
			st.State.Set(domain.ScrollCaptureStateManualRunning)
		} else {
			st.State.Set(domain.ScrollCaptureStateAutoRunning)
		}
		return
	}
	if cur == domain.ScrollCaptureStateAutoRunning || cur == domain.ScrollCaptureStateManualRunning || cur == domain.ScrollCaptureStateGapWarning {
		if st.Actions.OnPause != nil {
			st.Actions.OnPause()
		} else {
			st.State.Set(domain.ScrollCaptureStatePaused)
		}
	}
}

/**
 * FinishCopy 触发完成拼接并复制到剪贴板。
 */
func (st *ScrollCaptureUIState) FinishCopy() {
	if st.Actions.OnFinishCopy != nil {
		st.Actions.OnFinishCopy()
		return
	}
	st.State.Set(domain.ScrollCaptureStateCompleted)
}

/**
 * SavePNG 触发将已拼接长图另存为 PNG。
 */
func (st *ScrollCaptureUIState) SavePNG() {
	if st.Actions.OnSavePNG != nil {
		st.Actions.OnSavePNG()
		return
	}
	st.State.Set(domain.ScrollCaptureStateCompleted)
}

/**
 * Cancel 取消并关闭滚动长截图会话。
 */
func (st *ScrollCaptureUIState) Cancel() {
	st.State.Set(domain.ScrollCaptureStateCanceled)
	if st.Actions.OnCancel != nil {
		st.Actions.OnCancel()
	}
}

/**
 * LocalSelectionRect 以非响应式 Peek 方式将全局选区转换为叠加窗局部像素矩形，
 * 专供外部控制器、事件回调与启动滚动采集前查询使用，避免在非追踪上下文读取信号。
 * @returns 窗口局部坐标下的 window.Rect。
 */
func (st *ScrollCaptureUIState) LocalSelectionRect() window.Rect {
	return st.globalToLocalRect(st.Selection.Peek())
}

/**
 * LocalSelectionRectReactive 以响应式 Get 方式将全局选区转换为叠加窗局部像素矩形，
 * 专供视图内 ui.NewMemo 与绑定表达式追踪使用。
 * @returns 窗口局部坐标下的 window.Rect。
 */
func (st *ScrollCaptureUIState) LocalSelectionRectReactive() window.Rect {
	return st.globalToLocalRect(st.Selection.Get())
}

func (st *ScrollCaptureUIState) globalToLocalRect(sel domain.Rect) window.Rect {
	return window.Rect{
		X:      int(math.Round(sel.X - st.DisplayBounds.X)),
		Y:      int(math.Round(sel.Y - st.DisplayBounds.Y)),
		Width:  max(1, int(math.Round(sel.Width))),
		Height: max(1, int(math.Round(sel.Height))),
	}
}

/**
 * handleIdleSelectionPointer 在 Idle（待开始）态处理鼠标拖拽框选或移动滚动区域，
 * 满足 Product.md 3.3「框选滚动区域后点击开始滚动」交互规范。
 */
func (st *ScrollCaptureUIState) handleIdleSelectionPointer(ev ui.PointerEvent) {
	if st.State.Peek() != domain.ScrollCaptureStateIdle {
		st.dragActive = false
		st.dragMoving = false
		return
	}
	disp := st.DisplayBounds
	gx := disp.X + float64(ev.X)
	gy := disp.Y + float64(ev.Y)

	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		cur := st.Selection.Peek()
		st.dragActive = true
		st.dragStartX = gx
		st.dragStartY = gy
		st.dragOrigRect = cur
		// 点击选区内部时整体平移选区，点击选区外部时重新拉框选定滚动区域。
		st.dragMoving = cur.Width > 0 && cur.Height > 0 &&
			gx >= cur.X && gx <= cur.X+cur.Width &&
			gy >= cur.Y && gy <= cur.Y+cur.Height

	case ui.PointerMove:
		if !st.dragActive {
			return
		}
		var next domain.Rect
		if st.dragMoving {
			dx := gx - st.dragStartX
			dy := gy - st.dragStartY
			nx := clampFloatLocal(st.dragOrigRect.X+dx, disp.X, disp.X+max(0, disp.Width-st.dragOrigRect.Width))
			ny := clampFloatLocal(st.dragOrigRect.Y+dy, disp.Y, disp.Y+max(0, disp.Height-st.dragOrigRect.Height))
			next = domain.Rect{X: nx, Y: ny, Width: st.dragOrigRect.Width, Height: st.dragOrigRect.Height}
		} else {
			x0 := clampFloatLocal(math.Min(st.dragStartX, gx), disp.X, disp.X+disp.Width)
			y0 := clampFloatLocal(math.Min(st.dragStartY, gy), disp.Y, disp.Y+disp.Height)
			x1 := clampFloatLocal(math.Max(st.dragStartX, gx), disp.X, disp.X+disp.Width)
			y1 := clampFloatLocal(math.Max(st.dragStartY, gy), disp.Y, disp.Y+disp.Height)
			if x1-x0 < 24 || y1-y0 < 24 {
				return
			}
			next = domain.Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
		}
		st.Selection.Set(next)
		if st.Actions.OnSelectionChange != nil {
			st.Actions.OnSelectionChange(next)
		}

	case ui.PointerRelease, ui.PointerCancel:
		st.dragActive = false
		st.dragMoving = false
	}
}

/**
 * ScrollCaptureView 构建滚动长截图透明叠加窗视图：
 * 含非阻塞选区参考轮廓、148px 实时拼接预览侧边条与底部 rounded-full 悬浮控制条。
 * @param st 滚动长截图响应式 UI 状态。
 * @returns 符合 MyGo 单次构建规范的视图函数。
 */
func ScrollCaptureView(st *ScrollCaptureUIState) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		// 预览条的位置与控制条宽度无关。
		stripMemo := ui.NewMemo(func() window.Rect {
			return st.computeHUDLayout(st.LocalSelectionRectReactive(), 0).PreviewStrip
		})
		type hudKey struct {
			layout window.ScrollHUDLayout
			active bool
		}
		ui.Watch(func() hudKey {
			return hudKey{st.hudLayout.Get(), st.State.Get() != domain.ScrollCaptureStateIdle}
		}, func(cur, _ hudKey) {
			if cur.active && st.Actions.OnHUDLayout != nil {
				st.Actions.OnHUDLayout(cur.layout)
			}
		})

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Position(s.Relative),
				s.Width(s.Fill),
				s.Height(s.Fill),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				// Esc 立即停止并取消滚动长截图。
				ui.Shortcut(0, ui.KeyEscape, func() {
					st.Cancel()
				})

				// 选区框选与参考轮廓层：Idle 态接收鼠标拖拽框选或平移，进入滚动采集态后自动 PassThrough 穿透。
				var frameEl ui.Element
				type frameRedrawKey struct {
					sel     domain.Rect
					state   domain.ScrollCaptureState
					themeID string
				}
				ui.Watch(func() frameRedrawKey {
					return frameRedrawKey{
						sel:     st.Selection.Get(),
						state:   st.State.Get(),
						themeID: st.Theme.Get().ID,
					}
				}, func(_, _ frameRedrawKey) {
					if frameEl.Valid() {
						frameEl.Repaint()
					}
				})
				frameEl = ui.Box().
					Label(locales.ToolsScrollCanvasLabel).
					PassThrough(func() bool {
						return st.State.Get() != domain.ScrollCaptureStateIdle
					}).
					OnPointer(func(ev ui.PointerEvent) {
						st.handleIdleSelectionPointer(ev)
					}).
					Style(
						s.Position(s.Absolute),
						s.Insets(0),
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Cursor(func() s.CursorShape {
							if st.State.Get() == domain.ScrollCaptureStateIdle {
								return s.CursorCrosshair
							}
							return s.CursorDefault
						}),
					).
					Draw(func(p *ui.Painter, full ui.Rect) {
						t := st.Theme.Peek()
						sel := st.Selection.Peek()
						sr := ui.Rect{
							X: float32(sel.X - st.DisplayBounds.X),
							Y: float32(sel.Y - st.DisplayBounds.Y),
							W: float32(sel.Width),
							H: float32(sel.Height),
						}
						if st.State.Peek() == domain.ScrollCaptureStateIdle {
							paintOutsideScrim(p, full, sr, s.RGBA(12, 14, 18, 0.28))
							if sr.W > 2 && sr.H > 2 {
								paintSelectionSizeBadge(p, sr, sel, full, t)
							}
						}
						if sr.W > 2 && sr.H > 2 {
							p.Border(sr, t.AccentSwatch.WithAlpha(0.88).ToStyleColor(), 1.5, 4)
						}
					})

				// 右侧/左侧 148px 实时拼接预览侧边条。
				scrollPreviewSideStrip(st, stripMemo)

				// 底部/顶部 rounded-full 无边框毛玻璃悬浮控制条。
				scrollFloatingControlBar(st)
			})
	}
}

/**
 * scrollPreviewSideStrip 渲染 148px 宽的无边框毛玻璃实时拼接预览侧边条。
 */
func scrollPreviewSideStrip(st *ScrollCaptureUIState, stripMemo *ui.Memo[window.Rect]) {
	ui.Column().
		Label(locales.ToolsScrollPreviewLabel).
		Style(
			s.Dynamic(func() s.Attr {
				t := st.Theme.Get()
				rect := stripMemo.Get()
				return s.Of(
					s.Position(s.Absolute),
					s.Left(s.Length(rect.X)),
					s.Top(s.Length(rect.Y)),
					s.Width(s.Length(rect.Width)),
					s.Height(s.Length(rect.Height)),
					s.Background(t.PanelGlass.WithAlpha(0.92).ToStyleColor()),
					s.Radius(t.Radius.LG),
					s.Padding(10),
					s.Gap(8),
					s.Overflow(s.Clip),
				)
			}),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			// 顶部等宽累计高度与帧数统计（中点分隔）。
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(2)).
				Children(func() {
					ui.Text(locales.ToolsLivePreview).Style(
						sansFontAttr(),
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					ui.Text(func() string {
						return locales.ToolsScrollStats(st.TotalHeight.Get(), st.FrameCount.Get())
					}).Style(
						monoFontAttr(),
						s.FontSize(10.5),
						s.FontWeight(s.Medium),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
				})

			// 中部可滚动实时拼接缩略图容器。
			ui.ScrollView().
				Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.Radius(10),
					s.Padding(6),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Show(func() bool {
						return st.PreviewBitmap.Get() != nil
					}, func() {
						ui.Image(func() ui.ImageSource {
							return st.PreviewBitmap.Get()
						}).
							Fit(ui.Contain).
							Style(
								s.Width(s.Fill),
								s.Radius(6),
							)
					}, func() {
						ui.Column().
							Style(
								s.Width(s.Fill),
								s.MinHeight(110),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Gap(4),
							).
							Children(func() {
								renderSVGIcon(IconUnfoldMore, 18, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA {
									return t.TextSubtle
								}))
								ui.Text(locales.ToolsScrollWaiting).Style(
									sansFontAttr(),
									s.FontSize(10.5),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
								)
							})
					})
				})

			// 底部状态微提示：精准呈现帧中断回滚提示、手动滚动降级提示或当前状态。
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Padding(6, 8),
					s.Radius(8),
					s.Background(func() s.Color {
						t := st.Theme.Get()
						if st.State.Get() == domain.ScrollCaptureStateGapWarning {
							return t.DiffDelBg.ToStyleColor()
						}
						return t.InsetBg.ToStyleColor()
					}),
				).
				Children(func() {
					ui.Text(func() string {
						cur := st.State.Get()
						if warn := strings.TrimSpace(st.WarningMessage.Get()); warn != "" {
							return warn
						}
						switch cur {
						case domain.ScrollCaptureStateGapWarning:
							return locales.ToolsScrollGap()
						case domain.ScrollCaptureStateManualRunning:
							return locales.ToolsScrollManual()
						case domain.ScrollCaptureStatePaused:
							return locales.ToolsScrollPaused()
						case domain.ScrollCaptureStateAutoRunning:
							return locales.ToolsScrollAuto()
						case domain.ScrollCaptureStateCompleted:
							return locales.ToolsScrollCompleted()
						default:
							return locales.ToolsScrollReady()
						}
					}).Style(
						sansFontAttr(),
						s.FontSize(10.5),
						s.FontWeight(s.Medium),
						s.LineHeight(1.35),
						s.TextColor(func() s.Color {
							t := st.Theme.Get()
							switch st.State.Get() {
							case domain.ScrollCaptureStateGapWarning:
								return t.StatusDanger.ToStyleColor()
							case domain.ScrollCaptureStateManualRunning:
								return t.AccentText.ToStyleColor()
							case domain.ScrollCaptureStateAutoRunning, domain.ScrollCaptureStateCompleted:
								return t.StatusSuccess.ToStyleColor()
							default:
								return t.TextSecondary.ToStyleColor()
							}
						}),
					)
				})
		})
}

/** scrollBarPlacer 按控制条内容的实测宽度定位，并把采用的布局写入 hudLayout。 */
type scrollBarPlacer struct {
	st  *ScrollCaptureUIState
	bar ui.Element
}

/** ContentSize 返回零，容器本身铺满屏幕，不由内容决定尺寸。 */
func (p *scrollBarPlacer) ContentSize() (float32, float32) { return 0, 0 }

/** Place 测量控制条并摆放到选区外缘。 */
func (p *scrollBarPlacer) Place(w, _ float32) {
	barW, _ := p.bar.MeasureWithin(w, 1e30)
	layout := p.st.computeHUDLayout(p.st.LocalSelectionRect(), int(math.Ceil(float64(barW))))
	rect := layout.ControlBar
	p.bar.Place(float32(rect.X), float32(rect.Y), float32(rect.Width), float32(rect.Height))
	p.st.hudLayout.Set(layout)
}

/**
 * scrollFloatingControlBar 渲染底部无边框毛玻璃 rounded-full 悬浮控制条。
 */
func scrollFloatingControlBar(st *ScrollCaptureUIState) {
	placer := &scrollBarPlacer{st: st}
	layer := ui.Box().
		PassThrough(true).
		Style(s.Position(s.Absolute), s.Insets(0), s.Width(s.Fill), s.Height(s.Fill)).
		Placer(placer)
	ui.Watch(st.Selection.Get, func(_, _ domain.Rect) { layer.Relayout() })
	layer.Children(func() { placer.bar = scrollControlBar(st) })
}

func scrollControlBar(st *ScrollCaptureUIState) ui.Element {
	return ui.Row().
		Label(locales.ToolsScrollBarLabel).
		Style(
			s.Dynamic(func() s.Attr {
				t := st.Theme.Get()
				return s.Of(
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(6, 14),
					s.Radius(9999),
					s.Gap(6),
					s.Background(t.CapsuleGlass.WithAlpha(0.94).ToStyleColor()),
				)
			}),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			ui.Show(func() bool {
				return st.State.Get() == domain.ScrollCaptureStateIdle
			}, func() {
				scrollControlButton(st, IconPlay, locales.ToolsScrollStart, true, func() {
					st.Start()
				})
				scrollControlDot(st)
				scrollControlButton(st, IconClose, locales.CommonCancel, false, func() {
					st.Cancel()
				})
			}, func() {
				// 暂停 / 继续滚动切换（仅在采集运行、暂停或中断态展示，完成态自动隐藏）。
				ui.Show(func() bool {
					return st.State.Get() != domain.ScrollCaptureStateCompleted
				}, func() {
					ui.Row().
						Style(s.Align(s.Center), s.Gap(6)).
						Children(func() {
							ui.Show(func() bool {
								return st.State.Get() == domain.ScrollCaptureStatePaused
							}, func() {
								scrollControlButton(st, IconPlay, locales.ToolsScrollResume, false, func() {
									st.TogglePause()
								})
							}, func() {
								scrollControlButton(st, IconPause, locales.ToolsScrollPause, false, func() {
									st.TogglePause()
								})
							})
							scrollControlDot(st)
						})
				})

				scrollControlButton(st, IconCopy, locales.ToolsScrollFinishCopy, true, func() {
					st.FinishCopy()
				})

				scrollControlButton(st, nil, locales.ToolsScrollSavePNG, false, func() {
					st.SavePNG()
				})

				scrollControlDot(st)

				scrollControlButton(st, IconClose, locales.CommonCancel, false, func() {
					st.Cancel()
				})
			})
		})
}

func scrollControlButton[V ui.StringValue](st *ScrollCaptureUIState, icon *ui.SVG, label V, primary bool, onClick func()) {
	colorFn := func() s.Color {
		t := st.Theme.Get()
		if primary {
			return t.AccentText.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}

	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(5, 10),
			s.Radius(9999),
			s.Gap(5),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if primary {
					return t.FocusedCardBg.ToStyleColor()
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			if icon != nil {
				renderSVGIcon(icon, 14, colorFn)
			}
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if primary {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(colorFn),
			)
		})
}

func scrollControlDot(st *ScrollCaptureUIState) {
	ui.Text(theme.MetaSeparator).Style(
		s.FontSize(11),
		s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
	)
}
