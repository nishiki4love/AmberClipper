/**
 * @file internal/window/shortcuts.go
 * @description 基于 MyGo v1.0.0-beta.19 GlobalShortcut 的全局快捷键注册器与冲突检测管理器。
 * 默认键位完整对齐 Product.md 7.1 节，并通过后端接口支持无 GUI 单元测试。
 */
package window

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

/**
 * 全局快捷键动作唯一标识符。
 */
type ShortcutAction string

const (
	/** 区域截图：默认 ⌘⇧A。 */
	ActionCaptureArea ShortcutAction = "capture.area"
	/** 重复上次区域截图：默认 ⌘⇧D。 */
	ActionCaptureRepeat ShortcutAction = "capture.repeat"
	/** 滚动长截图：默认 ⌥C。 */
	ActionCaptureScroll ShortcutAction = "capture.scroll"
	/** 截图并直接离线 OCR：默认 ⌘⇧T。 */
	ActionCaptureOCR ShortcutAction = "capture.ocr"
	/** 呼出 / 隐藏剪贴板主面板：默认 ⌘⇧V。 */
	ActionPanelToggle ShortcutAction = "panel.toggle"
	/** 全局纯文本直贴当前最新项（不弹面板）：默认 ⌘⌥⇧V。 */
	ActionPastePlainLatest ShortcutAction = "clipboard.paste_plain"
	/** 光标极速列表：默认 ⌥V。 */
	ActionCursorQuickList ShortcutAction = "clipboard.cursor_list"
	/** 固定面板 / 复位回屏幕居中：默认 ⌘\。 */
	ActionPanelPinOrReset ShortcutAction = "panel.pin_or_reset"
	/** 切换上一个分组：默认 ⌘[。 */
	ActionPinboardPrev ShortcutAction = "pinboard.prev"
	/** 切换下一个分组：默认 ⌘]。 */
	ActionPinboardNext ShortcutAction = "pinboard.next"
	/** 解除或切换桌面贴图鼠标穿透对照模式：默认 ⌘⌥⇧P。 */
	ActionPinToggleClickThrough ShortcutAction = "pin.toggle_click_through"
)

/**
 * 单条全局快捷键定义规格。
 */
type ShortcutSpec struct {
	/** 动作标识。 */
	Action ShortcutAction
	/** 所属功能模块（如“截图”或“剪切板”）。 */
	Module string
	/** MyGo 加速器表达式（如 "Cmd+Shift+V"、"Alt+C"、"Cmd+\\"）。 */
	Accelerator string
	/** 面向 macOS 用户的符号展示文本（如 "⌘⇧V"）。 */
	Display string
	/** 中文功能描述。 */
	Description string
}

/**
 * 返回 Product.md 7.1 节规定的全部默认全局快捷键规格。
 * @returns {[]ShortcutSpec} 默认快捷键规格有序列表。
 */
