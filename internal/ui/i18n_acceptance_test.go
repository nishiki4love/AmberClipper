/**
 * @file internal/ui/i18n_acceptance_test.go
 * @description 全部界面的多语言验收。每个场景只使用英文用户内容，因此残留的中文与未加伪语言标记的英文都来自界面本身。
 * 设置 AMBER_EXPORT_I18N 为输出目录时，另外导出中文、英文与伪语言的渲染图，供人工核对换行与截断。
 */
package ui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
)

/** acceptanceTheme 为一套主题与导出渲染图时使用的桌面底色。 */
type acceptanceTheme struct {
	name     string
	pack     domain.ThemePack
	dark     bool
	backdrop color.RGBA
}

var acceptanceThemes = []acceptanceTheme{
	{"warm", domain.ThemePackAmber, false, color.RGBA{R: 0xEC, G: 0xE8, B: 0xE0, A: 0xFF}},
	{"smoked", domain.ThemePackAmber, true, color.RGBA{R: 0x10, G: 0x13, B: 0x19, A: 0xFF}},
	{"ice", domain.ThemePackCool, false, color.RGBA{R: 0xE5, G: 0xED, B: 0xF5, A: 0xFF}},
	{"pine", domain.ThemePackCool, true, color.RGBA{R: 0x0E, G: 0x15, B: 0x12, A: 0xFF}},
}

/** acceptanceScene 为一个界面形态。open 返回视图，以及视图建立后把界面带到目标状态的步骤。 */
type acceptanceScene struct {
	name string
	w, h float32
	open func(th acceptanceTheme) (view func(), then func(tt *mygoui.Tester))
	// transient 返回短暂内容的辅助功能名称。这类内容在切换语言时会收起，切换后须重做一遍步骤，并确认它确实在界面上。
	transient func() string
}

var acceptanceNow = time.Unix(1_700_000_000, 0)

/** acceptancePanel 构造带有全部卡片类型、内置分组与计数的主面板状态。 */
func acceptancePanel(th acceptanceTheme, edge window.DockEdge) *PanelState {
	st := NewPanelState(nil, Actions{
		OnEditPinboard:   func(domain.Pinboard) {},
		StorageMigration: StorageMigrationActions{OnStart: func(string) {}},
	})
	st.Now.Set(acceptanceNow)
	st.ApplyThemePreset(th.pack, th.dark)
	st.SetDockEdge(edge)
	st.SetPinboards([]domain.Pinboard{
		{ID: 1, Name: "常用片段", ColorToken: "amber", SortOrder: 1, IsSystem: true},
		{ID: 2, Name: "网页书签", ColorToken: "indigo", SortOrder: 2, IsSystem: true},
		{ID: 3, Name: "代码与色值", ColorToken: "sage", SortOrder: 3, IsSystem: true},
		{ID: 4, Name: "Accounts", SortOrder: 4, IsEncrypted: true},
	})
	st.SetTopSourceApps([]domain.SourceAppStat{{SourceApp: "Figma", Count: 18}, {SourceApp: "Zed", Count: 14}, {SourceApp: "Safari", Count: 9}})
	items := englishSampleItems(acceptanceNow)
	st.SetItems(items, 1280)
	st.QueueCount.Set(3)
	st.TrashCount.Set(12)
	return st
}

func acceptanceSync(st *PanelState, transport domain.SyncTransport) {
	full := settingsI18nState()
	synced := full.Sync.Status.Peek().LastSyncedAt
	st.Sync.Enabled.Set(true)
	st.Sync.Transport.Set(transport)
	st.Sync.SetCredentialsSaved(true, true)
	st.Sync.SetPasswordServer("https://dav.example.com:443")
	st.Sync.SetStatus(SyncStatus{Phase: SyncPhaseFailed, LastSyncedAt: synced, Uploaded: 1, Downloaded: 1280, RemoteMissing: true, ClockHeldUntil: synced})
	st.Sync.SetSpaceDevices(full.Sync.SpaceDevices.Peek())
	st.Sync.SetDiscovered(full.Sync.Discovered.Peek())
	st.Sync.SetPeers(full.Sync.Peers.Peek())
	st.Sync.SetConflicts(full.Sync.Conflicts.Peek())
	st.StorageMigration.SetLocation("/Volumes/Data/AmberClipper", "/Library/AmberClipper")
	st.StorageMigration.SetRetained(full.StorageMigration.Retained.Peek())
}

