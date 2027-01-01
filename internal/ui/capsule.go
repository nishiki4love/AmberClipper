/**
 * @file internal/ui/capsule.go
 * @description 标志性双件悬浮结构的上方独立窄搜滤胶囊条与按需展开二次筛选行。
 * 默认保持单行全圆角细胶囊（最大宽 820px、Radius 9999、Padding 10×20），
 * 仅在点击漏斗筛选开关、输入搜索词或激活任一筛选条件时，在胶囊与主面板之间展开轻量筛选条。
 */
package ui

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * typeFilterOption 定义二次筛选条中的精简内容类型筛选项。
 */
type typeFilterOption struct {
	Type  domain.ContentType
	Label string
}

/**
 * timeFilterOption 定义二次筛选条中的时间范围筛选项。
 */
type timeFilterOption struct {
	Range domain.TimeRange
	Label string
}

var (
	capsuleTypeFilters = []typeFilterOption{
		{Type: "", Label: "全部"},
		{Type: domain.ContentTypeText, Label: "文本"},
		{Type: domain.ContentTypeImage, Label: "图片"},
		{Type: domain.ContentTypeLink, Label: "链接"},
		{Type: domain.ContentTypeCode, Label: "代码"},
		{Type: domain.ContentTypeColor, Label: "色值"},
	}

	capsuleTimeFilters = []timeFilterOption{
		{Range: domain.TimeRangeAll, Label: "全部时间"},
		{Range: domain.TimeRangeToday, Label: "今天"},
		{Range: domain.TimeRangeLast7Days, Label: "近 7 天"},
		{Range: domain.TimeRangeLast30Days, Label: "近 30 天"},
	}
)

/**
 * SearchCapsule 渲染上方独立窄搜滤胶囊条及按需展开的轻量二次筛选条。
 * 居中态与底坞态最大宽 820px、全圆角 9999、内边距 10×20；
 * 左右抽屉态自动适配 380px 宽度，折叠为紧凑搜索框与分组行。
 * @param state 主面板状态模型。
 */
func SearchCapsule(state *PanelState) {
	ui.Column().
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				mode := state.LayoutMode.Get()
				maxW := s.Length(t.Layout.CapsuleWidth)
				if mode == window.LayoutDrawerList {
					maxW = s.Length(t.Layout.DrawerWidth)
				}
				return s.Of(
					s.Width(s.Fill),
					s.MaxWidth(maxW),
					s.Align(s.Center),
					s.Gap(8),
				)
			}),
		).
		Children(func() {
			// 主胶囊体：默认单行全圆角细胶囊，彻底无边框。
			ui.Row().
				Label("搜滤胶囊条").
				Style(
					s.Dynamic(func() s.Attr {
						t := state.Theme.Get()
						mode := state.LayoutMode.Get()
						if mode == window.LayoutDrawerList {
							return s.Of(
								s.Width(s.Fill),
								s.Background(t.CapsuleGlass.ToStyleColor()),
								s.Radius(20),
								s.Padding(10, 14),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(8),
								s.Wrap(true),
							)
						}
						return s.Of(
							s.Width(s.Fill),
							s.Background(t.CapsuleGlass.ToStyleColor()),
							s.Radius(t.Radius.Full),
							s.Padding(10, 20),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(16),
							s.Wrap(false),
						)
					}),
					bindCapsuleShadow(state),
				).
				Children(func() {
					// 左区：18px 单色线性放大镜 SVG + 透明无框搜索输入框 + 等宽 ⌘F 提示。
					searchBoxArea(state)

					// 中区：纯文字分组切换（间距 16px，无背景框）。
					pinboardSwitcher(state)

					// 右区：28×28 圆形无边框单色线性 SVG 动作图标组。
					capsuleQuickActions(state)
				})

			// 按需展开的二次筛选轻条：仅当点击漏斗开关、输入搜索词或激活筛选时浮现。
			ui.Show(func() bool {
				return state.IsFilterBarVisibleReactive()
			}, func() {
				filterBarTray(state)
			})
		})
}

/**
 * searchBoxArea 渲染胶囊条左区的 18px 放大镜 SVG、透明无框输入框、清空按钮与等宽 ⌘F 快捷键提示。
 */
