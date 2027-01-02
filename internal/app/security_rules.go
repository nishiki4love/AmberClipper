/**
 * @file internal/app/security_rules.go
 * @description 批次 3 服务装配、会议录屏保护与智能分组编辑器规则映射、预览、保存与回溯。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/ocr"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/smartrule"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

const /** rulePreviewDebounce 合并连续输入，避免每次按键都扫描整个资料库。 */
rulePreviewDebounce = 120 * time.Millisecond

/**
 * batch3Runtime 保存批次 3 各异步流程的运行期状态。
 */
type batch3Runtime struct {
	previewGen    uint64
	previewCancel context.CancelFunc

	/** editorBase 为打开分组编辑器时库里的分组，保存前据此发现其他设备的修改。 */
	editorBase   domain.Pinboard
	pendingDraft *amberui.PinboardEditorDraft
	vaultOp      *vaultOperation
	/** afterUnlock 为解锁成功后继续执行的原动作，关闭弹窗即作废。 */
	afterUnlock  func()
	recoveryKeys []recoveryKeyNotice

	modelCancel context.CancelFunc
	/** modelDone 在当前下载任务退出后关闭，迁移资料库前据此等待半成品文件清理完毕。 */
	modelDone chan struct{}

	/** moveMu 串行化条目移动、分组删除与私密编辑，避免两次移动交错读取同一行。可在任意线程获取。 */
	moveMu sync.Mutex
	/** autoLockMu 保证连续切换自动锁定档位时最后一次生效。可在任意线程获取。 */
	autoLockMu sync.Mutex
	/** residuePending 表示加密已完成但旧明文的磁盘清理未完成，退出时会再试一次。 */
	residuePending atomic.Bool
	/** retiredWaiting 表示只剩离线的旧资料库没有清理，待办已经落库，重新连接之前重试没有意义。 */
	retiredWaiting atomic.Bool
}

/**
 * initBatch3Services 构造批次 3 的领域服务。须在剪贴板监听与 OCR 服务之前调用，构造过程不发起任何网络请求。
 * @param systemRecognizer 系统原生离线识别器，作为默认引擎与回退目标。
 */
func (a *amberApp) initBatch3Services(systemRecognizer macvision.Recognizer) {
	cfg := a.settingsSvc.Current()

	a.smartRules = smartrule.NewEngine(a.store.Clips())
	a.vaultSvc = vault.NewService(vault.ServiceOptions{
		VaultRepo:             a.store.Vaults(),
		KDFParams:             a.opts.VaultKDF,
		Clock:                 a.clock,
		AutoLockCheckInterval: a.opts.VaultLockCheckInterval,
		OnLockStateChanged: func(pinboardID int64, _ bool) {
			a.postToUI(func() { a.syncVaultBoard(pinboardID) })
		},
		SecretExpiry: func(now time.Time) *time.Time {
			return privacy.CalculateSecretExpiry(now, a.settingsSvc.Current().SecretTTLSeconds)
		},
	})
	if err := a.store.ResidueRecoveryError(); err != nil {
		log.Printf("amberclipper: 启动时补清明文残留未完成，退出时会再次清理: %v", err)
		a.batch3.residuePending.Store(true)
	}

	// 自动检测在 startRuntime 才打开，构造阶段不触碰原生应用列表。
	a.shareGuard = privacy.NewScreenShareGuard(privacy.ScreenShareGuardOptions{
		Bridge:            a.bridge,
		InitialManualBlur: cfg.SafeBlurEnabled,
		OnStateChange: func(st privacy.ScreenShareState) {
			if a.migrating() {
				// 界面刷新要等迁移结束，窗口防截屏不访问资料库，应立即生效。
				a.applyContentProtection(st.EffectiveSafeBlur)
			}
			a.postToUI(a.syncScreenShareState)
		},
		OnError: func(err error) {
			log.Printf("amberclipper: 会议与录屏检测失败: %v", err)
		},
	})
	a.shareGuard.SetProcessList(cfg.ScreenShareProcessList)

	a.modelMgr = ocr.NewModelManager(ocr.ModelManagerOptions{
		DataDir:    a.store.BaseDir(),
		Catalog:    a.opts.ModelCatalog,
		HTTPClient: a.opts.ModelHTTPClient,
	})
	inner := a.opts.ONNXSession
	if inner == nil {
		inner = ocr.NewPuregoONNXSession(nil)
	}
	a.onnxSession = ocr.NewManagedONNXSession(inner, 0)
	a.ocrRouter = ocr.NewRouterRecognizer(ocr.RouterOptions{
		AppleVision:    systemRecognizer,
		ModelManager:   a.modelMgr,
		ONNXSession:    a.onnxSession,
		InitialEngine:  string(cfg.OCREngine),
		InitialModelID: cfg.OCRModelID,
		OnFallback: func(string) {
			// 校验失败会改变模型状态，设置页卡片需要跟着更新。
			a.postToUI(a.syncOCRModelCard)
		},
	})
}

