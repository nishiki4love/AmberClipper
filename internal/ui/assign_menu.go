/**
 * @file internal/ui/assign_menu.go
 * @description 条目归组入口：卡片右键菜单、速览与多选条共用的「归入分组」菜单，以及拖拽归类的载荷类型。
 */
package ui

import (
	"log"
	"slices"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * clipDragPayload 是卡片拖拽到分组标签时携带的条目集合。独立类型可避免与其他拖拽源互相接受。
 */
type clipDragPayload struct {
	items []domain.ClipItem
}

/**
 * pinboardMenuIcons 保存菜单用的单色模板图标。光栅化只做一次，系统菜单按文字颜色着色。
 */
type pinboardMenuIcons struct {
	lock, unlock, folder *mygo.MenuIcon
}

var loadPinboardMenuIcons = sync.OnceValue(func() pinboardMenuIcons {
	render := func(svg *ui.SVG) *mygo.MenuIcon {
		icon, err := mygo.NewMenuIconSVG(svg, true)
		if err != nil {
			log.Printf("amberclipper: 生成分组菜单图标失败: %v", err)
			return nil
		}
		return icon
	}
	return pinboardMenuIcons{lock: render(IconLock), unlock: render(IconUnlock), folder: render(IconFolder)}
})

/**
 * buildAssignMenu 列出全部分组与「移出分组」。在菜单打开时构建，读取的是当时的分组与解锁状态。
 * @param m 目标菜单或子菜单。
 * @param items 待归组条目。
 */
func buildAssignMenu(state *PanelState, m *ui.Menu, items []domain.ClipItem) {
	icons := loadPinboardMenuIcons()
	allIn := func(id int64) bool {
		return len(items) > 0 && !slices.ContainsFunc(items, func(it domain.ClipItem) bool { return itemPinboardID(it) != id })
	}
	for _, board := range state.Pinboards.Peek() {
		icon := icons.folder
		if board.IsEncrypted {
			icon = icons.unlock
			if state.IsPinboardLocked(board.ID) {
				icon = icons.lock
			}
		}
		entry := m.Item(board.DisplayName()).Checked(allIn(board.ID)).OnClick(func() {
			state.AssignItemsToPinboard(items, board.ID)
		})
		if icon != nil {
			entry.Icon(icon)
		}
	}
	m.Item(locales.PanelMenuRemoveFromGroup()).Disabled(allIn(0)).OnClick(func() {
		state.AssignItemsToPinboard(items, 0)
	})
}

/**
 * buildCardMenu 构建卡片右键菜单。右键点在多选集合内的卡片上时，归组作用于整个选区。
 */
func buildCardMenu(state *PanelState, m *ui.Menu, item domain.ClipItem) {
	m.Item(locales.PanelMenuPaste()).OnClick(func() { state.pasteItem(item, false) })
	m.Item(locales.PanelMenuPastePlain()).OnClick(func() { state.pasteItem(item, true) })
	m.Item(locales.PanelMenuQuickLook()).OnClick(func() { state.OpenQuickLook(item) })

	targets := state.itemsForAction(item)
	label := locales.PanelMenuAddToGroup()
	if len(targets) > 1 {
		label = locales.PanelMenuAddToGroupCount(len(targets))
	}
	m.Submenu(label, func(sub *ui.Menu) { buildAssignMenu(state, sub, targets) })

	pinLabel := locales.PanelMenuPin()
	if item.IsPinned {
		pinLabel = locales.PanelMenuUnpin()
	}
	m.Item(pinLabel).OnClick(func() {
		if state.Actions.OnTogglePin != nil {
			state.Actions.OnTogglePin(item)
		}
	})
	m.Item(locales.PanelMenuDelete()).Danger().OnClick(func() {
		if state.Actions.OnDelete != nil {
			state.Actions.OnDelete(item)
		}
	})
}
