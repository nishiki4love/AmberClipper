/**
 * @file internal/ui/queue_capsule.go
 * @description 边缘悬浮顺序粘贴队列胶囊视图（F-09）。
 * 支持收起态窄胶囊（队首摘要、剩余计数、快捷暂停/撤销/展开）与展开态悬浮队列卡
 * （FIFO/LIFO 切换、附加无/Tab/↵、自动入队开关、基于 ui.List.Reorder + ui.MoveItems 的拖拽重排、
 * 单条移除、暂停继续、撤销出队、全部合并粘贴与清空），严格遵循 DESIGN.md 无边框毛玻璃规范。
 */
package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * QueueOrderMode 表示顺序粘贴队列的出队方向（顺序先进先出或倒序后进先出）。
 */
type QueueOrderMode string

const (
	/** QueueOrderFIFO 表示顺序出队（先进先出）。 */
	QueueOrderFIFO QueueOrderMode = "fifo"
	/** QueueOrderLIFO 表示倒序出队（后进先出）。 */
	QueueOrderLIFO QueueOrderMode = "lifo"
)

/**
 * QueueSuffixKey 表示每次出队粘贴后自动附加的键盘按键（适配表格与表单连续填写）。
 */
type QueueSuffixKey string

const (
	/** QueueSuffixNone 表示粘贴后不附加按键。 */
	QueueSuffixNone QueueSuffixKey = "none"
	/** QueueSuffixTab 表示粘贴后自动发送 Tab 键跳转下一单元格。 */
	QueueSuffixTab QueueSuffixKey = "tab"
	/** QueueSuffixEnter 表示粘贴后自动发送回车键换行或提交。 */
	QueueSuffixEnter QueueSuffixKey = "enter"
)

/**
 * QueueCapsuleEntry 为顺序粘贴队列胶囊中的单条展示项（与底层存储模型解耦，便于跨波次独立编译与测试）。
 */
type QueueCapsuleEntry struct {
	/** ID 为队列项稳定唯一标识，用作 ui.List 行 key。 */
	ID int64
	/** Title 为条目简短标题。 */
	Title string
	/** Preview 为单行截断预览文本。 */
	Preview string
	/** PayloadType 为内容类型标签（如「文本」「图片」「链接」）。 */
	PayloadType string
}

/**
 * QueueCapsuleActions 定义顺序粘贴队列悬浮胶囊向队列领域服务与窗口控制器抛出的回调集合。
 */
type QueueCapsuleActions struct {
	/** OnToggleExpand 切换收起态与展开态时触发（通知窗口控制器调整 320×44 / 336×400 尺寸）。 */
	OnToggleExpand func(expanded bool)
	/** OnPasteNext 点击「粘贴下一项」触发队列出队并粘贴队首元素时触发。 */
	OnPasteNext func()
	/** OnTogglePause 切换暂停/继续出队状态时触发。 */
	OnTogglePause func(paused bool)
	/** OnUndoDequeue 点击「撤销出队」恢复上一次出队项时触发。 */
	OnUndoDequeue func()
	/** OnMergePaste 点击「合并粘贴」将队列全部条目合并输出时触发。 */
	OnMergePaste func()
	/** OnClearAll 点击「清空」清空全部队列项时触发。 */
	OnClearAll func()
	/** OnRemoveItem 点击单行移除按钮时触发。 */
	OnRemoveItem func(id int64)
	/** OnReorder 通过拖拽排序改变队列顺序后触发，传入新顺序下的完整 ID 切片。 */
	OnReorder func(orderedIDs []int64)
	/** OnOrderChange 切换 FIFO / LIFO 出队方向时触发。 */
	OnOrderChange func(order QueueOrderMode)
	/** OnSuffixChange 切换出队后附加按键（无 / Tab / ↵）时触发。 */
	OnSuffixChange func(suffix QueueSuffixKey)
	/** OnToggleAutoEnqueue 切换「自动入队」连续收录开关时触发。 */
	OnToggleAutoEnqueue func(enabled bool)
	/** OnCountChange 队列剩余条数变化时触发，便于实时联动主面板底栏 QueueCount。 */
	OnCountChange func(count int)
}

/**
 * QueueCapsuleState 持有顺序粘贴队列悬浮胶囊的全部响应式信号状态。
 */
