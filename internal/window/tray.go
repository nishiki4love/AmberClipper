/**
 * @file internal/window/tray.go
 * @description macOS 菜单栏常驻托盘管理器，严格遵循 Product.md 7.2 节精简菜单编排与隐藏状态栏图标规范。
 */
package window

import (
	"sync"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * 托盘菜单项固定 ID 常量，便于运行期精准更新勾选态、快捷键提示或单元测试断言。
 */
const (
	TrayItemCaptureArea    = "tray.capture.area"
	TrayItemCaptureDelayed = "tray.capture.delayed"
	TrayItemCaptureDelay3s = "tray.capture.delay.3s"
	TrayItemCaptureDelay5s = "tray.capture.delay.5s"
	TrayItemCaptureRepeat  = "tray.capture.repeat"
	TrayItemCaptureScroll  = "tray.capture.scroll"
	TrayItemOpenClipboard  = "tray.clipboard.open"
	TrayItemSafeBlur       = "tray.privacy.safe_blur"
	TrayItemPreferences    = "tray.preferences"
	TrayItemCheckUpdates   = "tray.check_updates"
	TrayItemQuit           = "tray.quit"
)

/**
 * 托盘与状态栏交互回调集合。
 * 截图类入口通过清晰钩子解耦，后续里程碑可直接接入屏幕捕获与滚动长截图引擎。
 */
type TrayActions struct {
	/** 区域截图入口。 */
	OnCaptureArea func()
	/** 延时截图入口，seconds 为 3 或 5。 */
	OnCaptureDelayed func(seconds int)
	/** 重复上次区域截图入口。 */
	OnCaptureRepeat func()
	/** 滚动长截图入口。 */
	OnCaptureScroll func()
	/** 打开剪切板主面板入口。 */
	OnOpenClipboard func()
	/** 安全模糊模式开关变更回调。 */
	OnToggleSafeBlur func(enabled bool)
	/** 打开偏好设置窗口入口。 */
	OnOpenPreferences func()
	/** 手动检查更新入口。 */
	OnCheckUpdates func()
	/** 退出应用入口（为空时默认调用 mygo.App.Quit()）。 */
	OnQuit func()
	/** 状态栏图标显隐变更回调（含用户在 macOS 按住 ⌘ 拖出隐藏场景）。 */
	OnVisibilityChanged func(visible bool)
}

/**
 * 抽象原生托盘接口，隔离 *mygo.Tray 以支持无 GUI 单元测试。
 */
type NativeTray interface {
	SetMenu(m *mygo.Menu)
	SetVisible(visible bool)
	Visible() bool
	SetToolTip(tip string)
	SetTitle(title string)
	SetIcon(png []byte, template bool) error
	OnVisibleChange(fn func(visible bool)) (off func())
	Destroy()
}

/**
 * 原生托盘工厂函数签名。
 */
type TrayFactory func(opts mygo.TrayOptions) (NativeTray, error)

/**
 * 菜单栏托盘配置项。
 */
type TrayOptions struct {
	/** 状态栏持久 ID，用于在 macOS 跨重启记忆图标位置。 */
	ID string
	/** 托盘图标 PNG 字节（建议 32x32 Retina 模板图）。 */
	Icon []byte
	/** 是否按 macOS 模板图自动适配深浅色菜单栏，默认 true。 */
	IconIsTemplate *bool
	/** 图标旁可选短标题（通常留空仅显示图标）。 */
	Title string
	/** 悬停提示文案，默认 "AmberClipper"。 */
	ToolTip string
	/** 初始安全模糊模式状态。 */
	SafeBlurEnabled bool
	/** 初始是否隐藏状态栏图标。 */
	HideStatusIcon bool
	/** 初始菜单项快捷键显示映射（缺省按 Product.md 7.1 节填充）。 */
	Accelerators map[ShortcutAction]string
	/** 菜单动作回调集合。 */
	Actions TrayActions
	/** 自定义托盘工厂（测试时注入 mock，生产环境留空使用 mygo.NewTray）。 */
	Factory TrayFactory
}

/**
 * 菜单栏托盘管理器。
 * 负责构建 Product.md 7.2 节规定的精简菜单、同步安全模糊勾选状态、动态刷新快捷键提示以及切换隐藏状态栏图标。
 */
type TrayManager struct {
	mu           sync.Mutex
	opts         TrayOptions
	tray         NativeTray
	menu         *mygo.Menu
	safeBlur     bool
	hidden       bool
	accelerators map[ShortcutAction]string
	cleanups     []func()
}

/**
 * 将 macOS 应用配置为菜单栏常驻形态（默认不在程序坞显示图标）。
 * 底层调用 MyGo v1.0.0-beta.19 的 App.SetActivationPolicy(mygo.ActivationPolicyAccessory)。
 */
func ConfigureMenuBarApp() {
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
}

/**
 * 返回开启“隐藏状态栏图标”前的用户提示文案（对齐 Product.md 7.2 节要求）。
 * @param {string} panelShortcut 当前呼出主面板的快捷键展示文本（为空默认 ⌘⇧V）。
 * @returns {string} 当前界面语言的提示说明。
 */
func HideStatusIconNotice(panelShortcut string) string {
	if panelShortcut == "" {
		panelShortcut = "⌘⇧V"
	}
	return locales.TrayHideNotice(panelShortcut)
}

/**
 * 创建并初始化菜单栏托盘管理器。
 * 须在 mygo.App.WhenReady 之后调用（或在单元测试中传入 mock Factory）。
 * @param {TrayOptions} opts 托盘配置与回调。
 * @returns {*TrayManager, error} 初始化后的托盘管理器与可能的错误。
 */
func NewTrayManager(opts TrayOptions) (*TrayManager, error) {
	if opts.ID == "" {
		opts.ID = "amberclipper.menubar"
	}
	if opts.ToolTip == "" {
		opts.ToolTip = "AmberClipper"
	}
	isTemplate := true
	if opts.IconIsTemplate != nil {
		isTemplate = *opts.IconIsTemplate
	}
	factory := opts.Factory
	if factory == nil {
		factory = mygoTrayFactory
	}

	accMap := defaultTrayAccelerators()
	for k, v := range opts.Accelerators {
		if v != "" {
			accMap[k] = v
		}
	}

	tm := &TrayManager{
		opts:         opts,
		safeBlur:     opts.SafeBlurEnabled,
		hidden:       opts.HideStatusIcon,
		accelerators: accMap,
	}
	tm.menu = tm.buildMenu()

	tray, err := factory(mygo.TrayOptions{
		ID:             opts.ID,
		Icon:           opts.Icon,
		IconIsTemplate: isTemplate,
		Title:          opts.Title,
		ToolTip:        opts.ToolTip,
		Removable:      true,
		Menu:           tm.menu,
	})
	if err != nil {
		return nil, err
	}
	tm.tray = tray

	if off := tray.OnVisibleChange(func(visible bool) {
		tm.mu.Lock()
		nextHidden := !visible
		changed := tm.hidden != nextHidden
		tm.hidden = nextHidden
		cb := tm.opts.Actions.OnVisibilityChanged
		tm.mu.Unlock()
		if changed && cb != nil {
			cb(visible)
		}
	}); off != nil {
		tm.cleanups = append(tm.cleanups, off)
	}

	if opts.HideStatusIcon {
		tray.SetVisible(false)
	}

	return tm, nil
}

/**
 * trayLabels 为各菜单项的文案来源，构建菜单与切换语言后重新设置都以此为准。
 */
var trayLabels = map[string]func() string{
	TrayItemCaptureArea:    locales.TrayCaptureArea,
	TrayItemCaptureDelayed: locales.TrayCaptureDelayed,
	TrayItemCaptureDelay3s: func() string { return locales.TrayCaptureIn(3) },
	TrayItemCaptureDelay5s: func() string { return locales.TrayCaptureIn(5) },
	TrayItemCaptureRepeat:  locales.TrayCaptureRepeat,
	TrayItemCaptureScroll:  locales.TrayCaptureScroll,
	TrayItemOpenClipboard:  locales.TrayOpenClipboard,
	TrayItemSafeBlur:       locales.TrayPrivacyBlur,
	TrayItemPreferences:    locales.TrayPreferences,
	TrayItemCheckUpdates:   locales.TrayCheckUpdates,
	TrayItemQuit:           locales.TrayQuit,
}

/**
 * Relabel 以当前界面语言重新设置全部菜单项与悬停提示，勾选态与快捷键保持不变。
 */
func (tm *TrayManager) Relabel(toolTip string) {
	tm.mu.Lock()
	menu, tray := tm.menu, tm.tray
	tm.mu.Unlock()
	for id, label := range trayLabels {
		if item := menu.ItemByID(id); item != nil {
			item.SetLabel(label())
		}
	}
	if tray != nil {
		tray.SetToolTip(toolTip)
	}
}

/**
 * 构建对齐 Product.md 7.2 节的精简托盘菜单模板。
 * @returns {*mygo.Menu} 已构建的 MyGo 菜单对象。
 */
func (tm *TrayManager) buildMenu() *mygo.Menu {
	items := []*mygo.MenuItem{
		{
			ID:          TrayItemCaptureArea,
			Label:       trayLabels[TrayItemCaptureArea](),
			Accelerator: tm.accelerators[ActionCaptureArea],
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnCaptureArea; fn != nil {
					fn()
				}
			},
		},
		{
			ID:    TrayItemCaptureDelayed,
			Label: trayLabels[TrayItemCaptureDelayed](),
			Type:  mygo.MenuItemSubmenu,
			Submenu: []*mygo.MenuItem{
				{
					ID:    TrayItemCaptureDelay3s,
					Label: trayLabels[TrayItemCaptureDelay3s](),
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						if fn := tm.opts.Actions.OnCaptureDelayed; fn != nil {
							fn(3)
						}
					},
				},
				{
					ID:    TrayItemCaptureDelay5s,
					Label: trayLabels[TrayItemCaptureDelay5s](),
					Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						if fn := tm.opts.Actions.OnCaptureDelayed; fn != nil {
							fn(5)
						}
					},
				},
			},
		},
		{
			ID:          TrayItemCaptureRepeat,
			Label:       trayLabels[TrayItemCaptureRepeat](),
			Accelerator: tm.accelerators[ActionCaptureRepeat],
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnCaptureRepeat; fn != nil {
					fn()
				}
			},
		},
		{
			ID:          TrayItemCaptureScroll,
			Label:       trayLabels[TrayItemCaptureScroll](),
			Accelerator: tm.accelerators[ActionCaptureScroll],
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnCaptureScroll; fn != nil {
					fn()
				}
			},
		},
		mygo.Separator(),
		{
			ID:          TrayItemOpenClipboard,
			Label:       trayLabels[TrayItemOpenClipboard](),
			Accelerator: tm.accelerators[ActionPanelToggle],
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnOpenClipboard; fn != nil {
					fn()
				}
			},
		},
		{
			ID:      TrayItemSafeBlur,
			Label:   trayLabels[TrayItemSafeBlur](),
			Type:    mygo.MenuItemCheckbox,
			Checked: tm.safeBlur,
			Click: func(item *mygo.MenuItem, _ *mygo.Window) {
				tm.mu.Lock()
				next := item.IsChecked()
				tm.safeBlur = next
				cb := tm.opts.Actions.OnToggleSafeBlur
				tm.mu.Unlock()
				if cb != nil {
					cb(next)
				}
			},
		},
		mygo.Separator(),
		{
			ID:          TrayItemPreferences,
			Label:       trayLabels[TrayItemPreferences](),
			Accelerator: "Cmd+,",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnOpenPreferences; fn != nil {
					fn()
				}
			},
		},
		{
			ID:    TrayItemCheckUpdates,
			Label: trayLabels[TrayItemCheckUpdates](),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnCheckUpdates; fn != nil {
					fn()
				}
			},
		},
		mygo.Separator(),
		{
			ID:          TrayItemQuit,
			Label:       trayLabels[TrayItemQuit](),
			Accelerator: "Cmd+Q",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if fn := tm.opts.Actions.OnQuit; fn != nil {
					fn()
					return
				}
				mygo.App.Quit()
			},
		},
	}
	return mygo.NewMenu(items)
}

