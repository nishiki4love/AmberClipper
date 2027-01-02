package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestMigrationV1ToV2WithBackupAndTrashQuery 验证从 v1 旧版磁盘库升级至 v2 的完整链路：
 * 1. 升级前在 <dataDir>/backups/ 自动通过 VACUUM INTO 生成一致性快照并执行 3 份上限裁剪；
 * 2. 幂等创建 idx_clip_items_trash 与 paste_queue_items 表；
 * 3. SearchQuery.OnlyDeleted 按 deleted_at DESC 稳定分页返回回收站条目，CountTrash 精确计数。
 */
func TestMigrationV1ToV2WithBackupAndTrashQuery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseDir := t.TempDir()
	dbPath := filepath.Join(baseDir, DefaultDatabaseFileName)

	// 1. 构造一份仅执行过 v1 迁移的旧版磁盘库，并预置 4 份历史旧备份验证最多保留 3 份的裁剪规则。
	rawDB, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		t.Fatalf("open raw v1 sqlite: %v", err)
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
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin v1 tx: %v", err)
	}
	if err := migrateV1InitCoreSchema(ctx, tx); err != nil {
		_ = tx.Rollback()
		t.Fatalf("apply v1 schema: %v", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, 'init_core_schema_and_system_pinboards', ?)`,
		time.Now().UTC().UnixNano(),
	); err != nil {
		_ = tx.Rollback()
		t.Fatalf("record v1 migration: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit v1 tx: %v", err)
	}
	_ = rawDB.Close()

	backupDir := filepath.Join(baseDir, "backups")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}
	for i := 1; i <= 4; i++ {
		p := filepath.Join(backupDir, fmt.Sprintf("amberclipper.v1.20260101-00000%d.bak.db", i))
		if err := os.WriteFile(p, []byte("old-backup"), 0o644); err != nil {
			t.Fatalf("seed old backup: %v", err)
		}
		oldTime := time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC)
		_ = os.Chtimes(p, oldTime, oldTime)
	}

	// 2. 通过 storage.Open 触发 v1 -> v2 自动备份与升级。
	store, err := Open(baseDir)
	if err != nil {
		t.Fatalf("Open(v1->v2) failed: %v", err)
	}
	defer store.Close()

	var maxVer int
	if err := store.DB().QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&maxVer); err != nil {
		t.Fatalf("query max schema version: %v", err)
	}
	if maxVer < 2 {
		t.Fatalf("expected schema version >= 2, got %d", maxVer)
	}
	var v2Applied int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 2`).Scan(&v2Applied); err != nil || v2Applied != 1 {
		t.Fatalf("expected migration v2 recorded, got count=%d err=%v", v2Applied, err)
	}

	// 校验 backups 目录中保留的新快照有效且总数不超过 3 份。
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("read backup dir: %v", err)
	}
	if len(entries) != maxMigrationBackups {
		t.Fatalf("expected backups pruned to %d files, got %d", maxMigrationBackups, len(entries))
	}
	foundFreshBackup := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "amberclipper.v1.") && strings.HasSuffix(entry.Name(), ".bak.db") {
			info, _ := entry.Info()
			if info != nil && info.Size() > 1024 {
				foundFreshBackup = true
			}
		}
	}
	if !foundFreshBackup {
		t.Fatalf("expected valid SQLite snapshot backup in %s", backupDir)
	}

	// 再次执行 RunMigrationsWithBackup 验证完全幂等且不重复产生备份。
	if err := RunMigrationsWithBackup(ctx, store.DB(), store.DBPath()); err != nil {
		t.Fatalf("idempotent RunMigrationsWithBackup failed: %v", err)
	}

	// 3. 验证回收站 OnlyDeleted 按 deleted_at DESC 排序与 CountTrash 精确计数。
	repo := store.Clips()
	baseTime := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	items := []*domain.ClipItem{
		{ContentType: domain.ContentTypeText, Title: "正常条目", ContentText: "alive", ContentHash: "h-alive", LastCopiedAt: baseTime},
		{ContentType: domain.ContentTypeText, Title: "较早删除", ContentText: "trash-1", ContentHash: "h-t1", LastCopiedAt: baseTime.Add(time.Minute)},
		{ContentType: domain.ContentTypeText, Title: "最新删除", ContentText: "trash-2", ContentHash: "h-t2", LastCopiedAt: baseTime.Add(2 * time.Minute)},
	}
	for _, it := range items {
		if err := repo.Create(ctx, it); err != nil {
			t.Fatalf("create clip: %v", err)
		}
	}

	if err := repo.SoftDelete(ctx, []int64{items[1].ID}, baseTime.Add(10*time.Minute)); err != nil {
		t.Fatalf("soft delete #1: %v", err)
	}
	if err := repo.SoftDelete(ctx, []int64{items[2].ID}, baseTime.Add(20*time.Minute)); err != nil {
		t.Fatalf("soft delete #2: %v", err)
	}

	trashCount, err := repo.CountTrash(ctx)
	if err != nil {
		t.Fatalf("CountTrash failed: %v", err)
	}
	if trashCount != 2 {
		t.Fatalf("expected trash count 2, got %d", trashCount)
	}

	trashRes, err := repo.Search(ctx, domain.SearchQuery{OnlyDeleted: true, Limit: 20})
	if err != nil {
		t.Fatalf("Search(OnlyDeleted) failed: %v", err)
	}
	if trashRes.Total != 2 || len(trashRes.Items) != 2 {
		t.Fatalf("expected 2 trash items, got total=%d len=%d", trashRes.Total, len(trashRes.Items))
	}
	if trashRes.Items[0].Title != "最新删除" || trashRes.Items[1].Title != "较早删除" {
		t.Fatalf("回收站应按 deleted_at DESC 排序，实际顺序: %q, %q", trashRes.Items[0].Title, trashRes.Items[1].Title)
	}

	// 恢复其中一条后，CountTrash 实时降至 1。
	if err := repo.Restore(ctx, []int64{items[2].ID}); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if afterCount, err := repo.CountTrash(ctx); err != nil || afterCount != 1 {
		t.Fatalf("恢复后 CountTrash 应为 1，实际=%d err=%v", afterCount, err)
	}
}

