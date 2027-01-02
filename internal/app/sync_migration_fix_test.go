/**
 * @file internal/app/sync_migration_fix_test.go
 * @description 批次 4 独立审查所发现缺陷的回归测试：陈旧副本覆盖新版本、密码归属、临时资料库停用同步、
 * 系统面板与迁移结果的可见性、设置内反馈、口令草稿清理，以及迁移开始前已入队的回调。
 */
package app

import (
	"context"
	"errors"
	"image/color"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

// ---------- 1. 先读后写不覆盖新版本 ----------

/** remoteEdit 直接改写库里的条目，等同于同步在后台落库了一份新版本。 */
func (e *batch3Env) remoteEdit(id int64, change func(*domain.ClipItem)) domain.ClipItem {
	e.t.Helper()
	row := e.row(id)
	change(&row)
	if err := e.app.store.Clips().Update(context.Background(), &row); err != nil {
		e.t.Fatal(err)
	}
	return row
}

func setText(text string) func(*domain.ClipItem) {
	return func(it *domain.ClipItem) {
		it.ContentText = text
		it.ContentHash = domain.ComputeContentHash(it.ContentType, text, it.RichHTML, nil, nil)
	}
}

/** mustHave 断言库里存在指定标题与正文的条目。 */
func (e *batch3Env) mustHave(title, text string) domain.ClipItem {
	e.t.Helper()
	for _, r := range e.rows() {
		if r.Title == title && r.ContentText == text {
			return r
		}
	}
	e.t.Fatalf("库里没有 title=%q text=%q: %+v", title, text, e.rows())
	return domain.ClipItem{}
}

/**
 * TestBatch4QuickLookFollowsSync 验证两台设备同步时速览不再持有旧副本：浏览中自动换成新版本；
 * 编辑中给出提示，保存后两台设备都同时保留对方的修改与自己的修改。
 */
func TestBatch4QuickLookFollowsSync(t *testing.T) {
	server := newDAVServer(t)
	a, b := newBatch4Env(t, nil), newBatch4Env(t, nil)
	a.startWindows()
	b.startWindows()
	a.copyText("line one", "com.apple.Notes", "Notes")
	if !a.connect(server, syncTestPassphrase, davTestPassword) || !b.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	syncRound(t, a, b)
	edit := func(e *batch4Env, from, title, text string) {
		t.Helper()
		time.Sleep(5 * time.Millisecond)
		e.app.state.OpenQuickLook(e.rowByText(from))
		e.app.state.EnterQuickLookEdit()
		e.app.state.QuickLookDraftTitle.Set(title)
		e.app.state.QuickLookDraftContent.Set(text)
		e.app.state.SaveQuickLookEdit()
	}
	st := b.app.state
	st.OpenQuickLook(b.rowByText("line one"))

	// 浏览中：自动展示新版本，随后只改标题也不会写回旧正文。
	edit(a, "line one", "A 的标题", "line one + A")
	syncRound(t, a, b)
	if got := st.QuickLookItem.Peek(); got == nil || got.ContentText != "line one + A" {
		t.Fatalf("浏览中的速览应换成新版本: %+v", got)
	}
	st.EnterQuickLookEdit()
	st.QuickLookDraftTitle.Set("B 的标题")
	time.Sleep(5 * time.Millisecond)
	st.SaveQuickLookEdit()
	syncRound(t, b, a, b)
	a.mustHave("B 的标题", "line one + A")

	// 编辑中：草稿与基线都不受影响，界面说明已有新版本。
	st.EnterQuickLookEdit()
	st.QuickLookDraftContent.Set("B 正在写的内容")
	edit(a, "line one + A", "B 的标题", "line one + A + more")
	syncRound(t, a, b)
	if st.QuickLookDraftContent.Peek() != "B 正在写的内容" || st.QuickLookItem.Peek().ContentText != "line one + A" {
		t.Fatal("编辑期间不应替换草稿与基线")
	}
	tt := mygoui.NewTester(amberui.PanelView(st), 944, 656)
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("有了新版本") {
		t.Fatalf("编辑期间应提示有新版本: %v", tt.Texts())
	}
	time.Sleep(5 * time.Millisecond)
	st.SaveQuickLookEdit()
	if msg := st.ToastMessage.Peek(); !strings.Contains(msg, "另存为新记录") {
		t.Fatalf("应说明修改去了哪里: %q", msg)
	}
	syncRound(t, b, a, b)
	for name, e := range map[string]*batch4Env{"A": a, "B": b} {
		if !e.listed("line one + A + more") || !e.listed("B 正在写的内容") {
			t.Errorf("%s 应同时保留两份内容: %+v", name, e.rows())
		}
	}
}

/**
 * TestBatch4StaleQuickLookSaveKeepsBoth 逐一验证速览保存时基线已变的各种情形，不依赖同步通知是否及时到达。
 */
func TestBatch4StaleQuickLookSaveKeepsBoth(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	st := env.app.state
	begin := func(text string) domain.ClipItem {
		t.Helper()
		env.copyText(text, "com.apple.Notes", "Notes")
		row := env.rowByText(text)
		st.OpenQuickLook(row)
		st.EnterQuickLookEdit()
		st.QuickLookDraftTitle.Set("我的标题")
		return row
	}

	// 正文被其他设备修改。
	row := begin("alpha-1")
	env.remoteEdit(row.ID, setText("alpha-remote"))
	st.SaveQuickLookEdit()
	env.mustHave(row.Title, "alpha-remote")
	mine := env.mustHave("我的标题", "alpha-1")
	if mine.ID == row.ID || st.QuickLookItem.Peek().ID != mine.ID || !env.listed("alpha-remote") {
		t.Fatalf("应另存为新记录并展示它: %+v", st.QuickLookItem.Peek())
	}

	// 原记录已被其他设备删除。
	row = begin("beta-1")
	if err := env.app.store.Clips().SoftDelete(context.Background(), []int64{row.ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	st.SaveQuickLookEdit()
	env.mustHave("我的标题", "beta-1")
	if env.row(row.ID).DeletedAt == nil {
		t.Error("保存不应让已删除的原记录重新出现")
	}

	// 只有置顶等元数据变化时正常保存，并保留这些变化。
	row = begin("gamma-1")
	env.remoteEdit(row.ID, func(it *domain.ClipItem) { it.IsPinned = true })
	st.QuickLookDraftContent.Set("gamma-2")
	st.SaveQuickLookEdit()
	if got := env.row(row.ID); got.Title != "我的标题" || got.ContentText != "gamma-2" || !got.IsPinned {
		t.Errorf("元数据变化不应被旧副本冲掉: %+v", got)
	}
	// 正文改变后哈希随之更新，再次复制旧内容是一条新记录。
	env.copyText("gamma-1", "com.apple.Notes", "Notes")
	env.rowByText("gamma-1")
	env.rowByText("gamma-2")

	// 条目在编辑期间移入私密分组：明文不得以任何形式另存。
	row = begin("delta-secret-plan")
	board, _ := env.createPrivate("保险箱", "vault-passphrase")
	env.app.handleAssignPinboard([]domain.ClipItem{row}, board.ID)
	env.waitToast("归入「保险箱」")
	env.app.saveQuickLookEdit(row, "我的标题", "delta-secret-plan-edited")
	if got := env.filesContaining([]byte("delta-secret-plan-edited")); len(got) != 0 {
		t.Errorf("移入私密分组之后不应另存明文: %v", got)
	}
}

/**
 * TestBatch4FailedEditKeepsInput 验证写库失败时如实提示，并把用户的输入留在编辑框里。
 */
func TestBatch4FailedEditKeepsInput(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	st := env.app.state
	env.copyText("epsilon", "com.apple.Notes", "Notes")
	st.OpenQuickLook(env.rowByText("epsilon"))
	st.EnterQuickLookEdit()
	st.QuickLookDraftContent.Set("epsilon-edited")
	if _, err := env.app.store.DB().Exec(`CREATE TEMP TRIGGER reject BEFORE UPDATE ON clip_items BEGIN SELECT RAISE(ABORT, 'disk'); END`); err != nil {
		t.Fatal(err)
	}
	st.SaveQuickLookEdit()
	if msg := st.ToastMessage.Peek(); !strings.Contains(msg, "保存没有成功") {
		t.Errorf("失败时不应显示已保存: %q", msg)
	}
	if !st.QuickLookEditMode.Peek() || st.QuickLookDraftContent.Peek() != "epsilon-edited" || st.QuickLookItem.Peek().ContentText != "epsilon" {
		t.Error("失败后应保留用户输入")
	}
	if env.listed("epsilon-edited") {
		t.Error("列表不应展示没有落库的内容")
	}
}

/**
 * TestBatch4WorkshopWriteBackKeepsBoth 验证文本工坊写回时原卡片已变则另存，后续写回针对新记录；图片的去重哈希不受文字影响。
 */
func TestBatch4WorkshopWriteBackKeepsBoth(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	app := env.app
	env.copyText("workshop-1", "com.apple.Notes", "Notes")
	row := env.rowByText("workshop-1")
	app.openTextWorkshopWindow(row)
	env.remoteEdit(row.ID, setText("workshop-remote"))
	write := func(text string) {
		app.workshopState.CurrentText.Set(text)
		app.workshopState.WriteBack()
		env.uiq.Drain()
	}
	write("workshop-mine")
	env.rowByText("workshop-remote")
	mine := env.rowByText("workshop-mine")
	if mine.ID == row.ID || app.workshopState.SourceItemID.Peek() != mine.ID || !strings.Contains(app.workshopState.ToastMessage.Peek(), "另存为新记录") {
		t.Fatalf("应另存并在工坊内说明: id=%d toast=%q", app.workshopState.SourceItemID.Peek(), app.workshopState.ToastMessage.Peek())
	}
	write("workshop-mine-2")
	if got := env.row(mine.ID); got.ContentText != "workshop-mine-2" {
		t.Errorf("再次写回应更新新记录: %+v", got)
	}

	image := env.copyImage(color.NRGBA{R: 200, A: 255}, 40)
	image = env.remoteEdit(image.ID, func(it *domain.ClipItem) { it.OCRText = "图片里的字" })
	app.openTextWorkshopWindow(image)
	write("校对后的字")
	if got := env.row(image.ID); got.ContentHash != image.ContentHash || got.ContentText != "校对后的字" {
		t.Errorf("图片的哈希由图像字节决定: %s -> %s", image.ContentHash, got.ContentHash)
	}
}

/**
 * TestBatch4ImageOverwriteKeepsBoth 验证图片标注、看图窗变换与贴图编辑选择覆盖时，原图已有新版本则改为另存。
 */
func TestBatch4ImageOverwriteKeepsBoth(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	app := env.app
	side := 30
	// 每个场景使用一张新图，remote 模拟另一台设备换掉了它的图像。
	setup := func() (base domain.ClipItem, remote func() string) {
		side += 2
		base = env.copyImage(color.NRGBA{R: 200, A: 255}, side)
		return base, func() string {
			saved, err := app.store.Media().SaveImage(markedPNG(t, color.NRGBA{B: 200, A: 255}, side))
			if err != nil {
				t.Fatal(err)
			}
			return env.remoteEdit(base.ID, func(it *domain.ClipItem) {
				it.ContentHash = strings.Repeat("ab", 32)[:60] + "00" + string(rune('a'+side%26)) + "0"
				it.MediaOriginalPath, it.MediaThumbPath = saved.OriginalPath, saved.ThumbPath
			}).ContentHash
		}
	}
	check := func(name string, base domain.ClipItem, remoteHash string, count int) {
		t.Helper()
		if got := env.row(base.ID); got.ContentHash != remoteHash {
			t.Errorf("%s：另一台设备的图片被覆盖", name)
		}
		if got := len(env.rows()); got != count+1 {
			t.Errorf("%s：本机的结果应另存为新记录: %d -> %d", name, count, got)
		}
		if msg := app.state.ToastMessage.Peek(); !strings.Contains(msg, "另存为新的图片记录") {
			t.Errorf("%s：应说明结果去向: %q", name, msg)
		}
		app.state.ClearToast()
	}
	overwrite := func() {
		t.Helper()
		app.editorState.Actions.OnOverwriteOriginal(app.editorState.Session)
		env.uiq.Drain()
	}

	base, remote := setup()
	app.triggerAnnotateClipItem(base)
	hash, count := remote(), len(env.rows())
	overwrite()
	check("二次标注", base, hash, count)

	base, remote = setup()
	app.openImageViewer([]domain.ClipItem{base}, 0)
	count = len(env.rows())
	// 旧图文件随覆盖一起删除，看图窗只有在内容仍可读取时才能另存。
	hash = env.remoteEdit(base.ID, func(it *domain.ClipItem) { it.ContentHash = strings.Repeat("cd", 32) }).ContentHash
	app.saveImageViewerTransform(base, amberui.ImageTransformState{FlipH: true}, true)
	env.wait("看图窗保存", func() bool {
		return strings.Contains(app.state.ToastMessage.Peek(), "另存") || env.row(base.ID).ContentHash != hash
	})
	check("看图窗变换", base, hash, count)

	// 贴图持有创建时的图像，原条目此后换了图片。
	base, remote = setup()
	app.triggerPinClipItem(base)
	pin := app.pinMgr.ListPins()[0]
	hash, count = remote(), len(env.rows())
	app.openPinSecondaryEditor(pin, markedPNG(t, color.NRGBA{R: 200, A: 255}, side))
	overwrite()
	check("贴图编辑", base, hash, count)

	// 没有变化时照常覆盖，并保留同期修改的标题。
	base, _ = setup()
	app.triggerAnnotateClipItem(base)
	env.remoteEdit(base.ID, func(it *domain.ClipItem) { it.Title, it.IsPinned = "同步来的标题", true })
	count = len(env.rows())
	overwrite()
	if got := env.row(base.ID); len(env.rows()) != count || got.MediaOriginalPath == "" || got.Title != "同步来的标题" || !got.IsPinned {
		t.Errorf("应覆盖原图并保留其他字段: %+v", got)
	}
}

/**
 * TestBatch4PinboardEditDetectsRemoteChange 验证分组在编辑期间被其他设备修改时先提示，再次保存才覆盖。
 */
func TestBatch4PinboardEditDetectsRemoteChange(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	app := env.app
	app.handlePinboardSave(amberui.PinboardEditorDraft{Name: "项目", Mode: amberui.PinboardModeManual, AccentKey: "amber"})
	board := env.board("项目")
	app.editPinboard(board)
	board.Name = "另一台设备改的名字"
	if err := app.store.Clips().UpdatePinboard(context.Background(), &board); err != nil {
		t.Fatal(err)
	}
	draft := amberui.PinboardEditorDraft{PinboardID: board.ID, Name: "本机改的名字", Mode: amberui.PinboardModeManual, AccentKey: "amber"}
	app.handlePinboardSave(draft)
	editor := app.state.PinboardEditor
	env.board("另一台设备改的名字")
	if !editor.Open.Peek() || !strings.Contains(editor.ValidationError.Peek(), "其他设备") {
		t.Fatalf("应保留编辑器并说明原因: %q", editor.ValidationError.Peek())
	}
	app.handlePinboardSave(draft)
	env.board("本机改的名字")
}

// ---------- 2. 密码归属与临时资料库 ----------

/** failAfterKey 让服务器在密钥文件写入并读回之后拒绝其余请求，模拟登录成功但上传中断。 */
type failAfterKey struct {
	http.RoundTripper
	host               string
	armed, wrote, trip atomic.Bool
}

func (f *failAfterKey) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == f.host && f.trip.Load() {
		if req.Body != nil {
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody, Header: http.Header{}, Request: req}, nil
	}
	resp, err := f.RoundTripper.RoundTrip(req)
	if err == nil && f.armed.Load() && req.URL.Host == f.host {
		switch {
		case req.Method == http.MethodPut:
			f.wrote.Store(true)
		case req.Method == http.MethodGet && f.wrote.Load() && resp.StatusCode == http.StatusOK:
			f.trip.Store(true)
		}
	}
	return resp, err
}

func (m *memorySecrets) value(key string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return string(m.items[key])
}

/**
 * TestBatch4PasswordStaysWithItsServer 验证首次同步中途失败时密码已经登记归属：换到新服务器后不会自动发出旧密码，
 * 归属不明的密码同样不使用，回到原服务器则可以继续沿用。
 */
func TestBatch4PasswordStaysWithItsServer(t *testing.T) {
	first, second := newDAVServer(t), newDAVServer(t)
	transport := &failAfterKey{RoundTripper: http.DefaultTransport, host: strings.TrimPrefix(first.URL, "http://")}
	transport.armed.Store(true)
	env := newBatch4Env(t, func(o *amberAppOptions) { o.SyncHTTPTransport = transport })
	env.startWindows()
	env.copyText("amber-first-sync", "com.apple.Notes", "Notes")
	if env.connect(first, syncTestPassphrase, davTestPassword) {
		t.Fatal("前提：上传阶段应失败")
	}
	env.wait("密码已写入钥匙串", func() bool { return env.secrets.value("sync-webdav-password") == davTestPassword })

	assertNotLeaked := func(stage string) {
		t.Helper()
		time.Sleep(syncRestartDelay + 100*time.Millisecond)
		env.uiq.Drain()
		second.set(func() {
			if second.passwords[davTestPassword] {
				t.Fatalf("%s：第一台服务器的密码发给了第二台", stage)
			}
		})
	}
	y := env.app.state.Sync
	if env.connect(second, syncTestPassphrase, "") || !strings.Contains(y.TestMessage.Peek(), "重新填写 WebDAV 密码") {
		t.Errorf("换服务器后应要求重新填写: %q", y.TestMessage.Peek())
	}
	assertNotLeaked("密码留空")
	env.power.lock()
	env.power.unlock()
	assertNotLeaked("解锁后自动恢复")

	// 表单在提交之前就要求重新填写。
	env.app.state.OpenSettings(amberui.SettingsTabSync)
	tt := mygoui.NewTester(amberui.PanelView(env.app.state), 944, 656)
	defer tt.Close()
	tt.Frame()
	env.wait("界面得知归属", func() bool { return y.PasswordSaved.Peek() && y.PasswordServer.Peek() != "" })
	for range 60 {
		if tt.Click("保存配置") == nil {
			break
		}
		tt.Scroll(mygoui.Point{X: 560, Y: 420}, 0, 40)
		tt.Advance(50 * time.Millisecond)
	}
	if !strings.Contains(y.FormError.Peek(), "服务器地址已更换") {
		t.Errorf("表单应就地提示: %q", y.FormError.Peek())
	}

	// 回到原服务器，沿用已保存的密码。
	transport.armed.Store(false)
	transport.trip.Store(false)
	if !env.connect(first, "", "") {
		t.Fatalf("回到原服务器应能沿用密码: %s", y.TestMessage.Peek())
	}

	// 没有归属记录的密码来源不明，不能使用。
	if err := env.app.store.Sync().DeleteState(context.Background(), syncOriginKey); err != nil {
		t.Fatal(err)
	}
	if env.connect(first, "", "") {
		t.Error("归属不明的密码不应使用")
	}
}

/**
 * TestBatch4TemporaryLibraryDoesNotSync 验证临时使用默认位置的旧库时完全不同步，并在分页中说明原因。
 */
func TestBatch4TemporaryLibraryDoesNotSync(t *testing.T) {
	server := newDAVServer(t)
	env := newBatch4Env(t, nil)
	env.startWindows()
	env.copyText("amber-forked", "com.apple.Notes", "Notes")
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	env.wait("凭证落盘", func() bool { return env.app.state.Sync.PasswordSaved.Peek() })
	env.app.Close()
	boot := env.dataDir
	disk := filepath.Join(t.TempDir(), "disk")
	library, err := storage.Open(filepath.Join(disk, "AmberClipper"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(library.Close(), storage.WriteBootstrap(boot, filepath.Join(disk, "AmberClipper")), os.Rename(disk, disk+"-unplugged")); err != nil {
		t.Fatal(err)
	}
	before := server.count()

	tmp := newBatch4Env(t, func(o *amberAppOptions) {
		o.DataDir, o.BootstrapDir, o.UseDefaultLibrary = "", boot, true
		o.SyncSecrets = env.secrets
	})
	tmp.startWindows()
	st := tmp.app.state
	if !tmp.app.settingsSvc.Current().SyncActive() {
		t.Fatal("前提：旧库里的同步设置是开启的")
	}
	tmp.power.lock()
	tmp.power.unlock()
	tmp.power.resume()
	st.Sync.Actions.OnSyncNow()
	st.Sync.Actions.OnSubmitWebDAV(amberui.SyncWebDAVSubmission{URL: server.URL + "/dav", Username: "user", Password: davTestPassword, Passphrase: syncTestPassphrase, Test: true})
	tmp.wait("拒绝启动", func() bool { return st.Sync.TestPhase.Peek() == amberui.SyncTestFailed })
	time.Sleep(syncRestartDelay + 100*time.Millisecond)
	tmp.uiq.Drain()
	if got := server.count(); got != before || tmp.app.sync.engine.Status().State != syncengine.StateStopped {
		t.Fatalf("临时资料库不应同步: 新增 %d 个请求，状态 %s", got-before, tmp.app.sync.engine.Status().State)
	}
	st.OpenSettings(amberui.SettingsTabSync)
	tt := mygoui.NewTester(amberui.PanelView(st), 944, 656)
	defer tt.Close()
	tt.Frame()
	if _, ok := tt.Find("立即同步"); ok || !tt.HasText("本次运行不会同步") || !tt.HasText("互相覆盖") {
		t.Errorf("分页应说明不同步的原因: %v", tt.Texts())
	}
}

// ---------- 3. 系统面板、结果页与设置内反馈 ----------

/** blurWindow 允许用例触发主面板的失焦事件。 */
type blurWindow struct {
	*fakeOverlayWindow
	blur func()
}

func (w *blurWindow) OnBlur(fn func()) func() { w.blur = fn; return func() {} }

func newBlurEnv(t *testing.T, mutate func(*amberAppOptions, func())) *batch4Env {
	t.Helper()
	var main *blurWindow
	blur := func() { main.blur() }
	env := newBatch4Env(t, func(o *amberAppOptions) {
		inner := o.WindowFactory
		o.WindowFactory = func(wo mygo.WindowOptions) window.NativeWindow {
			main = &blurWindow{fakeOverlayWindow: inner(wo).(*fakeOverlayWindow)}
			return main
		}
		mutate(o, blur)
	})
	env.startWindows()
	return env
}

/**
 * TestBatch4PanelStaysForSystemDialogs 验证系统面板夺走焦点时主面板不隐藏，关闭后恢复失焦隐藏；迁移结束时结果页主动出现。
 */
func TestBatch4PanelStaysForSystemDialogs(t *testing.T) {
	target := filepath.Join(t.TempDir(), "新位置")
	var blurPanel func()
	visible := map[string]bool{}
	var env *batch4Env
	env = newBlurEnv(t, func(o *amberAppOptions, blur func()) {
		blurPanel = blur
		pick := func(name, dir string) func() (string, error) {
			return func() (string, error) {
				blur()
				visible[name] = env.app.panelCtrl.IsVisible()
				return dir, nil
			}
		}
		o.OpenMigrationDirDialog = pick("资料库位置", target)
		o.OpenDirDialog = pick("截图目录", "")
		o.SaveDialog = func(context.Context, string, string, domain.ImageFormat) (string, error) {
			return pick("保存截图", "")()
		}
	})
	app, m := env.app, env.app.state.StorageMigration
	app.state.OpenSettings(amberui.SettingsTabCapture)
	app.chooseScreenshotSaveDir()
	m.Actions.OnChooseDir()
	env.wait("打开确认页", m.Open.Peek)
	for _, name := range []string{"资料库位置", "截图目录"} {
		if !visible[name] {
			t.Errorf("%s：系统面板打开期间主面板不应隐藏", name)
		}
	}
	if !app.panelCtrl.IsVisible() {
		t.Fatal("确认页打开在已经隐藏的面板里")
	}

	tt := mygoui.NewTester(func() { amberui.StorageMigrationOverlay(m) }, 944, 656)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("开始移动"); err != nil {
		t.Fatal(err)
	}
	// 迁移途中切到其他应用，主面板照常隐藏。
	blurPanel()
	if app.panelCtrl.IsVisible() {
		t.Fatal("系统面板关闭后应恢复失焦隐藏")
	}
	if phase := env.migrationResult(); phase != amberui.StorageMigrationDone || !app.panelCtrl.IsVisible() {
		t.Fatalf("结果页应出现在用户面前: phase=%s visible=%v", phase, app.panelCtrl.IsVisible())
	}
}

/**
 * TestBatch4SettingsFeedbackIsInPlace 验证设置界面内的失败原因在独立设置窗与内置设置页都看得到，不被浮层盖住。
 */
func TestBatch4SettingsFeedbackIsInPlace(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.app.opts.OpenMigrationDirDialog = func() (string, error) { return filepath.Join(env.dataDir, "media"), nil }
	env.startWindows()
	app, st := env.app, env.app.state
	at := map[string]struct {
		view func()
		w, h float32
	}{
		"独立设置窗": {amberui.PreferencesView(st), 780, 540},
		"内置设置页": {amberui.PanelView(st), 944, 656},
		"抽屉态":   {amberui.PanelView(st), 396, 760},
		"底坞态":   {amberui.PanelView(st), 1248, 460},
	}
	for name, v := range at {
		if name == "独立设置窗" {
			app.panelCtrl.Hide()
			app.openPreferencesWindow()
			st.SettingsTab.Set(amberui.SettingsTabCapture)
		} else {
			st.OpenSettings(amberui.SettingsTabCapture)
		}
		env.uiq.Drain()
		tt := mygoui.NewTester(v.view, v.w, v.h)
		tt.Frame()
		tt.Scroll(mygoui.Point{X: v.w * 0.6, Y: v.h * 0.7}, 0, 9000)
		tt.Frame()
		for what, run := range map[string]func(){
			"该目录不能使用":       st.StorageMigration.Actions.OnChooseDir,
			"局域网同步尚未就绪":     func() { st.Sync.Actions.OnSetPairingWindow(true) },
			"冲突副本仍然保留":      func() { st.Sync.Actions.OnRestoreConflict(99) },
			"请检查服务器地址":      func() { app.submitWebDAV(amberui.SyncWebDAVSubmission{}) },
			"已在访达中打开本地数据目录": app.openDataDir,
		} {
			st.ClearToast()
			run()
			env.wait(name+"等待结果", func() bool { return st.ToastMessage.Peek() != "" })
			tt.Frame()
			r, ok := tt.Find(st.ToastMessage.Peek())
			if what == "请检查服务器地址" {
				// 同步没有启用时引擎不启动，只要求结果可见。
				what = "配置已保存"
			}
			if !ok || !strings.Contains(st.ToastMessage.Peek(), what) || r.X < 0 || r.Y < 0 || r.X+r.W > v.w || r.Y+r.H > v.h*0.5 {
				t.Errorf("%s 看不到结果「%s」: toast=%q rect=%v", name, what, st.ToastMessage.Peek(), r)
			}
		}
		tt.Close()
		st.CloseSettings()
		if app.prefsWin != nil {
			app.prefsWin.Hide()
		}
		st.SetPreferencesVisible(false)
	}
}

/**
 * TestBatch4DraftsClearedHoweverPanelHides 验证失焦、全局快捷键与关闭独立设置窗都会清空没有提交的密码与口令。
 */
func TestBatch4DraftsClearedHoweverPanelHides(t *testing.T) {
	var blurPanel func()
	env := newBlurEnv(t, func(_ *amberAppOptions, blur func()) { blurPanel = blur })
	app, st := env.app, env.app.state
	app.openPreferencesWindow()
	env.uiq.Drain()
	prefs := app.prefsWin.(*fakeOverlayWindow)
	closePrefs := func() {
		prefs.mu.Lock()
		handlers := prefs.onClose
		prefs.mu.Unlock()
		for _, fn := range handlers {
			fn(false)
		}
	}
	closePrefs()
	env.uiq.Drain()
	for name, leave := range map[string]func(){
		"失焦":  blurPanel,
		"快捷键": func() { app.togglePanel() },
		"关闭设置窗": func() {
			app.openPreferencesWindow()
			env.uiq.Drain()
			st.Sync.PasswordDraft.Set("hunter2-secret")
			closePrefs()
		},
	} {
		app.panelCtrl.Show()
		env.uiq.Drain()
		st.OpenSettings(amberui.SettingsTabSync)
		st.Sync.PasswordDraft.Set("hunter2-secret")
		st.Sync.PassphraseDraft.Set("my sync passphrase")
		st.Sync.PassphraseConfirmDraft.Set("my sync passphrase")
		st.VaultModal.PassphraseDraft.Set("vault secret")
		leave()
		env.uiq.Drain()
		if left := st.Sync.PasswordDraft.Peek() + st.Sync.PassphraseDraft.Peek() + st.Sync.PassphraseConfirmDraft.Peek() + st.VaultModal.PassphraseDraft.Peek(); left != "" {
			t.Errorf("%s后口令草稿仍在内存里", name)
		}
		if !strings.Contains(st.Sync.FormError.Peek(), "已清空") {
			t.Errorf("%s后应说明草稿已清空: %q", name, st.Sync.FormError.Peek())
		}
		st.Sync.FormError.Set("")
	}

	// 独立设置窗仍然可见时，主面板隐藏不影响用户正在那里填写的内容。
	app.panelCtrl.Show()
	app.openPreferencesWindow()
	env.uiq.Drain()
	st.Sync.PasswordDraft.Set("typing in prefs")
	blurPanel()
	env.uiq.Drain()
	if st.Sync.PasswordDraft.Peek() == "" {
		t.Error("主面板隐藏不应清空可见设置窗里正在填写的内容")
	}
}

/**
 * TestBatch4SavedCredentialsKnownAfterEnabling 验证重启后在分页内重新开启同步，或从局域网切回 WebDAV，都能认出钥匙串里的凭证。
 */
func TestBatch4SavedCredentialsKnownAfterEnabling(t *testing.T) {
	server := newDAVServer(t)
	env := newBatch4Env(t, nil)
	env.startWindows()
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	env.wait("凭证已保存", env.app.state.Sync.PasswordSaved.Peek)
	env.app.state.Sync.Actions.OnToggleEnabled(false)
	env.app.Close()

	again := newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.SyncSecrets = env.dataDir, env.secrets })
	again.startWindows()
	y := again.app.state.Sync
	y.Actions.OnOpen()
	again.uiq.Drain()
	y.Actions.OnToggleEnabled(true)
	again.wait("重新开启后认出凭证", func() bool { return y.PasswordSaved.Peek() && y.PassphraseSaved.Peek() })
	y.Actions.OnSelectTransport(domain.SyncTransportLAN)
	y.SetCredentialsSaved(false, false)
	y.Actions.OnSelectTransport(domain.SyncTransportWebDAV)
	again.wait("切回 WebDAV 后认出凭证", func() bool { return y.PasswordSaved.Peek() && y.PassphraseSaved.Peek() })
}

// ---------- 4. 保留的旧资料库与迁移守卫 ----------

/**
 * TestBatch4RetainedLibraryCanBeRemovedLater 验证保留旧数据之后，「恢复默认位置」在暂停服务之前就说明原因，
 * 设置页可以显示并移除旧资料库，随后能够移回默认位置。
 */
func TestBatch4RetainedLibraryCanBeRemovedLater(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	env.copyText("amber-round-trip", "com.apple.Notes", "Notes")
	app, st := env.app, env.app.state
	m, old := st.StorageMigration, env.dataDir
	if phase := env.migrate(filepath.Join(t.TempDir(), "新位置")); phase != amberui.StorageMigrationDone {
		t.Fatalf("迁移失败: %s %s", phase, m.Error.Peek())
	}
	// 关闭结果页并重新启动，列表与移除都不依赖本次运行的内存。
	m.HandleEscape()
	app.Close()
	env = newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.BootstrapDir = "", old })
	env.startWindows()
	app, st = env.app, env.app.state
	m = st.StorageMigration

	st.OpenSettings(amberui.SettingsTabCapture)
	tt := mygoui.NewTester(amberui.PanelView(st), 944, 656)
	defer tt.Close()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		var err error
		for range 120 {
			if err = tt.Click(label); err == nil {
				tt.Frame()
				return
			}
			tt.Scroll(mygoui.Point{X: 560, Y: 420}, 0, 30)
			tt.Advance(50 * time.Millisecond)
		}
		t.Fatalf("点不到「%s」: %v %v", label, err, tt.Texts())
	}
	env.wait("列出旧资料库", func() bool { return len(m.Retained.Peek()) == 1 })
	click("恢复默认位置")
	env.wait("就地说明原因", func() bool { return strings.Contains(st.SettingsNotice.Peek().Text, "移走之前的资料库") })
	if m.Open.Peek() || app.migrating() {
		t.Fatal("默认位置不可用时不应打开确认页")
	}
	tt.Frame()
	if !tt.HasText("保留的旧资料库") {
		t.Fatalf("设置页应列出旧资料库: %v", tt.Texts())
	}
	click("在访达中显示旧资料库 " + old)
	if got := env.bridge.RevealedPaths(); len(got) == 0 || got[len(got)-1] != old {
		t.Errorf("应在访达中显示旧位置: %v", got)
	}
	click("移除旧资料库 " + old)
	if !exists(filepath.Join(old, storage.DefaultDatabaseFileName)) {
		t.Fatal("二次确认之前不应删除")
	}
	click("永久删除旧资料库")
	env.wait("移除旧资料库", func() bool { return len(m.Retained.Peek()) == 0 })
	tt.Frame()
	if exists(filepath.Join(old, storage.DefaultDatabaseFileName)) || !tt.HasText("旧资料库已移除") {
		t.Fatalf("旧资料库应已移除并就地提示: %q", st.SettingsNotice.Peek().Text)
	}

	click("恢复默认位置")
	env.wait("打开确认页", m.Open.Peek)
	tt.Frame()
	click("开始移动")
	if phase := env.migrationResult(); phase != amberui.StorageMigrationDone || app.store.BaseDir() != old {
		t.Fatalf("应移回默认位置: %s %s", phase, m.Error.Peek())
	}
	env.rowByText("amber-round-trip")
}

