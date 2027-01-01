/**
 * @file internal/ui/panel.go
 * @description 剪切板双件悬浮无边框毛玻璃主面板、隐形顶部悬停拖拽热区、三态卡片布局与全局快捷键绑定。
 * 顶层根元素保持全透明以透出 macOS 原生 NSVisualEffectView 材质，内部胶囊与主面板各自承载主题玻璃层与轻阴影。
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
)

/**
 * PanelView 返回剪切板主面板的完整 MyGo 原生视图构建函数。
 * 视图严格遵循单次构建与响应式绑定原则，可直接挂载至独立悬浮窗口或 ui.NewTester。
 * @param state 主面板响应式状态模型。
 * @returns 供 MyGo 窗口或 ui.NewTester 使用的视图构造函数。
 */
func PanelView(state *PanelState) func() {
	return func() {
		RenderPanel(state)
	}
}

/**
 * RenderPanel 在当前 MyGo 视图上下文中渲染标志性双件悬浮无边框毛玻璃剪切板主面板、
 * 完整键盘流快捷键绑定以及空格速览/偏好设置/权限引导浮层。
 * @param state 主面板响应式状态模型。
 */
func RenderPanel(state *PanelState) {
	// 顶层窗口根画布保持透明，确保双件悬浮间隙与外围留白完整透出原生毛玻璃与桌面。
	c := ui.Current()
	c.Root().Style(s.Background(s.Transparent))

	ui.Themed(func() *ui.Theme {
		return state.Theme.Get().ToUITheme()
	}).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Transparent),
			sansFontAttr(),
			s.Padding(12),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.Gap(14),
		).
		Children(func() {
			// 注册全面板键盘流快捷键。
			registerPanelShortcuts(state)

			// 拖动靠近屏幕四边 24px 热区时的轻量吸附预览提示条。
			ui.Show(func() bool {
				return strings.TrimSpace(state.SnapPreviewText.Get()) != ""
			}, func() {
				ui.Row().
					Style(
						s.Padding(6, 14),
						s.Radius(9999),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
					).
					Children(func() {
						ui.Text(state.SnapPreviewText).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Semibold),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					})
			})

			// 上方部件：独立窄搜滤胶囊条（垂直间距 14px）。
			SearchCapsule(state)

			// 下方部件：大圆角无边框毛玻璃主面板。
			mainGlassPanel(state)

			// 浮层 1：空格速览弹窗。
			QuickLookOverlay(state)

			// 浮层 2：偏好设置内置覆盖层。
			SettingsOverlay(state)

			// 浮层 3：分组管理。
			PinboardManagerOverlay(state)

			// 浮层 4：按需权限引导浮层。
			PermissionGuideOverlay(state)

			// 浮层 5：不可撤销操作二次确认（最高层级，Esc 优先关闭）。
			ConfirmOverlay(state)
		})
}

/**
 * quickPasteMods 将速贴修饰键设置映射为 MyGo 修饰键。
 */
func quickPasteMods(m domain.QuickPasteModifier) ui.Modifiers {
	switch m {
	case domain.QuickPasteModifierControl:
		return ui.Ctrl
	case domain.QuickPasteModifierOption:
		return ui.Alt
	default:
		return ui.Cmd
	}
}

/**
 * quickPasteDigit 判断按键是否为数字速贴，返回下标与是否纯文本。
 * 搜索词为空时裸数字直接速贴；任意时刻都支持“速贴修饰键 + 数字”。
 */
func quickPasteDigit(state *PanelState, mods ui.Modifiers, key ui.Key) (index int, plain, ok bool) {
	if key < ui.Key1 || key > ui.Key9 {
		return 0, false, false
	}
	base := mods &^ ui.Shift
	if base != quickPasteMods(state.Settings.Peek().QuickPasteModifier) && (base != 0 || state.Query.Peek() != "") {
		return 0, false, false
	}
	return int(key - ui.Key1), mods&ui.Shift != 0, true
}

/**
 * registerPanelShortcuts 绑定剪切板主面板全部键盘操控快捷键：
 * 方向键切卡、1 至 9 速贴（含 ⇧ 纯文本）、↵ 与 ⇧↵ 粘贴、空格速览、⌘T 文本工坊、
 * ⌘[ / ⌘] 切组、⌘\ 居中、⌘F / 搜索与 Esc 逐层退出。
 */
