package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * newGuardVault 创建一个带加密库的分组，密码学材料仅为占位，仓储层不解析其内容。
 */
func newGuardVault(t *testing.T, store *Store, name string) (*domain.Pinboard, *domain.EncryptedVaultMeta) {
	t.Helper()
	ctx := context.Background()
	board := &domain.Pinboard{Name: name, ColorToken: "amber"}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create pinboard: %v", err)
	}
	meta := &domain.EncryptedVaultMeta{
		PinboardID:         board.ID,
		KDFSalt:            []byte("salt"),
		WrappedDEK:         []byte("wrapped"),
		VerifierCiphertext: []byte("verifier"),
		RecoveryKeyHash:    []byte("hash-1"),
		RecoveryWrappedDEK: []byte("recovery-1"),
	}
	if err := store.Vaults().CreateVault(ctx, meta); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	return board, meta
}

/**
 * newCipherRow 直接写入一条密文行，哈希刻意使用非 SHA-256 形式的占位值。
 */
func newCipherRow(t *testing.T, store *Store, boardID int64, hash string) *domain.ClipItem {
	t.Helper()
	item := &domain.ClipItem{
		ContentType:      domain.ContentTypeText,
		ContentHash:      hash,
		PinboardID:       &boardID,
		EncryptedPayload: []byte{9, 8, 7},
	}
	if err := store.Vaults().SaveEncryptedClip(context.Background(), item); err != nil {
		t.Fatalf("save encrypted clip: %v", err)
	}
	return item
}

/**
 * TestEnableSecureDeleteOnLegacyDatabase 验证旧库首次打开时幂等开启 FTS5 secure-delete 并重建索引：
 * 开启之前已经删除的词元不再留在段数据中，原有检索结果不变。
 */
func TestEnableSecureDeleteOnLegacyDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDatabaseFileName)

	legacy, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy: %v", err)
	}
	legacy.SetMaxOpenConns(1)
	if err := RunMigrations(ctx, legacy); err != nil {
		t.Fatalf("migrate legacy: %v", err)
	}
	repo := NewClipRepository(legacy, nil)
	gone := &domain.ClipItem{ContentType: domain.ContentTypeText, Title: "Zulufoxgone", ContentHash: "g"}
	kept := &domain.ClipItem{ContentType: domain.ContentTypeText, Title: "Kilotangokept", ContentHash: "k"}
	for _, it := range []*domain.ClipItem{gone, kept} {
		if err := repo.Create(ctx, it); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if _, err := repo.HardDelete(ctx, []int64{gone.ID}); err != nil {
		t.Fatalf("hard delete: %v", err)
	}
	if !ftsSegmentsContain(t, legacy, "ulufoxgone") {
		t.Fatalf("前置条件不成立：旧配置下 FTS5 段应仍含已删除词元")
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy: %v", err)
	}

	for round := range 2 {
		store, err := Open(dir)
		if err != nil {
			t.Fatalf("round %d open: %v", round, err)
		}
		var secureDelete, ftsSecure int
		if err := store.DB().QueryRow(`PRAGMA secure_delete`).Scan(&secureDelete); err != nil || secureDelete != 1 {
			t.Fatalf("round %d: secure_delete=%d err=%v", round, secureDelete, err)
		}
		if err := store.DB().QueryRow(`SELECT v FROM clip_items_fts_config WHERE k='secure-delete'`).Scan(&ftsSecure); err != nil || ftsSecure != 1 {
			t.Fatalf("round %d: fts secure-delete=%d err=%v", round, ftsSecure, err)
		}
		if ftsSegmentsContain(t, store.DB(), "ulufoxgone") {
			t.Fatalf("round %d: 重建后 FTS5 段仍含已删除词元", round)
		}
		res, err := store.Clips().Search(ctx, domain.SearchQuery{Keyword: "Kilotango"})
		if err != nil || res.Total != 1 || res.Items[0].ID != kept.ID {
			t.Fatalf("round %d: 重建后检索异常 total=%d err=%v", round, res.Total, err)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
	}
}

func ftsSegmentsContain(t *testing.T, db *sql.DB, token string) bool {
	t.Helper()
	rows, err := db.Query(`SELECT block FROM clip_items_fts_data`)
	if err != nil {
		t.Fatalf("read fts segments: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var block []byte
		if err := rows.Scan(&block); err != nil {
			t.Fatalf("scan fts segment: %v", err)
		}
		if bytes.Contains(block, []byte(token)) {
			return true
		}
	}
	return false
}

/**
 * TestHashLookupNeverHitsEncryptedRows 验证再次复制同一内容时生成新的明文历史，
 * 不会前置密文行或把内容静默并入私密分组。
 */
func TestHashLookupNeverHitsEncryptedRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	board, _ := newGuardVault(t, store, "私密")
	sealed := newCipherRow(t, store, board.ID, "same-hash")

	if _, err := store.Clips().FindByHash(ctx, "same-hash"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("FindByHash 不应命中密文行，实际 err=%v", err)
	}
	copied := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "again", ContentHash: "same-hash"}
	deduped, err := store.Clips().UpsertByHash(ctx, copied)
	if err != nil || deduped || copied.ID == sealed.ID || copied.IsEncrypted {
		t.Fatalf("应插入新明文行: deduped=%v item=%+v err=%v", deduped, copied, err)
	}
	after, err := store.Clips().GetByID(ctx, sealed.ID)
	if err != nil || !after.LastCopiedAt.Equal(sealed.LastCopiedAt) {
		t.Fatalf("密文行不应被前置: %v -> %v err=%v", sealed.LastCopiedAt, after.LastCopiedAt, err)
	}
	latest, err := store.Clips().LatestByCopiedAt(ctx)
	if err != nil || latest.ID != copied.ID {
		t.Fatalf("LatestByCopiedAt 应返回明文行: %+v err=%v", latest, err)
	}
}

