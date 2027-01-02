/**
 * @file internal/app/messages_test.go
 * @description 应用层提示、对话框与错误说明的两种语言：数量单复数、错误不泄露原文，以及停留在界面上的文案随语言切换。
 */
package app

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/migration"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/locales"
)

/** useLanguage 切换界面语言并执行应用的刷新，等同于用户在设置中切换。 */
func (e *batch3Env) useLanguage(tag string) {
	e.t.Helper()
	i18ntest.Use(e.t, tag)
	e.app.handleLocaleChanged(tag)
	e.uiq.Drain()
}

/**
 * TestAppMessageCounts 验证英文按数量区分单复数，中文数字不加千分位。
 */
func TestAppMessageCounts(t *testing.T) {
	zh, en := locales.In("zh-Hans"), locales.In("en")
	for _, c := range []struct{ got, want string }{
		{zh.AppBatchDeleted(1280), "已将 1280 条记录移入 24 小时回收站"},
		{en.AppBatchDeleted(1), "Moved 1 item to the 24-hour trash"},
		{en.AppBatchDeleted(1280), "Moved 1,280 items to the 24-hour trash"},
		{zh.AppItemsGrouped(3, "工作"), "已将 3 条归入「工作」"},
		{en.AppItemsGrouped(1, "Work"), "Added 1 item to “Work”"},
		{en.AppItemsGrouped(3, "Work"), "Added 3 items to “Work”"},
		{zh.AppEnqueued(2), "已加入顺序粘贴队列（新增 2 项）"},
		{en.AppEnqueued(1), "Added 1 item to the paste queue"},
		{zh.AppSplitByTab(4), "已按 Tab 拆分并入队 4 项"},
		{en.AppSplitByTab(4), "Split by tab and added 4 items to the paste queue"},
		{zh.AppSecretsWillExpire(60), "敏感凭证将在 60 秒后销毁"},
		{en.AppSecretsWillExpire(1), "Secrets will be erased in 1 second"},
		{en.AppPlainCopiesLeft(1), "1 unencrypted copy of the same content is still in history or trash"},
		{en.AppPlainCopiesLeft(2), "2 unencrypted copies of the same content are still in history or trash"},
		{zh.AppSyncConflicts(2), "同步时有 2 条记录在两台设备上都被修改 · 未采用的版本保存在同步设置的冲突副本中"},
		{zh.AppOldLibraryRemovedKept(2), "旧资料库已移除 · 2 个文件在移动之后有改动，已为你保留"},
		{zh.AppSyncWeakPassphrase(minSyncPassphrase), "同步口令至少需要 8 个字符"},
		{zh.AppMoveNeedsSpace("3.0 GB", "500 MB"), "目标磁盘空间不足，需要 3.0 GB，可用 500 MB"},
		{en.AppMoveNeedsSpace("3.0 GB", "500 MB"), "Not enough space on the destination disk: 3.0 GB needed, 500 MB available"},
		{zh.AppLocated(1280), "已定位至完整历史第 1280 条"},
	} {
		if c.got != c.want {
			t.Errorf("文案=%q，期望 %q", c.got, c.want)
		}
	}
}

/**
 * TestErrorReasonHidesInternals 验证展示的原因随语言变化，界面与日志都不出现模块前缀、路径与链接。
 */
func TestErrorReasonHidesInternals(t *testing.T) {
	_, missing := os.ReadFile("/nonexistent/deadbeef.png")
	cases := []struct {
		err    error
		zh, en string
	}{
		{fmt.Errorf("pin: read clip image: %w", missing), "文件已不存在", "the file no longer exists"},
		{fmt.Errorf("storage: update: %w", domain.ErrNotFound), "内容已不存在", "it no longer exists"},
		{&os.PathError{Op: "write", Path: "/Volumes/deadbeef", Err: syscall.ENOSPC}, "磁盘空间不足", "there isn’t enough disk space"},
		{errSealedWhileEditing, "图片已移入私密分组，修改没有保存", "the image was moved to a private group, so your changes weren’t saved"},
		{errMigrationBusy, "资料库正在移动", "the library is being moved"},
		{errors.New("open https://example.com/deadbeef: refused"), "出现意外问题，请稍后重试", "something went wrong, try again later"},
	}
	check := func(lang string, want func(i int) string) {
		i18ntest.Use(t, lang)
		for i, c := range cases {
			if got := errorReason(c.err); got != want(i) {
				t.Errorf("%s 的原因=%q，期望 %q", lang, got, want(i))
			}
			if got := failureLogText(c.err); got == "" || strings.Contains(got, "deadbeef") {
				t.Errorf("日志摘要不应包含路径或链接: %q", got)
			}
		}
	}
	check("zh-Hans", func(i int) string { return cases[i].zh })
	if got := failureText(locales.AppDeleteItemFailed, domain.ErrNotFound); got != "删除记录失败：内容已不存在" {
		t.Errorf("中文失败提示=%q", got)
	}
	check("en", func(i int) string { return cases[i].en })
	if got := failureText(locales.AppDeleteItemFailed, domain.ErrNotFound); got != "Couldn’t delete the item: it no longer exists" {
		t.Errorf("英文失败提示=%q", got)
	}
}

/**
 * TestLogTextStaysChinese 验证界面切到英文后，迁移日志仍是固定的中文摘要。
 */
func TestLogTextStaysChinese(t *testing.T) {
	err := &migration.SpaceError{Required: 3e9, Available: 5e8}
	before := migrationLogText(err)
	i18ntest.Use(t, "en")
	if got := migrationErrorText(err); i18ntest.HasChinese(got) {
		t.Errorf("界面文案残留中文: %q", got)
	}
	if got := migrationLogText(err); got != before {
		t.Errorf("日志随语言变化: %q -> %q", before, got)
	}
}