type QueueCapsuleState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Items 为当前待出队条目切片（有序）。 */
	Items *ui.Signal[[]QueueCapsuleEntry]
	/** Expanded 控制胶囊处于收起态（false）或展开列表态（true）。 */
	Expanded *ui.Signal[bool]
	/** Paused 指示队列是否处于暂停出队状态。 */
	Paused *ui.Signal[bool]
	/** Order 为当前出队方向（fifo / lifo）。 */
	Order *ui.Signal[QueueOrderMode]
	/** SuffixKey 为出队后自动附加按键（none / tab / enter）。 */
	SuffixKey *ui.Signal[QueueSuffixKey]
	/** AutoEnqueue 控制是否自动将新复制内容连续加入队列。 */
	AutoEnqueue *ui.Signal[bool]
	/** CanUndo 指示是否存在可撤销的最近一次出队记录。 */
	CanUndo *ui.Signal[bool]
	/** ToastMessage 保存轻量操作反馈文案。 */
	ToastMessage *ui.Signal[string]
	/** Actions 为队列业务与窗口联动回调集合。 */
	Actions QueueCapsuleActions
}

/**
 * NewQueueCapsuleState 初始化顺序粘贴队列悬浮胶囊状态模型。
 * @param th 语义主题信号（nil 时回退暖玉琥珀）。
 * @param actions 队列交互回调集合。
 * @returns 初始化完成的 QueueCapsuleState 指针。
 */
func NewQueueCapsuleState(th *ui.Signal[theme.Theme], actions QueueCapsuleActions) *QueueCapsuleState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &QueueCapsuleState{
		Theme:        th,
		Items:        ui.NewSignalFunc([]QueueCapsuleEntry{}, nil),
		Expanded:     ui.NewSignal(false),
		Paused:       ui.NewSignal(false),
		Order:        ui.NewSignal(QueueOrderFIFO),
		SuffixKey:    ui.NewSignal(QueueSuffixNone),
		AutoEnqueue:  ui.NewSignal(false),
		CanUndo:      ui.NewSignal(false),
		ToastMessage: ui.NewSignal(""),
		Actions:      actions,
	}
}

/**
 * SetItems 拷贝并更新队列条目切片，同时回调 OnCountChange 联动底栏 QueueCount。
 * @param items 最新的队列条目列表。
 */
func (st *QueueCapsuleState) SetItems(items []QueueCapsuleEntry) {
	copied := slices.Clone(items)
	if copied == nil {
		copied = []QueueCapsuleEntry{}
	}
	st.Items.Set(copied)
	if st.Actions.OnCountChange != nil {
		st.Actions.OnCountChange(len(copied))
	}
}

/**
 * SetExpanded 切换胶囊收起或展开状态并通知窗口控制器同步调整窗口尺寸。
 * @param expanded true 为展开，false 为收起。
 */
func (st *QueueCapsuleState) SetExpanded(expanded bool) {
	st.Expanded.Set(expanded)
	if st.Actions.OnToggleExpand != nil {
		st.Actions.OnToggleExpand(expanded)
	}
}

/**
 * ToggleExpanded 反转胶囊展开状态。
 */
func (st *QueueCapsuleState) ToggleExpanded() {
	st.SetExpanded(!st.Expanded.Peek())
}

/**
 * TogglePaused 切换顺序队列暂停与继续状态。
 */
func (st *QueueCapsuleState) TogglePaused() {
	next := !st.Paused.Peek()
	st.Paused.Set(next)
	if st.Actions.OnTogglePause != nil {
		st.Actions.OnTogglePause(next)
	}
	if next {
		st.ToastMessage.Set(locales.ToolsQueuePausedDone())
	} else {
		st.ToastMessage.Set(locales.ToolsQueueResumedDone())
	}
}

/**
 * SetOrder 切换出队顺序（顺序 FIFO / 倒序 LIFO）。
 * @param order 目标出队顺序。
 */
func (st *QueueCapsuleState) SetOrder(order QueueOrderMode) {
	if order != QueueOrderLIFO {
		order = QueueOrderFIFO
	}
	st.Order.Set(order)
	if st.Actions.OnOrderChange != nil {
		st.Actions.OnOrderChange(order)
	}
}

/**
 * SetSuffixKey 设置出队粘贴后自动附加按键（无 / Tab / ↵）。
 * @param suffix 目标附加按键枚举。
 */
