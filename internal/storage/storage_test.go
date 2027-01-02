package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
)

/**
 * openTestStore 在测试临时目录下创建并打开独立的本地资料库实例。
 */
func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open test store failed: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close test store failed: %v", err)
		}
	})
	return store
}

/**
 * makeTestPNG 生成指定宽高与主色调的真实 PNG 图像字节，供媒体落盘与缩略图测试使用。
 */
func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((int(c.R) + x) % 256),
				G: uint8((int(c.G) + y) % 256),
				B: c.B,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

/**
 * makeTestJPEG 生成指定宽高与主色调的真实 JPEG 图像字节。
 */
func makeTestJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	return buf.Bytes()
}

/**
 * assertFileExists 断言磁盘路径存在。
 */
func assertFileExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected file to exist %q, got err: %v", path, err)
	}
}

/**
 * assertFileNotExists 断言磁盘路径已被物理删除。
 */
func assertFileNotExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file to be deleted %q, got err: %v", path, err)
	}
}

/**
 * TestStoreOpenPragmasAndMigrations 验证 WAL/外键/同步/忙等待 PRAGMA、媒体目录初始化及 3 个预置系统分组的幂等迁移。
 */
func TestStoreOpenPragmasAndMigrations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseDir := t.TempDir()

	store, err := Open(baseDir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	var journalMode string
	if err := store.DB().QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", journalMode)
	}

	var foreignKeys, synchronous, busyTimeout int
	if err := store.DB().QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&foreignKeys); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", foreignKeys)
	}
	if err := store.DB().QueryRowContext(ctx, `PRAGMA synchronous;`).Scan(&synchronous); err != nil {
		t.Fatalf("query synchronous: %v", err)
	}
	if synchronous != 1 {
		t.Fatalf("expected synchronous=1 (NORMAL), got %d", synchronous)
	}
	if err := store.DB().QueryRowContext(ctx, `PRAGMA busy_timeout;`).Scan(&busyTimeout); err != nil {
		t.Fatalf("query busy_timeout: %v", err)
	}
	if busyTimeout != DefaultBusyTimeoutMillis {
		t.Fatalf("expected busy_timeout=%d, got %d", DefaultBusyTimeoutMillis, busyTimeout)
	}

	for _, dir := range []string{
		store.Media().OriginalsDir(),
		store.Media().ThumbnailsDir(),
		store.Media().OCRModelsDir(),
	} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("expected directory %q to exist, err=%v", dir, err)
		}
	}

	boards, err := store.Clips().ListPinboards(ctx)
	if err != nil {
		t.Fatalf("ListPinboards failed: %v", err)
	}
	if len(boards) != 3 {
		t.Fatalf("expected 3 seeded system pinboards, got %d", len(boards))
	}
	wantNames := []string{SystemPinboardCommon, SystemPinboardBookmarks, SystemPinboardCodeColor}
	for i, want := range wantNames {
		if boards[i].Name != want || !boards[i].IsSystem {
			t.Fatalf("pinboard[%d] = (%q, isSystem=%v), want (%q, true)", i, boards[i].Name, boards[i].IsSystem, want)
		}
	}

	// 验证重复执行迁移与重新打开数据库时的幂等性。
	if err := RunMigrations(ctx, store.DB()); err != nil {
		t.Fatalf("second RunMigrations failed: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store failed: %v", err)
	}

	reopened, err := Open(baseDir)
	if err != nil {
		t.Fatalf("reopen store failed: %v", err)
	}
	defer reopened.Close()

	boardsAgain, err := reopened.Clips().ListPinboards(ctx)
	if err != nil {
		t.Fatalf("ListPinboards after reopen failed: %v", err)
	}
	if len(boardsAgain) != 3 {
		t.Fatalf("expected 3 system pinboards after reopen, got %d", len(boardsAgain))
	}
}

/**
 * TestClipUpsertByHashAndOrdering 验证哈希去重刷新时间、前置排序、元数据合并以及置顶优先排序规则。
 */
func TestClipUpsertByHashAndOrdering(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()

	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(1 * time.Minute)
	t3 := t1.Add(2 * time.Minute)

	itemA := &domain.ClipItem{
		ContentType:    domain.ContentTypeText,
		Title:          "会议纪要",
		ContentText:    "产品评审记录第一版",
		ContentHash:    "hash-a",
		SourceApp:      "Notes",
		SourceBundleID: "com.apple.Notes",
		SourceType:     domain.SourceTypeSystemCopy,
		CreatedAt:      t1,
		LastCopiedAt:   t1,
	}
	deduped, err := repo.UpsertByHash(ctx, itemA)
	if err != nil || deduped {
		t.Fatalf("first upsert A: deduped=%v err=%v", deduped, err)
	}

	itemB := &domain.ClipItem{
		ContentType:    domain.ContentTypeText,
		Title:          "发布清单",
		ContentText:    "校验签名与公证流程",
		ContentHash:    "hash-b",
		SourceApp:      "Safari",
		SourceBundleID: "com.apple.Safari",
		SourceType:     domain.SourceTypeSystemCopy,
		CreatedAt:      t2,
		LastCopiedAt:   t2,
	}
	deduped, err = repo.UpsertByHash(ctx, itemB)
	if err != nil || deduped {
		t.Fatalf("first upsert B: deduped=%v err=%v", deduped, err)
	}

	// 再次复制与 A 同哈希的内容，应去重刷新时间并合并补充元数据。
	dupA := &domain.ClipItem{
		ContentType:    domain.ContentTypeText,
		ContentText:    "产品评审记录第一版",
		ContentHash:    "hash-a",
		SourceApp:      "Cursor",
		SourceBundleID: "com.todesktop.230313mzl4w4u92",
		SourceType:     domain.SourceTypeSystemCopy,
		OCRText:        "补充识别文本",
		LastCopiedAt:   t3,
	}
	deduped, err = repo.UpsertByHash(ctx, dupA)
	if err != nil || !deduped {
		t.Fatalf("duplicate upsert A: deduped=%v err=%v", deduped, err)
	}
	if dupA.ID != itemA.ID {
		t.Fatalf("expected deduplicated id=%d, got %d", itemA.ID, dupA.ID)
	}
	if dupA.Title != "会议纪要" || dupA.OCRText != "补充识别文本" || dupA.SourceApp != "Cursor" {
		t.Fatalf("unexpected merged metadata: %+v", dupA)
	}

	res, err := repo.Search(ctx, domain.SearchQuery{})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if res.Total != 2 || len(res.Items) != 2 {
		t.Fatalf("expected 2 items after dedup, got total=%d len=%d", res.Total, len(res.Items))
	}
	if res.Items[0].ID != itemA.ID || res.Items[1].ID != itemB.ID {
		t.Fatalf("expected order [A(%d), B(%d)], got [%d, %d]", itemA.ID, itemB.ID, res.Items[0].ID, res.Items[1].ID)
	}

	// 置顶较旧的 B 后，B 应排在 A 之前，但 LatestByCopiedAt 仍应返回最近复制的 A。
	if err := repo.SetPinned(ctx, itemB.ID, true); err != nil {
		t.Fatalf("SetPinned failed: %v", err)
	}
	res, err = repo.Search(ctx, domain.SearchQuery{})
	if err != nil {
		t.Fatalf("Search after pin failed: %v", err)
	}
	if res.Items[0].ID != itemB.ID || res.Items[1].ID != itemA.ID {
		t.Fatalf("expected pinned B first, got [%d, %d]", res.Items[0].ID, res.Items[1].ID)
	}
	latest, err := repo.LatestByCopiedAt(ctx)
	if err != nil || latest.ID != itemA.ID {
		t.Fatalf("expected LatestByCopiedAt to return A(%d), got %+v err=%v", itemA.ID, latest, err)
	}

	// 合并补充的 OCRText 应立即可被 FTS5 命中。
	ftsRes, err := repo.Search(ctx, domain.SearchQuery{Keyword: "补充识别"})
	if err != nil {
		t.Fatalf("FTS search merged OCR failed: %v", err)
	}
	if ftsRes.Total != 1 || ftsRes.Items[0].ID != itemA.ID {
		t.Fatalf("expected merged OCR hit A(%d), got %+v", itemA.ID, ftsRes)
	}
}

