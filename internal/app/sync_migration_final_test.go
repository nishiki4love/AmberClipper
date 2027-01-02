/**
 * @file internal/app/sync_migration_final_test.go
 * @description 批次 4 收尾修复的端到端测试：保存途中移入私密的图片、自行处理过的旧资料库、资料库中途断开、
 * 时钟不准的提示、钥匙串写入较慢、面板隐藏后的编辑草稿、更换口令与清除凭证、配对码更换与中断。
 */
package app

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
)

// ---------- 辅助 ----------

/** settingsPage 在真实设置页上按可见文案操作，目标不在视野内时先滚动到它。 */
type settingsPage struct {
	env *batch4Env
	tt  *mygoui.Tester
}

func (e *batch4Env) openSettings(tab amberui.SettingsTab) *settingsPage {
	e.t.Helper()
	e.app.state.OpenSettings(tab)
	tt := mygoui.NewTester(amberui.PanelView(e.app.state), 944, 656)
	e.t.Cleanup(tt.Close)
	tt.Advance(50 * time.Millisecond)
	e.uiq.Drain()
	tt.Advance(50 * time.Millisecond)
	return &settingsPage{env: e, tt: tt}
}

func (p *settingsPage) click(label string) {
	p.env.t.Helper()
	p.tt.Advance(50 * time.Millisecond)
	err := p.tt.Click(label)
	for i := 0; err != nil && i < 120; i++ {
		dy := float32(40)
		if i == 0 {
			dy = -100000
		}
		p.tt.Scroll(mygoui.Point{X: 560, Y: 420}, 0, dy)
		p.tt.Advance(50 * time.Millisecond)
		err = p.tt.Click(label)
	}
	if err != nil {
		p.env.t.Fatalf("点不到「%s」: %v\n%s", label, err, strings.Join(p.tt.Texts(), "\n"))
	}
	p.tt.Advance(50 * time.Millisecond)
}

func (p *settingsPage) shows(text string) bool {
	p.tt.Advance(50 * time.Millisecond)
	return p.tt.HasText(text)
}

// ---------- 1. 保存途中移入私密的图片 ----------

/**
 * TestBatch4ImageSealedWhileSaving 验证看图窗保存变换期间，图片被移入私密分组时不留下任何明文副本，覆盖与另存都不例外。
 * 用命名管道让读取停在入口处的私密检查之后，再放行。
 */
func TestBatch4ImageSealedWhileSaving(t *testing.T) {
	for name, overwrite := range map[string]bool{"覆盖保存": true, "另存为": false} {
		t.Run(name, func(t *testing.T) {
			env := newBatch4Env(t, nil)
			env.startWindows()
			board, _ := env.createPrivate("私密组", "passphrase-123456")
			base := env.copyImage(color.NRGBA{R: 200, A: 255}, 40)
			raw, err := os.ReadFile(base.MediaOriginalPath)
			if err != nil {
				t.Fatal(err)
			}
			rows := len(env.rows())
			fifo := filepath.Join(t.TempDir(), "slow.png")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			slow := base
			slow.MediaOriginalPath = fifo
			env.app.state.ClearToast()
			env.app.saveImageViewerTransform(slow, amberui.ImageTransformState{FlipH: true}, overwrite)
			w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			row := env.row(base.ID)
			if err := env.app.vaultSvc.EncryptClipItem(context.Background(), board.ID, &row); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(raw); err != nil {
				t.Fatal(err)
			}
			_ = w.Close()
			env.waitToast("已移入私密分组", "没有保存")
			if got := len(env.rows()); got != rows {
				t.Errorf("不应另存出明文记录: %d -> %d", rows, got)
			}
			files, err := os.ReadDir(filepath.Join(env.dataDir, "media", "originals"))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if !strings.HasSuffix(f.Name(), ".enc") {
					t.Errorf("媒体目录不应有明文图片: %s", f.Name())
				}
			}
		})
	}
}

// ---------- 2. 保留的旧资料库 ----------

/**
 * TestBatch4HandledRetainedLibraryHasExit 验证用户在访达中删除旧资料库之后，移入私密分组不再声称退出时会清理，
 * 设置页提供「不再跟踪」，之后提示与列表都恢复正常。
 */
