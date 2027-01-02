package storage

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * filesWith 返回数据目录中仍含有 needle 的文件（相对路径）。
 */
func filesWith(t *testing.T, dir, needle string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && bytes.Contains(bytes.ToLower(raw), []byte(strings.ToLower(needle))) {
			hits = append(hits, strings.TrimPrefix(path, dir))
		}
		return err
	})
	if err != nil {
		t.Fatalf("scan data dir: %v", err)
	}
	return hits
}

/**
 * downgradeToV3 移除 v4 与 v5 增加的全部结构，得到与上一版本一致的真实 v3 资料库。
 */
func downgradeToV3(t *testing.T, store *Store) {
	t.Helper()
	// 触发器与索引引用了待删除的列，必须最先移除。
	drops, err := queryStrings(context.Background(), store.DB(), `
		SELECT 'DROP ' || type || ' ' || name FROM sqlite_master
		WHERE (type = 'trigger' AND name LIKE 'trg_sync_%')
		   OR (type = 'index' AND (name LIKE 'idx%sync%' OR name LIKE 'idx_clip_items_context_%'))`)
	if err != nil {
		t.Fatalf("list v4 objects: %v", err)
	}
	for _, table := range []string{"clip_items", "pinboards"} {
		for _, column := range []string{"sync_uuid", "sync_version", "sync_updated_at", "sync_origin_device", "sync_dirty"} {
			drops = append(drops, `ALTER TABLE `+table+` DROP COLUMN `+column)
		}
	}
	drops = append(drops,
		`ALTER TABLE clip_items DROP COLUMN context_app`,
		`ALTER TABLE clip_items DROP COLUMN context_bundle_id`,
		`DROP TABLE sync_state`, `DROP TABLE sync_peers`, `DROP TABLE sync_tombstones`, `DROP TABLE sync_conflicts`,
		`DROP TABLE vault_consumed_recovery_keys`, `DROP TABLE storage_migrations_log`,
		`DELETE FROM schema_migrations WHERE version > 3`,
	)
	for _, stmt := range drops {
		if _, err := store.DB().Exec(stmt); err != nil {
			t.Fatalf("downgrade %q: %v", stmt, err)
		}
	}
}

/**
 * downgradeToV2 把资料库结构退回 v2，用于让下一次 Open 走真实的升级与备份流程。
 */
