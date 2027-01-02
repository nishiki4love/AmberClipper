package migration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

/**
 * TestRealVolumes 在真实的小容量磁盘映像上验证空间检查、写满回滚、只读卷与 exFAT。
 * 需要挂载磁盘映像，仅在设置 AMBER_VOLUME_TEST=1 时运行。映像与挂载点都位于测试临时目录。
 */
func TestRealVolumes(t *testing.T) {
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
	mount := func(t *testing.T, fsType, size string, extra ...string) string {
		t.Helper()
		dir := t.TempDir()
		image, point := filepath.Join(dir, "disk.dmg"), filepath.Join(dir, "mnt")
		must(t, os.Mkdir(point, 0o755))
		hdiutil("create", "-size", size, "-fs", fsType, "-volname", "AMBER", image)
		hdiutil(append([]string{"attach", image, "-nobrowse", "-mountpoint", point}, extra...)...)
		t.Cleanup(func() { _ = exec.Command("hdiutil", "detach", "-force", point).Run() })
		return point
	}
	lib := newLibrary(t, t.TempDir())

	t.Run("空间不足", func(t *testing.T) {
		point := mount(t, "HFS+", "4m")
		if _, err := lib.svc.Migrate(ctx, filepath.Join(point, "x"), nil); !errors.Is(err, ErrInsufficientSpace) {
			t.Errorf("预检应拒绝: %v", err)
		}
		// 绕过预检，让真实的写入遇到磁盘已满。
		lib.svc.volume = func(string) (volumeInfo, error) { return volumeInfo{Available: 1 << 40}, nil }
		defer func() { lib.svc.volume = statVolume }()
		_, err := lib.svc.Migrate(ctx, filepath.Join(point, "x"), nil)
		var failure *Failure
		if !errors.Is(err, ErrInsufficientSpace) || !errors.As(err, &failure) || failure.Phase != PhaseCopy || failure.Rollback != nil {
			t.Errorf("复制途中写满应完整回滚: %v", err)
		}
		if exists(filepath.Join(point, "x")) {
			t.Errorf("目标应清理干净")
		}
		lib.assertUsable(t, lib.dir)
	})
	t.Run("只读卷", func(t *testing.T) {
		point := mount(t, "HFS+", "20m", "-readonly")
		if _, err := lib.svc.Migrate(ctx, filepath.Join(point, "x"), nil); !errors.Is(err, ErrTargetReadOnly) {
			t.Errorf("应识别只读卷: %v", err)
		}
	})
	t.Run("exFAT", func(t *testing.T) {
		point := mount(t, "ExFAT", "40m")
		target := filepath.Join(point, "琥珀 资料")
		_, err := lib.svc.Migrate(ctx, target, nil)
		must(t, err)
		lib.assertUsable(t, target)
		assertNoLeftovers(t, lib.dir, target)
		must(t, lib.store.Close())
	})
}
