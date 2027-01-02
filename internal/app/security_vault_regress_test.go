/**
 * @file internal/app/security_vault_regress_test.go
 * @description 批次 3 独立审查发现的回归测试：真实启动流程接线、私密内容残留与清理重试、
 * 锁定时机、会话续期以及敏感凭证离开私密分组后的处理。
 */
package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * manualClock 为可手动推进的时钟，供后台协程与测试协程同时读取。
 */
type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

/**
 * settle 等待后台任务结束并处理它们投递的界面更新。
 */
func (e *batch3Env) settle() {
	e.t.Helper()
	e.app.bgWG.Wait()
	e.uiq.Drain()
}

/**
 * markedPNG 生成单色图片，左上角留一个黑点，旋转后内容会改变。
 */
func markedPNG(t *testing.T, c color.NRGBA, side int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for i := range side * side {
		img.SetNRGBA(i%side, i/side, c)
	}
	img.SetNRGBA(0, 0, color.NRGBA{A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试图片失败: %v", err)
	}
	return buf.Bytes()
}

func (e *batch3Env) copyImage(c color.NRGBA, side int) domain.ClipItem {
	e.t.Helper()
	e.bridge.SimulateImageCopy(markedPNG(e.t, c, side), "com.apple.Preview", "Preview")
	e.poll()
	rows := e.rows()
	idx := slices.IndexFunc(rows, func(it domain.ClipItem) bool {
		return it.ContentType == domain.ContentTypeImage && it.ImageWidth == side
	})
	if idx < 0 {
		e.t.Fatal("图片未入库")
	}
	return rows[idx]
}

/**
 * lockFile 给文件加上不可变标志，使删除失败而读取不受影响，返回解除函数。
 */
func lockFile(t *testing.T, path string) func() {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("不可变标志只在 macOS 上可用")
	}
	set := func(flag string) {
		if out, err := exec.Command("chflags", flag, path).CombinedOutput(); err != nil {
			t.Errorf("chflags %s: %v %s", flag, err, out)
		}
	}
	set("uchg")
	release := sync.OnceFunc(func() { set("nouchg") })
	t.Cleanup(release)
	return release
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

/**
 * TestRuntimeStartsWithPersistedGuard 验证重启后自动模糊开关仍然生效：
 * 会议已在进行时，主面板从创建的那一刻起就带有内容保护。
 */
func TestRuntimeStartsWithPersistedGuard(t *testing.T) {
	first := newBatch3Env(t, nil)
	first.app.state.UpdateSettings(func(c *domain.AppSettings) { c.ScreenShareAutoBlur = true })
	first.app.Close()

	env := newBatch3Env(t, func(o *amberAppOptions) { o.DataDir = first.dataDir })
	env.bridge.SetRunningApps([]macbridge.AppInfo{{Name: "zoom.us", BundleID: "us.zoom.xos"}})
	env.startWindows()
	env.overlays.mu.Lock()
	panel := env.overlays.created[0]
	env.overlays.mu.Unlock()
	if !panel.opts.ContentProtection {
		t.Fatal("会议进行中启动应用时，主面板创建参数就应带内容保护")
	}
	env.wait("界面同步自动模糊", func() bool { return env.app.state.AutoSafeBlur.Peek() })

	// 会议结束的系统通知只有在启动流程注册过监听后才会到达。
	env.bridge.SetRunningApps(nil)
	go env.bridge.EmitWorkspaceChange()
	env.wait("会议结束后解除", func() bool { return !env.app.state.AutoSafeBlur.Peek() })
}

/**
 * TestBackgroundCaptureDoesNotPostponeAutoLock 验证停留在私密分组时，持续的剪贴板活动不算用户活跃，
 * 启动流程开启的空闲巡检会按时锁定。
 */
func TestBackgroundCaptureDoesNotPostponeAutoLock(t *testing.T) {
	clock := &manualClock{now: time.Now()}
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.Clock = clock.Now
		o.VaultLockCheckInterval = 5 * time.Millisecond
	})
	env.startWindows()
	board, _ := env.createPrivate("甲", "passphrase-a")
	env.app.state.SelectPinboard(board.ID)
	for i := range 6 {
		clock.Add(55 * time.Second)
		env.copyText(strings.Repeat("后台复制", i+1), "com.a", "A")
	}
	env.wait("空闲超过 5 分钟后锁定", func() bool {
		return len(env.app.state.UnlockedPinboards.Peek()) == 0 && !env.app.vaultSvc.IsUnlocked(board.ID)
	})
}

