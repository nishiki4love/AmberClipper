package vault

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * fastTestKDFParams 为高频单测提供低内存 Argon2id 参数以加速执行；
 * 生产默认参数（64 MiB / 3 / 4）另有专门用例校验。
 */
func fastTestKDFParams() KDFParams {
	return KDFParams{
		MemoryKiB:   8 * 1024,
		Iterations:  1,
		Parallelism: 2,
	}
}

/**
 * TestDefaultProductionArgon2idParams 验证生产环境默认 Argon2id 参数严格满足 64 MiB / 3 次迭代 / 4 并行度。
 */
func TestDefaultProductionArgon2idParams(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	board := &domain.Pinboard{Name: "生产参数私密组", ColorToken: "amber"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create pinboard: %v", err)
	}

	svc := NewService(ServiceOptions{VaultRepo: store.Vaults()})
	meta, recoveryKey, err := svc.CreateVault(ctx, board.ID, []byte("AmberStrongPass!2027"), 300)
	if err != nil {
		t.Fatalf("CreateVault with production params: %v", err)
	}
	if meta.KDFAlgorithm != "argon2id" || meta.KDFMemoryKiB != 65536 || meta.KDFIterations != 3 || meta.KDFParallelism != 4 {
		t.Fatalf("unexpected production KDF params: %+v", meta)
	}
	if len(recoveryKey) < 32 {
		t.Fatalf("unexpected recovery key format: %q", recoveryKey)
	}
	svc.LockAll()
}

/**
 * TestVaultZeroPlaintextOnDiskMemoryZeroingAndAuth 全面验证：
 * 1. 加密落盘后对 SQLite 主库与 WAL 文件执行原始字节二进制扫描，断言零明文残留与零 FTS5 索引；
 * 2. 媒体文件按 .enc 加密落盘且原明文文件被物理删除，内存解密完全还原；
 * 3. Lock() 后内存 DEK 底层字节全为 0x00；
 * 4. 错误口令拒解返回 ErrInvalidPassphrase；
 * 5. 解锁态纯内存关键词检索与空闲自动锁定。
 */
