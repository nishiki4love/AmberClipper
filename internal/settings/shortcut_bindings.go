package settings

import (
	"fmt"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * ShortcutOwner 标识一个全局按键组合的归属方：全局动作（Action 非空）或单条记录绑定（ClipID 大于 0）。
 * 两类归属共享同一系统级键位空间，冲突检测必须统一处理。
 */
type ShortcutOwner struct {
	Action domain.ShortcutAction
	ClipID int64
}

/**
 * ShortcutError 为键位校验失败错误：Error 返回可直接展示的简体中文说明，底层分类通过 errors.Is 判断。
 */
type ShortcutError struct {
	Message string
	Cause   error
}

/** Error 返回面向用户的说明文案。 */
func (e *ShortcutError) Error() string { return e.Message }

/** Unwrap 返回底层领域错误分类。 */
func (e *ShortcutError) Unwrap() error { return e.Cause }

func shortcutErrorf(cause error, format string, args ...any) error {
	return &ShortcutError{Message: fmt.Sprintf(format, args...), Cause: cause}
}

/**
 * reservedShortcuts 列出不可注册为全局热键的系统通用编辑与窗口组合。
 * 全局热键会在所有应用之前截获按键：占用 ⌘V 会让模拟粘贴失效，占用 ⌘C 会让复制失效。
 */
var reservedShortcuts = map[string]string{
	"⌘C":     "复制",
	"⌘V":     "粘贴",
	"⌘X":     "剪切",
	"⌘A":     "全选",
	"⌘Z":     "撤销",
	"⌘⇧Z":    "重做",
	"⌘S":     "保存",
	"⌘Q":     "退出应用",
	"⌘W":     "关闭窗口",
	"⌘H":     "隐藏应用",
	"⌘M":     "最小化窗口",
	"⌘⇥":     "切换应用",
	"⌘Space": "聚焦搜索",
}

/**
 * FindShortcutOwner 在全局动作与单条记录绑定中查找已占用 combo 的归属方，忽略 self 自身。
 * @param cfg 当前偏好设置快照。
 * @param combo 候选按键组合。
 * @param self 正在改绑的归属方。
 * @returns 占用者与是否存在占用。
 */
func FindShortcutOwner(cfg domain.AppSettings, combo string, self ShortcutOwner) (ShortcutOwner, bool) {
	norm := NormalizeShortcut(combo)
	if norm == "" {
		return ShortcutOwner{}, false
	}
	if conflict, found := DetectShortcutConflict(cfg.GlobalShortcuts, self.Action, norm); found {
		return ShortcutOwner{Action: conflict.ConflictWith}, true
	}
	for _, b := range cfg.ItemShortcuts {
		if b.ClipID != self.ClipID && NormalizeShortcut(b.Shortcut) == norm {
			return ShortcutOwner{ClipID: b.ClipID}, true
		}
	}
	return ShortcutOwner{}, false
}

/**
 * ValidateShortcutCandidate 校验候选组合能否分配给 self，错误文案可直接展示给用户。
 * 依次拒绝：空组合、系统保留组合、已被其他动作或记录占用的组合。
 * @param cfg 当前偏好设置快照。
 * @param self 正在改绑的归属方。
 * @param combo 候选按键组合。
 * @returns 可用返回 nil；占用时返回包装 domain.ErrDuplicateShortcut 的错误。
 */
func ValidateShortcutCandidate(cfg domain.AppSettings, self ShortcutOwner, combo string) error {
	norm := NormalizeShortcut(combo)
	if norm == "" {
		return shortcutErrorf(domain.ErrInvalidArgument, "快捷键不能为空")
	}
	if use, reserved := reservedShortcuts[norm]; reserved {
		return shortcutErrorf(domain.ErrInvalidArgument, "%s 是系统“%s”组合，不能占用", norm, use)
	}
	owner, taken := FindShortcutOwner(cfg, norm, self)
	if !taken {
		return nil
	}
	if owner.Action != "" {
		return shortcutErrorf(domain.ErrDuplicateShortcut, "%s 已用于“%s”", norm, owner.Action.Label())
	}
	return shortcutErrorf(domain.ErrDuplicateShortcut, "%s 已绑定到另一条记录", norm)
}

/**
 * AssignItemShortcut 为记录绑定专属快捷键；记录已有绑定时原位替换，保持设置页列表顺序稳定。
 * @param cfg 待修改的设置草稿。
 * @param clipID 剪贴板记录 ID。
 * @param combo 已通过 ValidateShortcutCandidate 的组合。
 */
func AssignItemShortcut(cfg *domain.AppSettings, clipID int64, combo string) {
	norm := NormalizeShortcut(combo)
	if clipID <= 0 || norm == "" {
		return
	}
	for i := range cfg.ItemShortcuts {
		if cfg.ItemShortcuts[i].ClipID == clipID {
			cfg.ItemShortcuts[i].Shortcut = norm
			return
		}
	}
	cfg.ItemShortcuts = append(cfg.ItemShortcuts, domain.ItemShortcut{ClipID: clipID, Shortcut: norm})
}

/**
 * RetainItemShortcuts 仅保留 keep 返回 true 的记录绑定，用于解绑或清理已删除记录的失效绑定。
 */
func RetainItemShortcuts(cfg *domain.AppSettings, keep func(clipID int64) bool) {
	kept := make([]domain.ItemShortcut, 0, len(cfg.ItemShortcuts))
	for _, b := range cfg.ItemShortcuts {
		if keep(b.ClipID) {
			kept = append(kept, b)
		}
	}
	cfg.ItemShortcuts = kept
}

/**
 * RestoreDefaultShortcuts 恢复默认全局快捷键，并移除与默认键位相撞的记录绑定。
 * 用户可能曾把腾出的默认键位分配给某条记录，若不移除，恢复默认会因冲突而整体保存失败。
 */
func RestoreDefaultShortcuts(cfg *domain.AppSettings) {
	cfg.GlobalShortcuts = domain.DefaultGlobalShortcuts()
	kept := make([]domain.ItemShortcut, 0, len(cfg.ItemShortcuts))
	for _, b := range cfg.ItemShortcuts {
		if _, hit := DetectShortcutConflict(cfg.GlobalShortcuts, "", b.Shortcut); !hit {
			kept = append(kept, b)
		}
	}
	cfg.ItemShortcuts = kept
}

/**
 * ValidateCanvasKey 校验画布单键能否分配给 action，错误文案可直接展示给用户。
 * @param keys 当前画布单键映射。
 * @param action 正在改绑的画布动作。
 * @param raw 候选单键。
 * @returns 可用返回 nil。
 */
func ValidateCanvasKey(keys map[domain.CanvasAction]string, action domain.CanvasAction, raw string) error {
	key := domain.NormalizeCanvasKey(raw)
	if key == "" {
		return shortcutErrorf(domain.ErrInvalidArgument, "仅支持单个字母或数字")
	}
	for _, other := range domain.AllCanvasActions() {
		if other != action && keys[other] == key {
			return shortcutErrorf(domain.ErrDuplicateShortcut, "%s 已用于“%s”", key, other.Label())
		}
	}
	return nil
}

/**
 * validateItemAndCanvasShortcuts 在落盘前兜底校验单条绑定与画布单键，防止任何写入路径绕过界面校验。
 */
func validateItemAndCanvasShortcuts(cfg domain.AppSettings) error {
	if len(cfg.ItemShortcuts) > domain.MaxItemShortcuts {
		return shortcutErrorf(domain.ErrInvalidArgument, "单条专属快捷键最多绑定 %d 个", domain.MaxItemShortcuts)
	}
	for _, b := range cfg.ItemShortcuts {
		if err := ValidateShortcutCandidate(cfg, ShortcutOwner{ClipID: b.ClipID}, b.Shortcut); err != nil {
			return err
		}
	}
	for _, action := range domain.AllCanvasActions() {
		if err := ValidateCanvasKey(cfg.CanvasShortcuts, action, cfg.CanvasShortcuts[action]); err != nil {
			return err
		}
	}
	return nil
}

/** glyphKeyNames 将 macOS 按键符号映射为 MyGo 加速器键名。 */
var glyphKeyNames = map[string]string{
	"↩": "Enter", "⎋": "Escape", "⌫": "Backspace", "⌦": "Delete", "⇥": "Tab",
	"←": "Left", "→": "Right", "↑": "Up", "↓": "Down",
}

/**
 * ShortcutAccelerator 将 macOS 符号快捷键（如 "⌘⌥⇧V"）转换为 MyGo 加速器格式（如 "Cmd+Alt+Shift+V"）。
 * @param combo 原始快捷键字符串。
 * @returns MyGo 兼容的加速器字符串，缺少主键时返回空字符串。
 */
func ShortcutAccelerator(combo string) string {
	parts := make([]string, 0, 5)
	var key strings.Builder
	for _, r := range NormalizeShortcut(combo) {
		switch r {
		case '⌘':
			parts = append(parts, "Cmd")
		case '⌃':
			parts = append(parts, "Ctrl")
		case '⌥':
			parts = append(parts, "Alt")
		case '⇧':
			parts = append(parts, "Shift")
		default:
			key.WriteRune(r)
		}
	}
	name := strings.TrimSpace(key.String())
	if name == "" {
		return ""
	}
	if named, ok := glyphKeyNames[name]; ok {
		name = named
	}
	return strings.Join(append(parts, name), "+")
}