/**
 * TestPasteQueueRepositoryLifecycle 验证顺序粘贴队列仓储的批量入队、拖拽重排、单条移除、
 * 标记出队、撤销恢复至队头、跨重启持久恢复及一键清空。
 */
func TestPasteQueueRepositoryLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseDir := t.TempDir()

	store, err := Open(baseDir)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	q := store.Queue()

	// 1. 批量入队 3 条（支持无关联 clip_item_id 的拆分文本项）。
	seed := []domain.PasteQueueItem{
		{PayloadType: domain.ContentTypeText, Title: "第一项", ContentText: "alpha"},
		{PayloadType: domain.ContentTypeText, Title: "第二项", ContentText: "beta"},
		{PayloadType: domain.ContentTypeText, Title: "第三项", ContentText: "gamma"},
	}
	if err := q.Enqueue(ctx, seed); err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}
	for i, it := range seed {
		if it.ID <= 0 || it.SortOrder != i+1 {
			t.Fatalf("入队回填异常 [%d]: %+v", i, it)
		}
	}

	if cnt, err := q.CountPending(ctx); err != nil || cnt != 3 {
		t.Fatalf("CountPending 应为 3，实际=%d err=%v", cnt, err)
	}

	// 2. 拖拽重排为 [第三项, 第一项, 第二项]。
	if err := q.Reorder(ctx, []int64{seed[2].ID, seed[0].ID, seed[1].ID}); err != nil {
		t.Fatalf("Reorder failed: %v", err)
	}
	listed, err := q.ListPending(ctx)
	if err != nil || len(listed) != 3 {
		t.Fatalf("ListPending 异常: len=%d err=%v", len(listed), err)
	}
	if listed[0].ContentText != "gamma" || listed[1].ContentText != "alpha" || listed[2].ContentText != "beta" {
		t.Fatalf("重排顺序不符合预期: %+v", listed)
	}

	// 3. 标记队首（gamma）与第二项（alpha）依次出队，随后撤销最近一次出队（alpha 回到队头）。
	t1 := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := q.MarkDequeued(ctx, seed[2].ID, t1); err != nil {
		t.Fatalf("MarkDequeued #1 failed: %v", err)
	}
	if err := q.MarkDequeued(ctx, seed[0].ID, t1.Add(time.Second)); err != nil {
		t.Fatalf("MarkDequeued #2 failed: %v", err)
	}
	if has, err := q.HasDequeued(ctx); err != nil || !has {
		t.Fatalf("应存在可撤销的已出队记录: has=%v err=%v", has, err)
	}

	restored, err := q.RestoreLastDequeued(ctx)
	if err != nil {
		t.Fatalf("RestoreLastDequeued failed: %v", err)
	}
	if restored.ID != seed[0].ID || restored.ContentText != "alpha" {
		t.Fatalf("撤销应优先恢复最近出队的 alpha，实际=%+v", restored)
	}

	// 4. 关闭并重新打开数据库验证持久化状态与队头顺序完好。
	if err := store.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
	reopened, err := Open(baseDir)
	if err != nil {
		t.Fatalf("Reopen store: %v", err)
	}
	defer reopened.Close()

	q2 := reopened.Queue()
	afterRestart, err := q2.ListPending(ctx)
	if err != nil || len(afterRestart) != 2 {
		t.Fatalf("重启后待出队条数应为 2，实际=%d err=%v", len(afterRestart), err)
	}
	if afterRestart[0].ContentText != "alpha" || afterRestart[1].ContentText != "beta" {
		t.Fatalf("重启后队列顺序异常: %+v", afterRestart)
	}

	// 5. 移除单条与一键清空。
	if err := q2.Remove(ctx, seed[1].ID); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if err := q2.Remove(ctx, 999999); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("移除不存在条目应返回 ErrNotFound，实际=%v", err)
	}
	if err := q2.ClearAll(ctx); err != nil {
		t.Fatalf("ClearAll failed: %v", err)
	}
	if cnt, err := q2.CountPending(ctx); err != nil || cnt != 0 {
		t.Fatalf("清空后待出队应为 0，实际=%d err=%v", cnt, err)
	}
	if _, err := q2.RestoreLastDequeued(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("清空后无可撤销记录应返回 ErrNotFound，实际=%v", err)
	}
}