func registerPanelShortcuts(state *PanelState) {
	// 方向键切卡（仅在无模态浮层打开时生效）。
	ui.Shortcut(0, ui.KeyLeft, func() {
		if !state.HasOpenOverlay() {
			state.MoveSelectionByDirection(-1, 0)
		}
	})
	ui.Shortcut(0, ui.KeyRight, func() {
		if !state.HasOpenOverlay() {
			state.MoveSelectionByDirection(1, 0)
		}
	})
	ui.Shortcut(0, ui.KeyUp, func() {
		if !state.HasOpenOverlay() {
			state.MoveSelectionByDirection(0, -1)
		}
	})
	ui.Shortcut(0, ui.KeyDown, func() {
		if !state.HasOpenOverlay() {
			state.MoveSelectionByDirection(0, 1)
		}
	})

	// 回车直接粘贴与 ⇧↵ 纯文本粘贴（速览浏览态下同样支持直接回车粘贴）。
	ui.Shortcut(0, ui.KeyEnter, func() {
		if state.hasBlockingOverlay() ||
			state.QuickLookEditMode.Peek() {
			return
		}
		if state.QuickLookOpen.Peek() {
			if item := state.QuickLookItem.Peek(); item != nil {
				state.pasteItem(*item, false)
				return
			}
		}
		state.PasteSelected(false)
	})
	ui.Shortcut(ui.Shift, ui.KeyEnter, func() {
		if state.hasBlockingOverlay() ||
			state.QuickLookEditMode.Peek() {
			return
		}
		if state.QuickLookOpen.Peek() {
			if item := state.QuickLookItem.Peek(); item != nil {
				state.pasteItem(*item, true)
				return
			}
		}
		state.PasteSelected(true)
	})

	// 数字键 1 至 9 速贴（含 ⇧1~⇧9 纯文本，修饰键组合见下方动态注册）。
	digitKeys := []ui.Key{
		ui.Key1, ui.Key2, ui.Key3,
		ui.Key4, ui.Key5, ui.Key6,
		ui.Key7, ui.Key8, ui.Key9,
	}
	for i, key := range digitKeys {
		idx := i
		ui.Shortcut(0, key, func() {
			if !state.HasOpenOverlay() {
				state.PasteAtIndex(idx, false)
			}
		})
		ui.Shortcut(ui.Shift, key, func() {
			if !state.HasOpenOverlay() {
				state.PasteAtIndex(idx, true)
			}
		})
	}

	// 修饰键速贴随偏好设置重新注册：切换后旧组合立即失效，不会残留两套键位。
	ui.DynamicOn(func() domain.QuickPasteModifier {
		return state.Settings.Get().QuickPasteModifier
	}, func(m domain.QuickPasteModifier) {
		mod := quickPasteMods(m)
		for i, key := range digitKeys {
			ui.Shortcut(mod, key, func() {
				if !state.HasOpenOverlay() {
					state.PasteAtIndex(i, false)
				}
			})
			ui.Shortcut(mod|ui.Shift, key, func() {
				if !state.HasOpenOverlay() {
					state.PasteAtIndex(i, true)
				}
			})
		}
	})

	// ⌘⌫ 删除选中记录（多选时先确认）。
	ui.Shortcut(ui.Cmd, ui.KeyBackspace, func() {
		if !state.HasOpenOverlay() {
			state.RequestDelete(state.SelectedItems())
		}
	})

	// Space 打开或关闭空格速览（在权限引导、偏好设置与速览编辑态不拦截）。
	ui.Shortcut(0, ui.KeySpace, func() {
		if state.hasBlockingOverlay() ||
			state.QuickLookEditMode.Peek() {
			return
		}
		state.ToggleQuickLook()
	})

	// ⌘T 文本工坊入口。
	ui.Shortcut(ui.Cmd, ui.KeyT, func() {
		if !state.HasOpenOverlay() {
			if state.Actions.OnOpenTextWorkshop != nil {
				state.Actions.OnOpenTextWorkshop()
			} else {
				state.ShowToast("文本工坊（⌘T）")
			}
		}
	})

	// ⌘[ 与 ⌘] 切换上一个 / 下一个分组。
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
		if !state.SettingsOpen.Peek() && state.PermissionGuideKind.Peek() == PermissionGuideNone {
			state.CyclePinboard(-1)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() {
		if !state.SettingsOpen.Peek() && state.PermissionGuideKind.Peek() == PermissionGuideNone {
			state.CyclePinboard(1)
		}
	})

	// ⌘\ 复位主面板居中。
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
		state.ResetCenter()
	})

	// ⌘F 与 / 聚焦顶部搜索框。
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		if !state.HasOpenOverlay() {
			state.FocusSearch()
		}
	})
	ui.Shortcut(0, ui.KeySlash, func() {
		if !state.HasOpenOverlay() {
			state.FocusSearch()
		}
	})

	// Esc 逐层退出（权限引导 -> 偏好设置 -> 速览 -> 清空搜索/筛选 -> 收起筛选栏 -> 隐藏面板）。
	ui.Shortcut(0, ui.KeyEscape, func() {
		state.HandleEscape()
	})
}