func TestBatch4HandledRetainedLibraryHasExit(t *testing.T) {
	for name, reused := range map[string]bool{"没有再用过": false, "单独使用过": true} {
		t.Run(name, func(t *testing.T) {
			env := newBatch4Env(t, nil)
			env.startWindows()
			env.copyText("secret-one", "com.apple.Notes", "Notes")
			env.copyText("secret-two", "com.apple.Notes", "Notes")
			board, _ := env.createPrivate("私密", "correct horse battery")
			app, st, old := env.app, env.app.state, env.dataDir
			if phase := env.migrate(filepath.Join(t.TempDir(), "new")); phase != amberui.StorageMigrationDone {
				t.Fatalf("迁移结果=%s", phase)
			}
			st.StorageMigration.HandleEscape()
			if reused {
				other := newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.BootstrapDir = old, old })
				other.startWindows()
				other.copyText("only-in-old", "com.apple.Notes", "Notes")
				other.app.Close()
				if list, err := app.retainedLibraries(app.ctx); err != nil || len(list) != 1 || !list[0].Manual || !strings.Contains(list[0].Note, "自行处理") {
					t.Fatalf("应说明需要自行处理: %+v %v", list, err)
				}
			}
			if err := os.RemoveAll(old); err != nil {
				t.Fatal(err)
			}
			seal := func(text string, unlock bool) string {
				t.Helper()
				st.ClearToast()
				app.handleAssignPinboard([]domain.ClipItem{env.rowByText(text)}, board.ID)
				if unlock {
					env.unlock("correct horse battery")
				}
				env.wait("移入私密分组", func() bool { return strings.Contains(st.ToastMessage.Peek(), "归入「私密」") })
				return st.ToastMessage.Peek()
			}
			toast := seal("secret-one", true)
			if strings.Contains(toast, "退出时") || app.batch3.residuePending.Load() {
				t.Errorf("清理不到的旧目录不应承诺退出时处理: %q", toast)
			}
			if !reused && !strings.Contains(toast, "旧资料库没有连接") {
				t.Errorf("应说明旧资料库中的内容没有清理: %q", toast)
			}

			page := env.openSettings(amberui.SettingsTabCapture)
			env.wait("列出旧资料库", func() bool { return len(st.StorageMigration.Retained.Peek()) == 1 })
			page.click("不再跟踪旧资料库 " + old)
			page.click("不再跟踪")
			env.wait("从列表中移除", func() bool { return len(st.StorageMigration.Retained.Peek()) == 0 })
			if !page.shows("已不再跟踪该位置") {
				t.Errorf("应就地说明结果: %+v", st.SettingsNotice.Peek())
			}
			st.CloseSettings()
			if toast := seal("secret-two", false); strings.Contains(toast, "旧资料库") || strings.Contains(toast, "残留") {
				t.Errorf("处理之后不应再提示: %q", toast)
			}
		})
	}
}

/**
 * TestBatch4RetiredCleanupResumesWhenDiskReturns 验证旧资料库所在磁盘接回之后，呼出主面板就会补做私密内容清理，
 * 不需要重启，也不需要再移动一次条目。
 */
func TestBatch4RetiredCleanupResumesWhenDiskReturns(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.startWindows()
	const secret = "amber-retired-plaintext-7731"
	env.copyText(secret, "com.apple.Notes", "Notes")
	board, _ := env.createPrivate("私密", "correct horse battery")
	app, st, old := env.app, env.app.state, env.dataDir
	if phase := env.migrate(filepath.Join(t.TempDir(), "new")); phase != amberui.StorageMigrationDone {
		t.Fatalf("迁移结果=%s", phase)
	}
	st.StorageMigration.HandleEscape()
	away := old + "-away"
	if err := os.Rename(old, away); err != nil {
		t.Fatal(err)
	}
	app.handleAssignPinboard([]domain.ClipItem{env.rowByText(secret)}, board.ID)
	env.unlock("correct horse battery")
	env.waitToast("归入「私密」", "旧资料库没有连接")
	if list, err := app.retainedLibraries(app.ctx); err != nil || len(list) != 1 || !strings.Contains(list[0].Note, "重新连接后会自动清理") || !list[0].Sensitive {
		t.Errorf("设置页应说明其中仍有内容: %+v %v", list, err)
	}

	if err := os.Rename(away, old); err != nil {
		t.Fatal(err)
	}
	if env.dataDir = old; len(env.filesContaining([]byte(secret))) == 0 {
		t.Fatal("前提不成立：旧资料库中应有明文")
	}
	app.panelCtrl.Hide()
	app.panelCtrl.Show()
	env.wait("补做清理", func() bool { return len(env.filesContaining([]byte(secret))) == 0 })
}