/**
 * TestHideLockAppliesWhilePanelHidden 验证主面板隐藏期间「隐藏即锁」的分组不会保持解锁：
 * 改档位、从独立设置窗解锁、改口令与恢复密钥重置都会立即清零密钥，且仍能继续管理口令。
 */
func TestHideLockAppliesWhilePanelHidden(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	app, st := env.app, env.app.state
	board, recovery := env.createPrivate("甲", "passphrase-a")
	app.hidePanelWindow()
	env.uiq.Drain()
	dek := env.sessionKey(board.ID)
	st.Batch3.Actions.OnSetVaultAutoLock(0)
	env.settle()
	assertZeroed(t, dek, "面板隐藏时改为隐藏即锁")

	app.openPreferencesWindow()
	st.Batch3.Actions.OnOpenVaultModal()
	env.unlock("passphrase-a")
	env.settle()
	if app.vaultSvc.IsUnlocked(board.ID) || len(st.UnlockedPinboards.Peek()) != 0 {
		t.Fatal("主面板隐藏时解锁后分组仍保持解锁")
	}
	m := st.VaultModal
	if !m.Open.Peek() || m.Mode.Peek() != ui.VaultModalManage || m.Unlocked.Peek() {
		t.Fatalf("口令正确后应停在管理页且显示锁定: open=%v mode=%v", m.Open.Peek(), m.Mode.Peek())
	}

	m.OldPassphraseDraft.Set("passphrase-a")
	m.NewPassphraseDraft.Set("passphrase-b")
	m.ConfirmPassphraseDraft.Set("passphrase-b")
	m.SubmitChangePassphrase()
	env.settle()
	if !strings.Contains(m.ToastMessage.Peek(), "口令已更新") || app.vaultSvc.IsUnlocked(board.ID) {
		t.Fatalf("改口令应成功且保持锁定: toast=%q err=%q", m.ToastMessage.Peek(), m.ErrorMessage.Peek())
	}
	m.Close()

	st.Batch3.Actions.OnOpenVaultModal()
	m.UseRecoveryMode.Set(true)
	m.RecoveryKeyInput.Set(recovery)
	m.NewPassphraseDraft.Set("passphrase-c")
	m.ConfirmPassphraseDraft.Set("passphrase-c")
	m.SubmitUnlock()
	env.settle()
	if m.RecoveryKeyDisplay.Peek() == "" || app.vaultSvc.IsUnlocked(board.ID) {
		t.Fatalf("恢复应交出新密钥且保持锁定: err=%q", m.ErrorMessage.Peek())
	}
}

/**
 * TestWakeAfterSleepShowsNothing 验证睡眠唤醒后、巡检触发之前呼出面板看不到私密内容，
 * 仍留在内存里的条目也不能直接粘贴。
 */
func TestWakeAfterSleepShowsNothing(t *testing.T) {
	clock := &manualClock{now: time.Now()}
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.Clock = clock.Now
		o.VaultLockCheckInterval = time.Hour
	})
	env.startWindows()
	app, st := env.app, env.app.state
	board, _ := env.createPrivate("甲", "passphrase-a")
	env.copyText("睡前的秘密 {{input:金额|1}}", "com.a", "A")
	st.AssignItemsToPinboard([]domain.ClipItem{env.rowByText("睡前的秘密 {{input:金额|1}}")}, board.ID)
	env.settle()
	st.SelectPinboard(board.ID)
	env.uiq.Drain()
	stale := st.Items.Peek()[0]

	clock.Add(8 * time.Hour)
	st.Actions.OnPaste(stale, false)
	if st.TemplateModal.Open.Peek() {
		t.Fatal("会话已到期，旧条目不应再打开填参窗")
	}
	env.waitToast("私密内容已锁定")

	// 重新解锁后再次睡眠，这次直接呼出面板。
	app.openVaultUnlock(board, nil)
	env.unlock("passphrase-a")
	env.settle()
	st.SelectPinboard(board.ID)
	env.uiq.Drain()
	if len(st.Items.Peek()) != 1 {
		t.Fatal("重新解锁后应能看到条目")
	}
	dek := env.sessionKey(board.ID)
	app.hidePanelWindow()
	env.uiq.Drain()
	clock.Add(8 * time.Hour)
	app.panelCtrl.Show()
	assertZeroed(t, dek, "唤醒后呼出面板")
	env.uiq.Drain()
	if app.vaultSvc.IsUnlocked(board.ID) || len(st.Items.Peek()) != 0 || len(st.UnlockedPinboards.Peek()) != 0 {
		t.Fatalf("唤醒后呼出面板不应展示私密内容: items=%d", len(st.Items.Peek()))
	}
}