/**
 * TestBatch4QueuedCallbacksRespectFreeze 验证迁移开始之前已经入队的回调，以及各独立窗口积压的点击，
 * 在资料库冻结期间都不会让界面线程等待，结束后刷新照常补做。
 */
func TestBatch4QueuedCallbacksRespectFreeze(t *testing.T) {
	hook, entered, release := holdMigration(migration.PhaseCopy)
	defer release()
	env := newBatch4Env(t, func(o *amberAppOptions) { o.OnMigrationProgress = hook })
	env.startWindows()
	app := env.app
	env.copyText("amber-queued", "com.apple.Notes", "Notes")
	row := env.rowByText("amber-queued")
	image := env.copyImage(color.NRGBA{R: 90, A: 255}, 46)
	app.openTextWorkshopWindow(row)
	app.triggerAnnotateClipItem(image)
	env.uiq.Drain()
	ran := false
	m := app.state.StorageMigration
	m.RequestMigration(filepath.Join(t.TempDir(), "target"))
	app.postToUI(func() { ran = true; app.reloadAfterBackgroundChange() })

	tt := mygoui.NewTester(func() { amberui.StorageMigrationOverlay(m) }, 944, 656)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("开始移动"); err != nil {
		t.Fatal(err)
	}
	<-entered
	onUIThread(t, "迁移前入队的刷新", env.uiq.Drain)
	if ran {
		t.Error("冻结期间不应执行会读写资料库的回调")
	}
	onUIThread(t, "文本工坊写回", func() { app.workshopState.Actions.OnWriteBack(row.ID, "frozen") })
	onUIThread(t, "标注覆盖", func() { app.editorState.Actions.OnOverwriteOriginal(app.editorState.Session) })
	onUIThread(t, "队列清空", func() { app.queueCapsuleState.Actions.OnClearAll() })
	release()
	if phase := env.migrationResult(); phase != amberui.StorageMigrationDone {
		t.Fatalf("迁移结果=%s", phase)
	}
	if !ran {
		t.Error("解冻后应补做刷新")
	}
	if got := env.row(row.ID); got.ContentText != "amber-queued" {
		t.Errorf("冻结期间的写回应被忽略: %q", got.ContentText)
	}
}

