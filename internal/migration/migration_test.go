package migration

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * TestMigrateAndReturn 覆盖完整流程：迁到含中文与空格的新目录，按引导文件重新打开，删除旧数据，再迁回默认目录。
 */
func TestMigrateAndReturn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), "默认 目录")
	lib := newLibrary(t, home)
	target := filepath.Join(t.TempDir(), "外置 磁盘", "琥珀 资料#50%?")
	settle(t, lib.store)
	before := snapshot(t, home)

	var seen []Progress
	res, err := lib.svc.Migrate(ctx, target, func(p Progress) { seen = append(seen, p) })
	must(t, err)
	if len(res.Warnings) != 0 || len(res.Skipped) != 0 || len(res.MissingMedia) != 0 || len(res.DamagedMedia) != 0 {
		t.Errorf("正常迁移不应有任何提示: %+v", res)
	}
	assertProgress(t, seen)
	assertNoLeftovers(t, home, target)
	lib.assertUsable(t, target)

	// 旧目录除新增的引导文件外逐字节不变。
	after := snapshot(t, home)
	if _, ok := after[storage.BootstrapFileName]; !ok {
		t.Errorf("应写入引导文件")
	}
	delete(after, storage.BootstrapFileName)
	assertSame(t, "旧目录", before, after)
	got := snapshot(t, target)
	for _, rel := range []string{"backups/amberclipper.v4.20270101.bak.db", "backups", "models/ocr/demo/det.onnx"} {
		if got[rel] != before[rel] {
			t.Errorf("%s 的内容与权限应保持一致: %q -> %q", rel, before[rel], got[rel])
		}
	}
	if _, ok := got["用户笔记.txt"]; ok {
		t.Errorf("无关文件不应被复制")
	}
	records, err := lib.store.StorageMigrations().List(ctx, 0)
	if err != nil || len(records) != 1 || records[0].Result != domain.StorageMigrationSucceeded || records[0].SourceDir != home ||
		records[0].TargetDir != target || records[0].FileCount != int64(len(res.Files)) || records[0].FinishedAt == nil {
		t.Errorf("审计记录不符: %+v err=%v", records, err)
	}
	assertNoOldPrefix(t, lib.store, home)

	// 重新启动：按引导文件打开，口令仍可解锁。
	must(t, lib.store.Close())
	dir, err := storage.ResolveDataDir(home)
	if err != nil || dir != target {
		t.Fatalf("引导文件应指向新目录: %q err=%v", dir, err)
	}
	store, err := storage.Open(dir)
	must(t, err)
	defer store.Close()
	lib.store, lib.vault, lib.svc = store, newVault(store), newService(t, store, home)
	lib.assertUsable(t, target)

	// 旧目录仍有资料库时不能迁回覆盖它。
	if _, err := lib.svc.Migrate(ctx, home, nil); !errors.Is(err, ErrTargetHasLibrary) {
		t.Fatalf("目标已有资料库时应拒绝: %v", err)
	}
	removal, err := lib.svc.RemoveOldData(ctx, res)
	must(t, err)
	if removal.RemovedFiles != len(res.Files) || len(removal.Kept) != 0 {
		t.Errorf("应删除清单中的全部文件: %+v", removal)
	}
	left, err := os.ReadDir(home)
	must(t, err)
	names := make([]string, len(left))
	for i, e := range left {
		names[i] = e.Name()
	}
	if want := []string{storage.BootstrapFileName, "用户笔记.txt"}; !slices.Equal(names, want) {
		t.Errorf("默认目录应只剩引导文件与用户文件: %v", names)
	}

	_, err = lib.svc.Migrate(ctx, home, nil)
	must(t, err)
	lib.assertUsable(t, home)
	assertNoOldPrefix(t, lib.store, target)
	if dir, err := storage.ResolveDataDir(home); err != nil || dir != home {
		t.Errorf("迁回后引导文件应指向默认目录: %q err=%v", dir, err)
	}
}

/**
 * assertProgress 检查阶段顺序、单调性与收尾数值，并确认越过提交点后明确标记不可取消。
 */
