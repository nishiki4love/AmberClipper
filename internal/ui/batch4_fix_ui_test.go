/**
 * @file internal/ui/batch4_fix_ui_test.go
 * @description 批次 4 独立审查所发现界面缺陷的回归测试：配对弹窗首屏可见、速览版本跟踪、设置内提示、
 * 密码归属与旧资料库列表。
 */
package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * TestPairingCodeVisibleWithoutScrolling 验证对方发起配对时，配对码与确认、取消按钮在三态与独立设置窗的首屏完整可见并可点击，
 * 与设置页先后打开的顺序无关。
 */
func TestPairingCodeVisibleWithoutScrolling(t *testing.T) {
	longName := "客厅里那台名字特别特别长的 Mac mini（2026 款）"
	for _, lay := range []struct {
		name string
		w, h float32
		edge window.DockEdge
		// prefs 表示在独立设置窗中呈现，settingsFirst 表示设置页先于配对打开。
		prefs, settingsFirst bool
	}{
		{"居中态", 944, 656, window.DockCenter, false, false},
		{"居中态，设置已打开", 944, 656, window.DockCenter, false, true},
		{"抽屉态", 396, 760, window.DockRight, false, false},
		{"最窄抽屉态", 380, 560, window.DockLeft, false, true},
		{"底坞态", 1248, 460, window.DockBottom, false, false},
		{"最矮底坞态", 1224, 320, window.DockTop, false, true},
		{"独立设置窗", 780, 540, window.DockCenter, true, false},
		{"最小设置窗", 660, 460, window.DockCenter, true, false},
	} {
		confirmed := 0
		st := NewPanelState(nil, Actions{Sync: SyncSettingsActions{OnConfirmPairing: func(string) { confirmed++ }}})
		st.UpdateSettings(func(c *domain.AppSettings) { c.SyncEnabled, c.SyncTransport = true, domain.SyncTransportLAN })
		st.SetDockEdge(lay.edge)
		view := PanelView(st)
		if lay.prefs {
			st.SettingsTab.Set(SettingsTabSync)
			view = PreferencesView(st)
		}
		tt := mygoui.NewTester(view, lay.w, lay.h)
		tt.Frame()
		if lay.settingsFirst {
			st.OpenSettings(SettingsTabSync)
			tt.Advance(time.Second)
		}
		st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceID: "d1", DeviceName: longName, Code: "048213", Incoming: true})
		if !lay.settingsFirst && !lay.prefs {
			tt.Frame()
			st.OpenSettings(SettingsTabSync)
		}
		tt.Advance(time.Second)
		for _, label := range []string{"048 213", "两端一致，确认配对", "不一致，取消配对"} {
			r, ok := tt.Find(label)
			if !ok || r.W <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > lay.w || r.Y+r.H > lay.h {
				t.Errorf("%s：「%s」不在首屏: %v", lay.name, label, r)
			}
		}
		if !tt.HasText("请求与本机配对") {
			t.Errorf("%s：应说明是谁发起的配对: %v", lay.name, tt.Texts())
		}
		// 习惯性的回车与空格不应被当作确认。
		tt.Key(0, mygoui.KeyEnter)
		tt.Key(0, mygoui.KeySpace)
		if confirmed != 0 {
			t.Errorf("%s：没有点击确认却通过了配对", lay.name)
		}
		if err := tt.Click("两端一致，确认配对"); err != nil || confirmed != 1 {
			t.Errorf("%s：确认按钮被遮挡: %v", lay.name, err)
		}
		assertStrictReactiveIntegrity(t, tt)
		tt.Close()
	}
}

/**
 * TestPairingEscapeRejects 验证 Esc 按不一致处理并只关闭配对弹窗，点击遮罩不会误拒绝。
 */