func searchBoxArea(state *PanelState) {
	ui.Row().
		OnKey(func(k ui.KeyEvent) bool {
			return handleSearchContainerKey(state, k)
		}).
		Style(
			s.Grow(1),
			s.MinWidth(180),
			s.Align(s.Center),
			s.Gap(10),
		).
		Children(func() {
			renderSVGIcon(IconSearch, 18, bindThemeColor(state, func(t theme.Theme) theme.RGBA {
				return t.TextSecondary
			}))

			input := ui.TextInputBase(state.Query).
				Placeholder("搜索剪贴板、OCR 文本或来源…").
				OnChange(func() {
					state.PageOffset.Set(0)
					state.SelectedIndex.Set(0)
					state.TriggerReload()
				}).
				OnTextKey(func(k ui.TextKey) bool {
					return handleSearchInputKey(state, k)
				})

			input.Element.
				Label("搜索剪贴板").
				AutoFocus().
				Ref(&state.searchInput).
				Style(
					s.Grow(1),
					s.MinWidth(100),
					s.Padding(2, 0),
					s.Background(s.Transparent),
					sansFontAttr(),
					s.FontSize(13),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					s.PlaceholderColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
					s.CaretColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
				)

			ui.Show(func() bool {
				return strings.TrimSpace(state.Query.Get()) != ""
			}, func() {
				borderlessActionButton(state, "清空", false, func() {
					state.Query.Set("")
					state.PageOffset.Set(0)
					state.SelectedIndex.Set(0)
					state.TriggerReload()
				})
			})

			ui.Text("⌘F").Style(
				monoFontAttr(),
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.Shrink(0),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
		})
}

/**
 * handleSearchInputKey 在搜索框获焦时拦截导航、数字速贴、回车粘贴、空格速览与 Esc 逐层退出。
 * 保证呼出即可搜索与全键盘快捷操控无缝共存。
 * @param state 主面板状态模型。
 * @param k 当前按键事件。
 * @returns 已消费返回 true，交回文本输入框处理返回 false。
 */
func handleSearchInputKey(state *PanelState, k ui.TextKey) bool {
	if k.Key == ui.KeyEscape {
		return state.HandleEscape()
	}
	if state.QuickLookOpen.Peek() && !state.QuickLookEditMode.Peek() {
		switch k.Key {
		case ui.KeySpace:
			if k.Mods == 0 {
				state.CloseQuickLook()
				return true
			}
		case ui.KeyEnter:
			if item := state.QuickLookItem.Peek(); item != nil {
				state.pasteItem(*item, k.Mods&ui.Shift != 0)
				return true
			}
		}
		return false
	}
	if state.HasOpenOverlay() {
		return false
	}

	switch k.Key {
	case ui.KeyEnter:
		state.PasteSelected(k.Mods&ui.Shift != 0)
		return true
	case ui.KeyDown:
		state.MoveSelectionByDirection(0, 1)
		return true
	case ui.KeyUp:
		state.MoveSelectionByDirection(0, -1)
		return true
	case ui.KeyLeft:
		if state.Query.Peek() == "" {
			state.MoveSelectionByDirection(-1, 0)
			return true
		}
		return false
	case ui.KeyRight:
		if state.Query.Peek() == "" {
			state.MoveSelectionByDirection(1, 0)
			return true
		}
		return false
	case ui.KeySpace:
		if k.Mods == 0 && state.Query.Peek() == "" {
			state.ToggleQuickLook()
			return true
		}
		return false
	}

	// 搜索框常驻焦点，搜索词为空时 ⌘⌫ 交给记录删除，否则仍用于清除输入。
	if k.Key == ui.KeyBackspace && k.Mods == ui.Cmd && state.Query.Peek() == "" {
		state.RequestDelete(state.SelectedItems())
		return true
	}

	if idx, plain, ok := quickPasteDigit(state, k.Mods, k.Key); ok {
		state.PasteAtIndex(idx, plain)
		return true
	}

	return false
}

/**
 * handleSearchContainerKey 在搜索框外层容器捕获 TextInput 未消费的按键（如空格与 1~9 数字键）。
 * 当搜索词为空或空格速览处于浏览态时触发速览与数字速贴；用户输入搜索词过程中交回输入框正常录入。
 * @param state 主面板状态模型。
 * @param k 冒泡至此的按键事件。
 * @returns 已消费返回 true。
 */
func handleSearchContainerKey(state *PanelState, k ui.KeyEvent) bool {
	if state.QuickLookOpen.Peek() && !state.QuickLookEditMode.Peek() {
		if k.Key == ui.KeySpace && k.Mods == 0 {
			state.CloseQuickLook()
			return true
		}
		return false
	}
	if state.HasOpenOverlay() {
		return false
	}
	if k.Key == ui.KeySpace && k.Mods == 0 && state.Query.Peek() == "" {
		state.ToggleQuickLook()
		return true
	}
	if idx, plain, ok := quickPasteDigit(state, k.Mods, k.Key); ok {
		state.PasteAtIndex(idx, plain)
		return true
	}
	return false
}

/**
 * pinboardSwitcher 渲染胶囊条中区的纯文字分组切换列表（全部历史 + 动态分组）与分组管理入口。
 * 激活态仅以字重加粗与主焦点色标示，严禁加边框或彩色胶囊底；自建分组较多时横向滚动，不挤压搜索框。
 */
func pinboardSwitcher(state *PanelState) {
	ui.Row().
		// 标签行高约 23px，默认 12px 命中区的滚动条会抢走下半部的点击与拖动，因此收窄为细线。
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 3, ThumbWidth: 2}).
		Style(
			s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if state.LayoutMode.Get() == window.LayoutDrawerList {
					return s.Of(s.Gap(10), s.Wrap(true))
				}
				return s.Of(s.Gap(14), s.Wrap(false), s.MaxWidth(330), s.Overflow(s.ScrollX))
			}),
		).
		Children(func() {
			pinboardTabButton(state, domain.Pinboard{Name: allHistoryLabel})

			ui.For(state.Pinboards, func(b domain.Pinboard) int64 { return b.ID }, func(b domain.Pinboard) {
				pinboardTabButton(state, b)
			})
		})
	borderlessIconButton(state, IconPlus, 14, "管理分组", func() bool {
		return state.PinboardManagerOpen.Get()
	}, func() {
		state.OpenPinboardManager(0)
	}).Style(s.Shrink(0))
}