/**
 * TestLockClosesTemplateOpenedByPaste 验证经粘贴动作打开的私密模板填参窗在锁定时关闭并清除原文；
 * 填写期间算作活跃，不会被空闲锁定打断。
 */
func TestLockClosesTemplateOpenedByPaste(t *testing.T) {
	clock := &manualClock{now: time.Now()}
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.Clock = clock.Now
		o.VaultLockCheckInterval = time.Hour
	})
	env.startWindows()
	app, st := env.app, env.app.state
	board, _ := env.createPrivate("甲", "passphrase-a")
	const tpl = "银行账号 private-tpl {{input:金额|1}}"
	env.copyText(tpl, "com.a", "A")
	row := env.rowByText(tpl)
	st.AssignItemsToPinboard([]domain.ClipItem{row}, board.ID)
	env.settle()
	st.SelectPinboard(board.ID)
	env.uiq.Drain()
	st.Actions.OnPaste(itemByID(t, st.Items.Peek(), row.ID), false)
	if !st.TemplateModal.Open.Peek() {
		t.Fatal("模板粘贴应先打开填参窗")
	}
	for range 4 {
		clock.Add(2 * time.Minute)
		st.TemplateModal.SetInputValue("金额", clock.Now().String())
		app.vaultSvc.CheckAutoLock(clock.Now())
	}
	env.uiq.Drain()
	if !st.TemplateModal.Open.Peek() {
		t.Fatal("持续填写模板时不应被当作空闲")
	}
	app.vaultSvc.Lock(board.ID)
	env.uiq.Drain()
	if st.TemplateModal.Open.Peek() || strings.Contains(st.TemplateModal.RawTemplate.Peek()+st.TemplateModal.RenderedPreview.Peek(), "private-tpl") {
		t.Fatal("锁定后填参窗仍保留模板明文")
	}
}

/**
 * TestTypingInQuickLookKeepsVaultOpen 验证在速览里持续编辑私密条目不会被空闲锁定丢弃草稿，停止输入后照常锁定。
 */
func TestTypingInQuickLookKeepsVaultOpen(t *testing.T) {
	clock := &manualClock{now: time.Now()}
	env := newBatch3Env(t, func(o *amberAppOptions) {
		o.Clock = clock.Now
		o.VaultLockCheckInterval = time.Hour
	})
	env.startWindows()
	app, st := env.app, env.app.state
	board, _ := env.createPrivate("甲", "passphrase-a")
	env.copyText("private-draft", "com.a", "A")
	st.AssignItemsToPinboard([]domain.ClipItem{env.rowByText("private-draft")}, board.ID)
	env.settle()
	st.SelectPinboard(board.ID)
	env.uiq.Drain()
	tt := mygoui.NewTester(ui.PanelView(st), 1080, 780)
	defer tt.Close()
	st.OpenQuickLook(st.Items.Peek()[0])
	st.EnterQuickLookEdit()
	tt.Frame()
	if err := tt.Focus("速览正文输入"); err != nil {
		t.Fatalf("聚焦正文: %v", err)
	}
	for range 12 {
		clock.Add(time.Minute)
		tt.Type("字")
		tt.Frame()
		app.vaultSvc.CheckAutoLock(clock.Now())
		env.uiq.Drain()
	}
	if got := st.QuickLookDraftContent.Peek(); !st.QuickLookEditMode.Peek() || strings.Count(got, "字") != 12 {
		t.Fatalf("连续输入 12 分钟后草稿丢失: %q", got)
	}
	clock.Add(6 * time.Minute)
	app.vaultSvc.CheckAutoLock(clock.Now())
	env.uiq.Drain()
	if st.QuickLookOpen.Peek() || app.vaultSvc.IsUnlocked(board.ID) {
		t.Fatal("停止输入超过 5 分钟后应锁定")
	}
}

/**
 * TestMoveIntoVaultReleasesEveryPlainCopy 验证移入私密分组时看图窗、标注窗与内存里的明文位图全部释放。
 */