func TestPairingEscapeRejects(t *testing.T) {
	canceled := 0
	st, tt := newBatch3Panel(t, Actions{Sync: SyncSettingsActions{OnCancelPairing: func(string) { canceled++ }}})
	st.UpdateSettings(func(c *domain.AppSettings) { c.SyncEnabled, c.SyncTransport = true, domain.SyncTransportLAN })
	st.OpenSettings(SettingsTabSync)
	st.Sync.SetPairing(SyncPairing{Phase: SyncPairingCompare, DeviceName: "工作室", Code: "048213"})
	tt.Advance(time.Second)
	tt.ClickAt(mygoui.Point{X: 6, Y: 6})
	tt.Frame()
	if canceled != 0 || !st.HasOpenOverlay() {
		t.Fatal("点击遮罩不应拒绝配对")
	}
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if canceled != 1 || tt.HasText("048 213") || !st.SettingsOpen.Peek() {
		t.Fatalf("Esc 应只取消配对: canceled=%d", canceled)
	}
}

/**
 * TestQuickLookRefreshRules 验证浏览中的速览、返回入口与关联记录随库更新；编辑中只提示，取消后再换成新版本；
 * 开始编辑时先取最新内容。
 */
func TestQuickLookRefreshRules(t *testing.T) {
	rows := map[int64]*domain.ClipItem{}
	load := func(id int64) (*domain.ClipItem, bool) {
		if it := rows[id]; it != nil {
			copied := *it
			return &copied, true
		}
		return nil, true
	}
	var saved []domain.ClipItem
	st, tt := newBatch3Panel(t, Actions{
		OnLoadLatestItem: load,
		OnEditSave:       func(item domain.ClipItem, _, _ string) { saved = append(saved, item) },
	})
	item := domain.ClipItem{ID: 900, ContentType: domain.ContentTypeText, Title: "标题", ContentText: "第一版", ContentHash: "h1"}
	put := func(text, hash string) {
		next := item
		next.ContentText, next.ContentHash = text, hash
		rows[item.ID] = &next
	}
	put("第一版", "h1")
	st.OpenQuickLook(item)
	tt.Frame()

	put("第二版", "h2")
	st.RefreshQuickLook(load)
	tt.Frame()
	if !tt.HasText("第二版") || tt.HasText("第一版") {
		t.Fatalf("浏览中应展示新版本: %v", tt.Texts())
	}
	// 同步通知还没有到达时，开始编辑也以最新内容为基线。
	put("第三版", "h3")
	mustClick(t, tt, "编辑内容")
	if st.QuickLookDraftContent.Peek() != "第三版" {
		t.Fatalf("应从最新内容开始编辑: %q", st.QuickLookDraftContent.Peek())
	}
	st.QuickLookDraftContent.Set("我的草稿")
	put("第四版", "h4")
	st.RefreshQuickLook(load)
	tt.Frame()
	if st.QuickLookDraftContent.Peek() != "我的草稿" || !tt.HasText("两份都会保留") {
		t.Fatalf("编辑中应保留草稿并提示: %v", tt.Texts())
	}
	mustClick(t, tt, "保存修改")
	if len(saved) != 1 || saved[0].ContentText != "第三版" || tt.HasText("两份都会保留") {
		t.Fatalf("保存时应交出编辑开始时的基线: %+v", saved)
	}

	// 取消编辑后展示编辑期间到达的版本；没有改动的保存不写库。
	st.OpenQuickLook(*rows[item.ID])
	st.EnterQuickLookEdit()
	put("第五版", "h5")
	st.RefreshQuickLook(load)
	tt.Key(0, mygoui.KeyEscape)
	tt.Frame()
	if !tt.HasText("第五版") || !st.QuickLookOpen.Peek() {
		t.Fatalf("取消编辑后应展示新版本: %v", tt.Texts())
	}
	st.EnterQuickLookEdit()
	st.SaveQuickLookEdit()
	if len(saved) != 1 {
		t.Fatal("没有改动时不应写库")
	}

	// 编辑期间被删除：先提示，取消编辑后关闭。
	st.EnterQuickLookEdit()
	delete(rows, item.ID)
	st.RefreshQuickLook(load)
	tt.Frame()
	if !tt.HasText("已被删除") || !st.QuickLookEditMode.Peek() {
		t.Fatal("编辑期间被删除应提示并保留输入")
	}
	st.CancelQuickLookEdit()
	if st.QuickLookOpen.Peek() {
		t.Fatal("条目已不在，取消编辑后应关闭速览")
	}

	// 暂时读不到时保持现状。
	st.OpenQuickLook(item)
	st.RefreshQuickLook(func(int64) (*domain.ClipItem, bool) { return nil, false })
	if !st.QuickLookOpen.Peek() {
		t.Fatal("读取失败不应当作已删除")
	}

	// 查看关联记录时，原图与关联列表同样更新。
	photo := domain.ClipItem{ID: 901, ContentType: domain.ContentTypeImage, Title: "旧图名", ContentHash: "p1"}
	note := domain.ClipItem{ID: 902, ContentType: domain.ContentTypeText, ContentText: "旧笔记", ContentHash: "n1"}
	gone := domain.ClipItem{ID: 903, ContentType: domain.ContentTypeText, ContentText: "会被删除", ContentHash: "g1"}
	st.OpenQuickLook(photo)
	st.SetNearbyContext(st.NearbyContextGeneration(), []clip.ContextEntry{{Item: note}, {Item: gone}})
	st.OpenNearbyItem(note)
	newPhoto, newNote := photo, note
	newPhoto.Title, newNote.ContentText = "新图名", "新笔记"
	rows[photo.ID], rows[note.ID] = &newPhoto, &newNote
	st.RefreshQuickLook(load)
	if st.QuickLookItem.Peek().ContentText != "新笔记" || len(st.NearbyContext.Peek()) != 1 || st.NearbyContext.Peek()[0].Item.ContentText != "新笔记" {
		t.Fatalf("关联记录没有更新: %+v", st.NearbyContext.Peek())
	}
	if !st.ReturnToQuickLookOrigin() || st.QuickLookItem.Peek().Title != "新图名" {
		t.Fatalf("返回后应是新版本的原图: %+v", st.QuickLookItem.Peek())
	}
}