/**
 * TestEncryptedRowRejectsPlaintextWriteback 验证密文行的正文、载荷与归属无法经由普通仓储接口改动，
 * 而置顶等元数据更新仍然可用；明文行也无法绕过加密流程进入私密分组。
 */
func TestEncryptedRowRejectsPlaintextWriteback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	board, _ := newGuardVault(t, store, "私密")
	plainBoard := &domain.Pinboard{Name: "普通"}
	if err := repo.CreatePinboard(ctx, plainBoard); err != nil {
		t.Fatalf("create board: %v", err)
	}
	sealed := newCipherRow(t, store, board.ID, "enc:x")

	mutations := map[string]func(it *domain.ClipItem){
		"明文覆盖":       func(it *domain.ClipItem) { it.IsEncrypted = false; it.ContentText = "leak" },
		"保留加密标记写入标题": func(it *domain.ClipItem) { it.Title = "leak" },
		"写入 OCR":     func(it *domain.ClipItem) { it.OCRText = "leak" },
		"脱离分组":       func(it *domain.ClipItem) { it.PinboardID = nil },
		"改换分组":       func(it *domain.ClipItem) { it.PinboardID = &plainBoard.ID },
		"替换密文":       func(it *domain.ClipItem) { it.EncryptedPayload = []byte{1} },
		"恢复明文哈希":     func(it *domain.ClipItem) { it.ContentHash = "plain" },
	}
	for name, mutate := range mutations {
		it, err := repo.GetByID(ctx, sealed.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		mutate(it)
		if err := repo.Update(ctx, it); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
			t.Errorf("%s: 期望 ErrEncryptedItemImmutable，实际 %v", name, err)
		}
	}
	for name, target := range map[string]*int64{"移出": nil, "改组": &plainBoard.ID} {
		if err := repo.AssignPinboard(ctx, sealed.ID, target); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
			t.Errorf("AssignPinboard %s: 期望 ErrEncryptedItemImmutable，实际 %v", name, err)
		}
	}
	after, err := repo.GetByID(ctx, sealed.ID)
	if err != nil || after.PinboardID == nil || *after.PinboardID != board.ID || !after.IsEncrypted ||
		!bytes.Equal(after.EncryptedPayload, sealed.EncryptedPayload) || after.Title+after.ContentText+after.OCRText != "" {
		t.Fatalf("被拒绝的变更不应产生任何写入: %+v err=%v", after, err)
	}
	after.IsPinned = true
	if err := repo.Update(ctx, after); err != nil {
		t.Fatalf("仅改元数据应允许: %v", err)
	}

	plain := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "p", ContentHash: "p"}
	if err := repo.Create(ctx, plain); err != nil {
		t.Fatalf("create plain: %v", err)
	}
	if err := repo.AssignPinboard(ctx, plain.ID, &board.ID); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Errorf("明文行不得直接进入私密分组，实际 %v", err)
	}
	moved := *plain
	moved.PinboardID = &board.ID
	if err := repo.Update(ctx, &moved); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Errorf("Update 不得把明文行放进私密分组，实际 %v", err)
	}
	direct := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "d", ContentHash: "d", PinboardID: &board.ID}
	if err := repo.Create(ctx, direct); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Errorf("Create 不得把明文写进私密分组，实际 %v", err)
	}
	// 采集路径只放弃归类，内容必须保留。
	auto := &domain.ClipItem{ContentType: domain.ContentTypeText, ContentText: "a", ContentHash: "a", PinboardID: &board.ID}
	if _, err := repo.UpsertByHash(ctx, auto); err != nil || auto.PinboardID != nil || auto.ID == 0 {
		t.Errorf("采集内容应以未分组形式保存: %+v err=%v", auto, err)
	}

	if err := store.Queue().Enqueue(ctx, []domain.PasteQueueItem{{ClipItemID: &sealed.ID, ContentText: "leak"}}); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Errorf("引用密文行的队列条目应被拒绝，实际 %v", err)
	}
	bare := &domain.ClipItem{
		ContentType: domain.ContentTypeText, PinboardID: &board.ID, EncryptedPayload: []byte{1},
		ContentHash: domain.ComputeContentHash(domain.ContentTypeText, "guess me", "", nil, nil),
	}
	if err := store.Vaults().SaveEncryptedClip(ctx, bare); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("密文行不得保留裸 SHA-256，实际 %v", err)
	}
}

