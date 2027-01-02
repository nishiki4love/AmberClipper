package settings

import (
	"strings"
	"unicode"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * ShortcutConflict 描述两个全局快捷键动作发生键位冲突时的详细信息。
 */
type ShortcutConflict struct {
	Action        domain.ShortcutAction
	ConflictWith  domain.ShortcutAction
	NormalizedKey string
	RawKey        string
}

/**
 * NormalizeShortcut 将各种写法的 macOS 快捷键归一化为统一符号序（⌘ ⌃ ⌥ ⇧ + 大写主键），
 * 例如 "cmd+shift+a" 与 "⇧⌘a" 均归一化为 "⌘⇧A"，用于精确冲突检测。
 */
func NormalizeShortcut(combo string) string {
	trimmed := strings.TrimSpace(combo)
	if trimmed == "" {
		return ""
	}

	var hasCmd, hasCtrl, hasOpt, hasShift bool
	var keyParts []string

	// 支持以 "+" 或空格分隔的文本快捷键写法，也兼容连续符号写法如 "⌘⌥⇧V"。
	tokens := splitShortcutTokens(trimmed)
	for _, tok := range tokens {
		lower := strings.ToLower(tok)
		switch lower {
		case "⌘", "cmd", "command", "meta", "super":
			hasCmd = true
		case "⌃", "ctrl", "control":
			hasCtrl = true
		case "⌥", "opt", "option", "alt":
			hasOpt = true
		case "⇧", "shift":
			hasShift = true
		default:
			if tok != "" {
				keyParts = append(keyParts, normalizeKeyToken(tok))
			}
		}
	}

	var b strings.Builder
	if hasCmd {
		b.WriteString("⌘")
	}
	if hasCtrl {
		b.WriteString("⌃")
	}
	if hasOpt {
		b.WriteString("⌥")
	}
	if hasShift {
		b.WriteString("⇧")
	}
	for _, kp := range keyParts {
		b.WriteString(kp)
	}
	return b.String()
}

/**
 * DetectShortcutConflict 检测为 action 分配候选快捷键 candidate 时，是否与 shortcuts 中其他动作冲突。
 * 按固定动作顺序遍历以保证冲突报告结果可预测。
 */
func DetectShortcutConflict(shortcuts map[domain.ShortcutAction]string, action domain.ShortcutAction, candidate string) (*ShortcutConflict, bool) {
	normCandidate := NormalizeShortcut(candidate)
	if normCandidate == "" {
		return nil, false
	}

	for _, existingAction := range domain.AllShortcutActions() {
		if existingAction == action {
			continue
		}
		raw, ok := shortcuts[existingAction]
		if !ok {
			continue
		}
		if NormalizeShortcut(raw) == normCandidate {
			return &ShortcutConflict{
				Action:        action,
				ConflictWith:  existingAction,
				NormalizedKey: normCandidate,
				RawKey:        raw,
			}, true
		}
	}
	return nil, false
}

/**
 * DetectAllShortcutConflicts 扫描整张全局快捷键映射表，返回全部键位冲突项。
 */
func DetectAllShortcutConflicts(shortcuts map[domain.ShortcutAction]string) []ShortcutConflict {
	seen := make(map[string]domain.ShortcutAction, len(shortcuts))
	var conflicts []ShortcutConflict

	for _, action := range domain.AllShortcutActions() {
		raw, ok := shortcuts[action]
		if !ok {
			continue
		}
		norm := NormalizeShortcut(raw)
		if norm == "" {
			continue
		}
		if prev, exists := seen[norm]; exists {
			conflicts = append(conflicts, ShortcutConflict{
				Action:        action,
				ConflictWith:  prev,
				NormalizedKey: norm,
				RawKey:        raw,
			})
			continue
		}
		seen[norm] = action
	}
	return conflicts
}

/**
 * splitShortcutTokens 拆分混合符号与加号形式的快捷键字符串为原子修饰符和主键词元。
 */
func splitShortcutTokens(raw string) []string {
	var tokens []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}

	for _, r := range raw {
		switch {
		case r == '+' || unicode.IsSpace(r):
			flush()
		case r == '⌘' || r == '⌃' || r == '⌥' || r == '⇧':
			flush()
			tokens = append(tokens, string(r))
		default:
			buf.WriteRune(r)
		}
	}
	flush()
	return tokens
}

/**
 * normalizeKeyToken 统一单字符与常见命名主键的大小写与标准写法。
 */
func normalizeKeyToken(tok string) string {
	switch strings.ToLower(tok) {
	case "return", "enter", "↵":
		return "↵"
	case "esc", "escape":
		return "Esc"
	case "space", "spacebar":
		return "Space"
	case "tab":
		return "Tab"
	case "backslash":
		return "\\"
	default:
		return strings.ToUpper(tok)
	}
}