/** panelScenes 为依附在主面板上的界面，在居中、侧边抽屉与底坞三种形态下各检查一遍。 */
func panelScenes() []acceptanceScene {
	type step = func(st *PanelState, tt *mygoui.Tester)
	quickLook := func(ct domain.ContentType) step {
		return func(st *PanelState, _ *mygoui.Tester) {
			i := slices.IndexFunc(st.Items.Peek(), func(it domain.ClipItem) bool { return it.ContentType == ct })
			st.OpenQuickLook(st.Items.Peek()[i])
		}
	}
	settings := func(tab SettingsTab, transport domain.SyncTransport, page int) step {
		return func(st *PanelState, tt *mygoui.Tester) {
			if transport != "" {
				acceptanceSync(st, transport)
			}
			st.OpenSettings(tab)
			tt.Advance(time.Second)
			size := tt.Image().Bounds()
			tt.Scroll(mygoui.Point{X: float32(size.Dx()) * 0.7, Y: float32(size.Dy()) * 0.6}, 0, float32(page)*380)
		}
	}
	steps := []struct {
		name string
		do   step
	}{
		{"panel", func(*PanelState, *mygoui.Tester) {}},
		{"panel-filters", func(st *PanelState, _ *mygoui.Tester) { st.FilterBarExpanded.Set(true) }},
		{"panel-select", func(st *PanelState, _ *mygoui.Tester) {
			st.HandleCardSelect(1, false, false)
			st.HandleCardSelect(2, true, false)
		}},
		{"panel-empty", func(st *PanelState, _ *mygoui.Tester) { st.SetItems(nil, 0) }},
		{"panel-locked", func(st *PanelState, _ *mygoui.Tester) { st.SelectPinboard(4) }},
		{"panel-blur", func(st *PanelState, _ *mygoui.Tester) { st.SetAutoSafeBlur(true, nil) }},
		{"panel-offline", func(st *PanelState, _ *mygoui.Tester) { st.LibraryOffline.Set(LibraryOffline{Active: true, Missed: 3}) }},
		{"panel-toast", func(st *PanelState, _ *mygoui.Tester) {
			st.AssignItemsToPinboard(st.Items.Peek()[:1], 1)
		}},
		{"quicklook-text", quickLook(domain.ContentTypeText)},
		{"quicklook-edit", func(st *PanelState, _ *mygoui.Tester) {
			st.OpenQuickLook(st.Items.Peek()[0])
			st.EnterQuickLookEdit()
			st.QuickLookChange.Set(QuickLookUpdated)
		}},
		{"quicklook-image-nearby", func(st *PanelState, _ *mygoui.Tester) {
			st.OpenQuickLook(st.Items.Peek()[1])
			entries := sampleNearbyEntries(acceptanceNow)
			for i, title := range []string{"Login copy", "Design guide", "#C98A2C", "Old login page", "Gap constant"} {
				entries[i].Item.Title = title
			}
			entries[0].Item.ContentText = "Keep the button and the input 24px apart, and show errors below the input."
			st.SetNearbyContext(st.NearbyContextGeneration(), entries)
			st.NearbyExpanded.Set(true)
		}},
		{"quicklook-code", quickLook(domain.ContentTypeCode)},
		{"quicklook-link", quickLook(domain.ContentTypeLink)},
		{"quicklook-color", quickLook(domain.ContentTypeColor)},
		{"quicklook-file", quickLook(domain.ContentTypeFile)},
		{"quicklook-secret", quickLook(domain.ContentTypeSecret)},
		{"quicklook-template", quickLook(domain.ContentTypeTemplate)},
		{"settings-general", settings(SettingsTabGeneral, "", 0)},
		{"settings-general-2", settings(SettingsTabGeneral, "", 2)},
		{"settings-capture", settings(SettingsTabCapture, domain.SyncTransportLAN, 0)},
		{"settings-capture-2", settings(SettingsTabCapture, domain.SyncTransportLAN, 1)},
		{"settings-capture-3", settings(SettingsTabCapture, domain.SyncTransportLAN, 9)},
		{"settings-clipboard", settings(SettingsTabClipboard, "", 0)},
		{"settings-clipboard-2", settings(SettingsTabClipboard, "", 9)},
		{"settings-privacy", settings(SettingsTabPrivacy, "", 0)},
		{"settings-privacy-2", settings(SettingsTabPrivacy, "", 9)},
		{"settings-shortcuts", settings(SettingsTabShortcuts, "", 0)},
		{"settings-shortcuts-2", settings(SettingsTabShortcuts, "", 9)},
		{"settings-webdav", settings(SettingsTabSync, domain.SyncTransportWebDAV, 0)},
		{"settings-webdav-2", settings(SettingsTabSync, domain.SyncTransportWebDAV, 1)},
		{"settings-webdav-3", settings(SettingsTabSync, domain.SyncTransportWebDAV, 2)},
		{"settings-webdav-4", settings(SettingsTabSync, domain.SyncTransportWebDAV, 3)},
		{"settings-webdav-5", settings(SettingsTabSync, domain.SyncTransportWebDAV, 19)},
		{"settings-lan", settings(SettingsTabSync, domain.SyncTransportLAN, 1)},
		{"settings-confirm", func(st *PanelState, _ *mygoui.Tester) {
			st.OpenSettings(SettingsTabClipboard)
			st.ChangeRetention(st.Settings.Peek().RetentionCount, domain.RetentionDays(1))
		}},
		{"editor-smart", func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 7, Name: "Invoices", Mode: PinboardModeSmart, AutoApplyEnabled: true, PreviewCount: 42,
				Conditions: []PinboardRuleCondition{{Field: SmartRuleFieldContentType, Operator: SmartRuleOpEquals, Value: "code, color"},
					{Field: SmartRuleFieldCharCount, Operator: SmartRuleOpBetween, Value: "9"}}})
			st.PinboardEditor.Save()
		}},
		{"editor-manual", func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 7, Name: "Invoices", Mode: PinboardModeManual})
		}},
		{"editor-private", func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 4, Name: "Accounts", Mode: PinboardModeEncrypted})
		}},
		{"editor-delete", func(st *PanelState, _ *mygoui.Tester) {
			st.PinboardEditor.OpenSpec(PinboardEditorSpec{PinboardID: 4, Name: "Accounts", Mode: PinboardModeEncrypted})
			st.PinboardEditor.RequestDelete()
		}},
		{"vault-setup", func(st *PanelState, _ *mygoui.Tester) {
			st.VaultModal.OpenMode(VaultModalSetup, "Accounts")
			st.VaultModal.SubmitSetup()
		}},
		{"vault-recovery", func(st *PanelState, _ *mygoui.Tester) {
			st.VaultModal.OpenMode(VaultModalSetup, "Accounts")
			st.VaultModal.ShowRecoveryKey("AMBR-7K2M-9QXD-4TWN-PL6H-3VRC-8JYF-Z5GB")
		}},
		{"vault-unlock", func(st *PanelState, _ *mygoui.Tester) { st.VaultModal.OpenMode(VaultModalUnlock, "Accounts") }},
		{"vault-manage", func(st *PanelState, _ *mygoui.Tester) { st.VaultModal.OpenMode(VaultModalManage, "Accounts") }},
		{"migration-confirm", func(st *PanelState, _ *mygoui.Tester) { acceptanceMigrate(st) }},
		{"migration-copy", func(st *PanelState, _ *mygoui.Tester) {
			acceptanceMigrate(st)
			st.StorageMigration.start()
			st.StorageMigration.SetProgress(StorageMigrationProgress{Phase: StorageMigrationCopy, FilesDone: 1200, FilesTotal: 3400, BytesDone: 1 << 30, BytesTotal: 5 << 29, Cancelable: true,
				CurrentFile: "media/originals/3f9a/3f9a1d6c0b7e42d58a8f21c4e97b03d1f6a5c2e8b4907d3e1c6f5a2b8d9e0f71.png"})
		}},
		{"migration-done", func(st *PanelState, _ *mygoui.Tester) { acceptanceMigrate(st); st.StorageMigration.Succeed("", "") }},
		{"migration-failed", func(st *PanelState, _ *mygoui.Tester) { acceptanceMigrate(st); st.StorageMigration.Fail("x") }},
		{"pairing-compare", func(st *PanelState, _ *mygoui.Tester) {
			acceptanceSync(st, domain.SyncTransportLAN)
			st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: "Studio Mac mini", Code: "482913", Incoming: true})
		}},
		{"pairing-failed", func(st *PanelState, _ *mygoui.Tester) {
			acceptanceSync(st, domain.SyncTransportLAN)
			st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: "Studio Mac mini", Code: "1"})
		}},
		{"permission", func(st *PanelState, _ *mygoui.Tester) { st.ShowPermissionGuide(PermissionGuideScreenRecording) }},
		{"collage", func(st *PanelState, _ *mygoui.Tester) {
			items := st.Items.Peek()
			second := items[1]
			second.ID = 99
			st.SetItems([]domain.ClipItem{items[1], second}, 2)
			st.HandleCardSelect(0, false, false)
			st.HandleCardSelect(1, true, false)
			st.OpenCollageModal()
		}},
	}
	layouts := []struct {
		name string
		w, h float32
		edge window.DockEdge
	}{
		{"center", 944, 656, window.DockCenter},
		{"drawer", 380, 760, window.DockRight},
		{"dock", 1248, 460, window.DockBottom},
	}
	var scenes []acceptanceScene
	for _, l := range layouts {
		for _, sc := range steps {
			scene := acceptanceScene{name: sc.name + "-" + l.name, w: l.w, h: l.h, open: func(th acceptanceTheme) (func(), func(*mygoui.Tester)) {
				st := acceptancePanel(th, l.edge)
				return PanelView(st), func(tt *mygoui.Tester) { sc.do(st, tt) }
			}}
			if sc.name == "panel-toast" {
				scene.transient = locales.PanelDismissNotice
			}
			scenes = append(scenes, scene)
		}
	}
	return scenes
}