/**
 * TestStaleBoardSnapshotKeepsVaultBinding 验证用旧快照改名不会解除加密标记或恢复自动归类。
 */
func TestStaleBoardSnapshotKeepsVaultBinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	board, meta := newGuardVault(t, store, "旧名")
	stale := domain.Pinboard{
		ID: board.ID, Name: "新名", AutoApplyEnabled: true, SmartRuleVersion: 1,
		SmartRuleJSON: `{"content_types":["text"]}`,
	}
	if err := store.Clips().UpdatePinboard(ctx, &stale); err != nil {
		t.Fatalf("UpdatePinboard: %v", err)
	}
	got, err := store.Clips().GetPinboard(ctx, board.ID)
	if err != nil || got.Name != "新名" || !got.IsEncrypted || got.VaultID == nil || *got.VaultID != meta.ID ||
		got.AutoApplyEnabled || got.SmartRuleJSON != "" {
		t.Fatalf("加密绑定被旧快照破坏: %+v err=%v", got, err)
	}
}

/**
 * TestDeletePinboardWithCiphertext 验证密钥不会在密文仍被依赖时销毁，
 * 且用户确认连同内容删除时密文行与 .enc 文件被永久清除。
 */
func TestDeletePinboardWithCiphertext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	board, meta := newGuardVault(t, store, "私密")
	active := newCipherRow(t, store, board.ID, "enc:1")
	trashed := newCipherRow(t, store, board.ID, "enc:2")

	encPath := filepath.Join(store.Media().OriginalsDir(), "random.enc")
	if err := os.WriteFile(encPath, []byte("cipher"), 0o600); err != nil {
		t.Fatalf("write enc: %v", err)
	}
	active.MediaOriginalPath, active.MediaEncrypted = encPath, true
	if err := store.Vaults().SaveEncryptedClip(ctx, active); err != nil {
		t.Fatalf("attach media: %v", err)
	}
	if err := store.Clips().SoftDelete(ctx, []int64{trashed.ID}, time.Now()); err != nil {
		t.Fatalf("soft delete: %v", err)
	}

	if err := store.Vaults().DeleteVault(ctx, meta.ID); !errors.Is(err, domain.ErrVaultNotEmpty) {
		t.Fatalf("DeleteVault 应拒绝，实际 %v", err)
	}
	if err := store.Clips().DeletePinboard(ctx, board.ID, false, time.Now()); !errors.Is(err, domain.ErrVaultNotEmpty) {
		t.Fatalf("保留内容删组应拒绝，实际 %v", err)
	}
	if _, err := store.Vaults().GetVaultByID(ctx, meta.ID); err != nil {
		t.Fatalf("拒绝后加密库必须仍在: %v", err)
	}
	assertFileExists(t, encPath)

	if err := store.Clips().DeletePinboard(ctx, board.ID, true, time.Now()); err != nil {
		t.Fatalf("DeletePinboard(deleteItems): %v", err)
	}
	for _, id := range []int64{active.ID, trashed.ID} {
		if _, err := store.Clips().GetByID(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("密文行 %d 应永久删除，实际 %v", id, err)
		}
	}
	assertFileNotExists(t, encPath)
}

