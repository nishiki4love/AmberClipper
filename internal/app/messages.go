/**
 * @file internal/app/messages.go
 * @description 把错误转换为当前语言的可读原因，并让长期停留在界面上的文案跟随语言切换。
 * 原始错误带有英文模块名、路径或链接，既不直接展示，也不写进日志。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"log"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/** errImageUnreadable 表示图片内容无法解码。 */
var errImageUnreadable = errors.New("amberclipper: unreadable image")

/** logMessages 为写入日志的固定文案，不随界面语言变化。 */
var logMessages = locales.In("zh-Hans")

/**
 * failureReasons 按从具体到笼统的顺序排列。底层错误常同时带有笼统的 ErrInvalidArgument，因此它放在最后。
 */
var failureReasons = []struct {
	target error
	say    func() string
}{
	{errSealedWhileEditing, locales.AppReasonSealed},
	{errMigrationBusy, locales.AppReasonMigrating},
	{storage.ErrDataDirUnavailable, locales.AppReasonLibraryOffline},
	{domain.ErrVaultLocked, locales.AppReasonVaultLocked},
	{domain.ErrEncryptedItemImmutable, locales.AppReasonPrivateItem},
	{domain.ErrPermissionDenied, locales.AppReasonNoPermission},
	{maccapture.ErrPermissionDenied, locales.AppReasonNoPermission},
	{maccapture.ErrDisplayNotFound, locales.AppReasonNoDisplay},
	{capture.ErrScrollSessionEmpty, locales.AppReasonNothingCaptured},
	{capture.ErrScrollSessionAlreadyRunning, locales.AppReasonCaptureRunning},
	{capture.ErrSessionClosed, locales.AppReasonCaptureEnded},
	{capture.ErrNoSelection, locales.AppReasonNoSelection},
	{macbridge.ErrAccessibilityDenied, locales.AppReasonNoPermission},
	{macbridge.ErrPasteboardWrite, locales.AppReasonPasteboard},
	{macbridge.ErrPathNotFound, locales.AppReasonFileGone},
	{macbridge.ErrOpenFailed, locales.AppReasonOpenRefused},
	{maccapture.ErrCaptureFailed, locales.AppReasonScreenGrab},
	{macvision.ErrRecognitionFailed, locales.AppReasonRecognition},
	{syscall.ENOSPC, locales.AppReasonDiskFull},
	{syscall.EDQUOT, locales.AppReasonDiskFull},
	{syscall.EROFS, locales.AppReasonDiskReadOnly},
	{fs.ErrNotExist, locales.AppReasonFileGone},
	{fs.ErrPermission, locales.AppReasonAccessDenied},
	{errImageUnreadable, locales.AppReasonBadImage},
	{image.ErrFormat, locales.AppReasonBadImage},
	{ocr.ErrEmptyImage, locales.AppReasonBadImage},
	{macvision.ErrInvalidImage, locales.AppReasonBadImage},
	{clip.ErrInvalidURL, locales.AppReasonBadURL},
	{context.DeadlineExceeded, locales.AppReasonTimeout},
	{domain.ErrNotFound, locales.AppReasonGone},
	{domain.ErrInvalidArgument, locales.AppReasonUnsupported},
}

/**
 * errorReason 返回可以接在「操作失败：」之后的原因。无法识别的错误只给出通用说明，不展示原文。
 */
func errorReason(err error) string {
	for _, r := range failureReasons {
		if errors.Is(err, r.target) {
			return r.say()
		}
	}
	return locales.AppReasonUnexpected()
}

/**
 * failureText 生成带原因的失败提示，并把错误摘要写入日志。
 * @param say 带原因占位符的整句消息。
 */
func failureText(say func(reason string) string, err error) string {
	logFailure(err, 1)
	return say(errorReason(err))
}

/**
 * logFailure 记录失败发生的位置与错误摘要，供排查无法识别的错误。
 * @param skip 需要跳过的调用层数，0 表示直接调用方。
 */
func logFailure(err error, skip int) {
	_, file, line, _ := runtime.Caller(skip + 1)
	log.Printf("amberclipper: 操作失败（%s:%d）: %s", filepath.Base(file), line, failureLogText(err))
}

/**
 * failureLogText 生成错误摘要：系统错误给出错误码说明，其余只给出能够识别的固定错误与根因类型。
 * 完整错误可能包含图片哈希、文件路径或用户的链接。
 */
func failureLogText(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	for _, r := range failureReasons {
		if errors.Is(err, r.target) {
			return r.target.Error()
		}
	}
	root := err
	for next := errors.Unwrap(root); next != nil; next = errors.Unwrap(root) {
		root = next
	}
	return fmt.Sprintf("%T", root)
}

/** pixelSize 为提示与标题中的图片尺寸。 */
func pixelSize(width, height int) string { return fmt.Sprintf("%d×%d", width, height) }

// ---------- 长期停留的文案 ----------

/** liveText 为一段已经显示、需要跟随语言切换的文案。 */
type liveText struct {
	say  func() string
	last string
}

/**
 * followText 让刚写入 slot 的文案在语言切换后按新语言重写；期间被其他内容取代时不再改动。
 * 只用于会停留到用户处理的文案，几秒后消失的提示不需要。须在界面线程调用。
 * @param say 重新生成文案，不得访问资料库。
 */
func (a *amberApp) followText(slot *ui.Signal[string], say func() string) {
	if a.liveTexts == nil {
		a.liveTexts = map[*ui.Signal[string]]liveText{}
	}
	a.liveTexts[slot] = liveText{say: say, last: slot.Peek()}
}

/**
 * showText 写入文案并跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) showText(slot *ui.Signal[string], say func() string) {
	slot.Set(say())
	a.followText(slot, say)
}

/**
 * showSettingsError 在设置界面就地展示失败原因。它由用户手动收起，因此跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) showSettingsError(say func() string) {
	a.state.ShowSettingsError(say())
	a.settingsError = liveText{say: say, last: a.state.SettingsNotice.Peek().Text}
}

/**
 * showSettingsFailure 展示带原因的失败说明，并把错误摘要写入日志。须在界面线程调用。
 */
func (a *amberApp) showSettingsFailure(say func(reason string) string, err error) {
	logFailure(err, 1)
	a.showSettingsError(func() string { return say(errorReason(err)) })
}

/**
 * refreshLiveTexts 在语言切换后重新生成应用层写入界面的文案。迁移期间也会执行，不得访问资料库。
 */
func (a *amberApp) refreshLiveTexts() {
	for slot, t := range a.liveTexts {
		if t.last == "" || slot.Peek() != t.last {
			delete(a.liveTexts, slot)
			continue
		}
		t.last = strings.TrimSpace(t.say())
		slot.Set(t.last)
		a.liveTexts[slot] = t
	}
	if t := a.settingsError; t.last != "" {
		if notice := a.state.SettingsNotice.Peek(); notice.Text == t.last {
			t.last = strings.TrimSpace(t.say())
			notice.Text = t.last
			a.state.SettingsNotice.Set(notice)
			a.settingsError = t
		} else {
			a.settingsError = liveText{}
		}
	}
	if a.state.Sync.Status.Peek().Phase == amberui.SyncPhaseFailed {
		a.renderSyncStatus()
	}
	a.renderShortcutIssues()
	a.renderBoundItems()
	a.refreshPairingError()
	a.refreshRetainedNotes()
	a.syncOCRModelInfo()
	if a.queueCapsuleState != nil && len(a.queueItems) > 0 {
		a.queueCapsuleState.SetItems(queueCapsuleEntries(a.queueItems))
	}
}