/**
 * mainGlassPanel 渲染下方大圆角无边框毛玻璃主面板。
 * 直接以 Padding(20) 起步呈现卡片区域与底栏，去除常驻文字拖拽条，
 * 并在顶部极窄区域叠加隐形拖拽热区（悬停柔和浮现 36×4 圆角抓手条，支持拖拽与双击居中）。
 */
func mainGlassPanel(state *PanelState) {
	ui.Column().
		Style(
			s.Dynamic(func() s.Attr {
				t := state.Theme.Get()
				mode := state.LayoutMode.Get()
				maxW := s.Length(t.Layout.CenterPanelWidth)
				switch mode {
				case window.LayoutGallery5:
					maxW = s.Length(t.Layout.DockGalleryWidth)
				case window.LayoutDrawerList:
					maxW = s.Length(t.Layout.DrawerWidth)
				}
				return s.Of(
					s.Position(s.Relative),
					s.Width(s.Fill),
					s.MaxWidth(maxW),
					s.Grow(1),
					s.Background(t.PanelGlass.ToStyleColor()),
					s.Radius(t.Radius.XL),
					s.Padding(t.Spacing.PanelPad),
					s.Gap(16),
					s.Overflow(s.Clip),
				)
			}),
			bindPanelShadow(state),
		).
		Children(func() {
			// 顶部隐形拖拽与双击复位热区（不占据文档流空间，悬停柔和浮现 36×4 半透明抓手条）。
			panelHiddenDragHandle(state)

			// 轻量状态提示横幅（无边框微光底）。
			ui.Show(func() bool {
				return strings.TrimSpace(state.ToastMessage.Get()) != ""
			}, func() {
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(6, 12),
						s.Radius(10),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.FocusedCardBg })),
					).
					Children(func() {
						ui.Text(state.ToastMessage).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
						borderlessActionButton(state, "关闭提示", false, func() {
							state.ClearToast()
						})
					})
			})

			// 主体卡片区：依据当前 LayoutMode 自适应切换 3×2 网格 / 5 卡横向画廊 / 纵向单列抽屉。
			ui.Box().
				Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(160),
				).
				Children(func() {
					ui.Show(func() bool {
						return len(state.Items.Get()) == 0
					}, func() {
						emptyHistoryState(state)
					}, func() {
						ui.DynamicOn(func() window.PanelLayoutMode {
							return state.LayoutMode.Get()
						}, func(mode window.PanelLayoutMode) {
							renderCardsForLayout(state, mode)
						})
					})
				})

			// 120 条分页懒加载入口（仍有更多历史时展示）。
			ui.Show(func() bool {
				return len(state.Items.Get()) > 0 && len(state.Items.Get()) < state.Total.Get()
			}, func() {
				ui.Row().
					Style(s.Width(s.Fill), s.Justify(s.Center)).
					Children(func() {
						borderlessActionButton(state, "加载更多历史", true, func() {
							state.LoadNextPage()
						})
					})
			})

			// 底部键盘流指令条。
			ui.Show(func() bool { return len(state.MultiSelected.Get()) > 1 }, func() {
				bulkActionBar(state)
			}, func() {
				FooterBar(state)
			})
		})
}

/**
 * panelHiddenDragHandle 渲染主面板顶部 18px 高的隐形窗口拖拽与双击居中热区。
 * 默认完全透明以还原设计稿顶部干净留白，仅在鼠标悬停顶部极窄区域时柔和浮现 36×4 半透明圆角抓手条。
 */
