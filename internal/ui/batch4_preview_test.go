/**
 * @file internal/ui/batch4_preview_test.go
 * @description 受环境变量 AMBER_EXPORT_PREVIEWS 控制的批次 4 视觉验收导出测试：
 * 邻近记录侧边提示、同步分页、资料库位置与迁移弹窗、界面语言、规则类型多选与默认分组胶囊。常规 go test 自动跳过。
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

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * defaultPinboards 为首次启动时的内置分组，另加一个用户新建的私密分组。
 */
func defaultPinboards() []domain.Pinboard {
	return []domain.Pinboard{
		{ID: 1, Name: "常用片段", ColorToken: "amber", SortOrder: 1, IsSystem: true},
		{ID: 2, Name: "网页书签", ColorToken: "indigo", SortOrder: 2, IsSystem: true},
		{ID: 3, Name: "代码与色值", ColorToken: "sage", SortOrder: 3, IsSystem: true},
		{ID: 4, Name: "私密加密", SortOrder: 4, IsEncrypted: true},
	}
}

/**
 * sampleNearbyEntries 构造包含长文本、图片、色值与链接的关联结果。
 */
func sampleNearbyEntries(now time.Time) []clip.ContextEntry {
	entry := func(id int64, ct domain.ContentType, title, text string, offset time.Duration) clip.ContextEntry {
		return clip.ContextEntry{
			Item: domain.ClipItem{
				ID: id, ContentType: ct, Title: title, ContentText: text, SourceApp: "Safari",
				SourceType: domain.SourceTypeSystemCopy, CreatedAt: now.Add(offset), LastCopiedAt: now.Add(offset),
			},
			Offset: offset, Screenshot: true,
		}
	}
	return []clip.ContextEntry{
		entry(401, domain.ContentTypeText, "登录页文案", "登录页主按钮与输入框的间距统一为 24px，错误提示放在输入框下方，不要推动按钮位置。", -12*time.Second),
		entry(402, domain.ContentTypeLink, "设计规范", "https://developer.apple.com/design/human-interface-guidelines/layout", 20*time.Second),
		entry(403, domain.ContentTypeColor, "#C98A2C", "#C98A2C", -40*time.Second),
		entry(404, domain.ContentTypeImage, "登录页旧版截图", "", 65*time.Second),
		entry(405, domain.ContentTypeCode, "gap 常量", "const gap = 24;\nexport default gap;", 110*time.Second),
	}
}

/**
 * sampleSyncState 填入同步分页的典型数据。
 */
func sampleSyncState(st *PanelState, transport domain.SyncTransport) {
	synced := time.Date(2027, 1, 1, 12, 30, 0, 0, time.Local)
	st.Sync.Enabled.Set(true)
	st.Sync.Transport.Set(transport)
	st.Sync.URLDraft.Set("https://dav.example.com/amberclipper")
	st.Sync.UsernameDraft.Set("demo")
	st.Sync.SetStatus(SyncStatus{Phase: SyncPhaseFailed, LastSyncedAt: synced, Uploaded: 12, Downloaded: 5, Error: "服务器暂时无法访问，请检查网络后重试"})
	st.Sync.SetDiscovered([]SyncDiscoveredDevice{{DeviceID: "d1", Name: "工作室的 Mac mini", Address: "192.168.1.20"}})
	st.Sync.SetPeers([]domain.SyncPeer{{DeviceID: "p1", Name: "MacBook Air", Address: "192.168.1.31", LastSyncedAt: &synced}})
	st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: "工作室的 Mac mini", Code: "482913"})
	st.Sync.SetConflicts([]domain.SyncConflict{{ID: 9, Meta: domain.SyncMeta{UpdatedAt: synced}, Item: domain.ClipItem{
		ContentType: domain.ContentTypeText, ContentText: "另一台设备上改过的会议纪要", SourceApp: "备忘录",
	}}})
}

/**
 * TestExportBatch4Previews 导出批次 4 界面在四套主题与居中、抽屉、底坞三态下的渲染图。
 */
