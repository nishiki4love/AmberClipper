package ui

import (
	"errors"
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
 * manageHost 以内存数据模拟宿主回调，记录每次业务动作供断言。
 */
type manageHost struct {
	svc       *settings.Service
	st        *PanelState
	boards    []domain.Pinboard
	items     []domain.ClipItem
	assigned  map[int64]int64
	deleted   []int64
	merged    []int64
	pasted    []int64
	plain     []bool
	boardGone map[int64]bool // 已删除分组 ID 到“是否连同记录”的映射
	cleared   int
	recording []bool
	checks    int
	calls     []string
}

func newManageHost(t *testing.T) *manageHost {
	t.Helper()
	h := &manageHost{
		svc:       settings.NewService(settings.NewMemoryRepository(nil)),
		boards:    append(samplePinboards(), domain.Pinboard{ID: 9, Name: "客户资料", ColorToken: "plum", SortOrder: 4}),
		assigned:  map[int64]int64{},
		boardGone: map[int64]bool{},
	}
	now := time.Unix(1_700_000_000, 0)
	h.items = sampleClipItems(now)
	sync := func() { h.st.SetPinboards(h.boards) }
	record := func(name string) func(domain.ClipItem) {
		return func(domain.ClipItem) { h.calls = append(h.calls, name) }
	}
	h.st = NewPanelState(h.svc, Actions{
		OnPaste: func(it domain.ClipItem, plain bool) {
			h.pasted = append(h.pasted, it.ID)
			h.plain = append(h.plain, plain)
		},
		OnPasteMerged:        func(items []domain.ClipItem) { h.merged = itemIDs(items) },
		OnDelete:             func(it domain.ClipItem) { h.deleted = append(h.deleted, it.ID) },
		OnDeleteMany:         func(items []domain.ClipItem) { h.deleted = append(h.deleted, itemIDs(items)...) },
		OnTogglePin:          record("pin"),
		OnTriggerAnnotate:    record("annotate"),
		OnTriggerPinToScreen: record("desktop"),
		OnTriggerOCR:         record("ocr"),
		OnCopyPath:           record("path"),
		OnRevealInFinder:     record("finder"),
		OnPasteImageFile:     record("imagefile"),
		OnRename:             func(it domain.ClipItem, title string) error { h.calls = append(h.calls, "rename:"+title); return nil },
		OnAssignPinboard: func(ids []int64, board int64) error {
			for _, id := range ids {
				h.assigned[id] = board
			}
			return nil
		},
		OnCreatePinboard: func(name, color string) (domain.Pinboard, error) {
			b := domain.Pinboard{ID: int64(10 + len(h.boards)), Name: name, ColorToken: color, SortOrder: len(h.boards) + 1}
			h.boards = append(h.boards, b)
			sync()
			return b, nil
		},
		OnUpdatePinboard: func(b domain.Pinboard) error {
			for i := range h.boards {
				if h.boards[i].ID == b.ID {
					h.boards[i] = b
				}
			}
			sync()
			return nil
		},
		OnReorderPinboards: func(ids []int64) error {
			slices.SortFunc(h.boards, func(a, b domain.Pinboard) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
			sync()
			return nil
		},
		OnDeletePinboard: func(b domain.Pinboard, deleteItems bool) error {
			h.boardGone[b.ID] = deleteItems
			h.boards = slices.DeleteFunc(h.boards, func(x domain.Pinboard) bool { return x.ID == b.ID })
			sync()
			return nil
		},
		OnCountPinboardItems: func(int64) int { return 3 },
		OnClearUnpinned:      func() { h.cleared++ },
		OnShortcutRecording:  func(on bool) { h.recording = append(h.recording, on) },
		OnCheckUpdates:       func() { h.checks++ },
	})
	h.st.Now.Set(now)
	h.st.SetItems(h.items, len(h.items))
	sync()
	return h
}

func (h *manageHost) panel(t *testing.T) *mygoui.Tester {
	t.Helper()
	tt := mygoui.NewTester(PanelView(h.st), 960, 760)
	t.Cleanup(func() {
		assertNoReactiveLeaks(t, tt)
		tt.Close()
	})
	return tt
}

func cardLabel(h *manageHost, i int) string { return cardName(h.st, i) }

func mustClick(t *testing.T, tt *mygoui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("点击“%s”失败: %v", label, err)
	}
}

func center(t *testing.T, tt *mygoui.Tester, label string) mygoui.Point {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("未找到元素“%s”", label)
	}
	return mygoui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

/**
 * choose 依次点击已展开的窗口内菜单项；子菜单逐级展开。
 */
func choose(t *testing.T, tt *mygoui.Tester, path ...string) {
	t.Helper()
	for _, label := range path {
		mustClick(t, tt, label)
		tt.Advance(300 * time.Millisecond)
	}
}

func menuPick(t *testing.T, tt *mygoui.Tester, target string, path ...string) {
	t.Helper()
	if err := tt.RightClick(target); err != nil {
		t.Fatalf("右键“%s”失败: %v", target, err)
	}
	choose(t, tt, path...)
}

/** doubleClick 依次发送第一次与第二次按压，与系统双击事件序列一致。 */
func doubleClick(tt *mygoui.Tester, p mygoui.Point) {
	tt.ClickCount(p, 1)
	tt.ClickCount(p, 2)
}

/** dragTo 先越过拖动起始阈值再移动到目标，与真实指针轨迹一致。 */
func dragTo(tt *mygoui.Tester, from, to mygoui.Point) {
	tt.Press(from, 0)
	tt.MoveTo(mygoui.Point{X: from.X + 8, Y: from.Y + 8})
	tt.MoveTo(to)
	tt.Release(to)
	tt.Frame()
}

/**
 * TestPinboardManagerLifecycle 覆盖新建、重名拦截、改名、改色、排序与二选一删除。
 */
func TestPinboardManagerLifecycle(t *testing.T) {
	h := newManageHost(t)
	tt := h.panel(t)

	mustClick(t, tt, "管理分组")
	if !tt.Focused("新分组名称") {
		t.Fatal("打开管理浮层应聚焦新分组名称")
	}
	tt.Type("客户资料")
	tt.Key(0, mygoui.KeyEnter)
	if !tt.HasText("已存在同名分组") || len(h.boards) != 4 {
		t.Fatalf("重名应被拦截: %v", h.boards)
	}
	h.st.PinboardDraft.Set("")
	tt.Frame()
	tt.Type("灵感")
	mustClick(t, tt, "标识色 苔玉")
	mustClick(t, tt, "新建分组")
	if got := h.boards[len(h.boards)-1]; got.Name != "灵感" || got.ColorToken != "sage" {
		t.Fatalf("新建结果不符: %+v", got)
	}

	mustClick(t, tt, "重命名 客户资料")
	h.st.PinboardEditDraft.Set("重要客户")
	tt.Key(0, mygoui.KeyEnter)
	if !slices.ContainsFunc(h.boards, func(b domain.Pinboard) bool { return b.ID == 9 && b.Name == "重要客户" }) {
		t.Fatalf("重命名未生效: %v", h.boards)
	}
	if _, ok := tt.Find("重命名 常用片段"); ok {
		t.Fatal("预置分组不应提供重命名")
	}

	mustClick(t, tt, "修改颜色 重要客户")
	choose(t, tt, "静蓝")
	mustClick(t, tt, "上移 重要客户")
	if i := h.st.pinboardIndex(9); i != 2 || h.boards[i].ColorToken != "indigo" {
		t.Fatalf("改色或排序未生效: index=%d %+v", i, h.boards)
	}

	mustClick(t, tt, "删除 重要客户")
	if !tt.HasText("组内有 3 条记录") || !tt.HasText("仅删除分组") {
		t.Fatalf("删除应给出二选一说明: %v", tt.Texts())
	}
	tt.Key(0, mygoui.KeyEnter)
	if len(h.boardGone) != 0 || h.st.ConfirmOpen.Peek() {
		t.Fatal("默认焦点应在取消，回车不得执行删除")
	}
	mustClick(t, tt, "删除 重要客户")
	mustClick(t, tt, "连同记录一起删除")
	if withItems, ok := h.boardGone[9]; !ok || !withItems {
		t.Fatalf("应连同记录删除: %v", h.boardGone)
	}
	mustClick(t, tt, "删除 灵感")
	mustClick(t, tt, "仅删除分组")
	if withItems, ok := h.boardGone[14]; !ok || withItems {
		t.Fatalf("应仅删除分组: %v", h.boardGone)
	}
	tt.Key(0, mygoui.KeyEscape)
	if h.st.PinboardManagerOpen.Peek() {
		t.Fatal("Esc 应关闭管理浮层")
	}
}

/**
 * TestPinboardTabMenuAndDrag 覆盖分组标签右键菜单、拖拽排序与卡片拖放归类。
 */
func TestPinboardTabMenuAndDrag(t *testing.T) {
	h := newManageHost(t)
	tt := h.panel(t)

	card := center(t, tt, cardLabel(h, 1))
	dragTo(tt, card, center(t, tt, "网页书签"))
	if h.assigned[h.items[1].ID] != 2 {
		t.Fatalf("拖放归类未生效: %v", h.assigned)
	}
	dragTo(tt, card, center(t, tt, allHistoryLabel))
	if got, ok := h.assigned[h.items[1].ID]; !ok || got != 0 {
		t.Fatalf("拖到全部历史应移出分组: %v", h.assigned)
	}
	dragTo(tt, center(t, tt, "代码与色值"), center(t, tt, "常用片段"))
	if h.st.pinboardIndex(3) != 0 {
		t.Fatalf("拖拽排序未生效: %v", h.boards)
	}
	menuPick(t, tt, "代码与色值", "右移")
	if h.st.pinboardIndex(3) != 1 {
		t.Fatalf("右移未生效: %v", h.boards)
	}
	menuPick(t, tt, "代码与色值", "标识色", "藕紫")
	if b, _ := h.st.pinboardByID(3); b.ColorToken != "plum" {
		t.Fatalf("标签改色未生效: %+v", b)
	}
	if err := tt.RightClick("代码与色值"); err != nil {
		t.Fatal(err)
	}
	_ = tt.Click("删除分组…")
	if h.st.ConfirmOpen.Peek() {
		t.Fatal("预置分组不应可删除")
	}
}

/**
 * TestMultiSelectMergeAndDelete 覆盖 ⌘ 多选、⇧ 连选、合并粘贴顺序、批量归类与批量删除确认。
 */
func TestMultiSelectMergeAndDelete(t *testing.T) {
	h := newManageHost(t)
	// 仅保留可合并文本，避免卡片滚出可视区。
	h.items = slices.DeleteFunc(h.items, func(it domain.ClipItem) bool { return !isMergeableText(it) })
	if len(h.items) < 3 {
		t.Fatalf("样本文本不足: %d", len(h.items))
	}
	h.st.SetItems(h.items, len(h.items))
	tt := h.panel(t)
	clickWith := func(mods mygoui.Modifiers, i int) {
		tt.HoldModifiers(mods)
		mustClick(t, tt, cardLabel(h, i))
		tt.HoldModifiers(0)
	}

	mustClick(t, tt, cardLabel(h, 2))
	clickWith(mygoui.Cmd, 0)
	if want := []int64{h.items[2].ID, h.items[0].ID}; !slices.Equal(h.st.MultiSelected.Peek(), want) {
		t.Fatalf("⌘ 多选=%v want=%v", h.st.MultiSelected.Peek(), want)
	}
	if !tt.HasText("已选 2 条") {
		t.Fatal("应显示批量操作条")
	}
	mustClick(t, tt, "合并粘贴")
	if want := []int64{h.items[2].ID, h.items[0].ID}; !slices.Equal(h.merged, want) {
		t.Fatalf("合并顺序=%v want=%v", h.merged, want)
	}
	if len(h.st.MultiSelected.Peek()) != 0 {
		t.Fatal("合并后应清空多选")
	}

	mustClick(t, tt, cardLabel(h, 0))
	clickWith(mygoui.Shift, 2)
	if got := h.st.MultiSelected.Peek(); len(got) != 3 {
		t.Fatalf("⇧ 连选=%v", got)
	}
	menuPick(t, tt, cardLabel(h, 1), "归类到分组", "客户资料")
	if len(h.assigned) != 3 {
		t.Fatalf("批量归类=%v", h.assigned)
	}

	mustClick(t, tt, cardLabel(h, 0))
	clickWith(mygoui.Shift, 1)
	tt.Key(mygoui.Cmd, mygoui.KeyBackspace)
	if len(h.deleted) != 0 || !tt.HasText("删除选中记录") {
		t.Fatalf("批量删除应先确认: %v", h.deleted)
	}
	mustClick(t, tt, "删除 2 条")
	if len(h.deleted) != 2 {
		t.Fatalf("确认后应删除 2 条: %v", h.deleted)
	}
}

/**
 * TestInlineRenameByDoubleClick 覆盖双击标题重命名、提交、Esc 放弃与双击正文粘贴。
 */
func TestInlineRenameByDoubleClick(t *testing.T) {
	h := newManageHost(t)
	tt := h.panel(t)
	title := displayItemTitle(h.items[0])

	doubleClick(tt, center(t, tt, title))
	if h.st.RenamingID.Peek() != h.items[0].ID {
		// 标题文字可能与卡片标签同名，改用卡片底部标题区坐标。
		r, _ := tt.Find(cardLabel(h, 0))
		doubleClick(tt, mygoui.Point{X: r.X + 30, Y: r.Y + r.H - 42})
	}
	if h.st.RenamingID.Peek() != h.items[0].ID || len(h.pasted) != 0 {
		t.Fatalf("双击标题应进入重命名: renaming=%d pasted=%v", h.st.RenamingID.Peek(), h.pasted)
	}
	h.st.RenameDraft.Set("")
	tt.Frame()
	tt.Type("新标题")
	tt.Key(0, mygoui.KeyEnter)
	if !slices.Contains(h.calls, "rename:新标题") || !tt.HasText("新标题") {
		t.Fatalf("重命名未提交: %v", h.calls)
	}

	menuPick(t, tt, "卡片-101-新标题", "重命名")
	h.st.RenameDraft.Set("不应保存")
	tt.Key(0, mygoui.KeyEscape)
	if h.st.RenamingID.Peek() != 0 || slices.Contains(h.calls, "rename:不应保存") {
		t.Fatalf("Esc 应放弃重命名: %v", h.calls)
	}

	r, _ := tt.Find("卡片-101-新标题")
	doubleClick(tt, mygoui.Point{X: r.X + r.W/2, Y: r.Y + 80})
	if !slices.Equal(h.pasted, []int64{101}) {
		t.Fatalf("双击正文应粘贴一次: %v", h.pasted)
	}
}

/**
 * TestCardContextMenu 覆盖各类型菜单动作、专属快捷键分配与占用提示。
 */
func TestCardContextMenu(t *testing.T) {
	h := newManageHost(t)
	tt := h.panel(t)
	byType := func(ct domain.ContentType) int {
		return slices.IndexFunc(h.items, func(it domain.ClipItem) bool { return it.ContentType == ct })
	}
	img := cardLabel(h, byType(domain.ContentTypeImage))
	for _, step := range [][2]string{{"标注", "annotate"}, {"贴到桌面", "desktop"}, {"提取文字", "ocr"}, {"置顶", "pin"}} {
		menuPick(t, tt, img, step[0])
		if h.calls[len(h.calls)-1] != step[1] {
			t.Fatalf("菜单“%s”触发 %v", step[0], h.calls)
		}
	}

	menuPick(t, tt, img, "专属快捷键", "⌘⇧1")
	if got := h.svc.Current().ItemShortcutFor(101); got != "⌘⇧1" {
		t.Fatalf("专属快捷键=%q", got)
	}
	text := byType(domain.ContentTypeText)
	if text < 0 {
		t.Fatal("缺少文本样本")
	}
	if err := h.st.AssignItemShortcut(h.items[text], "⌘⇧1"); !errors.Is(err, domain.ErrDuplicateShortcut) {
		t.Fatalf("重复绑定应报占用: %v", err)
	}
	menuPick(t, tt, img, "专属快捷键", "解除绑定")
	if got := h.svc.Current().ItemShortcutFor(101); got != "" {
		t.Fatalf("解除后仍有绑定 %q", got)
	}
	if err := h.st.AssignItemShortcut(h.items[byType(domain.ContentTypeSecret)], "⌘⇧2"); err == nil {
		t.Fatal("敏感凭证不得绑定快捷键")
	}

	// 文件菜单：将文件卡片移到首位，避免滚动影响。
	file := h.items[byType(domain.ContentTypeFile)]
	h.items = []domain.ClipItem{file}
	h.st.SetItems(h.items, 1)
	tt.Frame()
	menuPick(t, tt, cardLabel(h, 0), "复制绝对路径")
	menuPick(t, tt, cardLabel(h, 0), "在访达中显示")
	if got := h.calls[len(h.calls)-2:]; got[0] != "path" || got[1] != "finder" {
		t.Fatalf("文件动作=%v", got)
	}
	menuPick(t, tt, cardLabel(h, 0), "删除")
	if !slices.Contains(h.deleted, file.ID) {
		t.Fatal("单条删除未触发")
	}
}

/**
 * TestNewPinboardFromCardMenu 验证从卡片菜单新建分组后自动归类。
 */
func TestNewPinboardFromCardMenu(t *testing.T) {
	h := newManageHost(t)
	tt := h.panel(t)
	menuPick(t, tt, cardLabel(h, 1), "归类到分组", "新建分组…")
	if !tt.HasText("选中的 1 条记录") {
		t.Fatalf("应说明归类范围: %v", tt.Texts())
	}
	tt.Type("素材")
	tt.Key(0, mygoui.KeyEnter)
	if h.assigned[h.items[1].ID] != h.boards[len(h.boards)-1].ID || h.st.PinboardManagerOpen.Peek() {
		t.Fatalf("新建后应归类并关闭浮层: %v", h.assigned)
	}
}

/**
 * TestQuickPasteModifierLinkage 验证速贴修饰键切换后面板立即按新键响应。
 */
func TestQuickPasteModifierLinkage(t *testing.T) {
	h := newManageHost(t)
	tt := h.panel(t)
	tt.Key(mygoui.Cmd, mygoui.Key2)
	h.st.UpdateSettings(func(c *domain.AppSettings) { c.QuickPasteModifier = domain.QuickPasteModifierOption })
	tt.Frame()
	tt.Key(mygoui.Cmd, mygoui.Key3)
	tt.Key(mygoui.Alt, mygoui.Key3)
	tt.Key(mygoui.Alt|mygoui.Shift, mygoui.Key1)
	if want := []int64{102, 103, 101}; !slices.Equal(h.pasted, want) || !slices.Equal(h.plain, []bool{false, false, true}) {
		t.Fatalf("速贴=%v plain=%v want=%v", h.pasted, h.plain, want)
	}
}

/**
 * TestShortcutSettingsRecording 覆盖全局热键改绑、冲突提示、恢复默认、画布单键、修饰键与更新区块。
 */
func TestShortcutSettingsRecording(t *testing.T) {
	h := newManageHost(t)
	h.st.BoundItems.Set([]BoundItem{{ClipID: 102, Title: "示例绑定", Shortcut: "⌘⇧2"}})
	h.st.UpdateStatus.Set("当前构建未配置更新源")
	h.st.SettingsTab.Set(SettingsTabShortcuts)
	if err := h.st.TryUpdateSettings(func(c *domain.AppSettings) { settings.AssignItemShortcut(c, 102, "⌘⇧2") }); err != nil {
		t.Fatal(err)
	}
	tt := mygoui.NewTester(PreferencesView(h.st), 820, 1900)
	defer tt.Close()

	mustClick(t, tt, domain.ShortcutTogglePanel.Label())
	if !slices.Equal(h.recording, []bool{true}) {
		t.Fatalf("录制开始应暂停全局热键: %v", h.recording)
	}
	tt.Key(mygoui.Cmd|mygoui.Shift, mygoui.KeyA)
	if got := h.svc.Current().GlobalShortcuts[domain.ShortcutTogglePanel]; got != "⌘⇧V" {
		t.Fatalf("冲突组合不应保存: %q", got)
	}
	if !tt.HasText("已用于") {
		t.Fatalf("应当场提示冲突: %v", tt.Texts())
	}
	tt.Key(mygoui.Cmd|mygoui.Alt, mygoui.KeyK)
	if got := h.svc.Current().GlobalShortcuts[domain.ShortcutTogglePanel]; got != settings.NormalizeShortcut("⌘⌥K") {
		t.Fatalf("改绑未保存: %q", got)
	}
	if h.recording[len(h.recording)-1] {
		t.Fatalf("录制结束应恢复全局热键: %v", h.recording)
	}
	mustClick(t, tt, "恢复默认快捷键")
	if got := h.svc.Current().GlobalShortcuts[domain.ShortcutTogglePanel]; got != "⌘⇧V" {
		t.Fatalf("恢复默认失败: %q", got)
	}

	mustClick(t, tt, "解除绑定 示例绑定")
	if h.svc.Current().ItemShortcutFor(102) != "" {
		t.Fatal("设置页解除绑定未生效")
	}

	rect := domain.CanvasActionRect
	before := h.svc.Current().CanvasShortcuts
	mustClick(t, tt, "画布单键 "+rect.Label())
	taken, _ := canvasKey(before[domain.CanvasActionPin])
	tt.Key(0, taken)
	if h.svc.Current().CanvasShortcuts[rect] != before[rect] || !tt.HasText("已用于") {
		t.Fatal("画布键冲突应被拒绝并提示")
	}
	tt.Key(0, mygoui.KeyZ)
	if got := h.svc.Current().CanvasShortcuts[rect]; got != "Z" {
		t.Fatalf("画布单键=%q", got)
	}
	mustClick(t, tt, "恢复默认画布单键")
	if got := h.svc.Current().CanvasShortcuts[rect]; got != before[rect] {
		t.Fatalf("画布恢复默认=%q", got)
	}

	mustClick(t, tt, "⌃ + 数字")
	if h.svc.Current().QuickPasteModifier != domain.QuickPasteModifierControl {
		t.Fatal("速贴修饰键未保存")
	}
	mustClick(t, tt, "立即检查更新")
	mustClick(t, tt, "每天自动检查")
	if h.checks != 1 || !h.svc.Current().AutoCheckUpdates || !tt.HasText("当前构建未配置更新源") {
		t.Fatalf("更新区块状态不符: checks=%d", h.checks)
	}
	assertNoReactiveLeaks(t, tt)
}

/**
 * TestClearHistoryAndRetentionConfirm 验证清空历史与缩短保留时长须二次确认，放宽则直接生效。
 */
func TestClearHistoryAndRetentionConfirm(t *testing.T) {
	h := newManageHost(t)
	h.st.SettingsTab.Set(SettingsTabClipboard)
	tt := mygoui.NewTester(PreferencesView(h.st), 820, 1200)
	defer tt.Close()

	mustClick(t, tt, "清空未置顶历史")
	mustClick(t, tt, "取消")
	if h.cleared != 0 {
		t.Fatal("取消后不得清空")
	}
	mustClick(t, tt, "清空未置顶历史")
	mustClick(t, tt, "清空历史")
	if h.cleared != 1 {
		t.Fatalf("确认后应清空一次: %d", h.cleared)
	}

	prev := h.svc.Current().RetentionDays
	mustClick(t, tt, "7 天")
	if h.svc.Current().RetentionDays != prev || !tt.HasText("缩短历史保留上限") {
		t.Fatal("缩短保留时长应先确认")
	}
	tt.Key(0, mygoui.KeyEscape)
	if h.st.ConfirmOpen.Peek() || h.svc.Current().RetentionDays != prev {
		t.Fatal("Esc 应取消缩短")
	}
	mustClick(t, tt, "7 天")
	mustClick(t, tt, "缩短并清理")
	if h.svc.Current().RetentionDays != domain.RetentionDays7 {
		t.Fatal("确认后应缩短")
	}
	mustClick(t, tt, "永久")
	if h.svc.Current().RetentionDays != domain.RetentionDaysForever || h.st.ConfirmOpen.Peek() {
		t.Fatal("放宽保留时长应直接生效")
	}
	assertNoReactiveLeaks(t, tt)
}

/**
 * TestCursorListView 覆盖数字直贴、方向键环绕、⇧ 纯文本、点击、Esc、遮挡与空列表。
 */
func TestCursorListView(t *testing.T) {
	h := newManageHost(t)
	var pasted []int64
	var plain []bool
	closed := 0
	st := NewCursorListState(h.st, func(it domain.ClipItem, p bool) {
		pasted = append(pasted, it.ID)
		plain = append(plain, p)
	}, func() { closed++ })
	st.Load(append(slices.Clone(h.items), h.items...))
	if got := len(st.Items.Peek()); got != CursorListCapacity {
		t.Fatalf("列表应截断到 %d 条: %d", CursorListCapacity, got)
	}
	st.Load(h.items)

	tt := mygoui.NewTester(CursorListView(st), window.DefaultCursorListWidth, float32(CursorListHeight(len(h.items))))
	defer tt.Close()
	tt.Key(0, mygoui.Key2)
	tt.Key(0, mygoui.KeyUp)
	tt.Key(0, mygoui.KeyEnter)
	tt.Key(0, mygoui.KeyDown)
	tt.Key(mygoui.Shift, mygoui.KeyEnter)
	mustClick(t, tt, displayItemTitle(h.items[2]))
	last := h.items[len(h.items)-1].ID
	if want := []int64{102, last, 101, 103}; !slices.Equal(pasted, want) || !slices.Equal(plain, []bool{false, false, true, false}) {
		t.Fatalf("选贴=%v plain=%v want=%v", pasted, plain, want)
	}
	tt.Key(0, mygoui.KeyEscape)
	if closed != 1 {
		t.Fatalf("Esc 应关闭一次: %d", closed)
	}

	h.st.SafeBlurEnabled.Set(true)
	tt.Frame()
	if tt.HasText(displayItemTitle(h.items[0])) || !tt.HasText("已遮挡") {
		t.Fatalf("安全模糊下不得显示标题: %v", tt.Texts())
	}
	st.Load(nil)
	tt.Frame()
	if !tt.HasText("暂无剪贴板历史") {
		t.Fatal("空列表应有说明")
	}
	assertNoReactiveLeaks(t, tt)

	secret := domain.ClipItem{ContentType: domain.ContentTypeSecret, IsSecret: true, ContentText: "sk-plain-secret"}
	if got := ItemTitle(secret); strings.Contains(got, "sk-plain") {
		t.Fatalf("凭证标题泄露明文: %q", got)
	}
}

/**
 * TestManageSurfaceContrast 验证弹窗与菜单所用文字色在四套主题下对比度不低于 4.5:1。
 */
func TestManageSurfaceContrast(t *testing.T) {
	for _, th := range theme.AllThemes() {
		panel := th.PanelGlass.Over(th.Background)
		inset := th.InsetBg.Over(panel)
		for name, fg := range map[string]theme.RGBA{
			"主文字": th.TextPrimary, "次文字": th.TextSecondary, "强调": th.AccentText, "危险": th.StatusDanger,
		} {
			for where, bg := range map[string]theme.RGBA{"面板": panel, "按钮底": inset} {
				if ratio := theme.ContrastRatio(fg, bg); ratio < 4.5 {
					t.Errorf("%s %s 在%s上对比度 %.2f", th.Name, name, where, ratio)
				}
			}
		}
	}
}
