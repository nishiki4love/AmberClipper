package domain

import (
	"strings"

	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * QuickPasteModifier 表示数字速贴（修饰键 + 1 至 9）使用的修饰键，对齐 Product.md 8.1 节。
 */
type QuickPasteModifier string

const (
	/** QuickPasteModifierCommand 使用 ⌘ 作为数字速贴修饰键（默认）。 */
	QuickPasteModifierCommand QuickPasteModifier = "command"
	/** QuickPasteModifierControl 使用 ⌃ 作为数字速贴修饰键。 */
	QuickPasteModifierControl QuickPasteModifier = "control"
	/** QuickPasteModifierOption 使用 ⌥ 作为数字速贴修饰键。 */
	QuickPasteModifierOption QuickPasteModifier = "option"
)

/**
 * AllQuickPasteModifiers 返回设置页展示的全部可选速贴修饰键（固定顺序）。
 */
func AllQuickPasteModifiers() []QuickPasteModifier {
	return []QuickPasteModifier{
		QuickPasteModifierCommand,
		QuickPasteModifierControl,
		QuickPasteModifierOption,
	}
}

/**
 * Valid 判断修饰键枚举是否合法。
 */
func (m QuickPasteModifier) Valid() bool {
	switch m {
	case QuickPasteModifierCommand, QuickPasteModifierControl, QuickPasteModifierOption:
		return true
	default:
		return false
	}
}

/**
 * Symbol 返回修饰键的 macOS 符号，非法值回退为 ⌘。
 */
func (m QuickPasteModifier) Symbol() string {
	switch m {
	case QuickPasteModifierControl:
		return "⌃"
	case QuickPasteModifierOption:
		return "⌥"
	default:
		return "⌘"
	}
}

/**
 * CanvasAction 标识截图标注画布中可自定义单键的工具或输出动作。
 */
type CanvasAction string

const (
	/** CanvasActionRect 切换矩形工具。 */
	CanvasActionRect CanvasAction = "rect"
	/** CanvasActionEllipse 切换椭圆工具。 */
	CanvasActionEllipse CanvasAction = "ellipse"
	/** CanvasActionArrow 切换箭头工具。 */
	CanvasActionArrow CanvasAction = "arrow"
	/** CanvasActionBrush 切换画笔工具。 */
	CanvasActionBrush CanvasAction = "brush"
	/** CanvasActionMosaic 切换马赛克与模糊工具。 */
	CanvasActionMosaic CanvasAction = "mosaic"
	/** CanvasActionText 切换文字工具。 */
	CanvasActionText CanvasAction = "text"
	/** CanvasActionHighlight 切换高亮工具。 */
	CanvasActionHighlight CanvasAction = "highlight"
	/** CanvasActionStep 切换序号工具。 */
	CanvasActionStep CanvasAction = "step"
	/** CanvasActionEyedropper 切换吸管工具。 */
	CanvasActionEyedropper CanvasAction = "eyedropper"
	/** CanvasActionPickColor 复制光标处像素色值。 */
	CanvasActionPickColor CanvasAction = "pick_color"
	/** CanvasActionPin 将选区贴到桌面。 */
	CanvasActionPin CanvasAction = "pin"
	/** CanvasActionSave 保存选区到文件。 */
	CanvasActionSave CanvasAction = "save"
)

/**
 * AllCanvasActions 返回全部可自定义单键的画布动作（固定顺序，用于设置页与冲突检测）。
 */
func AllCanvasActions() []CanvasAction {
	return []CanvasAction{
		CanvasActionRect,
		CanvasActionEllipse,
		CanvasActionArrow,
		CanvasActionBrush,
		CanvasActionMosaic,
		CanvasActionText,
		CanvasActionHighlight,
		CanvasActionStep,
		CanvasActionEyedropper,
		CanvasActionPickColor,
		CanvasActionPin,
		CanvasActionSave,
	}
}

/**
 * Valid 判断画布动作枚举是否合法。
 */
func (a CanvasAction) Valid() bool {
	_, ok := canvasActionLabels[a]
	return ok
}

var canvasActionLabels = map[CanvasAction]func() string{
	CanvasActionRect:       locales.SettingsCanvasRect,
	CanvasActionEllipse:    locales.SettingsCanvasEllipse,
	CanvasActionArrow:      locales.SettingsCanvasArrow,
	CanvasActionBrush:      locales.SettingsCanvasPen,
	CanvasActionMosaic:     locales.SettingsCanvasMosaic,
	CanvasActionText:       locales.SettingsCanvasText,
	CanvasActionHighlight:  locales.SettingsCanvasHighlight,
	CanvasActionStep:       locales.SettingsCanvasNumber,
	CanvasActionEyedropper: locales.SettingsCanvasEyedropper,
	CanvasActionPickColor:  locales.SettingsCanvasPickColor,
	CanvasActionPin:        locales.SettingsCanvasPin,
	CanvasActionSave:       locales.SettingsCanvasSave,
}

/**
 * Label 返回画布动作在当前语言下的名称。
 */
func (a CanvasAction) Label() string {
	if label, ok := canvasActionLabels[a]; ok {
		return label()
	}
	return string(a)
}

/**
 * DefaultCanvasShortcuts 返回截图画布的默认单键映射。
 */
func DefaultCanvasShortcuts() map[CanvasAction]string {
	return map[CanvasAction]string{
		CanvasActionRect:       "1",
		CanvasActionEllipse:    "2",
		CanvasActionArrow:      "3",
		CanvasActionBrush:      "4",
		CanvasActionMosaic:     "5",
		CanvasActionText:       "6",
		CanvasActionHighlight:  "7",
		CanvasActionStep:       "8",
		CanvasActionEyedropper: "9",
		CanvasActionPickColor:  "Q",
		CanvasActionPin:        "R",
		CanvasActionSave:       "S",
	}
}

/**
 * NormalizeCanvasKey 归一化画布单键，仅接受单个英文字母（转大写）或数字，其余返回空字符串。
 */
func NormalizeCanvasKey(raw string) string {
	key := strings.ToUpper(strings.TrimSpace(raw))
	if len(key) != 1 {
		return ""
	}
	ch := key[0]
	if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
		return key
	}
	return ""
}

