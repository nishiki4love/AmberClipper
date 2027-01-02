package clip

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * TestQueueServiceFIFOLIFOSplitSecretAndSuffixKeys 验证顺序粘贴队列的核心业务流：
 * 1. 单条、批量与换行/逗号/Tab 拆分入队，强制跳过敏感凭证；
 * 2. FIFO 与 LIFO 出队粘贴、粘贴后附加 Tab 与回车键，以及缺少辅助功能权限时的平滑降级；
 * 3. 拖拽重排、撤销出队恢复队头、全部合并粘贴与订阅快照锁外广播。
 */
func TestQueueServiceFIFOLIFOSplitSecretAndSuffixKeys(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	bridge := macbridge.NewFakeBridge()
	bridge.SetAccessibility(true)
	settingsSvc := settings.NewService(store.Settings())
	paster := NewPasteExecutor(PasteExecutorOptions{
		Bridge:            bridge,
		Repo:              store.Clips(),
		Settings:          settingsSvc,
		DisablePasteDelay: true,
	})

	baseTime := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	svc := NewQueueService(QueueServiceOptions{
		Repo:               store.Queue(),
		Paster:             paster,
		Bridge:             bridge,
		Settings:           settingsSvc,
		Clock:              func() time.Time { return baseTime },
		DisableSuffixDelay: true,
	})

	var snapMu sync.Mutex
	var snapshots []domain.QueueSnapshot
	unsub := svc.Subscribe(func(snap domain.QueueSnapshot) {
		snapMu.Lock()
		snapshots = append(snapshots, snap)
		snapMu.Unlock()
	})
	defer unsub()

	// 1. 先在统一资料库写入 2 条普通记录，再混入 1 条敏感凭证执行批量入队，验证强制跳过敏感条目。
	itemA := domain.ClipItem{ContentType: domain.ContentTypeText, Title: "常规 A", ContentText: "alpha", ContentHash: "hash-a"}
	itemB := domain.ClipItem{ContentType: domain.ContentTypeText, Title: "常规 B", ContentText: "beta", ContentHash: "hash-b"}
	if err := store.Clips().Create(ctx, &itemA); err != nil {
		t.Fatalf("create clip A: %v", err)
	}
	if err := store.Clips().Create(ctx, &itemB); err != nil {
		t.Fatalf("create clip B: %v", err)
	}

	added, err := svc.EnqueueItems(ctx, []domain.ClipItem{
		itemA,
		{ContentType: domain.ContentTypeSecret, Title: "私钥", ContentText: "sk-live-secret1234567890", IsSecret: true},
		itemB,
	})
	if err != nil || added != 2 {
		t.Fatalf("期望批量入队跳过敏感凭证并写入 2 条，实际 added=%d err=%v", added, err)
	}

	// 2. 验证换行、逗号、Tab 拆分入队并自动过滤空片段。
	if n, err := svc.EnqueueSplitText(ctx, "line1\n\nline2\r\n", domain.QueueSplitNewline); err != nil || n != 2 {
		t.Fatalf("按换行拆分异常: n=%d err=%v", n, err)
	}
	if n, err := svc.EnqueueSplitText(ctx, "c1，c2, , c3", domain.QueueSplitComma); err != nil || n != 3 {
		t.Fatalf("按逗号拆分异常: n=%d err=%v", n, err)
	}
	if n, err := svc.EnqueueSplitText(ctx, "t1\t\tt2", domain.QueueSplitTab); err != nil || n != 2 {
		t.Fatalf("按 Tab 拆分异常: n=%d err=%v", n, err)
	}

	snap, err := svc.Snapshot(ctx)
	if err != nil || snap.Count != 9 {
		t.Fatalf("期望队列累计 9 条待粘贴项，实际 count=%d err=%v", snap.Count, err)
	}

	// 3. 拖拽重排将最后一条（t2）移到队首，随后开启附加 Tab 键执行 FIFO 出队。
	reorderedIDs := []int64{snap.Items[8].ID, snap.Items[0].ID}
	if err := svc.Reorder(ctx, reorderedIDs); err != nil {
		t.Fatalf("Reorder failed: %v", err)
	}
	if err := svc.SetSuffixKey(ctx, domain.PasteQueueSuffixTab); err != nil {
		t.Fatalf("SetSuffixKey(tab) failed: %v", err)
	}

	res1, err := svc.PasteNextWithResult(ctx, PasteOptions{})
	if err != nil {
		t.Fatalf("FIFO PasteNextWithResult failed: %v", err)
	}
	if res1.Item.ContentText != "t2" || !res1.SuffixSent || res1.Paste.Action != PasteActionPasted {
		t.Fatalf("FIFO 首条出队与附加 Tab 异常: %+v", res1)
	}
	if keys := bridge.SimulatedKeys(); len(keys) != 1 || keys[0] != "tab" {
		t.Fatalf("期望模拟发送 tab 键，实际=%+v", keys)
	}

	// 4. 撤销上一次出队并验证 t2 恢复到队头。
	undone, err := svc.UndoLastDequeue(ctx)
	if err != nil || undone.ContentText != "t2" {
		t.Fatalf("UndoLastDequeue 应恢复 t2，实际=%+v err=%v", undone, err)
	}
	afterUndo, _ := svc.Snapshot(ctx)
	if afterUndo.Items[0].ContentText != "t2" || afterUndo.Count != 9 {
		t.Fatalf("撤销后 t2 应回到队头且总数恢复为 9，实际 head=%q count=%d", afterUndo.Items[0].ContentText, afterUndo.Count)
	}

	// 5. 切换为 LIFO 倒序模式与回车附加键，验证取出队尾条目并发送 return 键。
	if err := svc.SetOrder(ctx, domain.PasteQueueOrderLIFO); err != nil {
		t.Fatalf("SetOrder(lifo) failed: %v", err)
	}
	if err := svc.SetSuffixKey(ctx, domain.PasteQueueSuffixEnter); err != nil {
		t.Fatalf("SetSuffixKey(enter) failed: %v", err)
	}
	resLIFO, err := svc.PasteNextWithResult(ctx, PasteOptions{})
	if err != nil {
		t.Fatalf("LIFO PasteNextWithResult failed: %v", err)
	}
	if resLIFO.Item.ContentText != "t1" || !resLIFO.SuffixSent {
		t.Fatalf("LIFO 应优先出队末尾 t1 并发送 return 键，实际=%+v", resLIFO)
	}
	if keys := bridge.SimulatedKeys(); len(keys) != 2 || keys[1] != "return" {
		t.Fatalf("期望第二次模拟按键为 return，实际=%+v", keys)
	}

	// 6. 关闭辅助功能权限时平滑降级为仅复制，不发送 SimulateKey 且不报错。
	bridge.SetAccessibility(false)
	resDegraded, err := svc.PasteNextWithResult(ctx, PasteOptions{})
	if err != nil {
		t.Fatalf("无 AX 权限出队不应报错，实际=%v", err)
	}
	if !resDegraded.Paste.DegradedToCopyOnly || resDegraded.SuffixSent || bridge.SimulateKeyCount() != 2 {
		t.Fatalf("无 AX 权限应平滑降级且不发送后缀键，实际=%+v keyCount=%d", resDegraded, bridge.SimulateKeyCount())
	}

	// 7. 全部合并粘贴并自动清空队列。
	bridge.SetAccessibility(true)
	if err := svc.SetOrder(ctx, domain.PasteQueueOrderFIFO); err != nil {
		t.Fatalf("SetOrder(fifo) failed: %v", err)
	}
	mergeRes, err := svc.MergePasteAll(ctx)
	if err != nil || mergeRes.Action != PasteActionPasted {
		t.Fatalf("MergePasteAll 异常: res=%+v err=%v", mergeRes, err)
	}
	emptySnap, _ := svc.Snapshot(ctx)
	if emptySnap.Count != 0 {
		t.Fatalf("合并粘贴后队列应清空，实际剩余=%d", emptySnap.Count)
	}
	if _, err := svc.PasteNext(ctx); !errors.Is(err, domain.ErrQueueEmpty) {
		t.Fatalf("空队列出队应返回 ErrQueueEmpty，实际=%v", err)
	}

	snapMu.Lock()
	gotSubCount := len(snapshots)
	snapMu.Unlock()
	if gotSubCount == 0 {
		t.Fatalf("订阅者应收到队列状态快照广播")
	}
}