func (st *QueueCapsuleState) SetSuffixKey(suffix QueueSuffixKey) {
	switch suffix {
	case QueueSuffixTab, QueueSuffixEnter:
	default:
		suffix = QueueSuffixNone
	}
	st.SuffixKey.Set(suffix)
	if st.Actions.OnSuffixChange != nil {
		st.Actions.OnSuffixChange(suffix)
	}
}

/**
 * ToggleAutoEnqueue 切换「自动入队」连续收录开关。
 */
func (st *QueueCapsuleState) ToggleAutoEnqueue() {
	next := !st.AutoEnqueue.Peek()
	st.AutoEnqueue.Set(next)
	if st.Actions.OnToggleAutoEnqueue != nil {
		st.Actions.OnToggleAutoEnqueue(next)
	}
}

/**
 * RemoveItem 移除指定 ID 的队列项并同步通知外部服务与计数联动。
 * @param id 待移除队列项 ID。
 */
func (st *QueueCapsuleState) RemoveItem(id int64) {
	cur := st.Items.Peek()
	next := make([]QueueCapsuleEntry, 0, len(cur))
	for _, it := range cur {
		if it.ID != id {
			next = append(next, it)
		}
	}
	st.SetItems(next)
	if st.Actions.OnRemoveItem != nil {
		st.Actions.OnRemoveItem(id)
	}
}

/**
 * ReorderByRows 使用 MyGo 原生 ui.MoveItems 按拖拽行索引与目标位置重排队列并派发 OnReorder。
 * @param rows 被拖拽行索引切片。
 * @param to 插入目标行索引。
 */
func (st *QueueCapsuleState) ReorderByRows(rows []int, to int) {
	moved := ui.MoveItems(st.Items.Peek(), rows, to)
	st.Items.Set(moved)
	if st.Actions.OnReorder != nil {
		ids := make([]int64, len(moved))
		for i, it := range moved {
			ids[i] = it.ID
		}
		st.Actions.OnReorder(ids)
	}
}

/**
 * TriggerPasteNext 触发队列出队并粘贴下一项（队列为空或暂停时不执行）。
 */
func (st *QueueCapsuleState) TriggerPasteNext() {
	if len(st.Items.Peek()) == 0 || st.Paused.Peek() {
		return
	}
	if st.Actions.OnPasteNext != nil {
		st.Actions.OnPasteNext()
	}
	st.ToastMessage.Set(locales.ToolsQueuePastedNext())
}

/**
 * TriggerUndoDequeue 触发撤销上一次出队。
 */
func (st *QueueCapsuleState) TriggerUndoDequeue() {
	if !st.CanUndo.Peek() {
		return
	}
	if st.Actions.OnUndoDequeue != nil {
		st.Actions.OnUndoDequeue()
	}
	st.ToastMessage.Set(locales.ToolsQueueUndone())
}

/**
 * TriggerMergePaste 触发队列全部条目合并粘贴。
 */
func (st *QueueCapsuleState) TriggerMergePaste() {
	if len(st.Items.Peek()) == 0 {
		return
	}
	if st.Actions.OnMergePaste != nil {
		st.Actions.OnMergePaste()
	}
	st.ToastMessage.Set(locales.ToolsQueueMerged())
}

/**
 * TriggerClearAll 清空队列全部待粘贴项并同步归零计数。
 */
func (st *QueueCapsuleState) TriggerClearAll() {
	st.SetItems([]QueueCapsuleEntry{})
	if st.Actions.OnClearAll != nil {
		st.Actions.OnClearAll()
	}
	st.ToastMessage.Set(locales.ToolsQueueCleared())
}

/**
 * QueueCapsuleView 构建边缘悬浮顺序粘贴队列胶囊的完整 MyGo 原生视图。
 * 严格遵循单次构建与无边框毛玻璃设计规范，在收起态与展开态之间平滑切换。
 * @param st 队列胶囊响应式状态模型。
 * @returns 供独立 Panel 窗口或 ui.NewTester 使用的视图构造函数。
 */
func QueueCapsuleView(st *QueueCapsuleState) func() {
	return func() {
		onLanguageSwitch(func() { st.ToastMessage.Set("") })
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))

		ui.Themed(func() *ui.Theme {
			return st.Theme.Get().ToUITheme()
		}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				ui.Show(st.Expanded, func() {
					queueCapsuleExpandedCard(st)
				}, func() {
					queueCapsuleCollapsedPill(st)
				})
			})
	}
}

