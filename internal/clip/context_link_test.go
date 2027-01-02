/**
 * @file internal/clip/context_link_test.go
 * @description 邻近上下文关联测试：真实仓储查询、隐私排除与相对时间文案。
 */
package clip

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

/**
 * stubContextFinder 返回预设结果并统计查询次数，用于验证不该查询时确实没有访问仓储。
 */
type stubContextFinder struct {
	items  []domain.ClipItem
	err    error
	calls  int
	window time.Duration
	limit  int
}

func (f *stubContextFinder) FindNearbyContext(_ context.Context, _ domain.ClipItem, window time.Duration, limit int) ([]domain.ClipItem, error) {
	f.calls++
	f.window, f.limit = window, limit
	return f.items, f.err
}

/**
 * TestContextLinkerAgainstStorage 在真实数据库上验证同应用关联、两分钟窗口、8 条上限与相对时间。
 */
func TestContextLinkerAgainstStorage(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	add := func(it domain.ClipItem, offset time.Duration) domain.ClipItem {
		t.Helper()
		it.CreatedAt = base.Add(offset)
		it.LastCopiedAt = it.CreatedAt
		if it.SourceApp == "" {
			it.SourceApp, it.SourceBundleID = "Safari", "com.apple.Safari"
		}
		it.ContentHash = domain.ComputeContentHash(it.ContentType, it.ContentText, "", nil, nil)
		if err := store.Clips().Create(ctx, &it); err != nil {
			t.Fatal(err)
		}
		return it
	}
	text := func(content string) domain.ClipItem {
		return domain.ClipItem{ContentType: domain.ContentTypeText, Title: content, ContentText: content, SourceType: domain.SourceTypeSystemCopy}
	}
	shot := add(domain.ClipItem{
		ContentType: domain.ContentTypeImage, Title: "截图", SourceType: domain.SourceTypeLocalScreenshot,
		SourceApp: domain.SelfAppName, SourceBundleID: domain.SelfBundleID, ContextApp: "Safari", ContextBundleID: "com.apple.Safari",
	}, 0)
	before := add(text("before"), -40*time.Second)
	after := add(text("after"), 65*time.Second)
	add(text("outside"), 121*time.Second)
	secret := text("sk-live-secret")
	secret.IsSecret = true
	add(secret, time.Second)

	linker := NewContextLinker(store.Clips())
	entries, err := linker.FindNearbyContext(ctx, shot)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(entries))
	for i, e := range entries {
		got[i] = fmt.Sprintf("%d %s", e.Item.ID, e.RelativeLabel())
	}
	want := []string{fmt.Sprintf("%d 截图前 40 秒", before.ID), fmt.Sprintf("%d 截图后 1 分 5 秒", after.ID)}
	if !slices.Equal(got, want) {
		t.Fatalf("关联结果 = %v，期望 %v", got, want)
	}
	if entries[0].Offset != -40*time.Second || entries[1].Offset != 65*time.Second {
		t.Fatalf("时间差异常: %v %v", entries[0].Offset, entries[1].Offset)
	}

	for i := range 12 {
		add(text(fmt.Sprintf("more-%d", i)), time.Duration(i+2)*time.Second)
	}
	entries, err = linker.FindNearbyContext(ctx, shot)
	if err != nil || len(entries) != ContextLinkLimit {
		t.Fatalf("应最多返回 %d 条，实际 %d 条，err=%v", ContextLinkLimit, len(entries), err)
	}
}

/**
 * TestContextLinkerSkipsIneligibleItems 验证非图片与私密条目不触发查询，仓储异常返回私密行时也不会透出。
 */
func TestContextLinkerSkipsIneligibleItems(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	image := domain.ClipItem{ID: 1, ContentType: domain.ContentTypeImage, CreatedAt: now}
	finder := &stubContextFinder{items: []domain.ClipItem{{ID: 2, ContentType: domain.ContentTypeText, CreatedAt: now}}}
	linker := NewContextLinker(finder)

	encrypted, secret, unsaved, text := image, image, image, image
	encrypted.IsEncrypted = true
	secret.IsSecret = true
	unsaved.ID = 0
	text.ContentType = domain.ContentTypeText
	for name, item := range map[string]domain.ClipItem{"私密": encrypted, "敏感": secret, "未入库": unsaved, "文本": text} {
		entries, err := linker.FindNearbyContext(ctx, item)
		if err != nil || entries == nil || len(entries) != 0 {
			t.Errorf("%s条目应返回空切片: %v %v", name, entries, err)
		}
	}
	if finder.calls != 0 {
		t.Fatalf("不支持的条目不应查询仓储，实际 %d 次", finder.calls)
	}

	deleted := now
	finder.items = []domain.ClipItem{
		{ID: 1, ContentType: domain.ContentTypeImage, CreatedAt: now},
		{ID: 3, ContentType: domain.ContentTypeText, CreatedAt: now, IsEncrypted: true},
		{ID: 4, ContentType: domain.ContentTypeText, CreatedAt: now, IsSecret: true},
		{ID: 5, ContentType: domain.ContentTypeSecret, CreatedAt: now},
		{ID: 6, ContentType: domain.ContentTypeText, CreatedAt: now, DeletedAt: &deleted},
		{ID: 7, ContentType: domain.ContentTypeText, CreatedAt: now.Add(3 * time.Minute)},
		{ID: 8, ContentType: domain.ContentTypeText, CreatedAt: now},
	}
	entries, err := linker.FindNearbyContext(ctx, image)
	if err != nil || len(entries) != 1 || entries[0].Item.ID != 8 {
		t.Fatalf("只应保留可展示的条目: %+v %v", entries, err)
	}
	if finder.window != 2*time.Minute || finder.limit != 8 {
		t.Fatalf("默认参数应为前后 2 分钟与 8 条，实际 %v %d", finder.window, finder.limit)
	}

	finder.err = errors.New("boom")
	if _, err := linker.FindNearbyContext(ctx, image); !errors.Is(err, finder.err) {
		t.Fatalf("查询错误应向上传递: %v", err)
	}
	var missing *ContextLinker
	if entries, err := missing.FindNearbyContext(ctx, image); err != nil || len(entries) != 0 {
		t.Fatalf("未接线时应安全返回空: %v %v", entries, err)
	}
}

/**
 * TestRelativeContextLabel 覆盖同时、秒、整分钟、分秒混合，以及截图与复制图片两种参照。
 */
func TestRelativeContextLabel(t *testing.T) {
	const shot, copied = true, false
	for _, c := range []struct {
		anchor bool
		offset time.Duration
		want   string
	}{
		{shot, 0, "与截图同时"},
		{shot, -400 * time.Millisecond, "与截图同时"},
		{shot, -40 * time.Second, "截图前 40 秒"},
		{shot, time.Minute, "截图后 1 分钟"},
		{shot, 119600 * time.Millisecond, "截图后 2 分钟"},
		{shot, 65 * time.Second, "截图后 1 分 5 秒"},
		{copied, 0, "与复制图片同时"},
		{copied, -5 * time.Second, "复制图片前 5 秒"},
		{copied, 5 * time.Second, "复制图片后 5 秒"},
	} {
		if got := (ContextEntry{Screenshot: c.anchor, Offset: c.offset}).RelativeLabel(); got != c.want {
			t.Errorf("RelativeLabel(%v) = %q，期望 %q", c.offset, got, c.want)
		}
	}
}