/**
 * 返回托盘当前绑定的菜单实例（可供测试校验菜单结构与触发菜单回调）。
 * @returns {*mygo.Menu} 当前托盘菜单。
 */
func (tm *TrayManager) Menu() *mygo.Menu {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.menu
}

/**
 * 同步更新托盘菜单中的“安全模糊模式”勾选状态。
 * @param {bool} enabled true 表示开启安全模糊，false 表示关闭。
 */
func (tm *TrayManager) SetSafeBlur(enabled bool) {
	tm.mu.Lock()
	tm.safeBlur = enabled
	item := tm.menu.ItemByID(TrayItemSafeBlur)
	tm.mu.Unlock()

	if item != nil {
		item.SetChecked(enabled)
	}
}

/**
 * 查询当前安全模糊模式勾选状态。
 * @returns {bool} 是否开启安全模糊。
 */
func (tm *TrayManager) SafeBlurEnabled() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.safeBlur
}

/**
 * 切换“隐藏状态栏图标”设置。
 * 仅在状态实际变化时触发一次 OnVisibilityChanged，避免底层 SetVisible 同步触发 OnVisibleChange 造成重复派发。
 * @param {bool} hidden true 隐藏菜单栏图标，false 显示图标。
 */
func (tm *TrayManager) SetHidden(hidden bool) {
	tm.mu.Lock()
	changed := tm.hidden != hidden
	tm.hidden = hidden
	tray := tm.tray
	cb := tm.opts.Actions.OnVisibilityChanged
	tm.mu.Unlock()

	if tray != nil {
		tray.SetVisible(!hidden)
	}
	if changed && cb != nil {
		cb(!hidden)
	}
}