/**
 * normalizeCanvasShortcuts 以默认键位为基线合并用户配置，丢弃未知动作与非法按键。
 * 重复键位保留原样，由 settings 层在保存时拒绝，避免在此静默改写用户刚录入的值。
 */
func normalizeCanvasShortcuts(src map[CanvasAction]string) map[CanvasAction]string {
	out := DefaultCanvasShortcuts()
	for action, raw := range src {
		if !action.Valid() {
			continue
		}
		if key := NormalizeCanvasKey(raw); key != "" {
			out[action] = key
		}
	}
	return out
}

/** MaxItemShortcuts 为单条内容专属快捷键的绑定数量上限（对应 ⌘⇧1 至 ⌘⇧9 九个默认槽位）。 */
const MaxItemShortcuts = 9

/**
 * ItemShortcut 表示单条剪贴板记录与专属全局快捷键的绑定关系。
 */
type ItemShortcut struct {
	ClipID   int64  `json:"clip_id"`
	Shortcut string `json:"shortcut"`
}

/**
 * normalizeItemShortcuts 去除无效或重复的记录绑定并保持原有顺序。
 */
func normalizeItemShortcuts(src []ItemShortcut) []ItemShortcut {
	out := make([]ItemShortcut, 0, len(src))
	seen := make(map[int64]struct{}, len(src))
	for _, b := range src {
		b.Shortcut = strings.TrimSpace(b.Shortcut)
		if b.ClipID <= 0 || b.Shortcut == "" {
			continue
		}
		if _, dup := seen[b.ClipID]; dup {
			continue
		}
		seen[b.ClipID] = struct{}{}
		out = append(out, b)
	}
	return out
}

/**
 * ItemShortcutFor 返回指定记录当前绑定的专属快捷键，未绑定时返回空字符串。
 */
func (s AppSettings) ItemShortcutFor(clipID int64) string {
	for _, b := range s.ItemShortcuts {
		if b.ClipID == clipID {
			return b.Shortcut
		}
	}
	return ""
}