func DefaultShortcutSpecs() []ShortcutSpec {
	return []ShortcutSpec{
		{
			Action:      ActionCaptureArea,
			Module:      "截图",
			Accelerator: "Cmd+Shift+A",
			Display:     "⌘⇧A",
			Description: "区域截图",
		},
		{
			Action:      ActionCaptureRepeat,
			Module:      "截图",
			Accelerator: "Cmd+Shift+D",
			Display:     "⌘⇧D",
			Description: "重复上次区域截图",
		},
		{
			Action:      ActionCaptureScroll,
			Module:      "截图",
			Accelerator: "Alt+C",
			Display:     "⌥C",
			Description: "滚动长截图",
		},
		{
			Action:      ActionCaptureOCR,
			Module:      "截图",
			Accelerator: "Cmd+Shift+T",
			Display:     "⌘⇧T",
			Description: "截图并直接离线 OCR",
		},
		{
			Action:      ActionPanelToggle,
			Module:      "剪切板",
			Accelerator: "Cmd+Shift+V",
			Display:     "⌘⇧V",
			Description: "呼出或隐藏主面板",
		},
		{
			Action:      ActionPastePlainLatest,
			Module:      "剪切板",
			Accelerator: "Cmd+Alt+Shift+V",
			Display:     "⌘⌥⇧V",
			Description: "全局纯文本直贴当前最新项",
		},
		{
			Action:      ActionCursorQuickList,
			Module:      "剪切板",
			Accelerator: "Alt+V",
			Display:     "⌥V",
			Description: "光标极速列表",
		},
		{
			Action:      ActionPanelPinOrReset,
			Module:      "剪切板",
			Accelerator: `Cmd+\`,
			Display:     `⌘\`,
			Description: "固定面板或复位回屏幕居中",
		},
		{
			Action:      ActionPinboardPrev,
			Module:      "剪切板",
			Accelerator: "Cmd+[",
			Display:     "⌘[",
			Description: "切换上一个分组",
		},
		{
			Action:      ActionPinboardNext,
			Module:      "剪切板",
			Accelerator: "Cmd+]",
			Display:     "⌘]",
			Description: "切换下一个分组",
		},
		{
			Action:      ActionPinToggleClickThrough,
			Module:      "贴图",
			Accelerator: "Cmd+Alt+Shift+P",
			Display:     "⌘⌥⇧P",
			Description: "解除或切换贴图鼠标穿透",
		},
	}
}

/**
 * 快捷绑定注册结果与冲突诊断详情。
 */
type ShortcutRegistrationStatus struct {
	/** 对应的动作标识。 */
	Action ShortcutAction
	/** 申请注册的加速器字符串。 */
	Accelerator string
	/** 是否已成功向系统注册。 */
	Registered bool
	/** 是否存在键位冲突（包含应用内重复绑定与系统/其他应用占用）。 */
	Conflict bool
	/** 若为应用内冲突，标明已被哪个动作占用。 */
	ConflictWith ShortcutAction
	/** 注册失败或冲突时的错误详情。 */
	Error string
}

/**
 * 抽象全局快捷键后端接口，隔离 mygo.GlobalShortcut 以便无头单元测试。
 */
type ShortcutBackend interface {
	RegisterWith(acc string, opts mygo.GlobalShortcutOptions, fn func()) error
	Unregister(acc string)
	UnregisterAll()
	IsRegistered(acc string) bool
}

type shortcutEntry struct {
	spec    ShortcutSpec
	handler func()
	status  ShortcutRegistrationStatus
}

/**
 * 全局快捷键管理器。
 * 负责批量注册默认键位、检测内部与系统级冲突、动态换绑及一键恢复默认。
 */
type ShortcutManager struct {
	mu       sync.Mutex
	backend  ShortcutBackend
	entries  map[ShortcutAction]*shortcutEntry
	order    []ShortcutAction
	byNorm   map[string]ShortcutAction
	defaults map[ShortcutAction]ShortcutSpec
}

/**
 * 创建全局快捷键管理器。
 * @param {ShortcutBackend} backend 快捷键底层实现；传入 nil 时默认使用 mygo.GlobalShortcut。
 * @returns {*ShortcutManager} 快捷键管理器实例。
 */
func NewShortcutManager(backend ShortcutBackend) *ShortcutManager {
	if backend == nil {
		backend = mygoShortcutBackend{}
	}
	defs := DefaultShortcutSpecs()
	defMap := make(map[ShortcutAction]ShortcutSpec, len(defs))
	for _, s := range defs {
		defMap[s.Action] = s
	}
	return &ShortcutManager{
		backend:  backend,
		entries:  make(map[ShortcutAction]*shortcutEntry),
		byNorm:   make(map[string]ShortcutAction),
		defaults: defMap,
	}
}

/**
 * 批量注册 Product.md 7.1 节规定的全部默认全局快捷键。
 * 未在 handlers 中提供回调的动作也会记录为未注册状态或按需跳过（传入 nil 回调的动作仅保留空实现以支持占位注册）。
 * @param {map[ShortcutAction]func()} handlers 动作与触发回调映射表。
 * @returns {[]ShortcutRegistrationStatus} 每条快捷键的注册与冲突结果列表。
 */
func (sm *ShortcutManager) RegisterDefaults(handlers map[ShortcutAction]func()) []ShortcutRegistrationStatus {
	specs := DefaultShortcutSpecs()
	results := make([]ShortcutRegistrationStatus, 0, len(specs))
	for _, spec := range specs {
		fn := handlers[spec.Action]
		if fn == nil {
			fn = func() {}
		}
		results = append(results, sm.Register(spec, fn))
	}
	return results
}

/**
 * 注册或更新单条全局快捷键，自动执行应用内重复检测与系统占用冲突归类。
 * @param {ShortcutSpec} spec 快捷键规格。
 * @param {func()} handler 触发回调（须在主线程快速执行）。
 * @returns {ShortcutRegistrationStatus} 注册结果与冲突详情。
 */
func (sm *ShortcutManager) Register(spec ShortcutSpec, handler func()) ShortcutRegistrationStatus {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if handler == nil {
		handler = func() {}
	}
	norm := normalizeAccelerator(spec.Accelerator)
	if norm == "" {
		st := ShortcutRegistrationStatus{
			Action:      spec.Action,
			Accelerator: spec.Accelerator,
			Registered:  false,
			Error:       "快捷键表达式不能为空",
		}
		sm.upsertEntryLocked(spec, handler, st)
		return st
	}

	// 检查应用内其他动作是否已经绑定了相同快捷键。
	if owner, exists := sm.byNorm[norm]; exists && owner != spec.Action {
		st := ShortcutRegistrationStatus{
			Action:       spec.Action,
			Accelerator:  spec.Accelerator,
			Registered:   false,
			Conflict:     true,
			ConflictWith: owner,
			Error:        fmt.Sprintf("快捷键 %s 已被 %s 占用", spec.Accelerator, owner),
		}
		sm.upsertEntryLocked(spec, handler, st)
		return st
	}

	// 若当前动作之前已绑定了其他键位，先释放旧绑定。
	if prev, ok := sm.entries[spec.Action]; ok && prev.status.Registered {
		prevNorm := normalizeAccelerator(prev.spec.Accelerator)
		sm.backend.Unregister(prev.spec.Accelerator)
		if sm.byNorm[prevNorm] == spec.Action {
			delete(sm.byNorm, prevNorm)
		}
	}

	err := sm.backend.RegisterWith(spec.Accelerator, mygo.GlobalShortcutOptions{
		ID:          string(spec.Action),
		Description: spec.Description,
	}, handler)
	if err != nil {
		st := ShortcutRegistrationStatus{
			Action:      spec.Action,
			Accelerator: spec.Accelerator,
			Registered:  false,
			Conflict:    isSystemConflictError(err),
			Error:       err.Error(),
		}
		sm.upsertEntryLocked(spec, handler, st)
		return st
	}

	st := ShortcutRegistrationStatus{
		Action:      spec.Action,
		Accelerator: spec.Accelerator,
		Registered:  true,
	}
	sm.byNorm[norm] = spec.Action
	sm.upsertEntryLocked(spec, handler, st)
	return st
}

/**
 * ShortcutBinding 为一次批量注册中的单条热键。
 */
type ShortcutBinding struct {
	Spec    ShortcutSpec
	Handler func()
}

/**
 * ReplaceAll 先注销全部热键再按顺序注册新集合。
 * 逐条改绑会在两个动作互换键位时误报冲突，也会残留已解绑的单条内容热键，因此统一整体替换。
 * @param {[]ShortcutBinding} bindings 完整的新热键集合。
 * @returns {[]ShortcutRegistrationStatus} 每条热键的注册结果。
 */
func (sm *ShortcutManager) ReplaceAll(bindings []ShortcutBinding) []ShortcutRegistrationStatus {
	sm.UnregisterAll()
	sm.mu.Lock()
	sm.entries = make(map[ShortcutAction]*shortcutEntry, len(bindings))
	sm.order = nil
	sm.mu.Unlock()

	results := make([]ShortcutRegistrationStatus, 0, len(bindings))
	for _, b := range bindings {
		results = append(results, sm.Register(b.Spec, b.Handler))
	}
	return results
}

/**
 * 在保留原有触发回调的前提下，将指定动作改绑为新的快捷键。
 * @param {ShortcutAction} action 待改绑的动作标识。
 * @param {string} newAccelerator 新的 MyGo 加速器表达式。
 * @returns {ShortcutRegistrationStatus} 改绑结果与冲突详情。
 */
func (sm *ShortcutManager) UpdateBinding(action ShortcutAction, newAccelerator string) ShortcutRegistrationStatus {
	sm.mu.Lock()
	entry, ok := sm.entries[action]
	var spec ShortcutSpec
	var handler func()
	if ok {
		spec = entry.spec
		handler = entry.handler
	} else if def, hasDef := sm.defaults[action]; hasDef {
		spec = def
		handler = func() {}
	} else {
		spec = ShortcutSpec{Action: action}
		handler = func() {}
	}
	sm.mu.Unlock()

	spec.Accelerator = newAccelerator
	return sm.Register(spec, handler)
}

/**
 * 一键恢复全部默认快捷键并保留已绑定的回调函数。
 * @returns {[]ShortcutRegistrationStatus} 恢复后的注册结果列表。
 */
func (sm *ShortcutManager) ResetDefaults() []ShortcutRegistrationStatus {
	sm.mu.Lock()
	savedHandlers := make(map[ShortcutAction]func(), len(sm.entries))
	for action, entry := range sm.entries {
		savedHandlers[action] = entry.handler
	}
	sm.backend.UnregisterAll()
	sm.entries = make(map[ShortcutAction]*shortcutEntry)
	sm.order = nil
	sm.byNorm = make(map[string]ShortcutAction)
	sm.mu.Unlock()

	return sm.RegisterDefaults(savedHandlers)
}

/**
 * 注销指定动作的全局快捷键。
 * @param {ShortcutAction} action 动作标识。
 */
func (sm *ShortcutManager) Unregister(action ShortcutAction) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	entry, ok := sm.entries[action]
	if !ok {
		return
	}
	if entry.status.Registered {
		sm.backend.Unregister(entry.spec.Accelerator)
		norm := normalizeAccelerator(entry.spec.Accelerator)
		if sm.byNorm[norm] == action {
			delete(sm.byNorm, norm)
		}
		entry.status.Registered = false
	}
}

/**
 * 注销当前管理器维护的全部全局快捷键。
 */
func (sm *ShortcutManager) UnregisterAll() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.backend.UnregisterAll()
	for _, entry := range sm.entries {
		entry.status.Registered = false
	}
	sm.byNorm = make(map[string]ShortcutAction)
}

/**
 * 返回全部动作的当前注册状态列表（保持注册顺序）。
 * @returns {[]ShortcutRegistrationStatus} 注册状态快照。
 */
func (sm *ShortcutManager) Statuses() []ShortcutRegistrationStatus {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	out := make([]ShortcutRegistrationStatus, 0, len(sm.order))
	for _, action := range sm.order {
		if entry, ok := sm.entries[action]; ok {
			out = append(out, entry.status)
		}
	}
	return out
}

/**
 * 筛选并返回所有存在键位冲突的注册项，供设置界面或权限引导提示用户解决。
 * @returns {[]ShortcutRegistrationStatus} 冲突列表。
 */
func (sm *ShortcutManager) Conflicts() []ShortcutRegistrationStatus {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	var out []ShortcutRegistrationStatus
	for _, action := range sm.order {
		if entry, ok := sm.entries[action]; ok && entry.status.Conflict {
			out = append(out, entry.status)
		}
	}
	return out
}

/**
 * 返回当前全部已生效快捷键的动作映射表，可直接传给 TrayManager.UpdateAccelerators。
 * @returns {map[ShortcutAction]string} 动作到加速器字符串的映射。
 */
func (sm *ShortcutManager) Accelerators() map[ShortcutAction]string {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	out := make(map[ShortcutAction]string, len(sm.entries))
	for action, entry := range sm.entries {
		if entry.status.Registered {
			out[action] = entry.spec.Accelerator
		}
	}
	return out
}

func (sm *ShortcutManager) upsertEntryLocked(spec ShortcutSpec, handler func(), st ShortcutRegistrationStatus) {
	if _, exists := sm.entries[spec.Action]; !exists {
		sm.order = append(sm.order, spec.Action)
	}
	sm.entries[spec.Action] = &shortcutEntry{
		spec:    spec,
		handler: handler,
		status:  st,
	}
}

/**
 * 规范化快捷键字符串用于冲突去重比较（统一修饰键顺序与大小写，兼容 Cmd/Command/Super/CmdOrCtrl）。
 * @param {string} acc 原始加速器字符串。
 * @returns {string} 规范化键名，空串表示无效输入。
 */
func normalizeAccelerator(acc string) string {
	trimmed := strings.TrimSpace(acc)
	if trimmed == "" {
		return ""
	}
	var rawParts []string
	if trimmed == "+" {
		rawParts = []string{"+"}
	} else if strings.HasSuffix(trimmed, "++") {
		rawParts = append(strings.Split(trimmed[:len(trimmed)-2], "+"), "+")
	} else {
		rawParts = strings.Split(trimmed, "+")
	}

	var mods []string
	modSeen := make(map[string]bool)
	var key string

	for i, part := range rawParts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		isLast := i == len(rawParts)-1
		if !isLast {
			m := canonicalModifier(p)
			if !modSeen[m] {
				modSeen[m] = true
				mods = append(mods, m)
			}
			continue
		}
		key = strings.ToLower(p)
	}
	if key == "" {
		return ""
	}
	sort.Strings(mods)
	if len(mods) == 0 {
		return key
	}
	return strings.Join(mods, "+") + "+" + key
}

func canonicalModifier(mod string) string {
	switch strings.ToLower(mod) {
	case "cmd", "command", "super", "meta", "win", "cmdorctrl", "commandorcontrol":
		return "super"
	case "ctrl", "control":
		return "ctrl"
	case "alt", "option", "altgr":
		return "alt"
	case "shift":
		return "shift"
	default:
		return strings.ToLower(mod)
	}
}

/**
 * 判断底层系统注册错误是否属于快捷键冲突（已被本应用或其他系统应用占用）。
 * @param {error} err 底层注册返回的错误。
 * @returns {bool} 冲突类错误返回 true。
 */
func isSystemConflictError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already registered") ||
		strings.Contains(msg, "used by another") ||
		strings.Contains(msg, "conflict") ||
		strings.Contains(msg, "in use")
}

// ---------- MyGo v1.0.0-beta.19 全局快捷键原生适配层 ----------

type mygoShortcutBackend struct{}

func (mygoShortcutBackend) RegisterWith(acc string, opts mygo.GlobalShortcutOptions, fn func()) error {
	return mygo.GlobalShortcut.RegisterWith(acc, opts, fn)
}

func (mygoShortcutBackend) Unregister(acc string) {
	mygo.GlobalShortcut.Unregister(acc)
}

func (mygoShortcutBackend) UnregisterAll() {
	mygo.GlobalShortcut.UnregisterAll()
}

func (mygoShortcutBackend) IsRegistered(acc string) bool {
	return mygo.GlobalShortcut.IsRegistered(acc)
}