func panelHiddenDragHandle(state *PanelState) {
	ui.Row().
		Label("拖拽区").
		Group().
		DragWindow().
		OnWindowDoubleClick(func() {
			state.ResetCenter()
		}).
		Style(
			s.Position(s.Absolute),
			s.Top(0),
			s.Left(0),
			s.Right(0),
			s.Height(18),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorGrab),
		).
		Children(func() {
			ui.Box().Style(
				s.Width(36),
				s.Height(4),
				s.Radius(2),
				s.Opacity(0),
				s.GroupHover(s.Opacity(1)),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					return t.TextSecondary.WithAlpha(0.38)
				})),
			)
		})
}

/**
 * renderCardsForLayout 按当前停靠排版模式构建对应的卡片容器。
 * - 居中悬浮态：3×2 六卡网格（间距 14px，单卡固定高 232px）。
 * - 上/下吸附态：5 卡横向并排画廊（间距 14px，单卡高 286px），支持将鼠标垂直滚轮映射为横向翻页。
 * - 左/右吸附态：380px 单列紧凑卡片流。
 */
func renderCardsForLayout(state *PanelState, mode window.PanelLayoutMode) {
	switch mode {
	case window.LayoutGallery5:
		scrollState := ui.NewScrollState()
		var galleryRow ui.Element

		ui.Row().
			Ref(&galleryRow).
			TrackScroll(scrollState).
			OnScroll(func(ev ui.ScrollEvent) bool {
				// 当用户使用普通鼠标垂直滚轮时，将 DY 平滑映射为横向翻页偏移。
				if ev.DY != 0 && math.Abs(float64(ev.DY)) > math.Abs(float64(ev.DX)) && galleryRow.Valid() {
					curX := ui.Untrack(func() float32 { return scrollState.X() })
					maxX := ui.Untrack(func() float32 { return scrollState.MaxX() })
					nextX := curX + ev.DY
					if nextX < 0 {
						nextX = 0
					}
					if maxX > 0 && nextX > maxX {
						nextX = maxX
					}
					galleryRow.ScrollTo(nextX, 0)
					return true
				}
				return false
			}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Overflow(s.ScrollX),
				s.Gap(14),
				s.Align(s.Start),
			).
			Children(func() {
				ui.For(state.Items, func(it domain.ClipItem) int64 { return it.ID }, func(it domain.ClipItem) {
					ClipCard(state, it)
				})
			})

	case window.LayoutDrawerList:
		ui.ScrollView().
			Style(s.Width(s.Fill), s.Height(s.Fill)).
			Children(func() {
				ui.Column().
					Style(s.Width(s.Fill), s.Gap(10)).
					Children(func() {
						ui.For(state.Items, func(it domain.ClipItem) int64 { return it.ID }, func(it domain.ClipItem) {
							ClipCard(state, it)
						})
					})
			})

	default:
		// 居中悬浮默认态：3×2 六卡网格，间距 14px，超出 6 条时平滑纵向滚动。
		ui.ScrollView().
			Style(s.Width(s.Fill), s.Height(s.Fill)).
			Children(func() {
				ui.Box().
					Style(
						s.Width(s.Fill),
						s.Columns(s.Repeat(3, s.Fr(1))),
						s.Gap(14),
					).
					Children(func() {
						ui.For(state.Items, func(it domain.ClipItem) int64 { return it.ID }, func(it domain.ClipItem) {
							ClipCard(state, it)
						})
					})
			})
	}
}

/**
 * emptyHistoryState 渲染剪贴板历史为空或筛选无匹配结果时的安静留白提示。
 */
func emptyHistoryState(state *PanelState) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.MinHeight(220),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(8),
		).
		Children(func() {
			ui.Text(func() string {
				if state.HasActiveFilterReactive() {
					return "未找到匹配的剪贴板记录"
				}
				return "暂无剪贴板历史"
			}).Style(
				sansFontAttr(),
				s.FontSize(14),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text(func() string {
				if state.HasActiveFilterReactive() {
					return "尝试更换关键词，或按 Esc 清空当前筛选"
				}
				return "复制任意文本、链接、代码、色值或截图后将自动收录于此"
			}).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Show(func() bool {
				return state.HasActiveFilterReactive()
			}, func() {
				borderlessPillButton(state, "清空筛选条件", nil, func() {
					state.ClearSearchAndFilters()
				})
			})
		})
}
