/**
 * @file internal/ui/trash_view.go
 * @description 24 小时轻量回收站浏览、恢复与彻底清空二次确认视图（F-07）。
 * 采用 MyGo 原生虚拟化列表 ui.List 承载回收站条目，遵循 DESIGN.md 无边框毛玻璃、中点分隔与四套语义主题规范。
 */
package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * TrashViewActions 定义 24 小时回收站视图向业务仓储层抛出的回调契约。
 */
type TrashViewActions struct {
	/** OnRestore 将单条软删除记录移出回收站恢复至剪贴板历史。 */
	OnRestore func(item domain.ClipItem)
	/** OnHardDelete 彻底物理删除单条记录及其磁盘媒体文件。 */
	OnHardDelete func(item domain.ClipItem)
	/** OnRestoreAll 将回收站内全部记录一键恢复至剪贴板历史。 */
	OnRestoreAll func()
	/** OnEmptyTrash 经二次确认后彻底清空回收站全部记录与磁盘媒体文件。 */
	OnEmptyTrash func()
	/** OnBack 返回主剪贴板历史视图（点击返回或按 Esc）。 */
	OnBack func()
}

/**
 * TrashViewState 持有 24 小时回收站视图的全部响应式状态与内置二次确认弹窗模型。
 */
type TrashViewState struct {
	/** Theme 为语义主题响应式信号。 */
	Theme *ui.Signal[theme.Theme]
	/** Items 为当前回收站软删除记录切片。 */
	Items *ui.Signal[[]domain.ClipItem]
	/** RetentionHours 为回收站自动清理保留时长（默认 24 小时）。 */
	RetentionHours *ui.Signal[int]
	/** Now 为用于计算剩余保留时间的基准时钟（支持单元测试注入确定性时间）。 */
	Now *ui.Signal[time.Time]
	/** ToastMessage 保存回收站操作轻提示文案。 */
	ToastMessage *ui.Signal[string]
	/** Confirm 为内置彻底清空与单条物理删除二次确认弹窗状态。 */
	Confirm *ConfirmDialogState
	/** Actions 为外部业务回调集合。 */
	Actions TrashViewActions
}

/**
 * NewTrashViewState 初始化 24 小时回收站状态模型。
 * @param th 语义主题信号（nil 时回退暖玉琥珀）。
 * @param actions 恢复、删除与返回回调集合。
 * @returns 初始化完成的 TrashViewState 指针。
 */
func NewTrashViewState(th *ui.Signal[theme.Theme], actions TrashViewActions) *TrashViewState {
	if th == nil {
		th = ui.NewSignal(theme.WarmJadeAmber)
	}
	return &TrashViewState{
		Theme:          th,
		Items:          ui.NewSignalFunc([]domain.ClipItem{}, nil),
		RetentionHours: ui.NewSignal(24),
		Now:            ui.NewSignal(time.Now()),
		ToastMessage:   ui.NewSignal(""),
		Confirm:        NewConfirmDialogState(th),
		Actions:        actions,
	}
}

/**
 * SetItems 拷贝并更新回收站条目列表。
 * @param items 最新的回收站记录切片。
 */
func (st *TrashViewState) SetItems(items []domain.ClipItem) {
	copied := slices.Clone(items)
	if copied == nil {
		copied = []domain.ClipItem{}
	}
	st.Items.Set(copied)
}

/**
 * trashItemTitle 返回回收站内的展示标题。回收站没有解锁入口，加密条目一律显示锁定文案。
 */
func trashItemTitle(item domain.ClipItem) string {
	if item.IsEncrypted {
		return locales.PanelItemLocked()
	}
	return displayItemTitle(item)
}

/**
 * RestoreItem 恢复单条记录并同步从当前列表移除。
 * @param item 待恢复的软删除记录。
 */
func (st *TrashViewState) RestoreItem(item domain.ClipItem) {
	st.removeLocalItem(item.ID)
	if st.Actions.OnRestore != nil {
		st.Actions.OnRestore(item)
	}
	st.ToastMessage.Set(locales.TrashRestored(trashItemTitle(item)))
}

/**
 * RequestHardDeleteItem 弹出二次确认后执行单条彻底物理删除。
 * @param item 待彻底删除的记录。
 */
func (st *TrashViewState) RequestHardDeleteItem(item domain.ClipItem) {
	target := item
	st.Confirm.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.TrashDeleteTitle(),
			Message:       locales.TrashDeleteMessage(trashItemTitle(target)),
			ConfirmLabel:  locales.TrashDeleteForever(),
			ConfirmDanger: true,
			CancelLabel:   locales.CommonCancel(),
			OnConfirm: func() {
				st.removeLocalItem(target.ID)
				if st.Actions.OnHardDelete != nil {
					st.Actions.OnHardDelete(target)
				}
				st.ToastMessage.Set(locales.TrashDeleted())
			},
		}
	})
}

/**
 * RestoreAll 一键恢复回收站全部记录。
 */