func assertProgress(t *testing.T, seen []Progress) {
	t.Helper()
	var order []Phase
	for i, p := range seen {
		if len(order) == 0 || order[len(order)-1] != p.Phase {
			order = append(order, p.Phase)
		}
		if p.DoneBytes > p.TotalBytes || p.DoneFiles > p.TotalFiles || filepath.IsAbs(p.CurrentFile) {
			t.Errorf("进度数值不合理: %+v", p)
		}
		if i > 0 && seen[i-1].Phase == p.Phase && p.TotalFiles == seen[i-1].TotalFiles && p.DoneBytes < seen[i-1].DoneBytes {
			t.Errorf("同一阶段进度不应倒退: %+v -> %+v", seen[i-1], p)
		}
		next := i + 1
		if (p.Phase == PhaseCopy || p.Phase == PhaseVerify) && (next == len(seen) || seen[next].Phase != p.Phase) &&
			(p.DoneBytes != p.TotalBytes || p.DoneFiles != p.TotalFiles || p.DoneBytes == 0) {
			t.Errorf("阶段结束时进度应到达终点: %+v", p)
		}
	}
	if want := []Phase{PhasePrecheck, PhaseFreeze, PhaseCopy, PhaseRewrite, PhaseVerify, PhaseCommit}; !slices.Equal(order, want) {
		t.Errorf("阶段顺序不符: %v", order)
	}
	if last := seen[len(seen)-1]; last.Cancelable || !seen[0].Cancelable {
		t.Errorf("越过提交点后不可取消: %+v", last)
	}
}

/**
 * assertNoOldPrefix 扫描全库每一个列，确认没有遗漏改写的旧路径。新增保存路径的列而未登记时会在这里失败。
 * 唯一允许的例外是迁移审计与用户自己的正文。
 */
func assertNoOldPrefix(t *testing.T, store *storage.Store, old string) {
	t.Helper()
	tables, err := firstColumn(context.Background(), store.DB(), `SELECT name FROM sqlite_master WHERE type = 'table'`)
	must(t, err)
	if len(tables) < 10 {
		t.Fatalf("表数量异常: %v", tables)
	}
	kept := 0
	for _, table := range tables {
		rows, err := store.DB().Query(`SELECT * FROM "` + table + `"`)
		must(t, err)
		columns, err := rows.Columns()
		must(t, err)
		for rows.Next() {
			values := make([]sql.RawBytes, len(columns))
			dest := make([]any, len(columns))
			for i := range values {
				dest[i] = &values[i]
			}
			must(t, rows.Scan(dest...))
			for i, v := range values {
				if !bytes.Contains(v, []byte(old)) {
					continue
				}
				switch column := table + "." + columns[i]; column {
				case "storage_migrations_log.source_dir", "storage_migrations_log.target_dir":
				case "clip_items.title", "clip_items.content_text":
					kept++
				default:
					if !strings.HasPrefix(table, "clip_items_fts") {
						t.Errorf("%s 仍含旧路径: %s", column, v)
					}
				}
			}
		}
		must(t, errors.Join(rows.Err(), rows.Close()))
	}
	if filepath.Base(old) == "默认 目录" && kept == 0 {
		t.Errorf("用户正文中的路径不应被改写")
	}
}

/**
 * TestEveryPathColumnIsPopulated 确保上一个扫描不是空转：夹具在每个已登记的路径列都写入了旧路径。
 */
func TestEveryPathColumnIsPopulated(t *testing.T) {
	t.Parallel()
	lib := newLibrary(t, t.TempDir())
	for _, query := range []string{
		`SELECT media_original_path FROM clip_items WHERE media_original_path != ''`,
		`SELECT media_thumb_path FROM clip_items WHERE media_thumb_path != ''`,
		`SELECT media_path FROM paste_queue_items WHERE media_path != ''`,
		`SELECT media_original_path FROM sync_conflicts WHERE media_original_path != ''`,
		`SELECT media_thumb_path FROM sync_conflicts WHERE media_thumb_path != ''`,
		`SELECT key FROM maintenance_journal WHERE kind = 'media'`,
	} {
		paths, err := firstColumn(context.Background(), lib.store.DB(), query)
		if err != nil || len(paths) == 0 || !strings.HasPrefix(paths[0], lib.dir) {
			t.Errorf("夹具没有覆盖 %s: %v err=%v", query, paths, err)
		}
	}
}

/**
 * TestFailureAndCancelRollBack 在每个阶段分别注入失败与取消，验证完整回滚。
 * 目标预先放有无关文件与同名 media 目录，它们必须原样保留。
 */
func TestFailureAndCancelRollBack(t *testing.T) {
	t.Parallel()
	// 每组使用独立的资料库并行执行，组内依次进行，最后确认同一资料库仍可正常迁移。
	for _, mode := range []string{"失败", "取消"} {
		for _, existing := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", mode, existing), func(t *testing.T) {
				t.Parallel()
				assertEveryPointRollsBack(t, mode, existing)
			})
		}
	}
}