/**
 * TestBatch4RecoveryExplainsEveryOutcome 验证已经离开的迁移只以提示说明，不当作当前位置展示，多种结果不会互相覆盖。
 */
func TestBatch4RecoveryExplainsEveryOutcome(t *testing.T) {
	env := newBatch4Env(t, nil)
	env.app.presentRecovery(&migration.Recovery{
		Superseded: []*migration.Result{{SourceDir: "/Volumes/a", TargetDir: "/Volumes/b"}}, Kept: []string{"/Volumes/c"},
	})
	env.uiq.Drain()
	if toast := env.app.state.ToastMessage.Peek(); !strings.Contains(toast, "已经补做完成") || !strings.Contains(toast, "原样保留") {
		t.Errorf("两种结果都应说明: %q", toast)
	}
	if env.app.state.StorageMigration.Open.Peek() {
		t.Error("不应把已经离开的位置当作结果页展示")
	}
}

// ---------- 3. 资料库中途断开 ----------

/**
 * TestBatch4LibraryOutageIsVisible 验证资料库所在磁盘中途断开时常驻提示并如实计数，恢复后收起提示、补收仍在剪贴板上的内容，
 * 期间不会在原位置重建空目录。
 */
func TestBatch4LibraryOutageIsVisible(t *testing.T) {
	env := newBatch4Env(t, func(o *amberAppOptions) { o.LibraryProbeInterval = 5 * time.Millisecond })
	env.startWindows()
	env.copyText("before", "com.apple.Notes", "Notes")
	st := env.app.state
	st.ClearToast()
	tt := mygoui.NewTester(amberui.PanelView(st), 944, 656)
	defer tt.Close()
	tt.Frame()
	moved := env.dataDir + "-gone"
	if err := os.Rename(env.dataDir, moved); err != nil {
		t.Fatal(err)
	}
	fail := func() {
		t.Helper()
		if _, err := env.app.monitor.PollOnce(env.app.ctx); err == nil {
			t.Fatal("前提不成立：此时应无法入库")
		}
	}
	env.bridge.SimulateTextCopy("replaced-while-offline", "", "com.apple.Notes", "Notes")
	fail()
	env.bridge.SimulateImageCopy(markedPNG(t, color.NRGBA{G: 90, A: 255}, 24), "com.apple.Preview", "Preview")
	fail()
	env.bridge.SimulateTextCopy("still-on-pasteboard", "", "com.apple.Notes", "Notes")
	fail()
	env.wait("常驻提示", func() bool { return st.LibraryOffline.Peek() == amberui.LibraryOffline{Active: true, Missed: 3} })
	tt.Frame()
	if !tt.HasText("没有连接") || !tt.HasText("已有 3 次复制没有保存") {
		t.Errorf("主面板应说明断开期间不会保存: %v", tt.Texts())
	}
	if exists(env.dataDir) {
		t.Fatal("不应在原位置重建目录，否则磁盘接回后会与它冲突")
	}

	if err := os.Rename(moved, env.dataDir); err != nil {
		t.Fatal(err)
	}
	env.waitToast("资料库已重新连接", "2 次复制没有保存")
	if st.LibraryOffline.Peek().Active {
		t.Error("恢复之后应收起提示")
	}
	env.poll()
	env.rowByText("still-on-pasteboard")
	if !env.listed("before") || !env.listed("still-on-pasteboard") {
		t.Error("列表应已刷新")
	}
}

// ---------- 4. 同步提示 ----------

/**
 * TestBatch4ClockProblemIsShown 验证另一台设备时钟偏快时，同步页持续说明有记录没有写入，提示只弹出一次。
 */