func TestMoveIntoVaultReleasesEveryPlainCopy(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	app, st := env.app, env.app.state
	magenta := color.NRGBA{R: 255, B: 255, A: 255}
	img := env.copyImage(magenta, 48)

	// 渲染主面板让缩略图进入位图缓存，洋红色在任何主题里都不会出现。
	tt := mygoui.NewTester(ui.PanelView(st), 944, 656)
	defer tt.Close()
	showsImage := func() bool {
		tt.Advance(time.Second)
		shot := tt.Image()
		for i := 0; i+3 < len(shot.Pix); i += 4 {
			if shot.Pix[i] > 240 && shot.Pix[i+1] < 20 && shot.Pix[i+2] > 240 {
				return true
			}
		}
		return false
	}
	env.wait("缩略图渲染完成", showsImage)

	app.openImageViewer([]domain.ClipItem{img}, 0)
	app.triggerAnnotateClipItem(img)
	env.wait("标注窗打开", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.editorWin != nil
	})
	board, _ := env.createPrivate("甲", "passphrase-a")
	st.AssignItemsToPinboard([]domain.ClipItem{img}, board.ID)
	env.settle()
	app.mu.Lock()
	viewer, editor := app.viewerState, app.editorWin
	app.mu.Unlock()
	if len(viewer.Items.Peek()) != 0 || editor != nil {
		t.Fatalf("看图窗或标注窗仍持有旧明文: viewer=%d editor=%v", len(viewer.Items.Peek()), editor != nil)
	}

	// 用旧路径重新渲染：文件已经删除，只有缓存未清时才会再次出现原图。
	st.SelectPinboard(0)
	env.uiq.Drain()
	st.SetItems([]domain.ClipItem{img}, 1)
	if showsImage() {
		t.Fatal("明文缩略图仍留在内存缓存")
	}
}

/**
 * TestFailedCleanupIsReportedAndFinishedOnExit 验证明文图片删除失败时界面如实提示，
 * 障碍解除后退出应用会真正补清，不依赖下一次启动。
 */
func TestFailedCleanupIsReportedAndFinishedOnExit(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	board, _ := env.createPrivate("甲", "passphrase-a")
	img := env.copyImage(color.NRGBA{G: 200, A: 255}, 32)
	// 密文也写在同一目录，不能用只读目录制造故障，只锁住这一个文件。
	unlock := lockFile(t, img.MediaThumbPath)
	env.app.handleAssignPinboard([]domain.ClipItem{img}, board.ID)
	env.settle()
	env.waitToast("已归入「甲」", "磁盘残留清理未完成")
	if !exists(img.MediaThumbPath) || exists(img.MediaOriginalPath) || !env.row(img.ID).IsEncrypted {
		t.Fatal("前提不成立：缩略图应删除失败，原图应已删除")
	}
	unlock()
	env.app.Close()
	if exists(img.MediaThumbPath) {
		t.Fatal("退出时没有补清上次删除失败的明文图片")
	}
}

/**
 * TestOverwrittenImageLeavesNoOriginal 验证看图窗旋转并覆盖保存后旧原图被删除；
 * 条目在写盘与落库之间被移入私密分组时，新写出的明文图片会被撤回。
 */
func TestOverwrittenImageLeavesNoOriginal(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	app := env.app
	before := env.copyImage(color.NRGBA{R: 10, G: 20, B: 200, A: 255}, 40)
	app.saveImageViewerTransform(before, ui.ImageTransformState{RotationDeg: 90}, true)
	env.settle()
	after := env.row(before.ID)
	if after.MediaOriginalPath == before.MediaOriginalPath || !exists(after.MediaOriginalPath) || !exists(after.MediaThumbPath) {
		t.Fatal("前提：旋转后应改用新文件")
	}
	if exists(before.MediaOriginalPath) || exists(before.MediaThumbPath) {
		t.Fatal("覆盖保存后旧图仍留在磁盘")
	}

	board, _ := env.createPrivate("甲", "passphrase-a")
	stale := after
	app.handleAssignPinboard([]domain.ClipItem{after}, board.ID)
	env.settle()
	if files := plainMediaFiles(t, env.dataDir); len(files) != 0 {
		t.Fatalf("移入后仍有明文图片: %v", files)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 17, 9))
	if _, err := app.captureSvc.CommitEditedClipItem(app.ctx, stale, img, true); err == nil {
		t.Fatal("条目已加密，覆盖保存应失败")
	}
	if files := plainMediaFiles(t, env.dataDir); len(files) != 0 {
		t.Fatalf("落库失败后新写的明文图片未撤回: %v", files)
	}
}

func plainMediaFiles(t *testing.T, dataDir string) []string {
	t.Helper()
	var out []string
	for _, sub := range []string{"originals", "thumbnails"} {
		entries, err := os.ReadDir(filepath.Join(dataDir, "media", sub))
		if err != nil {
			t.Fatalf("读取媒体目录: %v", err)
		}
		for _, entry := range entries {
			if filepath.Ext(entry.Name()) != ".enc" {
				out = append(out, sub+"/"+entry.Name())
			}
		}
	}
	return out
}