/**
 * startBatch3Runtime 启动应用启停监听与私密分组空闲巡检，须在主面板创建之后调用，
 * 否则后台回调没有可投递的 UI 线程。
 */
func (a *amberApp) startBatch3Runtime() {
	if err := a.shareGuard.Start(a.ctx); err != nil {
		log.Printf("amberclipper: 启动会议与录屏检测失败: %v", err)
	}
	a.vaultSvc.StartAutoLockLoop(a.ctx)
}

/**
 * finishBatch3Close 在全部后台任务退出后执行：补做未完成的明文残留清理，并释放模型权重。
 */
func (a *amberApp) finishBatch3Close() {
	// 资料库保持冻结时无法写入，残留清理登记已经落库，下次启动会自动补做。
	if !a.migration.restartRequired.Load() && a.residuePendingRetry(context.Background()) != nil {
		log.Printf("amberclipper: 退出前清理私密分组的明文残留仍未完成")
	}
	if err := a.onnxSession.Close(); err != nil {
		log.Printf("amberclipper: 释放增强识别会话失败: %v", err)
	}
}

/**
 * applyBatch3Settings 响应偏好设置变更中与批次 3 相关的部分，可能在后台线程调用。
 * @param cfg 最新设置。
 * @param prev 变更前的设置。
 */
func (a *amberApp) applyBatch3Settings(cfg, prev domain.AppSettings) {
	blurChanged := false
	if cfg.SafeBlurEnabled != prev.SafeBlurEnabled {
		a.shareGuard.SetManualSafeBlur(cfg.SafeBlurEnabled)
		blurChanged = true
	}
	if !slices.Equal(cfg.ScreenShareProcessList, prev.ScreenShareProcessList) {
		a.shareGuard.SetProcessList(cfg.ScreenShareProcessList)
		blurChanged = true
	}
	if cfg.ScreenShareAutoBlur != prev.ScreenShareAutoBlur {
		a.shareGuard.SetAutoEnabled(cfg.ScreenShareAutoBlur)
		blurChanged = true
	}
	if blurChanged {
		a.applyContentProtection(a.effectiveSafeBlur())
	}

	if cfg.OCREngine != prev.OCREngine || cfg.OCRModelID != prev.OCRModelID {
		a.ocrRouter.SetEngine(string(cfg.OCREngine), cfg.OCRModelID)
		a.postToUI(a.syncOCRModelCard)
	}
}

/**
 * effectiveSafeBlur 返回手动值与自动检测合成后的安全模糊状态，是全部窗口内容保护的唯一依据。
 */
func (a *amberApp) effectiveSafeBlur() bool {
	return a.shareGuard.State().EffectiveSafeBlur
}

/**
 * syncScreenShareState 在 UI 线程把守卫的最新状态写入界面并更新窗口保护。
 * 这里重新读取守卫，不使用回调携带的快照，避免连续启停时较早的通知后到。
 */
func (a *amberApp) syncScreenShareState() {
	st := a.shareGuard.State()
	a.state.SetAutoSafeBlur(st.AutoSafeBlur, st.DetectedApps)
	a.applyContentProtection(st.EffectiveSafeBlur)
}

/**
 * applyContentProtection 对全部已创建窗口设置防截屏保护：主面板、队列胶囊、极速列表、看图窗、文本工坊、
 * OCR 浮窗、偏好设置窗与图片二次标注窗。窗口方法会自行切回主线程，可在任意线程调用。
 * @param effective 合成后的安全模糊状态。
 */
