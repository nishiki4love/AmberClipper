package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * TestPinboardEditorRulesPreviewAndDualDelete 验证智能分组规则编辑器：
 * 名称与主题色点、模式切换、AND/OR 组合逻辑、动态条件行增删与非法正则拦截、
 * 预计命中计数异步回写、保存校验以及删组双选项二次确认流程。
 */
func TestPinboardEditorRulesPreviewAndDualDelete(t *testing.T) {
	var (
		savedDraft     PinboardEditorDraft
		previewCalls   int
		deletedOnlyID  int64
		deletedItemsID int64
	)
	th := mygoui.NewSignal(theme.WarmJadeAmber)
	st := NewPinboardEditorState(th, PinboardEditorActions{
		OnPreviewChange: func(_ PinboardEditorDraft) {
			previewCalls++
		},
		OnSave: func(draft PinboardEditorDraft) {
			savedDraft = draft
		},
		OnDeletePinboardOnly: func(id int64) {
			deletedOnlyID = id
		},
		OnDeleteWithItems: func(id int64) {
			deletedItemsID = id
		},
	})
	st.OpenSpec(PinboardEditorSpec{
		PinboardID:       7,
		Name:             "研发链接",
		AccentKey:        "amber",
		Mode:             PinboardModeSmart,
		MatchMode:        SmartRuleMatchAll,
		AutoApplyEnabled: true,
		Conditions: []PinboardRuleCondition{
			{RowID: 1, Field: SmartRuleFieldDomain, Operator: SmartRuleOpContains, Value: "github.com"},
		},
		PreviewCount: 12,
	})

	tt := mygoui.NewTester(PinboardEditorView(st), 720, 720)
	defer tt.Close()

	if !tt.HasText("编辑分组与规则") || !tt.HasText("预计命中 12 条历史") {
		t.Fatalf("编辑器初始状态渲染异常: texts=%v", tt.Texts())
	}

	// 切换主题色点、匹配逻辑与新增条件行。
	if err := tt.Click("色点-静蓝"); err != nil {
		t.Fatalf("切换主题色点失败: %v", err)
	}
	if err := tt.Click("任一满足 (OR)"); err != nil {
		t.Fatalf("切换 OR 组合逻辑失败: %v", err)
	}
	if err := tt.Click("添加条件"); err != nil {
		t.Fatalf("点击添加条件失败: %v", err)
	}
	if previewCalls < 2 || len(st.Conditions.Peek()) != 2 {
		t.Fatalf("新增条件或切换 OR 应触发预览回调: calls=%d len=%d", previewCalls, len(st.Conditions.Peek()))
	}

	// 模拟异步计算回到 UI 线程刷新预计命中数。
	st.SetPreviewResult(29)
	tt.Frame()
	if !tt.HasText("预计命中 29 条历史") {
		t.Fatalf("异步回写预计命中数未更新: texts=%v", tt.Texts())
	}

	// 切第 2 条条件为正则并写入非法语法，验证实时提示与保存拦截。
	if err := tt.Click("条件2-字段-正则"); err != nil {
		t.Fatalf("切换条件2字段为正则失败: %v", err)
	}
	st.UpdateConditionValue(2, "[invalid")
	tt.Frame()
	if !tt.HasText("正则表达式语法无效") {
		t.Fatalf("非法正则应即时显示校验错误: texts=%v", tt.Texts())
	}
	if err := tt.Click("保存分组"); err != nil {
		t.Fatalf("点击保存分组失败: %v", err)
	}
	if !st.Open.Peek() || savedDraft.PinboardID != 0 {
		t.Fatalf("存在非法正则时必须拦截保存")
	}

	// 修正正则后保存成功。
	st.UpdateConditionValue(2, "^https://github\\.com/")
	tt.Frame()
	if err := tt.Click("保存分组"); err != nil {
		t.Fatalf("修正后点击保存分组失败: %v", err)
	}
	if st.Open.Peek() || savedDraft.AccentKey != "indigo" || savedDraft.MatchMode != SmartRuleMatchAny {
		t.Fatalf("保存结果不符合预期: open=%v draft=%+v", st.Open.Peek(), savedDraft)
	}

	// 重新打开并验证删除分组双选项二次确认。
	st.OpenSpec(PinboardEditorSpec{PinboardID: 7, Name: "研发链接", Mode: PinboardModeManual})
	tt.Frame()
	if err := tt.Click("删除分组"); err != nil {
		t.Fatalf("点击删除分组失败: %v", err)
	}
	if err := tt.Click("仅删分组保留历史"); err != nil {
		t.Fatalf("点击「仅删分组保留历史」失败: %v", err)
	}
	if deletedOnlyID != 7 || deletedItemsID != 0 {
		t.Fatalf("仅删分组保留历史回调异常: only=%d withItems=%d", deletedOnlyID, deletedItemsID)
	}

	st.OpenSpec(PinboardEditorSpec{PinboardID: 8, Name: "旧项目", Mode: PinboardModeManual})
	tt.Frame()
	if err := tt.Click("删除分组"); err != nil {
		t.Fatalf("点击删除分组失败: %v", err)
	}
	if err := tt.Click("连同记录移入回收站"); err != nil {
		t.Fatalf("点击「连同记录移入回收站」失败: %v", err)
	}
	if deletedItemsID != 8 {
		t.Fatalf("连同记录移入回收站回调异常: withItems=%d", deletedItemsID)
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestVaultModalSetupRecoveryUnlockManageAndDraftZeroing 验证加密私密分组弹窗 4 个流转态
 * 以及关闭、提交、锁定后的口令草稿强制清零。
 */
func TestVaultModalSetupRecoveryUnlockManageAndDraftZeroing(t *testing.T) {
	var (
		createdPass     string
		copiedKey       string
		savedAck        int
		unlockedPass    string
		resetKey        string
		resetNewPass    string
		changedOld      string
		changedNew      string
		lockedNowCalls  int
		autoLockSeconds int
	)

	th := mygoui.NewSignal(theme.SmokedAmber)
	st := NewVaultModalState(th, VaultModalActions{
		OnCreateVault:      func(p string) { createdPass = p },
		OnCopyRecoveryKey:  func(k string) { copiedKey = k },
		OnRecoveryKeySaved: func() { savedAck++ },
		OnUnlock:           func(p string) { unlockedPass = p },
		OnRecoverWithKey:   func(k, p string) { resetKey, resetNewPass = k, p },
		OnChangePassphrase: func(o, n string) { changedOld, changedNew = o, n },
		OnLockNow:          func() { lockedNowCalls++ },
		OnAutoLockChange:   func(sec int) { autoLockSeconds = sec },
	})

	tt := mygoui.NewTester(VaultModalView(st), 560, 560)
	defer tt.Close()

	// 1. 初始化设口令：强度评估与提交即清零草稿。
	st.OpenMode(VaultModalSetup, "财务凭据")
	st.PassphraseDraft.Set("Abc!23456789")
	st.ConfirmPassphraseDraft.Set("Abc!23456789")
	tt.Frame()
	if !tt.HasText("强") {
		t.Fatalf("强口令应显示强度「强」: texts=%v", tt.Texts())
	}
	if err := tt.Click("创建私密分组"); err != nil {
		t.Fatalf("点击创建私密分组失败: %v", err)
	}
	if createdPass != "Abc!23456789" || st.PassphraseDraft.Peek() != "" || st.ConfirmPassphraseDraft.Peek() != "" || !st.Busy.Peek() {
		t.Fatalf("提交创建后必须传递口令、清零草稿并进入加载态: pass=%q busy=%v", createdPass, st.Busy.Peek())
	}

	// 2. 一次性恢复密钥强确认门禁：未勾选不可完成。
	st.ShowRecoveryKey("ABCD-EFGH-JKLM-NPQR")
	tt.Frame()
	if !tt.HasText("ABCD-EFGH-JKLM-NPQR") {
		t.Fatalf("未展示一次性恢复密钥: texts=%v", tt.Texts())
	}
	if err := tt.Click("复制恢复密钥"); err != nil {
		t.Fatalf("点击复制恢复密钥失败: %v", err)
	}
	if copiedKey != "ABCD-EFGH-JKLM-NPQR" {
		t.Fatalf("复制恢复密钥回调异常: %q", copiedKey)
	}
	// 未勾选前调用 ConfirmRecoveryKeySaved 应被拦截。
	st.ConfirmRecoveryKeySaved()
	if savedAck != 0 || !st.Open.Peek() {
		t.Fatalf("未勾选已离线保存门禁时不得关闭弹窗")
	}
	st.RecoveryKeyAck.Set(true)
	tt.Frame()
	if err := tt.Click("完成并进入私密分组"); err != nil {
		t.Fatalf("点击完成并进入私密分组失败: %v", err)
	}
	if savedAck != 1 || st.RecoveryKeyDisplay.Peek() != "" || st.Open.Peek() {
		t.Fatalf("完成确认后应清空恢复密钥明文并关闭弹窗")
	}

	// 3. 解锁态与切换恢复密钥重置口令。
	st.OpenMode(VaultModalUnlock, "财务凭据")
	st.PassphraseDraft.Set("Abc!23456789")
	tt.Frame()
	if err := tt.Click("解锁"); err != nil {
		t.Fatalf("点击解锁失败: %v", err)
	}
	if unlockedPass != "Abc!23456789" || st.PassphraseDraft.Peek() != "" {
		t.Fatalf("解锁提交后应清空口令草稿")
	}
	st.SetError("口令错误，请重试")
	tt.Frame()
	if !tt.HasText("口令错误，请重试") {
		t.Fatalf("解锁失败错误提示未显示")
	}
	if err := tt.Click("切换恢复密钥重置"); err != nil {
		t.Fatalf("切换恢复密钥重置失败: %v", err)
	}
	st.RecoveryKeyInput.Set("ABCD-EFGH-JKLM-NPQR")
	st.NewPassphraseDraft.Set("NewPass!9876")
	st.ConfirmPassphraseDraft.Set("NewPass!9876")
	tt.Frame()
	if err := tt.Click("校验并重置口令"); err != nil {
		t.Fatalf("点击校验并重置口令失败: %v", err)
	}
	if resetKey != "ABCD-EFGH-JKLM-NPQR" || resetNewPass != "NewPass!9876" || st.RecoveryKeyInput.Peek() != "" {
		t.Fatalf("恢复密钥重置提交或清零异常: key=%q new=%q", resetKey, resetNewPass)
	}

	// 4. 管理态：切换自动锁定超时、修改口令、立即锁定与关闭清零。
	st.OpenMode(VaultModalManage, "财务凭据")
	st.Unlocked.Set(true)
	tt.Frame()
	if err := tt.Click("弹窗锁定-15 分钟"); err != nil {
		t.Fatalf("切换自动锁定 15 分钟失败: %v", err)
	}
	if autoLockSeconds != 900 {
		t.Fatalf("期望 autoLockSeconds=900，实际=%d", autoLockSeconds)
	}
	st.OldPassphraseDraft.Set("old-pass-1")
	st.NewPassphraseDraft.Set("new-pass-2")
	st.ConfirmPassphraseDraft.Set("new-pass-2")
	tt.Frame()
	if err := tt.Click("更新口令"); err != nil {
		t.Fatalf("点击更新口令失败: %v", err)
	}
	if changedOld != "old-pass-1" || changedNew != "new-pass-2" || st.OldPassphraseDraft.Peek() != "" {
		t.Fatalf("修改口令回调或草稿清零异常")
	}
	if err := tt.Click("立即锁定"); err != nil {
		t.Fatalf("点击立即锁定失败: %v", err)
	}
	if lockedNowCalls != 1 || st.Unlocked.Peek() {
		t.Fatalf("立即锁定未生效")
	}

	st.PassphraseDraft.Set("temp-secret")
	st.Close()
	if st.PassphraseDraft.Peek() != "" {
		t.Fatalf("关闭弹窗时必须清零口令草稿")
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestSettingsBatch3MeetingPrivacyVaultAndOCREngine 验证设置页批次 3 全部新增区块：
 * 会议录屏自动模糊与名单增删/恢复默认、加密私密分组状态与超时、离线 OCR 引擎切换与模型下载校验状态机。
 */
func TestSettingsBatch3MeetingPrivacyVaultAndOCREngine(t *testing.T) {
	var (
		screenBlurVal   bool
		addedProc       string
		removedProc     string
		resetProcCalls  int
		openVaultCalls  int
		lockVaultCalls  int
		vaultLockSec    int
		selectedEngine  OCREngineChoice
		downloadedModel string
		canceledModel   string
		deletedModel    string
	)

	state := NewPanelState(nil, Actions{})
	b3 := NewBatch3SettingsState(Batch3SettingsActions{
		OnToggleScreenShareBlur:      func(v bool) { screenBlurVal = v },
		OnAddMeetingProcess:          func(n string) { addedProc = n },
		OnRemoveMeetingProcess:       func(n string) { removedProc = n },
		OnResetMeetingProcessDefault: func() { resetProcCalls++ },
		OnOpenVaultModal:             func() { openVaultCalls++ },
		OnLockVaultNow:               func() { lockVaultCalls++ },
		OnSetVaultAutoLock:           func(sec int) { vaultLockSec = sec },
		OnSelectOCREngine:            func(e OCREngineChoice) { selectedEngine = e },
		OnDownloadModel:              func(id string) { downloadedModel = id },
		OnCancelDownload:             func(id string) { canceledModel = id },
		OnDeleteModel:                func(id string) { deletedModel = id },
	})
	b3.ActiveMeetingProcess.Set("TencentMeeting")
	b3.VaultConfigured.Set(true)
	b3.VaultUnlocked.Set(true)
	state.SettingsTab.Set(SettingsTabPrivacy)

	tt := mygoui.NewTester(PreferencesViewWithBatch3(state, b3), 860, 1280)
	defer tt.Close()

	// 1. 隐私与安全分页：会议保护开关、命中提示、名单增删与恢复默认。
	if !tt.HasText("检测到正在运行：TencentMeeting · 已联动安全模糊") {
		t.Fatalf("应展示当前命中会议进程状态轻提示: texts=%v", tt.Texts())
	}
	if err := tt.Click("屏幕共享或录屏时自动开启安全模糊"); err != nil {
		t.Fatalf("切换会议自动安全模糊开关失败: %v", err)
	}
	if !screenBlurVal {
		t.Fatalf("期望 OnToggleScreenShareBlur(true)")
	}
	b3.NewMeetingProcessDraft.Set("自建会议客户端")
	tt.Frame()
	if err := tt.Click("添加进程"); err != nil {
		t.Fatalf("添加会议进程失败: %v", err)
	}
	if addedProc != "自建会议客户端" {
		t.Fatalf("期望添加自建会议客户端，实际=%q", addedProc)
	}
	if err := tt.Click("移除会议进程 自建会议客户端"); err != nil {
		t.Fatalf("移除会议进程 自建会议客户端 失败: %v", err)
	}
	if removedProc != "自建会议客户端" {
		t.Fatalf("期望移除自建会议客户端，实际=%q", removedProc)
	}
	if err := tt.Click("恢复默认名单"); err != nil {
		t.Fatalf("点击恢复默认名单失败: %v", err)
	}
	if resetProcCalls != 1 {
		t.Fatalf("期望恢复默认名单回调 1 次，实际=%d", resetProcCalls)
	}

	// 滚动至加密私密分组区块并验证状态、自动锁定档位、立即锁定与口令管理入口。
	tt.Scroll(mygoui.Point{X: 480, Y: 500}, 0, 800)
	if err := tt.Click("30 分钟"); err != nil {
		t.Fatalf("切换自动锁定 30 分钟失败: %v", err)
	}
	if err := tt.Click("立即锁定私密分组"); err != nil {
		t.Fatalf("点击立即锁定私密分组失败: %v", err)
	}
	if err := tt.Click("私密分组口令管理"); err != nil {
		t.Fatalf("点击私密分组口令管理失败: %v", err)
	}
	if vaultLockSec != 1800 || lockVaultCalls != 1 || openVaultCalls != 1 || b3.VaultUnlocked.Peek() {
		t.Fatalf("私密分组设置回调异常: lockSec=%d lockCalls=%d openCalls=%d unlocked=%v",
			vaultLockSec, lockVaultCalls, openVaultCalls, b3.VaultUnlocked.Peek())
	}

	// 2. 截图与保存分页：离线 OCR 引擎切换与模型下载校验状态机。
	state.SettingsTab.Set(SettingsTabCapture)
	tt.Frame()
	tt.Scroll(mygoui.Point{X: 480, Y: 500}, 0, 1200)
	if err := tt.Click("OCR引擎-本地增强 ONNX（中日韩英混排）"); err != nil {
		t.Fatalf("切换本地增强 ONNX 引擎失败: %v", err)
	}
	if selectedEngine != OCREngineChoiceONNX {
		t.Fatalf("期望 selectedEngine=local_onnx，实际=%s", selectedEngine)
	}
	if err := tt.Click("下载增强模型"); err != nil {
		t.Fatalf("点击手动下载增强模型失败: %v", err)
	}
	if downloadedModel != domain.DefaultOCRModelID || b3.OCRModelPhase.Peek() != OCRModelDownloading {
		t.Fatalf("手动下载回调或状态机异常: id=%q phase=%s", downloadedModel, b3.OCRModelPhase.Peek())
	}
	b3.SetOCRModelProgress(OCRModelDownloading, 0.42, "")
	tt.Frame()
	if !tt.HasText("正在下载 · 42%") {
		t.Fatalf("下载中应显示百分比进度: texts=%v", tt.Texts())
	}
	if err := tt.Click("取消下载"); err != nil {
		t.Fatalf("点击取消下载失败: %v", err)
	}
	if canceledModel != domain.DefaultOCRModelID || b3.OCRModelPhase.Peek() != OCRModelNotInstalled {
		t.Fatalf("取消下载后应回退未安装状态")
	}

	b3.SetOCRModelProgress(OCRModelVerifying, 1, "")
	tt.Frame()
	if !tt.HasText("正在校验 SHA-256…") {
		t.Fatalf("校验中状态未呈现")
	}
	b3.SetOCRModelProgress(OCRModelFailed, 0, "SHA-256 校验不匹配，已删除损坏文件")
	tt.Frame()
	if !tt.HasText("SHA-256 校验不匹配，已删除损坏文件") || !tt.HasText("重试下载") {
		t.Fatalf("失败态应展示错误信息与重试按钮")
	}
	b3.SetOCRModelProgress(OCRModelReady, 1, "")
	tt.Frame()
	if !tt.HasText("模型已就绪") {
		t.Fatalf("就绪态未展示「模型已就绪」")
	}
	if err := tt.Click("删除模型"); err != nil {
		t.Fatalf("点击删除模型失败: %v", err)
	}
	if deletedModel != domain.DefaultOCRModelID || b3.OCRModelPhase.Peek() != OCRModelNotInstalled {
		t.Fatalf("删除模型后应回退未安装状态")
	}

	assertStrictReactiveIntegrity(t, tt)
}

/**
 * TestOCRWindowEnhancedEngineAndFallbackNotice 验证 OCR 结果浮窗升级后的引擎名展示与回退轻提示。
 */
func TestOCRWindowEnhancedEngineAndFallbackNotice(t *testing.T) {
	th := mygoui.NewSignal(theme.IceMistIndigo)
	st := NewOCRWindowState(th, OCRWindowActions{})
	st.SetAnalysis(ocr.AnalysisResult{
		OCR: domain.OCRResult{
			FullText: "本地增强识别测试",
			Engine:   "local_onnx",
			Duration: 42 * time.Millisecond,
		},
	})

	tt := mygoui.NewTester(OCRWindowView(st), 620, 480)
	defer tt.Close()

	if !tt.HasText("离线文字识别 · 本地增强 ONNX · 42 ms") {
		t.Fatalf("未正确展示本地增强 ONNX 引擎与耗时: texts=%v", tt.Texts())
	}

	st.SetAnalysis(ocr.AnalysisResult{
		OCR: domain.OCRResult{
			FullText: "回退识别结果",
			Engine:   "apple_vision_fallback: 模型未安装",
			Duration: 18 * time.Millisecond,
		},
	})
	tt.Frame()
	if !tt.HasText("离线文字识别 · Apple Vision（已回退） · 18 ms") || !tt.HasText("增强 ONNX 暂不可用，已平滑回退至 Apple Vision：模型未安装") {
		t.Fatalf("回退引擎标识或轻提示未正确渲染: texts=%v", tt.Texts())
	}

	assertStrictReactiveIntegrity(t, tt)
}