func TestBatch4ClockProblemIsShown(t *testing.T) {
	server := newDAVServer(t)
	a := newBatch4Env(t, func(o *amberAppOptions) { o.Clock = func() time.Time { return time.Now().Add(48 * time.Hour) } })
	b := newBatch4Env(t, nil)
	a.startWindows()
	b.startWindows()
	a.copyText("from-fast-clock", "com.apple.Notes", "Notes")
	if !a.connect(server, syncTestPassphrase, davTestPassword) || !b.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	b.waitToast("时钟不准")
	syncRound(t, b, b)
	b.uiq.Drain()
	st := b.app.state
	if b.listed("from-fast-clock") || b.app.sync.status.LastSummary.SkippedClock != 0 {
		t.Fatal("前提不成立：记录应被暂缓，且最近一轮没有再读到它")
	}
	if toast := st.ToastMessage.Peek(); strings.Contains(toast, "时钟") {
		t.Errorf("同一个问题不应反复弹出: %q", toast)
	}
	if page := b.openSettings(amberui.SettingsTabSync); !page.shows("请检查各台设备的日期与时间") {
		t.Errorf("同步页应持续说明: %v", page.tt.Texts())
	}
}

/** slowSecrets 模拟写入较慢的系统钥匙串。 */
type slowSecrets struct {
	*memorySecrets
	delay time.Duration
}

func (s slowSecrets) Set(key string, value []byte) error {
	time.Sleep(s.delay)
	return s.memorySecrets.Set(key, value)
}

/**
 * TestBatch4CredentialsKnownAfterSlowKeychain 验证钥匙串写入晚于首轮同步结束时，界面随后仍会认出已保存的凭证。
 */
func TestBatch4CredentialsKnownAfterSlowKeychain(t *testing.T) {
	server := newDAVServer(t)
	env := newBatch4Env(t, func(o *amberAppOptions) { o.SyncSecrets = slowSecrets{&memorySecrets{}, 150 * time.Millisecond} })
	env.startWindows()
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	y := env.app.state.Sync
	env.wait("认出已保存的凭证", func() bool {
		return y.PasswordSaved.Peek() && y.PassphraseSaved.Peek() && y.PasswordServer.Peek() == amberui.WebDAVOrigin(server.URL)
	})
}

// ---------- 5. 面板隐藏后的编辑草稿 ----------

/**
 * TestBatch4QuickLookDraftSurvivesHide 验证普通条目的编辑草稿在面板失焦隐藏后保留，可以继续编辑并保存；
 * 私密条目的草稿不留在内存里，并说明原因。
 */
func TestBatch4QuickLookDraftSurvivesHide(t *testing.T) {
	var blurPanel func()
	env := newBlurEnv(t, func(_ *amberAppOptions, blur func()) { blurPanel = blur })
	app, st := env.app, env.app.state
	away := func() {
		blurPanel()
		env.uiq.Drain()
		app.panelCtrl.Show()
		env.uiq.Drain()
	}
	env.copyText("orig", "com.apple.Notes", "Notes")
	st.OpenQuickLook(env.rowByText("orig"))
	st.EnterQuickLookEdit()
	away()
	if st.QuickLookEditMode.Peek() {
		t.Error("没有改动时应退出编辑态")
	}
	st.EnterQuickLookEdit()
	st.QuickLookDraftContent.Set("long edited text")
	away()
	if !st.QuickLookOpen.Peek() || !st.QuickLookEditMode.Peek() || st.QuickLookDraftContent.Peek() != "long edited text" {
		t.Fatalf("草稿应保留: 编辑态=%t 草稿=%q", st.QuickLookEditMode.Peek(), st.QuickLookDraftContent.Peek())
	}
	st.SaveQuickLookEdit()
	env.rowByText("long edited text")
	st.CloseQuickLook()

	board, _ := env.createPrivate("私密", "correct horse battery")
	env.copyText("vault-note", "com.apple.Notes", "Notes")
	app.handleAssignPinboard([]domain.ClipItem{env.rowByText("vault-note")}, board.ID)
	env.waitToast("归入「私密」")
	st.SelectPinboard(board.ID)
	env.wait("显示私密条目", func() bool { return env.listed("vault-note") })
	st.OpenQuickLook(st.Items.Peek()[0])
	st.EnterQuickLookEdit()
	st.QuickLookDraftContent.Set("vault-draft")
	blurPanel()
	env.uiq.Drain()
	if st.QuickLookEditMode.Peek() || st.QuickLookDraftContent.Peek() != "" {
		t.Error("私密草稿不应在面板隐藏后留在内存里")
	}
	if toast := st.ToastMessage.Peek(); !strings.Contains(toast, "已放弃没有保存的修改") {
		t.Errorf("应说明草稿去向: %q", toast)
	}
}

