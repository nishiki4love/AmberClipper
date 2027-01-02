package vault

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * TestConsumedRecoveryKeySurvivesRestart 验证恢复密钥二次使用在重启后仍明确返回「已使用」，而不是「无效」。
 */
func TestConsumedRecoveryKeySurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	open := func() *VaultService {
		return NewService(ServiceOptions{VaultRepo: store.Vaults(), KDFParams: fastTestKDFParams()})
	}
	board := &domain.Pinboard{Name: "私密"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("board: %v", err)
	}
	svc := open()
	_, first, err := svc.CreateVault(ctx, board.ID, fixturePass, 300)
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	second, err := svc.RecoverWithKey(ctx, board.ID, first, []byte("passphrase-2"))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if store, err = storage.Open(dir); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = store.Close() }()
	svc = open()
	if _, err := svc.RecoverWithKey(ctx, board.ID, first, []byte("passphrase-3")); !errors.Is(err, domain.ErrRecoveryKeyUsed) {
		t.Fatalf("重启后二次使用应返回 ErrRecoveryKeyUsed: %v", err)
	}
	if _, err := svc.RecoverWithKey(ctx, board.ID, second, []byte("passphrase-4")); err != nil {
		t.Fatalf("当前恢复密钥应可用: %v", err)
	}
}

/**
 * TestSealedImageAndConflictsLeaveNoPlaintext 以真实加密流程移入带有同步冲突副本的图片，
 * 扫描整个数据目录，标题、识别文字、正文副本与两份图片的原始字节都不得残留。
 */
func TestSealedImageAndConflictsLeaveNoPlaintext(t *testing.T) {
	ctx := context.Background()
	f := newVaultFixture(t)
	item, saved := f.createImage(70)
	if err := f.store.Clips().UpdateOCRText(ctx, item.ID, "VAULTOCR6611"); err != nil {
		t.Fatal(err)
	}
	other, otherSaved := f.createImage(71)
	if _, err := f.store.Media().SaveImageFromFile(otherSaved.OriginalPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Clips().HardDelete(ctx, []int64{other.ID}); err != nil {
		t.Fatal(err)
	}

	clips, err := f.store.Sync().ListClips(ctx, false, 0, 0)
	if err != nil || len(clips) != 1 {
		t.Fatalf("list: %d err=%v", len(clips), err)
	}
	copyItem := *other
	copyItem.ID, copyItem.Title, copyItem.ContentText, copyItem.OCRText = 0, "VAULTTITLE6622", "VAULTBODY6633", "VAULTOCR6644"
	if err := f.store.Sync().ApplyRemote(ctx, func(tx *storage.SyncTx) error {
		return tx.AddConflict(&domain.SyncConflict{Meta: clips[0].Meta, Item: copyItem})
	}); err != nil {
		t.Fatal(err)
	}

	var needles [][]byte
	for _, p := range []string{saved.OriginalPath, otherSaved.OriginalPath} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("前置条件不成立，图片应存在: %v", err)
		}
		needles = append(needles, raw)
	}
	for _, text := range []string{"VAULTOCR6611", "VAULTTITLE6622", "VAULTBODY6633", "VAULTOCR6644", "vaultocr6611", "vaultocr6644"} {
		needles = append(needles, []byte(text))
	}
	scan := func() (hits int) {
		err := filepath.WalkDir(f.store.BaseDir(), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := os.ReadFile(path)
			for i, needle := range needles {
				if bytes.Contains(raw, needle) {
					hits++
					t.Logf("第 %d 个样本出现在 %s", i, filepath.Base(path))
				}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}
	if scan() < len(needles)-1 {
		t.Fatalf("扫描方法失效：移入之前应能找到样本")
	}
	if err := f.svc.EncryptClipItem(ctx, f.board.ID, item); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if hits := scan(); hits != 0 {
		t.Errorf("移入后仍有 %d 处明文", hits)
	}
	if left, err := f.store.Sync().ListConflicts(ctx, 0); err != nil || len(left) != 0 {
		t.Errorf("冲突副本应清除: %+v err=%v", left, err)
	}
}