func acceptanceMigrate(st *PanelState) {
	st.StorageMigration.SetLocation("/Users/ada/Library/Application Support/AmberClipper", "/Users/ada/Library/Application Support/AmberClipper")
	st.StorageMigration.RequestMigration("/Volumes/External/Work/AmberClipper library")
}

/** windowScenes 为独立窗口。 */
func windowScenes() []acceptanceScene {
	signal := func(th acceptanceTheme) *mygoui.Signal[theme.Theme] {
		return mygoui.NewSignal(acceptancePanel(th, window.DockCenter).Theme.Peek())
	}
	only := func(view func()) (func(), func(*mygoui.Tester)) { return view, func(*mygoui.Tester) {} }
	scene := func(name string, w, h float32, view func(th *mygoui.Signal[theme.Theme]) func()) acceptanceScene {
		return acceptanceScene{name: name, w: w, h: h, open: func(th acceptanceTheme) (func(), func(*mygoui.Tester)) { return only(view(signal(th))) }}
	}
	overlay := func(mode CaptureOverlayMode, tool capture.ToolType, prepare func(*CaptureOverlayState)) func(*mygoui.Signal[theme.Theme]) func() {
		return func(th *mygoui.Signal[theme.Theme]) func() {
			sess := makeTestCaptureSession()
			sess.BeginDrag(100, 100)
			sess.UpdateDrag(500, 400)
			sess.EndDrag()
			st := NewCaptureOverlayState(sess, th, mode, CaptureOverlayActions{})
			st.SyncFromSession()
			st.ActiveTool.Set(tool)
			if prepare != nil {
				prepare(st)
			}
			return CaptureOverlayView(st)
		}
	}
	shot := englishSampleItems(acceptanceNow)[1]
	return []acceptanceScene{
		{name: "settings-window", w: 760, h: 620, open: func(th acceptanceTheme) (func(), func(*mygoui.Tester)) {
			return only(PreferencesView(acceptancePanel(th, window.DockCenter)))
		}},
		{name: "settings-window-min", w: 320, h: 640, open: func(th acceptanceTheme) (func(), func(*mygoui.Tester)) {
			return only(PreferencesView(acceptancePanel(th, window.DockCenter)))
		}},
		scene("capture-hover", 1000, 700, func(th *mygoui.Signal[theme.Theme]) func() {
			sess := makeTestCaptureSession()
			sess.HoverAt(240, 180)
			st := NewCaptureOverlayState(sess, th, CaptureModeRegionOverlay, CaptureOverlayActions{})
			st.HoveredWindowTitle.Set("Preview")
			return CaptureOverlayView(st)
		}),
		scene("capture-rect", 1280, 800, overlay(CaptureModeRegionOverlay, capture.ToolRect, nil)),
		scene("capture-step", 1280, 800, overlay(CaptureModeRegionOverlay, capture.ToolStep, nil)),
		scene("capture-text", 1280, 800, overlay(CaptureModeRegionOverlay, capture.ToolText, nil)),
		scene("capture-mosaic", 1280, 800, overlay(CaptureModeRegionOverlay, capture.ToolMosaic, nil)),
		scene("capture-beautify", 1280, 800, overlay(CaptureModeRegionOverlay, capture.ToolSelect, func(st *CaptureOverlayState) { st.ToggleBeautify() })),
		scene("annotate", 1000, 700, overlay(CaptureModeImageEditor, capture.ToolText, nil)),
		scene("countdown", window.DefaultCountdownWidthEnglish, 48, func(th *mygoui.Signal[theme.Theme]) func() {
			return CountdownOverlayView(NewCountdownOverlayState(3, th, nil))
		}),
		scene("scroll-capture", 1440, 900, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewScrollCaptureUIState(domain.Rect{Width: 1440, Height: 900}, domain.Rect{X: 300, Y: 100, Width: 600, Height: 500}, th, ScrollCaptureActions{})
			st.ApplyProgress(domain.ScrollCaptureProgress{State: domain.ScrollCaptureStateManualRunning, FrameCount: 12, TotalHeight: 1280})
			return ScrollCaptureView(st)
		}),
		scene("viewer", 860, 620, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewImageViewerState([]domain.ClipItem{shot, shot}, 0, th, ImageViewerActions{})
			st.SetSourceImage(makeSampleNRGBA(600, 400, color.NRGBA{R: 200, G: 160, B: 110, A: 255}))
			st.RotateCW()
			return ImageViewerView(st)
		}),
		scene("ocr", 620, 620, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewOCRWindowState(th, OCRWindowActions{})
			st.SetAnalysis(ocr.AnalysisResult{
				OCR:     domain.OCRResult{FullText: "Keep the button and the input 24px apart.", Engine: "apple_vision_fallback", Duration: 128 * time.Millisecond},
				QRCodes: []domain.QRCodeItem{{Payload: "https://example.com", IsURL: true}, {Payload: "WIFI:S:Studio;;"}},
			})
			return OCRWindowView(st)
		}),
		scene("ocr-loading", 620, 620, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewOCRWindowState(th, OCRWindowActions{})
			st.SetLoading(true)
			return OCRWindowView(st)
		}),
		scene("workshop", 880, 580, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewTextWorkshopState("one\u200b two\nthree", 7, th, TextWorkshopActions{})
			st.RegexPattern.Set("(")
			st.RefreshRegexMatchCount()
			return TextWorkshopView(st)
		}),
		scene("template", 640, 520, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewTemplateModalState(th, TemplateModalActions{})
			st.OpenTemplate("Reply", "{{date}} {{input:Name|Ada}} {{clipboard}}", nil, map[string]string{"date": "2027-01-02", "clipboard": ""})
			return TemplateModalView(st)
		}),
		scene("queue-pill", 320, 44, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewQueueCapsuleState(th, QueueCapsuleActions{})
			st.SetItems([]QueueCapsuleEntry{{ID: 1, Preview: "Ada"}, {ID: 2, Preview: "Bob"}})
			return QueueCapsuleView(st)
		}),
		scene("queue-panel", 336, 400, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewQueueCapsuleState(th, QueueCapsuleActions{})
			st.SetItems([]QueueCapsuleEntry{{ID: 1}, {ID: 2, Preview: "Bob"}})
			st.SetExpanded(true)
			return QueueCapsuleView(st)
		}),
		scene("queue-empty", 336, 400, func(th *mygoui.Signal[theme.Theme]) func() {
			st := NewQueueCapsuleState(th, QueueCapsuleActions{})
			st.SetExpanded(true)
			return QueueCapsuleView(st)
		}),
		scene("trash", 900, 600, func(th *mygoui.Signal[theme.Theme]) func() { return TrashView(acceptanceTrash(th, 4)) }),
		scene("trash-narrow", 380, 760, func(th *mygoui.Signal[theme.Theme]) func() { return TrashView(acceptanceTrash(th, 4)) }),
		scene("trash-empty", 900, 600, func(th *mygoui.Signal[theme.Theme]) func() { return TrashView(acceptanceTrash(th, 0)) }),
		scene("trash-confirm", 900, 600, func(th *mygoui.Signal[theme.Theme]) func() {
			st := acceptanceTrash(th, 4)
			st.RequestEmptyTrash()
			return TrashView(st)
		}),
	}
}