/**
 * queueCapsuleCollapsedPill 渲染收起态单行窄毛玻璃胶囊（320×44）：
 * 左侧拖拽区显示队列图标、队首摘要与剩余计数，右侧提供快捷暂停/继续、撤销出队与展开按钮。
 */
func queueCapsuleCollapsedPill(st *QueueCapsuleState) {
	ui.Row().
		Label(locales.ToolsQueuePillLabel).
		Style(
			s.Dynamic(func() s.Attr {
				t := st.Theme.Get()
				return s.Of(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Padding(6, 12),
					s.Radius(9999),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.Background(t.CapsuleGlass.WithAlpha(0.94).ToStyleColor()),
				)
			}),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			// 左侧可拖拽摘要区：图标 + 队首条目摘要 + 等宽剩余计数。
			ui.Row().
				DragWindow().
				Style(s.Grow(1), s.Align(s.Center), s.Gap(8), s.Overflow(s.Clip)).
				Children(func() {
					renderSVGIcon(IconQueue, 15, func() s.Color {
						t := st.Theme.Get()
						if st.Paused.Get() {
							return t.TextSubtle.ToStyleColor()
						}
						return t.AccentText.ToStyleColor()
					})

					ui.Text(func() string {
						items := st.Items.Get()
						if len(items) == 0 {
							return locales.ToolsQueueEmptyShort()
						}
						head := items[0]
						if st.Order.Get() == QueueOrderLIFO {
							head = items[len(items)-1]
						}
						txt := strings.TrimSpace(head.Preview)
						if txt == "" {
							txt = strings.TrimSpace(head.Title)
						}
						if txt == "" {
							txt = locales.ToolsQueuePendingItem()
						}
						return truncateRunes(txt, 18)
					}).Style(
						sansFontAttr(),
						s.FontSize(12),
						s.FontWeight(s.Medium),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.Grow(1),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)

					ui.Text(func() string {
						cnt := len(st.Items.Get())
						if st.Paused.Get() {
							return locales.ToolsQueuePausedCount(cnt)
						}
						return locales.ToolsQueueCount(cnt)
					}).Style(
						monoFontAttr(),
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.Shrink(0),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
					)
				})

			// 右侧快捷微图标按钮组：粘贴下一项、暂停/继续、撤销出队、展开。
			ui.Row().
				Style(s.Align(s.Center), s.Shrink(0), s.Gap(2)).
				Children(func() {
					queueIconBtn(st, IconChevronRight, locales.ToolsQueueNext, true, func() bool {
						return len(st.Items.Get()) == 0 || st.Paused.Get()
					}, func() {
						st.TriggerPasteNext()
					})

					ui.Show(st.Paused, func() {
						queueIconBtn(st, IconPlay, locales.ToolsQueueResume, false, nil, func() { st.TogglePaused() })
					}, func() {
						queueIconBtn(st, IconPause, locales.ToolsQueuePause, false, nil, func() { st.TogglePaused() })
					})

					queueIconBtn(st, IconUndo, locales.ToolsQueueUndo, false, func() bool {
						return !st.CanUndo.Get()
					}, func() {
						st.TriggerUndoDequeue()
					})

					queueIconBtn(st, IconChevronUp, locales.ToolsQueueExpand, false, nil, func() {
						st.SetExpanded(true)
					})
				})
		})
}

/**
 * queueCapsuleExpandedCard 渲染展开态悬浮队列管理卡（336×400）：
 * 顶部拖拽标题栏、出队策略与附加按键配置条、可拖拽排序虚拟化列表及底部批量控制条。
 */
