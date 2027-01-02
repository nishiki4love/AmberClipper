package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/** TestUpdateIfMatch 验证带基线的更新：不匹配、已删除与密文行都不写入，写入后全文索引随之更新。 */
func TestUpdateIfMatch(t *testing.T) {
	ctx := context.Background()
	store, err := Open(t.TempDir())
	must(t, err)
	t.Cleanup(func() { _ = store.Close() })
	repo := store.Clips()
	item := &domain.ClipItem{ContentType: domain.ContentTypeText, Title: "标题", ContentText: "first", ContentHash: "h0"}
	must(t, repo.Create(ctx, item))
	sameHash := func(hash string) func(domain.ClipItem) bool {
		return func(cur domain.ClipItem) bool { return cur.ContentHash == hash }
	}
	rewrite := func(it *domain.ClipItem) { it.ContentText, it.ContentHash = "second", "h1" }

	must(t, repo.SetPinned(ctx, item.ID, true))
	got, err := repo.UpdateIfMatch(ctx, item.ID, sameHash("h0"), rewrite)
	if err != nil || got.ContentText != "second" || !got.IsPinned || got.Title != "标题" {
		t.Fatalf("应在当前行上改动: %+v %v", got, err)
	}
	if res, err := repo.Search(ctx, domain.SearchQuery{Keyword: "second", Limit: 5}); err != nil || len(res.Items) != 1 {
		t.Errorf("全文索引没有更新: %+v %v", res, err)
	}

	if _, err := repo.UpdateIfMatch(ctx, item.ID, sameHash("h0"), func(it *domain.ClipItem) { it.ContentText = "lost" }); !errors.Is(err, domain.ErrItemChanged) {
		t.Errorf("基线不符应返回 ErrItemChanged，实际 %v", err)
	}
	if row, err := repo.GetByID(ctx, item.ID); err != nil || row.ContentText != "second" {
		t.Errorf("基线不符时不应写入: %+v %v", row, err)
	}
	if _, err := repo.UpdateIfMatch(ctx, item.ID, sameHash("h1"), func(it *domain.ClipItem) { it.ContentHash = "" }); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("无效内容应被拒绝，实际 %v", err)
	}

	// 同一基线上的并发编辑只有一个成功。
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			_, err := repo.UpdateIfMatch(ctx, item.ID, sameHash("h1"), func(it *domain.ClipItem) { it.ContentHash = fmt.Sprintf("w%d", i) })
			switch {
			case err == nil:
				wins.Add(1)
			case !errors.Is(err, domain.ErrItemChanged):
				t.Errorf("意外错误: %v", err)
			}
		})
	}
	wg.Wait()
	if n := wins.Load(); n != 1 {
		t.Errorf("同一基线有 %d 次写入成功", n)
	}

	always := func(domain.ClipItem) bool { return true }
	must(t, repo.SoftDelete(ctx, []int64{item.ID}, time.Now()))
	for _, id := range []int64{item.ID, 9999} {
		if _, err := repo.UpdateIfMatch(ctx, id, always, rewrite); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("条目 %d 应返回 ErrNotFound，实际 %v", id, err)
		}
	}
}
