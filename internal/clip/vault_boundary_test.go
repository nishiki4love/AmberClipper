package clip_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/** staleMatcher 始终返回固定分组，模拟规则缓存尚未失效的瞬间。 */
type staleMatcher int64

func (m staleMatcher) EvaluateFirst(context.Context, domain.ClipItem) (int64, bool) {
	return int64(m), true
}

func sealedBoard(t *testing.T, store *storage.Store, board *domain.Pinboard) {
	t.Helper()
	if err := store.Vaults().CreateVault(context.Background(), &domain.EncryptedVaultMeta{
		PinboardID: board.ID, KDFSalt: []byte{1}, WrappedDEK: []byte{1}, VerifierCiphertext: []byte{1},
		RecoveryKeyHash: []byte{1}, RecoveryWrappedDEK: []byte{1},
	}); err != nil {
		t.Fatalf("create vault: %v", err)
	}
}

/**
 * TestMonitorNeverAssignsToVault 验证系统分组转为私密后，内置归类与过期的规则缓存
 * 都不会把新复制的明文写进私密分组，内容本身仍正常收录。
 */
func TestMonitorNeverAssignsToVault(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	boards, err := store.Clips().ListPinboards(ctx)
	if err != nil {
		t.Fatalf("list boards: %v", err)
	}
	var bookmarks *domain.Pinboard
	for i := range boards {
		if boards[i].Name == storage.SystemPinboardBookmarks {
			bookmarks = &boards[i]
		}
	}
	sealedBoard(t, store, bookmarks)

	for name, matcher := range map[string]clip.SmartRuleMatcher{"内置归类": nil, "过期缓存": staleMatcher(bookmarks.ID)} {
		bridge := macbridge.NewFakeBridge()
		monitor := clip.NewMonitor(clip.MonitorOptions{Bridge: bridge, Repo: store.Clips(), SmartRules: matcher})
		bridge.SimulateTextCopy("https://example.org/"+name, "", "com.apple.Safari", "Safari")
		ev, err := monitor.PollOnce(ctx)
		if err != nil || ev == nil {
			t.Fatalf("%s: 内容应正常收录: ev=%v err=%v", name, ev, err)
		}
		row, err := store.Clips().GetByID(ctx, ev.Item.ID)
		if err != nil || row.PinboardID != nil || ev.Item.PinboardID != nil {
			t.Errorf("%s: 明文被归入私密分组: row=%+v err=%v", name, row, err)
		}
	}
}

/**
 * TestQueueSkipsDecryptedVaultItems 验证解密后的私密条目不会写入保存明文的队列表。
 */
func TestQueueSkipsDecryptedVaultItems(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	queue := clip.NewQueueService(clip.QueueServiceOptions{Repo: store.Queue()})
	n, err := queue.EnqueueItems(ctx, []domain.ClipItem{
		{ContentType: domain.ContentTypeText, ContentText: "decrypted", IsEncrypted: true},
		{ContentType: domain.ContentTypeText, ContentText: "normal"},
	})
	if err != nil || n != 1 {
		t.Fatalf("应只入队普通条目: n=%d err=%v", n, err)
	}
	pending, _ := store.Queue().ListPending(ctx)
	if len(pending) != 1 || pending[0].ContentText != "normal" {
		t.Fatalf("队列内容异常: %+v", pending)
	}
}

/** cancelingRepo 在入库瞬间取消上下文，模拟监听恰好在写入途中被停止。 */
type cancelingRepo struct {
	domain.ClipRepository
	cancel context.CancelFunc
}

func (r *cancelingRepo) UpsertByHash(ctx context.Context, item *domain.ClipItem) (bool, error) {
	if r.cancel != nil {
		r.cancel()
	}
	return r.ClipRepository.UpsertByHash(ctx, item)
}

/**
 * TestStoppedPollIsCapturedAfterResume 验证监听在入库途中被停止时不丢失这次复制，恢复后会重新收录且只收录一次。
 */
func TestStoppedPollIsCapturedAfterResume(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bridge := macbridge.NewFakeBridge()
	repo := &cancelingRepo{ClipRepository: store.Clips()}
	monitor := clip.NewMonitor(clip.MonitorOptions{Bridge: bridge, Repo: repo})
	bridge.SimulateTextCopy("复制时正好开始迁移", "", "com.apple.Notes", "Notes")

	ctx, cancel := context.WithCancel(context.Background())
	repo.cancel = cancel
	if _, err := monitor.PollOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("入库应因取消而失败: %v", err)
	}
	repo.cancel = nil
	ev, err := monitor.PollOnce(context.Background())
	if err != nil || ev == nil || ev.Item.ContentText != "复制时正好开始迁移" {
		t.Fatalf("恢复后应重新收录: %+v %v", ev, err)
	}
	if ev, err = monitor.PollOnce(context.Background()); ev != nil || err != nil {
		t.Fatalf("不应重复收录: %+v %v", ev, err)
	}
}
