package migration

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

const (
	crashHomeEnv   = "AMBER_MIGRATION_CRASH_HOME"
	crashTargetEnv = "AMBER_MIGRATION_CRASH_TARGET"
	crashPointEnv  = "AMBER_MIGRATION_CRASH_POINT"
	crashReady     = "MIGRATION-PAUSED"
)

/**
 * TestCrashChild 是供 TestKilledProcessRecovers 启动的子进程，在指定位置停住等待被强制结束。单独运行时跳过。
 */
func TestCrashChild(t *testing.T) {
	home := os.Getenv(crashHomeEnv)
	if home == "" {
		t.Skip("仅作为子进程运行")
	}
	store, err := storage.Open(home)
	must(t, err)
	svc := newService(t, store, home)
	svc.hook = func(point, path string) error {
		if point+":"+path == os.Getenv(crashPointEnv) {
			fmt.Println(crashReady)
			time.Sleep(time.Hour)
		}
		return nil
	}
	_, err = svc.Migrate(context.Background(), os.Getenv(crashTargetEnv), nil)
	t.Fatalf("应在到达终点之前被结束: %v", err)
}

/**
 * crashAt 在子进程中执行迁移，到达 point 时以 SIGKILL 结束它，没有任何清理机会。
 */
func crashAt(t *testing.T, home, target, point string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.v")
	cmd.Env = append(os.Environ(), crashHomeEnv+"="+home, crashTargetEnv+"="+target, crashPointEnv+"="+point)
	out, err := cmd.StdoutPipe()
	must(t, err)
	cmd.Stderr = os.Stderr
	must(t, cmd.Start())
	paused := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			if strings.Contains(scanner.Text(), crashReady) {
				paused <- true
				return
			}
		}
		paused <- false
	}()
	ok := false
	select {
	case ok = <-paused:
	case <-time.After(30 * time.Second):
	}
	must(t, cmd.Process.Kill())
	_ = cmd.Wait()
	if !ok {
		t.Fatalf("子进程没有到达 %s", point)
	}
}

/**
 * TestKilledProcessRecovers 在提交点前后的每个位置强制结束进程，验证下次启动得到完整可用的旧库或新库，
 * 残留副本被清理，目标里的无关文件原样保留。
 */
