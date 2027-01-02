package settings

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/usertext"
)

/**
 * TestValidateShortcutCandidate 覆盖空值、系统保留组合、动作占用、记录占用与自身重录五类判定。
 */
func TestValidateShortcutCandidate(t *testing.T) {
	cfg := domain.DefaultAppSettings()
	AssignItemShortcut(&cfg, 7, "⌘⇧1")
	shot := ShortcutOwner{Action: domain.ShortcutCaptureRegion}
	shotCombo := cfg.GlobalShortcuts[domain.ShortcutCaptureRegion]

	cases := []struct {
		name    string
		self    ShortcutOwner
		combo   string
		cause   error
		message string
	}{
		{"空组合", shot, " ", domain.ErrInvalidArgument, "不能为空"},
		{"系统保留", shot, "⌘V", domain.ErrInvalidArgument, "粘贴"},
		{"切换应用保留", shot, "⌘⇥", domain.ErrInvalidArgument, "切换应用"},
		{"记录撞动作", ShortcutOwner{ClipID: 8}, shotCombo, domain.ErrDuplicateShortcut, domain.ShortcutCaptureRegion.Label()},
		{"动作撞记录", shot, "⌘⇧1", domain.ErrDuplicateShortcut, "另一条记录"},
		{"记录撞记录", ShortcutOwner{ClipID: 8}, "⇧⌘1", domain.ErrDuplicateShortcut, "另一条记录"},
		{"动作重录自身", shot, shotCombo, nil, ""},
		{"记录重录自身", ShortcutOwner{ClipID: 7}, "⌘⇧1", nil, ""},
		{"空闲组合", shot, "⌘⌥K", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateShortcutCandidate(cfg, tc.self, tc.combo)
			if tc.cause == nil {
				if err != nil {
					t.Fatalf("期望可用，实际=%v", err)
				}
				return
			}
			if !errors.Is(err, tc.cause) || !strings.Contains(usertext.Reason(err), tc.message) {
				t.Fatalf("错误不符：%v，展示=%q", err, usertext.Reason(err))
			}
		})
	}
}

/**
 * TestItemShortcutLifecycle 验证绑定原位替换、失效清理与恢复默认时的冲突移除。
 */
func TestItemShortcutLifecycle(t *testing.T) {
	cfg := domain.DefaultAppSettings()
	AssignItemShortcut(&cfg, 1, "⌘⇧1")
	AssignItemShortcut(&cfg, 2, "⌘⇧2")
	AssignItemShortcut(&cfg, 1, "⌘⇧3")
	if len(cfg.ItemShortcuts) != 2 || cfg.ItemShortcutFor(1) != NormalizeShortcut("⌘⇧3") || cfg.ItemShortcuts[0].ClipID != 1 {
		t.Fatalf("重复绑定应原位替换，实际=%+v", cfg.ItemShortcuts)
	}

	RetainItemShortcuts(&cfg, func(id int64) bool { return id == 2 })
	if len(cfg.ItemShortcuts) != 1 || cfg.ItemShortcuts[0].ClipID != 2 {
		t.Fatalf("应仅保留记录 2，实际=%+v", cfg.ItemShortcuts)
	}

	// 把区域截图改走后，默认键位被记录占用；恢复默认必须移除该记录绑定。
	def := domain.DefaultGlobalShortcuts()[domain.ShortcutCaptureRegion]
	cfg.GlobalShortcuts[domain.ShortcutCaptureRegion] = "⌘⌥K"
	AssignItemShortcut(&cfg, 3, def)
	RestoreDefaultShortcuts(&cfg)
	if cfg.ItemShortcutFor(3) != "" || cfg.ItemShortcutFor(2) == "" {
		t.Fatalf("恢复默认后的记录绑定不符：%+v", cfg.ItemShortcuts)
	}
}

/**
 * TestServiceRejectsInvalidBindings 验证任意写入路径都无法落盘冲突的记录绑定或画布单键。
 */
func TestServiceRejectsInvalidBindings(t *testing.T) {
	ctx := context.Background()
	svc := NewService(nil)
	_, err := svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ItemShortcuts = []domain.ItemShortcut{{ClipID: 1, Shortcut: "⌘V"}}
	})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("保留组合应被拒绝，实际=%v", err)
	}
	_, err = svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.CanvasShortcuts[domain.CanvasActionRect] = cfg.CanvasShortcuts[domain.CanvasActionEllipse]
	})
	if !errors.Is(err, domain.ErrDuplicateShortcut) {
		t.Fatalf("重复画布单键应被拒绝，实际=%v", err)
	}
	cur := svc.Current()
	if len(cur.ItemShortcuts) != 0 || cur.CanvasShortcuts[domain.CanvasActionRect] != "1" {
		t.Fatalf("失败写入不得改变当前设置：%+v", cur.CanvasShortcuts)
	}
	if _, err = svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.CanvasShortcuts[domain.CanvasActionRect] = "b"
		cfg.QuickPasteModifier = domain.QuickPasteModifierOption
	}); err != nil {
		t.Fatalf("合法改绑失败：%v", err)
	}
	if cur = svc.Current(); cur.CanvasShortcuts[domain.CanvasActionRect] != "B" || cur.QuickPasteModifier != domain.QuickPasteModifierOption {
		t.Fatalf("合法改绑未生效：%+v", cur)
	}
}

/**
 * TestShortcutAccelerator 验证符号键位到 MyGo 加速器的转换，尤其是命名键与缺主键场景。
 */
func TestShortcutAccelerator(t *testing.T) {
	for combo, want := range map[string]string{
		"⌘⇧1":    "Cmd+Shift+1",
		"⌥V":     "Alt+V",
		"⌘\\":    "Cmd+\\",
		"⌃⌥←":    "Ctrl+Alt+Left",
		"⌘↩":     "Cmd+Enter",
		"⌘⇧":     "",
		"":       "",
		"⌥Space": "Alt+Space",
	} {
		if got := ShortcutAccelerator(combo); !sameAccelerator(got, want) {
			t.Errorf("ShortcutAccelerator(%q)=%q want=%q", combo, got, want)
		}
	}
}

/** sameAccelerator 忽略修饰键先后顺序比较加速器。 */
func sameAccelerator(a, b string) bool {
	as, bs := strings.Split(a, "+"), strings.Split(b, "+")
	slices.Sort(as)
	slices.Sort(bs)
	return slices.Equal(as, bs)
}