func assertEveryPointRollsBack(t *testing.T, mode string, existing bool) {
	t.Helper()
	boom := errors.New("injected failure")
	points := []struct{ point, path string }{
		{"precheck", ""}, {"freeze", ""}, {"copy", ""}, {"copy-file", storage.DefaultDatabaseFileName},
		{"copy-file", "models/ocr/demo/det.onnx"}, {"rewrite", ""}, {"verify", ""},
		{"verify-file", "models/ocr/demo/det.onnx"}, {"commit", ""}, {"promoted", "media"},
		{"promoted", storage.DefaultDatabaseFileName}, {"before-bootstrap", ""},
	}
	home := t.TempDir()
	lib := newLibrary(t, home)
	settle(t, lib.store)
	before := snapshot(t, home)

	for _, pt := range points {
		t.Run(pt.point+"/"+filepath.Base(pt.path), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			root := t.TempDir()
			target := filepath.Join(root, "a", "b")
			if existing {
				must(t, os.MkdirAll(filepath.Join(target, "media", "originals"), 0o755))
				must(t, os.WriteFile(filepath.Join(target, "media", "假期.jpg"), []byte("mine"), 0o644))
			}
			targetBefore := snapshot(t, root)
			hit := false
			lib.svc.hook = func(point, path string) error {
				if point != pt.point || path != pt.path {
					return nil
				}
				hit = true
				if mode == "取消" {
					cancel()
					return nil
				}
				return boom
			}
			defer func() { lib.svc.hook = func(string, string) error { return nil } }()

			res, err := lib.svc.Migrate(ctx, target, nil)
			var failure *Failure
			if !hit || res != nil || !errors.As(err, &failure) || failure.Rollback != nil {
				t.Fatalf("应在 %s 失败并完整回滚: hit=%v err=%v", pt.point, hit, err)
			}
			if want := map[string]error{"失败": boom, "取消": context.Canceled}[mode]; !errors.Is(err, want) {
				t.Errorf("错误原因应为 %v: %v", want, err)
			}
			settle(t, lib.store)
			assertSame(t, "源目录", before, snapshot(t, home))
			assertSame(t, "目标目录", targetBefore, snapshot(t, root))
		})
	}
	if dir, err := storage.ResolveDataDir(home); err != nil || dir != home {
		t.Errorf("引导文件不应改变: %q err=%v", dir, err)
	}
	lib.assertUsable(t, home)
	target := filepath.Join(t.TempDir(), "done")
	_, err := lib.svc.Migrate(context.Background(), target, nil)
	must(t, err)
	lib.assertUsable(t, target)
}

/**
 * TestCommitPoint 验证引导文件写入之后的行为：取消不再生效；切换失败则撤回引导文件；
 * 连撤回也失败时要求重启，并阻止继续写入旧库。
 */
func TestCommitPoint(t *testing.T) {
	t.Parallel()
	boom := errors.New("switch failed")
	t.Run("取消不再生效", func(t *testing.T) {
		lib := newLibrary(t, t.TempDir())
		ctx, cancel := context.WithCancel(context.Background())
		lib.svc.hook = func(point, _ string) error {
			if point == "after-bootstrap" {
				cancel()
			}
			return nil
		}
		target := filepath.Join(t.TempDir(), "new")
		res, err := lib.svc.Migrate(ctx, target, nil)
		if err != nil || len(res.Warnings) != 0 {
			t.Fatalf("提交后取消不应影响结果: %+v err=%v", res, err)
		}
		lib.assertUsable(t, target)
		assertNoLeftovers(t, lib.dir, target)
	})
	t.Run("切换失败撤回", func(t *testing.T) {
		// 先迁移一次，让引导文件已有内容，验证撤回的是原内容而不只是删除文件。
		home, first := t.TempDir(), filepath.Join(t.TempDir(), "first")
		lib := newLibrary(t, home)
		_, err := lib.svc.Migrate(context.Background(), first, nil)
		must(t, err)
		settle(t, lib.store)
		boot, source := snapshot(t, home), snapshot(t, first)
		lib.svc.hook = func(point, _ string) error {
			if point == "after-bootstrap" {
				return boom
			}
			return nil
		}
		root := t.TempDir()
		target := filepath.Join(root, "second")
		if _, err := lib.svc.Migrate(context.Background(), target, nil); !errors.Is(err, boom) || errors.Is(err, ErrRestartRequired) {
			t.Fatalf("应报告切换失败: %v", err)
		}
		settle(t, lib.store)
		assertSame(t, "引导目录", boot, snapshot(t, home))
		assertSame(t, "源目录", source, snapshot(t, first))
		if exists(target) {
			t.Errorf("本次创建的目标目录应删除")
		}
		lib.assertUsable(t, first)
	})
	t.Run("无法撤回时要求重启", func(t *testing.T) {
		home := t.TempDir()
		lib := newLibrary(t, home)
		lib.svc.hook = func(point, _ string) error {
			if point == "after-bootstrap" || point == "restore-bootstrap" {
				return boom
			}
			return nil
		}
		target := filepath.Join(t.TempDir(), "new")
		if _, err := lib.svc.Migrate(context.Background(), target, nil); !errors.Is(err, ErrRestartRequired) {
			t.Fatalf("应要求重启: %v", err)
		}
		short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		if err := lib.store.Clips().Create(short, textClip("lost write")); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("重启之前不应再写入旧库: %v", err)
		}
		dir, err := storage.ResolveDataDir(home)
		if err != nil || dir != target {
			t.Fatalf("重启后应打开新库: %q err=%v", dir, err)
		}
		store, err := storage.Open(dir)
		must(t, err)
		defer store.Close()
		svc := newService(t, store, home)
		rec, err := svc.Recover(context.Background())
		if err != nil || len(rec.Completed) != 1 {
			t.Fatalf("重启后应补完收尾: %+v err=%v", rec, err)
		}
		assertNoLeftovers(t, home, target)
		assertLibrary(t, store, newVault(store), target, lib)
	})
}

