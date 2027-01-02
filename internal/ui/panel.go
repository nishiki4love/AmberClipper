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
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * PanelView 返回剪切板主面板的完整 MyGo 原生视图构建函数。
 * 视图严格遵循单次构建与响应式绑定原则，可直接挂载至独立悬浮窗口或 ui.NewTester。
 * @param state 主面板响应式状态模型。
 * @returns 供 MyGo 窗口或 ui.NewTester 使用的视图构造函数。
 */
func PanelView(state *PanelState) func() {
	return func() {
		onLanguageSwitch(state.clearStaleToast)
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

			// 仅在筛选条显隐真正切换时通知宿主临时调整窗口高度，避免无谓重排抖动。
			ui.Watch(state.IsFilterBarVisibleReactive, func(visible, prev bool) {
				if state.Actions.OnFilterBarVisibilityChange != nil && (visible != prev || visible) {
					state.Actions.OnFilterBarVisibilityChange(visible)
				}
			})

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

			// 浮层 1.5：多选图片一键拼图配置浮层。
			CollageModalOverlay(state)

			// 浮层 1.8：动态模板填参实时预览窗。
			if state.TemplateModal != nil {
				TemplateModalOverlay(state.TemplateModal)
			}

			// 浮层 2：偏好设置内置覆盖层。
			SettingsOverlay(state)

			// 浮层 2.3：分组管理，新建与编辑分组时编辑器盖在它上面。
			PinboardManagerOverlay(state)

			// 浮层 2.5：分组与规则编辑器，以及私密分组口令弹窗（后打开者在上）。
			if state.PinboardEditor != nil {
				PinboardEditorOverlay(state.PinboardEditor)
			}
			if state.VaultModal != nil {
				VaultModalOverlay(state.VaultModal)
			}

			// 浮层 3：按需权限引导浮层。
			PermissionGuideOverlay(state)

			// 浮层 3.2：设备配对弹窗，有时限，盖在设置与引导之上。
			SyncPairingOverlay(state)

			// 浮层 3.5：资料库迁移锁定弹窗，进行中遮住全部操作。
			StorageMigrationOverlay(state.StorageMigration)

			// 浮层 4：通用不可撤销二次确认浮层（最高优先级，Esc 优先关闭）。
			if state.ConfirmDialog != nil {
				ConfirmDialogOverlay(state.ConfirmDialog)
			}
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
 * ⌘[ / ⌘] 切组、⌘\ 居中、⌘F 或 / 搜索与 Esc 逐层退出。
 * 作用于历史列表的键统一经 CanOperateHistory 守卫；回车与空格额外允许速览处于最上层时使用。
 */
func registerPanelShortcuts(state *PanelState) {
	onHistory := func(mods ui.Modifiers, key ui.Key, fn func()) {
		ui.Shortcut(mods, key, func() {
			if state.CanOperateHistory() {
				fn()
			}
		})
	}

	// 方向键切卡。
	onHistory(0, ui.KeyLeft, func() { state.MoveSelectionByDirection(-1, 0) })
	onHistory(0, ui.KeyRight, func() { state.MoveSelectionByDirection(1, 0) })
	onHistory(0, ui.KeyUp, func() { state.MoveSelectionByDirection(0, -1) })
	onHistory(0, ui.KeyDown, func() { state.MoveSelectionByDirection(0, 1) })

	// 回车直接粘贴与 ⇧↵ 纯文本粘贴，速览浏览态粘贴速览中的条目。
	ui.Shortcut(0, ui.KeyEnter, func() { state.handlePasteKey(false) })
	ui.Shortcut(ui.Shift, ui.KeyEnter, func() { state.handlePasteKey(true) })

	// 数字键 1 至 9 速贴（含 ⇧1~⇧9 纯文本，修饰键组合见下方动态注册）。
	digitKeys := []ui.Key{
		ui.Key1, ui.Key2, ui.Key3,
		ui.Key4, ui.Key5, ui.Key6,
		ui.Key7, ui.Key8, ui.Key9,
	}
	for idx, key := range digitKeys {
		onHistory(0, key, func() { state.PasteAtIndex(idx, false) })
		onHistory(ui.Shift, key, func() { state.PasteAtIndex(idx, true) })
	}

	// 修饰键速贴随偏好设置重新注册：切换后旧组合立即失效，不会残留两套键位。
	ui.DynamicOn(func() domain.QuickPasteModifier {
		return state.Settings.Get().QuickPasteModifier
	}, func(m domain.QuickPasteModifier) {
		mod := quickPasteMods(m)
		for idx, key := range digitKeys {
			onHistory(mod, key, func() { state.PasteAtIndex(idx, false) })
			onHistory(mod|ui.Shift, key, func() { state.PasteAtIndex(idx, true) })
		}
	})

	// ⌘⌫ 删除选中记录（多选时先确认）。
	onHistory(ui.Cmd, ui.KeyBackspace, func() { state.RequestDelete(state.actionItems()) })

	// Space 打开或关闭空格速览。
	ui.Shortcut(0, ui.KeySpace, func() { state.handleQuickLookKey() })

	// ⌘T 文本工坊入口（携带当前聚焦条目）。
	onHistory(ui.Cmd, ui.KeyT, state.OpenTextWorkshopForSelected)

	// ⌘⇧C 将当前选中条目加入顺序粘贴队列。
	onHistory(ui.Cmd|ui.Shift, ui.KeyC, state.EnqueueSelectedItem)

	// ⌘[ 与 ⌘] 切换上一个 / 下一个分组。
	onHistory(ui.Cmd, ui.KeyBracketLeft, func() { state.CyclePinboard(-1) })
	onHistory(ui.Cmd, ui.KeyBracketRight, func() { state.CyclePinboard(1) })

	// ⌘\ 复位主面板居中，⌘F 与 / 聚焦顶部搜索框，回收站视图内同样可用。
	withoutOverlay := func(fn func()) func() {
		return func() {
			if !state.HasOpenOverlay() {
				fn()
			}
		}
	}
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, withoutOverlay(state.ResetCenter))
	ui.Shortcut(ui.Cmd, ui.KeyF, withoutOverlay(state.FocusSearch))
	ui.Shortcut(0, ui.KeySlash, withoutOverlay(state.FocusSearch))

	// Esc 逐层退出。
	ui.Shortcut(0, ui.KeyEscape, func() {
		state.HandleEscape()
	})
}

/**
 * handlePasteKey 处理回车粘贴：速览处于最上层时粘贴速览条目，否则粘贴列表选中条目。
 * @returns 是否消费了按键。
 */
func (st *PanelState) handlePasteKey(plainText bool) bool {
	if st.canOperateQuickLook() {
		if item := st.QuickLookItem.Peek(); item != nil {
			st.pasteItem(*item, plainText)
			return true
		}
		return false
	}
	if !st.CanOperateHistory() {
		return false
	}
	st.PasteSelected(plainText)
	return true
}

/**
 * handleQuickLookKey 处理空格：速览浏览态关闭速览，历史列表可操作时打开速览。
 * @returns 是否消费了按键。
 */
func (st *PanelState) handleQuickLookKey() bool {
	if st.canOperateQuickLook() || st.CanOperateHistory() {
		st.ToggleQuickLook()
		return true
	}
	return false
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

			// 资料库暂时不可用时常驻，直到恢复：此时列表是旧内容，新复制的也存不进来。
			ui.Show(func() bool { return state.LibraryOffline.Get().Active }, func() {
				settingsErrorBar(state, func() string { return libraryOfflineText(state.LibraryOffline.Get()) })
			})

			// 主体区域：按 ViewMode 在常规历史卡片流与 24 小时回收站视图之间切换。
			ui.Show(func() bool {
				return state.ViewMode.Get() == PanelViewTrash && state.TrashState != nil
			}, func() {
				ui.Column().
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(160), s.Gap(10)).
					Children(func() {
						RenderTrashContent(state.TrashState)
					})
			}, func() {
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
							ui.Show(state.ActivePinboardLockedReactive, func() {
								lockedPinboardPlaceholder(state)
							}, func() {
								emptyHistoryState(state)
							})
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
							borderlessActionButton(state, locales.PanelLoadMore, true, func() {
								state.LoadNextPage()
							})
						})
				})

				// 多选 >= 2 项时展开的无边框批量操作条（含 >= 2 张图片凸显「拼图」入口）。
				BatchSelectionBar(state)
			})

			// 底部键盘流指令条。
			FooterBar(state)

			// 轻量状态提示悬浮条：脱离文档流叠放于底栏上方，防止弹出时向下挤压裁切卡片。
			ui.Show(func() bool {
				// 设置浮层打开时提示改在设置标题下方显示，这里不再从浮层边缘露出半截。
				return strings.TrimSpace(state.ToastMessage.Get()) != "" && !state.SettingsOpen.Get()
			}, func() {
				ui.Row().
					Style(
						s.Position(s.Absolute),
						s.Bottom(48),
						s.Left(20),
						s.Right(20),
						s.Padding(7, 14),
						s.Radius(12),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(10),
						s.Background(bindThemeColor(state, func(t theme.Theme) theme.RGBA {
							return t.FocusedCardBg.Over(t.PanelGlass).Over(t.Background).WithAlpha(0.96)
						})),
						bindCapsuleShadow(state),
					).
					Children(func() {
						ui.Text(state.ToastMessage).Style(
							sansFontAttr(),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.Grow(1),
							s.SingleLine(true),
							s.Ellipsis("…"),
							s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.AccentText })),
						)
						borderlessActionButton(state, locales.PanelDismissNotice, false, func() {
							state.ClearToast()
						})
					})
			})
		})
}

