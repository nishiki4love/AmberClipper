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
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * seal 把已经入库的条目移入私密分组。
 */
func (l *library) seal(t *testing.T, id int64) error {
	t.Helper()
	ctx := context.Background()
	row, err := l.store.Clips().GetByID(ctx, id)
	must(t, err)
	if !l.vault.IsUnlocked(l.board) {
		must(t, l.vault.Unlock(ctx, l.board, []byte(vaultPass)))
	}
	return l.vault.EncryptClipItem(ctx, l.board, row)
}

/**
 * reopen 模拟重启：关闭资料库并按引导文件重新打开。
 */
func (l *library) reopen(t *testing.T) {
	t.Helper()
	must(t, l.store.Close())
	dir, err := storage.ResolveDataDir(l.dir)
	must(t, err)
	store, err := storage.Open(dir)
	must(t, err)
	t.Cleanup(func() { _ = store.Close() })
	l.store, l.vault, l.svc = store, newVault(store), newService(t, store, l.dir)
}

func (l *library) create(t *testing.T, item *domain.ClipItem) *domain.ClipItem {
	t.Helper()
	must(t, l.store.Clips().Create(context.Background(), item))
	return item
}

func (l *library) oldData(t *testing.T, dir string) (OldData, bool) {
	t.Helper()
	list, err := l.svc.ListOldData(context.Background())
	must(t, err)
	for _, d := range list {
		if d.Dir == dir {
			return d, true
		}
	}
	return OldData{}, false
}

/**
 * TestReusedOldLibraryIsNeverRewritten 验证旧目录被临时使用过之后视为独立的资料库：其中主键与新库相同的条目、图片、
 * 队列与冲突副本都不会被新库的加密操作改动，也不能由应用移除，只提示其中可能还有同内容的明文。
 * 旧库异常退出留下的日志保持原样，之后仍能完整打开。
 */
func TestReusedOldLibraryIsNeverRewritten(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ crash, dropBootstrap bool }{
		"正常退出": {}, "异常退出留下日志": {crash: true}, "没有引导文件可供判断": {dropBootstrap: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			home := t.TempDir()
			lib := newLibrary(t, home)
			early := lib.create(t, textClip("EARLYTEXT6001"))
			_, err := lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "x"), nil)
			must(t, err)

			boot := filepath.Join(home, storage.BootstrapFileName)
			bootRaw, err := os.ReadFile(boot)
			must(t, err)
			if tc.dropBootstrap {
				must(t, os.Remove(boot))
			}
			temp, err := storage.Open(home)
			must(t, err)
			defer temp.Close()
			mine := imageClip(t, temp, testPNG(t, 201))
			mine.OCRText = "TEMPONLY6002"
			must(t, temp.Clips().Create(ctx, mine))
			must(t, temp.Queue().Enqueue(ctx, []domain.PasteQueueItem{{ContentText: "TEMPQUEUE6003"}}))
			dbPath := filepath.Join(home, storage.DefaultDatabaseFileName)
			if tc.crash {
				// 关闭会写回日志，这里取关闭之前的文件还原，与进程被强制结束后的磁盘状态一致。
				db, err := os.ReadFile(dbPath)
				must(t, err)
				wal, err := os.ReadFile(dbPath + "-wal")
				must(t, err)
				must(t, temp.Close())
				must(t, os.WriteFile(dbPath, db, 0o600))
				must(t, os.WriteFile(dbPath+"-wal", wal, 0o600))
			}
			must(t, temp.Close())
			must(t, os.WriteFile(boot, bootRaw, 0o600))
			before := snapshot(t, home)

			other := lib.create(t, textClip("NEWLIBRARY6004"))
			if other.ID != mine.ID {
				t.Fatalf("前提不成立：两份库的新条目主键应相同 %d %d", other.ID, mine.ID)
			}
			must(t, lib.seal(t, other.ID))
			must(t, lib.seal(t, early.ID))
			assertSame(t, "旧库", before, snapshot(t, home))

			lib.reopen(t)
			old, ok := lib.oldData(t, home)
			if !ok || !old.Independent || !old.MayHoldPlaintext || old.PendingCleanup || !old.Available {
				t.Errorf("应登记为独立资料库并提示: %+v", old)
			}
			if _, err := lib.svc.RemoveOldDir(ctx, home); !errors.Is(err, ErrOldDataIndependent) {
				t.Errorf("不应移除被使用过的旧库: %v", err)
			}
			assertSame(t, "旧库", before, snapshot(t, home))

			again, err := storage.Open(home)
			must(t, err)
			defer again.Close()
			if row, err := again.Clips().GetByID(ctx, mine.ID); err != nil || row.OCRText != "TEMPONLY6002" || !exists(row.MediaOriginalPath) {
				t.Errorf("临时使用期间的图片条目应完整保留: %+v err=%v", row, err)
			}
			if items, err := again.Queue().ListPending(ctx); err != nil || !slices.ContainsFunc(items, func(q domain.PasteQueueItem) bool { return q.ContentText == "TEMPQUEUE6003" }) {
				t.Errorf("队列应完整保留: %+v err=%v", items, err)
			}
			if problems, err := firstColumn(ctx, again.DB(), `PRAGMA integrity_check`); err != nil || !slices.Equal(problems, []string{"ok"}) {
				t.Errorf("旧库应能正常打开: %v err=%v", problems, err)
			}
		})
	}
}

