package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * copyStore 模拟数据目录迁移的复制步骤：复制数据库与媒体，并改写新库中的媒体路径。
 */
func copyStore(t *testing.T, f *FrozenStore, target string) {
	t.Helper()
	must(t, os.MkdirAll(target, 0o755))
	raw, err := os.ReadFile(f.DBPath())
	must(t, err)
	db := filepath.Join(target, DefaultDatabaseFileName)
	must(t, os.WriteFile(db, raw, 0o600))
	must(t, os.CopyFS(filepath.Join(target, "media"), os.DirFS(f.MediaDir())))
	if _, err := RebaseMediaPaths(context.Background(), db, f.BaseDir(), target); err != nil {
		t.Fatal(err)
	}
}

func pngBytes(t *testing.T, size int) []byte {
	t.Helper()
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, size, size))))
	return buf.Bytes()
}

/**
 * TestFreezeBlocksWritesUntilRelease 验证冻结期间数据库与媒体写入都在等待，带期限的请求按期超时，解冻后一切照旧。
 */
func TestFreezeBlocksWritesUntilRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	first := testText("before freeze")
	must(t, store.Clips().Create(ctx, first))
	frozen, err := store.Freeze(ctx)
	must(t, err)
	if info, err := os.Stat(store.DBPath() + "-wal"); err == nil && info.Size() != 0 {
		t.Errorf("冻结后 WAL 应已写回主库，仍有 %d 字节", info.Size())
	}

	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := store.Clips().Create(short, testText("timed out")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("冻结期间的写入应按期限超时: %v", err)
	}
	if _, err := store.Freeze(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("重复冻结应等待并超时: %v", err)
	}

	waiting := testText("waiting writer")
	writes := make(chan error, 2)
	go func() { writes <- store.Clips().Create(ctx, waiting) }()
	data := pngBytes(t, 9)
	go func() {
		_, err := store.Media().SaveImage(data)
		writes <- err
	}()
	select {
	case err := <-writes:
		t.Fatalf("冻结期间写入不应完成: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if entries, _ := os.ReadDir(store.Media().OriginalsDir()); len(entries) != 0 {
		t.Errorf("冻结期间不应写出媒体文件: %v", entries)
	}
	dir := store.BaseDir()
	must(t, frozen.Release())
	must(t, frozen.Release())
	for range 2 {
		must(t, <-writes)
	}
	if store.BaseDir() != dir {
		t.Errorf("Release 不应改变目录")
	}
	if _, err := store.Clips().GetByID(ctx, waiting.ID); err != nil {
		t.Errorf("解冻后写入应落库: %v", err)
	}
	if _, err := frozen.Conn(); !errors.Is(err, ErrStoreNotFrozen) {
		t.Errorf("解冻后不应再交出连接: %v", err)
	}
	if err := frozen.SwitchTo(ctx, t.TempDir()); !errors.Is(err, ErrStoreNotFrozen) {
		t.Errorf("解冻后不应再切换: %v", err)
	}
}

/**
 * TestSwitchToRedirectsExistingRepositories 验证切换后既有仓储的读写全部落到新库，旧库文件真正关闭且内容不再变化，
 * 连接级 PRAGMA 保持不变，切换前落盘、切换后入库的图片会迁入新目录。
 */