func (a *amberApp) applyContentProtection(effective bool) {
	a.mu.Lock()
	panel := a.panelCtrl
	capsule := a.queueCapsuleCtrl
	windows := []window.NativeWindow{a.viewerWin, a.workshopWin, a.ocrWin, a.prefsWin, a.editorWin}
	a.mu.Unlock()

	if panel != nil {
		panel.SetContentProtection(effective)
	}
	if capsule != nil {
		capsule.SetContentProtection(effective)
	}
	if a.cursorList != nil {
		a.cursorList.SetContentProtection(effective)
	}
	for _, win := range windows {
		if win != nil {
			win.SetContentProtection(effective)
		}
	}
}

/**
 * handleTraySafeBlurToggle 响应托盘勾选。勾选代表手动值，自动模糊期间它与生效值可能不同，必须与手动值比较。
 */
func (a *amberApp) handleTraySafeBlurToggle(enabled bool) {
	if a.blockedByMigration() {
		// 菜单项在点击时已经切换勾选，本次没有生效，恢复为实际状态。
		a.mu.Lock()
		tray := a.trayMgr
		a.mu.Unlock()
		if tray != nil {
			tray.SetSafeBlur(a.settingsSvc.Current().SafeBlurEnabled)
		}
		return
	}
	a.postToUI(func() {
		if a.state.Settings.Peek().SafeBlurEnabled != enabled {
			a.state.ToggleSafeBlur()
		}
	})
}

/**
 * ruleConditionToDomain 把编辑器条件行转换为结构化规则条件，取值合法性由 smartrule 统一校验。
 */
func ruleConditionToDomain(row amberui.PinboardRuleCondition) domain.SmartRuleCondition {
	cond := domain.SmartRuleCondition{Field: domain.RuleField(row.Field)}

	op := row.Operator
	switch op {
	case amberui.SmartRuleOpNotEquals:
		op, cond.Negate = amberui.SmartRuleOpEquals, true
	case amberui.SmartRuleOpNotContains:
		op, cond.Negate = amberui.SmartRuleOpContains, true
	case amberui.SmartRuleOpNotMatches:
		op, cond.Negate = amberui.SmartRuleOpMatchesRegex, true
	case amberui.SmartRuleOpNotBetween:
		op, cond.Negate = amberui.SmartRuleOpBetween, true
	}

	parseCount := func() *int {
		n, err := strconv.Atoi(strings.TrimSpace(row.Value))
		if err != nil {
			return nil
		}
		return &n
	}
	switch op {
	case amberui.SmartRuleOpEquals:
		values := amberui.SplitRuleValues(row.Value)
		if len(values) == 1 {
			cond.Operator, cond.Value = domain.RuleOpEq, values[0]
		} else {
			cond.Operator, cond.Values = domain.RuleOpIn, values
		}
	case amberui.SmartRuleOpContains:
		cond.Operator, cond.Value = domain.RuleOpContains, strings.TrimSpace(row.Value)
		if row.Field != amberui.SmartRuleFieldRegex {
			// 应用与域名支持用双引号包裹含逗号的值，这里去掉引号。
			if values := amberui.SplitRuleValues(row.Value); len(values) == 1 {
				cond.Value = values[0]
			}
		}
	case amberui.SmartRuleOpMatchesRegex:
		cond.Operator, cond.Value = domain.RuleOpMatches, row.Value
	case amberui.SmartRuleOpGTE:
		cond.Operator, cond.Min = domain.RuleOpGTE, parseCount()
	case amberui.SmartRuleOpLTE:
		cond.Operator, cond.Max = domain.RuleOpLTE, parseCount()
	case amberui.SmartRuleOpBetween:
		cond.Operator = domain.RuleOpBetween
		if lower, upper, ok := amberui.ParseRuleCharRange(row.Value); ok {
			cond.Min, cond.Max = &lower, &upper
		}
	}
	return cond
}

/**
 * ruleConditionFromDomain 把结构化规则条件转换为编辑器条件行，与 ruleConditionToDomain 语义互逆。
 * 取反的单边字符数条件改写为相邻的另一侧边界，命中范围完全一致。
 * @returns 条件行，以及该条件能否被编辑器表达。
 */