/**
 * TestSearchFiltersTopSourceAppsAndLocateHistory 验证多维组合筛选、分页、高频来源前 6 与完整历史位置定位。
 */
func TestSearchFiltersTopSourceAppsAndLocateHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()

	now := time.Now().UTC().Truncate(time.Millisecond)
	boards, err := repo.ListPinboards(ctx)
	if err != nil {
		t.Fatalf("ListPinboards: %v", err)
	}
	bookmarkID := boards[1].ID
	codeBoardID := boards[2].ID

	seedItems := []*domain.ClipItem{
		{
			ContentType:    domain.ContentTypeCode,
			Title:          "SQLite 仓储实现",
			ContentText:    "func UpdateOCRText(ctx context.Context) error",
			ContentHash:    "filter-1",
			SourceApp:      "VSCode",
			SourceBundleID: "com.microsoft.VSCode",
			PinboardID:     &codeBoardID,
			IsPinned:       true,
			CreatedAt:      now.Add(-2 * time.Hour),
			LastCopiedAt:   now.Add(-2 * time.Hour),
		},
		{
			ContentType:    domain.ContentTypeLink,
			Title:          "Go 官方文档",
			ContentText:    "https://go.dev/doc/effective_go",
			ContentHash:    "filter-2",
			SourceApp:      "Safari",
			SourceBundleID: "com.apple.Safari",
			PinboardID:     &bookmarkID,
			CreatedAt:      now.Add(-1 * time.Hour),
			LastCopiedAt:   now.Add(-1 * time.Hour),
		},
		{
			ContentType:    domain.ContentTypeImage,
			Title:          "系统报错截图",
			ContentText:    "",
			OCRText:        "数据库连接超时错误码 E5002",
			ContentHash:    "filter-3",
			SourceApp:      "AmberClipper",
			SourceBundleID: "com.amberclipper.app",
			SourceType:     domain.SourceTypeLocalScreenshot,
			CreatedAt:      now.Add(-4 * 24 * time.Hour),
			LastCopiedAt:   now.Add(-4 * 24 * time.Hour),
		},
		{
			ContentType:    domain.ContentTypeText,
			Title:          "二十天前笔记",
			ContentText:    "季度复盘与目标拆解",
			ContentHash:    "filter-4",
			SourceApp:      "Notes",
			SourceBundleID: "com.apple.Notes",
			CreatedAt:      now.Add(-20 * 24 * time.Hour),
			LastCopiedAt:   now.Add(-20 * 24 * time.Hour),
		},
		{
			ContentType:    domain.ContentTypeColor,
			Title:          "#C98A2C",
			ContentText:    "#C98A2C",
			ContentHash:    "filter-5",
			SourceApp:      "Figma",
			SourceBundleID: "com.figma.Desktop",
			PinboardID:     &codeBoardID,
			CreatedAt:      now.Add(-45 * 24 * time.Hour),
			LastCopiedAt:   now.Add(-45 * 24 * time.Hour),
		},
	}

	if err := repo.CreateBatch(ctx, seedItems); err != nil {
		t.Fatalf("CreateBatch failed: %v", err)
	}

	// 1. 组合筛选：分组 + 类型 + 驼峰子词 + 来源 Bundle ID。
	res, err := repo.Search(ctx, domain.SearchQuery{
		Keyword:      "OCRText",
		ContentTypes: []domain.ContentType{domain.ContentTypeCode},
		PinboardID:   &codeBoardID,
		SourceApp:    "com.microsoft.VSCode",
	})
	if err != nil {
		t.Fatalf("combined search failed: %v", err)
	}
	if res.Total != 1 || res.Items[0].ID != seedItems[0].ID {
		t.Fatalf("expected code item hit, got %+v", res)
	}

	// 2. 以文搜图（OCR 文本）+ 时间范围（近 7 天）。
	ocrRes, err := repo.Search(ctx, domain.SearchQuery{
		Keyword:      "连接超时 E5002",
		ContentTypes: []domain.ContentType{domain.ContentTypeImage},
		TimeRange:    domain.TimeRangeLast7Days,
	})
	if err != nil {
		t.Fatalf("ocr search failed: %v", err)
	}
	if ocrRes.Total != 1 || ocrRes.Items[0].ID != seedItems[2].ID {
		t.Fatalf("expected image ocr hit, got %+v", ocrRes)
	}

	// 3. 时间范围筛选校验（近 30 天应排除 45 天前的色值卡片）。
	res30d, err := repo.Search(ctx, domain.SearchQuery{TimeRange: domain.TimeRangeLast30Days})
	if err != nil {
		t.Fatalf("30d search failed: %v", err)
	}
	if res30d.Total != 4 {
		t.Fatalf("expected 4 items within 30d, got %d", res30d.Total)
	}

	// 4. 定位到完整历史：与完整列表真实下标逐一比对。
	fullRes, err := repo.Search(ctx, domain.SearchQuery{Limit: 50})
	if err != nil {
		t.Fatalf("full search failed: %v", err)
	}
	for expectedIdx, item := range fullRes.Items {
		gotIdx, err := repo.LocateHistoryIndex(ctx, item.ID)
		if err != nil {
			t.Fatalf("LocateHistoryIndex(%d) failed: %v", item.ID, err)
		}
		if gotIdx != expectedIdx {
			t.Fatalf("LocateHistoryIndex(%d) = %d, want %d", item.ID, gotIdx, expectedIdx)
		}
	}

	// 5. 高频来源应用前 6 统计。
	appCounts := []struct {
		name   string
		bundle string
		count  int
	}{
		{"AppA", "com.test.a", 9},
		{"AppB", "com.test.b", 7},
		{"AppC", "com.test.c", 6},
		{"AppD", "com.test.d", 5},
		{"AppE", "com.test.e", 4},
		{"AppF", "com.test.f", 3},
		{"AppG", "com.test.g", 2},
	}
	seq := 0
	for _, ac := range appCounts {
		for i := 0; i < ac.count; i++ {
			seq++
			if err := repo.Create(ctx, &domain.ClipItem{
				ContentType:    domain.ContentTypeText,
				Title:          fmt.Sprintf("%s-%d", ac.name, i),
				ContentText:    fmt.Sprintf("payload-%d", seq),
				ContentHash:    fmt.Sprintf("top-app-hash-%d", seq),
				SourceApp:      ac.name,
				SourceBundleID: ac.bundle,
				CreatedAt:      now.Add(-time.Duration(seq) * time.Second),
				LastCopiedAt:   now.Add(-time.Duration(seq) * time.Second),
			}); err != nil {
				t.Fatalf("create app stat clip: %v", err)
			}
		}
	}

	top6, err := repo.TopSourceApps(ctx, 6)
	if err != nil {
		t.Fatalf("TopSourceApps failed: %v", err)
	}
	if len(top6) != 6 {
		t.Fatalf("expected 6 top source apps, got %d", len(top6))
	}
	wantTop := []struct {
		name  string
		count int
	}{
		{"AppA", 9},
		{"AppB", 7},
		{"AppC", 6},
		{"AppD", 5},
		{"AppE", 4},
		{"AppF", 3},
	}
	for i, w := range wantTop {
		if top6[i].SourceApp != w.name || top6[i].Count != w.count {
			t.Fatalf("top6[%d] = %+v, want (%s, %d)", i, top6[i], w.name, w.count)
		}
	}
}