/**
 * TestPrecheckRejectsUnsuitableTargets 覆盖预检的全部拒绝原因，并确认没有留下任何痕迹。
 */
func TestPrecheckRejectsUnsuitableTargets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "AmberClipper")
	lib := newLibrary(t, home)
	outside := t.TempDir()
	mk := func(name string) string {
		dir := filepath.Join(outside, name)
		must(t, os.MkdirAll(dir, 0o755))
		return dir
	}
	link := filepath.Join(outside, "link")
	must(t, os.Symlink(home, link))
	dangling := filepath.Join(outside, "dangling")
	must(t, os.Symlink(filepath.Join(outside, "nowhere"), dangling))
	plain := filepath.Join(outside, "file")
	must(t, os.WriteFile(plain, []byte("x"), 0o644))
	other, err := storage.Open(mk("library"))
	must(t, err)
	must(t, other.Close())
	conflict := mk("conflict")
	rel, err := filepath.Rel(home, lib.shot.MediaOriginalPath)
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(filepath.Join(conflict, rel)), 0o755))
	must(t, os.WriteFile(filepath.Join(conflict, rel), []byte("user image"), 0o644))
	blocked := mk("blocked")
	must(t, os.Mkdir(filepath.Join(blocked, "locked"), 0o555))
	occupied := mk("occupied")
	must(t, os.WriteFile(filepath.Join(occupied, "media"), []byte("a file"), 0o644))

	settle(t, lib.store)
	before, outsideBefore := snapshot(t, root), snapshot(t, outside)
	ok := volumeInfo{Available: 1 << 40}
	cases := []struct {
		name, target string
		volume       volumeInfo
		want         error
	}{
		{"空路径", "  ", ok, ErrInvalidTarget},
		{"相对路径", "relative/dir", ok, ErrInvalidTarget},
		{"源目录自身", home, ok, ErrInvalidTarget},
		{"大小写不同的源目录", filepath.Join(root, "amberclipper"), ok, ErrInvalidTarget},
		{"源的子目录", filepath.Join(home, "media", "sub", "deep"), ok, ErrInvalidTarget},
		{"源的父目录", root, ok, ErrInvalidTarget},
		{"指向源的符号链接", link, ok, ErrInvalidTarget},
		{"符号链接内的子目录", filepath.Join(link, "sub"), ok, ErrInvalidTarget},
		{"失效的符号链接", filepath.Join(dangling, "x"), ok, ErrInvalidTarget},
		{"普通文件", plain, ok, ErrInvalidTarget},
		{"普通文件之下", filepath.Join(plain, "x"), ok, ErrInvalidTarget},
		{"已有资料库", filepath.Join(outside, "library"), ok, ErrTargetHasLibrary},
		{"同名图片", conflict, ok, ErrTargetConflict},
		{"同名文件占用目录", occupied, ok, ErrTargetConflict},
		{"没有写权限", filepath.Join(blocked, "locked", "new"), ok, ErrTargetNotWritable},
		{"网络卷", filepath.Join(outside, "n"), volumeInfo{Available: 1 << 40, Network: true}, ErrNetworkVolume},
		{"只读卷", filepath.Join(outside, "r"), volumeInfo{Available: 1 << 40, ReadOnly: true}, ErrTargetReadOnly},
		{"空间不足", filepath.Join(outside, "s"), volumeInfo{Available: 1000}, ErrInsufficientSpace},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lib.svc.volume = func(string) (volumeInfo, error) { return tc.volume, nil }
			_, err := lib.svc.Migrate(context.Background(), tc.target, nil)
			var failure *Failure
			if !errors.Is(err, tc.want) || !errors.As(err, &failure) || failure.Phase != PhasePrecheck {
				t.Errorf("期望 %v，实际 %v", tc.want, err)
			}
		})
	}

	// 空间门槛为总量的 1.25 倍：恰好满足可以通过，少一个字节则拒绝。
	lib.svc.volume = func(string) (volumeInfo, error) { return ok, nil }
	plan, err := lib.svc.Precheck(context.Background(), filepath.Join(outside, "s"))
	must(t, err)
	if want := uint64(plan.TotalBytes) + uint64(plan.TotalBytes)/4; plan.RequiredBytes != want || plan.TotalBytes < 4_500_000 {
		t.Errorf("空间要求不符: %+v", plan)
	}
	for _, short := range []uint64{0, 1} {
		lib.svc.volume = func(string) (volumeInfo, error) { return volumeInfo{Available: plan.RequiredBytes - short}, nil }
		_, err := lib.svc.Precheck(context.Background(), filepath.Join(outside, "s"))
		var space *SpaceError
		if (short == 1) != errors.As(err, &space) {
			t.Errorf("差 %d 字节时结果不符: %v", short, err)
		}
	}
	settle(t, lib.store)
	assertSame(t, "源目录", before, snapshot(t, root))
	assertSame(t, "目标", outsideBefore, snapshot(t, outside))
	lib.assertUsable(t, home)
}

