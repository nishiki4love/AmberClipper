/**
 * @file app_review_fix_test.go
 * @description 多语言复核所发现缺陷的回归测试：队列中的自动标题、编辑保存与同步落库的先后，以及长截图点击区域的接线。
 */
package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/locales"
)

/** TestQueueShowsLocalizedAutoTitles 验证顺序队列里的自动标题与卡片一致，用户自拟的标题保持原样。 */
func TestQueueShowsLocalizedAutoTitles(t *testing.T) {
	env := newBatch3Env(t, nil)
	ctx := context.Background()
	items := []domain.ClipItem{
		{ContentType: domain.ContentTypeImage, SourceType: domain.SourceTypeLocalScreenshot, Title: "截图 800×600（已标注）", ContentHash: "h1", MediaOriginalPath: "/tmp/shot1.png"},
		{ContentType: domain.ContentTypeImage, SourceType: domain.SourceTypeLocalScreenshot, Title: "Invoice（已标注）", ContentHash: "h2", MediaOriginalPath: "/tmp/shot2.png"},
		{ContentType: domain.ContentTypeFile, SourceType: domain.SourceTypeSystemCopy, Title: "a.txt 等 3 项", ContentText: "/tmp/a.txt\n/tmp/b.txt\n/tmp/c.txt", ContentHash: "h3"},
		{ContentType: domain.ContentTypeText, SourceType: domain.SourceTypeSystemCopy, Title: "我的标题", ContentText: "Ada", ContentHash: "h4"},
	}
	for i := range items {
		if err := env.app.store.Clips().Create(ctx, &items[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.app.queueSvc.EnqueueItems(ctx, items); err != nil {
		t.Fatal(err)
	}
	titles := func() (out []string) {
		snap, err := env.app.queueSvc.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range queueCapsuleEntries(snap.Items) {
			out = append(out, e.Title)
		}
		return out
	}
	check := func(want ...string) {
		t.Helper()
		if got := titles(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("队列标题为 %q，期望 %q", got, want)
		}
	}
	check("截图 800×600（已标注）", "Invoice（已标注）", "a.txt 等 3 项", "我的标题")
	i18ntest.Use(t, "en")
	check("Screenshot 800×600 (annotated)", "Invoice (annotated)", "a.txt and others (3 items)", "我的标题")

	// 原记录彻底删除后来源未知，自动标题仍能辨认。
	if _, err := env.app.store.Clips().HardDelete(ctx, []int64{items[0].ID}); err != nil {
		t.Fatal(err)
	}
	if got := titles(); len(got) > 0 && i18ntest.HasChinese(got[0]) {
		t.Errorf("原记录删除后标题为 %q", got[0])
	}
}

/**
 * TestEditSaveNeverOverwritesSyncedContent 让同步与保存同时写同一条目。无论谁先完成，同步来的内容都必须还在库里：
 * 保存先完成时由同步写入，同步先完成时保存须发现基线已变而另存。
 */
func TestEditSaveNeverOverwritesSyncedContent(t *testing.T) {
	env := newBatch4Env(t, nil)
	ctx := context.Background()
	for i := range 120 {
		row := domain.ClipItem{ContentType: domain.ContentTypeText, SourceType: domain.SourceTypeSystemCopy, Title: "标题", ContentText: fmt.Sprintf("base-%d", i)}
		row.ContentHash = domain.ComputeContentHash(row.ContentType, row.ContentText, "", nil, nil)
		if err := env.app.store.Clips().Create(ctx, &row); err != nil {
			t.Fatal(err)
		}
		synced := row
		synced.ContentText = fmt.Sprintf("synced-%d", i)
		synced.ContentHash = domain.ComputeContentHash(row.ContentType, synced.ContentText, "", nil, nil)
		start, done := make(chan struct{}), make(chan error, 1)
		go func() {
			<-start
			done <- env.app.store.Clips().Update(ctx, &synced)
		}()
		close(start)
		if i%2 == 0 {
			env.app.saveQuickLookEdit(row, "标题", fmt.Sprintf("mine-%d", i))
		} else {
			env.app.workshopBase = row
			env.app.handleWorkshopWriteBack(row.ID, fmt.Sprintf("mine-%d", i))
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		env.uiq.Drain()
		if got := env.row(row.ID); got.ContentText != synced.ContentText {
			t.Fatalf("第 %d 次：同步来的内容被覆盖，现为 %q", i, got.ContentText)
		}
	}
}

/** TestScrollInputRegionFollowsControls 验证长截图开始后，叠加窗的点击区域采用界面实测的控制条宽度，并随之更新。 */
func TestScrollInputRegionFollowsControls(t *testing.T) {
	env := newBatch3Env(t, nil)
	env.startWindows()
	display, err := env.app.resolveCursorDisplay()
	if err != nil {
		t.Fatal(err)
	}
	env.app.openScrollCaptureWithSelection(display, domain.Rect{X: 100, Y: 100, Width: 400, Height: 300})
	env.uiq.Drain()
	env.app.mu.Lock()
	st := env.app.scrollUIState
	env.app.mu.Unlock()
	if st == nil || st.Actions.OnHUDLayout == nil {
		t.Fatal("长截图界面应登记布局变化")
	}
	layout := st.HUDLayout()
	layout.ControlBar.Width = 411
	st.Actions.OnHUDLayout(layout)
	region := env.app.scrollOverlayCtrl.InputRegion()
	if len(region) != 2 || region[1] != layout.ControlBar {
		t.Errorf("点击区域为 %+v，期望控制条 %+v", region, layout.ControlBar)
	}
	env.app.closeScrollCapture()
}

/** TestUpdateCheckShowsRealVersion 验证检查更新提示中的版本号来自应用，没有写死。 */
func TestUpdateCheckShowsRealVersion(t *testing.T) {
	for _, lang := range []string{"zh-Hans", "en"} {
		i18ntest.Use(t, lang)
		if got := locales.AppUpToDate("9.8.7"); !strings.Contains(got, "v9.8.7 ") {
			t.Errorf("%s: %q", lang, got)
		}
	}
}
