package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/** fakeHotkeys 为全局热键后端替身，可按加速器直接触发，也可模拟系统占用。 */
type fakeHotkeys struct {
	fns   map[string]func()
	taken map[string]bool
}

func (b *fakeHotkeys) RegisterWith(acc string, _ mygo.GlobalShortcutOptions, fn func()) error {
	if b.taken[acc] {
		return errors.New("mygo: cannot register shortcut, it may be used by another application (-9878)")
	}
	b.fns[acc] = fn
	return nil
}
func (b *fakeHotkeys) Unregister(acc string)        { delete(b.fns, acc) }
func (b *fakeHotkeys) UnregisterAll()               { b.fns = map[string]func(){} }
func (b *fakeHotkeys) IsRegistered(acc string) bool { return b.fns[acc] != nil }

/** fixedScreens 提供单屏与固定光标位置。 */
type fixedScreens struct{}

func (fixedScreens) Screens() []window.ScreenInfo {
	return []window.ScreenInfo{{DisplayID: 1, IsPrimary: true,
		Bounds:        window.Rect{Width: 1440, Height: 900},
		VisibleBounds: window.Rect{Y: 25, Width: 1440, Height: 875},
	}}
}
func (fixedScreens) CursorPoint() window.Point             { return window.Point{X: 600, Y: 400} }
func (fixedScreens) OnDisplaysChanged(func()) (off func()) { return func() {} }

type manageApp struct {
	*amberApp
	bridge  *macbridge.FakeBridge
	keys    *fakeHotkeys
	overlay *fakeOverlayFactory
	now     time.Time
}

