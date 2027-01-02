package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestMigrationV2ToV3BackupAndLegacyRuleUpgrade 验证 SQLite v2 到 v3 的自动迁移备份、
 * 幂等性以及旧版扁平 smart_rule_json 无损升级为 v1 结构化规则树。
 */
func TestMigrationV2ToV3BackupAndLegacyRuleUpgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDatabaseFileName)

	// 1. 先手工构建一个停留在 v2 版本的真实磁盘 SQLite 库，包含旧版扁平 smart_rule_json。
	rawDB, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		t.Fatalf("open v2 db: %v", err)
	}
	rawDB.SetMaxOpenConns(1)
	if err := configurePragmas(ctx, rawDB, true); err != nil {
		t.Fatalf("configure pragmas: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		);
	`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, m := range allMigrations[:2] {
		tx, txErr := rawDB.BeginTx(ctx, nil)
		if txErr != nil {
			t.Fatalf("begin v%d tx: %v", m.version, txErr)
		}
		if applyErr := m.apply(ctx, tx); applyErr != nil {
			_ = tx.Rollback()
			t.Fatalf("apply v%d: %v", m.version, applyErr)
		}
		if _, recErr := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, time.Now().UTC().UnixNano(),
		); recErr != nil {
			_ = tx.Rollback()
			t.Fatalf("record v%d: %v", m.version, recErr)
		}
		if commitErr := tx.Commit(); commitErr != nil {
			t.Fatalf("commit v%d: %v", m.version, commitErr)
		}
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close v2 db: %v", err)
	}

	// 2. 使用 Open 升级到 v3，校验迁移前快照备份及规则树升级。
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("open and upgrade to v3: %v", err)
	}
	defer store.Close()

	backups, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil || len(backups) == 0 {
		t.Fatalf("expected v2 pre-migration backup file, got len=%d err=%v", len(backups), err)
	}
	if !strings.HasPrefix(backups[0].Name(), "amberclipper.v2.") {
		t.Fatalf("unexpected backup filename: %s", backups[0].Name())
	}

	boards, err := store.Clips().ListPinboards(ctx)
	if err != nil {
		t.Fatalf("list pinboards: %v", err)
	}
	var bookmarkBoard, codeBoard *domain.Pinboard
	for i := range boards {
		if boards[i].Name == SystemPinboardBookmarks {
			bookmarkBoard = &boards[i]
		}
		if boards[i].Name == SystemPinboardCodeColor {
			codeBoard = &boards[i]
		}
	}
	if bookmarkBoard == nil || codeBoard == nil {
		t.Fatalf("missing system pinboards after v3 migration")
	}
	if bookmarkBoard.SmartRuleVersion != 1 || !strings.Contains(bookmarkBoard.SmartRuleJSON, `"version":1`) || !strings.Contains(bookmarkBoard.SmartRuleJSON, `"field":"content_type"`) {
		t.Fatalf("bookmark legacy rule not upgraded to v1: version=%d json=%s", bookmarkBoard.SmartRuleVersion, bookmarkBoard.SmartRuleJSON)
	}
	if codeBoard.SmartRuleVersion != 1 || !strings.Contains(codeBoard.SmartRuleJSON, `"code"`) || !strings.Contains(codeBoard.SmartRuleJSON, `"color"`) {
		t.Fatalf("code/color legacy rule not upgraded to v1: version=%d json=%s", codeBoard.SmartRuleVersion, codeBoard.SmartRuleJSON)
	}

	// 3. 再次执行迁移应完全幂等且不报重复列错误。
	if err := RunMigrationsWithBackup(ctx, store.DB(), store.DBPath()); err != nil {
		t.Fatalf("idempotent migration failed: %v", err)
	}
}

/**
 * TestVaultRepositoryIsolationAndRecoveryOnce 验证 VaultRepository CRUD、加密记录明文清零与 FTS5 隔离、
 * ExcludeEncryptedLocked 搜索过滤及 MarkRecoveryKeyUsed 一次性原子消费。
 */
func TestVaultRepositoryIsolationAndRecoveryOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	board := &domain.Pinboard{
		Name:             "私密保险箱",
		ColorToken:       "amber",
		AutoApplyEnabled: true,
	}
	if err := store.Clips().CreatePinboard(ctx, board); err != nil {
		t.Fatalf("create pinboard: %v", err)
	}

	meta := &domain.EncryptedVaultMeta{
		PinboardID:           board.ID,
		KDFAlgorithm:         "argon2id",
		KDFSalt:              []byte("0123456789abcdef"),
		KDFMemoryKiB:         65536,
		KDFIterations:        3,
		KDFParallelism:       4,
		WrappedDEK:           []byte("wrapped-dek-bytes"),
		VerifierCiphertext:   []byte("verifier-bytes"),
		RecoveryKeyHash:      []byte("recovery-hash-32-bytes-placeholder"),
		RecoveryWrappedDEK:   []byte("recovery-wrapped-dek"),
		AutoLockAfterSeconds: 300,
	}
	if err := store.Vaults().CreateVault(ctx, meta); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	if meta.ID <= 0 {
		t.Fatalf("expected vault ID > 0")
	}

	// 确认对应 pinboard 自动绑定 vault_id、is_encrypted=true 且关闭自动归类。
	reloadedBoard, err := store.Clips().GetPinboard(ctx, board.ID)
	if err != nil {
		t.Fatalf("get pinboard: %v", err)
	}
	if !reloadedBoard.IsEncrypted || reloadedBoard.VaultID == nil || *reloadedBoard.VaultID != meta.ID || reloadedBoard.AutoApplyEnabled {
		t.Fatalf("pinboard vault binding invalid: %+v", reloadedBoard)
	}

	// 写入一条明文记录和一条加密记录。
	plainItem := &domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       "普通笔记",
		ContentText: "hello world normal note",
		ContentHash: "hash-normal-1",
	}
	if err := store.Clips().Create(ctx, plainItem); err != nil {
		t.Fatalf("create plain item: %v", err)
	}

	encItem := &domain.ClipItem{
		ContentType:      domain.ContentTypeText,
		Title:            "SHOULD_BE_STRIPPED_TITLE",
		ContentText:      "SHOULD_BE_STRIPPED_SECRET_PAYLOAD",
		RichHTML:         "<p>SHOULD_BE_STRIPPED_HTML</p>",
		OCRText:          "SHOULD_BE_STRIPPED_OCR",
		ContentHash:      "hash-enc-1",
		PinboardID:       &board.ID,
		IsEncrypted:      true,
		EncryptedPayload: []byte{1, 2, 3, 4, 5, 6, 7, 8},
	}
	if err := store.Vaults().SaveEncryptedClip(ctx, encItem); err != nil {
		t.Fatalf("save encrypted clip: %v", err)
	}

	// 校验数据库内加密记录明文列全空且 FTS5 无对应 rowid。
	fetched, err := store.Clips().GetByID(ctx, encItem.ID)
	if err != nil {
		t.Fatalf("get encrypted clip: %v", err)
	}
	if !fetched.IsEncrypted || fetched.Title != "" || fetched.ContentText != "" || fetched.RichHTML != "" || fetched.OCRText != "" {
		t.Fatalf("encrypted clip leaked plaintext columns: %+v", fetched)
	}
	var ftsCount int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM clip_items_fts WHERE rowid = ?`, encItem.ID).Scan(&ftsCount); err != nil {
		t.Fatalf("query fts count: %v", err)
	}
	if ftsCount != 0 {
		t.Fatalf("expected 0 fts rows for encrypted item, got %d", ftsCount)
	}

	// ExcludeEncryptedLocked=true 时主检索仅返回明文记录。
	res, err := store.Clips().Search(ctx, domain.SearchQuery{ExcludeEncryptedLocked: true})
	if err != nil {
		t.Fatalf("search exclude encrypted: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].ID != plainItem.ID {
		t.Fatalf("expected only plain item, got total=%d items=%+v", res.Total, res.Items)
	}

	// 拒绝直接明文修改加密条目标题与 OCR。
	if err := store.Clips().UpdateTitle(ctx, encItem.ID, "hijack"); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Fatalf("expected ErrEncryptedItemImmutable on UpdateTitle, got %v", err)
	}
	if err := store.Clips().UpdateOCRText(ctx, encItem.ID, "hijack"); !errors.Is(err, domain.ErrEncryptedItemImmutable) {
		t.Fatalf("expected ErrEncryptedItemImmutable on UpdateOCRText, got %v", err)
	}

	// 校验一次性恢复密钥消费原子性：首次成功，第二次返回 ErrRecoveryKeyUsed。
	now := time.Now().UTC()
	if err := store.Vaults().MarkRecoveryKeyUsed(ctx, meta.ID, now); err != nil {
		t.Fatalf("first MarkRecoveryKeyUsed failed: %v", err)
	}
	if err := store.Vaults().MarkRecoveryKeyUsed(ctx, meta.ID, now.Add(time.Second)); err != domain.ErrRecoveryKeyUsed {
		t.Fatalf("second MarkRecoveryKeyUsed expected ErrRecoveryKeyUsed, got %v", err)
	}
}