/**
 * pinboardTabButton 渲染单个分组标签：点击切换，右键管理，拖动排序，并接收卡片拖放归类。
 * “全部历史”（ID 为 0）只接收卡片拖放，含义为移出分组。
 */
func pinboardTabButton(state *PanelState, initial domain.Pinboard) {
	board := pinboardMemo(state, initial)
	boardID := initial.ID
	isActive := ui.NewMemo(func() bool {
		return state.ActivePinboardID.Get() == boardID
	})
	dropHover := ui.NewSignal(false)

	tab := ui.ButtonBase().
		Label(func() string { return board.Get().Name }).
		OnClick(func() {
			state.SelectPinboard(boardID)
		}).
		OnDrop(func(v cardDrag, _ ui.Point) {
			dropHover.Set(false)
			state.AssignItems(v.ids, boardID)
		}).
		OnDragOver(func(_ cardDrag, over bool) { dropHover.Set(over) }).
		Style(
			s.Padding(3, 4),
			s.Gap(5),
			s.Align(s.Center),
			s.Shrink(0),
			s.Radius(6),
			s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if dropHover.Get() {
					return state.Theme.Get().AccentSwatch.WithAlpha(0.22).ToStyleColor()
				}
				return s.Transparent
			}),
		).
		Children(func() {
			if boardID > 0 {
				pinboardDot(state, 6, func() string { return board.Get().ColorToken })
			}
			ui.Text(func() string { return board.Get().Name }).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.SingleLine(true),
				s.FontWeight(func() s.Weight {
					if isActive.Get() {
						return s.Semibold
					}
					return s.Regular
				}),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if isActive.Get() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
				s.Hover(s.TextColor(s.Palette.Text)),
			)
		})
	if boardID == 0 {
		return
	}
	tab.PopoverMenu(func(m *ui.Menu) { buildPinboardMenu(state, m, board.Get()) }).
		Drag(pinboardDrag{id: boardID}).
		DragStartDistance(6).
		OnDrop(func(v pinboardDrag, _ ui.Point) {
			dropHover.Set(false)
			state.MovePinboard(v.id, state.pinboardIndex(boardID))
		}).
		OnDragOver(func(v pinboardDrag, over bool) { dropHover.Set(over && v.id != boardID) })
}

/**
 * capsuleQuickActions 渲染胶囊条右区 28×28 圆形无边框单色线性 SVG 动作按钮组。
 * 包含区域截图、长截图、安全模糊，以及按需展开筛选条的漏斗按钮与偏好设置入口。
 */
