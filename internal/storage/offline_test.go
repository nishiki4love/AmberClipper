package storage

import (
	"errors"
	"fmt"
	"image/color"
	"os"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestSaveImageDoesNotRebuildMissingLibrary 验证资料库目录中途消失时保存图片返回可识别的错误，
 * 也不会在原地重建一个空壳把图片写进去。
 */
func TestSaveImageDoesNotRebuildMissingLibrary(t *testing.T) {
	store := openTestStore(t)
	base := store.BaseDir()
	moved := base + "-gone"
	if err := os.Rename(base, moved); err != nil {
		t.Fatal(err)
	}
	png := makeTestPNG(t, 8, 8, color.RGBA{R: 9, A: 255})
	if _, err := store.Media().SaveImage(png); !errors.Is(err, ErrDataDirUnavailable) {
		t.Errorf("应返回 ErrDataDirUnavailable: %v", err)
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatalf("不应重建资料库目录: %v", err)
	}
	if err := os.Rename(moved, base); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Media().SaveImage(png); err != nil {
		t.Errorf("恢复之后应能保存: %v", err)
	}
}

/** TestOnlyRetiredOffline 验证只有全部原因都是旧目录离线时，才可以不再重试。 */
func TestOnlyRetiredOffline(t *testing.T) {
	offline := fmt.Errorf("%w: /Volumes/old", ErrRetiredOffline)
	other := errors.New("disk I/O error")
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"没有错误":    {nil, false},
		"离线":      {offline, true},
		"经加密接口返回": {fmt.Errorf("%w: %w", domain.ErrPlaintextResidue, errors.Join(nil, offline)), true},
		"两处都离线":   {errors.Join(offline, fmt.Errorf("vault: %w", offline)), true},
		"混有其他失败":  {fmt.Errorf("%w: %w", domain.ErrPlaintextResidue, errors.Join(offline, other)), false},
		"只有残留标记":  {domain.ErrPlaintextResidue, false},
		"其他失败":    {other, false},
	} {
		if got := OnlyRetiredOffline(tc.err); got != tc.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}