func queueCapsuleExpandedCard(st *QueueCapsuleState) {
	ui.Column().
		Label(locales.ToolsQueuePanelLabel).
		Style(
			s.Dynamic(func() s.Attr {
				t := st.Theme.Get()
				return s.Of(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Padding(14),
					s.Radius(t.Radius.XL),
					s.Gap(10),
					s.Overflow(s.Clip),
					s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
				)
			}),
			bindSignalShadow(st.Theme),
		).
		Children(func() {
			// 1. 顶部标题与收起按钮（支持拖拽移动胶囊）。
			ui.Row().
				DragWindow().
				Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).
				Children(func() {
					ui.Row().
						Style(s.Align(s.Center), s.Gap(6)).
						Children(func() {
							renderSVGIcon(IconQueue, 15, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
							ui.Text(func() string {
								return locales.ToolsQueueTitle(len(st.Items.Get()))
							}).Style(
								sansFontAttr(),
								s.FontSize(13),
								s.FontWeight(s.Semibold),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
							)
						})

					queueIconBtn(st, IconChevronDown, locales.ToolsQueueCollapse, false, nil, func() {
						st.SetExpanded(false)
					})
				})

			// 2. 无边框配置微条：FIFO / LIFO、附加按键 无 / Tab / ↵、自动入队开关。
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Padding(8, 10),
					s.Radius(10),
					s.Gap(6),
					s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.InsetBg })),
				).
				Children(func() {
					ui.Row().
						Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(4)).
						Children(func() {
							ui.Row().
								Style(s.Align(s.Center), s.Gap(4)).
								Children(func() {
									queueOptionPill(st, locales.ToolsQueueFIFO, func() bool {
										return st.Order.Get() == QueueOrderFIFO
									}, func() { st.SetOrder(QueueOrderFIFO) })
									queueOptionPill(st, locales.ToolsQueueLIFO, func() bool {
										return st.Order.Get() == QueueOrderLIFO
									}, func() { st.SetOrder(QueueOrderLIFO) })
								})

							queueOptionPill(st, locales.ToolsQueueAutoAdd, func() bool {
								return st.AutoEnqueue.Get()
							}, func() { st.ToggleAutoEnqueue() })
						})

					ui.Row().
						Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).
						Children(func() {
							ui.Text(locales.ToolsQueueSuffix).Style(
								sansFontAttr(),
								s.FontSize(10.5),
								s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
							)
							queueOptionPill(st, locales.ToolsQueueSuffixNone, func() bool {
								return st.SuffixKey.Get() == QueueSuffixNone
							}, func() { st.SetSuffixKey(QueueSuffixNone) })
							queueOptionPill(st, "Tab", func() bool {
								return st.SuffixKey.Get() == QueueSuffixTab
							}, func() { st.SetSuffixKey(QueueSuffixTab) })
							queueOptionPill(st, locales.ToolsQueueSuffixEnter, func() bool {
								return st.SuffixKey.Get() == QueueSuffixEnter
							}, func() { st.SetSuffixKey(QueueSuffixEnter) })
						})
				})

			// 3. 可拖拽排序虚拟化队列条目列表（ui.List.Reorder + ui.MoveItems）。
			ui.Box().
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(140)).
				Children(func() {
					ui.Show(func() bool {
						return len(st.Items.Get()) == 0
					}, func() {
						ui.Column().
							Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).
							Children(func() {
								ui.Text(locales.ToolsQueueEmpty).Style(
									sansFontAttr(),
									s.FontSize(12.5),
									s.FontWeight(s.Medium),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
								)
								ui.Text(locales.ToolsQueueEmptyHint).Style(
									sansFontAttr(),
									s.FontSize(11),
									s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
								)
							})
					}, func() {
						ui.List(st.Items, func(e QueueCapsuleEntry) int64 { return e.ID }, func(entry QueueCapsuleEntry, r ui.ListRow) {
							item := entry
							r.Element().DragStartDistance(4)
							ui.Box().
								Style(s.Width(s.Fill), s.Padding(0, 0, 6, 0)).
								Children(func() {
									ui.Row().
										Label(func() string { return locales.ToolsQueueItemLabel(strconv.FormatInt(item.ID, 10)) }).
										Style(
											s.Width(s.Fill),
											s.Padding(7, 10),
											s.Radius(10),
											s.Align(s.Center),
											s.Justify(s.SpaceBetween),
											s.Gap(8),
											s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
											s.Hover(s.Background(s.Palette.SurfaceHover)),
										).
										Children(func() {
											renderSVGIcon(IconDragHandle, 14, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle }))
											ui.Text(func() string {
												return fmt.Sprintf("%d", r.Index()+1)
											}).Style(
												monoFontAttr(),
												s.FontSize(11),
												s.FontWeight(s.Semibold),
												s.Width(18),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
											)
											ui.Text(func() string { return queueEntryLabel(item) }).Style(
												sansFontAttr(),
												s.FontSize(12),
												s.SingleLine(true),
												s.Ellipsis("…"),
												s.Grow(1),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
											)
											queueIconBtn(st, IconClose, func() string { return locales.ToolsQueueRemoveLabel(strconv.FormatInt(item.ID, 10)) }, false, nil, func() {
												st.RemoveItem(item.ID)
											})
										})
								})
						}).
							RowLabel(func(e QueueCapsuleEntry) string { return queueEntryLabel(e) }).
							Reorder(func(rows []int, to int) {
								st.ReorderByRows(rows, to)
							}).
							Style(s.Width(s.Fill), s.Height(s.Fill))
					})
				})

			// 4. 底部控制区：首行为粘贴出队主动作，次行为队列暂停/撤销/清空管理。
			ui.Column().
				Style(s.Width(s.Fill), s.Gap(6)).
				Children(func() {
					ui.Row().
						Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).
						Children(func() {
							queueFooterBtn(st, locales.ToolsQueueNext, true, false, func() bool {
								return len(st.Items.Get()) == 0 || st.Paused.Get()
							}, func() { st.TriggerPasteNext() })

							queueFooterBtn(st, locales.ToolsQueueMergePaste, false, false, func() bool {
								return len(st.Items.Get()) == 0
							}, func() { st.TriggerMergePaste() })
						})

					ui.Row().
						Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(4)).
						Children(func() {
							ui.Row().
								Style(s.Align(s.Center), s.Gap(4)).
								Children(func() {
									ui.Show(st.Paused, func() {
										queueFooterBtn(st, locales.CommonContinue, false, false, nil, func() { st.TogglePaused() })
									}, func() {
										queueFooterBtn(st, locales.CommonPause, false, false, nil, func() { st.TogglePaused() })
									})
									queueFooterBtn(st, locales.ToolsQueueUndo, false, false, func() bool {
										return !st.CanUndo.Get()
									}, func() { st.TriggerUndoDequeue() })
								})

							queueFooterBtn(st, locales.CommonClear, false, true, func() bool {
								return len(st.Items.Get()) == 0
							}, func() { st.TriggerClearAll() })
						})
				})
		})
}