func TestVaultZeroPlaintextOnDiskMemoryZeroingAndAuth(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	board := &domain.Pinboard{Name: "核心机密", ColorToken: "amber"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create pinboard: %v", err)
	}

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	svc := NewService(ServiceOptions{
		VaultRepo: store.Vaults(),
		KDFParams: fastTestKDFParams(),
		Clock:     clock,
	})

	pass := []byte("CorrectHorseBatteryStaple!")
	_, _, err = svc.CreateVault(ctx, board.ID, pass, 120)
	if err != nil {
		t.Fatalf("CreateVault: %v", err)
	}
	if !svc.IsUnlocked(board.ID) {
		t.Fatalf("expected vault unlocked right after creation")
	}

	// 准备一张明文图片文件与一条高辨识度唯一明文字符串条目。
	secretMarker := "TOP_SECRET_BANK_CARD_998877665544_UNIQUE_MARKER"
	secretTitle := "UNIQUE_VAULT_SECRET_TITLE_XYZ"
	plainMediaPath := filepath.Join(dataDir, "secret_img.png")
	plainMediaBytes := []byte("FAKE_PNG_BINARY_SECRET_IMAGE_PAYLOAD_1234567890")
	if err := os.WriteFile(plainMediaPath, plainMediaBytes, 0o600); err != nil {
		t.Fatalf("write plain media: %v", err)
	}

	item := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             secretTitle,
		ContentText:       secretMarker,
		RichHTML:          "<b>" + secretMarker + "</b>",
		OCRText:           "OCR_" + secretMarker,
		ContentHash:       "enc-item-hash-001",
		SourceApp:         "Notes",
		MediaOriginalPath: plainMediaPath,
	}
	if err := svc.EncryptClipItem(ctx, board.ID, item); err != nil {
		t.Fatalf("EncryptClipItem: %v", err)
	}

	// 验证原明文媒体文件已物理删除，且 .enc 文件存在并可内存解密还原。
	if _, statErr := os.Stat(plainMediaPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected plaintext media file removed, stat err=%v", statErr)
	}
	if !item.MediaEncrypted || filepath.Ext(item.MediaOriginalPath) != ".enc" {
		t.Fatalf("expected .enc media path, got encrypted=%v path=%q", item.MediaEncrypted, item.MediaOriginalPath)
	}
	decryptedMedia, err := svc.DecryptMediaFile(ctx, board.ID, item.ID, "original", item.MediaOriginalPath)
	if err != nil {
		t.Fatalf("DecryptMediaFile: %v", err)
	}
	if !bytes.Equal(decryptedMedia, plainMediaBytes) {
		t.Fatalf("decrypted media bytes mismatch")
	}

	// 强制 WAL checkpoint 后对 SQLite 磁盘文件做原始二进制扫描，断言绝无任何明文残留。
	if _, err := store.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatalf("wal checkpoint: %v", err)
	}
	for _, candidate := range []string{
		store.DBPath(),
		store.DBPath() + "-wal",
		store.DBPath() + "-shm",
		item.MediaOriginalPath,
	} {
		raw, readErr := os.ReadFile(candidate)
		if readErr != nil {
			continue
		}
		if bytes.Contains(raw, []byte(secretMarker)) || bytes.Contains(raw, []byte(secretTitle)) || bytes.Contains(raw, plainMediaBytes) {
			t.Fatalf("plaintext leaked on disk in file %s", candidate)
		}
	}

	// 内存解锁态检索应能精确命中。
	found, err := svc.SearchUnlocked(ctx, board.ID, "998877665544")
	if err != nil || len(found) != 1 || found[0].ContentText != secretMarker || found[0].Title != secretTitle {
		t.Fatalf("SearchUnlocked mismatch: len=%d err=%v", len(found), err)
	}

	// 捕获内存 DEK 引用后调用 Lock()，断言 DEK 底层字节全被清零为 0x00。
	dekRef := svc.sessionDEKPointerForTest(board.ID)
	if len(dekRef) != DEKSize {
		t.Fatalf("expected 32-byte session DEK, got %d", len(dekRef))
	}
	allZeroBefore := true
	for _, b := range dekRef {
		if b != 0 {
			allZeroBefore = false
			break
		}
	}
	if allZeroBefore {
		t.Fatalf("DEK should not be all zeros while unlocked")
	}

	svc.Lock(board.ID)
	for i, b := range dekRef {
		if b != 0 {
			t.Fatalf("DEK byte[%d] was not zeroed after Lock(): got 0x%02x", i, b)
		}
	}

	// 锁定态下解密与检索必须返回 ErrVaultLocked。
	if _, err := svc.SearchUnlocked(ctx, board.ID, "9988"); !errors.Is(err, domain.ErrVaultLocked) {
		t.Fatalf("expected ErrVaultLocked while locked, got %v", err)
	}

	// 错误口令必须被拒绝返回 ErrInvalidPassphrase。
	if err := svc.Unlock(ctx, board.ID, []byte("WrongPassword123")); !errors.Is(err, domain.ErrInvalidPassphrase) {
		t.Fatalf("expected ErrInvalidPassphrase, got %v", err)
	}

	// 正确口令重新解锁，验证空闲超时自动锁定。
	if err := svc.Unlock(ctx, board.ID, pass); err != nil {
		t.Fatalf("Unlock with correct passphrase failed: %v", err)
	}
	mu.Lock()
	now = now.Add(125 * time.Second)
	mu.Unlock()

	lockedIDs := svc.CheckAutoLock(clock())
	if len(lockedIDs) != 1 || lockedIDs[0] != board.ID || svc.IsUnlocked(board.ID) {
		t.Fatalf("expected auto-lock after 120s idle, lockedIDs=%+v unlocked=%v", lockedIDs, svc.IsUnlocked(board.ID))
	}
}

