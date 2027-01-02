package capture

import (
	"context"
	"image/color"
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

func newPlainService(env *testEnv) *Service {
	return NewService(ServiceOptions{
		Capturer: env.capturer, Bridge: env.bridge, Repo: env.store.Clips(),
		Settings: env.settings, SelfWrite: env.monitor, MediaSaver: env.mediaFn,
	})
}

/**
 * TestEditedImageForgetsOldOCR 验证打码后的图片不再能由被遮住的文字找到：
 * 覆盖与另存两种方式下，OCR 文本、来自识别的标题与全文索引都不含原文；图像未变化时保留识别结果。
 */
func TestEditedImageForgetsOldOCR(t *testing.T) {
	ctx := context.Background()
	const leaked = "卡号 62220000 zebraword"
	for _, overwrite := range []bool{true, false} {
		for _, title := range []string{"卡号 6222…", "说明 · " + leaked, "季度报表"} {
			env := newTestEnv(t)
			svc := newPlainService(env)
			repo := env.store.Clips()
			base := makeUniformNRGBA(40, 30, color.NRGBA{R: 200, A: 255})
			committed, err := svc.CommitToClipboard(ctx, base, domain.Rect{}, "", CommitSaveOptions{Title: title})
			if err != nil {
				t.Fatalf("commit: %v", err)
			}
			// 界面快照早于识别完成，识别文本只存在于数据库。
			snapshot := committed.Item
			if err := repo.UpdateOCRText(ctx, snapshot.ID, "第一行\n"+leaked); err != nil {
				t.Fatalf("ocr: %v", err)
			}
			if res, err := repo.Search(ctx, domain.SearchQuery{Keyword: "zebraword"}); err != nil || res.Total != 1 {
				t.Fatalf("前置条件不成立：编辑前应能搜到: %+v err=%v", res, err)
			}

			same := snapshot
			same.OCRText = "第一行\n" + leaked
			if kept, err := svc.CommitEditedClipItem(ctx, same, base, true); err != nil || !strings.Contains(kept.OCRText, "zebraword") || kept.Title != title {
				t.Fatalf("图像未变化时应保留识别文本: %+v err=%v", kept, err)
			}

			redacted := makeUniformNRGBA(40, 30, color.NRGBA{A: 255})
			saved, err := svc.CommitEditedClipItem(ctx, same, redacted, overwrite)
			if err != nil {
				t.Fatalf("edit: %v", err)
			}
			row, err := repo.GetByID(ctx, saved.ID)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if row.OCRText != "" || saved.OCRText != "" || strings.Contains(row.Title, "6222") || strings.Contains(row.Title, "zebraword") {
				t.Errorf("overwrite=%v title=%q: 仍含被遮住的文字: title=%q ocr=%q", overwrite, title, row.Title, row.OCRText)
			}
			if title == "季度报表" && !strings.HasPrefix(row.Title, title) {
				t.Errorf("与识别文本无关的标题应保留: %q", row.Title)
			}
			for _, keyword := range []string{"zebraword", "62220000"} {
				res, err := repo.Search(ctx, domain.SearchQuery{Keyword: keyword})
				if err != nil {
					t.Fatalf("search: %v", err)
				}
				for _, it := range res.Items {
					if it.ID == saved.ID {
						t.Errorf("overwrite=%v: 搜索 %q 仍命中打码后的图片", overwrite, keyword)
					}
				}
			}
		}
	}
}

/**
 * TestCaptureRecordsContextBeforeOverlay 验证截图记录遮罩弹出之前的前台应用：
 * 提交时前台已是本应用也不受影响；从本应用面板发起时保持未知；拼图等结果不沿用上一次截图的上下文。
 */
func TestCaptureRecordsContextBeforeOverlay(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	svc := newPlainService(env)
	svc.hideMainPanel = func() {
		env.bridge.SetFrontmostApp(macbridge.AppInfo{Name: "AmberClipper", BundleID: "com.example.amberclipper"})
	}
	region := domain.Rect{X: 10, Y: 10, Width: 60, Height: 40}
	shade := uint8(0)
	commit := func(region domain.Rect, display string) domain.ClipItem {
		t.Helper()
		shade += 10
		res, err := svc.CommitToClipboard(ctx, makeUniformNRGBA(20, 20, color.NRGBA{R: shade, A: 255}), region, display, CommitSaveOptions{})
		if err != nil {
			t.Fatalf("commit: %v", err)
		}
		row, err := env.store.Clips().GetByID(ctx, res.Item.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		return *row
	}
	prepare := func(name, bundle string) *Session {
		t.Helper()
		env.bridge.SetFrontmostApp(macbridge.AppInfo{Name: name, BundleID: bundle})
		sess, err := svc.PrepareSession(ctx, domain.CaptureRequest{Mode: domain.CaptureModeRegion, HideMainPanel: true})
		if err != nil {
			t.Fatalf("prepare: %v", err)
		}
		return sess
	}

	sess := prepare("Figma", "com.figma.Desktop")
	shot := commit(region, "1")
	if shot.ContextApp != "Figma" || shot.ContextBundleID != "com.figma.Desktop" {
		t.Errorf("应记录遮罩弹出之前的应用: %q %q", shot.ContextApp, shot.ContextBundleID)
	}
	if shot.SourceApp != DefaultSourceApp || shot.SourceBundleID != DefaultSourceBundleID {
		t.Errorf("来源展示应保持本机截图: %q %q", shot.SourceApp, shot.SourceBundleID)
	}
	picked, _, err := sess.EyedropperAt(ctx, 5, 5)
	if err != nil || picked.ContextBundleID != "com.figma.Desktop" {
		t.Errorf("取色应记录同一应用: %+v err=%v", picked, err)
	}
	scroll, err := svc.NewScrollSession(domain.ScrollCaptureOptions{Region: region})
	if err != nil || scroll.sourceBndl != "com.figma.Desktop" {
		t.Errorf("转入长截图应沿用应用: %+v err=%v", scroll, err)
	}
	if collage := commit(domain.Rect{}, ""); collage.ContextApp != "" || collage.ContextBundleID != "" {
		t.Errorf("没有选区的结果不应沿用截图上下文: %+v", collage)
	}
	edited, err := svc.CommitEditedClipItem(ctx, shot, makeUniformNRGBA(20, 20, color.NRGBA{B: 9, A: 255}), false)
	if err != nil || edited.ContextBundleID != "com.figma.Desktop" {
		t.Errorf("另存的标注结果应沿用原截图的应用: %+v err=%v", edited, err)
	}

	prepare("AmberClipper", "com.example.amberclipper")
	if own := commit(region, "1"); own.ContextApp != "" || own.ContextBundleID != "" {
		t.Errorf("从本应用面板发起时应用未知，不应记录自身或上一次的应用: %+v", own)
	}

	env.bridge.SetFrontmostApp(macbridge.AppInfo{Name: "Safari", BundleID: "com.apple.Safari"})
	if _, err := svc.RepeatLastCapture(ctx); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	latest, err := env.store.Clips().LatestByCopiedAt(ctx)
	if err != nil || latest.ContextBundleID != "com.apple.Safari" {
		t.Errorf("重复选区应重新采样前台应用: %+v err=%v", latest, err)
	}
}