/**
 * TestStayingTextFollowsLanguage 验证停留在界面上的说明在切换语言后重新生成，已经被取代的内容不会被旧文案覆盖。
 */
func TestStayingTextFollowsLanguage(t *testing.T) {
	env := newBatch4Env(t, nil)
	app, st := env.app, env.app.state

	app.showSettingsError(func() string { return locales.AppSyncSavedNotConnected(syncErrorText(syncengine.ErrUnauthorized)) })
	app.showVaultError(vaultErrorMessage(domain.ErrInvalidPassphrase))
	app.showModelError(locales.AppModelDownloadFailed)
	app.failMigration(func() string { return migrationErrorText(migration.ErrTargetReadOnly) })
	app.showText(st.Sync.FormError, locales.AppSyncRebuildNeedsPassphrase)
	app.sync.startErr = syncengine.ErrWrongPassphrase
	app.renderSyncStatus()
	app.sync.pairingErr = syncengine.ErrPairingClosed
	st.Sync.SetPairing(amberui.SyncPairing{Phase: amberui.SyncPairingFailed, Error: pairingErrorText(app.sync.pairingErr)})
	app.migration.oldData = []migration.OldData{{Dir: "/Volumes/旧盘", Independent: true}}
	st.StorageMigration.SetRetained(retainedRows(app.migration.oldData))
	app.applyQueueSnapshotOnUI(domain.QueueSnapshot{Count: 1, Items: []domain.PasteQueueItem{
		{ID: 1, PayloadType: domain.ContentTypeImage, Title: "截图 640×480"},
	}}, false)

	viewer, _ := app.ensureImageViewerWindow(nil, 0)
	ocrWin, _ := app.ensureOCRWindow()
	workshop, _ := app.ensureTextWorkshopWindow("", 0)

	texts := func() []string {
		entry := app.queueCapsuleState.Items.Peek()[0]
		return []string{
			st.SettingsNotice.Peek().Text, st.VaultModal.ErrorMessage.Peek(), st.Batch3.OCRModelError.Peek(),
			st.Batch3.OCRModelInfo.Peek().SHA256Short, st.StorageMigration.Error.Peek(), st.Sync.FormError.Peek(),
			st.Sync.Status.Peek().Error, st.Sync.Pairing.Peek().Error, st.StorageMigration.Retained.Peek()[0].Note,
			entry.Title, entry.PayloadType, viewer.(*fakeOverlayWindow).title(), ocrWin.(*fakeOverlayWindow).title(),
			workshop.(*fakeOverlayWindow).title(),
		}
	}
	before := texts()
	if want := "配置已保存，但还没有连接成功 · 服务器拒绝登录，请检查用户名与密码"; before[0] != want {
		t.Errorf("中文说明=%q，期望 %q", before[0], want)
	}
	env.useLanguage("en")
	for i, text := range texts() {
		if text == "" || i18ntest.HasChinese(text) {
			t.Errorf("切到英文后 %q 显示为 %q", before[i], text)
		}
	}
	if !st.SettingsNotice.Peek().Failed {
		t.Error("重新生成文案不应改变提示的失败状态")
	}
	env.useLanguage("zh-Hans")
	if got := texts(); !slices.Equal(got, before) {
		t.Errorf("切回中文后不一致:\n%q\n%q", got, before)
	}

	st.VaultModal.ErrorMessage.Set("")
	st.SettingsNotice.Set(amberui.SettingsNotice{Text: "custom"})
	env.useLanguage("en")
	if st.VaultModal.ErrorMessage.Peek() != "" || st.SettingsNotice.Peek().Text != "custom" {
		t.Error("已经清空或被取代的文案不应恢复")
	}
}

/**
 * TestActionsInEnglish 走真实动作，验证英文界面的提示没有残留中文，内置分组名按界面语言显示、库内名称不变。
 */
func TestActionsInEnglish(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.useLanguage("en")
	app, st := env.app, env.app.state
	env.copyText("first line", "com.apple.Notes", "Notes")
	item := env.rows()[0]
	toast := func(want string) {
		t.Helper()
		if got := st.ToastMessage.Peek(); got != want {
			t.Errorf("提示=%q，期望 %q", got, want)
		}
	}

	board := env.board("网页书签")
	st.Actions.OnAssignPinboard([]domain.ClipItem{item}, board.ID)
	env.waitToast("Added to “Bookmarks”")
	if env.board("网页书签").ID != board.ID {
		t.Error("切换语言不应改写库内的分组名称")
	}
	app.deletePinboardKeepItems(board.ID)
	toast("Built-in groups can’t be deleted")

	app.handleEnqueueItems([]domain.ClipItem{item})
	toast("Added 1 item to the paste queue")
	app.handleEnqueueSplitText("a,b", domain.QueueSplitComma)
	toast("Split by comma and added 2 items to the paste queue")
	app.handleBatchDelete([]domain.ClipItem{item})
	toast("Moved 1 item to the 24-hour trash")
	app.handleEmptyTrash()
	toast("Emptied the trash (1 item deleted)")
	app.triggerAnnotateClipItem(domain.ClipItem{ContentType: domain.ContentTypeImage, MediaOriginalPath: "/nonexistent/a.png"})
	toast("Couldn’t read the image: the file no longer exists")
	if got := locales.AppWindowOCR(); got != "AmberClipper · Text and QR code recognition" {
		t.Errorf("窗口标题=%q", got)
	}
}
