/**
 * @file internal/ui/batch3_preview_test.go
 * @description 受环境变量 AMBER_EXPORT_PREVIEWS 控制的批次 3 视觉验收导出测试：
 * 四套主题下的主面板、分组编辑器、私密弹窗、锁定占位与设置页。常规 go test 自动跳过。
 */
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
 * crowdedPinboards 构造分组多且名字长的标签集合，用于检查胶囊条中区的横向滚动与截断。
 */
func crowdedPinboards() []domain.Pinboard {
	boards := previewPinboards()
	for i, name := range []string{"季度发布计划与复盘资料汇总归档", "Design References Collection", "会议纪要", "客户反馈"} {
		boards = append(boards, domain.Pinboard{ID: int64(10 + i), Name: name, SortOrder: 10 + i})
	}
	return boards
}

/**
 * TestExportBatch3Previews 导出四主题批次 3 界面的高清渲染图。
 */
func TestExportBatch3Previews(t *testing.T) {
	outDir := os.Getenv("AMBER_EXPORT_PREVIEWS")
	if outDir == "" {
		t.Skip("未设置 AMBER_EXPORT_PREVIEWS，跳过视觉预览图导出")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建预览输出目录失败: %v", err)
	}

	now := time.Unix(1_700_000_000, 0)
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
	vault := int64(3)
	type scene struct {
		name  string
		w, h  float32
		setup func(st *PanelState, tt *mygoui.Tester)
	}
	scenes := []scene{
		{"panel", 944, 656, func(st *PanelState, _ *mygoui.Tester) {}},
		{"panel-crowded", 944, 656, func(st *PanelState, _ *mygoui.Tester) {
			st.SetPinboards(crowdedPinboards())
			st.SetPinboardUnlocked(vault, true)
			st.SelectPinboard(11)
		}},
		{"panel-drawer", 396, 760, func(st *PanelState, _ *mygoui.Tester) {
			st.SetDockEdge(window.DockRight)
			st.SetPinboards(crowdedPinboards())
			st.SelectPinboard(2)
		}},
		{"panel-locked", 944, 656, func(st *PanelState, _ *mygoui.Tester) { st.SelectPinboard(vault) }},
		{"panel-encrypted", 944, 656, func(st *PanelState, _ *mygoui.Tester) {
			st.SetPinboardUnlocked(vault, true)
			items := st.Items.Peek()
			items[0].IsEncrypted, items[0].MediaEncrypted, items[0].PinboardID = true, true, &vault
			other := int64(9)
			items[1] = domain.ClipItem{ID: 302, ContentType: domain.ContentTypeText, IsEncrypted: true, PinboardID: &other, SourceApp: "备忘录", CreatedAt: now, LastCopiedAt: now}
			items[2].IsEncrypted, items[2].PinboardID = true, &vault
			st.SetItems(items, len(items))
			st.HandleCardSelect(2, true, false)
			st.HandleCardSelect(3, true, false)
		}},
		{"quicklook", 944, 656, func(st *PanelState, _ *mygoui.Tester) { st.OpenQuickLook(st.Items.Peek()[2]) }},
		{"editor-smart", 944, 656, func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 2, Name: "代码与色值", Mode: PinboardModeSmart, IsSystem: true, AutoApplyEnabled: true, PreviewCount: 42,
				Conditions: []PinboardRuleCondition{{Field: SmartRuleFieldContentType, Operator: SmartRuleOpEquals, Value: JoinRuleValues([]string{"code", "color"})},
					{Field: SmartRuleFieldSourceApp, Operator: SmartRuleOpContains, Value: "Figma"}}})
		}},
		{"editor-encrypted", 944, 656, func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 3, Name: "私密加密", Mode: PinboardModeEncrypted})
		}},
		{"editor-encrypted-delete", 944, 656, func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 3, Name: "私密加密", Mode: PinboardModeEncrypted})
			st.PinboardEditor.RequestDelete()
		}},
		{"vault-setup", 944, 656, func(st *PanelState, _ *mygoui.Tester) { st.VaultModal.OpenMode(VaultModalSetup, "私密加密") }},
		{"vault-recovery", 944, 656, func(st *PanelState, _ *mygoui.Tester) {
			st.VaultModal.OpenMode(VaultModalSetup, "私密加密")
			st.VaultModal.ShowRecoveryKey("AMBR-7K2M-9QXD-4TWN-PL6H-3VRC-8JYF-Z5GB")
		}},
		{"vault-unlock", 944, 656, func(st *PanelState, _ *mygoui.Tester) { st.VaultModal.OpenMode(VaultModalUnlock, "私密加密") }},
		{"vault-manage", 944, 656, func(st *PanelState, _ *mygoui.Tester) { st.VaultModal.OpenMode(VaultModalManage, "私密加密") }},
		{"settings-privacy", 944, 656, func(st *PanelState, tt *mygoui.Tester) {
			st.OpenSettings(SettingsTabPrivacy)
			st.SetAutoSafeBlur(true, []string{"zoom.us"})
			tt.Frame()
		}},
		{"settings-privacy-scrolled", 944, 656, func(st *PanelState, tt *mygoui.Tester) {
			st.OpenSettings(SettingsTabPrivacy)
			tt.Advance(time.Second)
			tt.Scroll(mygoui.Point{X: 560, Y: 400}, 0, 4000)
		}},
		{"settings-ocr", 944, 656, func(st *PanelState, tt *mygoui.Tester) {
			st.OpenSettings(SettingsTabCapture)
			st.Batch3.SetOCRModelProgress(OCRModelUnavailable, 0, "")
			tt.Advance(time.Second)
			tt.Scroll(mygoui.Point{X: 560, Y: 400}, 0, 4000)
		}},
	}

	for _, th := range themes {
		for _, sc := range scenes {
			st := NewPanelState(nil, Actions{OnEditPinboard: func(domain.Pinboard) {}})
			st.Now.Set(now)
			st.ApplyThemePreset(th.pack, th.dark)
			st.SetPinboards(previewPinboards())
			items := previewItemsForTheme(now, "#C98A2C", "香槟琥珀主色阶", false)
			st.SetItems(items, len(items))

			tt := mygoui.NewTester(PanelView(st), sc.w, sc.h)
			tt.SetScale(1.5)
			tt.Frame()
			sc.setup(st, tt)
			tt.Advance(time.Second)
			path := filepath.Join(outDir, fmt.Sprintf("%s-%s.png", sc.name, th.name))
			err := compositeOverBackdrop(path, tt.Image(), th.backdrop)
			tt.Close()
			if err != nil {
				t.Fatalf("写出预览图 %s 失败: %v", path, err)
			}
		}
	}
}