/**
 * TestBatch4BoundSecretsSurviveCrash 验证写密码途中失败只会留下归属不明的状态，绝不会把新密码记在旧服务器名下。
 */
func TestBatch4BoundSecretsSurviveCrash(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	inner := &failingSecrets{memorySecrets: &memorySecrets{}}
	b := &boundSecrets{SecretStore: inner, state: store.Sync()}
	ctx := context.Background()
	b.claim([]byte("pa"), "https://a:443")
	if err := b.Set(syncPasswordKey, []byte("pa")); err != nil {
		t.Fatal(err)
	}
	if err := b.authorize(ctx, "https://a:443"); err != nil {
		t.Fatalf("应允许发给所属服务器: %v", err)
	}
	// 引擎把读出的旧密码原样写回时归属不变。
	b.owners = nil
	if err := errors.Join(b.Set(syncPasswordKey, []byte("pa")), b.authorize(ctx, "https://a:443")); err != nil {
		t.Fatal(err)
	}
	if err := b.authorize(ctx, "https://b:443"); !errors.Is(err, errSyncOtherServer) {
		t.Fatalf("不应发给其他服务器: %v", err)
	}
	inner.fail = true
	b.claim([]byte("pb"), "https://b:443")
	if err := b.Set(syncPasswordKey, []byte("pb")); err == nil {
		t.Fatal("前提：写入应失败")
	}
	for _, server := range []string{"https://a:443", "https://b:443"} {
		if err := b.authorize(ctx, server); !errors.Is(err, errSyncOtherServer) {
			t.Errorf("归属不明时不应发给 %s: %v", server, err)
		}
	}
}

/** failingSecrets 在写入新值之后才报告失败，等同于写入途中崩溃。 */
type failingSecrets struct {
	*memorySecrets
	fail bool
}

func (f *failingSecrets) Set(key string, value []byte) error {
	if err := f.memorySecrets.Set(key, value); err != nil || !f.fail {
		return err
	}
	return os.ErrClosed
}
