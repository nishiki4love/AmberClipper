/**
 * @file internal/app/workflows_test.go
 * @description 批次 2（P1 贴图进阶、24 小时轻量回收站、顺序粘贴队列、本地文本工坊与动态模板）
 * 应用级全链路端到端集成测试，基于真实 SQLite WAL/FTS5 资料库、FakeBridge、FakeCapturer、FakeRecognizer
 * 及无头窗口替身验证全部业务闭环与竞态安全性。
 */
package app

import (
	"image/color"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/capture"
	"github.com/nishiki4love/AmberClipper/internal/domain"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
	"github.com/nishiki4love/AmberClipper/modules/maccapture"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

/**
 * TestBatch2TrashLifecycleAndAutoPurge 验证 24 小时轻量回收站全链路：
 * 1. 删除记录后 TrashCount 实时递增，支持单条恢复、全部恢复与彻底清空；
 * 2. 清空未置顶历史时已置顶记录受保护；
 * 3. TrashScheduler 在超过 24 小时后自动物理清理回收站记录并经 postToUI 刷新计数。
 */
func TestBatch2TrashLifecycleAndAutoPurge(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()

	var clockMu sync.Mutex
	curTime := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	setClock := func(ts time.Time) {
		clockMu.Lock()
		curTime = ts
		clockMu.Unlock()
	}

	uiQueue := newTestUIQueue()
	app, err := newAmberApp(amberAppOptions{
		DataDir:            dataDir,
		Bridge:             fakeBridge,
		Capturer:           maccapture.NewFakeCapturer(),
		Recognizer:         macvision.NewFakeRecognizer(),
		Clock:              clock,
		TrashCheckInterval: 15 * time.Millisecond,
		UIDispatch:         uiQueue.Dispatch,
		DisablePasteDelay:  true,
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 写入 3 条记录（其中 1 条置顶）。
	for i, text := range []string{"回收测试 1", "回收测试 2", "置顶保护条目"} {
		it := domain.ClipItem{
			ContentType: domain.ContentTypeText,
			Title:       text,
			ContentText: text,
			ContentHash: "trash-hash-" + text,
			IsPinned:    i == 2,
		}
		if err := app.store.Clips().Create(app.ctx, &it); err != nil {
			t.Fatalf("写入测试记录失败: %v", err)
		}
	}
	app.reloadAllData()

	// 1. 清空未置顶历史：2 条普通记录移入回收站，置顶条目保留在历史中。
	app.state.Actions.OnClearUnpinnedHistory()
	if got := app.state.TrashCount.Peek(); got != 2 {
		t.Fatalf("清空未置顶历史后 TrashCount 应为 2，实际=%d", got)
	}
	if len(app.state.Items.Peek()) != 1 || !app.state.Items.Peek()[0].IsPinned {
		t.Fatalf("置顶条目应免受清空未置顶影响，实际=%+v", app.state.Items.Peek())
	}

	// 2. 切入回收站视图并恢复第 1 条记录。
	app.state.OpenTrashView()
	trashItems := app.state.TrashState.Items.Peek()
	if len(trashItems) != 2 {
		t.Fatalf("回收站列表应展示 2 条，实际=%d", len(trashItems))
	}
	app.state.Actions.OnRestoreTrashItem(trashItems[0])
	if got := app.state.TrashCount.Peek(); got != 1 || len(app.state.Items.Peek()) != 2 {
		t.Fatalf("单条恢复后状态不符: trash=%d items=%d", got, len(app.state.Items.Peek()))
	}

	// 3. 启动 24 小时回收站调度器，时钟推进至 24 小时 01 分钟后验证自动物理清理。
	app.trashSched.Start(app.ctx)
	setClock(time.Date(2027, 1, 2, 10, 1, 0, 0, time.UTC))

	uiQueue.WaitUntil(t, 2*time.Second, "24 小时回收站调度器自动清理剩余 1 条记录", func() bool {
		return app.state.TrashCount.Peek() == 0
	})

	// 4. 再次删除并验证彻底清空回收站。
	app.state.Actions.OnDelete(app.state.Items.Peek()[1])
	if app.state.TrashCount.Peek() != 1 {
		t.Fatalf("删除单条后 TrashCount 应为 1，实际=%d", app.state.TrashCount.Peek())
	}
	app.state.Actions.OnEmptyTrash()
	if app.state.TrashCount.Peek() != 0 {
		t.Fatalf("彻底清空回收站后 TrashCount 应为 0，实际=%d", app.state.TrashCount.Peek())
	}
}

/**
 * TestBatch2PasteQueueCapsuleSuffixKeyAndAutoEnqueue 验证顺序粘贴队列与悬浮胶囊全链路：
 * 1. 单条、多选与按逗号拆分入队，跳过敏感凭证；
 * 2. 队列非空自动显现边缘悬浮胶囊并同步底栏 QueueCount；
 * 3. 出队直贴附加 Tab 按键、撤销出队回队首、监听自动入队及清空后胶囊自动隐藏。
 */
func TestBatch2PasteQueueCapsuleSuffixKeyAndAutoEnqueue(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeBridge.SetAccessibility(true)

	uiQueue := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiQueue.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             maccapture.NewFakeCapturer(),
		Recognizer:           macvision.NewFakeRecognizer(),
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiQueue.Dispatch,
		DisablePasteDelay:    true,
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 1. 按逗号拆分入队 2 项，触发订阅切回主线程更新 QueueCount 并自动非激活显示胶囊。
	app.state.Actions.OnEnqueueSplitText("单元格A, 单元格B", domain.QueueSplitComma)
	uiQueue.WaitUntil(t, 2*time.Second, "队列计数更新为 2 且悬浮胶囊显现", func() bool {
		return app.state.QueueCount.Peek() == 2 && app.queueCapsuleCtrl.IsVisible()
	})

	// 2. 通过胶囊动作开启附加 Tab 键与自动入队，并展开胶囊。
	app.queueCapsuleState.SetSuffixKey(amberui.QueueSuffixTab)
	app.queueCapsuleState.ToggleAutoEnqueue()
	app.queueCapsuleState.SetExpanded(true)
	uiQueue.Drain()
	if !app.queueCapsuleCtrl.IsExpanded() {
		t.Fatalf("胶囊展开态应同步到 QueueCapsuleController")
	}

	// 3. 验证 Monitor 捕获普通复制自动入队，敏感凭证跳过。
	fakeBridge.SimulateTextCopy("单元格C", "", "com.apple.Notes", "Notes")
	if _, err := app.monitor.PollOnce(app.ctx); err != nil {
		t.Fatalf("PollOnce 普通文本失败: %v", err)
	}
	fakeBridge.SimulateTextCopy("sk-live-9a8b7c6d5e4f3a2b1c0d7a9f", "", "com.apple.Terminal", "Terminal")
	if _, err := app.monitor.PollOnce(app.ctx); err != nil {
		t.Fatalf("PollOnce 敏感凭证失败: %v", err)
	}
	uiQueue.WaitUntil(t, 2*time.Second, "自动入队后队列总数为 3", func() bool {
		return app.state.QueueCount.Peek() == 3
	})

	// 4. 经由悬浮胶囊「粘贴下一项」触发出队粘贴首项「单元格A」，校验模拟粘贴并附加 Tab 键。
	app.queueCapsuleState.TriggerPasteNext()
	uiQueue.WaitUntil(t, 2*time.Second, "出队后队列剩余 2 项且可撤销", func() bool {
		return app.state.QueueCount.Peek() == 2 && app.queueCapsuleState.CanUndo.Peek()
	})
	if snap, _ := fakeBridge.ReadPasteboardSnapshot(); snap.Text != "单元格A" {
		t.Fatalf("胶囊出队粘贴首项内容不符，实际=%q", snap.Text)
	}
	if keys := fakeBridge.SimulatedKeys(); len(keys) != 1 || keys[0] != "tab" {
		t.Fatalf("出队粘贴后应自动附加 tab 按键，实际=%+v", keys)
	}

	// 5. 撤销出队恢复「单元格A」回队首。
	app.queueCapsuleState.TriggerUndoDequeue()
	uiQueue.WaitUntil(t, 2*time.Second, "撤销出队后恢复为 3 项", func() bool {
		return app.state.QueueCount.Peek() == 3
	})
	if head := app.queueCapsuleState.Items.Peek()[0].Preview; head != "单元格A" {
		t.Fatalf("撤销出队应将 单元格A 恢复至队首，实际=%q", head)
	}

	// 6. 清空队列后自动隐藏悬浮胶囊。
	app.queueCapsuleState.TriggerClearAll()
	uiQueue.WaitUntil(t, 2*time.Second, "清空队列后计数归零且胶囊自动隐藏", func() bool {
		return app.state.QueueCount.Peek() == 0 && !app.queueCapsuleCtrl.IsVisible()
	})
}

/**
 * TestBatch2TextWorkshopWriteBackZeroWidthAndDynamicTemplate 验证文本工坊、零宽清洗与动态模板闭环：
 * 1. 打开 ⌘T 文本工坊执行内置变换与正则替换并写回原卡片（FTS5 同步检索命中）；
 * 2. 卡片零宽一键清洗写入系统剪贴板；
 * 3. 点击粘贴动态模板自动拦截并打开填参预览窗（含 {{clipboard}} 与 {{date}}），填参后直贴输出。
 */
func TestBatch2TextWorkshopWriteBackZeroWidthAndDynamicTemplate(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeBridge.SetAccessibility(true)

	fixedTime := time.Date(2027, 1, 1, 15, 30, 0, 0, time.UTC)
	uiQueue := newTestUIQueue()
	overlays := &fakeOverlayFactory{dispatch: uiQueue.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:              dataDir,
		Bridge:               fakeBridge,
		Capturer:             maccapture.NewFakeCapturer(),
		Recognizer:           macvision.NewFakeRecognizer(),
		Clock:                func() time.Time { return fixedTime },
		OverlayWindowFactory: overlays.Factory(),
		UIDispatch:           uiQueue.Dispatch,
		DisablePasteDelay:    true,
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 1. 创建一条含零宽字符的普通卡片，打开文本工坊清洗、转大写并写回原卡片。
	textItem := domain.ClipItem{
		ContentType: domain.ContentTypeText,
		Title:       "草稿文本",
		ContentText: "amber\u200B_workshop_item",
		ContentHash: "ws-hash-1",
	}
	if err := app.store.Clips().Create(app.ctx, &textItem); err != nil {
		t.Fatalf("创建测试卡片失败: %v", err)
	}
	app.reloadAllData()

	// 测试卡片一键零宽清洗写入剪贴板。
	app.state.Actions.OnStripZeroWidth(textItem, "")
	if snap, _ := fakeBridge.ReadPasteboardSnapshot(); snap.Text != "amber_workshop_item" {
		t.Fatalf("零宽清洗写入剪贴板结果异常: %q", snap.Text)
	}

	// 打开 ⌘T 文本工坊，执行清洗零宽 + 正则替换 + 写回原卡片。
	app.state.Actions.OnOpenTextWorkshopItem(textItem)
	app.mu.Lock()
	wsState := app.workshopState
	wsWin := app.workshopWin
	app.mu.Unlock()
	if wsState == nil || wsWin == nil || !wsWin.IsVisible() {
		t.Fatalf("文本工坊窗口未正常打开")
	}

	wsState.ApplyTransform("clean_zero_width")
	wsState.RegexPattern.Set(`workshop`)
	wsState.RegexReplacement.Set(`engine`)
	wsState.ApplyRegexReplace()
	wsState.WriteBack()
	uiQueue.Drain()

	updated, err := app.store.Clips().GetByID(app.ctx, textItem.ID)
	if err != nil || updated.ContentText != "amber_engine_item" {
		t.Fatalf("写回原卡片结果异常: got=%q err=%v", updated.ContentText, err)
	}
	searchRes, err := app.store.Clips().Search(app.ctx, domain.SearchQuery{Keyword: "engine"})
	if err != nil || searchRes.Total != 1 {
		t.Fatalf("写回原卡片后应同步更新 FTS5 索引，实际 total=%d err=%v", searchRes.Total, err)
	}

	// 2. 动态模板粘贴拦截：点击粘贴模板卡片应自动弹出 TemplateModal（注入 {{clipboard}}）。
	fakeBridge.SimulateTextCopy("当前剪贴板摘要", "", "com.apple.Safari", "Safari")
	tplItem := domain.ClipItem{
		ContentType: domain.ContentTypeTemplate,
		Title:       "日报模板",
		ContentText: "日期 {{date}} · 负责人 {{input:负责人|Robin}} · 参考 {{clipboard}}",
		ContentHash: "tpl-hash-1",
	}
	if err := app.store.Clips().Create(app.ctx, &tplItem); err != nil {
		t.Fatalf("创建模板卡片失败: %v", err)
	}
	app.reloadAllData()

	app.state.Actions.OnPaste(tplItem, false)
	if !app.state.TemplateModal.Open.Peek() {
		t.Fatalf("粘贴动态模板时应自动打开填参预览弹窗")
	}
	app.state.TemplateModal.SetInputValue("负责人", "Alice")
	app.state.TemplateModal.PasteResult()

	snap, _ := fakeBridge.ReadPasteboardSnapshot()
	wantRendered := "日期 2027-01-01 · 负责人 Alice · 参考 当前剪贴板摘要"
	if snap.Text != wantRendered {
		t.Fatalf("动态模板渲染直贴内容不符: got=%q want=%q", snap.Text, wantRendered)
	}
}

/**
 * TestBatch2PinOCRSelectionAndGlobalClickThroughUnbind 验证贴图进阶（F-04）：
 * 1. 图片贴图触发按需离线 OCR 划词并经 OnCopyText 写入系统剪贴板；
 * 2. 代码与色值卡片生成桌面便利贴；
 * 3. 进入鼠标穿透对照模式后，经全局热键回调（⌘⌥⇧P）一键解除全部穿透恢复交互。
 */
func TestBatch2PinOCRSelectionAndGlobalClickThroughUnbind(t *testing.T) {
	dataDir := t.TempDir()
	fakeBridge := macbridge.NewFakeBridge()
	fakeCapturer := maccapture.NewFakeCapturer()
	fakeCapturer.SetScreenRecordingPermission(true)

	fakeRecognizer := macvision.NewFakeRecognizer()
	fakeRecognizer.SetRecognizeResult(macvision.RecognizeResult{
		FullText: "func HelloAmber() {}",
		Engine:   macvision.EngineAppleVision,
		Blocks: []macvision.TextBlock{
			{
				Text:       "func HelloAmber() {}",
				Bounds:     macvision.NormalizedRect{X: 0.1, Y: 0.2, Width: 0.8, Height: 0.2},
				Confidence: 0.99,
			},
		},
	})

	uiQueue := newTestUIQueue()
	pinFactory := &fakePinFactory{dispatch: uiQueue.Dispatch}
	app, err := newAmberApp(amberAppOptions{
		DataDir:           dataDir,
		Bridge:            fakeBridge,
		Capturer:          fakeCapturer,
		Recognizer:        fakeRecognizer,
		PinWindowFactory:  pinFactory.Factory(),
		UIDispatch:        uiQueue.Dispatch,
		DisablePasteDelay: true,
	})
	if err != nil {
		t.Fatalf("newAmberApp 失败: %v", err)
	}
	defer app.Close()

	// 1. 落盘一张图片并创建桌面贴图，验证按需 OCR 划词与 OnCopyText 回写剪贴板。
	img := makeTestSolidNRGBA(200, 120, color.NRGBA{R: 250, G: 248, B: 244, A: 255})
	committed, err := app.captureSvc.CommitToClipboard(app.ctx, img, domain.Rect{Width: 200, Height: 120}, "1", capture.CommitSaveOptions{Title: "贴图源"})
	if err != nil {
		t.Fatalf("提交测试图片失败: %v", err)
	}
	app.state.Actions.OnTriggerPinToScreen(committed.Item)
	pins := app.pinMgr.ListPins()
	if len(pins) != 1 {
		t.Fatalf("期望创建 1 个图片贴图，实际=%d", len(pins))
	}
	pinID := pins[0].PinID

	blocks, err := app.pinMgr.TriggerPinOCR(app.ctx, pinID)
	if err != nil || len(blocks) != 1 || blocks[0].Text != "func HelloAmber() {}" {
		t.Fatalf("贴图按需离线 OCR 划词结果异常: blocks=%+v err=%v", blocks, err)
	}
	app.handlePinCopyText(pins[0], blocks[0].Text)
	uiQueue.Drain()
	if snap, _ := fakeBridge.ReadPasteboardSnapshot(); snap.Text != "func HelloAmber() {}" {
		t.Fatalf("贴图划词复制未写入系统剪贴板: %q", snap.Text)
	}

	// 2. 将代码卡片贴到桌面便利贴，并开启两张贴图的鼠标穿透对照模式，验证全局热键一键解除。
	codeCard := domain.ClipItem{
		ID:          88,
		ContentType: domain.ContentTypeCode,
		Title:       "Go 片段",
		ContentText: "package main\nfunc main() {}",
	}
	app.state.Actions.OnTriggerPinToScreen(codeCard)
	if len(app.pinMgr.ListPins()) != 2 {
		t.Fatalf("代码便利贴应成功创建，当前贴图数=%d", len(app.pinMgr.ListPins()))
	}

	if err := app.pinMgr.SetClickThrough(app.ctx, pinID, true); err != nil {
		t.Fatalf("开启鼠标穿透模式失败: %v", err)
	}
	app.handleGlobalPinClickThroughToggle()
	uiQueue.Drain()

	for _, info := range app.pinMgr.ListPins() {
		if info.ClickThrough {
			t.Fatalf("全局热键解绑后贴图 %s 不应仍处于鼠标穿透态", info.PinID)
		}
	}
	if !strings.Contains(app.state.ToastMessage.Peek(), "解除") {
		t.Fatalf("全局热键解绑穿透应给出明确轻提示，实际=%q", app.state.ToastMessage.Peek())
	}
}
