package storage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestBulkWrite10kCost 记录 10,000 条批量写入、逐条更新与全表软删除的耗时，用于对照同步触发器的写入开销。
 * 三步各约 0.3 至 0.5 秒，上限留出约六倍余量，足以发现触发器退化为逐行扫描。
 * 竞态检测器下耗时没有性能含义，只用较小的规模核对功能与查询计划。
 */
func TestBulkWrite10kCost(t *testing.T) {
	ctx := context.Background()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	base := time.Now().UTC().Add(-time.Hour)
	total, recopies := 10000, 1000
	if raceEnabled {
		total, recopies = 1000, 200
	}
	items := make([]*domain.ClipItem, total)
	for i := range items {
		text := fmt.Sprintf("第 %d 条记录 release checklist token%d 用于批量写入", i, i*7919)
		items[i] = &domain.ClipItem{
			ContentType: domain.ContentTypeText, Title: text, ContentText: text,
			ContentHash: fmt.Sprintf("bulk-%d", i), SourceApp: "Notes", SourceBundleID: "com.apple.Notes",
			CreatedAt: base.Add(time.Duration(i) * time.Millisecond),
		}
	}
	start := time.Now()
	if err := store.Clips().CreateBatch(ctx, items); err != nil {
		t.Fatalf("batch: %v", err)
	}
	insert := time.Since(start)

	start = time.Now()
	for _, it := range items[:recopies] {
		dup := *it
		dup.LastCopiedAt = base.Add(2 * time.Hour)
		if _, err := store.Clips().UpsertByHash(ctx, &dup); err != nil {
			t.Fatalf("recopy: %v", err)
		}
	}
	recopy := time.Since(start)

	start = time.Now()
	if n, err := store.Clips().ClearUnpinned(ctx, time.Now()); err != nil || n != len(items) {
		t.Fatalf("clear: n=%d err=%v", n, err)
	}
	cleared := time.Since(start)
	t.Logf("[%d 条写入] 批量新增=%v 重复复制 %d 次=%v 全部软删除=%v", total, insert, recopies, recopy, cleared)
	if limit := 3 * time.Second; !raceEnabled && max(insert, recopy, cleared) > limit {
		t.Fatalf("单步耗时超出上限 %v", limit)
	}
	for name, query := range map[string]string{
		"去重":   selectClipByHash,
		"同步合并": selectSyncClipByHash,
	} {
		var id, parent, unused int
		var detail string
		if err := store.DB().QueryRow(`EXPLAIN QUERY PLAN `+query, "bulk-1").Scan(&id, &parent, &unused, &detail); err != nil ||
			!strings.Contains(detail, "idx_clip_items_hash (content_hash=?") {
			t.Errorf("%s查询应按哈希索引定位: %q err=%v", name, detail, err)
		}
	}
}
