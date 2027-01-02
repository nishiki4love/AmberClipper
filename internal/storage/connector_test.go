package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestMovedDatabaseIsNotWrittenBlindly 验证运行中数据库文件被移走后写入立即报错，不会继续写进被移走的文件或新建空库；
 * 同一位置换成别的资料库时拒绝连接；文件放回原处后自动恢复，无需重启。
 */
func TestMovedDatabaseIsNotWrittenBlindly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	dir := store.BaseDir()
	must(t, store.Clips().Create(ctx, testText("before")))
	away := dir + "-away"
	must(t, os.Rename(dir, away))
	if err := store.Clips().Create(ctx, testText("LOSTWRITE7001")); !errors.Is(err, ErrDataDirUnavailable) {
		t.Errorf("资料库被移走后写入应报告不可用: %v", err)
	}
	if fileExists(dir) {
		t.Errorf("不应新建任何内容")
	}
	if hits := filesWith(t, away, "LOSTWRITE7001"); len(hits) != 0 {
		t.Errorf("不应写进被移走的文件: %v", hits)
	}

	other, err := Open(dir)
	must(t, err)
	must(t, other.Close())
	for range 2 {
		if err := store.Clips().Create(ctx, testText("WRONGLIBRARY7002")); !errors.Is(err, ErrDataDirUnavailable) {
			t.Errorf("换成别的资料库后应拒绝写入: %v", err)
		}
	}
	if hits := filesWith(t, dir, "WRONGLIBRARY7002"); len(hits) != 0 {
		t.Errorf("不应写进别的资料库: %v", hits)
	}

	must(t, os.Rename(dir, dir+"-other"))
	must(t, os.Rename(away, dir))
	must(t, store.Clips().Create(ctx, testText("after")))
	got, err := store.Clips().Search(ctx, domain.SearchQuery{Limit: 10})
	if err != nil || got.Total != 2 {
		t.Errorf("放回后应恢复且不丢失已有内容: %+v err=%v", got, err)
	}
}

/**
 * TestReplugKeepsWorking 在真实磁盘映像上强制卸载再重新挂载，验证断开期间报错、接回后自动恢复，连同切换过目录的资料库一起检查。
 * 需要挂载磁盘映像，仅在设置 AMBER_VOLUME_TEST=1 时运行。映像与挂载点都位于测试临时目录。
 */
func TestReplugKeepsWorking(t *testing.T) {
	if os.Getenv("AMBER_VOLUME_TEST") != "1" {
		t.Skip("设置 AMBER_VOLUME_TEST=1 后运行")
	}
	ctx := context.Background()
	hdiutil := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("hdiutil", args...).CombinedOutput(); err != nil {
			t.Fatalf("hdiutil %v: %v\n%s", args, err, out)
		}
	}
	dir := t.TempDir()
	image, point := filepath.Join(dir, "disk.dmg"), filepath.Join(dir, "mnt")
	must(t, os.Mkdir(point, 0o755))
	attach := func() { hdiutil("attach", image, "-nobrowse", "-mountpoint", point) }
	hdiutil("create", "-size", "40m", "-fs", "APFS", "-volname", "AMBER", image)
	attach()
	t.Cleanup(func() { _ = exec.Command("hdiutil", "detach", "-force", point).Run() })

	store, err := Open(filepath.Join(point, "库"))
	must(t, err)
	defer store.Close()
	must(t, store.Clips().Create(ctx, testText("before")))
	hdiutil("detach", "-force", point)
	start := time.Now()
	if err := store.Clips().Create(ctx, testText("offline")); !errors.Is(err, ErrDataDirUnavailable) {
		t.Errorf("断开期间应报告不可用: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("断开时不应长时间等待: %v", took)
	}
	attach()
	for _, text := range []string{"after-1", "after-2", "after-3"} {
		if err := store.Clips().Create(ctx, testText(text)); err != nil {
			t.Errorf("接回后第一次写入起就应成功: %v", err)
		}
	}

	// 两次操作之间断开又接回，文件标识可能与之前完全相同，连接却已经失效。
	hdiutil("detach", "-force", point)
	attach()
	must(t, store.Clips().Create(ctx, testText("replugged")))
	got, err := store.Clips().Search(ctx, domain.SearchQuery{Limit: 20})
	if err != nil || got.Total != 5 {
		t.Errorf("已提交的内容应全部保留: %+v err=%v", got.Total, err)
	}
	var check string
	if err := store.DB().QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Errorf("资料库应完好: %q err=%v", check, err)
	}
}

/**
 * TestPathsWithURICharacters 验证普通路径中的问号、井号与参数字样不会被当作 URI 解析：
 * 备份目录与数据库同级，路径不会被误判为内存库，首次打开之后绝不新建文件。
 */