func capsuleQuickActions(state *PanelState) {
	ui.Row().
		Style(
			s.Align(s.Center),
			s.Shrink(0),
			s.Gap(4),
		).
		Children(func() {
			borderlessIconButton(state, IconCropFree, 17, "区域截图", nil, func() {
				if state.Actions.OnTriggerScreenshot != nil {
					state.Actions.OnTriggerScreenshot()
					return
				}
				state.ShowToast("区域截图（⌘⇧A）")
			})

			borderlessIconButton(state, IconUnfoldMore, 17, "长截图", nil, func() {
				if state.Actions.OnTriggerScrollCapture != nil {
					state.Actions.OnTriggerScrollCapture()
					return
				}
				state.ShowToast("滚动长截图（⌥C）")
			})

			borderlessIconButton(state, IconBlurOn, 17, "安全模糊", func() bool {
				return state.SafeBlurEnabled.Get()
			}, func() {
				state.ToggleSafeBlur()
			})

			borderlessIconButton(state, IconFilter, 16, "筛选条件", func() bool {
				return state.IsFilterBarVisibleReactive()
			}, func() {
				state.ToggleFilterBar()
			})

			borderlessIconButton(state, IconSettings, 16, "偏好设置", func() bool {
				return state.SettingsOpen.Get()
			}, func() {
				if state.SettingsOpen.Peek() {
					state.CloseSettings()
				} else {
					state.OpenSettings(SettingsTabGeneral)
				}
			})
		})
}

/**
 * filterBarTray 在胶囊条下方按需展开独立的轻量毛玻璃二次筛选条，
 * 包含类型、时间与高频来源筛选以及激活筛选时的“定位到完整历史 · 重置筛选”轻文字条。
 */
func filterBarTray(state *PanelState) {
	ui.Row().
		Label("二级筛选条").
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				return s.Of(
					s.Width(s.Fill),
					s.Background(t.CapsuleGlass.ToStyleColor()),
					s.Radius(14),
					s.Padding(7, 16),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.Wrap(true),
				)
			}),
			bindCapsuleShadow(state),
		).
		Children(func() {
			// 类型、时间与动态高频来源筛选纯文字组（扁平流式排布避免嵌套子行意外折行）。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
				Children(func() {
					for _, opt := range capsuleTypeFilters {
						filterOpt := opt
						active := ui.NewMemo(func() bool {
							return state.TypeFilter.Get() == filterOpt.Type
						})
						filterTextButton(state, filterOpt.Label, active, func() {
							state.SetTypeFilter(filterOpt.Type)
						})
					}

					metaDot(state)

					for _, opt := range capsuleTimeFilters {
						timeOpt := opt
						active := ui.NewMemo(func() bool {
							cur := state.TimeFilter.Get()
							if cur == "" {
								cur = domain.TimeRangeAll
							}
							return cur == timeOpt.Range
						})
						filterTextButton(state, timeOpt.Label, active, func() {
							state.SetTimeFilter(timeOpt.Range)
						})
					}

					// 动态高频来源应用列表（最多前 6 个）。
					ui.Show(func() bool {
						return len(state.TopSourceApps.Get()) > 0
					}, func() {
						metaDot(state)
						ui.For(state.TopSourceApps, func(st domain.SourceAppStat) string {
							return st.SourceApp
						}, func(appStat domain.SourceAppStat) {
							appName := appStat.SourceApp
							active := ui.NewMemo(func() bool {
								return state.SourceAppFilter.Get() == appName
							})
							filterTextButton(state, appName, active, func() {
								state.SetSourceAppFilter(appName)
							})
						})
					})
				})

			// 筛选或搜索激活时提供“定位到完整历史 · 重置筛选”轻文字操作。
			ui.Show(func() bool {
				return state.HasActiveFilterReactive()
			}, func() {
				ui.Row().
					Style(s.Align(s.Center), s.Gap(4)).
					Children(func() {
						borderlessActionButton(state, "定位到完整历史", true, func() {
							state.LocateSelectedInHistory()
						})
						metaDot(state)
						borderlessActionButton(state, "重置筛选", false, func() {
							state.ClearSearchAndFilters()
						})
					})
			})
		})
}

/**
 * filterTextButton 渲染无边框纯文字筛选切换项。
 */
func filterTextButton(state *PanelState, label string, active *ui.Memo[bool], onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Padding(2, 4),
			s.Radius(6),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(label).Style(
				sansFontAttr(),
				s.FontSize(11),
				s.FontWeight(func() s.Weight {
					if active.Get() {
						return s.Semibold
					}
					return s.Regular
				}),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if active.Get() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}