func TestKilledProcessRecovers(t *testing.T) {
	t.Parallel()
	model := "models/ocr/demo/det.onnx"
	points := []struct {
		point     string
		committed bool
	}{
		{"freeze:", false}, {"copy:", false}, {"copy-file:" + model, false}, {"rewrite:", false},
		{"verify-file:" + model, false}, {"commit:", false}, {"promoted:media", false},
		{"promoted:" + storage.DefaultDatabaseFileName, false}, {"before-bootstrap:", false},
		{"after-bootstrap:", true}, {"switched:", true},
	}
	for _, tc := range points {
		t.Run(strings.ReplaceAll(tc.point, "/", "_"), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			home := filepath.Join(t.TempDir(), "默认 目录")
			lib := newLibrary(t, home)
			must(t, lib.store.Close())
			// 首次重新打开会处理夹具留下的待清理登记，先做完它，之后的差异才只来自迁移。
			reopened, err := storage.Open(home)
			must(t, err)
			must(t, reopened.Close())
			before := snapshot(t, home)
			root := t.TempDir()
			target := filepath.Join(root, "新 目录")
			must(t, os.MkdirAll(filepath.Join(target, "media"), 0o755))
			must(t, os.WriteFile(filepath.Join(target, "media", "假期.jpg"), []byte("mine"), 0o644))
			targetBefore := snapshot(t, root)

			crashAt(t, home, target, tc.point)

			dir, err := storage.ResolveDataDir(home)
			want := home
			if tc.committed {
				want = target
			}
			if err != nil || dir != want {
				t.Fatalf("重启后应使用 %s，实际 %s err=%v", want, dir, err)
			}
			store, err := storage.Open(dir)
			must(t, err)
			defer store.Close()
			vaults := newVault(store)
			svc := newService(t, store, home)
			rec, err := svc.Recover(ctx)
			must(t, err)
			assertNoLeftovers(t, home, target)
			if raw, err := os.ReadFile(filepath.Join(target, "media", "假期.jpg")); err != nil || string(raw) != "mine" {
				t.Errorf("目标里的无关文件应保留: %q err=%v", raw, err)
			}

			if !tc.committed {
				settle(t, store)
				assertSame(t, "源目录", before, snapshot(t, home))
				assertSame(t, "目标目录", targetBefore, snapshot(t, root))
				if wantRolled := tc.point != "freeze:" && tc.point != "copy:"; wantRolled != (len(rec.RolledBack) == 1) || len(rec.Completed) != 0 {
					t.Errorf("清理结果不符: %+v", rec)
				}
				assertLibrary(t, store, vaults, home, lib)
				// 清理之后同一目标可以再次迁移。
				_, err = svc.Migrate(ctx, target, nil)
				must(t, err)
				assertLibrary(t, store, vaults, target, lib)
				return
			}

			assertLibrary(t, store, vaults, target, lib)
			if len(rec.Completed) != 1 || rec.Completed[0].SourceDir != home {
				t.Fatalf("应补完收尾: %+v", rec)
			}
			records, err := store.StorageMigrations().List(ctx, 0)
			if err != nil || len(records) != 1 || records[0].Result != domain.StorageMigrationSucceeded {
				t.Errorf("应补写审计记录: %+v err=%v", records, err)
			}
			after := snapshot(t, home)
			delete(after, storage.BootstrapFileName)
			assertSame(t, "旧目录", before, after)
			if rec, err := svc.Recover(ctx); err != nil || len(rec.Completed)+len(rec.RolledBack)+len(rec.Offline) != 0 {
				t.Errorf("重复清理不应有动作: %+v err=%v", rec, err)
			}
			removal, err := svc.RemoveOldData(ctx, rec.Completed[0])
			if err != nil || len(removal.Kept) != 0 || exists(filepath.Join(home, storage.DefaultDatabaseFileName)) || !exists(filepath.Join(home, storage.BootstrapFileName)) {
				t.Errorf("补完后的结果应可用于清理旧目录: %+v err=%v", removal, err)
			}
			assertLibrary(t, store, vaults, target, lib)
		})
	}
}

/**
 * TestKilledAtRandomMoments 在任意时刻结束进程，覆盖复制与写库中途这类没有固定标记的位置。
 */
func TestKilledAtRandomMoments(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lib := newLibrary(t, home)
	must(t, lib.store.Close())
	target := filepath.Join(t.TempDir(), "x")
	for i := range 12 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$")
		cmd.Env = append(os.Environ(), crashHomeEnv+"="+home, crashTargetEnv+"="+target, crashPointEnv+"=switched:")
		must(t, cmd.Start())
		time.Sleep(time.Duration(20+i*12) * time.Millisecond)
		must(t, cmd.Process.Kill())
		_ = cmd.Wait()

		dir, err := storage.ResolveDataDir(home)
		must(t, err)
		if dir != home && dir != target {
			t.Fatalf("意外的目录 %s", dir)
		}
		store, err := storage.Open(dir)
		must(t, err)
		svc := newService(t, store, home)
		_, err = svc.Recover(context.Background())
		must(t, err)
		assertNoLeftovers(t, home, target)
		assertLibrary(t, store, newVault(store), dir, lib)
		must(t, store.Close())
		if dir == target {
			return
		}
		if exists(target) {
			t.Fatalf("第 %d 次中断后目标应清理干净", i)
		}
	}
}

/**
 * TestRecoverWaitsForOfflineVolume 验证目标磁盘没有连接时保留登记，重新连接后再清理，不会把明文副本遗忘在外置磁盘上。
 */