/**
 * TestUnflushedLogMarksOldLibraryAsUsed 验证旧库的改动只存在于日志、主文件一个字节未变时同样视为被使用过。
 * 此时替换主文件会让日志与之不匹配，旧库从此无法打开。
 */
func TestUnflushedLogMarksOldLibraryAsUsed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	item := lib.create(t, textClip("LOGONLY6050"))
	_, err := lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "x"), nil)
	must(t, err)

	dbPath := filepath.Join(home, storage.DefaultDatabaseFileName)
	db, err := sql.Open("sqlite", dbPath)
	must(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('probe', hex(randomblob(9000)), 1)`)
	must(t, err)
	main, err := os.ReadFile(dbPath)
	must(t, err)
	wal, err := os.ReadFile(dbPath + "-wal")
	must(t, err)
	must(t, db.Close())
	must(t, os.WriteFile(dbPath, main, 0o600))
	must(t, os.WriteFile(dbPath+"-wal", wal, 0o600))
	before := snapshot(t, home)

	must(t, lib.seal(t, item.ID))
	assertSame(t, "旧库", before, snapshot(t, home))
	if old, _ := lib.oldData(t, home); !old.Independent || !old.MayHoldPlaintext {
		t.Errorf("应登记并提示: %+v", old)
	}
	again, err := storage.Open(home)
	must(t, err)
	defer again.Close()
	if value, err := again.Settings().GetRaw(ctx, "probe"); err != nil || len(value) != 18000 {
		t.Errorf("日志中的内容应完整: %d err=%v", len(value), err)
	}
}

/**
 * TestScrubKeepsUnrelatedRowsInOldLibrary 验证旧库没有被使用过时，清理只移除同一条目与同一内容，其余队列与冲突副本保留。
 */
func TestScrubKeepsUnrelatedRowsInOldLibrary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	target := lib.create(t, textClip("SEALTARGET6101"))
	must(t, lib.store.Queue().Enqueue(ctx, []domain.PasteQueueItem{
		{ClipItemID: &target.ID, ContentText: "SEALTARGET6101 linked"}, {ContentText: "SEALTARGET6101"}, {ContentText: "QUEUEKEEP6102"},
	}))
	must(t, lib.store.Sync().ApplyRemote(ctx, func(tx *storage.SyncTx) error {
		for i, text := range []string{"SEALTARGET6101", "CONFLICTKEEP6103"} {
			item := textClip(text)
			if err := tx.AddConflict(&domain.SyncConflict{Meta: domain.SyncMeta{UUID: fmt.Sprintf("22222222-2222-4222-8222-22222222222%d", i)}, Item: *item}); err != nil {
				return err
			}
		}
		return nil
	}))
	_, err := lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "x"), nil)
	must(t, err)
	// 移动之后改过正文再移入，旧库里的旧版本只能依靠同步标识找到。
	edited, err := lib.store.Clips().GetByID(ctx, target.ID)
	must(t, err)
	edited.ContentText, edited.Title = "EDITEDTEXT6104", "EDITEDTEXT6104"
	edited.ContentHash = textClip("EDITEDTEXT6104").ContentHash
	must(t, lib.store.Clips().Update(ctx, edited))
	must(t, lib.seal(t, target.ID))

	if hits := filesWith(t, home, "SEALTARGET6101"); len(hits) != 0 {
		t.Errorf("同一条目与同内容应从旧库清除: %v", hits)
	}
	for _, keep := range []string{"QUEUEKEEP6102", "CONFLICTKEEP6103", publicText} {
		if len(filesWith(t, home, keep)) == 0 {
			t.Errorf("无关内容 %s 应保留", keep)
		}
	}
	if old, ok := lib.oldData(t, home); !ok || old.Independent || old.PendingCleanup || old.MayHoldPlaintext {
		t.Errorf("由本应用清理过的旧库不应视为被使用过: %+v", old)
	}
}

/**
 * TestOfflineOldDirectoryIsCleanedLater 验证旧目录离线时移入私密分组会如实报告并持久登记，
 * 重启多次、甚至私密条目已经删除之后，重新连接仍能清除旧目录中的明文，登记本身不泄露内容哈希。
 */
func TestOfflineOldDirectoryIsCleanedLater(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	volume := filepath.Join(t.TempDir(), "移动硬盘")
	first := filepath.Join(volume, "库")
	_, err := lib.svc.Migrate(ctx, first, nil)
	must(t, err)
	text, shot := lib.create(t, textClip("OFFLINEPLAIN7788")), lib.create(t, imageClip(t, lib.store, testPNG(t, 88)))
	hash := text.ContentHash
	_, err = lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "本机"), nil)
	must(t, err)
	must(t, os.Rename(volume, volume+"-offline"))

	for _, id := range []int64{text.ID, shot.ID} {
		if err := lib.seal(t, id); !errors.Is(err, domain.ErrPlaintextResidue) || !errors.Is(err, storage.ErrRetiredOffline) {
			t.Errorf("旧目录离线时应报告清理未完成: %v", err)
		}
	}
	if hits := filesWith(t, lib.store.BaseDir(), hash); len(hits) != 0 {
		t.Errorf("待办不应保存可以直接比对的哈希: %v", hits)
	}
	if _, err := lib.store.Clips().HardDelete(ctx, []int64{text.ID}); err != nil {
		t.Fatal(err)
	}
	lib.reopen(t)
	if old, ok := lib.oldData(t, first); !ok || old.Available || !old.PendingCleanup || !old.MayHoldPlaintext {
		t.Errorf("离线的旧目录应保持待办: %+v", old)
	}
	if _, err := lib.svc.RemoveOldDir(ctx, first); !errors.Is(err, ErrOldDataOffline) {
		t.Errorf("离线时不应声称已经移除: %v", err)
	}

	must(t, os.Rename(volume+"-offline", volume))
	if len(filesWith(t, volume, "OFFLINEPLAIN7788")) == 0 {
		t.Fatalf("前提不成立：旧目录应仍有明文")
	}
	lib.reopen(t)
	if err := lib.store.ResidueRecoveryError(); err != nil {
		t.Errorf("重新连接后应补做完成: %v", err)
	}
	for _, needle := range []string{"OFFLINEPLAIN7788", string(testPNG(t, 88))} {
		if hits := filesWith(t, volume, needle); len(hits) != 0 {
			t.Errorf("重新连接后明文应清除: %v", hits)
		}
	}
	if len(filesWith(t, volume, publicText)) == 0 {
		t.Errorf("其余历史应保留")
	}
	if old, _ := lib.oldData(t, first); old.PendingCleanup || old.MayHoldPlaintext || !old.Available {
		t.Errorf("完成后应销账: %+v", old)
	}
}

/**
 * TestInterruptedRemovalContinues 验证移除旧数据中途退出之后，剩余图片仍接受私密内容清理，重启后可以继续移除，
 * 移除完毕即可迁回默认位置。中途建立的新资料库与用户自己的文件不受影响。
 */
func TestInterruptedRemovalContinues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	shot := lib.create(t, imageClip(t, lib.store, testPNG(t, 99)))
	oldShot := shot.MediaOriginalPath
	target := filepath.Join(t.TempDir(), "x")
	_, err := lib.svc.Migrate(ctx, target, nil)
	must(t, err)

	boom := errors.New("quit")
	lib.svc.hook = func(point, path string) error {
		if point == "remove-file" && path != storage.DefaultDatabaseFileName {
			return boom
		}
		return nil
	}
	if _, err := lib.svc.RemoveOldDir(ctx, home); !errors.Is(err, boom) {
		t.Fatalf("应在数据库之后中断: %v", err)
	}
	if exists(filepath.Join(home, storage.DefaultDatabaseFileName)) || !exists(oldShot) {
		t.Fatalf("前提不成立：应只剩图片")
	}
	lib.reopen(t)
	// 名称与私密图片的哈希相同、内容却是用户自己的文件，不在清单里。
	lookalike := strings.TrimSuffix(oldShot, ".png") + ".gif"
	must(t, os.WriteFile(lookalike, []byte("mine too"), 0o600))
	must(t, lib.seal(t, shot.ID))
	if hits := filesWith(t, home, string(testPNG(t, 99))); len(hits) != 0 {
		t.Errorf("没有数据库的旧目录同样应清除私密图片: %v", hits)
	}
	if !exists(filepath.Join(home, "media", "originals", filepath.Base(lib.shot.MediaOriginalPath))) {
		t.Errorf("其余图片应留待继续移除")
	}
	foreign := filepath.Join(home, "media", "originals", strings.Repeat("a", 64)+".png")
	must(t, os.WriteFile(foreign, []byte("mine"), 0o600))

	old, ok := lib.oldData(t, home)
	if !ok || !old.Removing || old.Independent {
		t.Fatalf("重启后应能得知移除没有完成: %+v", old)
	}
	if _, err := lib.svc.RemoveOldDir(ctx, home); err != nil {
		t.Fatalf("应能继续移除: %v", err)
	}
	for _, p := range []string{foreign, lookalike} {
		if err := os.Remove(p); err != nil {
			t.Errorf("用户自己的文件应保留: %v", err)
		}
	}
	left, err := os.ReadDir(filepath.Join(home, "media", "originals"))
	must(t, err)
	if len(left) != 0 || exists(filepath.Join(home, "backups")) || !exists(filepath.Join(home, "用户笔记.txt")) {
		t.Errorf("应只移除清单内的文件: %v", left)
	}
	if _, ok := lib.oldData(t, home); ok {
		t.Errorf("移除完毕后不应再列出")
	}
	if _, err := lib.svc.RemoveOldDir(ctx, home); !errors.Is(err, ErrOldDataUnknown) {
		t.Errorf("重复移除应说明已不在列: %v", err)
	}
	_, err = lib.svc.Migrate(ctx, home, nil)
	must(t, err)
	lib.reopen(t)
	if row, err := lib.store.Clips().GetByID(ctx, lib.shot.ID); err != nil || !pathInside(home, row.MediaOriginalPath) || !exists(row.MediaOriginalPath) {
		t.Errorf("应已恢复默认位置: %+v err=%v", row, err)
	}
}

/**
 * TestRemovalSparesLibraryCreatedMeanwhile 验证移除中断后该目录又新建了资料库时，继续移除会停下，不触碰新库正在引用的图片。
 */
func TestRemovalSparesLibraryCreatedMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	_, err := lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "x"), nil)
	must(t, err)
	lib.svc.hook = func(point, path string) error {
		if point == "remove-file" && path != storage.DefaultDatabaseFileName {
			return context.Canceled
		}
		return nil
	}
	_, err = lib.svc.RemoveOldDir(ctx, home)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fresh, err := storage.Open(home)
	must(t, err)
	item := imageClip(t, fresh, lib.plain)
	must(t, fresh.Clips().Create(ctx, item))
	must(t, fresh.Close())
	lib.svc.hook = func(string, string) error { return nil }
	if _, err := lib.svc.RemoveOldDir(ctx, home); !errors.Is(err, ErrOldDataIndependent) {
		t.Errorf("应识别为另一份资料库: %v", err)
	}
	must(t, lib.seal(t, lib.shot.ID))
	if !exists(item.MediaOriginalPath) {
		t.Errorf("新资料库引用的图片不应删除")
	}
}

/**
 * TestCommittedMigrationIsNeverRolledBack 验证收尾一直没有完成的迁移在之后又迁往别处时，仍按已提交处理，当时的目标目录完整保留；
 * 引导文件的历史丢失时，依靠数据库本身的变化识别它曾经被使用。
 */
func TestCommittedMigrationIsNeverRolledBack(t *testing.T) {
	t.Parallel()
	for name, loseHistory := range map[string]bool{"按引导文件历史判断": false, "引导文件历史丢失": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			home := t.TempDir()
			lib := newLibrary(t, home)
			stuck := func(point, _ string) error {
				if point == "switched" {
					return errors.New("cleanup failed")
				}
				return nil
			}
			lib.svc.hook = stuck
			mid, last := filepath.Join(t.TempDir(), "mid"), filepath.Join(t.TempDir(), "last")
			_, err := lib.svc.Migrate(ctx, mid, nil)
			must(t, err)
			lib.create(t, textClip("MIDCONTENT6201"))
			res, err := lib.svc.Migrate(ctx, last, nil)
			if err != nil || len(res.Warnings) == 0 {
				t.Fatalf("前提不成立：收尾应失败 %+v err=%v", res, err)
			}
			before := snapshot(t, mid)
			if loseHistory {
				must(t, storage.WriteBootstrap(home, last))
				boot := filepath.Join(home, storage.BootstrapFileName)
				must(t, os.WriteFile(boot, []byte(fmt.Sprintf(`{"version":1,"data_dir":%q}`, last)), 0o600))
			}

			lib.reopen(t)
			rec, err := lib.svc.Recover(ctx)
			if err != nil || len(rec.RolledBack) != 0 || len(rec.Completed) != 1 || rec.Completed[0].TargetDir != last {
				t.Fatalf("已提交的迁移不应回滚: %+v err=%v", rec, err)
			}
			if loseHistory {
				if !slices.Equal(rec.Kept, []string{mid}) {
					t.Errorf("使用过的目录应保留: %+v", rec)
				}
			} else if len(rec.Superseded) != 1 || rec.Superseded[0].TargetDir != mid {
				t.Errorf("应补完较早的迁移: %+v", rec)
			}
			after := snapshot(t, mid)
			for rel := range before {
				if strings.HasPrefix(rel, stagingPrefix) {
					delete(before, rel)
				}
			}
			assertSame(t, "中间目录", before, after)
			assertNoLeftovers(t, home, mid, last)
			lib.assertUsable(t, last)
			if list, err := lib.svc.ListOldData(ctx); err != nil || len(list) != 2 || list[0].Dir != home || list[1].Dir != mid || list[1].Independent {
				t.Errorf("两个旧目录都应列出: %+v err=%v", list, err)
			}
			// 两处旧目录都继续接受私密内容清理。
			must(t, lib.seal(t, lib.shot.ID))
			for _, dir := range []string{home, mid} {
				if _, err := lib.svc.RemoveOldDir(ctx, dir); err != nil {
					t.Errorf("应能移除 %s: %v", dir, err)
				}
			}
		})
	}
}

/**
 * TestOldDatabaseRemovableAfterInterruptedFinish 验证清理敏感凭证时改写过旧库、随后中途退出，重启补完之后移除旧数据仍会删除旧库，
 * 不会把它误认为用户改动过而把完整历史留在原地。
 */
func TestOldDatabaseRemovableAfterInterruptedFinish(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	secret, expires := textClip(secretText), time.Now().Add(time.Hour)
	secret.IsSecret, secret.ExpiresAt = true, &expires
	lib.create(t, secret)
	backup := filepath.Join(home, "backups", "amberclipper.v4.20270102.bak.db")
	_, err := lib.store.DB().Exec(fmt.Sprintf(`VACUUM INTO '%s'`, backup))
	must(t, err)
	lib.svc.hook = func(point, _ string) error {
		if point == "switched" {
			return errors.New("quit")
		}
		return nil
	}
	_, err = lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "x"), nil)
	must(t, err)
	if hits := filesWith(t, home, secretText); len(hits) != 0 {
		t.Fatalf("旧目录不应保留敏感凭证: %v", hits)
	}
	lib.reopen(t)
	rec, err := lib.svc.Recover(ctx)
	if err != nil || len(rec.Completed) != 1 {
		t.Fatalf("应补完收尾: %+v err=%v", rec, err)
	}
	removal, err := lib.svc.RemoveOldData(ctx, rec.Completed[0])
	if err != nil || len(removal.Kept) != 0 || exists(filepath.Join(home, storage.DefaultDatabaseFileName)) || exists(backup) {
		t.Errorf("旧库与旧备份应能移除: %+v err=%v", removal, err)
	}
}

/**
 * TestSpecialPathsStayClean 验证目录名含问号、井号、百分号与 SQLite 参数字样时，备份、图片与数据库中的私密内容照样清除，
 * 重启与再次迁移都落在正确的位置。
 */
func TestSpecialPathsStayClean(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"资料?库", "x?mode=memory", "50%3F#b", "引'号\" ;&+"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			home := filepath.Join(t.TempDir(), "旧 "+name)
			lib := newLibrary(t, home)
			item := lib.create(t, textClip("QMARKPLAIN7788"))
			backup := filepath.Join(home, "backups", "amberclipper.v4.20270102.bak.db")
			_, err := lib.store.DB().Exec(fmt.Sprintf(`VACUUM INTO '%s'`, strings.ReplaceAll(backup, `'`, `''`)))
			must(t, err)
			root := t.TempDir()
			target := filepath.Join(root, name)
			_, err = lib.svc.Migrate(ctx, target, nil)
			must(t, err)
			lib.reopen(t)
			if lib.store.BaseDir() != target {
				t.Fatalf("应打开 %s，实际 %s", target, lib.store.BaseDir())
			}
			must(t, lib.seal(t, item.ID))
			for _, dir := range []string{home, root} {
				if hits := filesWith(t, dir, "QMARKPLAIN7788"); len(hits) != 0 {
					t.Errorf("仍有明文: %v", hits)
				}
			}
			if entries, _ := os.ReadDir(root); len(entries) != 1 {
				t.Errorf("不应在上级目录写入内容: %v", entries)
			}
			removal, err := lib.svc.RemoveOldDir(ctx, home)
			if err != nil || len(removal.Kept) != 0 {
				t.Errorf("应能移除旧数据: %+v err=%v", removal, err)
			}
			if row, err := lib.store.Clips().GetByID(ctx, lib.shot.ID); err != nil || !pathInside(target, row.MediaOriginalPath) || !exists(row.MediaOriginalPath) {
				t.Errorf("其余内容应可用: %+v err=%v", row, err)
			}
		})
	}
}