/**
 * TestVaultChangePassphraseAndRecoveryKeyOneTimeRotation 验证修改口令、一次性恢复密钥重置口令与立即轮换、
 * 旧恢复密钥二次使用精确返回 ErrRecoveryKeyUsed，以及轮换后的新恢复密钥可继续生效。
 */
func TestVaultChangePassphraseAndRecoveryKeyOneTimeRotation(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	board := &domain.Pinboard{Name: "口令与恢复测试", ColorToken: "amber"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create pinboard: %v", err)
	}

	svc := NewService(ServiceOptions{
		VaultRepo: store.Vaults(),
		KDFParams: fastTestKDFParams(),
	})

	pass1 := []byte("InitialPass#1")
	_, recovery1, err := svc.CreateVault(ctx, board.ID, pass1, 300)
	if err != nil {
		t.Fatalf("CreateVault: %v", err)
	}

	item := &domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       "机密凭据",
		ContentText: "vault-secret-across-rotations",
		ContentHash: "rot-hash-1",
	}
	if err := svc.EncryptClipItem(ctx, board.ID, item); err != nil {
		t.Fatalf("EncryptClipItem: %v", err)
	}

	// 修改口令：旧口令失效、新口令可解且已有密文条目完整可读。
	pass2 := []byte("RotatedPass#2")
	if err := svc.ChangePassphrase(ctx, board.ID, []byte("wrong-old"), pass2); !errors.Is(err, domain.ErrInvalidPassphrase) {
		t.Fatalf("expected ErrInvalidPassphrase on wrong old pass, got %v", err)
	}
	if err := svc.ChangePassphrase(ctx, board.ID, pass1, pass2); err != nil {
		t.Fatalf("ChangePassphrase: %v", err)
	}
	svc.Lock(board.ID)
	if err := svc.Unlock(ctx, board.ID, pass1); !errors.Is(err, domain.ErrInvalidPassphrase) {
		t.Fatalf("old passphrase should fail after rotation, got %v", err)
	}
	if err := svc.Unlock(ctx, board.ID, pass2); err != nil {
		t.Fatalf("new passphrase should unlock: %v", err)
	}

	// 错误恢复密钥被拒。
	svc.Lock(board.ID)
	if _, err := svc.RecoverWithKey(ctx, board.ID, "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-2222-3333", []byte("ResetPass#3")); !errors.Is(err, domain.ErrInvalidRecoveryKey) {
		t.Fatalf("expected ErrInvalidRecoveryKey, got %v", err)
	}

	// 正确一次性恢复密钥重置口令并轮换生成 recovery2。
	pass3 := []byte("RecoveredPass#3")
	recovery2, err := svc.RecoverWithKey(ctx, board.ID, recovery1, pass3)
	if err != nil {
		t.Fatalf("RecoverWithKey: %v", err)
	}
	if recovery2 == "" || recovery2 == recovery1 {
		t.Fatalf("expected freshly rotated recovery key, got %q", recovery2)
	}

	// 旧恢复密钥二次使用必须精确返回 ErrRecoveryKeyUsed。
	if _, err := svc.RecoverWithKey(ctx, board.ID, recovery1, []byte("ReuseAttempt#4")); !errors.Is(err, domain.ErrRecoveryKeyUsed) {
		t.Fatalf("second use of recovery1 expected ErrRecoveryKeyUsed, got %v", err)
	}

	// 验证原加密条目在新口令下依然无损解密。
	items, err := svc.ListDecryptedItems(ctx, board.ID)
	if err != nil || len(items) != 1 || items[0].ContentText != "vault-secret-across-rotations" {
		t.Fatalf("decrypted item mismatch after recovery: len=%d err=%v", len(items), err)
	}

	// 轮换后的 recovery2 同样可正常用于下一次恢复。
	pass4 := []byte("RecoveredPass#4")
	recovery3, err := svc.RecoverWithKey(ctx, board.ID, recovery2, pass4)
	if err != nil || recovery3 == "" || recovery3 == recovery2 {
		t.Fatalf("second recovery with rotated key failed: rec3=%q err=%v", recovery3, err)
	}
}