func queueEntryLabel(e QueueCapsuleEntry) string {
	if p := strings.TrimSpace(e.Preview); p != "" {
		return truncateRunes(p, 26)
	}
	if t := strings.TrimSpace(e.Title); t != "" {
		return truncateRunes(t, 26)
	}
	return locales.ToolsQueueUntitled()
}

func queueOptionPill[V ui.StringValue](st *QueueCapsuleState, text V, active func() bool, onClick func()) {
	ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(3, 8),
			s.Radius(8),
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
				s.FontSize(11),
				s.FontWeight(func() s.Weight {
					if active != nil && active() {
						return s.Semibold
					}
					return s.Regular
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

func queueIconBtn[V ui.StringValue](st *QueueCapsuleState, icon *ui.SVG, label V, accent bool, disabled func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Width(26),
			s.Height(26),
			s.Radius(13),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			renderSVGIcon(icon, 14, func() s.Color {
				t := st.Theme.Get()
				if disabled != nil && disabled() {
					return t.TextSubtle.WithAlpha(0.55).ToStyleColor()
				}
				if accent {
					return t.AccentText.ToStyleColor()
				}
				return t.TextSecondary.ToStyleColor()
			})
		})
	if disabled != nil {
		btn.Disabled(disabled)
	}
}

func queueFooterBtn[V ui.StringValue](st *QueueCapsuleState, text V, accent, danger bool, disabled func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Label(text).
		OnClick(onClick).
		Style(
			s.Padding(5, 9),
			s.Radius(8),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
				if disabled != nil && disabled() {
					return s.Transparent
				}
				if danger {
					return t.DiffDelBg.ToStyleColor()
				}
				if accent {
					return t.FocusedCardBg.ToStyleColor()
				}
				return t.InsetBg.ToStyleColor()
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(text).Style(
				sansFontAttr(),
				s.FontSize(11.5),
				s.FontWeight(func() s.Weight {
					if accent || danger {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if disabled != nil && disabled() {
						return t.TextSubtle.WithAlpha(0.55).ToStyleColor()
					}
					if danger {
						return t.StatusDanger.ToStyleColor()
					}
					if accent {
						return t.AccentText.ToStyleColor()
					}
					return t.TextPrimary.ToStyleColor()
				}),
			)
		})
	if disabled != nil {
		btn.Disabled(disabled)
	}
}