func ruleConditionFromDomain(cond domain.SmartRuleCondition) (amberui.PinboardRuleCondition, bool) {
	row := amberui.PinboardRuleCondition{Field: amberui.SmartRuleFieldKind(cond.Field)}
	pick := func(op, negated amberui.SmartRuleOpKind) {
		row.Operator = op
		if cond.Negate {
			row.Operator = negated
		}
	}

	switch cond.Operator {
	case domain.RuleOpEq, domain.RuleOpIn:
		pick(amberui.SmartRuleOpEquals, amberui.SmartRuleOpNotEquals)
		values := cond.Values
		if cond.Operator == domain.RuleOpEq {
			values = []string{cond.Value}
		}
		row.Value = amberui.JoinRuleValues(values)
	case domain.RuleOpContains:
		pick(amberui.SmartRuleOpContains, amberui.SmartRuleOpNotContains)
		row.Value = cond.Value
		if cond.Field != domain.RuleFieldRegex {
			row.Value = amberui.JoinRuleValues([]string{cond.Value})
		}
	case domain.RuleOpMatches:
		pick(amberui.SmartRuleOpMatchesRegex, amberui.SmartRuleOpNotMatches)
		row.Value = cond.Value
	case domain.RuleOpGTE, domain.RuleOpLTE, domain.RuleOpBetween:
		return charCountConditionFromDomain(row, cond)
	default:
		return row, false
	}
	return row, true
}

/**
 * charCountConditionFromDomain 转换字符数条件。
 */
func charCountConditionFromDomain(row amberui.PinboardRuleCondition, cond domain.SmartRuleCondition) (amberui.PinboardRuleCondition, bool) {
	// neverMatch 表示「少于 0 字」这类永不命中的条件，用覆盖全部取值的「不介于」表达。
	neverMatch := func() (amberui.PinboardRuleCondition, bool) {
		row.Operator, row.Value = amberui.SmartRuleOpNotBetween, amberui.FormatRuleCharRange(0, math.MaxInt)
		return row, true
	}
	switch {
	case cond.Operator == domain.RuleOpBetween && cond.Min != nil && cond.Max != nil:
		row.Operator = amberui.SmartRuleOpBetween
		if cond.Negate {
			row.Operator = amberui.SmartRuleOpNotBetween
		}
		row.Value = amberui.FormatRuleCharRange(*cond.Min, *cond.Max)
	case cond.Operator == domain.RuleOpGTE && cond.Min != nil:
		row.Operator, row.Value = amberui.SmartRuleOpGTE, strconv.Itoa(*cond.Min)
		if cond.Negate {
			if *cond.Min == 0 {
				return neverMatch()
			}
			row.Operator, row.Value = amberui.SmartRuleOpLTE, strconv.Itoa(*cond.Min-1)
		}
	case cond.Operator == domain.RuleOpLTE && cond.Max != nil:
		row.Operator, row.Value = amberui.SmartRuleOpLTE, strconv.Itoa(*cond.Max)
		if cond.Negate {
			if *cond.Max == math.MaxInt {
				return neverMatch()
			}
			row.Operator, row.Value = amberui.SmartRuleOpGTE, strconv.Itoa(*cond.Max+1)
		}
	default:
		return row, false
	}
	return row, true
}

/**
 * ruleFromDraft 由编辑器草稿生成经过完整校验的规则树。
 */
func ruleFromDraft(draft amberui.PinboardEditorDraft) (domain.SmartRuleGroup, error) {
	rule := domain.SmartRuleGroup{
		Version:    smartrule.CurrentRuleVersion,
		Match:      domain.RuleMatchMode(draft.MatchMode),
		Conditions: make([]domain.SmartRuleCondition, len(draft.Conditions)),
	}
	for i, row := range draft.Conditions {
		rule.Conditions[i] = ruleConditionToDomain(row)
	}
	return rule, smartrule.Validate(rule)
}

/**
 * editorSpecForPinboard 解析分组的规则 JSON 并生成编辑器初始数据。
 * 规则损坏或含有编辑器无法表达的条件时返回错误，避免保存时覆盖看不见的内容。
 */
