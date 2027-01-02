package storage

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestSealScrubsRetiredDirectory 验证切换目录之后移入私密分组的内容会从旧目录一并清除，包括旧库、旧图片与旧备份；
 * 其他条目仍在使用的同一张图片保留；重新打开资料库后依靠审计记录仍能找到旧目录。
 */
func TestSealScrubsRetiredDirectory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	oldDir, newDir := t.TempDir(), filepath.Join(t.TempDir(), "新目录")
	store, err := Open(oldDir)
	must(t, err)
	defer func() { _ = store.Close() }()
	secret, text, keep := testText("RETIREDSECRET1122"), testText("RETIREDLEAK3344"), testText("RETIREDKEEP5566")
	expires := time.Now().Add(time.Hour)
	secret.IsSecret, secret.ExpiresAt = true, &expires
	shot, shared := testImage(t, store, 61), testImage(t, store, 62)
	twin := *shared
	twin.ContentHash = "another-entry-with-same-image"
	for _, it := range []*domain.ClipItem{secret, text, keep, shot, shared, &twin} {
		must(t, store.Clips().Create(ctx, it))
	}
	must(t, os.MkdirAll(filepath.Join(oldDir, "backups"), 0o755))
	if _, err := store.DB().Exec(`VACUUM INTO '` + filepath.Join(oldDir, "backups", "amberclipper.v4.x.bak.db") + `'`); err != nil {
		t.Fatal(err)
	}
	oldShot, oldShared := shot.MediaOriginalPath, shared.MediaOriginalPath

	frozen, err := store.Freeze(ctx)
	must(t, err)
	copyStore(t, frozen, newDir)
	must(t, frozen.SwitchTo(ctx, newDir))
	must(t, store.StorageMigrations().Begin(ctx, &domain.StorageMigrationRecord{
		SourceDir: oldDir, TargetDir: newDir, Result: domain.StorageMigrationSucceeded,
	}))
	must(t, store.ScrubRetiredDir(ctx, oldDir))
	if hits := filesWith(t, oldDir, "RETIREDSECRET1122"); len(hits) != 0 {
		t.Errorf("旧目录不应保留敏感凭证: %v", hits)
	}
	if len(filesWith(t, oldDir, "RETIREDLEAK3344")) != 2 {
		t.Errorf("普通历史应仍在旧库与旧备份中")
	}
	dbPath := filepath.Join(oldDir, DefaultDatabaseFileName)
	if _, ok := store.ScrubbedDigest(dbPath); !ok {
		t.Errorf("应记录清理后的摘要")
	}

	// 没有需要清理的内容时不再改动旧目录。
	untouched, err := os.ReadFile(dbPath)
	must(t, err)
	must(t, store.ScrubRetiredDir(ctx, oldDir))
	if again, err := os.ReadFile(dbPath); err != nil || !bytes.Equal(untouched, again) {
		t.Errorf("重复清理不应改动旧库: err=%v", err)
	}

	must(t, store.Close())
	if store, err = Open(newDir); err != nil {
		t.Fatal(err)
	}
	board, _ := newGuardVault(t, store, "私密")
	for _, id := range []int64{text.ID, shot.ID, shared.ID} {
		item, err := store.Clips().GetByID(ctx, id)
		must(t, err)
		item.MediaOriginalPath, item.MediaThumbPath = "", ""
		sealWithPlaceholder(t, store, board.ID, item)
	}
	for _, dir := range []string{oldDir, newDir} {
		if hits := filesWith(t, dir, "RETIREDLEAK3344"); len(hits) != 0 {
			t.Errorf("移入私密分组后仍有明文: %v", hits)
		}
		if len(filesWith(t, dir, "RETIREDKEEP5566")) == 0 {
			t.Errorf("其余历史应保留在 %s", dir)
		}
	}
	if fileExists(oldShot) || !fileExists(oldShared) {
		t.Errorf("旧图片应按引用删除: 私密 %v，共用 %v", fileExists(oldShot), fileExists(oldShared))
	}
}

/**
 * TestScrubRetiredDirSkipsOthers 验证不会处理正在使用的目录、已经不存在的目录，以及同一位置上的其他资料库。
 */
func TestScrubRetiredDirSkipsOthers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, otherDir := openTestStore(t), t.TempDir()
	other, err := Open(otherDir)
	must(t, err)
	for i, s := range []*Store{store, other} {
		secret := testText([]string{"OWNSECRET7001", "FOREIGNSECRET7002"}[i])
		expires := time.Now().Add(time.Hour)
		secret.IsSecret, secret.ExpiresAt = true, &expires
		must(t, s.Clips().Create(ctx, secret))
	}
	must(t, other.Close())
	for _, dir := range []string{store.BaseDir(), otherDir, filepath.Join(otherDir, "gone")} {
		must(t, store.ScrubRetiredDir(ctx, dir))
	}
	if len(filesWith(t, otherDir, "FOREIGNSECRET7002")) == 0 {
		t.Errorf("其他资料库不应被改动")
	}
	if got, err := store.Clips().Search(ctx, domain.SearchQuery{Limit: 10}); err != nil || got.Total != 1 {
		t.Errorf("正在使用的资料库不应被改动: %+v err=%v", got, err)
	}
}