/**
 * TestSettingsNoticeLifecycle 验证提示只在设置打开时就地显示一份，切换分页与关闭设置后不残留。
 */
func TestSettingsNoticeLifecycle(t *testing.T) {
	st, tt := newBatch3Panel(t, Actions{})
	st.ShowToast("与设置无关的提示")
	st.OpenSettings(SettingsTabGeneral)
	tt.Frame()
	if _, ok := tt.Find("设置操作结果"); ok || tt.HasText("与设置无关的提示") {
		t.Fatal("打开设置之前的提示不应带进设置")
	}
	st.ShowSettingsError("操作没有完成")
	tt.Frame()
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "操作没有完成"); n != 1 {
		t.Fatalf("应只显示一份提示: %d", n)
	}
	mustClick(t, tt, "同步")
	if tt.HasText("操作没有完成") {
		t.Fatal("切换分页后不应残留上一页的结果")
	}
	st.ShowToast("已保存")
	tt.Frame()
	mustClick(t, tt, "收起设置提示")
	st.ShowToast("已保存")
	st.CloseSettings()
	tt.Frame()
	if tt.HasText("已保存") {
		t.Fatal("已经看过的提示不应在主面板重复")
	}
}

/**
 * TestPasswordBelongsToServer 验证地址换到另一台服务器后必须重新填写密码，同一台服务器的不同路径与写法不受影响。
 */
func TestPasswordBelongsToServer(t *testing.T) {
	var got []SyncWebDAVSubmission
	st := NewPanelState(nil, Actions{Sync: SyncSettingsActions{OnSubmitWebDAV: func(c SyncWebDAVSubmission) { got = append(got, c) }}})
	y := st.Sync
	y.SetCredentialsSaved(true, true)
	y.SetPasswordServer(WebDAVOrigin("https://dav.example.com/a"))
	for _, same := range []string{"https://dav.example.com/b", "https://DAV.example.com:443/a"} {
		y.URLDraft.Set(same)
		if !y.submitWebDAV(false) {
			t.Errorf("%s 属于同一台服务器，应允许沿用: %s", same, y.FormError.Peek())
		}
	}
	got = nil
	for _, other := range []string{"https://dav.example.com:8443/a", "https://evil.example.com/a"} {
		y.URLDraft.Set(other)
		if y.submitWebDAV(false) || len(got) != 0 || !strings.Contains(y.FormError.Peek(), "重新填写") {
			t.Errorf("%s 不是原来的服务器，应要求重新填写: %q", other, y.FormError.Peek())
		}
	}
	y.PasswordDraft.Set("new-password")
	if !y.submitWebDAV(false) {
		t.Errorf("填写新密码后应可以提交: %s", y.FormError.Peek())
	}
}

