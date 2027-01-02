package ui

import (
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
)

/**
 * settingsI18nState 构造让各分页的条件区块尽量都展开的状态，数据只含英文，残留的中文必然来自界面本身。
 */
func settingsI18nState() *PanelState {
	st := NewPanelState(nil, Actions{})
	st.TrashCount.Set(1)
	synced := time.Date(2027, 1, 2, 15, 4, 0, 0, time.Local)
	y := st.Sync
	y.SetCredentialsSaved(true, true)
	y.SetPasswordServer("https://dav.example.com:443")
	y.SetStatus(SyncStatus{Phase: SyncPhaseFailed, LastSyncedAt: synced, Uploaded: 1, Downloaded: 1280, RemoteMissing: true, ClockHeldUntil: synced})
	y.SetSpaceDevices([]SyncSpaceDevice{{DeviceID: "s1", LastSeenAt: synced}, {DeviceID: "s2", Name: "Studio"}})
	y.SetDiscovered([]SyncDiscoveredDevice{{DeviceID: "d1", Name: "Mac mini"}})
	y.SetPeers([]domain.SyncPeer{{DeviceID: "p1", Name: "MacBook Air", Address: "192.168.1.31", LastSyncedAt: &synced}, {DeviceID: "p2"}})
	y.SetConflicts([]domain.SyncConflict{{ID: 9, Meta: domain.SyncMeta{UpdatedAt: synced}, Item: domain.ClipItem{
		ContentType: domain.ContentTypeText, ContentText: "Meeting notes", SourceApp: "Notes",
	}}})
	m := st.StorageMigration
	m.SetLocation("/Volumes/Data/AmberClipper", "/Library/AmberClipper")
	m.SetRetained([]RetainedLibrary{
		{Dir: "/Volumes/Old/AmberClipper", MovedAt: synced, SizeBytes: 2048},
		{Dir: "/Volumes/Gone/AmberClipper", Offline: true},
	})
	b := st.Batch3
	b.ActiveMeetingProcess.Set("Zoom")
	b.VaultConfigured.Set(true)
	b.VaultUnlocked.Set(true)
	return st
}

/**
 * settingsI18nTabs 依次打开每个分页，同步分页的两种传输方式各打开一次。
 */
func settingsI18nTabs(st *PanelState, tt *mygoui.Tester, visit func(name string)) {
	for _, tab := range []SettingsTab{SettingsTabGeneral, SettingsTabCapture, SettingsTabClipboard, SettingsTabPrivacy, SettingsTabShortcuts} {
		st.SettingsTab.Set(tab)
		tt.Frame()
		visit(string(tab))
	}
	st.Sync.Enabled.Set(true)
	st.SettingsTab.Set(SettingsTabSync)
	for _, transport := range []domain.SyncTransport{domain.SyncTransportWebDAV, domain.SyncTransportLAN} {
		st.Sync.Transport.Set(transport)
		tt.Frame()
		visit("sync-" + string(transport))
	}
}

func requireTexts(t *testing.T, tt *mygoui.Tester, texts ...string) {
	t.Helper()
	tt.Frame()
	for _, text := range texts {
		// 时间格式会使用不换行的窄空格，比较时统一为普通空格。
		if !slices.ContainsFunc(tt.Texts(), func(got string) bool { return strings.ReplaceAll(got, "\u202f", " ") == text }) {
			t.Errorf("缺少 %q，当前为 %q", text, tt.Texts())
		}
	}
}

/**
 * TestSettingsHaveNoChineseInEnglish 验证全部分页在英文下没有残留中文，且信号读取均已追踪。
 */
func TestSettingsHaveNoChineseInEnglish(t *testing.T) {
	st := settingsI18nState()
	tt := mygoui.NewTester(PreferencesView(st), 760, 4200)
	defer tt.Close()
	i18ntest.Switch(t, tt, "en")
	settingsI18nTabs(st, tt, func(name string) {
		t.Run(name, func(t *testing.T) {
			i18ntest.AssertNoChinese(t, tt, "简体中文")
			if u := tt.Untracked(); len(u) > 0 {
				t.Errorf("未追踪的信号读取: %v", u)
			}
		})
	})
}

/**
 * TestSettingsSwitchLanguageInPlace 验证不切换分页时，标题、选项、数量与名称随语言原地更新，切回中文逐字不变。
 */