func editorSpecForPinboard(board domain.Pinboard) (amberui.PinboardEditorSpec, error) {
	spec := amberui.PinboardEditorSpec{
		PinboardID:       board.ID,
		Name:             board.Name,
		AccentKey:        board.ColorToken,
		IsSystem:         board.IsSystem,
		Mode:             amberui.PinboardModeManual,
		AutoApplyEnabled: true,
	}
	if board.IsEncrypted {
		spec.Mode = amberui.PinboardModeEncrypted
		return spec, nil
	}
	if strings.TrimSpace(board.SmartRuleJSON) == "" {
		return spec, nil
	}
	rule, err := smartrule.ParseAndValidate(board.SmartRuleJSON)
	if err != nil {
		return spec, err
	}
	spec.Mode = amberui.PinboardModeSmart
	spec.MatchMode = amberui.SmartRuleMatchMode(rule.Match)
	spec.AutoApplyEnabled = board.AutoApplyEnabled
	for _, cond := range rule.Conditions {
		row, ok := ruleConditionFromDomain(cond)
		if !ok {
			return spec, fmt.Errorf("%w: condition not editable", domain.ErrInvalidRule)
		}
		spec.Conditions = append(spec.Conditions, row)
	}
	return spec, nil
}

/**
 * editPinboard 打开已有分组的编辑器，智能分组同时计算一次当前命中数。
 */
func (a *amberApp) editPinboard(board domain.Pinboard) {
	fresh, err := a.store.Clips().GetPinboard(a.ctx, board.ID)
	if err != nil {
		a.state.ShowToast(locales.AppReadGroupFailed())
		return
	}
	spec, err := editorSpecForPinboard(*fresh)
	if err != nil {
		a.state.ShowToast(locales.AppGroupRuleUnreadable())
		return
	}
	a.cancelRulePreview()
	a.batch3.editorBase = *fresh
	a.state.PinboardEditor.OpenSpec(spec)
	if spec.Mode == amberui.PinboardModeSmart {
		a.state.PinboardEditor.PreviewLoading.Set(true)
		a.scheduleRulePreview(a.state.PinboardEditor.Draft())
	}
}

/**
 * cancelRulePreview 作废正在等待或执行的命中预览。
 */
func (a *amberApp) cancelRulePreview() {
	a.batch3.previewGen++
	if a.batch3.previewCancel != nil {
		a.batch3.previewCancel()
		a.batch3.previewCancel = nil
	}
}

/**
 * scheduleRulePreview 在后台扫描资料库计算预计命中数。连续编辑只保留最后一次，旧结果按代次丢弃。
 * 规则尚不完整时直接显示 0 条，不给出误导性的旧数字。
 */
func (a *amberApp) scheduleRulePreview(draft amberui.PinboardEditorDraft) {
	a.cancelRulePreview()
	rule, err := ruleFromDraft(draft)
	if err != nil {
		a.state.PinboardEditor.SetPreviewResult(0)
		return
	}
	gen := a.batch3.previewGen
	ctx, cancel := context.WithCancel(a.ctx)
	a.batch3.previewCancel = cancel
	a.goBackground(func() {
		defer cancel()
		select {
		case <-time.After(rulePreviewDebounce):
		case <-ctx.Done():
			return
		}
		count, err := a.smartRules.PreviewMatchesFromRepo(ctx, rule)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("amberclipper: 计算智能分组命中数失败: %v", err)
			count = 0
		}
		a.postToUI(func() {
			if a.batch3.previewGen == gen {
				a.state.PinboardEditor.SetPreviewResult(count)
			}
		})
	})
}

/**
 * handlePinboardSave 保存分组草稿。新建私密分组只暂存草稿，口令提交后才会真正建组。
 */
func (a *amberApp) handlePinboardSave(draft amberui.PinboardEditorDraft) {
	a.cancelRulePreview()
	if draft.PinboardID == 0 && draft.Mode == amberui.PinboardModeEncrypted {
		a.openVaultSetup(draft)
		return
	}

	board, rule, err := a.savePinboard(draft)
	if err != nil {
		msg := locales.AppSaveGroupFailed
		switch {
		case errors.Is(err, domain.ErrInvalidRule):
			msg = locales.AppGroupRuleInvalid
		case errors.Is(err, domain.ErrNotFound):
			msg = locales.AppGroupDeletedBeforeSave
		case errors.Is(err, errBoardChanged):
			msg = locales.AppGroupChangedElsewhere
		default:
			log.Printf("amberclipper: 保存分组失败: %v", err)
		}
		// 编辑器在回调前已经收起，重新展开可以保留用户刚填写的内容。
		a.state.PinboardEditor.Open.Set(true)
		a.showText(a.state.PinboardEditor.ValidationError, msg)
		return
	}
	a.batch3.editorBase = domain.Pinboard{}
	a.smartRules.Invalidate()
	a.reloadAllData()

	if draft.PinboardID > 0 {
		msg := locales.AppGroupSaved(board.DisplayName())
		if board.IsSystem && draft.Name != board.Name {
			msg += theme.MetaSeparator + locales.AppSystemGroupNameKept()
		}
		a.state.ShowToast(msg)
		return
	}
	a.state.ShowToast(locales.AppGroupCreated(board.DisplayName()))
	a.assignPendingTo(board.ID)
	if rule != nil && board.AutoApplyEnabled {
		a.backfillPinboard(board, *rule)
	}
}