// ---------- 6. 同步空间的设备、更换口令与清除凭证 ----------

/**
 * TestBatch4ChangePassphraseFromSettings 验证同步页列出同一空间的设备，更换口令之后旧设备读不到新内容，
 * 填写新口令后恢复；更换后的密钥写入钥匙串，重启同步不需要重新填写。
 */
func TestBatch4ChangePassphraseFromSettings(t *testing.T) {
	server := newDAVServer(t)
	a, b := newBatch4Env(t, nil), newBatch4Env(t, nil)
	a.startWindows()
	b.startWindows()
	b.app.state.Sync.Actions.OnSetDeviceName("丢失的电脑")
	if !a.connect(server, syncTestPassphrase, davTestPassword) || !b.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	b.copyText("amber-from-b", "com.apple.Notes", "Notes")
	syncRound(t, b, a)
	page := a.openSettings(amberui.SettingsTabSync)
	a.wait("列出同一空间的设备", func() bool { return page.shows("丢失的电脑") })
	a.wait("认出凭证", func() bool { return a.app.state.Sync.PassphraseSaved.Peek() })

	page.click("更换同步口令")
	if !page.shows("填写两次新口令") || a.app.state.ConfirmDialog.Open.Peek() {
		t.Fatalf("没有填写新口令时应就地说明: %+v", a.app.state.SettingsNotice.Peek())
	}
	const next = "a brand new passphrase"
	y := a.app.state.Sync
	y.PassphraseDraft.Set(next)
	y.PassphraseConfirmDraft.Set(next)
	page.click("更换同步口令")
	page.click("更换口令")
	if y.PassphraseDraft.Peek()+y.PassphraseConfirmDraft.Peek() != "" {
		t.Error("提交后应立即清空口令草稿")
	}
	a.wait("更换完成", func() bool { return !y.ChangingPassphrase.Peek() })
	if notice := a.app.state.SettingsNotice.Peek(); notice.Failed || !strings.Contains(notice.Text, "同步口令已更换") {
		t.Fatalf("更换结果: %+v", notice)
	}

	a.copyText("amber-after-change", "com.apple.Notes", "Notes")
	syncRound(t, a)
	if err := b.app.sync.engine.SyncNow(context.Background()); err == nil {
		t.Error("旧口令的设备不应继续同步")
	}
	b.uiq.Drain()
	if b.listed("amber-after-change") || !strings.Contains(b.app.state.Sync.Status.Peek().Error, "口令") {
		t.Errorf("旧设备应读不到新内容并说明原因: %+v", b.app.state.Sync.Status.Peek())
	}
	if !b.connect(server, next, "") {
		t.Fatalf("填写新口令后应恢复: %s", b.app.state.Sync.TestMessage.Peek())
	}
	b.wait("收到新内容", func() bool { return b.listed("amber-after-change") })

	// 新密钥已经写入钥匙串，锁屏解锁后无需重新填写。
	a.app.reportSyncStart(a.app.restartSync(context.Background(), syncengine.Credentials{}, ""))
	syncRound(t, a)
}

/**
 * TestBatch4ForgetCredentialsAfterDisabling 验证停用同步之后仍可以清除钥匙串中的凭证，且进入分页本身不读取钥匙串；
 * 清除之后再次启用需要重新填写。
 */