/**
 * TestDiskFullDuringCopy 验证预检之后空间被其他程序占满时，错误可识别且完整回滚。
 */
func TestDiskFullDuringCopy(t *testing.T) {
	t.Parallel()
	lib := newLibrary(t, t.TempDir())
	lib.svc.hook = func(point, path string) error {
		if point == "copy-file" && strings.HasPrefix(path, "models") {
			return &os.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
		}
		return nil
	}
	target := filepath.Join(t.TempDir(), "x")
	if _, err := lib.svc.Migrate(context.Background(), target, nil); !errors.Is(err, ErrInsufficientSpace) {
		t.Errorf("应识别为空间不足: %v", err)
	}
	if exists(target) {
		t.Errorf("目标应清理干净")
	}
	lib.assertUsable(t, lib.dir)
}

/**
 * TestTamperedCopyIsRejected 验证校验阶段真的重新读取副本：复制之后任意一个字节变化都会中止。
 */
func TestTamperedCopyIsRejected(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"models/ocr/demo/det.onnx", storage.DefaultDatabaseFileName} {
		lib := newLibrary(t, t.TempDir())
		target := filepath.Join(t.TempDir(), "x")
		lib.svc.hook = func(point, _ string) error {
			if point != "verify" {
				return nil
			}
			staged, err := filepath.Glob(filepath.Join(target, stagingPrefix+"*", rel))
			if err != nil || len(staged) != 1 {
				t.Fatalf("找不到副本: %v", staged)
			}
			f, err := os.OpenFile(staged[0], os.O_RDWR, 0)
			must(t, err)
			defer f.Close()
			b := make([]byte, 1)
			_, err = f.ReadAt(b, 4000)
			must(t, err)
			b[0] ^= 0xff
			_, err = f.WriteAt(b, 4000)
			return err
		}
		if _, err := lib.svc.Migrate(context.Background(), target, nil); !errors.Is(err, ErrVerifyFailed) {
			t.Errorf("%s 被改动后应校验失败: %v", rel, err)
		}
		if exists(target) {
			t.Errorf("目标应清理干净")
		}
		lib.assertUsable(t, lib.dir)
	}
}

/**
 * TestDamagedSourceMediaDoesNotBlock 验证早已丢失、损坏、无法读取的图片以及符号链接、临时文件只被记录，迁移照常完成。
 */
func TestDamagedSourceMediaDoesNotBlock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	add := func(shade uint8) *domain.ClipItem {
		item := imageClip(t, lib.store, testPNG(t, shade))
		must(t, lib.store.Clips().Create(ctx, item))
		return item
	}
	rel := func(p string) string { r, _ := filepath.Rel(home, p); return r }
	missing, damaged, unreadable := add(31), add(32), add(33)
	must(t, os.Remove(missing.MediaOriginalPath))
	must(t, os.WriteFile(damaged.MediaOriginalPath, []byte("bit rot"), 0o644))
	must(t, os.Chmod(unreadable.MediaThumbPath, 0))
	originals := lib.store.Media().OriginalsDir()
	must(t, os.Symlink("/etc/hosts", filepath.Join(originals, "outside.png")))
	must(t, syscall.Mkfifo(filepath.Join(originals, "pipe"), 0o600))
	must(t, os.WriteFile(filepath.Join(originals, ".tmp-123"), []byte("half written plaintext"), 0o600))
	external := filepath.Join(t.TempDir(), "不在资料库.png")
	must(t, os.WriteFile(external, []byte("x"), 0o644))
	_, err := lib.store.DB().Exec(`UPDATE clip_items SET media_thumb_path = ? WHERE id = ?`, external, missing.ID)
	must(t, err)

	target := filepath.Join(t.TempDir(), "x")
	res, err := lib.svc.Migrate(ctx, target, nil)
	must(t, err)
	if want := []string{rel(missing.MediaOriginalPath), rel(unreadable.MediaThumbPath)}; !slices.Equal(res.MissingMedia, want) {
		t.Errorf("丢失的图片应列出: %v", res.MissingMedia)
	}
	if want := []string{rel(damaged.MediaOriginalPath)}; !slices.Equal(res.DamagedMedia, want) {
		t.Errorf("损坏的图片应列出: %v", res.DamagedMedia)
	}
	reasons := map[string]SkipReason{}
	for _, f := range res.Skipped {
		reasons[filepath.Base(f.Path)] = f.Reason
	}
	want := map[string]SkipReason{
		"outside.png": SkipSymlink, "pipe": SkipIrregular, ".tmp-123": SkipTemporary,
		filepath.Base(unreadable.MediaThumbPath): SkipUnreadable,
	}
	if fmt.Sprint(reasons) != fmt.Sprint(want) {
		t.Errorf("跳过的文件不符: %v", reasons)
	}
	if raw, err := os.ReadFile(filepath.Join(target, rel(damaged.MediaOriginalPath))); err != nil || string(raw) != "bit rot" {
		t.Errorf("损坏的图片也应原样迁移: %q err=%v", raw, err)
	}
	row, err := lib.store.Clips().GetByID(ctx, missing.ID)
	if err != nil || row.MediaThumbPath != external {
		t.Errorf("资料库之外的路径不应改写: %+v err=%v", row, err)
	}
	if hits := filesWith(t, target, "half written plaintext"); len(hits) != 0 {
		t.Errorf("临时明文不应复制: %v", hits)
	}
	lib.assertUsable(t, target)
}