/**
 * TestRotateRecoveryKeyIsAtomic 验证同一旧密钥并发轮换只有一次生效，
 * 且旧元数据快照写回不会让已消费的恢复密钥重新可用。
 */
func TestRotateRecoveryKeyIsAtomic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	_, meta := newGuardVault(t, store, "私密")
	stale := *meta

	var wins, used atomic.Int32
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			tag := []byte{byte(i)}
			err := store.Vaults().RotateRecoveryKey(ctx, domain.RecoveryKeyRotation{
				VaultID:         meta.ID,
				ExpectedKeyHash: []byte("hash-1"),
				Next: domain.EncryptedVaultMeta{
					KDFAlgorithm: "argon2id", KDFSalt: tag, WrappedDEK: tag, VerifierCiphertext: tag,
					RecoveryKeyHash: append([]byte("next-"), tag...), RecoveryWrappedDEK: tag,
				},
			})
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, domain.ErrRecoveryKeyUsed):
				used.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || used.Load() != 7 {
		t.Fatalf("应只有一次成功: wins=%d used=%d", wins.Load(), used.Load())
	}
	rotated, err := store.Vaults().GetVaultByID(ctx, meta.ID)
	if err != nil {
		t.Fatalf("get vault: %v", err)
	}
	if !bytes.Equal(rotated.KDFSalt, rotated.WrappedDEK) || !bytes.HasSuffix(rotated.RecoveryKeyHash, rotated.KDFSalt) {
		t.Fatalf("轮换内容来自不同写入者: %+v", rotated)
	}
	if consumed, err := store.Vaults().IsRecoveryKeyConsumed(ctx, meta.ID, []byte("hash-1")); err != nil || !consumed {
		t.Fatalf("旧密钥应登记为已消费: %v err=%v", consumed, err)
	}

	stale.AutoLockAfterSeconds = 60
	if err := store.Vaults().UpdateVault(ctx, &stale); err != nil {
		t.Fatalf("UpdateVault: %v", err)
	}
	after, err := store.Vaults().GetVaultByID(ctx, meta.ID)
	if err != nil || !bytes.Equal(after.RecoveryKeyHash, rotated.RecoveryKeyHash) || after.AutoLockAfterSeconds != 60 {
		t.Fatalf("旧快照写回不应恢复已消费的恢复密钥: %+v err=%v", after, err)
	}
}