/**
 * TestMediaStoreAndDeletionConsistency 验证图片哈希去重落盘、缩略图等比缩放、共享引用保护、硬删除与保留清理同步删盘、敏感凭证无条件销毁。
 */
func TestMediaStoreAndDeletionConsistency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	media := store.Media()

	// 1. 测试大图 PNG（960x640 -> 缩略图 480x320）与小图 JPEG（300x200 -> 不放大）。
	largePNG := makeTestPNG(t, 960, 640, color.RGBA{R: 201, G: 138, B: 44, A: 255})
	saved1, err := media.SaveImage(largePNG)
	if err != nil {
		t.Fatalf("SaveImage large PNG failed: %v", err)
	}
	if saved1.Width != 960 || saved1.Height != 640 || saved1.Format != "png" {
		t.Fatalf("unexpected saved1 metadata: %+v", saved1)
	}
	assertFileExists(t, saved1.OriginalPath)
	assertFileExists(t, saved1.ThumbPath)

	// 校验缩略图尺寸。
	thumbBytes, err := os.ReadFile(saved1.ThumbPath)
	if err != nil {
		t.Fatalf("read thumb: %v", err)
	}
	thumbCfg, _, err := image.DecodeConfig(bytes.NewReader(thumbBytes))
	if err != nil {
		t.Fatalf("decode thumb config: %v", err)
	}
	if thumbCfg.Width != 480 || thumbCfg.Height != 320 {
		t.Fatalf("expected thumbnail 480x320, got %dx%d", thumbCfg.Width, thumbCfg.Height)
	}

	// 同内容哈希去重复用磁盘路径。
	saved1Dup, err := media.SaveImage(largePNG)
	if err != nil {
		t.Fatalf("SaveImage duplicate failed: %v", err)
	}
	if saved1Dup.OriginalPath != saved1.OriginalPath || saved1Dup.ThumbPath != saved1.ThumbPath {
		t.Fatalf("expected deduplicated paths, got %+v vs %+v", saved1Dup, saved1)
	}

	smallJPG := makeTestJPEG(t, 300, 200, color.RGBA{R: 82, G: 109, B: 130, A: 255})
	savedSmall, err := media.SaveImage(smallJPG)
	if err != nil {
		t.Fatalf("SaveImage small JPEG failed: %v", err)
	}
	if filepath.Ext(savedSmall.OriginalPath) != ".jpg" {
		t.Fatalf("expected .jpg original, got %q", savedSmall.OriginalPath)
	}
	smallThumbBytes, err := os.ReadFile(savedSmall.ThumbPath)
	if err != nil {
		t.Fatalf("read small thumb: %v", err)
	}
	smallThumbCfg, _, err := image.DecodeConfig(bytes.NewReader(smallThumbBytes))
	if err != nil {
		t.Fatalf("decode small thumb config: %v", err)
	}
	if smallThumbCfg.Width != 300 || smallThumbCfg.Height != 200 {
		t.Fatalf("expected small image not upscaled (300x200), got %dx%d", smallThumbCfg.Width, smallThumbCfg.Height)
	}

	// 2. 共享引用安全删除：两条记录引用同一媒体文件，删第一条时不删盘，删第二条时物理删除。
	now := time.Now().UTC().Truncate(time.Millisecond)
	sharedA := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "共享截图 A",
		ContentHash:       "shared-img-a",
		MediaOriginalPath: saved1.OriginalPath,
		MediaThumbPath:    saved1.ThumbPath,
		ImageWidth:        saved1.Width,
		ImageHeight:       saved1.Height,
		ByteSize:          saved1.ByteSize,
		CreatedAt:         now,
		LastCopiedAt:      now,
	}
	sharedB := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "共享截图 B",
		ContentHash:       "shared-img-b",
		MediaOriginalPath: saved1.OriginalPath,
		MediaThumbPath:    saved1.ThumbPath,
		ImageWidth:        saved1.Width,
		ImageHeight:       saved1.Height,
		ByteSize:          saved1.ByteSize,
		CreatedAt:         now,
		LastCopiedAt:      now,
	}
	if err := repo.CreateBatch(ctx, []*domain.ClipItem{sharedA, sharedB}); err != nil {
		t.Fatalf("create shared image clips: %v", err)
	}

	resDelA, err := repo.HardDelete(ctx, []int64{sharedA.ID})
	if err != nil {
		t.Fatalf("HardDelete A failed: %v", err)
	}
	if resDelA.Count != 1 || len(resDelA.RemovedMediaPaths) != 0 {
		t.Fatalf("expected 0 removed files while B still references media, got %+v", resDelA)
	}
	assertFileExists(t, saved1.OriginalPath)
	assertFileExists(t, saved1.ThumbPath)

	resDelB, err := repo.HardDelete(ctx, []int64{sharedB.ID})
	if err != nil {
		t.Fatalf("HardDelete B failed: %v", err)
	}
	if resDelB.Count != 1 || len(resDelB.RemovedMediaPaths) != 2 {
		t.Fatalf("expected 2 removed files after last reference deleted, got %+v", resDelB)
	}
	assertFileNotExists(t, saved1.OriginalPath)
	assertFileNotExists(t, saved1.ThumbPath)

	// 3. 保留上限清理：验证超期与超限记录连同磁盘文件被彻底删除，同时置顶与分组条目完好无损。
	boards, err := repo.ListPinboards(ctx)
	if err != nil {
		t.Fatalf("ListPinboards: %v", err)
	}
	commonBoardID := boards[0].ID

	imgOldNormal, err := media.SaveImage(makeTestPNG(t, 120, 120, color.RGBA{R: 10, G: 20, B: 30, A: 255}))
	if err != nil {
		t.Fatalf("save old normal image: %v", err)
	}
	imgOverflowNormal, err := media.SaveImage(makeTestPNG(t, 120, 120, color.RGBA{R: 40, G: 50, B: 60, A: 255}))
	if err != nil {
		t.Fatalf("save overflow normal image: %v", err)
	}
	imgPinnedOld, err := media.SaveImage(makeTestPNG(t, 120, 120, color.RGBA{R: 70, G: 80, B: 90, A: 255}))
	if err != nil {
		t.Fatalf("save pinned old image: %v", err)
	}
	imgBoardOld, err := media.SaveImage(makeTestPNG(t, 120, 120, color.RGBA{R: 100, G: 110, B: 120, A: 255}))
	if err != nil {
		t.Fatalf("save board old image: %v", err)
	}

	oldNormal := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "超期普通图片",
		ContentHash:       "ret-old-normal",
		MediaOriginalPath: imgOldNormal.OriginalPath,
		MediaThumbPath:    imgOldNormal.ThumbPath,
		CreatedAt:         now.Add(-15 * 24 * time.Hour),
		LastCopiedAt:      now.Add(-15 * 24 * time.Hour),
	}
	overflowNormal := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "超量普通图片",
		ContentHash:       "ret-overflow-normal",
		MediaOriginalPath: imgOverflowNormal.OriginalPath,
		MediaThumbPath:    imgOverflowNormal.ThumbPath,
		CreatedAt:         now.Add(-3 * time.Hour),
		LastCopiedAt:      now.Add(-3 * time.Hour),
	}
	keepNormal1 := &domain.ClipItem{
		ContentType:  domain.ContentTypeText,
		Title:        "最新普通 1",
		ContentText:  "keep 1",
		ContentHash:  "ret-keep-1",
		CreatedAt:    now.Add(-1 * time.Hour),
		LastCopiedAt: now.Add(-1 * time.Hour),
	}
	keepNormal2 := &domain.ClipItem{
		ContentType:  domain.ContentTypeText,
		Title:        "最新普通 2",
		ContentText:  "keep 2",
		ContentHash:  "ret-keep-2",
		CreatedAt:    now.Add(-2 * time.Hour),
		LastCopiedAt: now.Add(-2 * time.Hour),
	}
	pinnedOld := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "超期置顶受保护",
		ContentHash:       "ret-pinned-old",
		MediaOriginalPath: imgPinnedOld.OriginalPath,
		MediaThumbPath:    imgPinnedOld.ThumbPath,
		IsPinned:          true,
		CreatedAt:         now.Add(-60 * 24 * time.Hour),
		LastCopiedAt:      now.Add(-60 * 24 * time.Hour),
	}
	boardOld := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "超期分组受保护",
		ContentHash:       "ret-board-old",
		MediaOriginalPath: imgBoardOld.OriginalPath,
		MediaThumbPath:    imgBoardOld.ThumbPath,
		PinboardID:        &commonBoardID,
		CreatedAt:         now.Add(-60 * 24 * time.Hour),
		LastCopiedAt:      now.Add(-60 * 24 * time.Hour),
	}

	if err := repo.CreateBatch(ctx, []*domain.ClipItem{
		oldNormal, overflowNormal, keepNormal1, keepNormal2, pinnedOld, boardOld,
	}); err != nil {
		t.Fatalf("create retention items: %v", err)
	}

	cleanupRes, err := repo.EnforceRetention(ctx, domain.RetentionCount(2), domain.RetentionDays7, now)
	if err != nil {
		t.Fatalf("EnforceRetention failed: %v", err)
	}
	if cleanupRes.Count != 2 {
		t.Fatalf("expected 2 unprotected records cleaned, got %d (%+v)", cleanupRes.Count, cleanupRes)
	}
	assertFileNotExists(t, imgOldNormal.OriginalPath)
	assertFileNotExists(t, imgOldNormal.ThumbPath)
	assertFileNotExists(t, imgOverflowNormal.OriginalPath)
	assertFileNotExists(t, imgOverflowNormal.ThumbPath)

	// 受保护的置顶与分组条目及其磁盘文件必须完好。
	if _, err := repo.GetByID(ctx, pinnedOld.ID); err != nil {
		t.Fatalf("pinned item should survive retention: %v", err)
	}
	if _, err := repo.GetByID(ctx, boardOld.ID); err != nil {
		t.Fatalf("pinboard item should survive retention: %v", err)
	}
	assertFileExists(t, imgPinnedOld.OriginalPath)
	assertFileExists(t, imgPinnedOld.ThumbPath)
	assertFileExists(t, imgBoardOld.OriginalPath)
	assertFileExists(t, imgBoardOld.ThumbPath)

	// 4. 敏感凭证到期清理：即使置顶并归属分组，也必须无条件彻底删除 DB 与磁盘文件。
	secretImg, err := media.SaveImage(makeTestPNG(t, 120, 120, color.RGBA{R: 200, G: 60, B: 60, A: 255}))
	if err != nil {
		t.Fatalf("save secret image: %v", err)
	}
	expiredAt := now.Add(-10 * time.Second)
	futureAt := now.Add(5 * time.Minute)

	expiredSecret := &domain.ClipItem{
		ContentType:       domain.ContentTypeSecret,
		Title:             "过期密钥截图",
		ContentText:       "sk-live-secret-expired",
		ContentHash:       "secret-expired-hash",
		MediaOriginalPath: secretImg.OriginalPath,
		MediaThumbPath:    secretImg.ThumbPath,
		IsPinned:          true,
		PinboardID:        &commonBoardID,
		IsSecret:          true,
		ExpiresAt:         &expiredAt,
		CreatedAt:         now.Add(-2 * time.Minute),
		LastCopiedAt:      now.Add(-2 * time.Minute),
	}
	activeSecret := &domain.ClipItem{
		ContentType:  domain.ContentTypeSecret,
		Title:        "未过期令牌",
		ContentText:  "sk-live-secret-active",
		ContentHash:  "secret-active-hash",
		IsSecret:     true,
		ExpiresAt:    &futureAt,
		CreatedAt:    now,
		LastCopiedAt: now,
	}
	if err := repo.CreateBatch(ctx, []*domain.ClipItem{expiredSecret, activeSecret}); err != nil {
		t.Fatalf("create secrets: %v", err)
	}

	secretCleanup, err := repo.PurgeExpiredSecrets(ctx, now)
	if err != nil {
		t.Fatalf("PurgeExpiredSecrets failed: %v", err)
	}
	if secretCleanup.Count != 1 || secretCleanup.DeletedIDs[0] != expiredSecret.ID {
		t.Fatalf("expected expired secret purged, got %+v", secretCleanup)
	}
	if _, err := repo.GetByID(ctx, expiredSecret.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected expired secret deleted from db, got err=%v", err)
	}
	assertFileNotExists(t, secretImg.OriginalPath)
	assertFileNotExists(t, secretImg.ThumbPath)

	if _, err := repo.GetByID(ctx, activeSecret.ID); err != nil {
		t.Fatalf("active secret should remain: %v", err)
	}

	// 5. 软删除、恢复与回收站清空测试（保留小图 JPEG 作为验证）。
	trashClip := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "待回收图片",
		ContentHash:       "trash-img-hash",
		MediaOriginalPath: savedSmall.OriginalPath,
		MediaThumbPath:    savedSmall.ThumbPath,
		CreatedAt:         now,
		LastCopiedAt:      now,
	}
	if err := repo.Create(ctx, trashClip); err != nil {
		t.Fatalf("create trash clip: %v", err)
	}
	if err := repo.SoftDelete(ctx, []int64{trashClip.ID}, now.Add(-25*time.Hour)); err != nil {
		t.Fatalf("SoftDelete failed: %v", err)
	}
	// 软删除状态下磁盘文件应保留以便 24 小时内恢复。
	assertFileExists(t, savedSmall.OriginalPath)
	assertFileExists(t, savedSmall.ThumbPath)
	if _, err := repo.LocateHistoryIndex(ctx, trashClip.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("soft deleted item should not be located in active history, err=%v", err)
	}

	if err := repo.Restore(ctx, []int64{trashClip.ID}); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restored, err := repo.GetByID(ctx, trashClip.ID)
	if err != nil || restored.IsDeleted() {
		t.Fatalf("expected restored clip active, got %+v err=%v", restored, err)
	}

	// 再次软删除为 25 小时前并通过 PurgeExpiredTrash 彻底物理删除。
	if err := repo.SoftDelete(ctx, []int64{trashClip.ID}, now.Add(-25*time.Hour)); err != nil {
		t.Fatalf("SoftDelete again failed: %v", err)
	}
	trashPurge, err := repo.PurgeExpiredTrash(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("PurgeExpiredTrash failed: %v", err)
	}
	if trashPurge.Count != 1 {
		t.Fatalf("expected 1 expired trash purged, got %+v", trashPurge)
	}
	assertFileNotExists(t, savedSmall.OriginalPath)
	assertFileNotExists(t, savedSmall.ThumbPath)
}