func TestSettingsSwitchLanguageInPlace(t *testing.T) {
	st := settingsI18nState()
	tt := mygoui.NewTester(PreferencesView(st), 760, 4200)
	defer tt.Close()

	st.SettingsTab.Set(SettingsTabClipboard)
	chinese := []string{"偏好设置", "剪切板与外观", "300 条", "1000 条", "7 天", "1 年", "当前不透明度 88%", "回收站当前 1 条 · 保留 24 小时"}
	st.UpdateSettings(func(cfg *domain.AppSettings) { cfg.PanelOpacity = 88 })
	requireTexts(t, tt, chinese...)

	i18ntest.Switch(t, tt, "en")
	requireTexts(t, tt, "Settings", "Clipboard & panel", "300 items", "1,000 items", "7 days", "1 year", "Opacity: 88%", "1 item in trash · Kept for 24 hours")
	st.TrashCount.Set(1280)
	requireTexts(t, tt, "1,280 items in trash · Kept for 24 hours")
	if _, ok := tt.AccessNamed("Paste directly"); !ok {
		t.Error("开关的辅助功能名称没有切换为英文")
	}

	st.SettingsTab.Set(SettingsTabGeneral)
	requireTexts(t, tt, "Warm Jade Amber", "Smoked Amber", "Ice Mist Blue", "Pine Ink Sage", "Match system", "简体中文", "English")
	st.SettingsTab.Set(SettingsTabCapture)
	requireTexts(t, tt, "Warm Glow", "Padding 32", "Corners 12", "Enhanced local recognition model", "Old libraries", "Moved Jan 2, 2027, 3:04 PM · 2.0 KB")
	if _, ok := tt.AccessNamed("Styling preset: Slate"); !ok {
		t.Error("缺少美化预设的英文名称")
	}

	tt.SetLocale("zh-Hans")
	requireTexts(t, tt, "暖玉微光", "内边距 32", "圆角 12", "本地增强识别模型", "2027-01-02 15:04 移走 · 2.0 KB")
	st.TrashCount.Set(1)
	st.SettingsTab.Set(SettingsTabClipboard)
	requireTexts(t, tt, chinese...)
}

/**
 * TestSyncTextsFollowLanguage 验证同步状态的单复数，以及切换语言前留下的表单提示会重新生成。
 */
func TestSyncTextsFollowLanguage(t *testing.T) {
	st := settingsI18nState()
	tt := mygoui.NewTester(PreferencesView(st), 760, 4200)
	defer tt.Close()
	st.Sync.Enabled.Set(true)
	st.Sync.Transport.Set(domain.SyncTransportWebDAV)
	st.SettingsTab.Set(SettingsTabSync)
	st.Sync.URLDraft.Set("https://dav.example.com/a")
	st.Sync.PassphraseDraft.Set("short")
	tt.Frame()
	if st.Sync.submitWebDAV(false) {
		t.Fatal("口令过短时不应提交")
	}
	requireTexts(t, tt, "同步口令至少需要 8 个字符", "上次同步 2027-01-02 15:04 · 上传 1 条 · 下载 1280 条", "每 15 分钟")

	i18ntest.Switch(t, tt, "en")
	requireTexts(t, tt, "The sync passphrase needs at least 8 characters",
		"Last synced Jan 2, 2027, 3:04 PM · 1 item uploaded · 1,280 items downloaded", "Every 15 minutes", "Unnamed device")
	if _, ok := tt.AccessNamed("Sync passphrase"); !ok {
		t.Error("缺少同步口令输入框的英文名称")
	}
	// 上层直接写入的文本没有来源，原样展示。
	st.Sync.FormError.Set("Custom problem")
	requireTexts(t, tt, "Custom problem")

	st.Sync.Transport.Set(domain.SyncTransportLAN)
	tt.Frame()
	if err := tt.Click("Unpair MacBook Air"); err != nil {
		t.Fatalf("点击撤销配对失败: %v", err)
	}
	if spec := st.ConfirmDialog.Spec.Peek(); spec.Title != "Unpair “MacBook Air”?" || i18ntest.HasChinese(spec.Title+spec.Message+spec.ConfirmLabel+spec.CancelLabel) {
		t.Errorf("确认框应为英文: %+v", spec)
	}
}

/**
 * TestPairingAndMigrationOverlaysInEnglish 验证配对与资料库移动弹窗在每个阶段都没有中文，且打开期间可以切换语言。
 */
