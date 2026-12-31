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
 * typeFilterOption 定义搜滤胶囊条中的精简内容类型筛选项。
 */
type typeFilterOption struct {
	Type  domain.ContentType
	Label string
}

/**
 * timeFilterOption 定义搜滤胶囊条中的时间范围筛选项。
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
 * SearchCapsule 渲染标志性双件悬浮结构的上方独立窄搜滤胶囊条。
 * 遵循彻底无边框与去徽章化规范：左区搜索框与 ⌘F 提示，中区纯文字分组切换，右区 3 个单色快捷图标与精简筛选行。
 * @param state 主面板状态模型。
 */
func SearchCapsule(state *PanelState) {
	ui.Column().
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				mode := state.LayoutMode.Get()
				maxW := s.Length(t.Layout.CapsuleWidth)
				if mode != window.LayoutGrid3x2 {
					maxW = s.Fill
				}
				return s.Of(
					s.Width(s.Fill),
					s.MaxWidth(maxW),
					s.Background(t.CapsuleGlass.ToStyleColor()),
					s.Radius(24),
					s.Padding(10, 18),
					s.Gap(8),
				)
			}),
			bindPanelShadow(state),
		).
		Children(func() {
			// 第一行：搜索输入 + 纯文字分组切换 + 右侧单色线性快捷动作。
			ui.Row().
				Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(12),
					s.Dynamic(func() s.Attr {
						if state.LayoutMode.Get() == window.LayoutDrawerList {
							return s.Wrap(true)
						}
						return s.Wrap(false)
					}),
				).
				Children(func() {
					// 左区：无边框搜索输入框与快捷键提示。
					searchBoxArea(state)

					// 中区：纯文字分组切换（无边框、无背景胶囊）。
					pinboardSwitcher(state)

					// 右区：3 个单色线性快捷动作（区域截图、长截图、安全模糊）与设置入口。
					capsuleQuickActions(state)
				})

			// 第二行：精简类型、时间与高频来源筛选行，以及激活筛选时的“定位到完整历史”入口。
			filterBarRow(state)
		})
}

/**
 * searchBoxArea 渲染胶囊条左侧的无边框搜索输入框、放大镜标识与 ⌘F 提示。
 */
func searchBoxArea(state *PanelState) {
	ui.Row().
		OnKey(func(k ui.KeyEvent) bool {
			return handleSearchContainerKey(state, k)
		}).
		Style(
			s.Grow(1),
			s.MinWidth(200),
			s.Align(s.Center),
			s.Gap(8),
		).
		Children(func() {
			ui.Text("⌕").Style(
				s.FontSize(16),
				s.FontWeight(s.Light),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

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
					s.MinWidth(120),
					s.Padding(4, 2),
					s.Background(s.Transparent),
					s.FontSize(13),
					s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
					s.PlaceholderColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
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
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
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

	if k.Key >= ui.Key1 && k.Key <= ui.Key9 {
		idx := int(k.Key - ui.Key1)
		// 搜索词为空时直接支持 1~9 与 ⇧1~⇧9 速贴；任意时刻均支持 ⌘1~⌘9 与 ⌘⇧1~⌘9。
		if k.Mods&ui.Cmd != 0 || ((k.Mods == 0 || k.Mods == ui.Shift) && state.Query.Peek() == "") {
			state.PasteAtIndex(idx, k.Mods&ui.Shift != 0)
			return true
		}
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
	if k.Key >= ui.Key1 && k.Key <= ui.Key9 {
		idx := int(k.Key - ui.Key1)
		if k.Mods&ui.Cmd != 0 || ((k.Mods == 0 || k.Mods == ui.Shift) && state.Query.Peek() == "") {
			state.PasteAtIndex(idx, k.Mods&ui.Shift != 0)
			return true
		}
	}
	return false
}

/**
 * pinboardSwitcher 渲染胶囊条中区的纯文字分组切换列表（全部历史 + 动态分组）。
 * 激活态仅以字重加粗与主焦点色标示，严禁加边框或彩色胶囊底。
 */
func pinboardSwitcher(state *PanelState) {
	ui.Row().
		Style(
			s.Align(s.Center),
			s.Gap(12),
			s.Wrap(true),
		).
		Children(func() {
			pinboardTabButton(state, 0, "全部历史")

			ui.For(state.Pinboards, func(b domain.Pinboard) int64 { return b.ID }, func(b domain.Pinboard) {
				pinboardTabButton(state, b.ID, b.Name)
			})
		})
}

/**
 * pinboardTabButton 渲染单个纯文字分组切换项。
 */
func pinboardTabButton(state *PanelState, boardID int64, name string) {
	isActive := ui.NewMemo(func() bool {
		return state.ActivePinboardID.Get() == boardID
	})

	ui.ButtonBase().
		Label(name).
		OnClick(func() {
			state.SelectPinboard(boardID)
		}).
		Style(
			s.Padding(2, 4),
			s.Radius(6),
			s.Cursor(s.CursorPointer),
			s.Background(s.Transparent),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Text(name).Style(
				s.FontSize(12),
				s.FontWeight(func() s.Weight {
					if isActive.Get() {
						return s.Bold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					t := state.Theme.Get()
					if isActive.Get() {
						return t.AccentText.ToStyleColor()
					}
					return t.TextSecondary.ToStyleColor()
				}),
			)
		})
}

/**
 * capsuleQuickActions 渲染胶囊条右侧 3 个单色线性快捷动作按钮（区域截图、长截图、安全模糊）及设置按钮。
 */
func capsuleQuickActions(state *PanelState) {
	ui.Row().
		Style(
			s.Align(s.Center),
			s.Gap(4),
		).
		Children(func() {
			borderlessIconButton(state, "⌖", "区域截图", nil, func() {
				if state.Actions.OnTriggerScreenshot != nil {
					state.Actions.OnTriggerScreenshot()
					return
				}
				state.ShowToast("区域截图（⌘⇧A）")
			})

			borderlessIconButton(state, "⇕", "长截图", nil, func() {
				if state.Actions.OnTriggerScrollCapture != nil {
					state.Actions.OnTriggerScrollCapture()
					return
				}
				state.ShowToast("滚动长截图（⌥C）")
			})

			borderlessIconButton(state, "◌", "安全模糊", func() bool {
				return state.SafeBlurEnabled.Get()
			}, func() {
				state.ToggleSafeBlur()
			})

			borderlessIconButton(state, "⚙", "偏好设置", func() bool {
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
 * filterBarRow 渲染精简类型、时间与高频来源应用筛选行，并在任一搜索或筛选激活时呈现“定位到完整历史”。
 */
func filterBarRow(state *PanelState) {
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(10),
			s.Wrap(true),
		).
		Children(func() {
			// 类型与时间筛选纯文字组。
			ui.Row().
				Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).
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
						ui.Row().
							Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).
							Children(func() {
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
				})

			// 筛选或搜索激活时提供“定位到完整历史”与“重置筛选”。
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