/**
 * TestPinboardCRUDAndDeleteModes 验证分组新建、修改排序、系统分组删除保护以及删除分组时保留/删除历史两种策略。
 */
func TestPinboardCRUDAndDeleteModes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()

	boards, err := repo.ListPinboards(ctx)
	if err != nil {
		t.Fatalf("ListPinboards: %v", err)
	}
	// 系统预置分组严禁删除。
	if err := repo.DeletePinboard(ctx, boards[0].ID, false, time.Now().UTC()); !errors.Is(err, domain.ErrSystemPinboardProtected) {
		t.Fatalf("expected ErrSystemPinboardProtected, got %v", err)
	}

	// 新建两个自定义分组。
	keepBoard := &domain.Pinboard{Name: "设计灵感", ColorToken: "amber"}
	dropBoard := &domain.Pinboard{Name: "临时项目", ColorToken: "indigo"}
	if err := repo.CreatePinboard(ctx, keepBoard); err != nil {
		t.Fatalf("CreatePinboard keepBoard: %v", err)
	}
	if err := repo.CreatePinboard(ctx, dropBoard); err != nil {
		t.Fatalf("CreatePinboard dropBoard: %v", err)
	}

	keepBoard.Name = "视觉规范"
	keepBoard.SortOrder = 10
	if err := repo.UpdatePinboard(ctx, keepBoard); err != nil {
		t.Fatalf("UpdatePinboard: %v", err)
	}

	now := time.Now().UTC()
	itemKeep := &domain.ClipItem{
		ContentType:  domain.ContentTypeText,
		Title:        "保留历史条目",
		ContentText:  "keep history",
		ContentHash:  "board-keep-item",
		PinboardID:   &keepBoard.ID,
		CreatedAt:    now,
		LastCopiedAt: now,
	}
	itemDrop := &domain.ClipItem{
		ContentType:  domain.ContentTypeText,
		Title:        "随分组删除条目",
		ContentText:  "drop history",
		ContentHash:  "board-drop-item",
		PinboardID:   &dropBoard.ID,
		CreatedAt:    now,
		LastCopiedAt: now,
	}
	if err := repo.CreateBatch(ctx, []*domain.ClipItem{itemKeep, itemDrop}); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}

	// 仅删分组保留历史。
	if err := repo.DeletePinboard(ctx, keepBoard.ID, false, now); err != nil {
		t.Fatalf("DeletePinboard keep items failed: %v", err)
	}
	loadedKeep, err := repo.GetByID(ctx, itemKeep.ID)
	if err != nil {
		t.Fatalf("GetByID itemKeep failed: %v", err)
	}
	if loadedKeep.IsDeleted() || loadedKeep.PinboardID != nil {
		t.Fatalf("expected itemKeep preserved without pinboard, got %+v", loadedKeep)
	}

	// 连同组内记录一起删除（移入回收站）。
	if err := repo.DeletePinboard(ctx, dropBoard.ID, true, now); err != nil {
		t.Fatalf("DeletePinboard delete items failed: %v", err)
	}
	loadedDrop, err := repo.GetByID(ctx, itemDrop.ID)
	if err != nil {
		t.Fatalf("GetByID itemDrop failed: %v", err)
	}
	if !loadedDrop.IsDeleted() || loadedDrop.PinboardID != nil {
		t.Fatalf("expected itemDrop soft-deleted and detached, got %+v", loadedDrop)
	}
}

