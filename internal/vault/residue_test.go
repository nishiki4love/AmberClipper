package vault

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestResidueRetryDeletesMedia 验证明文图片删除失败时返回 ErrPlaintextResidue，
 * 障碍仍在时重试继续报告失败，障碍解除后重试会真正删除文件。
 */
func TestResidueRetryDeletesMedia(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item, saved := f.createImage(80)
	dir := filepath.Dir(saved.OriginalPath)

	// 先让加密完成而清理中断，再把目录设为只读制造真实的删除失败。
	faults := f.injectFaults()
	faults.purgeErr = errors.New("interrupted")
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); !errors.Is(err, domain.ErrPlaintextResidue) {
		t.Fatalf("期望 ErrPlaintextResidue: %v", err)
	}
	faults.purgeErr = nil
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	for range 2 {
		if err := f.svc.PurgePlaintextResidue(ctx); err == nil {
			t.Fatalf("明文原图仍在时重试不应报告成功")
		}
	}
	mustExist(t, true, saved.OriginalPath)

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if err := f.svc.PurgePlaintextResidue(ctx); err != nil {
		t.Fatalf("障碍解除后重试: %v", err)
	}
	mustExist(t, false, saved.OriginalPath, saved.ThumbPath)
}

/**
 * beforeRestoreRepo 在还原事务提交前插入一步操作，用于重现与历史清理的交错。
 */
type beforeRestoreRepo struct {
	domain.VaultRepository
	hook func()
}

func (r *beforeRestoreRepo) RestorePlainClip(ctx context.Context, item *domain.ClipItem) ([]string, error) {
	r.hook()
	return r.VaultRepository.RestorePlainClip(ctx, item)
}

/**
 * TestRestoreSurvivesSharedFileDeletion 验证还原复用的同名明文文件在提交前不会被另一条历史的清理删除。
 */
func TestRestoreSurvivesSharedFileDeletion(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	a, saved := f.createImage(81)
	want, _ := os.ReadFile(saved.OriginalPath)
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, a); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	b, _ := f.createImage(81)
	f.svc.repo = &beforeRestoreRepo{VaultRepository: f.store.Vaults(), hook: func() {
		if _, err := f.store.Clips().HardDelete(ctx, []int64{b.ID}); err != nil {
			t.Errorf("hard delete: %v", err)
		}
	}}
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, a.ID, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	row, err := f.store.Clips().GetByID(ctx, a.ID)
	if err != nil || row.IsEncrypted {
		t.Fatalf("row=%+v err=%v", row, err)
	}
	if got, err := os.ReadFile(row.MediaOriginalPath); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("移出后原图丢失: %v", err)
	}
	mustExist(t, true, row.MediaThumbPath)
	if files := f.mediaFiles(); len(files) != 2 {
		t.Fatalf("应只剩一份明文原图与缩略图: %v", files)
	}
	// 占用解除后，正常删除必须照常清理文件。
	if _, err := f.store.Clips().HardDelete(ctx, []int64{a.ID}); err != nil {
		t.Fatalf("hard delete: %v", err)
	}
	if files := f.mediaFiles(); len(files) != 0 {
		t.Fatalf("删除最后一条引用后文件仍在: %v", files)
	}
}

/**
 * TestMediaDeletionWaitsForDurableCommit 验证旧媒体删除之前，引用新媒体的提交已经写回主库。
 * 只复制主库文件、丢弃 WAL，等价于断电后日志尾部丢失；此时行指向的文件必须存在且可读。
 */