func (st *TrashViewState) RestoreAll() {
	count := len(st.Items.Peek())
	if count == 0 {
		return
	}
	st.Items.Set([]domain.ClipItem{})
	if st.Actions.OnRestoreAll != nil {
		st.Actions.OnRestoreAll()
	}
	st.ToastMessage.Set(locales.TrashRestoredAll(count))
}

/**
 * RequestEmptyTrash 弹出不可撤销二次确认弹窗，确认后彻底清空回收站。
 */
func (st *TrashViewState) RequestEmptyTrash() {
	count := len(st.Items.Peek())
	if count == 0 {
		return
	}
	st.Confirm.ShowLive(func() ConfirmDialogSpec {
		return ConfirmDialogSpec{
			Title:         locales.PanelEmptyTrashTitle(),
			Message:       locales.TrashEmptyMessage(count),
			ConfirmLabel:  locales.PanelEmptyTrashConfirm(),
			ConfirmDanger: true,
			CancelLabel:   locales.CommonCancel(),
			OnConfirm: func() {
				st.Items.Set([]domain.ClipItem{})
				if st.Actions.OnEmptyTrash != nil {
					st.Actions.OnEmptyTrash()
				}
				st.ToastMessage.Set(locales.PanelTrashEmptied())
			},
		}
	})
}

/**
 * Back 退出回收站视图返回主历史列表；若确认弹窗开启则优先关闭弹窗。
 */
func (st *TrashViewState) Back() {
	if st.Confirm.Open.Peek() {
		st.Confirm.Cancel()
		return
	}
	if st.Actions.OnBack != nil {
		st.Actions.OnBack()
	}
}

/**
 * FormatRemainingLabel 计算条目距到期物理清理的剩余时间文案。
 * @param item 回收站记录。
 * @param now 当前基准时间。
 * @param retentionHours 回收站保留小时数。
 * @returns 剩余保留时间展示文本。
 */
func FormatTrashRemaining(item domain.ClipItem, now time.Time, retentionHours int) string {
	if retentionHours <= 0 {
		retentionHours = 24
	}
	if item.DeletedAt == nil {
		return locales.TrashHoursLeft(retentionHours)
	}
	deadline := item.DeletedAt.Add(time.Duration(retentionHours) * time.Hour)
	rem := deadline.Sub(now)
	if rem <= 0 {
		return locales.TrashExpiring()
	}
	if rem >= time.Hour {
		return locales.TrashHoursLeft(int(math.Ceil(rem.Hours())))
	}
	return locales.TrashMinutesLeft(max(1, int(math.Ceil(rem.Minutes()))))
}

func (st *TrashViewState) removeLocalItem(id int64) {
	cur := st.Items.Peek()
	next := make([]domain.ClipItem, 0, len(cur))
	for _, it := range cur {
		if it.ID != id {
			next = append(next, it)
		}
	}
	st.Items.Set(next)
}

/**
 * TrashView 构建独立挂载的 24 小时回收站毛玻璃视图（可直接用于独立窗口或 ui.NewTester）。
 * @param st 回收站响应式状态模型。
 * @returns 符合 MyGo 单次构建规范的视图函数。
 */
func TrashView(st *TrashViewState) func() {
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
				s.Padding(12),
				sansFontAttr(),
				s.Background(s.Transparent),
			).
			Children(func() {
				ui.Shortcut(0, ui.KeyEscape, func() {
					st.Back()
				})

				ui.Column().
					Label(locales.TrashLabel).
					Style(
						s.Dynamic(func() s.Attr {
							t := st.Theme.Get()
							return s.Of(
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Background(t.PanelGlass.WithAlpha(0.95).ToStyleColor()),
								s.Radius(t.Radius.XL),
								s.Padding(20),
								s.Gap(14),
								s.Overflow(s.Clip),
							)
						}),
						bindSignalShadow(st.Theme),
					).
					Children(func() {
						RenderTrashContent(st)
					})

				ConfirmDialogOverlay(st.Confirm)
			})
	}
}

/**
 * RenderTrashContent 渲染可嵌入主面板或独立窗口的 24 小时回收站核心内容区域。
 * @param st 回收站响应式状态模型。
 */