func newManageApp(t *testing.T) *manageApp {
	t.Helper()
	m := &manageApp{
		bridge:  macbridge.NewFakeBridge(),
		keys:    &fakeHotkeys{fns: map[string]func(){}, taken: map[string]bool{}},
		overlay: &fakeOverlayFactory{},
		now:     time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC),
	}
	m.bridge.SetAccessibility(true)
	app, err := newAmberApp(amberAppOptions{
		DataDir:              t.TempDir(),
		Bridge:               m.bridge,
		Capturer:             maccapture.NewFakeCapturer(),
		Recognizer:           macvision.NewFakeRecognizer(),
		DisablePasteDelay:    true,
		Clock:                func() time.Time { return m.now },
		UIDispatch:           func(fn func()) { fn() },
		OverlayWindowFactory: m.overlay.Factory(),
		ScreenProvider:       fixedScreens{},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.amberApp = app
	app.shortcutMgr = window.NewShortcutManager(m.keys)
	app.applyShortcuts()
	t.Cleanup(app.Close)
	return m
}

func (m *manageApp) addText(t *testing.T, text string) domain.ClipItem {
	t.Helper()
	m.now = m.now.Add(time.Second)
	m.amberApp.bridge.(*macbridge.FakeBridge).SimulateTextCopy(text, "", "com.apple.TextEdit", "文本编辑")
	ev, err := m.monitor.PollOnce(context.Background())
	if err != nil || ev == nil {
		t.Fatalf("采集失败: %v %v", ev, err)
	}
	return ev.Item
}

func (m *manageApp) lastWrite() string {
	out := ""
	for _, c := range m.bridge.Calls() {
		if c.Method == "WriteText" {
			out = c.Text
		}
	}
	return out
}

/**
 * TestManagePinboardsPersisted 验证分组增删改排与归类真实落库，删除两种选项结果不同。
 */
func TestManagePinboardsPersisted(t *testing.T) {
	m := newManageApp(t)
	a, b := m.addText(t, "第一条"), m.addText(t, "第二条")
	st := m.state
	create := func(name string) int64 {
		st.OpenPinboardManager(0)
		st.PinboardDraft.Set(name)
		st.SubmitNewPinboard()
		st.ClosePinboardManager()
		boards := st.Pinboards.Peek()
		if boards[len(boards)-1].Name != name {
			t.Fatalf("新建分组应排在末尾: %+v", boards)
		}
		return boards[len(boards)-1].ID
	}
	keep, drop := create("保留"), create("清掉")
	st.AssignItems([]int64{a.ID}, keep)
	st.AssignItems([]int64{b.ID}, drop)
	st.MovePinboard(drop, 0)
	st.SetPinboardColor(drop, "clay")
	boards, _ := m.store.Clips().ListPinboards(m.ctx)
	if boards[0].ID != drop || boards[0].ColorToken != "clay" {
		t.Fatalf("排序或颜色未落库: %+v", boards)
	}

	if err := st.Actions.OnDeletePinboard(domain.Pinboard{ID: keep}, false); err != nil {
		t.Fatal(err)
	}
	if err := st.Actions.OnDeletePinboard(domain.Pinboard{ID: drop}, true); err != nil {
		t.Fatal(err)
	}
	items := st.Items.Peek()
	if len(items) != 1 || items[0].ID != a.ID || items[0].PinboardID != nil {
		t.Fatalf("应仅保留第一条且已移出分组: %+v", items)
	}
	if got := st.Pinboards.Peek(); len(got) != 3 {
		t.Fatalf("应只剩预置分组: %+v", got)
	}
}

/**
 * TestManageBatchRenameAndClear 验证合并粘贴、批量删除、重命名、清空历史与回收站清理。
 */
func TestManageBatchRenameAndClear(t *testing.T) {
	m := newManageApp(t)
	a, b, c := m.addText(t, "甲"), m.addText(t, "乙"), m.addText(t, "丙")
	st := m.state

	st.MultiSelected.Set([]int64{a.ID, c.ID})
	st.PasteMerged()
	if got := m.lastWrite(); got != "甲\n丙" || m.bridge.SimulatePasteCount() != 1 {
		t.Fatalf("合并粘贴=%q 次数=%d", got, m.bridge.SimulatePasteCount())
	}
	if ev, err := m.monitor.PollOnce(context.Background()); err != nil || (ev != nil && ev.Item.ID != 0) {
		t.Fatalf("合并粘贴不应再次入库: %+v %v", ev, err)
	}

	st.BeginRename(b)
	st.RenameDraft.Set("新名字")
	st.CommitRename()
	if got, _ := m.store.Clips().GetByID(m.ctx, b.ID); got.Title != "新名字" {
		t.Fatalf("标题未落库: %q", got.Title)
	}
	st.Actions.OnTogglePin(b)
	st.Actions.OnDeleteMany([]domain.ClipItem{a})
	st.Actions.OnClearUnpinned()
	if items := st.Items.Peek(); len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("清空后应只剩置顶记录: %+v", items)
	}
	if got, err := m.store.Clips().GetByID(m.ctx, a.ID); err != nil || got.DeletedAt == nil {
		t.Fatalf("24 小时内应仍在回收站: %+v %v", got, err)
	}
	m.now = m.now.Add(25 * time.Hour)
	m.startTrashSweeper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := m.store.Clips().GetByID(m.ctx, a.ID); errors.Is(err, domain.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("超过 24 小时后应彻底清除")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

/**
 * TestRefreshKeepsLoadedPages 验证翻页后刷新不产生重复条目，定位历史后可继续向后追加。
 */
func TestRefreshKeepsLoadedPages(t *testing.T) {
	m := newManageApp(t)
	batch := make([]*domain.ClipItem, 300)
	for i := range batch {
		text := fmt.Sprintf("记录 %03d", i)
		at := m.now.Add(time.Duration(i) * time.Second)
		batch[i] = &domain.ClipItem{ContentType: domain.ContentTypeText, Title: text, ContentText: text,
			ContentHash: text, SourceType: domain.SourceTypeSystemCopy, CreatedAt: at, LastCopiedAt: at}
	}
	if err := m.store.Clips().CreateBatch(m.ctx, batch); err != nil {
		t.Fatal(err)
	}
	m.reloadAllData()
	m.state.PageOffset.Set(domain.DefaultSearchPageSize)
	m.reloadItems(m.state.CurrentSearchQuery())
	assertUnique := func(stage string, want int) {
		seen := map[int64]bool{}
		for _, it := range m.state.Items.Peek() {
			if seen[it.ID] {
				t.Fatalf("%s 出现重复记录 %d", stage, it.ID)
			}
			seen[it.ID] = true
		}
		if len(seen) != want {
			t.Fatalf("%s 条数=%d want=%d", stage, len(seen), want)
		}
	}
	assertUnique("第二页", 240)
	m.reloadAllData()
	assertUnique("刷新后", 240)

	target := *batch[10] // 最旧的第 11 条，位于第三页
	m.state.Actions.OnLocateInHistory(target)
	if got, _ := m.state.SelectedItem(); got.ID != target.ID {
		t.Fatalf("定位到 %d want=%d", got.ID, target.ID)
	}
	assertUnique("定位后", 60)
	m.state.SelectPinboard(0)
	assertUnique("回到首页", 120)
}

/**
 * TestCursorListHotkeyFlow 验证 ⌥V 在光标旁呼出独立窗口、数字选贴后收起，且主面板停靠状态不变。
 */
func TestCursorListHotkeyFlow(t *testing.T) {
	m := newManageApp(t)
	first, second := m.addText(t, "较早"), m.addText(t, "较新")
	_ = second

	panelWins := &fakeOverlayFactory{}
	panel := window.NewPanelController(window.PanelOptions{WindowFactory: panelWins.Factory(), ScreenProvider: fixedScreens{}})
	defer panel.Destroy()
	panel.SnapToEdge(window.DockRight)
	panel.Hide()
	m.panelCtrl = panel
	defer func() { m.panelCtrl = nil }()
	dock, geometry := panel.State(), m.settingsSvc.Current().WindowGeometry

	m.keys.fns["Alt+V"]()
	if !m.cursorList.IsVisible() || panel.IsVisible() || m.overlay.Count() != 1 {
		t.Fatal("⌥V 应只呼出极速列表")
	}
	win := m.overlay.created[0]
	if b := win.Bounds(); b.X != 610 || b.Y != 410 || b.Height != amberui.CursorListHeight(2) {
		t.Fatalf("窗口位置不符: %+v", b)
	}
	tt := mygoui.NewTester(amberui.CursorListView(m.cursorListState), 320, 200)
	defer tt.Close()
	tt.Key(0, mygoui.Key2)
	if m.lastWrite() != first.ContentText || m.bridge.SimulatePasteCount() != 1 || m.cursorList.IsVisible() {
		t.Fatalf("数字选贴不符: %q 次数=%d", m.lastWrite(), m.bridge.SimulatePasteCount())
	}
	m.keys.fns["Alt+V"]()
	tt.Key(0, mygoui.KeyEscape)
	if m.cursorList.IsVisible() {
		t.Fatal("Esc 应收起列表")
	}
	m.keys.fns["Alt+V"]()
	m.keys.fns["Alt+V"]()
	if m.cursorList.IsVisible() {
		t.Fatal("再次按下热键应收起列表")
	}
	if panel.State() != dock || m.settingsSvc.Current().WindowGeometry != geometry {
		t.Fatalf("主面板停靠状态被改动: %+v -> %+v", dock, panel.State())
	}
	assertNoUIReactiveLeaks(t, tt)
}

/**
 * TestItemShortcutEndToEnd 验证单条绑定注册、触发、改绑、录制暂停、系统占用提示与失效清理。
 */
func TestItemShortcutEndToEnd(t *testing.T) {
	m := newManageApp(t)
	item := m.addText(t, "固定签名")
	m.addText(t, "干扰项")
	if err := m.state.AssignItemShortcut(item, "⌘⇧1"); err != nil {
		t.Fatal(err)
	}
	find := func() func() {
		for acc, fn := range m.keys.fns {
			if strings.HasSuffix(acc, "+1") {
				return fn
			}
		}
		return nil
	}
	if find() == nil || len(m.state.BoundItems.Peek()) != 1 {
		t.Fatalf("绑定未注册或未展示: %v", m.keys.fns)
	}
	find()()
	if m.lastWrite() != "固定签名" || m.bridge.SimulatePasteCount() != 1 {
		t.Fatalf("专属热键粘贴=%q", m.lastWrite())
	}

	m.state.Actions.OnShortcutRecording(true)
	if len(m.keys.fns) != 0 {
		t.Fatal("录制期间应暂停全部热键")
	}
	m.keys.taken["Alt+Q"] = true
	if err := m.state.TryUpdateSettings(func(c *domain.AppSettings) {
		c.GlobalShortcuts[domain.ShortcutQuickList] = "⌥Q"
	}); err != nil {
		t.Fatal(err)
	}
	if len(m.keys.fns) != 0 {
		t.Fatal("录制期间保存不应提前恢复热键")
	}
	m.state.Actions.OnShortcutRecording(false)
	if len(m.keys.fns) != len(domain.AllShortcutActions()) {
		t.Fatalf("恢复后热键数=%d", len(m.keys.fns))
	}
	if msg := m.state.ShortcutIssues.Peek()["action:"+string(domain.ShortcutQuickList)]; !strings.Contains(msg, "占用") {
		t.Fatalf("应提示系统占用: %v", m.state.ShortcutIssues.Peek())
	}

	m.state.Actions.OnDelete(item)
	if len(m.settingsSvc.Current().ItemShortcuts) != 0 || find() != nil || len(m.state.BoundItems.Peek()) != 0 {
		t.Fatal("记录删除后应清理绑定与热键")
	}
	if m.state.Settings.Peek().ItemShortcutFor(item.ID) != "" {
		t.Fatal("界面设置快照未同步清理")
	}
}

/**
 * TestCanvasKeysReachOverlay 验证自定义画布单键注入到实际截图遮罩。
 */
func TestCanvasKeysReachOverlay(t *testing.T) {
	m := newManageApp(t)
	if err := m.state.TryUpdateSettings(func(c *domain.AppSettings) { c.CanvasShortcuts[domain.CanvasActionRect] = "Z" }); err != nil {
		t.Fatal(err)
	}
	capturer := m.capturer.(*maccapture.FakeCapturer)
	capturer.SetScreenRecordingPermission(true)
	capturer.SetAllowNilWindow(true)
	m.startRegionCapture(domain.CaptureRequest{Mode: domain.CaptureModeRegion})
	if m.activeOverlayState == nil || m.activeOverlayState.CanvasKeys[domain.CanvasActionRect] != "Z" {
		t.Fatal("截图遮罩未使用自定义单键")
	}
	m.closeCaptureOverlay()
}

/** countingUpdater 记录后端调用，验证检查更新入口与偏好联动。 */
type countingUpdater struct {
	enabled, auto, silent bool
	checks                int
}

func (u *countingUpdater) Enabled() bool                 { return u.enabled }
func (u *countingUpdater) Check()                        { u.checks++ }
func (u *countingUpdater) SetAutomaticChecks(on bool)    { u.auto = on }
func (u *countingUpdater) AutomaticDownloads() bool      { return u.silent }
func (u *countingUpdater) SetAutomaticDownloads(on bool) { u.silent = on }
func (u *countingUpdater) LastCheck() time.Time          { return time.Time{} }
func (u *countingUpdater) AvailableVersion() string      { return "" }
func (u *countingUpdater) OnChange(func()) (off func())  { return func() {} }

/**
 * TestUpdateEntrypoints 验证设置页与托盘入口、离线说明与自动检查开关。
 */
func TestUpdateEntrypoints(t *testing.T) {
	offline := newManageApp(t)
	offline.state.Actions.OnCheckUpdates()
	if !strings.Contains(offline.state.ToastMessage.Peek(), "未配置更新源") ||
		!strings.Contains(offline.state.UpdateStatus.Peek(), "未发起网络请求") {
		t.Fatalf("离线说明不符: %q / %q", offline.state.ToastMessage.Peek(), offline.state.UpdateStatus.Peek())
	}

	up := &countingUpdater{enabled: true, silent: true}
	app, err := newAmberApp(amberAppOptions{
		DataDir: t.TempDir(), Bridge: macbridge.NewFakeBridge(), Capturer: maccapture.NewFakeCapturer(),
		Recognizer: macvision.NewFakeRecognizer(), UIDispatch: func(fn func()) { fn() }, UpdateBackend: up,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.checkUpdatesFromTray()
	app.state.Actions.OnCheckUpdates()
	app.state.UpdateSettings(func(c *domain.AppSettings) { c.AutoCheckUpdates = true })
	if up.checks != 2 || !up.auto || up.silent {
		t.Fatalf("更新联动不符: %+v", up)
	}
}

/** slowCapturer 让抓帧停在途中，用来复现系统截屏服务冷启动。 */
type slowCapturer struct {
	*maccapture.FakeCapturer
	release chan error
}

func (c *slowCapturer) CaptureDisplayFrame(ctx context.Context, id string) (maccapture.CapturedDisplay, error) {
	if err := <-c.release; err != nil {
		return maccapture.CapturedDisplay{}, err
	}
	return c.FakeCapturer.CaptureDisplayFrame(ctx, id)
}

/**
 * TestOverlayOpensBeforeFrameArrives 验证遮罩不等待抓帧：先以非激活方式弹出，
 * 等待期间的复制在画面定格后自动执行，抓帧失败或用户提前取消时正确收尾。
 */
func TestOverlayOpensBeforeFrameArrives(t *testing.T) {
	setup := func(t *testing.T) (*amberApp, *testUIQueue, *slowCapturer) {
		fake := maccapture.NewFakeCapturer()
		fake.SetScreenRecordingPermission(true)
		fake.SetAllowNilWindow(true)
		capturer := &slowCapturer{FakeCapturer: fake, release: make(chan error, 1)}
		uiq := newTestUIQueue()
		overlays := &fakeOverlayFactory{dispatch: uiq.Dispatch}
		app, err := newAmberApp(amberAppOptions{
			DataDir: t.TempDir(), Bridge: macbridge.NewFakeBridge(), Capturer: capturer,
			Recognizer: macvision.NewFakeRecognizer(), OverlayWindowFactory: overlays.Factory(), UIDispatch: uiq.Dispatch,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { app.Close() })
		app.startRegionCapture(domain.CaptureRequest{Mode: domain.CaptureModeRegion})
		if !app.captureOverlayCtrl.IsOpen() || !app.activeOverlayState.Session.AwaitingFrame() {
			t.Fatal("抓帧未完成时遮罩就应弹出")
		}
		return app, uiq, capturer
	}

	t.Run("等待期间的复制在定格后执行", func(t *testing.T) {
		app, uiq, capturer := setup(t)
		st := app.activeOverlayState
		st.Session.SetSelection(domain.Rect{X: 10, Y: 10, Width: 80, Height: 60})
		st.TriggerCopy()
		if !app.captureOverlayCtrl.IsOpen() {
			t.Fatal("画面未定格前不应提交空白截图")
		}
		capturer.release <- nil
		uiq.WaitUntil(t, 3*time.Second, "定格后自动复制", func() bool { return !app.captureOverlayCtrl.IsOpen() })
		uiq.Drain()
		if items := app.state.Items.Peek(); len(items) != 1 || items[0].ContentType != domain.ContentTypeImage {
			t.Fatalf("复制结果未入库: %d 条", len(items))
		}
	})

	t.Run("抓帧失败时收起遮罩并提示", func(t *testing.T) {
		app, uiq, capturer := setup(t)
		capturer.release <- maccapture.ErrCaptureFailed
		uiq.WaitUntil(t, 3*time.Second, "遮罩收起", func() bool { return !app.captureOverlayCtrl.IsOpen() })
		if !strings.Contains(app.state.ToastMessage.Peek(), "启动区域截图失败") {
			t.Fatalf("缺少失败说明: %q", app.state.ToastMessage.Peek())
		}
	})

	t.Run("提前取消后忽略迟到画面", func(t *testing.T) {
		app, uiq, capturer := setup(t)
		sess := app.activeOverlayState.Session
		app.activeOverlayState.TriggerCancel()
		capturer.release <- nil
		time.Sleep(50 * time.Millisecond)
		uiq.Drain()
		if app.captureOverlayCtrl.IsOpen() || sess.Frame() != nil || app.state.ToastMessage.Peek() != "" {
			t.Fatal("取消后不应保留画面、重开遮罩或弹出提示")
		}
	})
}