/**
 * TestReferencedSymlinkAborts 验证图片仍可读取、只是经由符号链接存放时中止迁移，不会悄悄丢掉它们。
 */
func TestReferencedSymlinkAborts(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lib := newLibrary(t, home)
	elsewhere := filepath.Join(t.TempDir(), "media")
	must(t, os.Rename(filepath.Join(home, "media"), elsewhere))
	must(t, os.Symlink(elsewhere, filepath.Join(home, "media")))
	if _, err := lib.svc.Migrate(context.Background(), filepath.Join(t.TempDir(), "x"), nil); !errors.Is(err, ErrVerifyFailed) {
		t.Errorf("引用的图片没有进入副本时应中止: %v", err)
	}
	lib.assertUsable(t, home)
}

/**
 * TestSourceLostDuringCopy 验证源磁盘在复制途中断开时中止，不会把它当作「许多图片损坏」而继续完成。
 */
func TestSourceLostDuringCopy(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	lib := newLibrary(t, home)
	lib.svc.bootstrapDir = filepath.Join(root, "boot")
	lib.svc.hook = func(point, path string) error {
		if point == "copy-file" && strings.HasPrefix(path, "media") && exists(home) {
			return os.Rename(home, home+"-offline")
		}
		return nil
	}
	_, err := lib.svc.Migrate(context.Background(), filepath.Join(root, "x"), nil)
	var failure *Failure
	if !errors.Is(err, ErrSourceUnavailable) || !errors.As(err, &failure) || failure.Phase != PhaseCopy {
		t.Errorf("源断开时应立即中止: %v", err)
	}
	if exists(filepath.Join(root, "x")) {
		t.Errorf("目标应清理干净")
	}
	must(t, os.Rename(home+"-offline", home))
	lib.assertUsable(t, home)
}

/**
 * TestTargetLostDuringCopy 验证目标磁盘中途断开时如实报告回滚未完成，重新连接后残留的明文副本会被清理。
 */
func TestTargetLostDuringCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lib := newLibrary(t, t.TempDir())
	volume := filepath.Join(t.TempDir(), "disk")
	must(t, os.Mkdir(volume, 0o755))
	lib.svc.hook = func(point, path string) error {
		if point == "copy-file" && strings.HasPrefix(path, "models") {
			return os.Rename(volume, volume+"-offline")
		}
		return nil
	}
	_, err := lib.svc.Migrate(ctx, filepath.Join(volume, "x"), nil)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Phase != PhaseCopy || failure.Rollback == nil {
		t.Fatalf("应报告回滚未完成: %v", err)
	}
	lib.assertUsable(t, lib.dir)
	must(t, os.Rename(volume+"-offline", volume))
	if len(filesWith(t, volume, publicText)) == 0 {
		t.Fatalf("前提不成立：磁盘上应有残留副本")
	}
	if rec, err := lib.svc.Recover(ctx); err != nil || len(rec.RolledBack) != 1 {
		t.Errorf("重新连接后应清理: %+v err=%v", rec, err)
	}
	if entries, _ := os.ReadDir(volume); len(entries) != 0 {
		t.Errorf("不应留下副本: %v", entries)
	}
	assertNoLeftovers(t, lib.dir)
}

/**
 * TestDamagedSourceDatabaseIsReported 验证源数据库本身损坏时给出可与副本校验失败区分的错误。
 */