/**
 * TestQueueServiceAutoEnqueueMonitorAndPersistenceRestart 验证：
 * 1. Monitor.OnItemCaptured 与 QueueService.HandleAutoEnqueue 联动：开启自动入队且未暂停时自动收录普通复制、
 *    暂停时不收录、敏感凭证强制跳过；
 * 2. 关闭并重新打开 SQLite Store 后，队列条目与配置完整持久化恢复。
 */
func TestQueueServiceAutoEnqueueMonitorAndPersistenceRestart(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	store, err := storage.Open(dataDir)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	bridge := macbridge.NewFakeBridge()
	settingsSvc := settings.NewService(store.Settings())
	if _, err := settingsSvc.Load(ctx); err != nil {
		t.Fatalf("load settings: %v", err)
	}

	paster := NewPasteExecutor(PasteExecutorOptions{
		Bridge:            bridge,
		Repo:              store.Clips(),
		Settings:          settingsSvc,
		DisablePasteDelay: true,
	})
	queueSvc := NewQueueService(QueueServiceOptions{
		Repo:               store.Queue(),
		Paster:             paster,
		Bridge:             bridge,
		Settings:           settingsSvc,
		DisableSuffixDelay: true,
	})

	monitor := NewMonitor(MonitorOptions{
		Bridge:   bridge,
		Repo:     store.Clips(),
		Settings: settingsSvc,
		OnItemCaptured: func(item domain.ClipItem) {
			_, _ = queueSvc.HandleAutoEnqueue(ctx, item)
		},
	})

	// 开启自动入队。
	if err := queueSvc.SetAutoEnqueue(ctx, true); err != nil {
		t.Fatalf("SetAutoEnqueue(true) failed: %v", err)
	}

	// 1. 普通复制自动入队。
	bridge.SimulateTextCopy("自动入队条目 1", "", "com.apple.Notes", "Notes")
	if _, err := monitor.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #1 failed: %v", err)
	}
	// 2. 敏感凭证复制绝不进入自动队列。
	bridge.SimulateTextCopy("sk-live-9a8b7c6d5e4f3a2b1c0d7a9f", "", "com.apple.Terminal", "Terminal")
	if _, err := monitor.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #2 failed: %v", err)
	}
	// 3. 暂停队列期间新复制不自动入队。
	if err := queueSvc.SetPaused(ctx, true); err != nil {
		t.Fatalf("SetPaused(true) failed: %v", err)
	}
	bridge.SimulateTextCopy("暂停期间不入队", "", "com.apple.Notes", "Notes")
	if _, err := monitor.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #3 failed: %v", err)
	}
	// 4. 恢复队列后继续自动入队。
	if err := queueSvc.SetPaused(ctx, false); err != nil {
		t.Fatalf("SetPaused(false) failed: %v", err)
	}
	bridge.SimulateTextCopy("自动入队条目 2", "", "com.apple.Notes", "Notes")
	if _, err := monitor.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #4 failed: %v", err)
	}

	snapBefore, err := queueSvc.Snapshot(ctx)
	if err != nil || snapBefore.Count != 2 {
		t.Fatalf("重启前应自动收录 2 条普通条目，实际 count=%d items=%+v err=%v", snapBefore.Count, snapBefore.Items, err)
	}
	if snapBefore.Items[0].ContentText != "自动入队条目 1" || snapBefore.Items[1].ContentText != "自动入队条目 2" {
		t.Fatalf("自动入队内容不符合预期: %+v", snapBefore.Items)
	}

	// 关闭数据库并重新打开验证队列条目与设置重启恢复。
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	reopened, err := storage.Open(dataDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()

	settingsSvc2 := settings.NewService(reopened.Settings())
	if _, err := settingsSvc2.Load(ctx); err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	queueSvc2 := NewQueueService(QueueServiceOptions{
		Repo:               reopened.Queue(),
		Settings:           settingsSvc2,
		DisableSuffixDelay: true,
	})
	snapAfter, err := queueSvc2.Snapshot(ctx)
	if err != nil || snapAfter.Count != 2 || !snapAfter.Settings.AutoEnqueue {
		t.Fatalf("重启恢复队列与设置失败: snap=%+v err=%v", snapAfter, err)
	}
	if snapAfter.Items[0].ContentText != "自动入队条目 1" || snapAfter.Items[1].ContentText != "自动入队条目 2" {
		t.Fatalf("重启恢复队列顺序异常: %+v", snapAfter.Items)
	}
}
