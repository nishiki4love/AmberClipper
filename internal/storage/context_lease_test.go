package storage

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestFindNearbyContext 验证同应用、时间窗口、排序与隐私排除，并用查询计划确认命中索引。
 */
func TestFindNearbyContext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	add := func(text string, offset time.Duration, mutate func(*domain.ClipItem)) *domain.ClipItem {
		t.Helper()
		it := testText(text)
		it.SourceApp, it.SourceBundleID = "Safari", "com.apple.Safari"
		it.CreatedAt = base.Add(offset)
		if mutate != nil {
			mutate(it)
		}
		must(t, repo.Create(ctx, it))
		return it
	}
	// 截图的来源是本应用自身，所在应用单独记录。
	shot := add("shot", 0, func(it *domain.ClipItem) {
		it.SourceApp, it.SourceBundleID = domain.SelfAppName, domain.SelfBundleID
		it.SourceType = domain.SourceTypeLocalScreenshot
		it.ContextApp, it.ContextBundleID = "Safari", "com.apple.Safari"
	})
	edge := add("edge", 2*time.Minute, nil)
	near := add("near", -10*time.Second, nil)
	mid := add("mid", 40*time.Second, nil)
	add("outside", 2*time.Minute+time.Second, nil)
	add("other app", time.Second, func(it *domain.ClipItem) { it.SourceApp, it.SourceBundleID = "Notes", "com.apple.Notes" })
	add("secret", time.Second, func(it *domain.ClipItem) { it.IsSecret = true })
	trashed := add("trashed", time.Second, nil)
	must(t, repo.SoftDelete(ctx, []int64{trashed.ID}, base))
	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, add("sealed", time.Second, nil))
	// 事后再次复制会刷新最近复制时间，不应让它脱离原来的上下文。
	again := *near
	again.LastCopiedAt = base.Add(48 * time.Hour)
	if _, err := repo.UpsertByHash(ctx, &again); err != nil {
		t.Fatal(err)
	}

	find := func(item domain.ClipItem, window time.Duration, limit int) []int64 {
		t.Helper()
		items, err := repo.FindNearbyContext(ctx, item, window, limit)
		must(t, err)
		ids := []int64{}
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	if got, want := find(*shot, 2*time.Minute, 10), []int64{near.ID, mid.ID, edge.ID}; !slices.Equal(got, want) {
		t.Errorf("邻近记录 = %v，期望 %v", got, want)
	}
	if got := find(*shot, 2*time.Minute, 2); !slices.Equal(got, []int64{near.ID, mid.ID}) {
		t.Errorf("条数上限应保留最接近的记录: %v", got)
	}
	if got := find(*shot, 15*time.Second, 10); !slices.Equal(got, []int64{near.ID}) {
		t.Errorf("窗口收窄: %v", got)
	}
	if got := find(*near, 2*time.Minute, 10); !slices.Contains(got, shot.ID) {
		t.Errorf("从文本应能找到同应用的截图: %v", got)
	}

	unknown := *shot
	unknown.ContextApp, unknown.ContextBundleID = "", ""
	hidden := *near
	hidden.IsSecret = true
	for name, it := range map[string]domain.ClipItem{"来源未知": unknown, "敏感": hidden, "空条目": {}} {
		if got := find(it, 0, 0); got == nil || len(got) != 0 {
			t.Errorf("%s 应返回空列表: %v", name, got)
		}
	}

	byName := *near
	byName.SourceBundleID, byName.ContextBundleID = "", ""
	for index, it := range map[string]domain.ClipItem{"idx_clip_items_context_bundle": *shot, "idx_clip_items_context_app": byName} {
		query, key := nearbyContextQuery(it)
		rows, err := store.DB().Query(`EXPLAIN QUERY PLAN `+query, key, 0, 1, 0, 0, 5)
		must(t, err)
		var plan strings.Builder
		for rows.Next() {
			var id, parent, unused int
			var detail string
			must(t, rows.Scan(&id, &parent, &unused, &detail))
			plan.WriteString(detail + "\n")
		}
		rows.Close()
		if !strings.Contains(plan.String(), "SEARCH clip_items USING INDEX "+index) || strings.Contains(plan.String(), "SCAN") {
			t.Errorf("查询应命中 %s:\n%s", index, plan.String())
		}
	}
	if got := find(byName, 2*time.Minute, 10); !slices.Contains(got, mid.ID) {
		t.Errorf("没有 Bundle ID 时应按名称关联: %v", got)
	}
}

/**
 * TestContextSurvivesUpdatesAndSealing 验证旧快照更新不会抹掉上下文，密文行不保留上下文。
 */
func TestContextSurvivesUpdatesAndSealing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	it := testText("context")
	it.SourceType = domain.SourceTypeLocalScreenshot
	it.SourceApp, it.ContextApp, it.ContextBundleID = domain.SelfAppName, "Figma", "com.figma.Desktop"
	must(t, repo.Create(ctx, it))
	stale := *it
	stale.ContextApp, stale.ContextBundleID, stale.Title = "", "", "改名"
	must(t, repo.Update(ctx, &stale))
	if got, err := repo.GetByID(ctx, it.ID); err != nil || got.ContextBundleID != "com.figma.Desktop" {
		t.Errorf("上下文丢失: %+v err=%v", got, err)
	}
	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, &stale)
	if got, err := repo.GetByID(ctx, it.ID); err != nil || got.ContextApp != "" || got.ContextBundleID != "" {
		t.Errorf("密文行不应保留上下文: %+v err=%v", got, err)
	}
}