func TestSwitchToRedirectsExistingRepositories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	oldDir, newDir := t.TempDir(), filepath.Join(t.TempDir(), "新目录")
	store, err := Open(oldDir)
	must(t, err)
	defer store.Close()
	clips, settings, queue, media := store.Clips(), store.Settings(), store.Queue(), store.Media()

	shot := testImage(t, store, 31)
	must(t, clips.Create(ctx, shot))
	must(t, queue.Enqueue(ctx, []domain.PasteQueueItem{{PayloadType: domain.ContentTypeImage, MediaPath: shot.MediaOriginalPath}}))
	must(t, settings.SetRaw(ctx, "k", "old"))
	pending := testImage(t, store, 32)
	stale := *shot

	frozen, err := store.Freeze(ctx)
	must(t, err)
	if err := frozen.SwitchTo(ctx, filepath.Join(t.TempDir(), "empty")); !errors.Is(err, ErrDataDirUnavailable) {
		t.Fatalf("目标没有数据库时应拒绝切换: %v", err)
	}
	copyStore(t, frozen, newDir)
	// 迁移期间发起的写入必须出现在新库，而不是旧库。
	late := testText("LATEWRITER8899")
	done := make(chan error, 1)
	go func() { done <- clips.Create(ctx, late) }()
	must(t, frozen.SwitchTo(ctx, newDir))
	must(t, <-done)
	must(t, frozen.Release())

	if store.BaseDir() != newDir || store.DBPath() != filepath.Join(newDir, DefaultDatabaseFileName) || media.BaseDir() != newDir {
		t.Fatalf("目录未切换: %s %s %s", store.BaseDir(), store.DBPath(), media.BaseDir())
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if fileExists(filepath.Join(oldDir, DefaultDatabaseFileName+suffix)) {
			t.Errorf("旧库连接未关闭，仍有 %s 文件", suffix)
		}
	}
	oldRaw, err := os.ReadFile(filepath.Join(oldDir, DefaultDatabaseFileName))
	must(t, err)
	must(t, settings.SetRaw(ctx, "k", "new"))
	got, err := clips.GetByID(ctx, shot.ID)
	if err != nil || !strings.HasPrefix(got.MediaOriginalPath, newDir) || !fileExists(got.MediaOriginalPath) {
		t.Fatalf("新库中的图片应指向新目录: %+v err=%v", got, err)
	}
	if items, err := queue.ListPending(ctx); err != nil || len(items) != 1 || items[0].MediaPath != got.MediaOriginalPath {
		t.Errorf("队列图片路径应一并改写: %+v err=%v", items, err)
	}
	for pragma, want := range map[string]string{
		"foreign_keys": "1", "journal_mode": "wal", "synchronous": "1", "secure_delete": "1",
		"checkpoint_fullfsync": "1", "busy_timeout": "5000", "temp_store": "2", "cache_size": "-16000",
	} {
		var v string
		if err := store.DB().QueryRow(`PRAGMA ` + pragma).Scan(&v); err != nil || v != want {
			t.Errorf("切换后 %s = %q，期望 %q (err=%v)", pragma, v, want, err)
		}
	}

	// 切换前落盘、尚未入库的图片，以及仍持有旧路径的界面快照。
	must(t, clips.Create(ctx, pending))
	stale.Title = "旧快照改名"
	must(t, clips.Update(ctx, &stale))
	for _, it := range []*domain.ClipItem{pending, &stale} {
		row, err := clips.GetByID(ctx, it.ID)
		if err != nil || !strings.HasPrefix(row.MediaOriginalPath, newDir) || !fileExists(row.MediaOriginalPath) || !fileExists(row.MediaThumbPath) {
			t.Errorf("旧目录路径应转换到新目录: %+v err=%v", row, err)
		}
	}

	after, err := os.ReadFile(filepath.Join(oldDir, DefaultDatabaseFileName))
	if err != nil || !bytes.Equal(oldRaw, after) || bytes.Contains(after, []byte("LATEWRITER8899")) {
		t.Errorf("切换后旧库不应再被写入: err=%v", err)
	}

	// 改写媒体路径只涉及本机信息，不应让已同步的条目重新上传。
	clearDirty(t, store)
	frozen, err = store.Freeze(ctx)
	must(t, err)
	third := filepath.Join(t.TempDir(), "third")
	copyStore(t, frozen, third)
	must(t, frozen.SwitchTo(ctx, third))
	if dirty, err := store.Sync().ListClips(ctx, true, 0, 0); err != nil || len(dirty) != 0 {
		t.Errorf("迁移目录不应标脏: %d 条 err=%v", len(dirty), err)
	}
}

/**
 * TestSwitchUnderConcurrentLoad 在持续并发写入下完成切换，验证没有写入丢失或写进旧库，主要由竞态检测器把关。
 */
func TestSwitchUnderConcurrentLoad(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	oldDir := store.BaseDir()
	const workers, each = 4, 40
	var wg sync.WaitGroup
	started := make(chan struct{}, workers*each)
	for w := range workers {
		wg.Go(func() {
			for i := range each {
				saved, err := store.Media().SaveImage(pngBytes(t, 2+w*each+i))
				if err != nil {
					t.Errorf("save: %v", err)
					return
				}
				item := &domain.ClipItem{
					ContentType: domain.ContentTypeImage, ContentHash: fmt.Sprintf("%d-%d", w, i),
					MediaOriginalPath: saved.OriginalPath, MediaThumbPath: saved.ThumbPath,
				}
				if err := store.Clips().Create(ctx, item); err != nil {
					t.Errorf("create: %v", err)
				}
				_, _ = store.BaseDir(), store.DBPath()
				started <- struct{}{}
			}
		})
	}
	for range workers * 3 {
		<-started
	}
	frozen, err := store.Freeze(ctx)
	must(t, err)
	target := filepath.Join(t.TempDir(), "moved")
	copyStore(t, frozen, target)
	must(t, frozen.SwitchTo(ctx, target))
	wg.Wait()

	paths, err := queryStrings(ctx, store.DB(), `SELECT media_original_path FROM clip_items`)
	if err != nil || len(paths) != workers*each {
		t.Fatalf("应有 %d 条，实际 %d 条 err=%v", workers*each, len(paths), err)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, target) || !fileExists(p) {
			t.Fatalf("图片未迁入新目录: %s（旧目录 %s）", p, oldDir)
		}
	}
}

/**
 * TestReconnectNeverCreatesEmptyDatabase 验证数据库文件消失后重建连接会报错，不会原地新建空库。
 */
