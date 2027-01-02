package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/clip"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/i18ntest"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/** wantTexts 检查视图中存在与给定文案完全一致的文本，且没有遗漏追踪的信号。 */
func wantTexts(t *testing.T, tt *mygoui.Tester, texts ...string) {
	t.Helper()
	tt.Frame()
	for _, text := range texts {
		if !tt.HasExactText(text) {
			t.Errorf("缺少 %q，当前为 %q", text, tt.Texts())
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("未追踪的信号读取: %v", u)
	}
}

/** englishSampleItems 覆盖全部卡片类型。自动标题按入库格式写成中文，其余为英文用户内容。 */
func englishSampleItems(now time.Time) []domain.ClipItem {
	expires := now.Add(25 * time.Second)
	items := []domain.ClipItem{
		{ContentType: domain.ContentTypeText, Title: "Note", ContentText: "x", SourceApp: "Notes", IsPinned: true},
		{ContentType: domain.ContentTypeImage, Title: "截图 800×600", ImageWidth: 800, ImageHeight: 600, SourceType: domain.SourceTypeLocalScreenshot},
		{ContentType: domain.ContentTypeCode, Title: "main.go", ContentText: "package main\n\nfunc main() {}", SourceApp: "Zed"},
		{ContentType: domain.ContentTypeLink, Title: "example.com", ContentText: "https://example.com/?utm_source=a&id=1", SourceApp: "Safari"},
		{ContentType: domain.ContentTypeColor, Title: "#FF8800", ContentText: "#FF8800", SourceApp: "Figma"},
		{ContentType: domain.ContentTypeFile, Title: "a.pdf 等 2 项", ContentText: "/tmp/a.pdf\n/tmp/b.pdf"},
		{ContentType: domain.ContentTypeSecret, Title: "API 密钥 · sk-••••", ContentText: "sk-abcdefghijklmnopqrstuvwx", IsSecret: true, ExpiresAt: &expires},
		{ContentType: domain.ContentTypeTemplate, Title: "Greeting", ContentText: "Hi {{name}}"},
		{ContentType: domain.ContentTypeText, IsEncrypted: true},
	}
	for i := range items {
		items[i].ID = int64(i + 1)
		if items[i].SourceType == "" {
			items[i].SourceType = domain.SourceTypeSystemCopy
		}
		items[i].CreatedAt, items[i].LastCopiedAt = now, now
		items[i].CharCount = len(items[i].ContentText)
	}
	return items
}

/**
 * TestPanelSwitchesLanguage 在完整主面板中切换语言：卡片、分组、筛选条与辅助功能名称原地更新，
 * 用户改过名的系统分组保持原样，切回中文逐字不变。
 */
func TestPanelSwitchesLanguage(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	st := NewPanelState(nil, Actions{})
	st.Now.Set(now)
	st.SetItems(englishSampleItems(now), 20)
	st.SetPinboards([]domain.Pinboard{
		{ID: 1, Name: "常用片段", SortOrder: 1, IsSystem: true},
		{ID: 2, Name: "我的书签", SortOrder: 2, IsSystem: true},
		{ID: 3, Name: "代码与色值", SortOrder: 3},
	})
	st.FilterBarExpanded.Set(true)
	tt := mygoui.NewTester(PanelView(st), 1040, 1600)
	defer tt.Close()

	chinese := []string{"全部历史", "常用片段", "近 7 天", "1 · Notes · 已置顶", "1 字符", "3 行", "截图 800×600", "已过滤 1 个追踪参数", "共 2 个项目", "a.pdf 等 2 项", "API 密钥 · sk-••••", "标注", "加载更多历史"}
	wantTexts(t, tt, chinese...)

	i18ntest.Switch(t, tt, "en")
	wantTexts(t, tt, "All", "Snippets", "Last 7 days", "1 · Notes · Kept at top", "1 character", "3 lines", "Screenshot 800×600",
		"1 tracking parameter removed", "2 items", "a.pdf and others (2 items)", "API key · sk-••••", "Private item locked", "Annotate", "Load more history")
	// 改过名的系统分组与同名的自建分组都是用户内容。
	wantTexts(t, tt, "我的书签", "代码与色值")
	i18ntest.AssertNoChinese(t, tt, "我的书签", "代码与色值", "Color tag for 我的书签", "Color tag for 代码与色值")

	// 切换之后到来的数据继续使用当前语言，并按数量选择单复数。
	item := st.Items.Peek()[0]
	item.ContentText, item.CharCount = "hello", 5
	st.SetItems([]domain.ClipItem{item}, 1)
	wantTexts(t, tt, "5 characters", "5 characters · Space for Quick Look")
	if st.AssignItemsToPinboard([]domain.ClipItem{item}, 1); st.ToastMessage.Peek() != "Added to “Snippets”" {
		t.Errorf("归组提示 = %q", st.ToastMessage.Peek())
	}
	st.SetItems(nil, 0)
	wantTexts(t, tt, "No clipboard history yet")

	tt.SetLocale("zh-Hans")
	st.SetItems(englishSampleItems(now), 20)
	wantTexts(t, tt, chinese...)
}

/**
 * TestQuickLookSwitchesLanguage 逐类打开速览并切换语言，界面在打开期间更新且不残留中文。
 */
func TestQuickLookSwitchesLanguage(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	want := map[domain.ContentType][2]string{
		domain.ContentTypeText:     {"编辑内容", "Edit"},
		domain.ContentTypeImage:    {"800 × 600 px · 缩放 1.0x", "800 × 600 px · Zoom 1.0x"},
		domain.ContentTypeCode:     {"Go · 3 行 · 28 字符", "Go · 3 lines · 28 characters"},
		domain.ContentTypeLink:     {"纯净链接（已移除 1 个追踪参数）", "Clean link (1 tracking parameter removed)"},
		domain.ContentTypeColor:    {"复制 HEX", "Copy HEX"},
		domain.ContentTypeFile:     {"完整本地路径", "Full path"},
		domain.ContentTypeSecret:   {"临时显示", "Show temporarily"},
		domain.ContentTypeTemplate: {"占位符变量：{{name}}", "Placeholders: {{name}}"},
	}
	for _, item := range englishSampleItems(now) {
		if item.IsEncrypted {
			continue
		}
		t.Run(string(item.ContentType), func(t *testing.T) {
			st := NewPanelState(nil, Actions{})
			st.Now.Set(now)
			st.OpenQuickLook(item)
			tt := mygoui.NewTester(PanelView(st), 1040, 800)
			defer tt.Close()
			tt.Advance(time.Second)
			wantTexts(t, tt, want[item.ContentType][0], "空格或 Esc 返回")
			i18ntest.Switch(t, tt, "en")
			wantTexts(t, tt, want[item.ContentType][1], "Space or Esc to close")
			i18ntest.AssertNoChinese(t, tt)
			if item.ContentType == domain.ContentTypeText {
				st.EnterQuickLookEdit()
				st.QuickLookChange.Set(QuickLookDeleted)
				wantTexts(t, tt, "Save changes")
				i18ntest.AssertNoChinese(t, tt)
			}
		})
	}
}

/**
 * TestNearbyContextSwitchesLanguage 验证已经加载的邻近记录随语言更新相对时间与数量，不需要重新查询。
 */
func TestNearbyContextSwitchesLanguage(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	items := englishSampleItems(now)
	st := NewPanelState(nil, Actions{})
	st.Now.Set(now)
	st.OpenQuickLook(items[1])
	st.SetNearbyContext(st.NearbyContextGeneration(), []clip.ContextEntry{{Item: items[0], Offset: -40 * time.Second, Screenshot: true}})
	tt := mygoui.NewTester(PanelView(st), 1040, 800)
	defer tt.Close()
	tt.Advance(time.Second)
	wantTexts(t, tt, "截图前 40 秒", "前后 2 分钟内有 1 条相关记录")

	i18ntest.Switch(t, tt, "en")
	wantTexts(t, tt, "40 sec before", "1 related item within 2 minutes")
	if _, ok := tt.AccessNamed("Open related item 1: 40 sec before, Text"); !ok {
		t.Error("缺少关联记录的英文名称")
	}
	st.SafeBlurEnabled.Set(true)
	wantTexts(t, tt, "Hidden by privacy blur")
	i18ntest.AssertNoChinese(t, tt)
}

/**
 * TestTrashSwitchesLanguage 验证回收站的数量、剩余时间、确认弹窗与提示随语言变化，标题按系统规则转换。
 */
func TestTrashSwitchesLanguage(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	deleted := now.Add(-22*time.Hour - 30*time.Minute)
	almost := now.Add(-23*time.Hour - 59*time.Minute)
	items := englishSampleItems(now)[:2]
	items[0].DeletedAt, items[1].DeletedAt = &deleted, &almost
	st := NewTrashViewState(mygoui.NewSignal(theme.WarmJadeAmber), TrashViewActions{})
	st.Now.Set(now)
	st.SetItems(items)
	tt := mygoui.NewTester(TrashView(st), 900, 600)
	defer tt.Close()
	wantTexts(t, tt, "共 2 条 · 24 小时后自动清理", "Notes · 文本 · 剩余 2 小时", "本机截图 · 图片 · 剩余 1 分钟")

	i18ntest.Switch(t, tt, "en")
	wantTexts(t, tt, "2 items · Deleted after 24 hours", "Notes · Text · 2 hours left", "Screenshot 800×600")
	st.RequestEmptyTrash()
	wantTexts(t, tt, "Empty trash?", "All 2 items in the trash and their image files will be permanently deleted. This can’t be undone.", "Cancel")
	i18ntest.AssertNoChinese(t, tt)
	st.Confirm.Cancel()
	st.RestoreItem(items[1])
	wantTexts(t, tt, "Restored: Screenshot 800×600", "1 item · Deleted after 24 hours", "Trash")
	st.RestoreAll()
	wantTexts(t, tt, "Restored 1 item", "Trash is empty")
	i18ntest.AssertNoChinese(t, tt)
}

/**
 * TestPermissionGuideSwitchesLanguage 验证两种权限引导在打开期间切换语言。
 */
func TestPermissionGuideSwitchesLanguage(t *testing.T) {
	st := NewPanelState(nil, Actions{OnCheckScreenRecording: func() bool { return false }, OnRequestScreenRecording: func() bool { return false }})
	st.ShowPermissionGuide(PermissionGuideAccessibility)
	tt := mygoui.NewTester(PanelView(st), 1040, 800)
	defer tt.Close()
	tt.Advance(time.Second)
	wantTexts(t, tt, "需要「辅助功能」权限", "2. 勾选启用 AmberClipper 开关")
	i18ntest.Switch(t, tt, "en")
	wantTexts(t, tt, "Accessibility access needed", "2. Turn on AmberClipper", "Not now")
	i18ntest.AssertNoChinese(t, tt)
	st.ShowPermissionGuide(PermissionGuideScreenRecording)
	tt.Advance(time.Second)
	wantTexts(t, tt, "Screen Recording access needed", "Request access")
	i18ntest.AssertNoChinese(t, tt)
}

/**
 * TestConfirmDialogDefaultsFollowLanguage 验证二次确认的默认按钮与保留时长的单复数取当前语言。
 */
func TestConfirmDialogDefaultsFollowLanguage(t *testing.T) {
	i18ntest.Use(t, "en")
	st := NewPanelState(nil, Actions{})
	st.ConfirmDialog.Show(ConfirmDialogSpec{Title: "?"})
	if spec := st.ConfirmDialog.Spec.Peek(); spec.ConfirmLabel != "Confirm" || spec.CancelLabel != "Cancel" {
		t.Errorf("默认按钮 = %q / %q", spec.ConfirmLabel, spec.CancelLabel)
	}
	st.ChangeRetention(st.Settings.Peek().RetentionCount, domain.RetentionDays(1))
	if got := st.ConfirmDialog.Spec.Peek().Message; got != "History older than 1 day will be deleted. Items kept at top and grouped items stay. This can’t be undone." {
		t.Errorf("单数正文 = %q", got)
	}
}