func TestRecoverWaitsForOfflineVolume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	must(t, lib.store.Close())
	volume := filepath.Join(t.TempDir(), "移动硬盘")
	must(t, os.Mkdir(volume, 0o755))
	target := filepath.Join(volume, "AmberClipper")
	crashAt(t, home, target, "verify:")
	if len(filesWith(t, volume, publicText)) == 0 {
		t.Fatalf("前提不成立：磁盘上应有残留的明文副本")
	}
	must(t, os.Rename(volume, volume+"-offline"))

	store, err := storage.Open(home)
	must(t, err)
	defer store.Close()
	svc := newService(t, store, home)
	rec, err := svc.Recover(ctx)
	if err != nil || len(rec.Offline) != 1 || rec.Offline[0] != target {
		t.Fatalf("应报告磁盘未连接: %+v err=%v", rec, err)
	}
	// 离线磁盘上的残留不应妨碍迁移到其他位置。
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	_, err = svc.Migrate(ctx, elsewhere, nil)
	must(t, err)

	must(t, os.Rename(volume+"-offline", volume))
	rec, err = svc.Recover(ctx)
	if err != nil || len(rec.RolledBack) != 1 {
		t.Fatalf("重新连接后应清理: %+v err=%v", rec, err)
	}
	if entries, _ := os.ReadDir(volume); len(entries) != 0 {
		t.Errorf("磁盘上不应再有残留: %v", entries)
	}
	assertNoLeftovers(t, home)
	assertLibrary(t, store, newVault(store), elsewhere, lib)
}

/**
 * TestRecoverIsConservative 验证无法判断状态时不删除任何内容：引导文件损坏，或资料库没有按引导文件打开。
 * 写到一半的登记与越界的暂存目录名直接作废，不会引发删除。
 */
func TestRecoverIsConservative(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	lib := newLibrary(t, home)
	must(t, lib.store.Close())
	target := filepath.Join(t.TempDir(), "x")
	crashAt(t, home, target, "after-bootstrap:")
	before := snapshot(t, target)

	store, err := storage.Open(home)
	must(t, err)
	defer store.Close()
	svc := newService(t, store, home)
	if _, err := svc.Recover(ctx); !errors.Is(err, ErrRestartRequired) {
		t.Errorf("资料库没有按引导文件打开时不应收尾: %v", err)
	}
	boot := filepath.Join(home, storage.BootstrapFileName)
	must(t, os.WriteFile(boot, []byte("{"), 0o600))
	if _, err := svc.Recover(ctx); !errors.Is(err, storage.ErrBootstrapCorrupt) {
		t.Errorf("引导文件损坏时不应清理: %v", err)
	}
	assertSame(t, "新库", before, snapshot(t, target))

	victim := t.TempDir()
	must(t, os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("x"), 0o644))
	for name, raw := range map[string]string{
		"half":   `{"source_dir":"/a","targ`,
		"escape": fmt.Sprintf(`{"source_dir":"/a","target_dir":%q,"staging":"../%s","anchor":"/"}`, victim, filepath.Base(victim)),
		"empty":  fmt.Sprintf(`{"source_dir":"/a","target_dir":%q,"staging":"","anchor":"/"}`, victim),
	} {
		must(t, os.Remove(boot))
		must(t, os.WriteFile(boot, []byte(fmt.Sprintf(`{"version":1,"data_dir":%q}`, home)), 0o600))
		path := filepath.Join(home, pendingPrefix+name+pendingSuffix)
		must(t, os.WriteFile(path, []byte(raw), 0o600))
		_, _ = svc.Recover(ctx)
		if exists(path) {
			t.Errorf("无效登记 %s 应作废", name)
		}
		if !exists(filepath.Join(victim, "keep.txt")) {
			t.Fatalf("无效登记 %s 引发了误删", name)
		}
	}
}