func TestReconnectNeverCreatesEmptyDatabase(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	path := store.DBPath()
	must(t, store.DB().Close())
	must(t, os.Rename(path, path+".gone"))
	connector := newSwitchConnector(path)
	connector.opened.Store(true)
	if conn, err := connector.Connect(context.Background()); err == nil {
		_ = conn.Close()
		t.Errorf("文件缺失时不应打开成功")
	}
	if fileExists(path) {
		t.Errorf("不应新建空库")
	}
}

/**
 * TestBootstrapResolution 覆盖引导文件的全部分支：缺省、正常、目录不可用、数据库缺失与文件损坏。
 */
func TestBootstrapResolution(t *testing.T) {
	t.Parallel()
	boot := t.TempDir()
	if dir, err := ResolveDataDir(boot); err != nil || dir != boot {
		t.Fatalf("没有引导文件时应使用默认目录: %q err=%v", dir, err)
	}
	custom := filepath.Join(t.TempDir(), "外置磁盘")
	if err := WriteBootstrap(boot, custom); !errors.Is(err, ErrDataDirUnavailable) {
		t.Fatalf("不应指向没有资料库的目录: %v", err)
	}
	if fileExists(filepath.Join(boot, BootstrapFileName)) {
		t.Fatalf("写入失败不应留下引导文件")
	}
	store, err := Open(custom)
	must(t, err)
	must(t, store.Close())
	must(t, WriteBootstrap(boot, custom))
	if dir, err := ResolveDataDir(boot); err != nil || dir != custom {
		t.Fatalf("应返回自定义目录: %q err=%v", dir, err)
	}
	if entries, _ := os.ReadDir(boot); len(entries) != 1 {
		t.Errorf("不应留下临时文件: %v", entries)
	}

	must(t, os.Rename(custom, custom+"-offline"))
	if dir, err := ResolveDataDir(boot); !errors.Is(err, ErrDataDirUnavailable) || dir != custom {
		t.Errorf("目录断开应明确报错并给出路径: %q err=%v", dir, err)
	}
	must(t, os.MkdirAll(custom, 0o755))
	if _, err := ResolveDataDir(boot); !errors.Is(err, ErrDataDirUnavailable) {
		t.Errorf("数据库缺失应明确报错: %v", err)
	}
	if entries, _ := os.ReadDir(custom); len(entries) != 0 {
		t.Errorf("解析目录不应新建任何文件: %v", entries)
	}
	must(t, os.WriteFile(filepath.Join(custom, DefaultDatabaseFileName), nil, 0o600))
	if _, err := ResolveDataDir(boot); !errors.Is(err, ErrDataDirUnavailable) {
		t.Errorf("空数据库文件应视为不可用: %v", err)
	}

	for _, raw := range []string{``, `{`, `{"version":1}`, `{"version":1,"data_dir":"relative/dir"}`, `{"version":9,"data_dir":"/x"}`} {
		must(t, os.WriteFile(filepath.Join(boot, BootstrapFileName), []byte(raw), 0o600))
		if _, err := ResolveDataDir(boot); !errors.Is(err, ErrBootstrapCorrupt) {
			t.Errorf("引导文件 %q 应报告损坏: %v", raw, err)
		}
	}
}

/**
 * TestStorageMigrationAuditLog 验证迁移审计记录的写入、更新与倒序读取。
 */
func TestStorageMigrationAuditLog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := openTestStore(t).StorageMigrations()
	first := domain.StorageMigrationRecord{SourceDir: "/a", TargetDir: "/b", Phase: "precheck", StartedAt: time.Unix(1, 0)}
	second := domain.StorageMigrationRecord{SourceDir: "/b", TargetDir: "/c", StartedAt: time.Unix(2, 0)}
	must(t, repo.Begin(ctx, &first))
	must(t, repo.Begin(ctx, &second))
	done := time.Unix(3, 0).UTC()
	first.Phase, first.FileCount, first.TotalBytes = "verify", 12, 3456
	first.Result, first.Error, first.FinishedAt = domain.StorageMigrationFailed, "校验失败", &done
	must(t, repo.Update(ctx, first))
	list, err := repo.List(ctx, 0)
	if err != nil || len(list) != 2 || list[0].ID != second.ID || list[0].Result != domain.StorageMigrationRunning || list[0].FinishedAt != nil {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	got := list[1]
	if got.Phase != "verify" || got.FileCount != 12 || got.TotalBytes != 3456 || got.Result != domain.StorageMigrationFailed ||
		got.Error != "校验失败" || !got.FinishedAt.Equal(done) || got.SourceDir != "/a" || got.TargetDir != "/b" {
		t.Errorf("更新未完整保存: %+v", got)
	}
	if err := repo.Update(ctx, domain.StorageMigrationRecord{ID: 99, Result: domain.StorageMigrationFailed}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown record: %v", err)
	}
	if err := repo.Begin(ctx, &domain.StorageMigrationRecord{SourceDir: "/a", TargetDir: "/b", Result: "??"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Errorf("invalid result: %v", err)
	}
}