func TestDamagedSourceDatabaseIsReported(t *testing.T) {
	t.Parallel()
	lib := newLibrary(t, t.TempDir())
	_, err := lib.store.DB().Exec(`UPDATE clip_items_fts_data SET block = x'00000004ffffffff' WHERE id > 10`)
	must(t, err)
	target := filepath.Join(t.TempDir(), "x")
	if _, err := lib.svc.Migrate(context.Background(), target, nil); !errors.Is(err, ErrSourceDamaged) {
		t.Errorf("应指出源数据库损坏: %v", err)
	}
	if exists(target) {
		t.Errorf("目标应清理干净")
	}
}

/**
 * TestAliasedSourcePathsAreRewritten 验证资料库曾经由另一种路径写法打开时，两种写法的图片路径都会改写。
 */
func TestAliasedSourcePathsAreRewritten(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), "real")
	lib := newLibrary(t, home)
	link := filepath.Join(t.TempDir(), "alias")
	must(t, os.Symlink(home, link))
	rel, err := filepath.Rel(home, lib.shot.MediaThumbPath)
	must(t, err)
	_, err = lib.store.DB().Exec(`UPDATE clip_items SET media_thumb_path = ? WHERE id = ?`, filepath.Join(link, rel), lib.shot.ID)
	must(t, err)
	target := filepath.Join(t.TempDir(), "x")
	res, err := lib.svc.Migrate(ctx, target, nil)
	must(t, err)
	if len(res.MissingMedia) != 0 {
		t.Errorf("不应有丢失: %v", res.MissingMedia)
	}
	row, err := lib.store.Clips().GetByID(ctx, lib.shot.ID)
	if err != nil || row.MediaThumbPath != filepath.Join(target, rel) {
		t.Errorf("经由符号链接的路径应改写: %+v err=%v", row, err)
	}
}

/**
 * TestRetiredDirectoryForgetsPrivateContent 验证旧目录不会成为私密内容的永久明文副本：
 * 敏感凭证在迁移完成后立即清除；此后移入私密分组的条目从新旧两处一并清除；其余历史保留；清理过的旧库仍可删除。
 */
func TestRetiredDirectoryForgetsPrivateContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	secret, later := textClip(secretText), imageClip(t, lib.store, testPNG(t, 77))
	expires := time.Now().Add(time.Hour)
	secret.IsSecret, secret.ExpiresAt = true, &expires
	later.OCRText = "LATERSEALED5150"
	must(t, lib.store.Clips().Create(ctx, secret))
	must(t, lib.store.Clips().Create(ctx, later))
	backup := filepath.Join(home, "backups", "amberclipper.v4.20270101.bak.db")
	must(t, os.Remove(backup))
	_, err := lib.store.DB().Exec(fmt.Sprintf(`VACUUM INTO '%s'`, backup))
	must(t, err)
	oldImage := later.MediaOriginalPath

	target := filepath.Join(t.TempDir(), "x")
	res, err := lib.svc.Migrate(ctx, target, nil)
	must(t, err)
	if hits := filesWith(t, home, secretText); len(hits) != 0 {
		t.Errorf("旧目录不应保留敏感凭证: %v", hits)
	}
	if got, err := lib.store.Clips().GetByID(ctx, secret.ID); err != nil || got.ContentText != secretText {
		t.Errorf("新库中尚未到期的凭证应保留: err=%v", err)
	}
	if len(filesWith(t, home, "LATERSEALED5150")) == 0 || !exists(oldImage) {
		t.Fatalf("移入私密分组之前，旧目录应保留普通历史")
	}

	row, err := lib.store.Clips().GetByID(ctx, later.ID)
	must(t, err)
	must(t, lib.vault.EncryptClipItem(ctx, lib.board, row))
	for _, dir := range []string{home, target} {
		if hits := filesWith(t, dir, "LATERSEALED5150"); len(hits) != 0 {
			t.Errorf("移入私密分组后不应再有明文: %v", hits)
		}
		if hits := filesWith(t, dir, string(testPNG(t, 77))); len(hits) != 0 {
			t.Errorf("移入私密分组后不应再有明文图片: %v", hits)
		}
		if len(filesWith(t, dir, publicText)) == 0 {
			t.Errorf("其余历史应保留在 %s", dir)
		}
	}

	removal, err := lib.svc.RemoveOldData(ctx, res)
	if err != nil || len(removal.Kept) != 0 || exists(filepath.Join(home, storage.DefaultDatabaseFileName)) || exists(backup) {
		t.Errorf("由本应用清理过的旧库仍应能删除: %+v err=%v", removal, err)
	}
	lib.vault.LockAll()
}

/**
 * TestRemoveOldDataKeepsForeignContent 验证只删除清单内且未变化的文件，并拒绝删除正在使用的目录。
 */
func TestRemoveOldDataKeepsForeignContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	target := filepath.Join(t.TempDir(), "x")
	res, err := lib.svc.Migrate(ctx, target, nil)
	must(t, err)

	if _, err := lib.svc.RemoveOldData(ctx, &Result{SourceDir: target, Files: res.Files}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("不应删除正在使用的目录: %v", err)
	}
	model := filepath.Join(home, "models", "ocr", "demo", "det.onnx")
	must(t, os.WriteFile(model, []byte("user edited"), 0o644))
	foreign := filepath.Join(home, "media", "originals", "用户放入.png")
	must(t, os.WriteFile(foreign, []byte("mine"), 0o644))
	// 受管目录被换成指向别处的符号链接，删除不得越界。
	victim := filepath.Join(t.TempDir(), "victim")
	must(t, os.Rename(filepath.Join(home, "backups"), victim))
	must(t, os.Symlink(victim, filepath.Join(home, "backups")))
	forged := *res
	outside := filepath.Join(t.TempDir(), "outside.txt")
	must(t, os.WriteFile(outside, nil, 0o644))
	up, err := filepath.Rel(home, outside)
	must(t, err)
	forged.Files = append(slices.Clone(res.Files),
		FileRecord{Path: up, SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"})

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := lib.svc.RemoveOldData(canceled, &forged); !errors.Is(err, context.Canceled) {
		t.Errorf("取消应生效: %v", err)
	}
	removal, err := lib.svc.RemoveOldData(ctx, &forged)
	if err == nil {
		t.Errorf("越界路径应报告错误")
	}
	kept := map[string]SkipReason{}
	for _, f := range removal.Kept {
		kept[f.Path] = f.Reason
	}
	if kept["models/ocr/demo/det.onnx"] != SkipModified || kept["backups/amberclipper.v4.20270101.bak.db"] != SkipFailed || kept[up] != SkipFailed {
		t.Errorf("应列出保留的文件: %v", kept)
	}
	entries, _ := os.ReadDir(victim)
	for _, p := range []string{model, foreign, outside, filepath.Join(home, storage.BootstrapFileName), filepath.Join(home, "用户笔记.txt")} {
		if !exists(p) {
			t.Errorf("不应删除 %s", p)
		}
	}
	if len(entries) != 1 {
		t.Errorf("符号链接指向的内容不应删除")
	}
	if exists(filepath.Join(home, storage.DefaultDatabaseFileName)) || exists(lib.shot.MediaOriginalPath) {
		t.Errorf("清单内未变化的文件应删除")
	}
	lib.assertUsable(t, target)
}

/**
 * TestConcurrentUse 在持续写入与重复发起迁移的同时完成迁移，验证没有写入丢失，主要由竞态检测器把关。
 */
func TestConcurrentUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	target := filepath.Join(t.TempDir(), "x")
	const workers, each = 3, 20
	var wg sync.WaitGroup
	started := make(chan struct{}, workers*each)
	for w := range workers {
		wg.Go(func() {
			for i := range each {
				saved, err := lib.store.Media().SaveImage(testPNG(t, uint8(100+w*each+i)))
				if err != nil {
					t.Errorf("save: %v", err)
					return
				}
				if err := lib.store.Clips().Create(ctx, &domain.ClipItem{
					ContentType: domain.ContentTypeImage, ContentHash: saved.ContentHash,
					MediaOriginalPath: saved.OriginalPath, MediaThumbPath: saved.ThumbPath,
				}); err != nil {
					t.Errorf("create: %v", err)
				}
				started <- struct{}{}
			}
		})
	}
	for range workers {
		<-started
	}
	other := newService(t, lib.store, home)
	var once sync.Once
	_, err := lib.svc.Migrate(ctx, target, func(p Progress) {
		if p.Phase != PhaseCopy {
			return
		}
		once.Do(func() {
			if _, err := lib.svc.Recover(ctx); !errors.Is(err, ErrMigrationRunning) {
				t.Errorf("迁移期间不应执行清理: %v", err)
			}
		})
		if p.CurrentFile != "" {
			if _, err := other.Recover(ctx); !errors.Is(err, ErrMigrationRunning) {
				t.Errorf("其他实例不应清理进行中的暂存目录: %v", err)
			}
		}
	})
	must(t, err)
	wg.Wait()
	paths, err := firstColumn(ctx, lib.store.DB(), `SELECT media_original_path FROM clip_items WHERE is_encrypted = 0 AND media_original_path != ''`)
	if err != nil || len(paths) != workers*each+1 {
		t.Fatalf("应有 %d 张图片，实际 %d err=%v", workers*each+1, len(paths), err)
	}
	for _, p := range paths {
		if !pathInside(target, p) || !exists(p) {
			t.Errorf("图片未迁入新目录: %s", p)
		}
	}
}
