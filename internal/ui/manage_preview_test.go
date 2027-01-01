package ui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * TestExportManagePreviews 在设置 AMBER_EXPORT_PREVIEWS 时导出管理类界面的四主题预览图，供人工视觉验收。
 */
func TestExportManagePreviews(t *testing.T) {
	outDir := os.Getenv("AMBER_EXPORT_PREVIEWS")
	if outDir == "" {
		t.Skip("未设置 AMBER_EXPORT_PREVIEWS")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 10, 30, 0, 0, time.Local)
	themes := []struct {
		name     string
		pack     domain.ThemePack
		dark     bool
		backdrop color.RGBA
	}{
		{"warm", domain.ThemePackAmber, false, color.RGBA{R: 0xEC, G: 0xE8, B: 0xE0, A: 0xFF}},
		{"smoked", domain.ThemePackAmber, true, color.RGBA{R: 0x10, G: 0x13, B: 0x19, A: 0xFF}},
		{"ice", domain.ThemePackCool, false, color.RGBA{R: 0xE5, G: 0xED, B: 0xF5, A: 0xFF}},
		{"pine", domain.ThemePackCool, true, color.RGBA{R: 0x0E, G: 0x15, B: 0x12, A: 0xFF}},
	}
	for _, th := range themes {
		newState := func() *PanelState {
			st := NewPanelState(nil, Actions{OnCountPinboardItems: func(int64) int { return 12 }})
			st.Now.Set(now)
			st.ApplyThemePreset(th.pack, th.dark)
			st.SetDockEdge(window.DockCenter)
			st.SetPinboards(append(previewPinboards(),
				domain.Pinboard{ID: 7, Name: "客户资料", ColorToken: "plum", SortOrder: 4},
				domain.Pinboard{ID: 8, Name: "设计灵感", ColorToken: "sage", SortOrder: 5}))
			items := previewItemsForTheme(now, "#C98A2C", "香槟琥珀主色阶", true)
			st.SetItems(items, len(items))
			st.ToastMessage.Set("")
			return st
		}
		shot := func(name string, w, h float32, view func(), drive func(tt *mygoui.Tester)) {
			tt := mygoui.NewTester(view, w, h)
			defer tt.Close()
			tt.SetScale(2)
			tt.Frame()
			if drive != nil {
				drive(tt)
			}
			tt.Advance(400 * time.Millisecond)
			path := filepath.Join(outDir, fmt.Sprintf("m-%s-%s.png", name, th.name))
			if err := compositeOverBackdrop(path, tt.Image(), th.backdrop); err != nil {
				t.Fatal(err)
			}
		}
		must := func(err error) {
			if err != nil {
				t.Fatal(err)
			}
		}

		st := newState()
		shot("manager", 944, 656, PanelView(st), func(*mygoui.Tester) {
			st.OpenPinboardManager(7)
		})
		st = newState()
		shot("delete", 944, 656, PanelView(st), func(*mygoui.Tester) { st.RequestDeletePinboard(7) })
		st = newState()
		shot("menu", 944, 656, PanelView(st), func(tt *mygoui.Tester) {
			must(tt.RightClick(cardName(st, 0)))
			must(tt.Click("归类到分组"))
		})
		st = newState()
		shot("multi", 944, 656, PanelView(st), func(*mygoui.Tester) {
			st.MultiSelected.Set([]int64{202, 203, 204})
			st.SelectedIndex.Set(1)
		})
		st = newState()
		shot("rename", 944, 656, PanelView(st), func(*mygoui.Tester) { st.BeginRename(st.Items.Peek()[0]) })
		st = newState()
		st.SettingsTab.Set(SettingsTabShortcuts)
		cfg := st.Settings.Peek().Clone()
		cfg.ItemShortcuts = []domain.ItemShortcut{{ClipID: 202, Shortcut: "⌘⇧1"}}
		st.Settings.Set(cfg)
		st.BoundItems.Set([]BoundItem{{ClipID: 202, Title: "香槟琥珀主色阶", Shortcut: "⌘⇧1"}})
		st.ShortcutIssues.Set(map[string]string{"action:" + string(domain.ShortcutCaptureScroll): "已被系统或其他应用占用，请改用其他组合"})
		st.UpdateStatus.Set("当前构建未配置更新源或安装位置不可写，无法在线检查。应用保持离线，未发起网络请求")
		shot("shortcuts", 780, 1500, PreferencesView(st), nil)
		st = newState()
		st.SettingsTab.Set(SettingsTabClipboard)
		shot("clipboard", 780, 900, PreferencesView(st), nil)

		cl := NewCursorListState(newState(), nil, nil)
		cl.Load(cl.Panel.Items.Peek())
		shot("cursor", window.DefaultCursorListWidth, float32(CursorListHeight(6)), CursorListView(cl), nil)
	}
}

func cardName(st *PanelState, i int) string {
	it := st.Items.Peek()[i]
	return fmt.Sprintf("卡片-%d-%s", it.ID, displayItemTitle(it))
}