/**
 * TestManifestHoldsNoNames 验证持久清单不含文件名与内容哈希，并且随私密图片的清除一并缩减。
 */
func TestManifestHoldsNoNames(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lib := newLibrary(t, t.TempDir())
	shot := lib.create(t, imageClip(t, lib.store, testPNG(t, 120)))
	stem := strings.TrimSuffix(filepath.Base(shot.MediaOriginalPath), ".png")
	_, err := lib.svc.Migrate(ctx, filepath.Join(t.TempDir(), "x"), nil)
	must(t, err)
	count := func() (n int) {
		rows, err := lib.store.DB().Query(`SELECT name_mac, content_mac FROM retired_files`)
		must(t, err)
		defer rows.Close()
		for rows.Next() {
			var name, content sql.RawBytes
			must(t, rows.Scan(&name, &content))
			if bytes.Contains(name, []byte(stem)) || bytes.Contains(content, []byte(stem)) {
				t.Errorf("清单不应含有内容哈希")
			}
			n++
		}
		return n
	}
	before := count()
	must(t, lib.seal(t, shot.ID))
	if after := count(); before == 0 || after != before-2 {
		t.Errorf("清除的原图与缩略图应从清单销去: %d -> %d", before, after)
	}
	if hits := filesWith(t, lib.store.BaseDir(), stem); len(hits) != 0 {
		t.Errorf("移入之后不应再留下内容哈希: %v", hits)
	}
}