/**
 * panelHiddenDragHandle 渲染主面板顶部 18px 高的隐形窗口拖拽与双击居中热区。
 * 默认完全透明以还原设计稿顶部干净留白，仅在鼠标悬停顶部极窄区域时柔和浮现 36×4 半透明圆角抓手条。
 */
func panelHiddenDragHandle(state *PanelState) {
	ui.Row().
		Label(locales.PanelDragArea).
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
					return locales.PanelNoMatches()
				}
				return locales.PanelEmpty()
			}).Style(
				sansFontAttr(),
				s.FontSize(14),
				s.FontWeight(s.Semibold),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)

			ui.Text(func() string {
				if state.HasActiveFilterReactive() {
					return locales.PanelNoMatchesHint()
				}
				return locales.PanelEmptyHint()
			}).Style(
				s.TextAlign(s.Center),
				sansFontAttr(),
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)

			ui.Show(func() bool {
				return state.HasActiveFilterReactive()
			}, func() {
				borderlessPillButton(state, locales.PanelClearFilters, nil, func() {
					state.ClearSearchAndFilters()
				})
			})
		})
}

/**
 * lockedPinboardPlaceholder 渲染未解锁私密分组的安静占位：锁图标、说明与解锁入口。
 */
func lockedPinboardPlaceholder(state *PanelState) {
	ui.Column().
		Label(locales.PanelLockedGroupLabel).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.MinHeight(220),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(10),
		).
		Children(func() {
			renderSVGIcon(IconLock, 26, bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary }))
			ui.Text(func() string {
				if board, ok := findPinboard(state.Pinboards.Get(), state.ActivePinboardID.Get()); ok {
					return locales.PanelGroupLocked(board.DisplayName())
				}
				return locales.PanelPrivateGroupLocked()
			}).Style(
				sansFontAttr(),
				s.MaxWidth(420),
				s.FontSize(14),
				s.FontWeight(s.Semibold),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextPrimary })),
			)
			ui.Text(locales.PanelUnlockHint).Style(
				sansFontAttr(),
				s.FontSize(12),
				s.TextColor(bindThemeColor(state, func(t theme.Theme) theme.RGBA { return t.TextSecondary })),
			)
			borderlessPillButton(state, locales.PanelUnlockGroup, func() bool { return true }, state.RequestUnlockActivePinboard)
		})
}