func TestPairingAndMigrationOverlaysInEnglish(t *testing.T) {
	st := settingsI18nState()
	tt := mygoui.NewTester(PreferencesView(st), 760, 900)
	defer tt.Close()
	m := st.StorageMigration
	check := func(name string) {
		t.Helper()
		tt.Frame()
		t.Run(name, func(t *testing.T) { i18ntest.AssertNoChinese(t, tt, "简体中文") })
	}

	st.Sync.Transport.Set(domain.SyncTransportLAN)
	st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: "Mac mini", Code: "482913", Incoming: true})
	requireTexts(t, tt, "「Mac mini」请求与本机配对")
	i18ntest.Switch(t, tt, "en")
	requireTexts(t, tt, "“Mac mini” wants to pair with this Mac", "482 913")
	for _, phase := range []SyncPairingPhase{SyncPairingConnecting, SyncPairingCompare, SyncPairingWaiting, SyncPairingFailed} {
		st.Sync.SetPairing(SyncPairing{Phase: phase, DeviceID: "d1", DeviceName: "Mac mini", Code: "482913"})
		check("pairing-" + string(phase))
	}
	st.Sync.FinishPairing()

	m.RequestMigration("/Volumes/New/AmberClipper")
	check("migration-confirm")
	m.start()
	// 没有接线时立即以“尚未就绪”结束。
	requireTexts(t, tt, "Couldn’t move the library", "Moving the library isn’t available yet")
	check("migration-failed")
	st.Actions.StorageMigration.OnStart = func(string) {}
	m.dismiss()
	m.RequestMigration("/Volumes/New/AmberClipper")
	m.start()
	for _, phase := range []StorageMigrationPhase{
		StorageMigrationPrecheck, StorageMigrationFreeze, StorageMigrationCopy, StorageMigrationRewrite,
		StorageMigrationVerify, StorageMigrationCommit, StorageMigrationRollback,
	} {
		m.SetProgress(StorageMigrationProgress{Phase: phase, FilesDone: 1, FilesTotal: 1, BytesDone: 1024, BytesTotal: 2048})
		check("migration-" + string(phase))
	}
	requireTexts(t, tt, "1 of 1 file processed · 1.0 KB of 2.0 KB")
	m.SetProgress(StorageMigrationProgress{Phase: StorageMigrationVerify, FilesDone: 1200, FilesTotal: 3400})
	requireTexts(t, tt, "1,200 of 3,400 files processed")
	tt.SetLocale("zh-Hans")
	requireTexts(t, tt, "已处理 1200 个文件，共 3400 个")
	tt.SetLocale("en")

	m.Succeed("", "")
	check("migration-done")
	m.SetOldDataRemoved(1, "")
	requireTexts(t, tt, "Data at the original location was removed. 1 file that changed after the move was kept.")
	m.SetOldDataRemoved(2, "")
	requireTexts(t, tt, "Data at the original location was removed. 2 files that changed after the move were kept.")
	m.RequireRestart()
	check("migration-restart")
}

/**
 * TestLibraryOfflineText 验证资料库断开提示的单复数。
 */
func TestLibraryOfflineText(t *testing.T) {
	check := func(lang string, want ...string) {
		t.Helper()
		i18ntest.Use(t, lang)
		for missed, text := range want {
			if got := libraryOfflineText(LibraryOffline{Active: true, Missed: missed}); got != text {
				t.Errorf("%s 未保存 %d 次 = %q，期望 %q", lang, missed, got, text)
			}
		}
	}
	zh := "资料库所在的磁盘没有连接，现在复制的内容不会保存"
	check("zh-Hans", zh, zh+" · 已有 1 次复制没有保存", zh+" · 已有 2 次复制没有保存")
	en := "The disk with your library isn’t connected. Anything you copy now won’t be saved"
	check("en", en, en+" · 1 copy not saved so far", en+" · 2 copies not saved so far")
}

/**
 * TestExportSettingsEnglishPreviews 导出英文设置界面，检查换行与截断。仅在设置 AMBER_EXPORT_PREVIEWS 时运行。
 */
func TestExportSettingsEnglishPreviews(t *testing.T) {
	outDir := os.Getenv("AMBER_EXPORT_PREVIEWS")
	if outDir == "" {
		t.Skip("未设置 AMBER_EXPORT_PREVIEWS，跳过视觉预览图导出")
	}
	for _, size := range []struct {
		name          string
		width, height float32
	}{{"wide", 760, 1500}, {"narrow", 320, 2400}} {
		st := settingsI18nState()
		tt := mygoui.NewTester(PreferencesView(st), size.width, size.height)
		tt.SetScale(1.5)
		i18ntest.Switch(t, tt, "en")
		settingsI18nTabs(st, tt, func(name string) {
			path := filepath.Join(outDir, "settings-en-"+size.name+"-"+name+".png")
			if err := compositeOverBackdrop(path, tt.Image(), color.RGBA{R: 0xE8, G: 0xDF, B: 0xD0, A: 0xFF}); err != nil {
				t.Fatalf("写出预览图 %s 失败: %v", path, err)
			}
		})
		tt.Close()
	}
}