/**
 * savePinboard 写入普通或智能分组，并返回落库后的分组与生效规则（手动分组为 nil）。
 */
func (a *amberApp) savePinboard(draft amberui.PinboardEditorDraft) (domain.Pinboard, *domain.SmartRuleGroup, error) {
	var board domain.Pinboard
	if draft.PinboardID > 0 {
		cur, err := a.store.Clips().GetPinboard(a.ctx, draft.PinboardID)
		if err != nil {
			return board, nil, err
		}
		board = *cur
		if base := a.batch3.editorBase; base.ID == board.ID && !samePinboardSettings(base, board) {
			// 规则没有可供选择的「另一份」，因此不自动合并：先告知用户，再次保存才视为确认覆盖。
			a.batch3.editorBase = board
			return board, nil, errBoardChanged
		}
	}
	if !board.IsSystem {
		board.Name = draft.Name
	}
	board.ColorToken = draft.AccentKey

	var rule *domain.SmartRuleGroup
	if !board.IsEncrypted {
		board.SmartRuleJSON, board.SmartRuleVersion, board.AutoApplyEnabled = "", 0, false
		if draft.Mode == amberui.PinboardModeSmart {
			parsed, err := ruleFromDraft(draft)
			if err != nil {
				return board, nil, err
			}
			raw, err := smartrule.MarshalRule(parsed)
			if err != nil {
				return board, nil, err
			}
			rule = &parsed
			board.SmartRuleJSON, board.SmartRuleVersion = raw, smartrule.CurrentRuleVersion
			board.AutoApplyEnabled = draft.AutoApplyEnabled
		}
	}
	if board.ID > 0 {
		return board, rule, a.store.Clips().UpdatePinboard(a.ctx, &board)
	}
	return board, rule, a.store.Clips().CreatePinboard(a.ctx, &board)
}

/**
 * backfillPinboard 把新智能分组的规则应用到尚未归组的历史，并提示归入条数。
 */
func (a *amberApp) backfillPinboard(board domain.Pinboard, rule domain.SmartRuleGroup) {
	a.goBackground(func() {
		// 命中数只用于提示文案，失败时按没有更多命中处理。
		matched, _ := a.smartRules.PreviewMatchesFromRepo(a.ctx, rule)
		count, err := a.smartRules.BackfillExisting(a.ctx, board.ID, rule, true)
		if a.ctx.Err() != nil {
			return
		}
		a.postToUI(func() {
			a.reloadAfterBackgroundChange()
			msg := locales.AppGroupBackfilled(int(count), board.DisplayName())
			if matched > count {
				// 内置的链接与代码分组会先收走大部分内容，不说明的话用户会以为规则没有生效。
				msg += theme.MetaSeparator + locales.AppGroupedElsewhereKept()
			}
			if err != nil {
				log.Printf("amberclipper: 智能分组回溯历史失败: %v", err)
				msg += theme.MetaSeparator + locales.AppBackfillPartial()
			}
			a.state.ShowToast(msg)
		})
	})
}

/**
 * deletePinboardKeepItems 删除分组并保留历史。私密分组须先解锁，把全部条目还原为普通历史后才会删除。
 */