/**
 * TestRetainedLibraryActions 验证旧资料库列表：离线与独立使用过的不提供移除，移除需要二次确认且只触发一次。
 */
func TestRetainedLibraryActions(t *testing.T) {
	var removed []string
	reloads := 0
	st, tt := newBatch3Panel(t, Actions{StorageMigration: StorageMigrationActions{
		OnRemoveRetained: func(dir string) { removed = append(removed, dir) }, OnReloadRetained: func() { reloads++ },
	}})
	m := st.StorageMigration
	m.SetLocation("/Volumes/disk/lib", "/data/default")
	m.SetRetained([]RetainedLibrary{
		{Dir: "/data/default", MovedAt: batch4Now, SizeBytes: 3 << 30},
		{Dir: "/Volumes/usb/lib", Offline: true},
		{Dir: "/data/forked", Manual: true, Note: "移走之后又单独使用过"},
	})
	st.OpenSettings(SettingsTabCapture)
	tt.Advance(time.Second)
	if reloads == 0 {
		t.Error("打开分页时应请上层刷新列表")
	}
	for _, dir := range []string{"/Volumes/usb/lib", "/data/forked"} {
		if _, ok := tt.Find("移除旧资料库 " + dir); ok {
			t.Errorf("%s 不应提供移除", dir)
		}
	}
	at := mygoui.Point{X: 560, Y: 400}
	scrollUntilClickable(t, tt, at, "移除旧资料库 /data/default")
	if len(removed) != 0 || !st.ConfirmDialog.Open.Peek() {
		t.Fatal("移除需要二次确认")
	}
	mustClick(t, tt, "永久删除旧资料库")
	m.requestRemoveRetained(m.Retained.Peek()[0])
	if !slices.Equal(removed, []string{"/data/default"}) || !tt.HasText("正在移除") || st.ConfirmDialog.Open.Peek() {
		t.Fatalf("移除期间不应重复触发: %v", removed)
	}
	m.FinishRetainedRemoval(nil)
	tt.Frame()
	if tt.HasText("保留的旧资料库") {
		t.Error("没有旧资料库时不应保留区块")
	}
}

/**
 * TestBatch4FixContrast 验证新增提示与弹窗在四套主题下的对比度。
 */
func TestBatch4FixContrast(t *testing.T) {
	for _, th := range theme.AllThemes() {
		prefs := th.PanelGlass.Over(th.Background)
		dialog := th.PanelGlass.WithAlpha(0.95).Over(th.Background)
		card := th.CardDefault.Over(th.InsetBg.Over(dialog))
		for _, p := range []struct {
			name   string
			fg, bg theme.RGBA
		}{
			{"设置提示", th.AccentText, th.FocusedCardBg.Over(dialog)}, {"设置窗提示", th.AccentText, th.FocusedCardBg.Over(prefs)},
			{"设置失败提示", th.StatusDanger, th.DiffDelBg.Over(dialog)}, {"设置窗失败提示", th.StatusDanger, th.DiffDelBg.Over(prefs)},
			{"配对标题", th.TextPrimary, dialog}, {"配对码", th.AccentText, dialog}, {"配对说明", th.TextSecondary, dialog},
			{"配对确认按钮", th.AccentText, th.AccentSwatch.WithAlpha(0.16).Over(dialog)},
			{"配对取消按钮", th.TextPrimary, th.TextSecondary.WithAlpha(0.10).Over(dialog)},
			{"旧资料库路径", th.TextPrimary, card}, {"旧资料库说明", th.TextSecondary, card}, {"旧资料库移除", th.StatusDanger, card},
		} {
			if ratio := theme.ContrastRatio(p.fg, p.bg); ratio < theme.MinContrastAA {
				t.Errorf("主题 %s「%s」对比度 %.2f", th.ID, p.name, ratio)
			}
		}
	}
}