/**
 * 查询状态栏图标当前是否被隐藏。
 * @returns {bool} 隐藏时返回 true。
 */
func (tm *TrayManager) IsHidden() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.hidden
}

/**
 * 动态刷新托盘菜单中各动作对应的快捷键显示文本（用户在设置中自定义快捷键后调用）。
 * @param {map[ShortcutAction]string} bindings 最新快捷键映射表。
 */
func (tm *TrayManager) UpdateAccelerators(bindings map[ShortcutAction]string) {
	actionToItem := map[ShortcutAction]string{
		ActionCaptureArea:   TrayItemCaptureArea,
		ActionCaptureRepeat: TrayItemCaptureRepeat,
		ActionCaptureScroll: TrayItemCaptureScroll,
		ActionPanelToggle:   TrayItemOpenClipboard,
	}

	tm.mu.Lock()
	menu := tm.menu
	for action, acc := range bindings {
		tm.accelerators[action] = acc
	}
	tm.mu.Unlock()

	for action, itemID := range actionToItem {
		if acc, ok := bindings[action]; ok {
			if item := menu.ItemByID(itemID); item != nil {
				item.SetAccelerator(acc)
			}
		}
	}
}

/**
 * 销毁托盘图标并清理全部事件订阅。
 */
func (tm *TrayManager) Destroy() {
	tm.mu.Lock()
	cleanups := tm.cleanups
	tm.cleanups = nil
	tray := tm.tray
	tm.tray = nil
	tm.mu.Unlock()

	for _, off := range cleanups {
		if off != nil {
			off()
		}
	}
	if tray != nil {
		tray.Destroy()
	}
}