/**
 * TestClipMutationsClearUnpinnedAndEmptyTrash 验证单条编辑、内联改标题、OCR 回写索引同步、归组、清空未置顶与彻底清空回收站。
 */
func TestClipMutationsClearUnpinnedAndEmptyTrash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()
	media := store.Media()

	boards, err := repo.ListPinboards(ctx)
	if err != nil {
		t.Fatalf("ListPinboards: %v", err)
	}
	board0, err := repo.GetPinboard(ctx, boards[0].ID)
	if err != nil || board0.Name != SystemPinboardCommon {
		t.Fatalf("GetPinboard failed: board=%+v err=%v", board0, err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	item := &domain.ClipItem{
		ContentType:  domain.ContentTypeImage,
		Title:        "原始截图标题",
		ContentText:  "",
		ContentHash:  "mut-hash-1",
		SourceApp:    "AmberClipper",
		SourceType:   domain.SourceTypeLocalScreenshot,
		CreatedAt:    now,
		LastCopiedAt: now,
	}
	if err := repo.Create(ctx, item); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	found, err := repo.FindByHash(ctx, "mut-hash-1")
	if err != nil || found.ID != item.ID {
		t.Fatalf("FindByHash failed: %+v err=%v", found, err)
	}

	if err := repo.UpdateTitle(ctx, item.ID, "更新后截图标题"); err != nil {
		t.Fatalf("UpdateTitle failed: %v", err)
	}
	if err := repo.UpdateOCRText(ctx, item.ID, "离线识别关键字 琥珀引擎"); err != nil {
		t.Fatalf("UpdateOCRText failed: %v", err)
	}
	if err := repo.AssignPinboard(ctx, item.ID, &board0.ID); err != nil {
		t.Fatalf("AssignPinboard failed: %v", err)
	}

	// 验证标题与 OCR 更新均同步至 FTS5。
	hitTitle, err := repo.Search(ctx, domain.SearchQuery{Keyword: "更新后截图"})
	if err != nil || hitTitle.Total != 1 {
		t.Fatalf("search updated title failed: %+v err=%v", hitTitle, err)
	}
	hitOCR, err := repo.Search(ctx, domain.SearchQuery{Keyword: "琥珀引擎"})
	if err != nil || hitOCR.Total != 1 {
		t.Fatalf("search updated ocr failed: %+v err=%v", hitOCR, err)
	}

	// 全量 Update 验证。
	loaded, err := repo.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	loaded.Title = "全量更新标题"
	loaded.ContentText = "附加正文说明"
	if err := repo.Update(ctx, loaded); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	hitUpdated, err := repo.Search(ctx, domain.SearchQuery{Keyword: "附加正文"})
	if err != nil || hitUpdated.Total != 1 {
		t.Fatalf("search updated content failed: %+v err=%v", hitUpdated, err)
	}

	// ClearUnpinned 仅将未置顶且未归入分组的条目移入回收站，EmptyTrash 彻底删 DB 与磁盘文件。
	imgSaved, err := media.SaveImage(makeTestPNG(t, 160, 160, color.RGBA{R: 120, G: 140, B: 160, A: 255}))
	if err != nil {
		t.Fatalf("SaveImage: %v", err)
	}
	unprotected := &domain.ClipItem{
		ContentType:       domain.ContentTypeImage,
		Title:             "普通待清空截图",
		ContentHash:       "mut-hash-unprotected",
		MediaOriginalPath: imgSaved.OriginalPath,
		MediaThumbPath:    imgSaved.ThumbPath,
		CreatedAt:         now,
		LastCopiedAt:      now,
	}
	if err := repo.Create(ctx, unprotected); err != nil {
		t.Fatalf("Create unprotected: %v", err)
	}

	cleared, err := repo.ClearUnpinned(ctx, now)
	if err != nil || cleared != 1 {
		t.Fatalf("ClearUnpinned expected 1, got %d err=%v", cleared, err)
	}
	// item 已归入分组，不应受 ClearUnpinned 影响。
	stillActive, err := repo.GetByID(ctx, item.ID)
	if err != nil || stillActive.IsDeleted() {
		t.Fatalf("pinboard item should remain active after ClearUnpinned: %+v err=%v", stillActive, err)
	}

	emptied, err := repo.EmptyTrash(ctx)
	if err != nil || emptied.Count != 1 {
		t.Fatalf("EmptyTrash expected 1, got %+v err=%v", emptied, err)
	}
	assertFileNotExists(t, imgSaved.OriginalPath)
	assertFileNotExists(t, imgSaved.ThumbPath)

	// 验证 MediaStore.DeleteFiles 拒绝删除媒体目录之外的外部文件。
	outsideFile := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	removed, err := media.DeleteFiles([]string{outsideFile})
	if err != nil || len(removed) != 0 {
		t.Fatalf("expected outside file skipped, removed=%v err=%v", removed, err)
	}
	assertFileExists(t, outsideFile)
}

/**
 * TestSettingsRepositoryAndServiceIntegration 验证 app_settings 持久化读写及与 settings.Service 的端到端集成。
 */
func TestSettingsRepositoryAndServiceIntegration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseDir := t.TempDir()

	store, err := Open(baseDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, err := store.Settings().LoadSettings(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on empty settings table, got %v", err)
	}

	svc := settings.NewService(store.Settings())
	loadedDefaults, err := svc.Load(ctx)
	if err != nil {
		t.Fatalf("Service.Load defaults failed: %v", err)
	}
	if loadedDefaults.ThemePack != domain.ThemePackAmber || loadedDefaults.PanelOpacity != domain.DefaultPanelOpacity {
		t.Fatalf("unexpected defaults: %+v", loadedDefaults)
	}

	_, err = svc.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ThemePack = domain.ThemePackCool
		cfg.AppearanceMode = domain.AppearanceModeDark
		cfg.PanelOpacity = 76
		cfg.RetentionCount = domain.RetentionCount5000
		cfg.DockEdge = domain.DockEdgeRight
		cfg.WindowGeometry.DockEdge = domain.DockEdgeRight
		cfg.WindowGeometry.DrawerWidth = 420
		cfg.SafeBlurEnabled = true
	})
	if err != nil {
		t.Fatalf("Service.Update failed: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened, err := Open(baseDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()

	svc2 := settings.NewService(reopened.Settings())
	persisted, err := svc2.Load(ctx)
	if err != nil {
		t.Fatalf("reload settings failed: %v", err)
	}
	if persisted.ThemePack != domain.ThemePackCool ||
		persisted.AppearanceMode != domain.AppearanceModeDark ||
		persisted.PanelOpacity != 76 ||
		persisted.RetentionCount != domain.RetentionCount5000 ||
		persisted.DockEdge != domain.DockEdgeRight ||
		persisted.WindowGeometry.DrawerWidth != 420 ||
		!persisted.SafeBlurEnabled {
		t.Fatalf("persisted settings mismatch: %+v", persisted)
	}
}

/**
 * TestFTS5Performance10kMixedCorpus 构造 10,000 条中英文、代码与 OCR 混合记录，
 * 验证单字、中文短语、英文前缀、代码标识符与组合检索的准确性，并严格断言单次与平均耗时均小于 50 ms。
 */
func TestFTS5Performance10kMixedCorpus(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)
	repo := store.Clips()

	// 竞态检测器下耗时没有性能含义，只核对检索结果，语料缩小到仍能覆盖全部查询的规模；万条与耗时红线由常规运行把关。
	totalRecords, anchors := 10000, [3]int{1357, 4242, 8888}
	if raceEnabled {
		totalRecords, anchors = 1000, [3]int{137, 422, 888}
	}
	baseTime := time.Now().UTC().Add(-10 * time.Hour)
	apps := []struct {
		name   string
		bundle string
	}{
		{"VSCode", "com.microsoft.VSCode"},
		{"Safari", "com.apple.Safari"},
		{"Ghostty", "com.mitchellh.ghostty"},
		{"Figma", "com.figma.Desktop"},
		{"Notes", "com.apple.Notes"},
		{"AmberClipper", "com.amberclipper.app"},
	}

	topics := []string{
		"原生毛玻璃悬浮窗口布局参数与高分屏缩放矩阵",
		"离线光学字符识别引擎与二维码本地解析管线",
		"剪贴板隐私标记过滤与密码管理器忽略名单策略",
		"区域截图矢量标注撤销栈与实时像素取色放大镜",
		"多条件分页查询索引优化与事务一致性磁盘清理",
		"桌面悬浮贴图鼠标穿透模式与半透明对照视图",
		"顺序粘贴队列先进先出出队策略与表格自动换行",
		"本地文本工坊正则替换与动态模板变量填充",
		"全局快捷键冲突检测与系统菜单栏常驻交互",
		"本地加密私密分组密钥派生与异常退出恢复机制",
	}
	codeFuncs := []string{
		"HandlePasteboardSync",
		"ComputeSnapPreviewRect",
		"RecognizeVisionOCR",
		"MaskSensitiveSecret",
		"BuildThumbnailPNG",
		"EnforceHistoryLimit",
		"NormalizeShortcutKey",
		"StripTrackingParams",
		"DispatchDirectPaste",
		"ResolveSemanticTheme",
	}

	items := make([]*domain.ClipItem, 0, totalRecords)
	for i := 0; i < totalRecords; i++ {
		app := apps[i%len(apps)]
		topic := topics[(i/7)%len(topics)]
		ct := domain.ContentTypeText
		ocr := ""
		title := fmt.Sprintf("记录 #%05d %s", i, string([]rune(topic)[:6]))
		body := fmt.Sprintf("第 %d 条本地历史：%s；func ProcessClipItem_%d(ctx context.Context) error { return nil }", i, topic, i)

		switch i % 5 {
		case 1:
			ct = domain.ContentTypeCode
			fnName := codeFuncs[(i/5)%len(codeFuncs)]
			title = fmt.Sprintf("handler_%05d.go", i)
			body = fmt.Sprintf("type ClipWorker%d struct { MediaStorePath string }\nfunc %s() error", i, fnName)
		case 2:
			ct = domain.ContentTypeImage
			title = fmt.Sprintf("本机截图 %05d", i)
			body = ""
			ocr = fmt.Sprintf("屏幕截图文字识别结果 编号 %d %s", i, topic)
		case 3:
			ct = domain.ContentTypeLink
			title = fmt.Sprintf("技术文章 %05d", i)
			body = fmt.Sprintf("https://docs.amberclipper.local/articles/%d?lang=zh", i)
		case 4:
			ct = domain.ContentTypeColor
			title = fmt.Sprintf("#%02X%02X%02X", (i*17)%256, (i*31)%256, (i*47)%256)
			body = title
		}

		// 注入若干精确锚点记录用于精准命中校验。
		switch i {
		case anchors[0]:
			ct = domain.ContentTypeImage
			title = "琥珀截图性能报告"
			ocr = "离线视觉引擎识别：琥珀毛玻璃检索延迟监控指标 P99 达标"
			app = apps[5]
		case anchors[1]:
			ct = domain.ContentTypeCode
			title = "sqlite_wal_benchmark.go"
			body = "func EnforceRetentionPolicy(maxCount int) error { // 琥珀剪贴板核心引擎 }"
			app = apps[0]
		case anchors[2]:
			ct = domain.ContentTypeText
			title = "稀缺单字锚点 饕"
			body = "用于验证一万条中文单字倒排索引极速命中：饕餮架构评审"
			app = apps[4]
		}

		ts := baseTime.Add(time.Duration(i) * time.Millisecond)
		items = append(items, &domain.ClipItem{
			ContentType:    ct,
			Title:          title,
			ContentText:    body,
			OCRText:        ocr,
			ContentHash:    fmt.Sprintf("perf-10k-hash-%05d", i),
			SourceApp:      app.name,
			SourceBundleID: app.bundle,
			SourceType:     domain.SourceTypeSystemCopy,
			CreatedAt:      ts,
			LastCopiedAt:   ts,
		})
	}

	insertStart := time.Now()
	if err := repo.CreateBatch(ctx, items); err != nil {
		t.Fatalf("CreateBatch 10k records failed: %v", err)
	}
	t.Logf("%d 条模拟记录批量写入与 FTS5 建索引用时: %v", totalRecords, time.Since(insertStart))

	queries := []struct {
		name      string
		query     domain.SearchQuery
		wantMin   int
		wantTitle string
	}{
		{
			name:      "中文短语+OCR检索",
			query:     domain.SearchQuery{Keyword: "琥珀毛玻璃检索延迟"},
			wantMin:   1,
			wantTitle: "琥珀截图性能报告",
		},
		{
			name:      "中文单字精准检索",
			query:     domain.SearchQuery{Keyword: "饕"},
			wantMin:   1,
			wantTitle: "稀缺单字锚点 饕",
		},
		{
			name:      "英文代码驼峰标识符检索",
			query:     domain.SearchQuery{Keyword: "EnforceRetentionPolicy"},
			wantMin:   1,
			wantTitle: "sqlite_wal_benchmark.go",
		},
		{
			name:      "代码子词+中文混合检索",
			query:     domain.SearchQuery{Keyword: "Retention 琥珀剪贴板"},
			wantMin:   1,
			wantTitle: "sqlite_wal_benchmark.go",
		},
		{
			name:      "高频中文短语+类型与来源组合筛选",
			query:     domain.SearchQuery{Keyword: "光学字符识别", ContentTypes: []domain.ContentType{domain.ContentTypeImage}, SourceApp: "VSCode"},
			wantMin:   1,
			wantTitle: "",
		},
		{
			name:      "高频英文函数前缀检索",
			query:     domain.SearchQuery{Keyword: "HandlePasteboard"},
			wantMin:   totalRecords / 100,
			wantTitle: "",
		},
	}

	const maxAllowed = 50 * time.Millisecond
	var totalDuration time.Duration
	var maxDuration time.Duration

	for _, tc := range queries {
		start := time.Now()
		res, err := repo.Search(ctx, tc.query)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("[%s] Search failed: %v", tc.name, err)
		}
		if res.Total < tc.wantMin {
			t.Fatalf("[%s] expected at least %d hits, got %d", tc.name, tc.wantMin, res.Total)
		}
		if tc.wantTitle != "" {
			found := false
			for _, item := range res.Items {
				if item.Title == tc.wantTitle {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("[%s] expected title %q in search results, got %d items", tc.name, tc.wantTitle, len(res.Items))
			}
		}

		t.Logf("[10k FTS5] %-24s -> total=%d, elapsed=%v", tc.name, res.Total, elapsed)
		if !raceEnabled && elapsed >= maxAllowed {
			t.Fatalf("[%s] search elapsed %v exceeded hard limit %v", tc.name, elapsed, maxAllowed)
		}
		totalDuration += elapsed
		if elapsed > maxDuration {
			maxDuration = elapsed
		}
	}

	avgDuration := totalDuration / time.Duration(len(queries))
	t.Logf("[10k FTS5 汇总] 查询次数=%d, 平均耗时=%v, 最大单次耗时=%v (红线 < 50ms)", len(queries), avgDuration, maxDuration)
	if !raceEnabled && avgDuration >= maxAllowed {
		t.Fatalf("average FTS5 latency %v exceeded limit %v", avgDuration, maxAllowed)
	}
}