func TestExportBatch4Previews(t *testing.T) {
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
	layouts := []struct {
		name string
		w, h float32
		edge window.DockEdge
	}{
		{"center", 944, 656, window.DockCenter},
		{"drawer", 396, 760, window.DockRight},
		{"dock", 1248, 460, window.DockBottom},
	}
	nearby := func(st *PanelState) {
		st.OpenQuickLook(st.Items.Peek()[0])
		st.SetNearbyContext(st.NearbyContextGeneration(), sampleNearbyEntries(now))
	}
	scrollDown := func(tt *mygoui.Tester, w, h, dy float32) {
		tt.Advance(time.Second)
		tt.Scroll(mygoui.Point{X: w * 0.6, Y: h * 0.65}, 0, dy)
	}
	migrate := func(st *PanelState) {
		st.StorageMigration.SetLocation("/Users/demo/Library/Application Support/AmberClipper", "/Users/demo/Library/Application Support/AmberClipper")
		st.StorageMigration.RequestMigration("/Volumes/外置资料盘/工作资料/AmberClipper 资料库")
	}
	scenes := []struct {
		name  string
		setup func(st *PanelState, tt *mygoui.Tester, w, h float32)
	}{
		{"capsule", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {}},
		{"capsule-active", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			st.SetPinboards(defaultPinboards()[:3])
			st.SelectPinboard(3)
		}},
		{"quicklook-plain", func(st *PanelState, _ *mygoui.Tester, _, _ float32) { st.OpenQuickLook(st.Items.Peek()[0]) }},
		{"quicklook-nearby", func(st *PanelState, _ *mygoui.Tester, _, _ float32) { nearby(st) }},
		{"quicklook-nearby-open", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			nearby(st)
			st.NearbyExpanded.Set(true)
			scrollDown(tt, w*0.8, h, 4000)
		}},
		{"quicklook-nearby-item", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			nearby(st)
			st.OpenNearbyItem(st.NearbyContext.Peek()[0].Item)
		}},
		{"quicklook-nearby-blur", func(st *PanelState, _ *mygoui.Tester, _, _ float32) { nearby(st); st.SetAutoSafeBlur(true, nil) }},
		{"sync-off", func(st *PanelState, _ *mygoui.Tester, _, _ float32) { st.OpenSettings(SettingsTabSync) }},
		{"sync-webdav", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			sampleSyncState(st, domain.SyncTransportWebDAV)
			st.OpenSettings(SettingsTabSync)
		}},
		{"sync-webdav-form", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			sampleSyncState(st, domain.SyncTransportWebDAV)
			st.OpenSettings(SettingsTabSync)
			st.Sync.submitWebDAV(true)
			scrollDown(tt, w, h, 330)
		}},
		{"sync-webdav-space", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			sampleSyncState(st, domain.SyncTransportWebDAV)
			st.Sync.SetCredentialsSaved(true, true)
			seen := time.Date(2027, 1, 1, 12, 30, 0, 0, time.Local)
			st.Sync.SetSpaceDevices([]SyncSpaceDevice{{DeviceID: "s1", Name: "工作室的 Mac mini", LastSeenAt: seen}, {DeviceID: "s2", Name: "旧 MacBook Air", LastSeenAt: seen.AddDate(0, -2, 0)}})
			st.Sync.SetStatus(SyncStatus{Phase: SyncPhaseIdle, LastSyncedAt: seen, Uploaded: 12, Downloaded: 5, ClockHeldUntil: seen.Add(48 * time.Hour)})
			st.OpenSettings(SettingsTabSync)
			scrollDown(tt, w, h, 430)
		}},
		{"sync-credentials", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			st.Sync.SetPasswordServer("https://dav.example.com:443")
			st.OpenSettings(SettingsTabSync)
			scrollDown(tt, w, h, 6000)
		}},
		{"library-offline", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			st.LibraryOffline.Set(LibraryOffline{Active: true, Missed: 3})
		}},
		{"sync-lan", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			sampleSyncState(st, domain.SyncTransportLAN)
			st.Sync.FinishPairing()
			st.OpenSettings(SettingsTabSync)
			scrollDown(tt, w, h, 290)
		}},
		{"sync-end", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			sampleSyncState(st, domain.SyncTransportLAN)
			st.Sync.FinishPairing()
			st.OpenSettings(SettingsTabSync)
			scrollDown(tt, w, h, 6000)
		}},
		{"pairing-incoming", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			sampleSyncState(st, domain.SyncTransportLAN)
			p := st.Sync.Pairing.Peek()
			p.Incoming = true
			st.Sync.SetPairing(p)
			st.OpenSettings(SettingsTabSync)
		}},
		{"pairing-failed", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			sampleSyncState(st, domain.SyncTransportLAN)
			st.Sync.SetPairing(SyncPairing{Phase: SyncPairingFailed, DeviceName: "工作室的 Mac mini", Error: "配对已超时或被关闭，请重新发起"})
		}},
		{"sync-temporary", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			st.Sync.SetUnavailable("正在临时使用默认位置的资料库。它与原资料库来自同一份数据，同时同步会互相覆盖，因此本次运行不会同步。重新连接原位置并重新启动后恢复。")
			st.OpenSettings(SettingsTabSync)
		}},
		{"settings-failed", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			st.OpenSettings(SettingsTabCapture)
			st.ShowSettingsError("默认位置还保留着移走之前的资料库 · 请先在「保留的旧资料库」中处理，再恢复默认位置")
		}},
		{"settings-notice", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			st.OpenSettings(SettingsTabSync)
			st.ShowToast("已保存本机名称")
		}},
		{"settings-retained", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			st.StorageMigration.SetLocation("/Volumes/外置资料盘/工作资料/AmberClipper 资料库", "/Users/demo/Library/Application Support/AmberClipper")
			st.StorageMigration.SetRetained([]RetainedLibrary{
				{Dir: "/Users/demo/Library/Application Support/AmberClipper", MovedAt: time.Date(2027, 1, 1, 12, 30, 0, 0, time.Local), SizeBytes: 3 << 29},
				{Dir: "/Volumes/旧移动硬盘/AmberClipper", MovedAt: time.Date(2026, 12, 20, 9, 5, 0, 0, time.Local), Offline: true, Sensitive: true, Note: "其中可能仍有后来移入私密分组的内容，重新连接后会自动清理"},
			})
			st.OpenSettings(SettingsTabCapture)
			scrollDown(tt, w, h, 9000)
		}},
		{"quicklook-edit-changed", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			for _, it := range st.Items.Peek() {
				if it.ContentType == domain.ContentTypeText || it.ContentType == domain.ContentTypeCode {
					st.OpenQuickLook(it)
					break
				}
			}
			st.EnterQuickLookEdit()
			st.QuickLookChange.Set(QuickLookUpdated)
		}},
		{"settings-language", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			st.OpenSettings(SettingsTabGeneral)
			scrollDown(tt, w, h, 6000)
		}},
		{"settings-storage", func(st *PanelState, tt *mygoui.Tester, w, h float32) {
			st.StorageMigration.SetLocation("/Volumes/外置资料盘/工作资料/AmberClipper 资料库", "/Users/demo/Library/Application Support/AmberClipper")
			st.OpenSettings(SettingsTabCapture)
			scrollDown(tt, w, h, 9000)
		}},
		{"migration-confirm", func(st *PanelState, _ *mygoui.Tester, _, _ float32) { migrate(st) }},
		{"migration-copy", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			migrate(st)
			st.StorageMigration.start()
			st.StorageMigration.SetProgress(StorageMigrationProgress{
				Phase: StorageMigrationCopy, FilesDone: 120, FilesTotal: 340, BytesDone: 1 << 30, BytesTotal: 5 << 29, Cancelable: true,
				CurrentFile: "media/originals/3f9a/3f9a1d6c0b7e42d58a8f21c4e97b03d1f6a5c2e8b4907d3e1c6f5a2b8d9e0f71.png",
			})
		}},
		{"migration-commit", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			migrate(st)
			st.StorageMigration.start()
			st.StorageMigration.SetProgress(StorageMigrationProgress{Phase: StorageMigrationCommit})
		}},
		{"migration-done", func(st *PanelState, _ *mygoui.Tester, _, _ float32) { migrate(st); st.StorageMigration.Succeed("", "") }},
		{"migration-failed", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			migrate(st)
			st.StorageMigration.Fail("目标磁盘的可用空间不足，还需要 2.4 GB")
		}},
		{"editor-types", func(st *PanelState, _ *mygoui.Tester, _, _ float32) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 3, Name: "代码与色值", Mode: PinboardModeSmart, IsSystem: true, AutoApplyEnabled: true, PreviewCount: 42,
				Conditions: []PinboardRuleCondition{{Field: SmartRuleFieldContentType, Operator: SmartRuleOpEquals, Value: "code, color"}}})
		}},
	}
	for ti, th := range themes {
		for li, lay := range layouts {
			if ti > 0 && li > 0 {
				continue // 抽屉与底坞只改变排布，配色由居中态覆盖四套主题。
			}
			for _, sc := range scenes {
				st := NewPanelState(nil, Actions{StorageMigration: StorageMigrationActions{OnStart: func(string) {}}})
				st.Now.Set(now)
				st.ApplyThemePreset(th.pack, th.dark)
				st.SetDockEdge(lay.edge)
				st.SetPinboards(defaultPinboards())
				items := previewItemsForTheme(now, "#C98A2C", "香槟琥珀主色阶", false)
				st.SetItems(items, len(items))
				tt := mygoui.NewTester(PanelView(st), lay.w, lay.h)
				tt.SetScale(1.5)
				tt.Frame()
				sc.setup(st, tt, lay.w, lay.h)
				tt.Advance(time.Second)
				path := filepath.Join(outDir, fmt.Sprintf("%s-%s-%s.png", sc.name, lay.name, th.name))
				err := compositeOverBackdrop(path, tt.Image(), th.backdrop)
				tt.Close()
				if err != nil {
					t.Fatalf("写出预览图 %s 失败: %v", path, err)
				}
			}
		}
	}
}
