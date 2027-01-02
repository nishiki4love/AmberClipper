package capture

import (
	"context"
	"errors"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/**
 * TestOverwriteLosesToSyncedImage 让同步恰好在图片写盘之后、落库之前换掉原图或删除条目，
 * 验证覆盖被拒绝、同步来的内容原样保留，并且撤回了新写的图片；只有置顶等元数据变化时照常覆盖并保留这些变化。
 */
func TestOverwriteLosesToSyncedImage(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	var meanwhile func()
	svc := NewService(ServiceOptions{
		Capturer: env.capturer, Bridge: env.bridge, Repo: env.store.Clips(), Settings: env.settings, SelfWrite: env.monitor,
		MediaSaver: func(ctx context.Context, png []byte, hash string) (clip.SavedMedia, error) {
			saved, err := env.mediaFn(ctx, png, hash)
			if meanwhile != nil {
				run := meanwhile
				meanwhile = nil
				run()
			}
			return saved, err
		},
	})
	files := func() int {
		n := 0
		_ = filepath.WalkDir(env.store.Media().BaseDir(), func(_ string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	shade := uint8(0)
	picture := func() *domain.ClipItem {
		shade += 20
		item, err := svc.CommitEditedClipItem(ctx, domain.ClipItem{Title: "原图"}, makeUniformNRGBA(40, 30, color.NRGBA{R: shade, A: 255}), false)
		if err != nil {
			t.Fatal(err)
		}
		return &item
	}
	edited := makeUniformNRGBA(40, 30, color.NRGBA{B: 200, A: 255})

	base := picture()
	synced := *picture()
	synced.ID, synced.ContentHash = base.ID, "synced"
	before := files()
	meanwhile = func() {
		if err := env.store.Clips().Update(ctx, &synced); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CommitEditedClipItem(ctx, *base, edited, true); !errors.Is(err, domain.ErrItemChanged) {
		t.Errorf("原图已被换掉，期望 ErrItemChanged，实际 %v", err)
	}
	if row, err := env.store.Clips().GetByID(ctx, base.ID); err != nil || row.ContentHash != "synced" || row.MediaOriginalPath != synced.MediaOriginalPath {
		t.Errorf("同步来的图片被覆盖: %+v %v", row, err)
	}
	if got := files(); got > before {
		t.Errorf("没有入库的图片应撤回，文件数 %d -> %d", before, got)
	}

	base = picture()
	meanwhile = func() {
		if err := env.store.Clips().SoftDelete(ctx, []int64{base.ID}, base.CreatedAt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CommitEditedClipItem(ctx, *base, edited, true); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("条目已删除，期望 ErrNotFound，实际 %v", err)
	}

	base = picture()
	meanwhile = func() {
		if err := env.store.Clips().SetPinned(ctx, base.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.CommitEditedClipItem(ctx, *base, edited, true)
	if err != nil || !got.IsPinned || got.ContentHash == base.ContentHash {
		t.Errorf("元数据变化不应阻止覆盖，也不应被冲掉: %+v %v", got, err)
	}
}