func TestMediaDeletionWaitsForDurableCommit(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item, _ := f.createImage(82)
	rowAfterPowerLoss := func() (path string, encrypted bool) {
		t.Helper()
		raw, err := os.ReadFile(f.store.DBPath())
		if err != nil {
			t.Fatalf("read db: %v", err)
		}
		copyPath := filepath.Join(t.TempDir(), "crash.db")
		if err := os.WriteFile(copyPath, raw, 0o600); err != nil {
			t.Fatalf("write copy: %v", err)
		}
		db, err := sql.Open("sqlite", copyPath)
		if err != nil {
			t.Fatalf("open copy: %v", err)
		}
		defer db.Close()
		if err := db.QueryRow(`SELECT media_original_path, is_encrypted FROM clip_items WHERE id = ?`, item.ID).Scan(&path, &encrypted); err != nil {
			t.Fatalf("query copy: %v", err)
		}
		return path, encrypted
	}

	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if path, encrypted := rowAfterPowerLoss(); !encrypted {
		t.Errorf("移入后断电，行回退为明文并指向已删除的 %s", filepath.Base(path))
	} else {
		mustExist(t, true, path)
	}
	other := f.newVault("另一组")
	if err := f.svc.EncryptClipItem(ctx, other.ID, item); err != nil {
		t.Fatalf("transfer: %v", err)
	}
	path, _ := rowAfterPowerLoss()
	mustExist(t, true, path)
	if err := f.svc.DecryptItemToPlain(ctx, other.ID, item.ID, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if path, encrypted := rowAfterPowerLoss(); encrypted {
		t.Errorf("移出后断电，行回退为密文并指向已删除的 %s", filepath.Base(path))
	} else {
		mustExist(t, true, path)
	}
}

/**
 * TestSecretRearmsWhenLeavingVault 验证敏感凭证移出分组或随分组解除加密后重新计时销毁，
 * 用户关闭自动销毁时保持无期限，普通条目不受影响。
 */
func TestSecretRearmsWhenLeavingVault(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	seal := func(text string, secret bool) *domain.ClipItem {
		t.Helper()
		item := f.createText(text)
		item.IsSecret = secret
		if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
			t.Fatalf("encrypt: %v", err)
		}
		return item
	}
	expiry := func(id int64) *time.Time {
		t.Helper()
		row, err := f.store.Clips().GetByID(ctx, id)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		return row.ExpiresAt
	}
	moved, released, plain, unlimited := seal("sk-live-1", true), seal("sk-live-2", true), seal("普通", false), seal("sk-live-3", true)

	before := time.Now()
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, moved.ID, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if at := expiry(moved.ID); at == nil || at.Before(before.Add(85*time.Second)) || at.After(time.Now().Add(90*time.Second)) {
		t.Errorf("移出后应重新按 90 秒计时: %v", at)
	}
	f.svc.secretExpiry = func(time.Time) *time.Time { return nil }
	if err := f.svc.DecryptItemToPlain(ctx, f.board.ID, unlimited.ID, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if at := expiry(unlimited.ID); at != nil {
		t.Errorf("关闭自动销毁后不应计时: %v", at)
	}
	f.svc.secretExpiry = func(now time.Time) *time.Time { at := now.Add(30 * time.Second); return &at }
	if _, err := f.svc.ReleaseVault(ctx, f.board.ID); err != nil {
		t.Fatalf("release: %v", err)
	}
	if expiry(released.ID) == nil || expiry(plain.ID) != nil {
		t.Errorf("解除分组加密后只有敏感凭证应重新计时: %v %v", expiry(released.ID), expiry(plain.ID))
	}
	if res, err := f.store.Clips().PurgeExpiredSecrets(ctx, time.Now().Add(time.Hour)); err != nil || res.Count != 2 {
		t.Errorf("到期后应销毁两条凭证: %+v err=%v", res, err)
	}
}

/**
 * TestCountPlainCopies 验证移入后能统计出回收站里同内容的明文副本。
 */
func TestCountPlainCopies(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	old := f.createText("重复内容")
	if err := f.store.Clips().SoftDelete(ctx, []int64{old.ID}, time.Now()); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	again := f.createText("重复内容")
	hash := again.ContentHash
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, again); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if n, err := f.store.Vaults().CountPlainCopies(ctx, []string{hash}); err != nil || n != 1 {
		t.Fatalf("应统计到回收站中的 1 份明文: n=%d err=%v", n, err)
	}
}

/**
 * TestExpiredSessionIsNotRevived 验证空闲已经超时、巡检尚未触发的会话不会被任何读取动作续命。
 */
func TestExpiredSessionIsNotRevived(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	for name, act := range map[string]func(f *vaultFixture) bool{
		"列表": func(f *vaultFixture) bool {
			items, err := f.svc.ListDecryptedItems(ctx, f.board.ID)
			return len(items) > 0 || !errors.Is(err, domain.ErrVaultLocked)
		},
		"续期": func(f *vaultFixture) bool { return f.svc.TouchActivity(f.board.ID) },
		"查询": func(f *vaultFixture) bool { return f.svc.IsUnlocked(f.board.ID) },
		"改档位": func(f *vaultFixture) bool {
			_ = f.svc.UpdateAutoLockSeconds(ctx, f.board.ID, 3600)
			return f.svc.IsUnlocked(f.board.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newVaultFixture(t)
			if err := f.svc.EncryptClipItem(ctx, f.board.ID, f.createText("睡前内容")); err != nil {
				t.Fatalf("encrypt: %v", err)
			}
			f.svc.clock = func() time.Time { return now }
			if !f.svc.TouchActivity(f.board.ID) {
				t.Fatalf("未超时的会话应可续期")
			}
			dek := f.svc.sessionDEKPointerForTest(f.board.ID)
			f.svc.clock = func() time.Time { return now.Add(8 * time.Hour) }
			if act(f) {
				t.Fatalf("空闲 8 小时后仍被当作解锁")
			}
			f.svc.CheckAutoLock(now.Add(8 * time.Hour))
			assertZeroed(t, name, dek)
		})
	}
}

/**
 * TestSleepCountsAsIdle 验证系统睡眠计入空闲时间。macOS 睡眠期间单调时钟停走，只有墙上时钟前进。
 */
func TestSleepCountsAsIdle(t *testing.T) {
	f := newVaultFixture(t)
	now := time.Now()
	f.svc.clock = func() time.Time { return now }
	if !f.svc.TouchActivity(f.board.ID) {
		t.Fatal("会话应处于解锁状态")
	}
	// time.Time 带单调读数时，首字段的 30 位以上为自 1885 年起的墙上秒数；只推进它即可得到唤醒后的时间。
	woke := now
	*(*uint64)(unsafe.Pointer(&woke)) += uint64(8*time.Hour/time.Second) << 30
	if woke.Sub(now) != 0 || woke.Round(0).Sub(now.Round(0)) != 8*time.Hour {
		t.Skip("运行时的时间表示已变化，无法模拟睡眠")
	}
	now = woke
	if f.svc.IsUnlocked(f.board.ID) || f.svc.TouchActivity(f.board.ID) {
		t.Fatal("合盖 8 小时后会话仍可用")
	}
}