func TestBatch4ForgetCredentialsAfterDisabling(t *testing.T) {
	server := newDAVServer(t)
	env := newBatch4Env(t, nil)
	env.startWindows()
	if !env.connect(server, syncTestPassphrase, davTestPassword) {
		t.Fatal("连接失败")
	}
	y := env.app.state.Sync
	env.wait("凭证已保存", func() bool {
		return env.secrets.value(syncPasswordKey) != "" && env.secrets.value(syncGroupKey) != "" && y.PasswordSaved.Peek()
	})
	env.app.Close()

	dir := env.dataDir
	again := newBatch4Env(t, func(o *amberAppOptions) { o.DataDir, o.BootstrapDir, o.SyncSecrets = dir, dir, env.secrets })
	again.startWindows()
	y = again.app.state.Sync
	// 等启动时的同步完成一轮再停用，否则启动过程中读取钥匙串的时机不确定。
	again.wait("以已保存的凭证启动", func() bool { return !again.app.sync.engine.Status().LastSyncedAt.IsZero() })
	y.Actions.OnToggleEnabled(false)
	again.wait("同步停止", func() bool { return again.app.sync.engine.Status().State == syncengine.StateStopped })
	calls := env.secrets.count()
	page := again.openSettings(amberui.SettingsTabSync)
	again.wait("提供清除入口", func() bool { return page.shows("从钥匙串中清除") })
	if env.secrets.count() != calls {
		t.Error("停用同步时进入分页不应读取钥匙串")
	}
	page.click("清除已保存的同步凭证")
	page.click("清除凭证")
	again.waitToast("已从系统钥匙串清除")
	if left := env.secrets.value(syncPasswordKey) + env.secrets.value(syncGroupKey); left != "" {
		t.Error("钥匙串中不应留有同步凭证")
	}
	if page.shows("从钥匙串中清除") {
		t.Error("清除之后不应再显示入口")
	}
	y.Actions.OnToggleEnabled(true)
	again.wait("提示重新填写", func() bool { return strings.Contains(y.Status.Peek().Error, "请填写同步口令") })
}

// ---------- 7. 配对码更换与中断 ----------

/**
 * TestBatch4PairingRequiresShownCode 验证确认只对界面上显示的那一个配对码有效，核对途中连接中断会停止配对并说明原因。
 */
func TestBatch4PairingRequiresShownCode(t *testing.T) {
	a, b := newBatch4Env(t, nil), newBatch4Env(t, nil)
	b.network.bus = a.network.bus
	for name, e := range map[string]*batch4Env{"书房": a, "客厅": b} {
		e.startWindows()
		e.app.state.Sync.Actions.OnSetDeviceName(name)
		e.app.state.Sync.Actions.OnSelectTransport(domain.SyncTransportLAN)
		e.app.state.Sync.Actions.OnToggleEnabled(true)
	}
	ya, yb := a.app.state.Sync, b.app.state.Sync
	waitAll(t, "设备启动", func() bool {
		return a.app.sync.engine.Status().State != syncengine.StateStopped && b.app.sync.engine.Status().State != syncengine.StateStopped
	}, a, b)
	yb.Actions.OnSetPairingWindow(true)
	target := ""
	waitAll(t, "发现客厅", func() bool {
		for _, d := range ya.Discovered.Peek() {
			if d.Name == "客厅" {
				target = d.DeviceID
			}
		}
		return target != "" && yb.PairingWindow.Peek()
	}, a, b)
	ya.Pairing.Set(amberui.SyncPairing{Phase: amberui.SyncPairingConnecting, DeviceID: target, DeviceName: "客厅"})
	ya.Actions.OnStartPairing(target)
	waitAll(t, "两端显示配对码", func() bool {
		return ya.Pairing.Peek().Phase == amberui.SyncPairingCompare && yb.Pairing.Peek().Phase == amberui.SyncPairingCompare
	}, a, b)

	// 界面显示的码与当前连接不符，例如连接已经换成冒名的设备：确认必须被拒绝。
	shown := ya.Pairing.Peek()
	stale := shown
	stale.Code = map[bool]string{true: "000001", false: "000000"}[shown.Code == "000000"]
	ya.Pairing.Set(stale)
	a.app.state.ClearToast()
	ya.Actions.OnConfirmPairing("")
	a.waitToast("配对码已经更换")
	if p := a.app.sync.engine.Status().Pairing; p == nil || p.State != syncengine.PairingComparing {
		t.Fatalf("没有核对过的配对不应被确认: %+v", p)
	}

	// 对方在核对途中断开。
	ya.Pairing.Set(shown)
	yb.Actions.OnToggleEnabled(false)
	waitAll(t, "说明核对中断", func() bool {
		p := ya.Pairing.Peek()
		return p.Phase == amberui.SyncPairingFailed && strings.Contains(p.Error, "核对期间连接中断")
	}, a, b)
	if ya.PairingWindow.Peek() {
		t.Error("中断之后需要用户重新允许配对")
	}
	if peers, err := a.app.store.Sync().ListPeers(context.Background()); err != nil || len(peers) != 0 {
		t.Errorf("不应保存未确认的设备: %v %v", peers, err)
	}
}