func TestPathsWithURICharacters(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"资料?库", "a#b", "x?mode=memory", "x?mode=rwc&y", "50%3F", "file::memory:"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			dir := filepath.Join(t.TempDir(), name)
			store, err := Open(dir)
			must(t, err)
			item, keep := testText("URIPATH7101"), testText("URIKEEP7102")
			must(t, store.Clips().Create(ctx, item))
			must(t, store.Clips().Create(ctx, keep))
			downgradeToV2(t, store)
			if store, err = Open(dir); err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if got := migrationBackupDir(store.DBPath()); got != filepath.Join(dir, "backups") {
				t.Errorf("备份目录算错: %s", got)
			}
			if entries, _ := os.ReadDir(filepath.Join(dir, "backups")); len(entries) != 1 {
				t.Errorf("升级前应生成备份: %v", entries)
			}
			board, _ := newGuardVault(t, store, "私密")
			sealWithPlaceholder(t, store, board.ID, item)
			if hits := filesWith(t, dir, "URIPATH7101"); len(hits) != 0 {
				t.Errorf("备份中的私密内容应清除: %v", hits)
			}
			if hits := filesWith(t, filepath.Join(dir, "backups"), "URIKEEP7102"); len(hits) != 1 {
				t.Errorf("其余历史应保留在备份中: %v", hits)
			}
			must(t, os.Rename(dir, dir+"-away"))
			if err := store.Clips().Create(ctx, testText("x")); err == nil || fileExists(store.DBPath()) {
				t.Errorf("资料库消失后不应新建空库: %v", err)
			}
		})
	}
	for path, want := range map[string]string{
		"/a/b?c/x.db": "/a/b?c/x.db", "file:/a/b%3Fc/x.db?cache=private": "/a/b?c/x.db", "file:///a/x.db": "/a/x.db",
	} {
		if got := cleanSQLitePath(path); got != want {
			t.Errorf("cleanSQLitePath(%q) = %q，期望 %q", path, got, want)
		}
	}
}

/**
 * TestBackupLogIsNotLeftBehind 验证升级备份旁边留有日志时先写回再清理：日志中的明文不残留，备份之后仍能打开。
 */
func TestBackupLogIsNotLeftBehind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	item := testText("BACKUPWAL7201")
	must(t, store.Clips().Create(ctx, item))
	backup := filepath.Join(store.BaseDir(), "backups", "amberclipper.v4.x.bak.db")
	must(t, os.MkdirAll(filepath.Dir(backup), 0o755))
	if _, err := store.DB().Exec(`VACUUM INTO '` + backup + `'`); err != nil {
		t.Fatal(err)
	}
	// 用其他工具打开备份并写入，随后还原为进程被强制结束时的文件状态。
	db := openRaw(t, backup)
	for _, stmt := range []string{`PRAGMA journal_mode = WAL`, `CREATE TABLE notes (body TEXT)`,
		`INSERT INTO notes SELECT hex(randomblob(2000)) FROM clip_items`, `UPDATE clip_items SET title = 'BACKUPWAL7201 in log'`} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(backup)
	must(t, err)
	wal, err := os.ReadFile(backup + "-wal")
	must(t, err)
	must(t, db.Close())
	must(t, os.WriteFile(backup, raw, 0o600))
	must(t, os.WriteFile(backup+"-wal", wal, 0o600))

	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, item)
	if hits := filesWith(t, store.BaseDir(), "BACKUPWAL7201"); len(hits) != 0 {
		t.Errorf("备份与日志中都不应残留: %v", hits)
	}
	db = openRaw(t, backup)
	defer db.Close()
	var check string
	var notes int
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Errorf("备份应完好: %q err=%v", check, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&notes); err != nil || notes != 1 {
		t.Errorf("日志中的其他内容应写回: %d err=%v", notes, err)
	}
}

/**
 * TestInterruptedRetiredRewrite 验证替换旧库前后任意一刻退出都能在下次继续：
 * 摘要已经预先登记，旧库不会被误认为用户改动过；写到一半的明文副本会被清除，名称相近的用户文件保留。
 */
func TestInterruptedRetiredRewrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	oldDir := store.BaseDir()
	first, second := testText("REWRITEA7301"), testText("REWRITEB7302")
	must(t, store.Clips().Create(ctx, first))
	must(t, store.Clips().Create(ctx, second))
	frozen, err := store.Freeze(ctx)
	must(t, err)
	target := filepath.Join(t.TempDir(), "new")
	copyStore(t, frozen, target)
	must(t, frozen.SwitchTo(ctx, target))
	var original string
	must(t, store.DB().QueryRow(`SELECT digest FROM retired_libraries`).Scan(&original))
	board, _ := newGuardVault(t, store, "私密")
	sealWithPlaceholder(t, store, board.ID, first)

	// 还原为「已经替换、尚未确认」时的登记。
	if _, err := store.DB().Exec(`UPDATE retired_libraries SET next_digest = digest, digest = ?, scrub_pending = 1`, original); err != nil {
		t.Fatal(err)
	}
	stale, mine := filepath.Join(oldDir, ".scrub-123456"), filepath.Join(oldDir, ".scrub-我的笔记")
	must(t, os.WriteFile(stale, []byte("REWRITEA7301"), 0o600))
	must(t, os.WriteFile(mine, []byte("note"), 0o600))
	must(t, store.Close())
	if store, err = Open(target); err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	must(t, store.ResidueRecoveryError())
	if fileExists(stale) || !fileExists(mine) {
		t.Errorf("只应清除本应用的临时副本: 残留=%v 用户文件=%v", fileExists(stale), fileExists(mine))
	}
	sealWithPlaceholder(t, store, board.ID, second)
	if hits := filesWith(t, oldDir, "REWRITEB7302"); len(hits) != 0 {
		t.Errorf("仍应继续清理旧库: %v", hits)
	}
	if list, err := store.RetiredLibraries(ctx); err != nil || len(list) != 1 || list[0].Independent || list[0].PendingCleanup {
		t.Errorf("登记状态不符: %+v err=%v", list, err)
	}
	// 用户自行处理后可以不再跟踪，文件不受影响。
	before, err := os.ReadFile(filepath.Join(oldDir, DefaultDatabaseFileName))
	must(t, err)
	must(t, store.ForgetRetired(ctx, oldDir))
	after, err := os.ReadFile(filepath.Join(oldDir, DefaultDatabaseFileName))
	if list, listErr := store.RetiredLibraries(ctx); listErr != nil || len(list) != 0 || err != nil || !bytes.Equal(before, after) {
		t.Errorf("应只删除登记: %+v err=%v %v", list, listErr, err)
	}
}