func (a *amberApp) deletePinboardKeepItems(id int64) {
	a.cancelRulePreview()
	board, ok := a.pinboardForDelete(id)
	if !ok {
		return
	}
	if board.IsEncrypted && !a.vaultSvc.IsUnlocked(id) {
		a.openVaultUnlock(board, func() { a.deletePinboardKeepItems(id) })
		return
	}
	a.runPinboardDelete(board, locales.AppGroupDeletedKept(board.DisplayName()), func() (string, error) {
		note := ""
		if board.IsEncrypted {
			rows, err := a.store.Vaults().ListAllEncryptedItems(a.ctx, id)
			if err != nil {
				return "", err
			}
			if _, err := a.vaultSvc.ReleaseVault(a.ctx, id); err != nil {
				return "", err
			}
			secrets := 0
			for _, row := range rows {
				if row.IsSecret {
					secrets++
				}
			}
			note = a.rearmedSecretNote(secrets)
		}
		// 条目已经还原为普通历史，退出过程中也要把空分组删完。
		return note, a.store.Clips().DeletePinboard(context.WithoutCancel(a.ctx), id, false, a.clock())
	})
}

/**
 * deletePinboardWithItems 连同记录删除分组：普通分组的记录移入回收站，私密分组的记录永久删除。
 */
func (a *amberApp) deletePinboardWithItems(id int64) {
	a.cancelRulePreview()
	board, ok := a.pinboardForDelete(id)
	if !ok {
		return
	}
	done := locales.AppGroupDeletedTrashed(board.DisplayName())
	if board.IsEncrypted {
		done = locales.AppPrivateGroupErased(board.DisplayName())
	}
	a.runPinboardDelete(board, done, func() (string, error) {
		// 删除前后各锁一次：前者清零密钥，后者作废删除期间恰好完成的解锁。
		a.vaultSvc.Lock(id)
		defer a.vaultSvc.Lock(id)
		return "", a.store.Clips().DeletePinboard(a.ctx, id, true, a.clock())
	})
}

/**
 * rearmedSecretNote 说明离开私密分组的敏感凭证会重新计时销毁，并唤醒销毁调度。
 * 没有敏感凭证或用户关闭了自动销毁时返回空串。
 */
func (a *amberApp) rearmedSecretNote(count int) string {
	at := privacy.CalculateSecretExpiry(a.clock(), a.settingsSvc.Current().SecretTTLSeconds)
	if count == 0 || at == nil {
		return ""
	}
	a.expiry.NotifyNextExpiry(*at)
	return locales.AppSecretsWillExpire(int(a.settingsSvc.Current().SecretTTLSeconds))
}

/**
 * pinboardForDelete 读取待删除的分组，系统分组与已不存在的分组直接提示并返回 false。
 */
func (a *amberApp) pinboardForDelete(id int64) (domain.Pinboard, bool) {
	board, err := a.store.Clips().GetPinboard(a.ctx, id)
	if err != nil {
		a.reloadAllData()
		a.state.ShowToast(locales.AppGroupGone())
		return domain.Pinboard{}, false
	}
	if board.IsSystem {
		a.state.ShowToast(locales.AppSystemGroupUndeletable())
		return domain.Pinboard{}, false
	}
	return *board, true
}

/**
 * runPinboardDelete 在后台执行删除并刷新规则缓存、列表与顺序队列。
 * @param remove 执行删除，返回需要附加在成功提示后的说明。
 */
func (a *amberApp) runPinboardDelete(board domain.Pinboard, doneText string, remove func() (string, error)) {
	a.goBackground(func() {
		a.batch3.moveMu.Lock()
		note, err := remove()
		a.batch3.moveMu.Unlock()
		a.smartRules.Invalidate()
		a.postToUI(func() {
			a.syncVaultBoard(board.ID)
			a.reloadAllData()
			a.refreshQueueSnapshot()
			if err != nil {
				log.Printf("amberclipper: 删除分组失败: %v", err)
				a.state.ShowToast(locales.AppDeleteGroupFailed())
				return
			}
			if note != "" {
				doneText += theme.MetaSeparator + note
			}
			a.state.ShowToast(doneText)
		})
	})
}

/**
 * reloadAfterBackgroundChange 响应后台采集与清理触发的刷新。停留在私密分组时不重新解密列表，
 * 否则持续的剪贴板活动会不断刷新空闲计时，自动锁定永远不会发生。
 */
func (a *amberApp) reloadAfterBackgroundChange() {
	a.reloadPanelMeta()
	if !a.isEncryptedPinboard(a.state.ActivePinboardID.Peek()) {
		a.refreshItems()
	}
	a.refreshTrashData()
}
