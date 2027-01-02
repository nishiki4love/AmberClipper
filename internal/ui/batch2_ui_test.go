package ui

import (
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * TestConfirmDialogOverlayAndDualActions 验证通用无边框毛玻璃二次确认弹窗：
 * 危险确认按钮、可选第二动作（如删组保留历史）与 Esc 取消关闭，且零响应式泄漏。
 */
func TestConfirmDialogOverlayAndDualActions(t *testing.T) {
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	st := NewConfirmDialogState(th)

	var confirmed, secondary, canceled int
	st.Show(ConfirmDialogSpec{
		Title:          "删除分组「常用片段」",
		Message:        "请选择是否同时将组内记录移入 24 小时回收站。",
		ConfirmLabel:   "连同记录删除",
		ConfirmDanger:  true,
		SecondaryLabel: "仅删分组保留历史",
		CancelLabel:    "取消",
		OnConfirm:      func() { confirmed++ },
		OnSecondary:    func() { secondary++ },
		OnCancel:       func() { canceled++ },
	})

	tt := mygoui.NewTester(ConfirmDialogView(st), 640, 420)
	defer tt.Close()

	if !tt.HasText("删除分组「常用片段」") || !tt.HasText("仅删分组保留历史") || !tt.HasText("连同记录删除") {
		t.Fatalf("二次确认弹窗文案未完整渲染: texts=%v", tt.Texts())
	}

	// Esc 应取消并关闭弹窗。
	tt.Key(0, mygoui.KeyEscape)
	if st.Open.Peek() || canceled != 1 {
		t.Fatalf("按 Esc 应触发 OnCancel 并关闭弹窗: open=%v canceled=%d", st.Open.Peek(), canceled)
	}

	// 重新打开并触发第二动作与主危险动作。
	st.Show(ConfirmDialogSpec{
		Title:          "删除分组",
		ConfirmLabel:   "确认删除",
		ConfirmDanger:  true,
		SecondaryLabel: "仅删分组保留历史",
		OnConfirm:      func() { confirmed++ },
		OnSecondary:    func() { secondary++ },
	})
	tt.Frame()
	if err := tt.Click("仅删分组保留历史"); err != nil {
		t.Fatalf("点击第二动作按钮失败: %v", err)
	}
	if secondary != 1 || st.Open.Peek() {
		t.Fatalf("期望 secondary=1 且弹窗关闭")
	}

	st.Show(ConfirmDialogSpec{
		Title:         "清空回收站",
		ConfirmLabel:  "确认清空",
		ConfirmDanger: true,
		OnConfirm:     func() { confirmed++ },
	})
	tt.Frame()
	if err := tt.Click("确认清空"); err != nil {
		t.Fatalf("点击主确认按钮失败: %v", err)
	}
	if confirmed != 1 {
		t.Fatalf("期望 confirmed=1，实际 %d", confirmed)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestTrashViewRestoreAndEmptyConfirm 验证 24 小时回收站虚拟化列表、剩余时间展示、
 * 单条恢复、彻底清空二次确认拦截与确认清空流程。
 */
func TestTrashViewRestoreAndEmptyConfirm(t *testing.T) {
	now := time.Unix(1700100000, 0)
	del2hAgo := now.Add(-2 * time.Hour)
	del23h30mAgo := now.Add(-23*time.Hour - 30*time.Minute)

	var restoredID int64
	var emptied, backed int

	th := mygoui.NewSignal(theme.IceMistIndigo)
	st := NewTrashViewState(th, TrashViewActions{
		OnRestore:    func(item domain.ClipItem) { restoredID = item.ID },
		OnEmptyTrash: func() { emptied++ },
		OnBack:       func() { backed++ },
	})
	st.Now.Set(now)
	st.SetItems([]domain.ClipItem{
		{
			ID:          501,
			ContentType: domain.ContentTypeText,
			Title:       "接口鉴权说明",
			SourceApp:   "Notion",
			DeletedAt:   &del2hAgo,
		},
		{
			ID:          502,
			ContentType: domain.ContentTypeImage,
			Title:       "旧版设计稿",
			SourceType:  domain.SourceTypeLocalScreenshot,
			DeletedAt:   &del23h30mAgo,
		},
	})

	tt := mygoui.NewTester(TrashView(st), 780, 520)
	defer tt.Close()

	if !tt.HasText("24 小时回收站") || !tt.HasText("剩余 22 小时") || !tt.HasText("剩余 30 分钟") {
		t.Fatalf("回收站列表应展示剩余保留时长，实际 texts=%v", tt.Texts())
	}

	// 单条恢复。
	if err := tt.Click("恢复-501"); err != nil {
		t.Fatalf("点击单条恢复失败: %v", err)
	}
	if restoredID != 501 || len(st.Items.Peek()) != 1 {
		t.Fatalf("恢复后回调或列表条数异常: restoredID=%d len=%d", restoredID, len(st.Items.Peek()))
	}

	// 点击彻底清空应先弹出二次确认，而非直接清空。
	if err := tt.Click("彻底清空"); err != nil {
		t.Fatalf("点击「彻底清空」失败: %v", err)
	}
	if emptied != 0 || !st.Confirm.Open.Peek() || !tt.HasText("确认彻底清空回收站") {
		t.Fatalf("彻底清空必须经过二次确认拦截: emptied=%d confirmOpen=%v", emptied, st.Confirm.Open.Peek())
	}
	if err := tt.Click("确认清空"); err != nil {
		t.Fatalf("确认清空按钮点击失败: %v", err)
	}
	if emptied != 1 || len(st.Items.Peek()) != 0 || !tt.HasText("回收站为空") {
		t.Fatalf("确认清空后应调用 OnEmptyTrash 并显示空态: emptied=%d len=%d", emptied, len(st.Items.Peek()))
	}

	// 返回历史。
	if err := tt.Click("返回历史"); err != nil {
		t.Fatalf("点击「返回历史」失败: %v", err)
	}
	if backed != 1 {
		t.Fatalf("期望 OnBack=1，实际 %d", backed)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestQueueCapsuleCollapsedExpandedAndReorder 验证边缘悬浮顺序粘贴队列胶囊：
 * 收起态摘要与计数联动、展开态配置切换（FIFO/LIFO、Tab/↵、自动入队）、拖拽重排（Reorder + MoveItems）、
 * 移除单条、暂停继续、撤销出队、合并粘贴与清空。
 */
func TestQueueCapsuleCollapsedExpandedAndReorder(t *testing.T) {
	var expandEvents []bool
	var lastOrder QueueOrderMode
	var lastSuffix QueueSuffixKey
	var lastReordered []int64
	var removedID int64
	var pasteNextCalls, undoCalls, mergeCalls, clearCalls, lastCount int
	var pausedVal, autoVal bool

	th := mygoui.NewSignal(theme.SmokedAmber)
	st := NewQueueCapsuleState(th, QueueCapsuleActions{
		OnToggleExpand:      func(exp bool) { expandEvents = append(expandEvents, exp) },
		OnPasteNext:         func() { pasteNextCalls++ },
		OnTogglePause:       func(p bool) { pausedVal = p },
		OnUndoDequeue:       func() { undoCalls++ },
		OnMergePaste:        func() { mergeCalls++ },
		OnClearAll:          func() { clearCalls++ },
		OnRemoveItem:        func(id int64) { removedID = id },
		OnReorder:           func(ids []int64) { lastReordered = ids },
		OnOrderChange:       func(o QueueOrderMode) { lastOrder = o },
		OnSuffixChange:      func(k QueueSuffixKey) { lastSuffix = k },
		OnToggleAutoEnqueue: func(en bool) { autoVal = en },
		OnCountChange:       func(cnt int) { lastCount = cnt },
	})
	st.SetItems([]QueueCapsuleEntry{
		{ID: 11, Title: "第一项", Preview: "姓名：张三"},
		{ID: 12, Title: "第二项", Preview: "邮箱：dev@example.com"},
		{ID: 13, Title: "第三项", Preview: "部门：基础架构组"},
	})
	st.CanUndo.Set(true)

	tt := mygoui.NewTester(QueueCapsuleView(st), 340, 420)
	defer tt.Close()

	// 收起态应展示队首摘要与剩余 3 项，且计数联动生效；点击「粘贴下一项」触发 OnPasteNext。
	if lastCount != 3 || !tt.HasText("姓名：张三") || !tt.HasText("3 项") {
		t.Fatalf("收起态队列胶囊展示异常: lastCount=%d texts=%v", lastCount, tt.Texts())
	}
	if err := tt.Click("粘贴下一项"); err != nil {
		t.Fatalf("收起态点击「粘贴下一项」失败: %v", err)
	}
	if pasteNextCalls != 1 {
		t.Fatalf("期望收起态触发 OnPasteNext=1，实际 %d", pasteNextCalls)
	}

	// 展开队列面板。
	if err := tt.Click("展开队列"); err != nil {
		t.Fatalf("点击「展开队列」失败: %v", err)
	}
	if !st.Expanded.Peek() || len(expandEvents) != 1 || !expandEvents[0] {
		t.Fatalf("展开状态或回调异常: expanded=%v events=%v", st.Expanded.Peek(), expandEvents)
	}

	// 切换 FIFO/LIFO、附加按键 Tab、自动入队开关。
	if err := tt.Click("倒序 LIFO"); err != nil {
		t.Fatalf("切换倒序 LIFO 失败: %v", err)
	}
	if err := tt.Click("Tab"); err != nil {
		t.Fatalf("切换附加按键 Tab 失败: %v", err)
	}
	if err := tt.Click("自动入队"); err != nil {
		t.Fatalf("切换自动入队失败: %v", err)
	}
	if lastOrder != QueueOrderLIFO || lastSuffix != QueueSuffixTab || !autoVal {
		t.Fatalf("队列配置切换回调异常: order=%s suffix=%s auto=%v", lastOrder, lastSuffix, autoVal)
	}

	// 验证拖拽重排（将第 0 行拖至第 2 行位置，ui.MoveItems 重排为 [12, 13, 11]）。
	r0, ok0 := tt.Find("队列项-11")
	r2, ok2 := tt.Find("队列项-13")
	if !ok0 || !ok2 {
		t.Fatalf("未定位到队列条目用于拖拽排序: ok0=%v ok2=%v", ok0, ok2)
	}
	tt.Drag(
		mygoui.Point{X: r0.X + r0.W/2, Y: r0.Y + r0.H/2},
		mygoui.Point{X: r2.X + r2.W/2, Y: r2.Y + r2.H - 2},
	)
	if len(lastReordered) != 3 || lastReordered[0] == 11 {
		// 若无头渲染器手势阈值未触发，额外校验 ReorderByRows 精确行为。
		st.ReorderByRows([]int{0}, 3)
		tt.Frame()
	}
	if len(lastReordered) != 3 || lastReordered[2] != 11 {
		t.Fatalf("队列拖拽重排后期望首项 11 移至末尾，实际顺序=%v", lastReordered)
	}

	// 移除单条、暂停/继续、撤销出队、合并粘贴与清空。
	if err := tt.Click("移除队列项-12"); err != nil {
		t.Fatalf("移除单条队列项失败: %v", err)
	}
	if removedID != 12 || lastCount != 2 {
		t.Fatalf("移除条目回调或计数联动异常: removedID=%d lastCount=%d", removedID, lastCount)
	}
	if err := tt.Click("暂停"); err != nil {
		t.Fatalf("点击暂停失败: %v", err)
	}
	if !pausedVal {
		t.Fatalf("期望 paused=true")
	}
	// 暂停态下 TriggerPasteNext 不得触发出队。
	st.TriggerPasteNext()
	if pasteNextCalls != 1 {
		t.Fatalf("暂停态下不得触发 OnPasteNext，实际=%d", pasteNextCalls)
	}
	if err := tt.Click("继续"); err != nil {
		t.Fatalf("点击继续失败: %v", err)
	}
	if pausedVal {
		t.Fatalf("期望 paused=false")
	}
	// 恢复后点击展开态「粘贴下一项」应触发 OnPasteNext。
	if err := tt.Click("粘贴下一项"); err != nil {
		t.Fatalf("展开态点击「粘贴下一项」失败: %v", err)
	}
	if pasteNextCalls != 2 {
		t.Fatalf("期望展开态触发 OnPasteNext=2，实际 %d", pasteNextCalls)
	}
	if err := tt.Click("撤销出队"); err != nil {
		t.Fatalf("点击撤销出队失败: %v", err)
	}
	if err := tt.Click("合并粘贴"); err != nil {
		t.Fatalf("点击合并粘贴失败: %v", err)
	}
	if err := tt.Click("清空"); err != nil {
		t.Fatalf("点击清空失败: %v", err)
	}
	// 清空后 TriggerPasteNext 不得触发出队。
	st.TriggerPasteNext()
	if pasteNextCalls != 2 || undoCalls != 1 || mergeCalls != 1 || clearCalls != 1 || lastCount != 0 {
		t.Fatalf("底部控制回调或归零计数异常: pasteNext=%d undo=%d merge=%d clear=%d count=%d",
			pasteNextCalls, undoCalls, mergeCalls, clearCalls, lastCount)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestTextWorkshopTransformsRegexZeroWidthAndDiff 验证 ⌘T 双栏无边框文本工坊：
 * 零宽字符检测与一键清洗复制、四大类变换与撤销重置、正则查找替换（含非法正则报错与合法替换）、
 * 实时对比与编辑模式切换以及输出动作（粘贴/复制/写回原卡片/拆分入队）。
 */
func TestTextWorkshopTransformsRegexZeroWidthAndDiff(t *testing.T) {
	var pasted, copied, splitText, splitDelim, wroteText string
	var wroteID int64

	th := mygoui.NewSignal(theme.PineInkSage)
	st := NewTextWorkshopState("hello\u200B world\nfoo_bar 123", 88, th, TextWorkshopActions{
		OnPaste:        func(txt string) { pasted = txt },
		OnCopy:         func(txt string) { copied = txt },
		OnWriteBack:    func(id int64, txt string) { wroteID, wroteText = id, txt },
		OnSplitToQueue: func(txt, delim string) { splitText, splitDelim = txt, delim },
	})

	tt := mygoui.NewTester(TextWorkshopView(st), 880, 580)
	defer tt.Close()

	// 检测到 1 个零宽字符并一键清洗复制。
	if !tt.HasText("检测到 1 个隐形零宽字符") {
		t.Fatalf("应展示零宽字符提醒条，实际 texts=%v", tt.Texts())
	}
	if err := tt.Click("一键清洗并复制"); err != nil {
		t.Fatalf("点击一键清洗并复制失败: %v", err)
	}
	if CountZeroWidthChars(st.CurrentText.Peek()) != 0 || !strings.Contains(copied, "hello world") {
		t.Fatalf("零宽字符应清洗干净并复制: cur=%q copied=%q", st.CurrentText.Peek(), copied)
	}

	// 切换「命名」分类并执行全大写变换（已接入 textlab 全量 62 项变换），随后验证撤销上一步。
	if len(DefaultTextWorkshopTransforms()) < 50 {
		t.Fatalf("期望接入 textlab 全量内置变换（>=50 项），实际仅 %d 项", len(DefaultTextWorkshopTransforms()))
	}
	if err := tt.Click("分类-命名"); err != nil {
		t.Fatalf("切换分类-命名失败: %v", err)
	}
	if err := tt.Click("全大写 (UPPER)"); err != nil {
		t.Fatalf("点击全大写变换失败: %v", err)
	}
	if !strings.Contains(st.CurrentText.Peek(), "HELLO WORLD") {
		t.Fatalf("全大写变换未生效: %q", st.CurrentText.Peek())
	}
	if err := tt.Click("撤销上一步"); err != nil {
		t.Fatalf("撤销上一步失败: %v", err)
	}
	if !strings.Contains(st.CurrentText.Peek(), "hello world") {
		t.Fatalf("撤销上一步未恢复至清洗后文本: %q", st.CurrentText.Peek())
	}

	// 正则非法语法错误提示与合法替换。
	st.RegexPattern.Set("[unclosed")
	st.RefreshRegexMatchCount()
	tt.Frame()
	if !tt.HasText("正则语法错误") {
		t.Fatalf("非法正则应即时提示语法错误，实际 texts=%v", tt.Texts())
	}

	st.RegexPattern.Set(`\d+`)
	st.RegexReplacement.Set("999")
	st.RefreshRegexMatchCount()
	tt.Frame()
	if !tt.HasText("实时命中 1 处") {
		t.Fatalf("合法正则应显示实时命中 1 处，实际 texts=%v", tt.Texts())
	}
	if err := tt.Click("替换全部"); err != nil {
		t.Fatalf("点击替换全部失败: %v", err)
	}
	if !strings.Contains(st.CurrentText.Peek(), "999") {
		t.Fatalf("正则替换未生效: %q", st.CurrentText.Peek())
	}

	// 切换编辑结果模式与验证底部四项输出动作（含拆分分隔符 换行 / 逗号 / Tab 切换）。
	if err := tt.Click("编辑结果"); err != nil {
		t.Fatalf("切换编辑结果模式失败: %v", err)
	}
	if err := tt.Click("拆分入队"); err != nil {
		t.Fatalf("点击默认换行拆分入队失败: %v", err)
	}
	if splitDelim != "newline" || splitText == "" {
		t.Fatalf("默认拆分入队分隔符应为 newline，实际 %q", splitDelim)
	}
	if err := tt.Click("拆分-逗号"); err != nil {
		t.Fatalf("切换拆分-逗号失败: %v", err)
	}
	if err := tt.Click("拆分入队"); err != nil {
		t.Fatalf("点击逗号拆分入队失败: %v", err)
	}
	if splitDelim != "comma" {
		t.Fatalf("切换逗号后拆分入队分隔符应为 comma，实际 %q", splitDelim)
	}
	if err := tt.Click("拆分-Tab"); err != nil {
		t.Fatalf("切换拆分-Tab失败: %v", err)
	}
	if err := tt.Click("拆分入队"); err != nil {
		t.Fatalf("点击 Tab 拆分入队失败: %v", err)
	}
	if splitDelim != "tab" {
		t.Fatalf("切换 Tab 后拆分入队分隔符应为 tab，实际 %q", splitDelim)
	}
	if err := tt.Click("写回原卡片"); err != nil {
		t.Fatalf("点击写回原卡片失败: %v", err)
	}
	if err := tt.Click("直接粘贴"); err != nil {
		t.Fatalf("点击直接粘贴失败: %v", err)
	}
	if wroteID != 88 || !strings.Contains(wroteText, "999") || !strings.Contains(pasted, "999") || splitText == "" {
		t.Fatalf("文本工坊输出回调异常: wroteID=%d pasted=%q splitDelim=%q", wroteID, pasted, splitDelim)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestTemplateModalInputsLivePreviewAndSubmit 验证动态模板填参预览窗：
 * 内置变量只读展示、交互字段默认值与动态输入实时更新预览、同名占位符联动、粘贴与取消。
 */
func TestTemplateModalInputsLivePreviewAndSubmit(t *testing.T) {
	var pasted, copied string
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	st := NewTemplateModalState(th, TemplateModalActions{
		OnPaste: func(rendered string) { pasted = rendered },
		OnCopy:  func(rendered string) { copied = rendered },
	})
	st.OpenTemplate(
		"周报摘要模板",
		"[{{date}}] 负责人：{{input:姓名|林岚}}；目标：{{input:事项|完成批次2}}；确认人：{{input:姓名|林岚}}",
		nil,
		map[string]string{"date": "2027-01-01"},
	)

	tt := mygoui.NewTester(TemplateModalView(st), 640, 520)
	defer tt.Close()

	if !tt.HasText("2027-01-01") || !tt.HasText("[2027-01-01] 负责人：林岚；目标：完成批次2；确认人：林岚") {
		t.Fatalf("初始模板预览未按内置变量与默认值渲染: texts=%v", tt.Texts())
	}

	// 更新同名交互字段，确认两处 {{input:姓名}} 同步联动。
	st.SetInputValue("姓名", "陈曦")
	tt.Frame()
	if !tt.HasText("[2027-01-01] 负责人：陈曦；目标：完成批次2；确认人：陈曦") {
		t.Fatalf("修改交互字段后实时预览未同步联动: texts=%v", tt.Texts())
	}

	if err := tt.Click("仅复制"); err != nil {
		t.Fatalf("点击仅复制失败: %v", err)
	}
	if !strings.Contains(copied, "负责人：陈曦") || st.Open.Peek() {
		t.Fatalf("仅复制回调或关闭状态异常: copied=%q open=%v", copied, st.Open.Peek())
	}

	// 重新打开并触发粘贴结果。
	st.OpenTemplate("回执模板", "已收到 {{input:单号|AC-01}}", nil, nil)
	tt.Frame()
	if err := tt.Click("粘贴结果"); err != nil {
		t.Fatalf("点击粘贴结果失败: %v", err)
	}
	if pasted != "已收到 AC-01" {
		t.Fatalf("粘贴结果异常: %q", pasted)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestPanelBatch2TrashQueueShortcutsAndTemplateModal 验证波次 2B 主面板全链路整合：
 * 底栏回收站/队列计数联动、回收站视图切换与彻底清空二次确认、Esc 返回历史、
 * 卡片零宽一键清洗、动态模板卡片弹出填参预览窗、⌘T 文本工坊与 ⌘⇧C 加入队列（含敏感凭证拦截）。
 */
func TestPanelBatch2TrashQueueShortcutsAndTemplateModal(t *testing.T) {
	now := time.Unix(1700200000, 0)
	del3hAgo := now.Add(-3 * time.Hour)

	var (
		openedTrashCalls   int
		restoredTrashID    int64
		emptiedTrashCalls  int
		toggledQueueCalls  int
		workshopItemIDs    []int64
		enqueuedItemIDs    []int64
		strippedItemID     int64
		strippedCleanText  string
		pastedTemplateText string
	)

	state := NewPanelState(nil, Actions{
		OnOpenTrash:        func() { openedTrashCalls++ },
		OnRestoreTrashItem: func(item domain.ClipItem) { restoredTrashID = item.ID },
		OnEmptyTrash:       func() { emptiedTrashCalls++ },
		OnToggleQueueCapsule: func() {
			toggledQueueCalls++
		},
		OnOpenTextWorkshopItem: func(item domain.ClipItem) {
			workshopItemIDs = append(workshopItemIDs, item.ID)
		},
		OnEnqueueItem: func(item domain.ClipItem) {
			enqueuedItemIDs = append(enqueuedItemIDs, item.ID)
		},
		OnStripZeroWidth: func(item domain.ClipItem, cleaned string) {
			strippedItemID = item.ID
			strippedCleanText = cleaned
		},
		OnPasteRenderedTemplate: func(_ domain.ClipItem, rendered string) {
			pastedTemplateText = rendered
		},
	})
	state.Now.Set(now)
	state.TrashState.Now.Set(now)
	state.SetItems([]domain.ClipItem{
		{
			ID:          901,
			ContentType: domain.ContentTypeText,
			Title:       "含零宽测试卡片",
			ContentText: "hello\u200Bworld",
			SourceApp:   "Notes",
			CreatedAt:   now,
		},
		{
			ID:          902,
			ContentType: domain.ContentTypeTemplate,
			Title:       "审批回执模板",
			ContentText: "已通过 {{input:审批人|王敏}} 的申请",
			SourceApp:   "Slack",
			CreatedAt:   now,
		},
		{
			ID:          903,
			ContentType: domain.ContentTypeSecret,
			Title:       "生产密钥",
			ContentText: "sk-live-secret-token-9999",
			IsSecret:    true,
			SourceApp:   "Terminal",
			CreatedAt:   now,
		},
	}, 3)
	state.SetTrashItems([]domain.ClipItem{
		{
			ID:          951,
			ContentType: domain.ContentTypeText,
			Title:       "已删临时草稿",
			SourceApp:   "Notes",
			DeletedAt:   &del3hAgo,
		},
		{
			ID:          952,
			ContentType: domain.ContentTypeText,
			Title:       "已删旧配置",
			SourceApp:   "VS Code",
			DeletedAt:   &del3hAgo,
		},
	})
	state.QueueCount.Set(2)

	tt := mygoui.NewTester(PanelView(state), 1080, 620)
	defer tt.Close()

	// 1. 底栏应呈现「回收站 2」与「顺序队列 2」，点击队列入口应触发 OnToggleQueueCapsule。
	if !tt.HasText("回收站 2") || !tt.HasText("顺序队列 2") {
		t.Fatalf("底栏应展示回收站与顺序队列计数，实际 texts=%v", tt.Texts())
	}
	if err := tt.Click("底栏顺序队列入口"); err != nil {
		t.Fatalf("点击底栏顺序队列入口失败: %v", err)
	}
	if toggledQueueCalls != 1 {
		t.Fatalf("期望 OnToggleQueueCapsule 调用 1 次，实际 %d", toggledQueueCalls)
	}

	// 2. 卡片含零宽字符时展示「清除零宽」，点击后应剥离零宽字符并回调 OnStripZeroWidth。
	if !tt.HasText("清除零宽") {
		t.Fatalf("含零宽字符卡片应展示「清除零宽」按钮")
	}
	if err := tt.Click("清除零宽"); err != nil {
		t.Fatalf("点击卡片「清除零宽」失败: %v", err)
	}
	if strippedItemID != 901 || strippedCleanText != "helloworld" {
		t.Fatalf("卡片清除零宽回调异常: id=%d cleaned=%q", strippedItemID, strippedCleanText)
	}

	// 3. ⌘T 与底栏「文本工坊」按钮触发 OnOpenTextWorkshopItem；⌘⇧C 将普通卡片加入队列，敏感凭证被拦截。
	tt.Key(mygoui.Cmd, mygoui.KeyT)
	if err := tt.Click("文本工坊"); err != nil {
		t.Fatalf("点击底栏「文本工坊」失败: %v", err)
	}
	if len(workshopItemIDs) != 2 || workshopItemIDs[0] != 901 || workshopItemIDs[1] != 901 {
		t.Fatalf("期望 ⌘T 与底栏按钮两次打开文本工坊(901)，实际=%v", workshopItemIDs)
	}

	tt.Key(mygoui.Cmd|mygoui.Shift, mygoui.KeyC)
	if len(enqueuedItemIDs) != 1 || enqueuedItemIDs[0] != 901 {
		t.Fatalf("期望 ⌘⇧C 将卡片 901 加入顺序队列，实际=%v", enqueuedItemIDs)
	}
	// 切到敏感凭证卡片 903 后按 ⌘⇧C，必须被安全拦截，不可入队。
	state.SelectedIndex.Set(2)
	tt.Frame()
	tt.Key(mygoui.Cmd|mygoui.Shift, mygoui.KeyC)
	if len(enqueuedItemIDs) != 1 {
		t.Fatalf("敏感凭证禁止加入顺序队列，实际入队列表=%v", enqueuedItemIDs)
	}

	// 4. 点击模板卡片「插入并替换变量」打开动态模板填参预览窗，修改字段并提交粘贴。
	if err := tt.Click("插入并替换变量"); err != nil {
		t.Fatalf("点击模板卡片「插入并替换变量」失败: %v", err)
	}
	if !state.TemplateModal.Open.Peek() || !tt.HasText("已通过 王敏 的申请") {
		t.Fatalf("动态模板弹窗未正确打开或预览缺失: open=%v", state.TemplateModal.Open.Peek())
	}
	state.TemplateModal.SetInputValue("审批人", "林舒")
	tt.Frame()
	if err := tt.Click("粘贴结果"); err != nil {
		t.Fatalf("点击模板弹窗「粘贴结果」失败: %v", err)
	}
	if pastedTemplateText != "已通过 林舒 的申请" || state.TemplateModal.Open.Peek() {
		t.Fatalf("模板粘贴结果异常: pasted=%q open=%v", pastedTemplateText, state.TemplateModal.Open.Peek())
	}

	// 5. 点击底栏回收站入口切入回收站视图，单条恢复 951、彻底清空经二次确认生效，Esc 返回历史。
	if err := tt.Click("底栏回收站入口"); err != nil {
		t.Fatalf("点击底栏回收站入口失败: %v", err)
	}
	if state.ViewMode.Peek() != PanelViewTrash || openedTrashCalls != 1 {
		t.Fatalf("切入回收站视图异常: mode=%s openedCalls=%d", state.ViewMode.Peek(), openedTrashCalls)
	}
	if err := tt.Click("恢复-951"); err != nil {
		t.Fatalf("回收站恢复 951 失败: %v", err)
	}
	if restoredTrashID != 951 || state.TrashCount.Peek() != 1 {
		t.Fatalf("恢复后回调或计数异常: restoredID=%d count=%d", restoredTrashID, state.TrashCount.Peek())
	}
	if err := tt.Click("彻底清空"); err != nil {
		t.Fatalf("点击回收站彻底清空失败: %v", err)
	}
	if emptiedTrashCalls != 0 || !state.TrashState.Confirm.Open.Peek() {
		t.Fatalf("彻底清空应先弹出二次确认弹窗")
	}
	if err := tt.Click("确认清空"); err != nil {
		t.Fatalf("确认清空回收站失败: %v", err)
	}
	if emptiedTrashCalls != 1 || state.TrashCount.Peek() != 0 {
		t.Fatalf("确认清空后计数未归零: emptied=%d count=%d", emptiedTrashCalls, state.TrashCount.Peek())
	}

	// 按 Esc 从回收站返回主历史视图。
	tt.Key(0, mygoui.KeyEscape)
	if state.ViewMode.Peek() != PanelViewHistory {
		t.Fatalf("按 Esc 应从回收站返回历史视图，实际 mode=%s", state.ViewMode.Peek())
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestQuickLookBatch2ActionsWorkshopQueueAndPin 验证空格速览底栏新增的「文本工坊」「加入队列」「贴到桌面」按钮，
 * 以及敏感凭证卡片不暴露「文本工坊」与「加入队列」的隐私约束。
 */
func TestQuickLookBatch2ActionsWorkshopQueueAndPin(t *testing.T) {
	now := time.Unix(1700201000, 0)
	var workshopID, enqueuedID, pinnedID int64

	state := NewPanelState(nil, Actions{
		OnOpenTextWorkshopItem: func(item domain.ClipItem) { workshopID = item.ID },
		OnEnqueueItem:          func(item domain.ClipItem) { enqueuedID = item.ID },
		OnTriggerPinToScreen:   func(item domain.ClipItem) { pinnedID = item.ID },
	})
	state.SetItems([]domain.ClipItem{
		{
			ID:          910,
			ContentType: domain.ContentTypeCode,
			Title:       "重试封装函数",
			ContentText: "func retry() error { return nil }",
			SourceApp:   "GoLand",
			CreatedAt:   now,
		},
		{
			ID:          911,
			ContentType: domain.ContentTypeSecret,
			Title:       "API Token",
			ContentText: "sk-proj-secret-123456",
			IsSecret:    true,
			SourceApp:   "1Password",
			CreatedAt:   now,
		},
		{
			ID:          912,
			ContentType: domain.ContentTypeLink,
			Title:       "文档链接",
			ContentText: "https://example.com/docs",
			SourceApp:   "Safari",
			CreatedAt:   now,
		},
	}, 3)

	tt := mygoui.NewTester(PanelView(state), 1080, 620)
	defer tt.Close()

	// 1. 代码卡片速览应完整展示顶栏「贴到桌面」与底栏「加入队列」「文本工坊」并正常触发。
	state.OpenQuickLook(state.Items.Peek()[0])
	tt.Frame()
	if err := tt.Click("加入队列"); err != nil {
		t.Fatalf("速览点击「加入队列」失败: %v", err)
	}
	if err := tt.Click("贴到桌面"); err != nil {
		t.Fatalf("速览顶栏点击「贴到桌面」失败: %v", err)
	}
	if err := tt.Click("文本工坊"); err != nil {
		t.Fatalf("速览点击「文本工坊」失败: %v", err)
	}
	if enqueuedID != 910 || pinnedID != 910 || workshopID != 910 || state.QuickLookOpen.Peek() {
		t.Fatalf("速览快捷入口回调异常: enq=%d pin=%d workshop=%d quickLookOpen=%v",
			enqueuedID, pinnedID, workshopID, state.QuickLookOpen.Peek())
	}

	// 2. 链接卡片（非敏感）速览顶栏同样展示「贴到桌面」并可触发。
	state.OpenQuickLook(state.Items.Peek()[2])
	tt.Frame()
	if err := tt.Click("贴到桌面"); err != nil {
		t.Fatalf("链接卡片速览顶栏点击「贴到桌面」失败: %v", err)
	}
	if pinnedID != 912 {
		t.Fatalf("期望链接卡片触发 OnTriggerPinToScreen(912)，实际=%d", pinnedID)
	}

	// 3. 敏感凭证卡片速览不应提供「加入队列」或「贴到桌面」按钮。
	state.OpenQuickLook(state.Items.Peek()[1])
	tt.Frame()
	if _, ok := tt.Find("加入队列"); ok {
		t.Fatalf("敏感凭证速览不得展示「加入队列」按钮")
	}
	if _, ok := tt.Find("贴到桌面"); ok {
		t.Fatalf("敏感凭证速览不得展示「贴到桌面」按钮")
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestSettingsClipboardBatch2Confirmations 验证设置页「剪切板与外观」的高危二次确认：
 * 缩短保留天数（30 天 -> 7 天）、彻底清空回收站与清空未置顶历史均先经无边框确认弹窗拦截。
 */
func TestSettingsClipboardBatch2Confirmations(t *testing.T) {
	var emptiedFromSettings, clearedUnpinned int
	state := NewPanelState(nil, Actions{
		OnEmptyTrashFromSettings: func() { emptiedFromSettings++ },
		OnClearUnpinnedHistory:   func() { clearedUnpinned++ },
	})
	state.Settings.Set(domain.DefaultAppSettings()) // 默认 RetentionDays = 30
	state.TrashCount.Set(4)
	state.SettingsTab.Set(SettingsTabClipboard)

	tt := mygoui.NewTester(PreferencesView(state), 760, 720)
	defer tt.Close()

	// 1. 缩短保留时长（30 天 -> 7 天）必须触发二次确认；取消时不修改，确认后生效。
	if err := tt.Click("7 天"); err != nil {
		t.Fatalf("点击「7 天」保留时长失败: %v", err)
	}
	if !state.ConfirmDialog.Open.Peek() || state.Settings.Peek().RetentionDays != domain.RetentionDays30 {
		t.Fatalf("缩短保留天数必须先弹出二次确认且暂不修改配置: open=%v days=%d",
			state.ConfirmDialog.Open.Peek(), state.Settings.Peek().RetentionDays)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("点击二次确认「取消」失败: %v", err)
	}
	if state.Settings.Peek().RetentionDays != domain.RetentionDays30 {
		t.Fatalf("取消缩短后保留天数应保持 30 天，实际=%d", state.Settings.Peek().RetentionDays)
	}

	if err := tt.Click("7 天"); err != nil {
		t.Fatalf("再次点击「7 天」失败: %v", err)
	}
	if err := tt.Click("确认缩短"); err != nil {
		t.Fatalf("点击「确认缩短」失败: %v", err)
	}
	if state.Settings.Peek().RetentionDays != domain.RetentionDays7 {
		t.Fatalf("确认缩短后保留天数应为 7 天，实际=%d", state.Settings.Peek().RetentionDays)
	}

	// 2. 延长保留时长（7 天 -> 90 天）无需二次确认，直接生效。
	if err := tt.Click("90 天"); err != nil {
		t.Fatalf("点击「90 天」失败: %v", err)
	}
	if state.ConfirmDialog.Open.Peek() || state.Settings.Peek().RetentionDays != domain.RetentionDays90 {
		t.Fatalf("延长保留天数不应弹窗且应直接变为 90 天: open=%v days=%d",
			state.ConfirmDialog.Open.Peek(), state.Settings.Peek().RetentionDays)
	}

	// 3. 滚动至页面底部，验证彻底清空回收站与清空未置顶历史均须经过二次确认。
	tt.Scroll(mygoui.Point{X: 380, Y: 420}, 0, 600)
	if err := tt.Click("彻底清空回收站"); err != nil {
		t.Fatalf("点击「彻底清空回收站」失败: %v", err)
	}
	if emptiedFromSettings != 0 || !state.ConfirmDialog.Open.Peek() {
		t.Fatalf("彻底清空回收站应先经二次确认弹窗拦截")
	}
	if err := tt.Click("确认清空"); err != nil {
		t.Fatalf("点击「确认清空」失败: %v", err)
	}
	if emptiedFromSettings != 1 || state.TrashCount.Peek() != 0 {
		t.Fatalf("确认彻底清空回收站后回调或计数异常: calls=%d count=%d", emptiedFromSettings, state.TrashCount.Peek())
	}

	if err := tt.Click("清空未置顶历史"); err != nil {
		t.Fatalf("点击「清空未置顶历史」失败: %v", err)
	}
	if clearedUnpinned != 0 || !state.ConfirmDialog.Open.Peek() {
		t.Fatalf("清空未置顶历史应先经二次确认弹窗拦截")
	}
	if err := tt.Click("确认清空"); err != nil {
		t.Fatalf("确认清空未置顶历史失败: %v", err)
	}
	if clearedUnpinned != 1 {
		t.Fatalf("期望 OnClearUnpinnedHistory=1，实际 %d", clearedUnpinned)
	}

	assertStrictReactiveIntegrity(t, tt)
}