func acceptanceTrash(th *mygoui.Signal[theme.Theme], count int) *TrashViewState {
	items := englishSampleItems(acceptanceNow)[:count]
	for i := range items {
		deleted := acceptanceNow.Add(-time.Duration(i) * 7 * time.Hour)
		items[i].DeletedAt = &deleted
	}
	st := NewTrashViewState(th, TrashViewActions{})
	st.Now.Set(acceptanceNow)
	st.SetItems(items)
	return st
}

/**
 * openScene 建立视图并切换到指定语言，与用户在界面打开期间切换语言的过程一致。
 * @returns 视图，以及之后再切换语言的函数。
 */
func openScene(t *testing.T, sc acceptanceScene, th acceptanceTheme, lang string) (*mygoui.Tester, func(lang string)) {
	t.Helper()
	// 目录语言是全局状态，先清除上一个场景切换过的语言，状态里由构造函数写入的文案才会是中文。
	mygoui.NewTester(func() {}, 1, 1).Close()
	view, then := sc.open(th)
	tt := mygoui.NewTester(view, sc.w, sc.h)
	tt.Frame()
	then(tt)
	tt.Advance(time.Second)
	settle := func(lang string) {
		tt.SetLocale(lang)
		tt.Advance(time.Second)
		if sc.transient == nil {
			return
		}
		then(tt)
		tt.Frame()
		if _, ok := tt.AccessNamed(sc.transient()); !ok {
			t.Errorf("%s: %s 下没有出现要检查的内容 %q", sc.name, lang, sc.transient())
		}
	}
	if lang != "zh-Hans" {
		i18ntest.Switch(t, tt, lang)
		settle(lang)
	}
	return tt, settle
}