func RenderTrashContent(st *TrashViewState) {
	// 顶部标题与批量操作行。
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
			s.Wrap(true),
		).
		Children(func() {
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8)).
				Children(func() {
					renderSVGIcon(IconTrash, 17, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText }))
					ui.Text(locales.TrashTitle).Style(
						sansFontAttr(),
						s.FontSize(16),
						s.FontWeight(s.Semibold),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					)
					trashMetaDot(st)
					ui.Text(func() string {
						return locales.TrashSummary(len(st.Items.Get()), st.RetentionHours.Get())
					}).Style(
						monoFontAttr(),
						s.FontSize(11.5),
						s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					)
				})

			ui.Row().
				Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
				Children(func() {
					ui.Show(func() bool {
						return len(st.Items.Get()) > 0
					}, func() {
						ui.Row().
							Style(s.Align(s.Center), s.Gap(6)).
							Children(func() {
								trashHeaderButton(st, IconRestore, locales.TrashRestoreAll, true, false, func() {
									st.RestoreAll()
								})
								trashHeaderButton(st, IconTrash, locales.TrashEmpty, false, true, func() {
									st.RequestEmptyTrash()
								})
								trashMetaDot(st)
							})
					})

					trashHeaderButton(st, IconChevronLeft, locales.TrashBack, false, false, func() {
						st.Back()
					})
				})
		})

	// 轻量反馈提示条。
	ui.Show(func() bool {
		return strings.TrimSpace(st.ToastMessage.Get()) != ""
	}, func() {
		ui.Row().
			Style(
				s.Width(s.Fill),
				s.Padding(6, 12),
				s.Radius(10),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
			).
			Children(func() {
				ui.Text(st.ToastMessage).Style(
					sansFontAttr(),
					s.FontSize(12),
					s.FontWeight(s.Medium),
					s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.AccentText })),
				)
			})
	})

	// 主体列表区：使用 MyGo 虚拟化 ui.List，受外层有界容器约束。
	ui.Box().
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(180)).
		Children(func() {
			ui.Show(func() bool {
				return len(st.Items.Get()) == 0
			}, func() {
				ui.Column().
					Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Gap(8),
					).
					Children(func() {
						renderSVGIcon(IconTrash, 24, bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle }))
						ui.Text(locales.TrashNone).Style(
							sansFontAttr(),
							s.FontSize(14),
							s.FontWeight(s.Semibold),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
						)
						ui.Text(locales.TrashNoneHint).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
						)
					})
			}, func() {
				ui.List(st.Items, func(it domain.ClipItem) int64 { return it.ID }, func(item domain.ClipItem, _ ui.ListRow) {
					cur := item
					ui.Box().
						Style(s.Width(s.Fill), s.Padding(0, 0, 8, 0)).
						Children(func() {
							ui.Row().
								Label(func() string { return locales.TrashItemLabel(int(cur.ID)) }).
								Style(
									s.Width(s.Fill),
									s.Padding(11, 14),
									s.Radius(12),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Gap(12),
									s.Background(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.CardDefault })),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								).
								Children(func() {
									ui.Column().
										Style(s.Grow(1), s.Gap(3), s.Overflow(s.Clip)).
										Children(func() {
											ui.Text(func() string { return trashItemTitle(cur) }).Style(
												sansFontAttr(),
												s.FontSize(13),
												s.FontWeight(s.Semibold),
												s.SingleLine(true),
												s.Ellipsis("…"),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
											)
											ui.Text(func() string {
												rem := FormatTrashRemaining(cur, st.Now.Get(), st.RetentionHours.Get())
												return fmt.Sprintf("%s%s%s%s%s",
													displaySourceName(cur),
													theme.MetaSeparator,
													cur.ContentType.Label(),
													theme.MetaSeparator,
													rem,
												)
											}).Style(
												monoFontAttr(),
												s.FontSize(11),
												s.MaxLines(metaLineLimit),
												s.Ellipsis("…"),
												s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
											)
										})

									ui.Row().
										Style(s.Align(s.Center), s.Shrink(0), s.Gap(6)).
										Children(func() {
											trashRowButton(st, func() string { return locales.TrashRestoreLabel(int(cur.ID)) }, locales.CommonRestore, true, false, func() {
												st.RestoreItem(cur)
											})
											trashMetaDot(st)
											trashRowButton(st, func() string { return locales.TrashDeleteLabel(int(cur.ID)) }, locales.TrashRowDelete, false, true, func() {
												st.RequestHardDeleteItem(cur)
											})
										})
								})
						})
				}).
					RowLabel(func(it domain.ClipItem) string { return trashItemTitle(it) }).
					Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})
}

func trashHeaderButton(st *TrashViewState, icon *ui.SVG, label func() string, accent, danger bool, onClick func()) {
	colorFn := func() s.Color {
		t := st.Theme.Get()
		if danger {
			return t.StatusDanger.ToStyleColor()
		}
		if accent {
			return t.AccentText.ToStyleColor()
		}
		return t.TextPrimary.ToStyleColor()
	}

	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(5, 11),
			s.Radius(10),
			s.Gap(5),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				t := st.Theme.Get()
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
			if icon != nil {
				renderSVGIcon(icon, 14, colorFn)
			}
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(colorFn),
			)
		})
}

func trashRowButton(st *TrashViewState, accessLabel, text func() string, accent, danger bool, onClick func()) {
	ui.ButtonBase().
		Label(accessLabel).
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
				s.FontSize(11.5),
				s.FontWeight(s.Medium),
				s.TextColor(func() s.Color {
					t := st.Theme.Get()
					if danger {
						return t.StatusDanger.ToStyleColor()
					}
					if accent {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

func trashMetaDot(st *TrashViewState) {
	ui.Text(theme.MetaSeparator).Style(
		s.FontSize(11),
		s.TextColor(bindSignalThemeColor(st.Theme, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
	)
}
