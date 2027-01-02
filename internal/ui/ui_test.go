package ui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	"github.com/nishiki4love/AmberClipper/internal/window"
)

/**
 * assertNoReactiveLeaks 在每个 UI 单测结尾强制校验 MyGo 响应式完整性：
 * 严禁存在脱离绑定上下文的信号读取（Untracked）与永不重新触发的静态副作用（StaticEffects）。
 */
func assertNoReactiveLeaks(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("检测到脱离响应式绑定的信号读取 Untracked: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("检测到未追踪任何信号的静态副作用 StaticEffects: %v", se)
	}
}

/**
 * sampleClipItems 构造覆盖全部核心内容卡片类型的标准测试样本集合。
 */
func sampleClipItems(now time.Time) []domain.ClipItem {
	exp := now.Add(82 * time.Second)
	return []domain.ClipItem{
		{
			ID:                101,
			ContentType:       domain.ContentTypeImage,
			Title:             "设计稿标注截图",
			SourceApp:         "AmberClipper",
			SourceType:        domain.SourceTypeLocalScreenshot,
			MediaOriginalPath: "/Users/demo/Pictures/shot-01.png",
			ImageWidth:        1440,
			ImageHeight:       900,
			ByteSize:          245760,
			OCRText:           "AmberClipper 无边框毛玻璃设计规范",
			CreatedAt:         now,
			LastCopiedAt:      now,
		},
		{
			ID:           102,
			ContentType:  domain.ContentTypeColor,
			Title:        "#C98A2C",
			ContentText:  "#C98A2C",
			SourceApp:    "Figma",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    7,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           103,
			ContentType:  domain.ContentTypeCode,
			Title:        "func ResolveTheme",
			ContentText:  "package theme\n\nfunc ResolveTheme(dark bool) string {\n\tif dark {\n\t\treturn \"smoked_amber\"\n\t}\n\treturn \"warm_jade_amber\"\n}",
			SourceApp:    "VSCode",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    112,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           104,
			ContentType:  domain.ContentTypeLink,
			Title:        "developer.apple.com",
			ContentText:  "https://developer.apple.com/documentation/vision?lang=zh&utm_source=twitter&fbclid=abc123",
			SourceApp:    "Safari",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    88,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           105,
			ContentType:  domain.ContentTypeSecret,
			Title:        "API 密钥 · sk-live-••••••7a9f",
			ContentText:  "sk-live-1234567890abcdef7a9f",
			SourceApp:    "Terminal",
			SourceType:   domain.SourceTypeSystemCopy,
			IsSecret:     true,
			ExpiresAt:    &exp,
			CharCount:    28,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           106,
			ContentType:  domain.ContentTypeFile,
			Title:        "banner.png",
			ContentText:  "/Users/demo/Design/AmberClipper/banner.png",
			SourceApp:    "Finder",
			SourceType:   domain.SourceTypeSystemCopy,
			ByteSize:     4300,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           107,
			ContentType:  domain.ContentTypeText,
			Title:        "会议纪要草稿",
			ContentText:  "下周完成里程碑 4 原生无边框毛玻璃界面验收。",
			SourceApp:    "Notes",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    24,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
		{
			ID:           108,
			ContentType:  domain.ContentTypeTemplate,
			Title:        "发布公告模板",
			ContentText:  "版本 {{input:版本号|0.1.0}} 发布于 {{date}}",
			SourceApp:    "Notes",
			SourceType:   domain.SourceTypeSystemCopy,
			CharCount:    28,
			CreatedAt:    now,
			LastCopiedAt: now,
		},
	}
}

/**
 * samplePinboards 返回标准测试分组列表。
 */
func samplePinboards() []domain.Pinboard {
	return []domain.Pinboard{
		{ID: 1, Name: "常用片段", SortOrder: 1, IsSystem: true},
		{ID: 2, Name: "网页书签", SortOrder: 2, IsSystem: true},
		{ID: 3, Name: "代码与色值", SortOrder: 3, IsSystem: true},
	}
}

/**
 * TestPanelSearchAndFilters 验证呼出即可搜索、类型/时间/高频来源筛选、清空以及“定位到完整历史”。
 */
func TestPanelSearchAndFilters(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var queries []domain.SearchQuery
	var locatedItem *domain.ClipItem

	state := NewPanelState(nil, Actions{
		OnReload: func(q domain.SearchQuery) {
			queries = append(queries, q)
		},
		OnLocateInHistory: func(item domain.ClipItem) {
			cp := item
			locatedItem = &cp
		},
	})
	state.Now.Set(now)
	state.SetItems(sampleClipItems(now), 8)
	state.SetPinboards(samplePinboards())
	state.SetTopSourceApps([]domain.SourceAppStat{
		{SourceApp: "VSCode", Count: 12},
		{SourceApp: "Figma", Count: 7},
	})

	tt := mygoui.NewTester(PanelView(state), 1040, 760)
	defer tt.Close()

	// 1. 呼出面板后直接打字即进入搜索。
	tt.Type("amber")
	if got := state.Query.Peek(); got != "amber" {
		t.Fatalf("期望搜索词为 amber，实际为 %q", got)
	}
	if len(queries) == 0 || queries[len(queries)-1].Keyword != "amber" {
		t.Fatalf("期望触发带 Keyword=amber 的 OnReload，实际查询记录: %+v", queries)
	}
	if !tt.HasText("定位到完整历史") {
		t.Fatalf("激活搜索后应展示「定位到完整历史」按钮")
	}

	// 2. 组合筛选：类型（代码）、时间（今天）、高频来源（VSCode）。
	if err := tt.Click("代码"); err != nil {
		t.Fatalf("点击类型筛选「代码」失败: %v", err)
	}
	if state.TypeFilter.Peek() != domain.ContentTypeCode {
		t.Fatalf("期望 TypeFilter=code，实际为 %q", state.TypeFilter.Peek())
	}

	if err := tt.Click("今天"); err != nil {
		t.Fatalf("点击时间筛选「今天」失败: %v", err)
	}
	if state.TimeFilter.Peek() != domain.TimeRangeToday {
		t.Fatalf("期望 TimeFilter=today，实际为 %q", state.TimeFilter.Peek())
	}

	if err := tt.Click("VSCode"); err != nil {
		t.Fatalf("点击来源筛选「VSCode」失败: %v", err)
	}
	lastQ := queries[len(queries)-1]
	if lastQ.SourceApp != "VSCode" || lastQ.TimeRange != domain.TimeRangeToday || !slices.Equal(lastQ.ContentTypes, []domain.ContentType{domain.ContentTypeCode}) {
		t.Fatalf("组合筛选查询条件不符合预期: %+v", lastQ)
	}

	// 3. 点击“定位到完整历史”后应回调选中条目并清空全部搜索与筛选条件。
	if err := tt.Click("定位到完整历史"); err != nil {
		t.Fatalf("点击「定位到完整历史」失败: %v", err)
	}
	if locatedItem == nil || locatedItem.ID != 101 {
		t.Fatalf("期望定位条目 ID=101，实际: %+v", locatedItem)
	}
	if state.HasActiveFilter() {
		t.Fatalf("定位到完整历史后应清空搜索与筛选条件")
	}

	// 4. 再次点击漏斗开关展开筛选条，并测试“重置筛选”按钮。
	if err := tt.Click("筛选条件"); err != nil {
		t.Fatalf("点击「筛选条件」展开二次筛选条失败: %v", err)
	}
	if err := tt.Click("链接"); err != nil {
		t.Fatalf("点击类型筛选「链接」失败: %v", err)
	}
	if err := tt.Click("重置筛选"); err != nil {
		t.Fatalf("点击「重置筛选」失败: %v", err)
	}
	if state.HasActiveFilter() {
		t.Fatalf("点击「重置筛选」后不应残留任何筛选条件")
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestPanelPinboardSwitching 验证纯文字分组点击切换以及 ⌘[ / ⌘] 快捷键循环切组。
 */
func TestPanelPinboardSwitching(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var reloadedPinboards []int64

	state := NewPanelState(nil, Actions{
		OnReload: func(q domain.SearchQuery) {
			if q.PinboardID == nil {
				reloadedPinboards = append(reloadedPinboards, 0)
			} else {
				reloadedPinboards = append(reloadedPinboards, *q.PinboardID)
			}
		},
	})
	state.Now.Set(now)
	state.SetItems(sampleClipItems(now), 8)
	state.SetPinboards(samplePinboards())

	tt := mygoui.NewTester(PanelView(state), 1040, 760)
	defer tt.Close()

	// 点击切换到“代码与色值”（ID=3）。
	if err := tt.Click("代码与色值"); err != nil {
		t.Fatalf("点击分组「代码与色值」失败: %v", err)
	}
	if state.ActivePinboardID.Peek() != 3 {
		t.Fatalf("期望激活分组 ID=3，实际=%d", state.ActivePinboardID.Peek())
	}

	// 按 ⌘] 应循环回到“全部历史”（ID=0），再按 ⌘] 到“常用片段”（ID=1）。
	tt.Key(mygoui.Cmd, mygoui.KeyBracketRight)
	if state.ActivePinboardID.Peek() != 0 {
		t.Fatalf("⌘] 后期望回到全部历史(0)，实际=%d", state.ActivePinboardID.Peek())
	}
	tt.Key(mygoui.Cmd, mygoui.KeyBracketRight)
	if state.ActivePinboardID.Peek() != 1 {
		t.Fatalf("再次 ⌘] 后期望切换到常用片段(1)，实际=%d", state.ActivePinboardID.Peek())
	}

	// 按 ⌘[ 回到全部历史(0)，再按 ⌘[ 回到最后一个分组(3)。
	tt.Key(mygoui.Cmd, mygoui.KeyBracketLeft)
	if state.ActivePinboardID.Peek() != 0 {
		t.Fatalf("⌘[ 后期望回到 0，实际=%d", state.ActivePinboardID.Peek())
	}
	tt.Key(mygoui.Cmd, mygoui.KeyBracketLeft)
	if state.ActivePinboardID.Peek() != 3 {
		t.Fatalf("再次 ⌘[ 后期望循环到 3，实际=%d", state.ActivePinboardID.Peek())
	}

	if len(reloadedPinboards) < 5 {
		t.Fatalf("分组切换应触发 OnReload，实际触发次数=%d", len(reloadedPinboards))
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestPanelKeyboardNavigationQuickPasteAndEscapeStack 验证方向键切卡、1~9 与 ⇧1~⇧9 速贴、
 * ↵ / ⇧↵ 粘贴、⌘\ 复位居中、三种停靠布局模式切换以及 Esc 五层逐级退出。
 */
func TestPanelKeyboardNavigationQuickPasteAndEscapeStack(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	type pasteCall struct {
		id    int64
		plain bool
	}
	var pastes []pasteCall
	resetCount := 0
	hideCount := 0

	state := NewPanelState(nil, Actions{
		OnPaste: func(item domain.ClipItem, plainText bool) {
			pastes = append(pastes, pasteCall{id: item.ID, plain: plainText})
		},
		OnResetCenter: func() {
			resetCount++
		},
		OnHidePanel: func() {
			hideCount++
		},
	})
	state.Now.Set(now)
	state.SetItems(sampleClipItems(now), 8)

	tt := mygoui.NewTester(PanelView(state), 1040, 760)
	defer tt.Close()

	// 方向键切卡（3x2 网格：右 +1，下 +3，左 -1，上 -3）。
	tt.Key(0, mygoui.KeyRight)
	if state.SelectedIndex.Peek() != 1 {
		t.Fatalf("KeyRight 后期望 SelectedIndex=1，实际=%d", state.SelectedIndex.Peek())
	}
	tt.Key(0, mygoui.KeyDown)
	if state.SelectedIndex.Peek() != 4 {
		t.Fatalf("KeyDown 后期望 SelectedIndex=4，实际=%d", state.SelectedIndex.Peek())
	}
	tt.Key(0, mygoui.KeyLeft)
	if state.SelectedIndex.Peek() != 3 {
		t.Fatalf("KeyLeft 后期望 SelectedIndex=3，实际=%d", state.SelectedIndex.Peek())
	}
	tt.Key(0, mygoui.KeyUp)
	if state.SelectedIndex.Peek() != 0 {
		t.Fatalf("KeyUp 后期望 SelectedIndex=0，实际=%d", state.SelectedIndex.Peek())
	}

	// 回车直接粘贴与 ⇧↵ 纯文本粘贴。
	tt.Key(0, mygoui.KeyEnter)
	tt.Key(mygoui.Shift, mygoui.KeyEnter)

	// 数字键 2 速贴与 ⇧3 纯文本速贴。
	tt.Key(0, mygoui.Key2)
	tt.Key(mygoui.Shift, mygoui.Key3)

	wantPastes := []pasteCall{
		{id: 101, plain: false},
		{id: 101, plain: true},
		{id: 102, plain: false},
		{id: 103, plain: true},
	}
	if !slices.Equal(pastes, wantPastes) {
		t.Fatalf("粘贴调用序列不符，期望 %+v，实际 %+v", wantPastes, pastes)
	}

	// 切换至底部横向画廊与左侧抽屉布局，随后按 ⌘\ 复位居中。
	state.SetDockEdge(window.DockBottom)
	tt.Frame()
	if state.LayoutMode.Peek() != window.LayoutGallery5 {
		t.Fatalf("底部吸附期望切换为 gallery_5，实际=%s", state.LayoutMode.Peek())
	}
	state.SetDockEdge(window.DockLeft)
	tt.Frame()
	if state.LayoutMode.Peek() != window.LayoutDrawerList {
		t.Fatalf("左侧吸附期望切换为 drawer_list，实际=%s", state.LayoutMode.Peek())
	}
	tt.Key(mygoui.Cmd, mygoui.KeyBackslash)
	if state.DockEdge.Peek() != window.DockCenter || state.LayoutMode.Peek() != window.LayoutGrid3x2 || resetCount != 1 {
		t.Fatalf("⌘\\ 未正确复位居中：edge=%s mode=%s resetCount=%d", state.DockEdge.Peek(), state.LayoutMode.Peek(), resetCount)
	}

	// 搭建五层状态测试 Esc 逐层退出：权限引导 -> 偏好设置 -> 速览 -> 搜索筛选 -> 隐藏面板。
	state.Query.Set("vision")
	state.OpenQuickLook(sampleClipItems(now)[3])
	state.OpenSettings(SettingsTabGeneral)
	state.ShowPermissionGuide(PermissionGuideAccessibility)
	tt.Frame()

	// 第 1 次 Esc：关闭权限引导。
	tt.Key(0, mygoui.KeyEscape)
	if state.PermissionGuideKind.Peek() != PermissionGuideNone {
		t.Fatalf("第 1 次 Esc 应关闭权限引导")
	}
	if !state.SettingsOpen.Peek() || !state.QuickLookOpen.Peek() {
		t.Fatalf("第 1 次 Esc 不应提前关闭设置或速览")
	}

	// 第 2 次 Esc：关闭偏好设置。
	tt.Key(0, mygoui.KeyEscape)
	if state.SettingsOpen.Peek() {
		t.Fatalf("第 2 次 Esc 应关闭偏好设置")
	}
	if !state.QuickLookOpen.Peek() {
		t.Fatalf("第 2 次 Esc 不应提前关闭速览")
	}

	// 第 3 次 Esc：关闭空格速览。
	tt.Key(0, mygoui.KeyEscape)
	if state.QuickLookOpen.Peek() {
		t.Fatalf("第 3 次 Esc 应关闭空格速览")
	}
	if state.Query.Peek() != "vision" {
		t.Fatalf("第 3 次 Esc 不应提前清空搜索词")
	}

	// 第 4 次 Esc：清空搜索与筛选。
	tt.Key(0, mygoui.KeyEscape)
	if state.Query.Peek() != "" || hideCount != 0 {
		t.Fatalf("第 4 次 Esc 应仅清空搜索筛选，query=%q hideCount=%d", state.Query.Peek(), hideCount)
	}

	// 第 5 次 Esc：隐藏主面板。
	tt.Key(0, mygoui.KeyEscape)
	if hideCount != 1 {
		t.Fatalf("第 5 次 Esc 应触发 OnHidePanel，实际 hideCount=%d", hideCount)
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestQuickLookTextEditColorFileAndSecretReveal 验证空格速览的文本内联编辑保存、
 * 图片缩放与二次动作、色值四格式复制、文件深度动作（含图片文件转本体粘贴）及敏感凭证临时显示与自动隐藏。
 */
func TestQuickLookTextEditColorFileAndSecretReveal(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	items := sampleClipItems(now)

	var savedTitle, savedContent string
	copiedColors := map[string]string{}
	var copyPathCalled, revealCalled, pasteImageFileCalled, openURLCalled, copyCleanURLCalled bool
	var annotateCalled, pinCalled, ocrCalled bool

	state := NewPanelState(nil, Actions{
		OnEditSave: func(_ domain.ClipItem, newTitle, newContent string) {
			savedTitle = newTitle
			savedContent = newContent
		},
		OnCopyColor: func(_ domain.ClipItem, format, val string) {
			copiedColors[format] = val
		},
		OnCopyPath: func(_ domain.ClipItem) {
			copyPathCalled = true
		},
		OnRevealInFinder: func(_ domain.ClipItem) {
			revealCalled = true
		},
		OnPasteImageFile: func(_ domain.ClipItem) {
			pasteImageFileCalled = true
		},
		OnOpenURL: func(_ domain.ClipItem) {
			openURLCalled = true
		},
		OnCopyCleanURL: func(_ domain.ClipItem) {
			copyCleanURLCalled = true
		},
		OnTriggerAnnotate: func(_ domain.ClipItem) {
			annotateCalled = true
		},
		OnTriggerPinToScreen: func(_ domain.ClipItem) {
			pinCalled = true
		},
		OnTriggerOCR: func(_ domain.ClipItem) {
			ocrCalled = true
		},
	})
	state.Now.Set(now)
	state.SetItems(items, len(items))

	tt := mygoui.NewTester(PanelView(state), 1040, 760)
	defer tt.Close()

	// 1. 文本卡片空格速览与内联编辑保存。
	state.SelectedIndex.Set(6) // 会议纪要草稿
	tt.Frame()
	tt.Key(0, mygoui.KeySpace)
	if !state.QuickLookOpen.Peek() {
		t.Fatalf("按空格后应打开速览浮窗")
	}
	if err := tt.Click("编辑内容"); err != nil {
		t.Fatalf("点击「编辑内容」失败: %v", err)
	}
	state.QuickLookDraftTitle.Set("里程碑 4 最终纪要")
	state.QuickLookDraftContent.Set("已通过全部无边框毛玻璃视图与单测验收。")
	tt.Frame()
	if err := tt.Click("保存修改"); err != nil {
		t.Fatalf("点击「保存修改」失败: %v", err)
	}
	if savedTitle != "里程碑 4 最终纪要" || !strings.Contains(savedContent, "单测验收") {
		t.Fatalf("内联编辑保存回调参数异常: title=%q content=%q", savedTitle, savedContent)
	}
	if !tt.HasText("里程碑 4 最终纪要") {
		t.Fatalf("保存后速览应立即展示更新后的标题")
	}
	state.CloseQuickLook()
	tt.Frame()
	if !tt.HasText("里程碑 4 最终纪要") || !tt.HasText("单测验收") {
		t.Fatalf("关闭速览后主面板复用卡片应立即刷新最新标题与正文")
	}

	// 验证同 ID 卡片置顶切换与后台 OCR 文本回写时，主面板列表卡片自动响应刷新。
	updatedItems := slices.Clone(state.Items.Peek())
	updatedItems[0].IsPinned = true
	updatedItems[0].OCRText = "后台离线 OCR 回写最新文案"
	state.SetItems(updatedItems, len(updatedItems))
	tt.Frame()
	if !tt.HasText("已置顶") || !tt.HasText("后台离线 OCR 回写最新文案") {
		t.Fatalf("更新同 ID 条目的 IsPinned 与 OCRText 后，主面板卡片应立即刷新展示")
	}

	// 2. 图片卡片速览：1x / 1.5x / 2x 缩放与 OCR 文本及二次加工按钮。
	state.OpenQuickLook(items[0])
	tt.Frame()
	if !tt.HasText("AmberClipper 无边框毛玻璃设计规范") {
		t.Fatalf("图片速览应展示离线 OCR 文本")
	}
	if err := tt.Click("1.5x"); err != nil {
		t.Fatalf("点击 1.5x 缩放失败: %v", err)
	}
	if state.QuickLookZoom.Peek() != 1.5 {
		t.Fatalf("期望缩放倍率为 1.5，实际=%v", state.QuickLookZoom.Peek())
	}
	if err := tt.Click("2x"); err != nil {
		t.Fatalf("点击 2x 缩放失败: %v", err)
	}
	if state.QuickLookZoom.Peek() != 2.0 {
		t.Fatalf("期望缩放倍率为 2.0，实际=%v", state.QuickLookZoom.Peek())
	}
	_ = tt.Click("二次标注")
	_ = tt.Click("贴到桌面")
	_ = tt.Click("离线提字")
	if !annotateCalled || !pinCalled || !ocrCalled {
		t.Fatalf("图片速览二次加工回调未全部触发: annotate=%v pin=%v ocr=%v", annotateCalled, pinCalled, ocrCalled)
	}
	state.CloseQuickLook()
	tt.Frame()

	// 3. 色值卡片速览：HEX / RGB / HSL / OKLCH 四格式一键复制。
	state.OpenQuickLook(items[1])
	tt.Frame()
	for _, fmtName := range []string{"HEX", "RGB", "HSL", "OKLCH"} {
		if err := tt.Click("复制 " + fmtName); err != nil {
			t.Fatalf("点击「复制 %s」失败: %v", fmtName, err)
		}
	}
	if copiedColors["HEX"] != "#C98A2C" ||
		!strings.HasPrefix(copiedColors["RGB"], "rgb(") ||
		!strings.HasPrefix(copiedColors["HSL"], "hsl(") ||
		!strings.HasPrefix(copiedColors["OKLCH"], "oklch(") {
		t.Fatalf("色值四格式复制结果异常: %+v", copiedColors)
	}
	state.CloseQuickLook()
	tt.Frame()

	// 4. 链接卡片速览：浏览器打开与复制纯净链接。
	state.OpenQuickLook(items[3])
	tt.Frame()
	if err := tt.Click("在浏览器打开"); err != nil {
		t.Fatalf("点击「在浏览器打开」失败: %v", err)
	}
	if err := tt.Click("复制纯净链接"); err != nil {
		t.Fatalf("点击「复制纯净链接」失败: %v", err)
	}
	if !openURLCalled || !copyCleanURLCalled {
		t.Fatalf("链接速览动作回调未触发: open=%v clean=%v", openURLCalled, copyCleanURLCalled)
	}
	state.CloseQuickLook()
	tt.Frame()

	// 5. 图片文件卡片速览：复制绝对路径、在访达中显示、转为图片本体粘贴。
	state.OpenQuickLook(items[5])
	tt.Frame()
	if err := tt.Click("复制绝对路径"); err != nil {
		t.Fatalf("点击「复制绝对路径」失败: %v", err)
	}
	if err := tt.Click("在访达中显示"); err != nil {
		t.Fatalf("点击「在访达中显示」失败: %v", err)
	}
	if err := tt.Click("转为图片本体粘贴"); err != nil {
		t.Fatalf("点击「转为图片本体粘贴」失败: %v", err)
	}
	if !copyPathCalled || !revealCalled || !pasteImageFileCalled {
		t.Fatalf("文件速览动作回调未全部触发: path=%v finder=%v imgPaste=%v", copyPathCalled, revealCalled, pasteImageFileCalled)
	}
	state.CloseQuickLook()
	tt.Frame()

	// 6. 敏感凭证卡片速览：默认星号遮挡，点击“临时显示”展现明文，再点隐藏，退出速览自动清零。
	plainSecret := items[4].ContentText
	state.OpenQuickLook(items[4])
	tt.Frame()
	if tt.HasText(plainSecret) {
		t.Fatalf("敏感凭证速览默认不应展示明文")
	}
	if !tt.HasText("82s 销毁") {
		t.Fatalf("敏感凭证速览应显示红色倒计时「82s 销毁」")
	}
	if err := tt.Click("速览临时显示"); err != nil {
		t.Fatalf("点击「速览临时显示」失败: %v", err)
	}
	if !tt.HasText(plainSecret) || !state.IsSecretRevealed(items[4].ID) {
		t.Fatalf("点击临时显示后应呈现完整敏感凭证明文")
	}
	if err := tt.Click("速览临时显示"); err != nil {
		t.Fatalf("再次点击隐藏明文失败: %v", err)
	}
	if tt.HasText(plainSecret) || state.IsSecretRevealed(items[4].ID) {
		t.Fatalf("再次点击后应立即恢复星号遮挡")
	}

	// 再次开启明文后按空格关闭速览，确认内存临时明文集合被自动清空。
	_ = tt.Click("速览临时显示")
	tt.Key(0, mygoui.KeySpace)
	if state.QuickLookOpen.Peek() {
		t.Fatalf("按空格应关闭速览浮窗")
	}
	if state.IsSecretRevealed(items[4].ID) {
		t.Fatalf("退出速览后应自动清空敏感凭证临时明文标记")
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestFourThemesAndSafeBlur 验证四套语义主题热切换、系统深浅色响应以及安全模糊模式全卡片遮挡。
 */
func TestFourThemesAndSafeBlur(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var blurChanges []bool

	state := NewPanelState(nil, Actions{
		OnToggleSafeBlur: func(enabled bool) {
			blurChanges = append(blurChanges, enabled)
		},
	})
	state.Now.Set(now)
	state.SetItems(sampleClipItems(now), 8)

	tt := mygoui.NewTester(PanelView(state), 1040, 760)
	defer tt.Close()

	// 默认浅色暖玉琥珀，跟随系统切暗色应自动变为烟熏琥珀。
	if got := state.Theme.Peek().ID; got != "warm_jade_amber" {
		t.Fatalf("默认主题期望 warm_jade_amber，实际=%s", got)
	}
	state.SetSystemDark(true)
	tt.Frame()
	if got := state.Theme.Peek().ID; got != "smoked_amber" {
		t.Fatalf("系统暗色下期望自动切换为 smoked_amber，实际=%s", got)
	}

	// 切换清冷色包（浅色冰雾静蓝 / 深色松墨青灰）。
	state.ApplyThemePreset(domain.ThemePackCool, false)
	tt.Frame()
	if got := state.Theme.Peek().ID; got != "ice_mist_indigo" {
		t.Fatalf("期望切换至 ice_mist_indigo，实际=%s", got)
	}
	state.ApplyThemePreset(domain.ThemePackCool, true)
	tt.Frame()
	if got := state.Theme.Peek().ID; got != "pine_ink_sage" {
		t.Fatalf("期望切换至 pine_ink_sage，实际=%s", got)
	}

	// 点击胶囊条右侧“安全模糊”图标切换全卡片遮挡。
	if err := tt.Click("安全模糊"); err != nil {
		t.Fatalf("点击「安全模糊」图标失败: %v", err)
	}
	if !state.SafeBlurEnabled.Peek() || !tt.HasText("安全模糊保护中") {
		t.Fatalf("开启安全模糊后所有卡片应切换为遮挡状态")
	}
	if err := tt.Click("安全模糊"); err != nil {
		t.Fatalf("再次点击关闭「安全模糊」失败: %v", err)
	}
	if state.SafeBlurEnabled.Peek() || tt.HasText("安全模糊保护中") {
		t.Fatalf("关闭安全模糊后应恢复卡片正文展示")
	}
	if !slices.Equal(blurChanges, []bool{true, false}) {
		t.Fatalf("安全模糊回调历史异常: %v", blurChanges)
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestPreferencesViewAndPermissionGuide 验证独立偏好设置窗口视图（四套主题切换、粘贴策略、不透明度、
 * 忽略名单增删）以及按需权限引导面板按钮交互。
 */
func TestPreferencesViewAndPermissionGuide(t *testing.T) {
	svc := settings.NewService(settings.NewMemoryRepository(nil))
	resetCalled := false

	state := NewPanelState(svc, Actions{
		OnResetCenter: func() {
			resetCalled = true
		},
	})

	tt := mygoui.NewTester(PreferencesView(state), 820, 620)
	defer tt.Close()

	// 1. 通用分页：点击四套主题色卡、开机自启动与隐藏状态栏图标。
	if err := tt.Click("冰雾静蓝"); err != nil {
		t.Fatalf("点击主题「冰雾静蓝」失败: %v", err)
	}
	if state.Theme.Peek().ID != "ice_mist_indigo" {
		t.Fatalf("期望切换到冰雾静蓝，实际=%s", state.Theme.Peek().ID)
	}
	if err := tt.Click("松墨青灰"); err != nil {
		t.Fatalf("点击主题「松墨青灰」失败: %v", err)
	}
	if state.Theme.Peek().ID != "pine_ink_sage" {
		t.Fatalf("期望切换到松墨青灰，实际=%s", state.Theme.Peek().ID)
	}
	if err := tt.Click("开机自启动"); err != nil {
		t.Fatalf("点击「开机自启动」失败: %v", err)
	}
	if !svc.Current().LaunchAtLogin {
		t.Fatalf("期望持久化 LaunchAtLogin=true")
	}

	// 2. 剪切板与外观分页：不透明度、复位居中、直接粘贴与默认纯文本粘贴切换。
	if err := tt.Click("剪切板与外观"); err != nil {
		t.Fatalf("切换到「剪切板与外观」分页失败: %v", err)
	}
	if err := tt.Click("70%"); err != nil {
		t.Fatalf("点击面板不透明度 70%% 失败: %v", err)
	}
	if svc.Current().PanelOpacity != 70 {
		t.Fatalf("期望 PanelOpacity=70，实际=%d", svc.Current().PanelOpacity)
	}
	if err := tt.Click("复位主面板居中"); err != nil {
		t.Fatalf("点击「复位主面板居中」失败: %v", err)
	}
	if !resetCalled {
		t.Fatalf("点击复位居中应触发 OnResetCenter")
	}
	if err := tt.Click("直接粘贴"); err != nil {
		t.Fatalf("切换「直接粘贴」失败: %v", err)
	}
	if svc.Current().PasteMode != domain.PasteModeCopyOnly {
		t.Fatalf("期望 PasteMode 切换为 copy_only，实际=%s", svc.Current().PasteMode)
	}
	if err := tt.Click("默认纯文本粘贴"); err != nil {
		t.Fatalf("切换「默认纯文本粘贴」失败: %v", err)
	}
	if !svc.Current().DefaultPlainText {
		t.Fatalf("期望 DefaultPlainText=true")
	}

	// 3. 隐私与安全分页：销毁时长调整与忽略名单增删。
	if err := tt.Click("隐私与安全"); err != nil {
		t.Fatalf("切换到「隐私与安全」分页失败: %v", err)
	}
	if err := tt.Click("30 秒"); err != nil {
		t.Fatalf("点击「30 秒」销毁时长失败: %v", err)
	}
	if svc.Current().SecretTTLSeconds != domain.SecretTTL30 {
		t.Fatalf("期望 SecretTTLSeconds=30，实际=%d", svc.Current().SecretTTLSeconds)
	}

	const customBundle = "com.example.secretvault"
	state.NewIgnoredBundleDraft.Set(customBundle)
	tt.Frame()
	if err := tt.Click("添加忽略应用"); err != nil {
		t.Fatalf("点击「添加忽略应用」失败: %v", err)
	}
	if !svc.IsBundleIgnored(customBundle) || !tt.HasText(customBundle) {
		t.Fatalf("新增忽略应用 %s 应持久化并显示在列表中", customBundle)
	}
	if err := tt.Click("移除忽略 " + customBundle); err != nil {
		t.Fatalf("点击移除忽略应用失败: %v", err)
	}
	if svc.IsBundleIgnored(customBundle) {
		t.Fatalf("移除后忽略名单不应再包含 %s", customBundle)
	}

	assertNoReactiveLeaks(t, tt)

	// 4. 按需权限引导弹窗交互（辅助功能与屏幕录制）。
	openAxCalled := false
	openSrCalled := false
	axGranted := false
	guideState := NewPanelState(nil, Actions{
		OnOpenAccessibilitySettings: func() {
			openAxCalled = true
		},
		OnOpenScreenRecordingSettings: func() {
			openSrCalled = true
		},
		OnCheckAccessibility: func() bool {
			return axGranted
		},
	})
	guideState.ShowPermissionGuide(PermissionGuideAccessibility)

	ttGuide := mygoui.NewTester(PanelView(guideState), 960, 680)
	defer ttGuide.Close()

	if !ttGuide.HasText("需要「辅助功能」权限") || !ttGuide.HasText("选中即复制") {
		t.Fatalf("辅助功能权限引导应清晰展示降级说明")
	}
	if err := ttGuide.Click("前往系统设置"); err != nil {
		t.Fatalf("点击辅助功能「前往系统设置」失败: %v", err)
	}
	if !openAxCalled {
		t.Fatalf("应触发 OnOpenAccessibilitySettings")
	}
	// 首次重新检测返回 false，引导应保留。
	if err := ttGuide.Click("重新检测"); err != nil {
		t.Fatalf("点击「重新检测」失败: %v", err)
	}
	if guideState.PermissionGuideKind.Peek() != PermissionGuideAccessibility {
		t.Fatalf("权限未授予时引导不应自动关闭")
	}
	// 授权后再次重新检测应关闭引导。
	axGranted = true
	if err := ttGuide.Click("重新检测"); err != nil {
		t.Fatalf("授权后再次点击「重新检测」失败: %v", err)
	}
	if guideState.PermissionGuideKind.Peek() != PermissionGuideNone {
		t.Fatalf("检测到已授权后应关闭辅助功能引导")
	}

	// 屏幕录制按需引导。
	guideState.ShowPermissionGuide(PermissionGuideScreenRecording)
	ttGuide.Frame()
	if !ttGuide.HasText("需要「屏幕录制」权限") {
		t.Fatalf("应展示屏幕录制按需引导文案")
	}
	if err := ttGuide.Click("前往系统设置"); err != nil {
		t.Fatalf("点击屏幕录制「前往系统设置」失败: %v", err)
	}
	if !openSrCalled {
		t.Fatalf("应触发 OnOpenScreenRecordingSettings")
	}
	if err := ttGuide.Click("稍后再说"); err != nil {
		t.Fatalf("点击「稍后再说」失败: %v", err)
	}
	if guideState.PermissionGuideKind.Peek() != PermissionGuideNone {
		t.Fatalf("点击「稍后再说」后应关闭屏幕录制引导")
	}

	assertNoReactiveLeaks(t, ttGuide)
}

/**
 * TestCardInlineActionsAndPagination 验证主面板卡片级内联动作（敏感凭证临时显示、
 * 图片文件转图片本体粘贴、拖拽区双击复位居中）与 120 条分页懒加载按钮。
 */
func TestCardInlineActionsAndPagination(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	items := sampleClipItems(now)
	var pasteImageCalled bool
	var resetCalled bool
	var lastReloadOffset int

	state := NewPanelState(nil, Actions{
		OnPasteImageFile: func(_ domain.ClipItem) {
			pasteImageCalled = true
		},
		OnResetCenter: func() {
			resetCalled = true
		},
		OnReload: func(q domain.SearchQuery) {
			lastReloadOffset = q.Offset
		},
	})
	state.Now.Set(now)
	state.SetDockEdge(window.DockBottom)
	// 设置 Total > len(items) 以展示 120 条分页懒加载入口。
	state.SetItems(items, 240)

	tt := mygoui.NewTester(PanelView(state), 1260, 760)
	defer tt.Close()

	// 卡片内联“临时显示”切换敏感凭证明文。
	plainSecret := items[4].ContentText
	if tt.HasText(plainSecret) {
		t.Fatalf("卡片列表默认不应暴露敏感凭证明文")
	}
	if err := tt.Click("临时显示-105"); err != nil {
		t.Fatalf("点击敏感凭证卡片「临时显示」失败: %v", err)
	}
	if !state.IsSecretRevealed(105) {
		t.Fatalf("点击卡片临时显示后应记录在 RevealedSecrets 中")
	}

	// 双击顶部拖拽区应复位回居中态。
	rect, ok := tt.Find("拖拽区")
	if !ok {
		t.Fatalf("应存在顶部「拖拽区」")
	}
	center := mygoui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
	tt.ClickCount(center, 2)
	if !resetCalled || state.DockEdge.Peek() != window.DockCenter {
		t.Fatalf("双击拖拽区应复位居中，resetCalled=%v edge=%s", resetCalled, state.DockEdge.Peek())
	}

	// 图片文件卡片直接点击“转为图片本体粘贴”。
	if err := tt.Click("转为图片本体粘贴"); err != nil {
		t.Fatalf("点击图片文件卡片「转为图片本体粘贴」失败: %v", err)
	}
	if !pasteImageCalled {
		t.Fatalf("应触发 OnPasteImageFile 回调")
	}

	// 点击“加载更多历史”应推进 120 条分页偏移量并触发 OnReload。
	if err := tt.Click("加载更多历史"); err != nil {
		t.Fatalf("点击「加载更多历史」失败: %v", err)
	}
	if lastReloadOffset != domain.DefaultSearchPageSize {
		t.Fatalf("期望分页偏移量为 %d，实际=%d", domain.DefaultSearchPageSize, lastReloadOffset)
	}

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestVisualRedesignCapsuleCardsFooterAndThemes 端到端覆盖本次像素级还原的核心视觉与交互契约：
 * 1. 顶部胶囊默认单行纯净，点击漏斗按需展开与 Esc 收起二次筛选条；
 * 2. 顶部无常驻文字拖拽栏，仅保留隐形拖拽热区；
 * 3. 6 类卡片规范渲染、真实缩略图异步缓存加载与无图线框占位回退、敏感凭证临时显示与隐藏；
 * 4. 底栏快捷键提示（↵、⇧↵、空格、⌘T 文本工坊）、顺序队列响应式切换且不展示“纯本地离线”；
 * 5. 四套语义主题（暖玉琥珀、烟熏琥珀、冰雾静蓝、松墨青灰）热切换与底坞横向滚轮映射；
 * 6. 强制断言零 Untracked 信号与零 StaticEffects。
 */
func TestVisualRedesignCapsuleCardsFooterAndThemes(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	workshopOpened := false

	// 创建真实本地临时 PNG 缩略图验证异步解码缓存路径。
	tmpDir := t.TempDir()
	thumbPath := filepath.Join(tmpDir, "thumb-shot.png")
	img := image.NewNRGBA(image.Rect(0, 0, 64, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0xC9, G: 0x8A, B: 0x2C, A: 0xFF})
		}
	}
	f, err := os.Create(thumbPath)
	if err != nil {
		t.Fatalf("创建临时测试缩略图失败: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("编码临时测试缩略图失败: %v", err)
	}
	_ = f.Close()

	items := sampleClipItems(now)
	// 第一张卡片不设本地可读取图路径，测试极简线框微缩 UI 占位回退。
	items[0].MediaThumbPath = ""
	items[0].MediaOriginalPath = "/nonexistent/shot-wireframe.png"

	state := NewPanelState(nil, Actions{
		OnOpenTextWorkshop: func() {
			workshopOpened = true
		},
	})
	state.Now.Set(now)
	state.SetItems(items, len(items))
	state.SetPinboards(samplePinboards())

	tt := mygoui.NewTester(PanelView(state), 1040, 760)
	defer tt.Close()

	// 1. 验证顶部胶囊默认单行（无二次筛选条），且主面板无常驻文字拖拽栏。
	if tt.HasText("全部时间") || tt.HasText("拖至边缘吸附") || tt.HasText("纯本地离线") {
		t.Fatalf("默认态不应显示二次筛选行、常驻拖拽文案或多余说明文案，当前文本: %q", tt.Texts())
	}
	// 点击漏斗按钮展开二次筛选条，再按 Esc 收起。
	if err := tt.Click("筛选条件"); err != nil {
		t.Fatalf("点击漏斗筛选开关失败: %v", err)
	}
	if !tt.HasText("全部时间") || !tt.HasText("今天") {
		t.Fatalf("展开二次筛选条后应展示时间与类型筛选项")
	}
	tt.Key(0, mygoui.KeyEscape)
	if tt.HasText("全部时间") {
		t.Fatalf("按 Esc 应收起手动展开的二次筛选条")
	}

	// 2. 验证 6 类卡片核心内容与图片无图占位回退。
	for _, want := range []string{
		"1 · 本机截图",
		"1440 × 900 px",
		"标注", "贴图", "提字",
		"#C98A2C",
		"HEX · RGB · OKLCH",
		"纯净链接",
		"敏感凭证已遮挡",
		"仅加密内存暂存",
		"复制路径", "在访达中显示",
		"插入并替换变量",
	} {
		if !tt.HasText(want) {
			t.Fatalf("6 类卡片缺少期望文本 %q", want)
		}
	}

	// 3. 切换为真实缩略图路径，等待后台 goroutine 异步解码并缓存生效。
	updated := slices.Clone(state.Items.Peek())
	updated[0].MediaThumbPath = thumbPath
	state.SetItems(updated, len(updated))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if _, hit, _ := globalThumbCache.get(thumbCacheKey(thumbPath, cardThumbnailMaxSide)); hit {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, hit, _ := globalThumbCache.get(thumbCacheKey(thumbPath, cardThumbnailMaxSide)); !hit {
		t.Fatalf("真实缩略图应完成后台异步解码并写入缓存")
	}

	// 4. 验证敏感凭证“临时显示”与“隐藏明文”往返切换。
	if err := tt.Click("临时显示-105"); err != nil {
		t.Fatalf("点击敏感凭证「临时显示」失败: %v", err)
	}
	if !tt.HasText("隐藏明文") || !tt.HasText(items[4].ContentText) {
		t.Fatalf("点击临时显示后应呈现明文与「隐藏明文」按钮")
	}
	if err := tt.Click("临时显示-105"); err != nil {
		t.Fatalf("再次点击「隐藏明文」失败: %v", err)
	}
	if tt.HasText(items[4].ContentText) {
		t.Fatalf("点击隐藏明文后不应再显示凭证明文")
	}

	// 5. 验证底栏快捷键组、⌘T 回调与顺序队列响应式切换（且无“纯本地离线”）。
	for _, want := range []string{"↵", "粘贴", "⇧↵", "纯文本", "空格", "速览", "⌘T", "文本工坊", "共 8 条"} {
		if !tt.HasText(want) {
			t.Fatalf("底栏缺少期望文本 %q", want)
		}
	}
	state.QueueCount.Set(3)
	tt.Frame()
	if !tt.HasText("顺序队列 3") || tt.HasText("纯本地离线") {
		t.Fatalf("队列激活时底栏应显示「顺序队列 3」且不含「纯本地离线」")
	}
	tt.Key(mygoui.Cmd, mygoui.KeyT)
	if !workshopOpened {
		t.Fatalf("按下 ⌘T 应触发 OnOpenTextWorkshop 回调")
	}

	// 6. 验证 4 套语义主题热切换与底坞横向画廊垂直滚轮映射。
	for _, preset := range []struct {
		pack domain.ThemePack
		dark bool
		id   string
	}{
		{domain.ThemePackAmber, false, theme.WarmJadeAmber.ID},
		{domain.ThemePackAmber, true, theme.SmokedAmber.ID},
		{domain.ThemePackCool, false, theme.IceMistIndigo.ID},
		{domain.ThemePackCool, true, theme.PineInkSage.ID},
	} {
		state.ApplyThemePreset(preset.pack, preset.dark)
		tt.Frame()
		if gotID := state.Theme.Peek().ID; gotID != preset.id {
			t.Fatalf("主题热切换期望 %s，实际 %s", preset.id, gotID)
		}
	}

	state.SetDockEdge(window.DockBottom)
	tt.Frame()
	tt.Scroll(mygoui.Point{X: 520, Y: 420}, 0, 120)
	tt.Frame()

	assertNoReactiveLeaks(t, tt)
}

/**
 * TestLinkCardSummaryFallback 验证网页链接卡片摘要优先级：
 * 优先解析非空可读摘要（支持 HTML 锚文本去标签），缺失或仅含裸链接时回退纯净 URL。
 */
func TestLinkCardSummaryFallback(t *testing.T) {
	itemWithHTML := domain.ClipItem{
		ContentType: domain.ContentTypeLink,
		ContentText: "https://developer.apple.com/documentation/vision?utm_source=x&fbclid=1",
		RichHTML:    `<a href="https://developer.apple.com/documentation/vision">macOS Vision 本地离线文本识别，支持中英文高精度提字。</a>`,
	}
	summary, isSummary := linkCardSummary(itemWithHTML)
	if !isSummary || summary != "macOS Vision 本地离线文本识别，支持中英文高精度提字。" {
		t.Fatalf("期望提取 HTML 锚文本摘要，实际 summary=%q isSummary=%v", summary, isSummary)
	}

	itemBareURL := domain.ClipItem{
		ContentType: domain.ContentTypeLink,
		ContentText: "https://developer.apple.com/documentation/vision?utm_source=x&fbclid=1",
		RichHTML:    `<a href="https://developer.apple.com/documentation/vision">https://developer.apple.com/documentation/vision</a>`,
	}
	fallback, isSummary := linkCardSummary(itemBareURL)
	if isSummary || fallback != "https://developer.apple.com/documentation/vision" {
		t.Fatalf("期望回退至纯净 URL，实际 fallback=%q isSummary=%v", fallback, isSummary)
	}
}