func downgradeToV2(t *testing.T, store *Store) {
	t.Helper()
	downgradeToV3(t, store)
	for _, stmt := range []string{
		`DROP INDEX idx_clip_items_encrypted_board`,
		`ALTER TABLE clip_items DROP COLUMN is_encrypted`,
		`ALTER TABLE clip_items DROP COLUMN encrypted_payload`,
		`ALTER TABLE clip_items DROP COLUMN media_encrypted`,
		`ALTER TABLE pinboards DROP COLUMN smart_rule_version`,
		`ALTER TABLE pinboards DROP COLUMN auto_apply_enabled`,
		`ALTER TABLE pinboards DROP COLUMN vault_id`,
		`DROP TABLE encrypted_vaults`,
		`DROP TABLE maintenance_journal`,
		`DELETE FROM schema_migrations WHERE version = 3`,
	} {
		if _, err := store.DB().Exec(stmt); err != nil {
			t.Fatalf("downgrade %q: %v", stmt, err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func testText(text string) *domain.ClipItem {
	return &domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       text + " title",
		ContentText: text,
		OCRText:     text + " ocr",
		ContentHash: domain.ComputeContentHash(domain.ContentTypeText, text, "", nil, nil),
	}
}

func testImage(t *testing.T, store *Store, shade uint8) *domain.ClipItem {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	img.SetGray(1, 1, color.Gray{Y: shade})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode: %v", err)
	}
	saved, err := store.Media().SaveImage(buf.Bytes())
	if err != nil {
		t.Fatalf("save image: %v", err)
	}
	return &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "图",
		ContentHash:       saved.ContentHash,
		MediaOriginalPath: saved.OriginalPath,
		MediaThumbPath:    saved.ThumbPath,
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

/**
 * sealWithPlaceholder 以占位密文完成一次移入，仓储层不关心密文内容。
 */
func sealWithPlaceholder(t *testing.T, store *Store, boardID int64, item *domain.ClipItem) {
	t.Helper()
	item.PinboardID = &boardID
	item.EncryptedPayload = []byte{1, 2, 3}
	item.ContentHash = domain.EncryptedContentHashPrefix + "x"
	if err := store.Vaults().SaveEncryptedClip(context.Background(), item); err != nil {
		t.Fatalf("seal: %v", err)
	}
}

/**
 * TestUpgradeBackupForgetsSealedContent 验证升级备份不会成为私密内容的明文副本：
 * 敏感凭证从不进入备份；条目移入私密分组后，备份里的同一条目与同内容的其他记录一并移除，其余历史仍可回溯。
 */
func TestUpgradeBackupForgetsSealedContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	moved, twin, keep := testText("BACKUPLEAK7731"), testText("TWINLEAK8842"), testText("KEEPSAFE9953")
	secret := testText("SECRETLEAK1164")
	expires := time.Now().Add(time.Hour)
	secret.IsSecret, secret.ExpiresAt = true, &expires
	for _, it := range []*domain.ClipItem{moved, twin, keep, secret} {
		if err := store.Clips().Create(ctx, it); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if err := store.Queue().Enqueue(ctx, []domain.PasteQueueItem{{ClipItemID: &moved.ID, ContentText: moved.ContentText}}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	downgradeToV2(t, store)

	if store, err = Open(dir); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer store.Close()
	inBackup := func(needle string) bool { return len(filesWith(t, filepath.Join(dir, "backups"), needle)) > 0 }
	if !inBackup("BACKUPLEAK7731") || !inBackup("KEEPSAFE9953") {
		t.Fatalf("升级后备份应包含完整历史")
	}
	if inBackup("SECRETLEAK1164") {
		t.Fatalf("敏感凭证不应写入升级备份")
	}

	// 升级后删除旧行再复制同一内容，主键已经变化，只能依靠内容哈希找到备份里的旧副本。
	if _, err := store.Clips().HardDelete(ctx, []int64{twin.ID}); err != nil {
		t.Fatalf("hard delete: %v", err)
	}
	again := testText("TWINLEAK8842")
	if err := store.Clips().Create(ctx, again); err != nil {
		t.Fatalf("create again: %v", err)
	}
	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, moved)
	sealWithPlaceholder(t, store, board.ID, again)

	for _, needle := range []string{"BACKUPLEAK7731", "TWINLEAK8842"} {
		if hits := filesWith(t, dir, needle); len(hits) != 0 {
			t.Errorf("移入私密分组后 %s 仍以明文保存在 %v", needle, hits)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("备份应保留且不留临时文件: %v err=%v", entries, err)
	}
	backup, err := sql.Open("sqlite", filepath.Join(dir, "backups", entries[0].Name()))
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer backup.Close()
	var text, check string
	if err := backup.QueryRow(`SELECT content_text FROM clip_items`).Scan(&text); err != nil || text != "KEEPSAFE9953" {
		t.Fatalf("备份应只剩未移入的历史: %q err=%v", text, err)
	}
	if err := backup.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Fatalf("清理后备份应保持完整: %q err=%v", check, err)
	}
}

/**
 * TestCrashAfterSealIsCleanedOnReopen 验证移入事务提交后立即退出时，重新打开资料库会补做全部清理。
 */
func TestCrashAfterSealIsCleanedOnReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	item, other := testImage(t, store, 90), testImage(t, store, 91)
	item.OCRText = "CRASHLEAK5512"
	for _, it := range []*domain.ClipItem{item, other} {
		if err := store.Clips().Create(ctx, it); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	original, thumb := item.MediaOriginalPath, item.MediaThumbPath
	board, _ := newGuardVault(t, store, "私密")
	item.PinboardID = &board.ID
	item.ContentHash = domain.EncryptedContentHashPrefix + "x"
	if _, err := store.Vaults().SealClip(ctx, item, func(int64) error {
		item.EncryptedPayload = []byte{1}
		item.MediaOriginalPath, item.MediaThumbPath, item.MediaEncrypted = "", "", true
		return nil
	}); err != nil {
		t.Fatalf("seal: %v", err)
	}
	// 解密写出一半时崩溃留下的明文临时文件，以及已登记但尚未提交引用的还原文件。
	temp := filepath.Join(store.Media().OriginalsDir(), ".tmp-123")
	restored := filepath.Join(store.Media().OriginalsDir(), "restored.png")
	if _, err := store.Vaults().ReserveMedia(ctx, []string{restored}); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	for _, p := range []string{temp, restored} {
		if err := os.WriteFile(p, []byte("plain"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	_ = store.Close()

	if store, err = Open(dir); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer store.Close()
	if err := store.ResidueRecoveryError(); err != nil {
		t.Fatalf("补清失败: %v", err)
	}
	for _, p := range []string{original, thumb, temp, restored} {
		if fileExists(p) {
			t.Errorf("重启后明文文件仍存在: %s", filepath.Base(p))
		}
	}
	if !fileExists(other.MediaOriginalPath) || !fileExists(other.MediaThumbPath) {
		t.Errorf("仍被引用的图片不应删除")
	}
	if hits := filesWith(t, dir, "CRASHLEAK5512"); len(hits) != 0 {
		t.Errorf("重启后数据库仍含旧明文: %v", hits)
	}
}

/**
 * TestReplacedMediaIsRemoved 验证图片行改指新文件后旧文件被删除，共享文件与队列引用除外；
 * 落库失败时新写的文件可以撤回。
 */
func TestReplacedMediaIsRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	repo := store.Clips()
	swap := func(item *domain.ClipItem, next *domain.ClipItem) {
		t.Helper()
		item.MediaOriginalPath, item.MediaThumbPath, item.ContentHash = next.MediaOriginalPath, next.MediaThumbPath, next.ContentHash
		if err := repo.Update(ctx, item); err != nil {
			t.Fatalf("update: %v", err)
		}
	}

	item := testImage(t, store, 10)
	if err := repo.Create(ctx, item); err != nil {
		t.Fatalf("create: %v", err)
	}
	first, second := *item, testImage(t, store, 11)
	swap(item, second)
	if fileExists(first.MediaOriginalPath) || fileExists(first.MediaThumbPath) {
		t.Errorf("覆盖后旧原图或旧缩略图仍存在")
	}
	if !fileExists(second.MediaOriginalPath) {
		t.Errorf("新图不应删除")
	}

	shared := *second
	shared.ID = 0
	if err := repo.Create(ctx, &shared); err != nil {
		t.Fatalf("create shared: %v", err)
	}
	third := testImage(t, store, 12)
	swap(item, third)
	if !fileExists(second.MediaOriginalPath) {
		t.Errorf("仍被另一条历史引用的图片不应删除")
	}

	if err := store.Queue().Enqueue(ctx, []domain.PasteQueueItem{{PayloadType: domain.ContentTypeImage, MediaPath: third.MediaOriginalPath}}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	swap(item, testImage(t, store, 13))
	if !fileExists(third.MediaOriginalPath) {
		t.Errorf("仍在顺序队列中的图片不应删除")
	}
	if err := store.Queue().ClearAll(ctx); err != nil {
		t.Fatalf("clear queue: %v", err)
	}
	if err := store.Vaults().PurgePlaintextResidue(ctx); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if fileExists(third.MediaOriginalPath) {
		t.Errorf("队列释放后，被替换的旧图应随下一次清理删除")
	}

	orphan := testImage(t, store, 14)
	if err := repo.DiscardMedia(ctx, orphan.MediaOriginalPath, orphan.MediaThumbPath, item.MediaOriginalPath); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if fileExists(orphan.MediaOriginalPath) || fileExists(orphan.MediaThumbPath) || !fileExists(item.MediaOriginalPath) {
		t.Errorf("撤回只应删除未入库的文件")
	}
}

/**
 * TestLegacyOrphanSweep 验证旧版本遗留的无引用图片只清理一次；资料库为空时不删除任何图片。
 */
func TestLegacyOrphanSweep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	kept, orphan := testImage(t, store, 20), testImage(t, store, 21)
	if err := store.Clips().Create(ctx, kept); err != nil {
		t.Fatalf("create: %v", err)
	}
	foreign := filepath.Join(store.Media().OriginalsDir(), "my-photo.png")
	if err := os.WriteFile(foreign, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	downgradeToV2(t, store)
	if store, err = Open(dir); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if fileExists(orphan.MediaOriginalPath) || fileExists(orphan.MediaThumbPath) {
		t.Errorf("升级后旧版本遗留的孤儿原图仍存在")
	}
	if !fileExists(kept.MediaOriginalPath) || !fileExists(foreign) {
		t.Errorf("被引用的图片与非本应用命名的文件不应删除")
	}
	_ = store.Close()

	// 数据库丢失后重新创建：媒体目录是用户找回图片的唯一来源。
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(dir, DefaultDatabaseFileName+suffix))
	}
	for range 2 {
		if store, err = Open(dir); err != nil {
			t.Fatalf("reopen: %v", err)
		}
		if err := store.Clips().Create(ctx, testText(time.Now().String())); err != nil {
			t.Fatalf("create: %v", err)
		}
		_ = store.Close()
	}
	if !fileExists(kept.MediaOriginalPath) {
		t.Errorf("数据库丢失后不应清空媒体目录")
	}
}

/**
 * openRaw 绕过资料库直接打开一个 SQLite 文件。
 */
func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	db.SetMaxOpenConns(1)
	return db
}
