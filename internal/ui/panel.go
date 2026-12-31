package ui

import (
	"fmt"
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
	ui.Themed(func() *ui.Theme {
		return state.Theme.Get().ToUITheme()
	}).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Transparent),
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
							s.FontSize(12),
							s.FontWeight(s.Semibold),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
					})
			})

			// 上方部件：独立窄搜滤胶囊条。
			SearchCapsule(state)

			// 下方部件：大圆角无边框毛玻璃主面板。
			mainGlassPanel(state)

			// 浮层 1：空格速览弹窗。
			QuickLookOverlay(state)

			// 浮层 2：偏好设置内置覆盖层。
			SettingsOverlay(state)

			// 浮层 3：按需权限引导浮层（最高层级，Esc 优先关闭）。
			PermissionGuideOverlay(state)
		})
}

/**
 * registerPanelShortcuts 绑定剪切板主面板全部键盘操控快捷键：
 * 方向键切卡、1 至 9 速贴（含 ⇧ 纯文本）、↵ 与 ⇧↵ 粘贴、空格速览、⌘[ / ⌘] 切组、⌘\ 居中、⌘F / 搜索与 Esc 逐层退出。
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
		if state.PermissionGuideKind.Peek() != PermissionGuideNone ||
			state.SettingsOpen.Peek() ||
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
		if state.PermissionGuideKind.Peek() != PermissionGuideNone ||
			state.SettingsOpen.Peek() ||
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

	// 数字键 1 至 9 速贴（含 ⇧1~⇧9 纯文本，以及 ⌘1~⌘9 / ⌘⇧1~⌘⇧9 组合）。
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
		ui.Shortcut(ui.Cmd, key, func() {
			if !state.HasOpenOverlay() {
				state.PasteAtIndex(idx, false)
			}
		})
		ui.Shortcut(ui.Cmd|ui.Shift, key, func() {
			if !state.HasOpenOverlay() {
				state.PasteAtIndex(idx, true)
			}
		})
	}

	// Space 打开或关闭空格速览（在权限引导、偏好设置与速览编辑态不拦截）。
	ui.Shortcut(0, ui.KeySpace, func() {
		if state.PermissionGuideKind.Peek() != PermissionGuideNone ||
			state.SettingsOpen.Peek() ||
			state.QuickLookEditMode.Peek() {
			return
		}
		state.ToggleQuickLook()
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

	// Esc 逐层退出（权限引导 -> 偏好设置 -> 速览 -> 清空搜索/筛选 -> 隐藏面板）。
	ui.Shortcut(0, ui.KeyEscape, func() {
		state.HandleEscape()
	})
}

/**
 * mainGlassPanel 渲染下方大圆角毛玻璃主面板，包含顶部可双击居中拖拽区、轻提示横幅、三态自适应卡片区与底部指令条。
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
					s.Width(s.Fill),
					s.MaxWidth(maxW),
					s.Grow(1),
					s.Background(t.PanelGlass.ToStyleColor()),
					s.Radius(t.Radius.XL),
					s.Padding(12, t.Spacing.PanelPad, 16, t.Spacing.PanelPad),
					s.Gap(12),
					s.Overflow(s.Clip),
				)
			}),
			bindPanelShadow(state),
		).
		Children(func() {
			// 顶部轻量拖拽复位区（双击空白处复位居中）。
			panelDragStrip(state)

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
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
						borderlessActionButton(state, "关闭提示", false, func() {
							state.ClearToast()
						})
					})
			})

			// 主体卡片区：依据当前 LayoutMode 自适应切换 3x2 网格 / 5 卡横向画廊 / 纵向单列抽屉。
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
			FooterBar(state)
		})
}

/**
 * panelDragStrip 渲染面板顶部的极简拖拽把手区，支持拖动窗口与双击复位居中。
 */
func panelDragStrip(state *PanelState) {
	ui.Row().
		Label("拖拽区").
		DragWindow().
		OnWindowDoubleClick(func() {
			state.ResetCenter()
		}).
		Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(0, 2, 2, 2),
			s.Cursor(s.CursorGrab),
		).
		Children(func() {
			ui.Text(func() string {
				return dockEdgeLabel(state.DockEdge.Get())
			}).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
			)

			// 居中极简抓手条（无边框圆角柔条）。
			ui.Box().Style(
				s.Width(36),
				s.Height(4),
				s.Radius(2),
				s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
					return t.TextSubtle.WithAlpha(0.35)
				})),
			)

			ui.Text(func() string {
				if state.DockEdge.Get().IsDocked() {
					return "双击居中"
				}
				return "拖至边缘吸附"
			}).Style(
				s.FontSize(11),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSubtle })),
			)
		})
}

/**
 * renderCardsForLayout 按当前停靠排版模式构建对应的卡片容器。
 */
func renderCardsForLayout(state *PanelState, mode window.PanelLayoutMode) {
	switch mode {
	case window.LayoutGallery5:
		// 上/下吸附：横向 5 卡画廊，支持水平滚动。
		ui.Row().
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Overflow(s.ScrollX),
				s.Gap(14),
				s.Align(s.Stretch),
			).
			Children(func() {
				ui.For(state.Items, func(it domain.ClipItem) int64 { return it.ID }, func(it domain.ClipItem) {
					ClipCard(state, it)
				})
			})

	case window.LayoutDrawerList:
		// 左/右吸附：纵向单列流式抽屉。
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
		// 居中悬浮默认态：3×2 六卡网格，超出 6 条时平滑纵向滚动。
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

/**
 * dockEdgeLabel 返回停靠位置对应的简体中文说明文本。
 */
func dockEdgeLabel(edge window.DockEdge) string {
	switch edge {
	case window.DockLeft:
		return "左侧吸附抽屉"
	case window.DockRight:
		return "右侧吸附抽屉"
	case window.DockTop:
		return "顶部吸附画廊"
	case window.DockBottom:
		return "底部吸附画廊"
	default:
		return fmt.Sprintf("居中悬浮%s3×2 网格", theme.MetaSeparator)
	}
}