func acceptanceScenes() []acceptanceScene { return append(panelScenes(), windowScenes()...) }

/** sceneTexts 返回视图中的全部可见文本与辅助功能文本。 */
func sceneTexts(tt *mygoui.Tester) []string {
	texts := tt.Texts()
	for _, a := range tt.AccessAll() {
		texts = append(texts, a.Name, a.Value, a.Description, a.Placeholder, a.RoleDescription)
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

/**
 * TestEveryInterfaceIsLocalized 验证每个界面在英文下没有中文，在伪语言下每一段文案都带有目录标记。
 */
func TestEveryInterfaceIsLocalized(t *testing.T) {
	plain := map[string][]string{}
	for i, sc := range acceptanceScenes() {
		tt, settle := openScene(t, sc, acceptanceThemes[i%len(acceptanceThemes)], "en-XA")
		for _, text := range sceneTexts(tt) {
			if rest := unmarkedText(text); rest != "" {
				plain[rest] = append(plain[rest], sc.name)
			}
		}
		settle("en")
		t.Run(sc.name, func(t *testing.T) {
			i18ntest.AssertNoChinese(t, tt, "简体中文")
			assertFitsParent(t, tt, sc.w, strings.HasSuffix(sc.name, "-dock"))
		})
		tt.Close()
	}
	for rest, scenes := range plain {
		t.Errorf("没有走文案目录: %q（%s）", rest, scenes[0])
	}
}

/**
 * assertFitsParent 验证英文没有把控件挤出所在容器或窗口的左右边缘。分组标签栏与底坞画廊可以横向滚动，不在检查之列。
 */
func assertFitsParent(t *testing.T, tt *mygoui.Tester, width float32, gallery bool) {
	t.Helper()
	nodes := map[uint64]mygoui.AccessInfo{}
	for _, a := range tt.AccessAll() {
		nodes[a.ID] = a
	}
	for _, a := range nodes {
		if a.Role != mygoui.RoleButton && a.Role != mygoui.RoleTextField {
			continue
		}
		scrolls, left, right := false, float32(0), width
		for p, ok := nodes[a.ParentID]; ok; p, ok = nodes[p.ParentID] {
			if p.Name == locales.PanelGroupTabsLabel() || gallery && p.UnclippedBounds.X+p.UnclippedBounds.W > width+1 {
				scrolls = true
			}
			if b := p.UnclippedBounds; b.W > 0 {
				left, right = max(left, b.X), min(right, b.X+b.W)
			}
		}
		if b := a.UnclippedBounds; !scrolls && b.W > 0 && (b.X < left-1 || b.X+b.W > right+1) {
			t.Errorf("%q 超出容器: %.0f 至 %.0f，可用范围 %.0f 至 %.0f", a.Name, b.X, b.X+b.W, left, right)
		}
	}
}

/** unmarkedText 去掉伪语言加了方括号的部分，返回剩余部分中仍含文字的内容。 */
func unmarkedText(text string) string {
	depth, rest := 0, strings.Builder{}
	for _, r := range text {
		switch {
		case r == '[':
			depth++
		case r == ']' && depth > 0:
			depth--
		case depth == 0:
			rest.WriteRune(r)
		}
	}
	left := strings.Trim(ordinalPattern.ReplaceAllString(rest.String(), ""), " ·")
	if !wordPattern.MatchString(left) || identifierPattern.MatchString(left) || slices.Contains(neutralTexts, left) {
		return ""
	}
	return left
}

var (
	wordPattern = regexp.MustCompile(`\p{Han}|[A-Za-z]{2,}`)
	/** ordinalPattern 为卡片序号，多选时前面还有选择顺序与中点。 */
	ordinalPattern = regexp.MustCompile(`^(?: · )?\d+ · `)
	/** identifierPattern 匹配不随语言变化的标识：应用标识与域名、文件名与路径、网址、色值、尺寸与文件大小。 */
	identifierPattern = regexp.MustCompile(`(?s)^(?:[\w-]+(?:\.[\w-]+)+|\.\w+|[~/].*|[a-z]+://\S+|media/\S+|#[0-9A-F]{6}|(?:rgb|hsl|oklch)\(.*\)|[\d.]+(?: × \d+)? (?:px|KB))$`)
)

/** neutralTexts 为两种语言写法相同的名称与按键，以及场景里的用户内容。 */
var neutralTexts = []string{
	// 语言以自称显示，色值格式、按键与产品名不翻译。
	"简体中文", "English", "HEX", "RGB", "HSL", "OKLCH", "HEX · RGB · OKLCH", "Esc", "Tab", "Shift", "ONNX", "AmberClipper v0.1.0",
	"DingTalk", "Discord", "Feishu", "Lark", "Loom", "Microsoft Teams", "OBS", "QuickTime Player", "ScreenFlow", "Slack", "TencentMeeting", "Webex",
	// 场景里的用户内容。
	"Accounts", "Invoices", "Note", "Notes", "Greeting", "Hi {{name}}", "Figma", "Safari", "Zed", "Studio", "Mac mini", "MacBook Air", "Meeting notes",
	"Old login page", "Gap constant", "const gap = 24; export default gap;", "package main\n\nfunc main() {}", "Ada", "Bob", "Name", "Reply",
	"Keep the button and the input 24px apart, and show errors below the input.", "Keep the button and the input 24px apart.",
	"WIFI:S:Studio;;", "one\u200b two", "three", "sk-••••", "sk-••••••uvwx", "AMBR-7K2M-9QXD-4TWN-PL6H-3VRC-8JYF-Z5GB",
	"{{date}} = 2027-01-02", "{{clipboard}} = {{clipboard}}", "2027-01-02 Ada {{clipboard}}",
}

/**
 * TestExportInterfacePreviews 导出全部界面的渲染图。AMBER_EXPORT_I18N 为输出目录，AMBER_EXPORT_LANGS 为语言列表，默认 en。
 */
func TestExportInterfacePreviews(t *testing.T) {
	outDir := os.Getenv("AMBER_EXPORT_I18N")
	if outDir == "" {
		t.Skip("未设置 AMBER_EXPORT_I18N，跳过渲染图导出")
	}
	langs := strings.Split(os.Getenv("AMBER_EXPORT_LANGS"), ",")
	if langs[0] == "" {
		langs = []string{"en"}
	}
	filter := regexp.MustCompile(os.Getenv("AMBER_EXPORT_SCENES"))
	for i, sc := range acceptanceScenes() {
		if !filter.MatchString(sc.name) {
			continue
		}
		th := acceptanceThemes[i%len(acceptanceThemes)]
		for _, lang := range langs {
			tt, _ := openScene(t, sc, th, lang)
			tt.SetScale(1.5)
			tt.Frame()
			dir := filepath.Join(outDir, lang)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := compositeOverBackdrop(filepath.Join(dir, fmt.Sprintf("%s.png", sc.name)), tt.Image(), th.backdrop); err != nil {
				t.Fatal(err)
			}
			tt.Close()
		}
	}
}