/**
 * 返回托盘菜单默认展示的快捷键映射（与 Product.md 7.1 节一致）。
 * @returns {map[ShortcutAction]string} 默认快捷键映射。
 */
func defaultTrayAccelerators() map[ShortcutAction]string {
	return map[ShortcutAction]string{
		ActionCaptureArea:   "Cmd+Shift+A",
		ActionCaptureRepeat: "Cmd+Shift+D",
		ActionCaptureScroll: "Alt+C",
		ActionPanelToggle:   "Cmd+Shift+V",
	}
}

// ---------- MyGo v1.0.0-beta.19 原生托盘适配层 ----------

func mygoTrayFactory(opts mygo.TrayOptions) (NativeTray, error) {
	t, err := mygo.NewTray(opts)
	if err != nil {
		return nil, err
	}
	return &mygoTrayAdapter{t: t}, nil
}

type mygoTrayAdapter struct {
	t *mygo.Tray
}

func (a *mygoTrayAdapter) SetMenu(m *mygo.Menu)                    { a.t.SetMenu(m) }
func (a *mygoTrayAdapter) SetVisible(visible bool)                 { a.t.SetVisible(visible) }
func (a *mygoTrayAdapter) Visible() bool                           { return a.t.Visible() }
func (a *mygoTrayAdapter) SetToolTip(tip string)                   { a.t.SetToolTip(tip) }
func (a *mygoTrayAdapter) SetTitle(title string)                   { a.t.SetTitle(title) }
func (a *mygoTrayAdapter) SetIcon(png []byte, template bool) error { return a.t.SetIcon(png, template) }
func (a *mygoTrayAdapter) OnVisibleChange(fn func(bool)) func()    { return a.t.OnVisibleChange(fn) }
func (a *mygoTrayAdapter) Destroy()                                { a.t.Destroy() }