/**
 * TestSecretAndDuplicateNotices 验证移动敏感凭证时的提示：移入取消倒计时，移出与随分组解除加密重新计时；
 * 回收站里还有同内容明文时明确告知。
 */
func TestSecretAndDuplicateNotices(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	app, st := env.app, env.app.state
	board, _ := env.createPrivate("甲", "passphrase-a")
	secret := strings.Join([]string{"sk", "proj", "abcdefghijklmnopqrstuvwxyz0123456789ABCD"}, "-")

	env.copyText(secret, "com.a", "A")
	old := env.rowByText(secret)
	if !old.IsSecret || old.ExpiresAt == nil {
		t.Fatalf("前提：应识别为敏感凭证并计时: %+v", old)
	}
	st.Actions.OnDelete(old)
	env.copyText("间隔", "com.a", "A")
	env.copyText(secret, "com.a", "A")
	row := env.rowByText(secret)
	if row.ID == old.ID {
		t.Fatal("前提：回收站中的旧行不应被复用")
	}
	st.AssignItemsToPinboard([]domain.ClipItem{row}, board.ID)
	env.waitToast("敏感凭证不再定时销毁", "另有 1 条相同内容仍为明文")
	if got := env.row(row.ID); got.ExpiresAt != nil {
		t.Fatal("移入后应取消倒计时")
	}

	app.handleAssignPinboard([]domain.ClipItem{env.row(row.ID)}, 0)
	env.waitToast("敏感凭证将在 90 秒后销毁")
	if got := env.row(row.ID); got.IsEncrypted || got.ExpiresAt == nil {
		t.Fatalf("移出后应恢复倒计时: %+v", got)
	}

	app.handleAssignPinboard([]domain.ClipItem{env.row(row.ID)}, board.ID)
	env.settle()
	st.ClearToast()
	st.PinboardEditor.Actions.OnDeletePinboardOnly(board.ID)
	env.waitToast("历史已保留", "敏感凭证将在 90 秒后销毁")
	if got := env.row(row.ID); got.IsEncrypted || got.ContentText != secret || got.ExpiresAt == nil {
		t.Fatalf("随分组解除加密后应恢复倒计时: %+v", got)
	}
}

/**
 * TestDeletePrivateBoardKeepsHistory 验证锁定状态下选择「保留历史」会先要求解锁，再还原全部条目。
 */
func TestDeletePrivateBoardKeepsHistory(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	app, st := env.app, env.app.state
	board, _ := env.createPrivate("甲", "passphrase-a")
	env.copyText("keep-me", "com.a", "A")
	img := env.copyImage(color.NRGBA{G: 90, B: 200, A: 255}, 24)
	rows := env.rows()
	st.AssignItemsToPinboard(rows, board.ID)
	env.settle()
	app.lockAllVaults()
	env.uiq.Drain()
	st.PinboardEditor.Actions.OnDeletePinboardOnly(board.ID)
	env.unlock("passphrase-a")
	env.waitToast("历史已保留")
	after := env.rows()
	if len(after) != len(rows) || env.board("甲").ID != 0 {
		t.Fatalf("分组应删除且历史一条不少: %d/%d", len(after), len(rows))
	}
	for _, it := range after {
		if it.IsEncrypted || it.PinboardID != nil {
			t.Fatalf("条目未还原为普通历史: %+v", it)
		}
	}
	if env.rowByText("keep-me").ID == 0 || !exists(env.row(img.ID).MediaOriginalPath) {
		t.Fatal("正文或图片未恢复")
	}
}

/**
 * TestRecoveryKeysAreQueued 验证两枚一次性恢复密钥同时待保存时依次展示，锁定不会抹掉任何一枚。
 */
func TestRecoveryKeysAreQueued(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	app, m := env.app, env.app.state.VaultModal
	first, _ := env.createPrivate("甲", "passphrase-a")
	second, _ := env.createPrivate("乙", "passphrase-b")
	app.presentRecoveryKey(first, "KEY-A")
	app.presentRecoveryKey(second, "KEY-B")
	app.lockAllVaults()
	env.uiq.Drain()
	for _, want := range []string{"KEY-A", "KEY-B"} {
		if !m.Open.Peek() || m.RecoveryKeyDisplay.Peek() != want {
			t.Fatalf("应展示 %s，实际=%q", want, m.RecoveryKeyDisplay.Peek())
		}
		m.RecoveryKeyAck.Set(true)
		m.ConfirmRecoveryKeySaved()
		env.uiq.Drain()
	}
	if m.Open.Peek() {
		t.Fatal("全部保存后弹窗应关闭")
	}
}
