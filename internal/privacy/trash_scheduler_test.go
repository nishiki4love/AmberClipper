package privacy

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
)

/**
 * fakeTrashPurger 模拟本地仓储的 24 小时回收站软删除与过期物理清理行为。
 */
type fakeTrashPurger struct {
	mu          sync.Mutex
	items       []domain.ClipItem
	purgeCalls  int
	injectedErr error
}

func (f *fakeTrashPurger) PurgeExpiredTrash(_ context.Context, cutoff time.Time) (domain.CleanupResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purgeCalls++
	if f.injectedErr != nil {
		return domain.CleanupResult{}, f.injectedErr
	}
	var kept []domain.ClipItem
	var res domain.CleanupResult
	for _, it := range f.items {
		if it.DeletedAt != nil && !it.DeletedAt.After(cutoff) {
			res.DeletedIDs = append(res.DeletedIDs, it.ID)
			if it.MediaOriginalPath != "" {
				res.RemovedMediaPaths = append(res.RemovedMediaPaths, it.MediaOriginalPath)
			}
			res.Count++
		} else {
			kept = append(kept, it)
		}
	}
	f.items = kept
	return res, nil
}

func (f *fakeTrashPurger) remainingCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.items)
}

/**
 * TestTrashScheduler24HourRetentionBoundaryAndAutoPurge 验证 24 小时轻量回收站调度器：
 * 1. 软删除后 23 小时 59 分钟仍保留在回收站可供恢复；
 * 2. 推进至 24 小时 01 分钟后后台定时任务自动物理清理并经 OnPurged(count) 精准通知；
 * 3. 启动时立即补扫并响应 Settings.TrashRetentionHours 动态调整及错误回调。
 */
func TestTrashScheduler24HourRetentionBoundaryAndAutoPurge(t *testing.T) {
	ctx := context.Background()
	svc := settings.NewService(settings.NewMemoryRepository(nil))

	deletedAt := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	now := deletedAt.Add(23*time.Hour + 59*time.Minute)
	clockFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	setClock := func(ts time.Time) {
		clockMu.Lock()
		now = ts
		clockMu.Unlock()
	}

	purger := &fakeTrashPurger{
		items: []domain.ClipItem{
			{
				ID:                101,
				ContentType:       domain.ContentTypeImage,
				MediaOriginalPath: "/tmp/mock/orig_101.png",
				DeletedAt:         &deletedAt,
			},
		},
	}

	purgedCh := make(chan int64, 4)
	var purgedTotal atomic.Int64
	sched := NewTrashScheduler(TrashSchedulerOptions{
		Repo:          purger,
		Settings:      svc,
		CheckInterval: 15 * time.Millisecond,
		Clock:         clockFn,
		OnPurged: func(count int64) {
			purgedTotal.Add(count)
			purgedCh <- count
		},
	})

	// 1. 23 小时 59 分钟时条目仍受保留，不被物理清理。
	res, err := sched.PurgeOnce(ctx)
	if err != nil {
		t.Fatalf("23h59m PurgeOnce 不应报错: %v", err)
	}
	if res.Count != 0 || purger.remainingCount() != 1 {
		t.Fatalf("23h59m 时回收站记录应保留可恢复，实际 purged=%d remaining=%d", res.Count, purger.remainingCount())
	}

	// 2. 启动后台调度器并将时钟推进至 24 小时 01 分钟，断言自动物理清理并触发 OnPurged(1)。
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sched.Start(runCtx)
	setClock(deletedAt.Add(24*time.Hour + time.Minute))

	select {
	case got := <-purgedCh:
		if got != 1 {
			t.Fatalf("期望清理 1 条回收站记录，实际=%d", got)
		}
	case <-time.After(600 * time.Millisecond):
		t.Fatalf("等待 24h01m 回收站自动物理清理超时")
	}

	if purger.remainingCount() != 0 || purgedTotal.Load() != 1 {
		t.Fatalf("回收站清理状态不符: remaining=%d total=%d", purger.remainingCount(), purgedTotal.Load())
	}
	sched.Stop()
	sched.Stop()

	// 3. 验证动态调整回收站保留时长（改为 12 小时）与错误回调触发。
	if _, err := svc.SetTrashRetentionHours(ctx, 12); err != nil {
		t.Fatalf("SetTrashRetentionHours 失败: %v", err)
	}
	if got := sched.EffectiveRetention(); got != 12*time.Hour {
		t.Fatalf("期望动态保留时长为 12h，实际=%v", got)
	}

	var errInvoked atomic.Bool
	errSched := NewTrashScheduler(TrashSchedulerOptions{
		Repo:     &fakeTrashPurger{injectedErr: errors.New("sqlite locked")},
		Settings: svc,
		Clock:    clockFn,
		OnError:  func(error) { errInvoked.Store(true) },
	})
	if _, err := errSched.PurgeOnce(ctx); err == nil {
		t.Fatalf("期望返回仓储错误")
	}
	if !errInvoked.Load() {
		t.Fatalf("期望触发 OnError 回调")
	}
}