/**
 * TestSavedImageSurvivesCleanupUntilCommit 复现「命中已有文件、尚未入库时旧条目被清理」：
 * 新条目入库后图片必须仍在；从未入库的占用到期后可以回收。
 */
func TestSavedImageSurvivesCleanupUntilCommit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	old := testImage(t, store, 41)
	must(t, repo.Create(ctx, old))

	fresh := testImage(t, store, 41)
	if fresh.MediaOriginalPath != old.MediaOriginalPath {
		t.Fatalf("前置条件不成立：同一图片应命中去重文件")
	}
	if _, err := repo.HardDelete(ctx, []int64{old.ID}); err != nil {
		t.Fatal(err)
	}
	if !fileExists(fresh.MediaOriginalPath) || !fileExists(fresh.MediaThumbPath) {
		t.Fatalf("尚未入库的图片被历史清理删除")
	}
	must(t, repo.Create(ctx, fresh))
	must(t, store.Vaults().PurgePlaintextResidue(ctx))
	if !fileExists(fresh.MediaOriginalPath) {
		t.Fatalf("入库后的图片不应被后续清理删除")
	}
	// 入库后占用结束，之后的删除立即生效。
	if _, err := repo.HardDelete(ctx, []int64{fresh.ID}); err != nil {
		t.Fatal(err)
	}
	if fileExists(fresh.MediaOriginalPath) {
		t.Errorf("占用结束后应能正常删除")
	}

	// 采集方按哈希命中后会直接沿用路径，同样需要占用。
	source := testImage(t, store, 42)
	must(t, repo.Create(ctx, source))
	hit, err := repo.FindByHash(ctx, source.ContentHash)
	must(t, err)
	if _, err := repo.HardDelete(ctx, []int64{source.ID}); err != nil {
		t.Fatal(err)
	}
	reuse := *hit
	reuse.ID = 0
	if _, err := repo.UpsertByHash(ctx, &reuse); err != nil || !fileExists(reuse.MediaOriginalPath) {
		t.Errorf("沿用命中路径的新条目不应指向已删除的图片: %v", err)
	}
	must(t, os.Remove(reuse.MediaOriginalPath))
	if _, err := repo.FindByHash(ctx, source.ContentHash); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("图片文件缺失时应视为未命中，以便重新落盘: %v", err)
	}

	// 落盘后调用方没有入库：占用到期前保留，到期后由登记的清理回收。
	kept := testImage(t, store, 43)
	must(t, repo.Create(ctx, kept))
	abandoned := testImage(t, store, 43)
	if _, err := repo.HardDelete(ctx, []int64{kept.ID}); err != nil {
		t.Fatal(err)
	}
	must(t, store.Vaults().PurgePlaintextResidue(ctx))
	if !fileExists(abandoned.MediaOriginalPath) {
		t.Errorf("占用未到期不应删除")
	}
	store.clips.janitor.nowFn = func() time.Time { return time.Now().Add(mediaLeaseTTL + time.Second) }
	must(t, store.Vaults().PurgePlaintextResidue(ctx))
	if fileExists(abandoned.MediaOriginalPath) {
		t.Errorf("占用到期后应回收没有入库的图片")
	}
}

/**
 * TestSaveImageRacesWithCleanup 让同一图片反复落盘入库与删除并发执行，任何时刻可见的条目都必须有对应文件。
 */
func TestSaveImageRacesWithCleanup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 40 {
				it := testImage(t, store, 50)
				if err := repo.Create(ctx, it); err != nil {
					t.Errorf("create: %v", err)
					return
				}
				if !fileExists(it.MediaOriginalPath) || !fileExists(it.MediaThumbPath) {
					t.Errorf("条目 %d 入库后图片已不存在", it.ID)
				}
				if _, err := repo.HardDelete(ctx, []int64{it.ID}); err != nil {
					t.Errorf("delete: %v", err)
				}
			}
		})
	}
	wg.Wait()
}

/**
 * TestUpdateOCRTextIfHash 验证识别期间图片已被替换时，旧结果不会写回。
 */
func TestUpdateOCRTextIfHash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	it := testImage(t, store, 44)
	must(t, repo.Create(ctx, it))
	before := it.ContentHash
	must(t, repo.UpdateOCRTextIfHash(ctx, it.ID, before, "first"))
	it.ContentHash, it.OCRText = "replaced", ""
	must(t, repo.Update(ctx, it))
	if err := repo.UpdateOCRTextIfHash(ctx, it.ID, before, "stale words"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("内容已变化时应拒绝: %v", err)
	}
	if got, err := repo.GetByID(ctx, it.ID); err != nil || got.OCRText != "" {
		t.Errorf("旧识别文本被写回: %q err=%v", got.OCRText, err)
	}
}
