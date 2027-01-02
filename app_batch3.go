/**
 * @file app_batch3.go
 * @description 批次 3（P2 智能分组、私密分组、会议录屏保护与可选 OCR 引擎）全链路应用编排：
 * 1. 手动与自动安全模糊合成后统一作用到全部窗口；
 * 2. 智能分组编辑器与结构化规则的双向映射、后台命中预览、保存、删除与存量回溯；
 * 3. 私密分组的创建、解锁、恢复、改口令、内存检索、编辑重加密与跨分组移动；
 * 4. 拦截会把私密内容以明文写回磁盘或把密文当作图片读取的动作；
 * 5. OCR 引擎热切换与由用户主动触发的模型下载。
 *
 * 线程约定：batch3Runtime 中未特别说明的字段只在 UI 线程读写，后台任务一律经 postToUI 交还结果。
 */
package main

import (
	"cmp"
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
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/theme"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/internal/window"
	"github.com/nishiki4love/AmberClipper/locales"
	"github.com/nishiki4love/AmberClipper/modules/macvision"
)

const (
	/** encryptedMediaOriginal 为加密媒体的原图角色名，与 internal/vault 保持一致。 */
	encryptedMediaOriginal = "original"
	/** rulePreviewDebounce 合并连续输入，避免每次按键都扫描整个资料库。 */
	rulePreviewDebounce = 120 * time.Millisecond
)

/**
 * vaultOpKind 区分弹窗中正在进行的密钥操作，放弃时的处理各不相同。
 */
type vaultOpKind int

const (
	vaultOpCreate vaultOpKind = iota
	vaultOpUnlock
	vaultOpRecover
	vaultOpChangePassphrase
)

const (
	vaultOpPending int32 = iota
	vaultOpCommitted
	vaultOpAbandoned
)

/**
 * vaultOperation 记录一次提交时捕获的目标分组。弹窗关闭或切换后该实例即失效，
 * 迟到的结果通过比对实例识别，不会作用到后来打开的分组。
 */
type vaultOperation struct {
	kind    vaultOpKind
	boardID int64
	cancel  context.CancelFunc
	/** outcome 在创建流程里决定「已提交」与「已放弃」谁先发生，两个线程只会有一方成功。 */
	outcome atomic.Int32
}

/**
 * recoveryKeyNotice 为等待用户保存的一次性恢复密钥。
 */
type recoveryKeyNotice struct {
	board domain.Pinboard
	key   string
}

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

// ---------- 1. 会议与录屏自动安全模糊 ----------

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

// ---------- 2. 智能分组编辑、预览与回溯 ----------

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

// ---------- 3. 私密分组：口令弹窗与密钥生命周期 ----------

/**
 * vaultErrorMessage 把私密分组错误转换为可操作的提示，返回的函数每次按当前语言生成文案。
 */
func vaultErrorMessage(err error) func() string {
	switch {
	case errors.Is(err, domain.ErrInvalidPassphrase):
		return locales.AppVaultWrongPassphrase
	case errors.Is(err, domain.ErrRecoveryKeyUsed):
		return locales.AppVaultKeyUsed
	case errors.Is(err, domain.ErrInvalidRecoveryKey):
		return locales.AppVaultWrongKey
	case errors.Is(err, domain.ErrVaultLocked):
		return locales.AppVaultLockedMeanwhile
	case errors.Is(err, domain.ErrNotFound):
		return locales.AppVaultGone
	default:
		log.Printf("amberclipper: 私密分组操作失败: %v", err)
		return locales.AppVaultFailed
	}
}

/**
 * showVaultError 在口令弹窗中展示失败原因，并跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) showVaultError(say func() string) {
	a.state.VaultModal.SetError(say())
	a.followText(a.state.VaultModal.ErrorMessage, say)
}

/**
 * isEncryptedPinboard 按界面持有的分组列表判断是否为私密分组。
 */
func (a *amberApp) isEncryptedPinboard(id int64) bool {
	board, ok := a.findPinboard(id)
	return ok && board.IsEncrypted
}

/**
 * findPinboard 在界面持有的分组列表中按主键查找。
 */
func (a *amberApp) findPinboard(id int64) (domain.Pinboard, bool) {
	boards := a.state.Pinboards.Peek()
	idx := slices.IndexFunc(boards, func(b domain.Pinboard) bool { return b.ID == id })
	if idx < 0 {
		return domain.Pinboard{}, false
	}
	return boards[idx], true
}

/**
 * beginVaultOp 登记一次新的密钥操作并作废上一次。
 */
func (a *amberApp) beginVaultOp(kind vaultOpKind, boardID int64) (*vaultOperation, context.Context) {
	a.abandonVaultOp()
	ctx, cancel := context.WithCancel(a.ctx)
	op := &vaultOperation{kind: kind, boardID: boardID, cancel: cancel}
	a.batch3.vaultOp = op
	return op, ctx
}

/**
 * finishVaultOp 结束一次密钥操作。
 * @returns 该操作仍是弹窗当前操作时返回 true，返回 false 表示弹窗已经关闭或切换。
 */
func (a *amberApp) finishVaultOp(op *vaultOperation) bool {
	if a.batch3.vaultOp != op {
		return false
	}
	a.batch3.vaultOp = nil
	return true
}

/**
 * abandonVaultOp 放弃进行中的密钥操作。创建会被取消并清理半成品分组；解锁与恢复会推进锁定代次，
 * 让迟到的密钥作废。恢复密钥轮换与改口令一旦开始就让它完成，中途打断没有好处。
 */
func (a *amberApp) abandonVaultOp() {
	op := a.batch3.vaultOp
	if op == nil {
		return
	}
	a.batch3.vaultOp = nil
	op.outcome.CompareAndSwap(vaultOpPending, vaultOpAbandoned)
	switch op.kind {
	case vaultOpCreate:
		op.cancel()
	case vaultOpUnlock:
		op.cancel()
		a.vaultSvc.Lock(op.boardID)
	case vaultOpRecover:
		a.vaultSvc.Lock(op.boardID)
	}
}

/**
 * showingRecoveryKey 判断弹窗是否正停在恢复密钥页，此时不能被其他流程覆盖。
 */
func (a *amberApp) showingRecoveryKey() bool {
	m := a.state.VaultModal
	return m.Open.Peek() && m.Mode.Peek() == amberui.VaultModalRecoveryKey
}

/**
 * openVaultSetup 为新建私密分组打开口令设置页，草稿只留在内存。
 */
func (a *amberApp) openVaultSetup(draft amberui.PinboardEditorDraft) {
	if a.showingRecoveryKey() {
		return
	}
	a.abandonVaultOp()
	a.batch3.afterUnlock = nil
	a.batch3.pendingDraft = &draft
	a.state.VaultModal.OpenMode(amberui.VaultModalSetup, draft.Name)
	a.state.VaultModal.Unlocked.Set(false)
}

/**
 * openVaultUnlock 打开指定私密分组的解锁页。
 * @param board 目标私密分组。
 * @param then 解锁成功后继续的原动作，可为空。
 */
func (a *amberApp) openVaultUnlock(board domain.Pinboard, then func()) {
	if a.showingRecoveryKey() {
		return
	}
	a.abandonVaultOp()
	a.batch3.pendingDraft = nil
	a.batch3.afterUnlock = then
	a.state.VaultModal.OpenForPinboard(amberui.VaultModalUnlock, board)
	a.state.VaultModal.Unlocked.Set(false)
}

/**
 * openVaultManager 响应设置页的私密分组入口：还没有私密分组时引导新建，否则打开管理或解锁页。
 */
func (a *amberApp) openVaultManager() {
	if a.showingRecoveryKey() {
		return
	}
	boards := slices.DeleteFunc(slices.Clone(a.state.Pinboards.Peek()), func(b domain.Pinboard) bool { return !b.IsEncrypted })
	if len(boards) == 0 {
		// 分组编辑器只挂在主面板上，从独立设置窗进入时需要先呼出主面板。
		a.mu.Lock()
		panel := a.panelCtrl
		a.mu.Unlock()
		if panel != nil && !panel.IsVisible() {
			panel.Show()
		}
		a.state.CloseSettings()
		// 从设置新建与卡片归类无关，丢弃可能残留的待归入记录。
		a.state.TakePendingAssign()
		a.state.PinboardEditor.OpenSpec(amberui.PinboardEditorSpec{Mode: amberui.PinboardModeEncrypted})
		return
	}
	target := boards[0]
	for _, b := range boards {
		if b.ID == a.state.ActivePinboardID.Peek() {
			target = b
			break
		}
		if a.vaultSvc.IsUnlocked(b.ID) && !a.vaultSvc.IsUnlocked(target.ID) {
			target = b
		}
	}
	if !a.vaultSvc.IsUnlocked(target.ID) {
		a.openVaultUnlock(target, nil)
		return
	}
	a.openVaultManagePage(target)
}

/**
 * openVaultManagePage 打开指定私密分组的管理页，锁定状态以服务当前状态为准。
 */
func (a *amberApp) openVaultManagePage(board domain.Pinboard) {
	a.abandonVaultOp()
	a.batch3.pendingDraft, a.batch3.afterUnlock = nil, nil
	a.state.VaultModal.OpenForPinboard(amberui.VaultModalManage, board)
	a.state.VaultModal.Unlocked.Set(a.vaultSvc.IsUnlocked(board.ID))
}

/**
 * relockWhilePanelHidden 在主面板不可见时立即锁定「隐藏即锁」的分组，可在任意线程调用。
 * 独立设置窗可以在主面板隐藏期间完成解锁、改口令与恢复，此后不会再有隐藏事件，
 * 巡检又不处理没有空闲期限的会话，不在这里锁定的话密钥会一直留在内存。
 */
func (a *amberApp) relockWhilePanelHidden() {
	a.mu.Lock()
	panel := a.panelCtrl
	a.mu.Unlock()
	if panel != nil && !panel.IsVisible() {
		a.vaultSvc.LockHideOnPanelSessions()
	}
}

/**
 * handleVaultModalClosed 在弹窗关闭或取消时放弃进行中的操作、未落库的草稿与待继续的动作。
 */
func (a *amberApp) handleVaultModalClosed() {
	a.abandonVaultOp()
	// 取消口令即放弃「新建分组并归入」，否则这些记录会在下次建组时被误移入。
	a.state.TakePendingAssign()
	a.batch3.pendingDraft, a.batch3.afterUnlock = nil, nil
}

/**
 * handleCreateVault 提交首次口令：此时才建立分组并派生密钥，失败或取消都会删除半成品分组。
 */
func (a *amberApp) handleCreateVault(passphrase string) {
	if a.batch3.pendingDraft == nil {
		a.showVaultError(locales.AppVaultCreateAgain)
		return
	}
	draft := *a.batch3.pendingDraft
	seconds := a.settingsSvc.Current().VaultAutoLockSeconds
	op, ctx := a.beginVaultOp(vaultOpCreate, 0)
	pass := []byte(passphrase)
	a.goBackground(func() {
		defer op.cancel()
		defer vault.ZeroBytes(pass)
		board, key, err := a.createPrivatePinboard(ctx, draft, pass, seconds)
		if err == nil && (!op.outcome.CompareAndSwap(vaultOpPending, vaultOpCommitted) || a.ctx.Err() != nil) {
			a.vaultSvc.Lock(board.ID)
			a.removeUnfinishedPinboard(ctx, board.ID)
			err = context.Canceled
		}
		a.relockWhilePanelHidden()
		a.smartRules.Invalidate()
		a.postToUI(func() {
			current := a.finishVaultOp(op)
			if err != nil {
				a.reloadPanelMeta()
				if current {
					a.showVaultError(vaultErrorMessage(err))
				}
				return
			}
			if current {
				a.batch3.pendingDraft = nil
			}
			a.reloadPanelMeta()
			a.syncVaultBoard(board.ID)
			a.presentRecoveryKey(board, key)
			a.state.SelectPinboard(board.ID)
			a.assignPendingTo(board.ID)
		})
	})
}

/**
 * createPrivatePinboard 建立分组并立即创建加密库，加密库创建失败时删除该分组。
 */
func (a *amberApp) createPrivatePinboard(
	ctx context.Context, draft amberui.PinboardEditorDraft, pass []byte, autoLockSeconds int,
) (domain.Pinboard, string, error) {
	board := domain.Pinboard{Name: draft.Name, ColorToken: draft.AccentKey}
	// 取消恰好落在提交瞬间时会得到错误而分组已经写入，这一步不响应取消，交给后面统一清理。
	if err := a.store.Clips().CreatePinboard(context.WithoutCancel(ctx), &board); err != nil {
		return board, "", err
	}
	_, key, err := a.vaultSvc.CreateVault(ctx, board.ID, pass, autoLockSeconds)
	if err != nil {
		a.removeUnfinishedPinboard(ctx, board.ID)
		return board, "", err
	}
	board.IsEncrypted = true
	return board, key, nil
}

/**
 * removeUnfinishedPinboard 删除未完成创建的分组，请求已取消时同样执行。
 */
func (a *amberApp) removeUnfinishedPinboard(ctx context.Context, id int64) {
	if err := a.store.Clips().DeletePinboard(context.WithoutCancel(ctx), id, true, a.clock()); err != nil {
		log.Printf("amberclipper: 清理未完成的私密分组失败: %v", err)
	}
}

/**
 * handleVaultUnlock 在后台校验口令并解锁提交时捕获的分组，成功后继续原动作。
 */
func (a *amberApp) handleVaultUnlock(passphrase string) {
	boardID := a.state.VaultModal.PinboardID.Peek()
	op, ctx := a.beginVaultOp(vaultOpUnlock, boardID)
	pass := []byte(passphrase)
	a.goBackground(func() {
		defer op.cancel()
		defer vault.ZeroBytes(pass)
		err := a.vaultSvc.Unlock(ctx, boardID, pass)
		a.relockWhilePanelHidden()
		a.postToUI(func() {
			if !a.finishVaultOp(op) {
				return
			}
			if err != nil {
				a.showVaultError(vaultErrorMessage(err))
				return
			}
			next := a.batch3.afterUnlock
			a.state.VaultModal.Close()
			a.syncVaultBoard(boardID)
			if board, ok := a.findPinboard(boardID); ok && !a.vaultSvc.IsUnlocked(boardID) {
				// 口令正确但分组已按「隐藏即锁」重新锁定。管理页不读取私密内容，仍可在这里改口令。
				a.openVaultManagePage(board)
				a.showText(a.state.VaultModal.ToastMessage, locales.AppVaultRightButLocked)
				return
			}
			if next != nil {
				next()
			}
		})
	})
}

/**
 * handleVaultRecover 使用一次性恢复密钥重置口令。轮换提交后旧密钥即作废，
 * 因此即使弹窗已经关闭也必须把新密钥交给用户。
 */
func (a *amberApp) handleVaultRecover(recoveryKey, newPassphrase string) {
	boardID := a.state.VaultModal.PinboardID.Peek()
	board, _ := a.findPinboard(boardID)
	op, _ := a.beginVaultOp(vaultOpRecover, boardID)
	pass := []byte(newPassphrase)
	a.goBackground(func() {
		defer op.cancel()
		defer vault.ZeroBytes(pass)
		nextKey, err := a.vaultSvc.RecoverWithKey(a.ctx, boardID, recoveryKey, pass)
		a.relockWhilePanelHidden()
		a.postToUI(func() {
			current := a.finishVaultOp(op)
			if err != nil {
				if current {
					a.showVaultError(vaultErrorMessage(err))
				}
				return
			}
			a.syncVaultBoard(boardID)
			a.presentRecoveryKey(board, nextKey)
		})
	})
}

/**
 * handleVaultChangePassphrase 在后台修改口令，完成后留在管理页并提示结果。
 */
func (a *amberApp) handleVaultChangePassphrase(oldPassphrase, newPassphrase string) {
	boardID := a.state.VaultModal.PinboardID.Peek()
	op, _ := a.beginVaultOp(vaultOpChangePassphrase, boardID)
	oldPass, newPass := []byte(oldPassphrase), []byte(newPassphrase)
	a.goBackground(func() {
		defer op.cancel()
		defer vault.ZeroBytes(oldPass)
		defer vault.ZeroBytes(newPass)
		err := a.vaultSvc.ChangePassphrase(a.ctx, boardID, oldPass, newPass)
		a.relockWhilePanelHidden()
		a.postToUI(func() {
			current := a.finishVaultOp(op)
			switch {
			case err == nil && current:
				a.state.VaultModal.SetBusy(false, "")
				a.showText(a.state.VaultModal.ToastMessage, locales.AppVaultPassphraseChanged)
			case err == nil:
				a.state.ShowToast(locales.AppVaultPassphraseChangedToast())
			case current:
				a.showVaultError(vaultErrorMessage(err))
			default:
				a.state.ShowToast(locales.AppVaultPassphraseNotChanged(vaultErrorMessage(err)()))
			}
		})
	})
}

/**
 * presentRecoveryKey 展示一次性恢复密钥。已有另一枚密钥等待保存时排队，不会互相覆盖。
 */
func (a *amberApp) presentRecoveryKey(board domain.Pinboard, key string) {
	if a.showingRecoveryKey() {
		a.batch3.recoveryKeys = append(a.batch3.recoveryKeys, recoveryKeyNotice{board: board, key: key})
		return
	}
	a.abandonVaultOp()
	m := a.state.VaultModal
	m.OpenForPinboard(amberui.VaultModalRecoveryKey, board)
	m.Unlocked.Set(a.vaultSvc.IsUnlocked(board.ID))
	m.ShowRecoveryKey(key)
}

/**
 * handleRecoveryKeySaved 在用户确认保存后展示下一枚待保存的密钥，或继续恢复之前的原动作。
 */
func (a *amberApp) handleRecoveryKeySaved() {
	if len(a.batch3.recoveryKeys) > 0 {
		next := a.batch3.recoveryKeys[0]
		a.batch3.recoveryKeys = slices.Delete(a.batch3.recoveryKeys, 0, 1)
		a.presentRecoveryKey(next.board, next.key)
		return
	}
	next := a.batch3.afterUnlock
	a.batch3.afterUnlock = nil
	if next != nil {
		next()
	}
}

/**
 * handleCopyRecoveryKey 把恢复密钥写入剪贴板，并登记为自身写入以免进入历史。
 */
func (a *amberApp) handleCopyRecoveryKey(key string) {
	if err := a.writeTextWithSelfWrite(key, true); err != nil {
		a.showText(a.state.VaultModal.ToastMessage, locales.AppCopyRecoveryKeyFailed)
		return
	}
	a.showText(a.state.VaultModal.ToastMessage, locales.AppRecoveryKeyCopied)
}

/**
 * handleVaultLockNow 锁定管理页对应的分组，没有指定分组时锁定全部。
 */
func (a *amberApp) handleVaultLockNow() {
	if id := a.state.VaultModal.PinboardID.Peek(); id > 0 {
		a.vaultSvc.Lock(id)
		return
	}
	a.vaultSvc.LockAll()
}

/**
 * lockAllVaults 立即锁定全部私密分组。
 */
func (a *amberApp) lockAllVaults() {
	a.vaultSvc.LockAll()
	a.state.ShowToast(locales.AppVaultsLocked())
}

/**
 * applyVaultAutoLock 把当前自动锁定档位写入全部已有私密分组。
 */
func (a *amberApp) applyVaultAutoLock() {
	a.goBackground(func() {
		a.batch3.autoLockMu.Lock()
		defer a.batch3.autoLockMu.Unlock()
		// 在锁内读取设置，连续切换时后执行的任务一定写入最终档位。
		seconds := a.settingsSvc.Current().VaultAutoLockSeconds
		boards, err := a.store.Clips().ListPinboards(a.ctx)
		for _, board := range boards {
			if board.IsEncrypted {
				err = errors.Join(err, a.vaultSvc.UpdateAutoLockSeconds(a.ctx, board.ID, seconds))
			}
		}
		if a.ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("amberclipper: 更新自动锁定时间失败: %v", err)
			a.postToUI(func() { a.state.ShowToast(locales.AppAutoLockNotUpdated()) })
		}
		a.relockWhilePanelHidden()
	})
}

/**
 * syncVaultBoard 在 UI 线程按私密分组的实际状态更新界面。通知可能乱序到达，因此以服务当前状态为准。
 * 锁定时清除该分组在列表、速览、缩略图缓存与看图窗里的全部明文。
 */
func (a *amberApp) syncVaultBoard(id int64) {
	unlocked := a.vaultSvc.IsUnlocked(id)
	if unlocked {
		if !a.state.UnlockedPinboards.Peek()[id] {
			a.state.SetPinboardUnlocked(id, true)
		}
		if a.state.ActivePinboardID.Peek() == id {
			a.refreshItems()
		}
	} else {
		a.state.SetPinboardUnlocked(id, false)
		a.mu.Lock()
		viewer := a.viewerState
		a.mu.Unlock()
		if viewer != nil {
			viewer.ClearEncrypted(id)
		}
	}
	if a.state.VaultModal.PinboardID.Peek() == id {
		a.state.VaultModal.Unlocked.Set(unlocked)
	}
}

// ---------- 4. 私密内容读取、编辑与外泄拦截 ----------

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

/**
 * searchPrivateItems 在内存里检索已解锁分组，并应用与普通历史一致的筛选、排序与分页。
 * @returns 结果页，以及是否可以写入列表；分组已锁定时清空列表并返回 false。
 */
func (a *amberApp) searchPrivateItems(boardID int64, query domain.SearchQuery) (domain.SearchResult, bool) {
	items, err := a.vaultSvc.SearchUnlocked(a.ctx, boardID, query.Keyword)
	if err != nil {
		if a.state.UnlockedPinboards.Peek()[boardID] && errors.Is(err, domain.ErrVaultLocked) {
			a.state.SetPinboardUnlocked(boardID, false)
		}
		a.state.SetItems(nil, 0)
		if !errors.Is(err, domain.ErrVaultLocked) {
			log.Printf("amberclipper: 读取私密分组失败: %v", err)
			a.state.ShowToast(locales.AppReadVaultFailed())
		}
		return domain.SearchResult{}, false
	}
	// 解锁通知可能还在 UI 队列里，先更新状态，否则列表会被当作锁定态清空。
	if !a.state.UnlockedPinboards.Peek()[boardID] {
		a.state.SetPinboardUnlocked(boardID, true)
	}
	return pagePrivateItems(items, query, a.clock()), true
}

/**
 * pagePrivateItems 对解密后的条目应用类型、时间与来源筛选，按置顶和最近复制时间排序后分页。
 */
func pagePrivateItems(items []domain.ClipItem, query domain.SearchQuery, now time.Time) domain.SearchResult {
	var since time.Time
	switch query.TimeRange {
	case domain.TimeRangeToday:
		local := now.In(time.Local)
		since = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
	case domain.TimeRangeLast7Days:
		since = now.Add(-7 * 24 * time.Hour)
	case domain.TimeRangeLast30Days:
		since = now.Add(-30 * 24 * time.Hour)
	}
	source := strings.TrimSpace(query.SourceApp)

	matched := slices.DeleteFunc(slices.Clone(items), func(it domain.ClipItem) bool {
		return (len(query.ContentTypes) > 0 && !slices.Contains(query.ContentTypes, it.ContentType)) ||
			(!since.IsZero() && it.LastCopiedAt.Before(since)) ||
			(source != "" && it.SourceApp != source && it.SourceBundleID != source)
	})
	slices.SortStableFunc(matched, func(x, y domain.ClipItem) int {
		if x.IsPinned != y.IsPinned {
			if x.IsPinned {
				return -1
			}
			return 1
		}
		return cmp.Or(y.LastCopiedAt.Compare(x.LastCopiedAt), cmp.Compare(y.ID, x.ID))
	})

	total := len(matched)
	start := min(max(query.Offset, 0), total)
	end := min(start+max(query.Limit, 0), total)
	return domain.SearchResult{Items: matched[start:end], Total: total, HasMore: end < total}
}

/**
 * loadEncryptedMedia 解密私密条目的图片并只在内存中返回，供缩略图与看图窗在后台线程调用。
 * @param item 私密条目。
 * @param role 媒体角色，"thumb" 或 "original"。
 */
func (a *amberApp) loadEncryptedMedia(item domain.ClipItem, role string) ([]byte, error) {
	path := item.MediaThumbPath
	if role == encryptedMediaOriginal {
		path = item.MediaOriginalPath
	}
	if item.PinboardID == nil || strings.TrimSpace(path) == "" {
		return nil, domain.ErrNotFound
	}
	return a.vaultSvc.DecryptMediaFile(a.ctx, *item.PinboardID, item.ID, role, path)
}

/**
 * requirePrivateUnlocked 确认条目所在的私密分组仍然解锁并记录一次活跃，普通条目直接放行。
 * 界面里的明文可能早于系统睡眠，空闲已经到期时会在这里锁定并拒绝使用。
 */
func (a *amberApp) requirePrivateUnlocked(item domain.ClipItem) bool {
	if !item.IsEncrypted {
		return true
	}
	if item.PinboardID == nil || !a.vaultSvc.TouchActivity(*item.PinboardID) {
		// 因到期而锁定时，界面清理会一并撤下提示，排在它之后显示才看得到。
		a.postToUI(func() { a.state.ShowToast(locales.AppUnlockFirst()) })
		return false
	}
	return true
}

/**
 * preparePrivatePaste 在粘贴私密条目前解密图片原图，调用前须先经过 requirePrivateUnlocked。
 * @returns 图片明文（非图片条目为 nil），以及是否可以继续粘贴。
 */
func (a *amberApp) preparePrivatePaste(item domain.ClipItem) ([]byte, bool) {
	if item.ContentType != domain.ContentTypeImage {
		return nil, true
	}
	png, err := a.loadEncryptedMedia(item, encryptedMediaOriginal)
	if err != nil {
		log.Printf("amberclipper: 解密私密图片失败: %v", err)
		a.state.ShowToast(locales.AppPrivateImageUnreadable())
		return nil, false
	}
	return png, true
}

/**
 * saveEncryptedEdit 把速览中编辑过的私密条目重新加密后保存，全程不经过普通更新接口。
 */
func (a *amberApp) saveEncryptedEdit(item domain.ClipItem, title, content string) {
	if item.PinboardID == nil {
		return
	}
	boardID := *item.PinboardID
	edited := item
	edited.Title = title
	edited.ContentText = content
	if item.ContentType != domain.ContentTypeImage {
		edited.CharCount = len([]rune(content))
		edited.ByteSize = int64(len(content))
	}
	a.goBackground(func() {
		a.batch3.moveMu.Lock()
		err := a.vaultSvc.EncryptClipItem(a.ctx, boardID, &edited)
		a.batch3.moveMu.Unlock()
		if errors.Is(err, domain.ErrPlaintextResidue) {
			a.batch3.residuePending.Store(true)
			_ = a.residuePendingRetry(context.WithoutCancel(a.ctx))
			err = nil
		}
		a.postToUI(func() {
			if a.state.ActivePinboardID.Peek() == boardID {
				a.refreshItems()
			}
			if err != nil {
				a.state.ShowToast(locales.AppEditNotSaved(vaultErrorMessage(err)()))
				return
			}
			a.state.ShowToast(locales.AppEditEncryptedSaved())
		})
	})
}

/**
 * isPrivateItem 判断条目中是否有私密内容。除快照标记外还会核对数据库，
 * 因为看图窗、多选与贴图持有的旧副本可能早于条目移入私密分组。可在任意线程调用。
 */
func (a *amberApp) isPrivateItem(items ...domain.ClipItem) bool {
	return slices.ContainsFunc(items, func(it domain.ClipItem) bool {
		if it.IsEncrypted {
			return true
		}
		if it.ID <= 0 {
			return false
		}
		row, err := a.store.Clips().GetByID(a.ctx, it.ID)
		return err == nil && row.IsEncrypted
	})
}

/**
 * blockPrivateItems 拦截会读取磁盘媒体或产生明文副本的动作，命中时提示并返回 true。须在 UI 线程调用。
 */
func (a *amberApp) blockPrivateItems(items ...domain.ClipItem) bool {
	if !a.isPrivateItem(items...) {
		return false
	}
	a.state.ShowToast(locales.AppPrivateItemBlocked())
	return true
}

// ---------- 5. 条目归组与跨私密分组移动 ----------

/**
 * moveOutcome 汇总一次归组的结果。
 */
type moveOutcome struct {
	/** moved 为成功移动的条目主键。 */
	moved []int64
	/** missing 为移动前已被删除的条目数。 */
	missing int
	/** disarmed 为取消了销毁倒计时的敏感凭证数。 */
	disarmed int
	/** rearmed 为离开私密分组的敏感凭证数，它们会重新计时销毁。 */
	rearmed int
	/** plainCopies 为移入后仍以明文保存在历史或回收站中的同内容记录数。 */
	plainCopies int
	/** privacyChanged 表示有条目进入或离开私密分组，界面里的旧副本需要丢弃。 */
	privacyChanged bool
	/** plainMedia 为移入私密分组前使用的明文媒体路径，用于清除位图缓存。 */
	plainMedia []string
	err        error
}

/**
 * handleAssignPinboard 把条目归入分组，boardID 为 0 表示移出分组。
 * 目标或来源私密分组未解锁时先弹出解锁窗，解锁成功后重新执行本次动作；实际移动在后台完成。
 */
func (a *amberApp) handleAssignPinboard(items []domain.ClipItem, boardID int64) {
	if len(items) == 0 {
		return
	}
	var target domain.Pinboard
	if boardID > 0 {
		var ok bool
		if target, ok = a.findPinboard(boardID); !ok {
			a.state.ShowToast(locales.AppTargetGroupGone())
			return
		}
	}
	if locked, ok := a.lockedBoardForMove(items, target); ok {
		a.openVaultUnlock(locked, func() { a.handleAssignPinboard(items, boardID) })
		return
	}

	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	a.goBackground(func() {
		a.batch3.moveMu.Lock()
		out := a.moveItems(ids, target)
		a.batch3.moveMu.Unlock()
		if out.err != nil && a.ctx.Err() == nil {
			log.Printf("amberclipper: 归组未全部完成: %v", out.err)
		}
		a.postToUI(func() { a.applyMoveOutcome(out, target) })
	})
}

/**
 * lockedBoardForMove 返回本次移动涉及的第一个未解锁私密分组。
 */
func (a *amberApp) lockedBoardForMove(items []domain.ClipItem, target domain.Pinboard) (domain.Pinboard, bool) {
	if target.IsEncrypted && !a.vaultSvc.IsUnlocked(target.ID) {
		return target, true
	}
	for _, it := range items {
		if !it.IsEncrypted || it.PinboardID == nil || a.vaultSvc.IsUnlocked(*it.PinboardID) {
			continue
		}
		if source, ok := a.findPinboard(*it.PinboardID); ok {
			return source, true
		}
	}
	return domain.Pinboard{}, false
}

/**
 * moveItems 读取最新数据行并逐类移动。界面快照可能已经过期，移动只认主键。
 */
func (a *amberApp) moveItems(ids []int64, target domain.Pinboard) moveOutcome {
	var out moveOutcome
	rows := make([]*domain.ClipItem, 0, len(ids))
	for _, id := range ids {
		row, err := a.store.Clips().GetByID(a.ctx, id)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			out.missing++
		case err != nil:
			out.err = err
			return out
		default:
			rows = append(rows, row)
		}
	}
	if target.IsEncrypted {
		a.moveIntoVault(rows, target.ID, &out)
		return out
	}

	var targetID *int64
	if target.ID > 0 {
		targetID = &target.ID
	}
	for _, row := range rows {
		var err error
		if row.IsEncrypted && row.PinboardID != nil {
			out.privacyChanged = true
			err = a.vaultSvc.DecryptItemToPlain(a.ctx, *row.PinboardID, row.ID, targetID)
		} else {
			err = a.store.Clips().AssignPinboard(a.ctx, row.ID, targetID)
		}
		switch {
		case err == nil:
			out.moved = append(out.moved, row.ID)
			if row.IsEncrypted && row.IsSecret {
				out.rearmed++
			}
		case errors.Is(err, domain.ErrNotFound):
			out.missing++
		default:
			out.err = errors.Join(out.err, err)
			if errors.Is(err, domain.ErrVaultLocked) || a.ctx.Err() != nil {
				return out
			}
		}
	}
	return out
}

/**
 * moveIntoVault 把条目加密移入私密分组。来自另一个私密分组的条目由加密服务在同一事务内解密并换用新密钥，
 * 任何一步失败时原条目保持原样。敏感凭证进入私密分组后由口令保护，同时取消定时销毁，否则会被按期删除。
 */
func (a *amberApp) moveIntoVault(rows []*domain.ClipItem, boardID int64, out *moveOutcome) {
	pending := slices.DeleteFunc(rows, func(row *domain.ClipItem) bool {
		return row.IsEncrypted && row.PinboardID != nil && *row.PinboardID == boardID
	})
	out.privacyChanged = len(pending) > 0
	type source struct {
		armed bool
		media []string
		hash  string
	}
	sources := make(map[int64]source, len(pending))
	for _, row := range pending {
		src := source{armed: row.IsSecret && row.ExpiresAt != nil}
		if !row.IsEncrypted {
			src.media = []string{row.MediaOriginalPath, row.MediaThumbPath}
			src.hash = row.ContentHash
		}
		sources[row.ID] = src
		row.ExpiresAt = nil
	}

	var hashes []string
	for len(pending) > 0 {
		done, err := a.vaultSvc.EncryptClipItems(a.ctx, boardID, pending)
		for _, row := range pending[:done] {
			out.moved = append(out.moved, row.ID)
			out.plainMedia = append(out.plainMedia, sources[row.ID].media...)
			if sources[row.ID].armed {
				out.disarmed++
			}
			if hash := sources[row.ID].hash; hash != "" {
				hashes = append(hashes, hash)
			}
		}
		pending = pending[done:]
		if errors.Is(err, domain.ErrPlaintextResidue) {
			a.batch3.residuePending.Store(true)
		}
		if len(pending) == 0 {
			break
		}
		if !errors.Is(err, domain.ErrNotFound) {
			out.err = cmp.Or(err, domain.ErrInvalidArgument)
			break
		}
		// 条目在排队期间被删除，跳过它继续处理剩余条目。
		out.missing++
		pending = pending[1:]
	}
	_ = a.residuePendingRetry(context.WithoutCancel(a.ctx))
	copies, err := a.store.Vaults().CountPlainCopies(context.WithoutCancel(a.ctx), hashes)
	if err != nil {
		log.Printf("amberclipper: 统计同内容明文记录失败: %v", err)
	}
	out.plainCopies = copies
}

/**
 * residuePendingRetry 在存在未完成的明文残留清理时重试一次。只剩离线的旧资料库时视为完成：
 * 待办由存储层登记，接回磁盘后补做，退出时再试也清理不到。
 */
func (a *amberApp) residuePendingRetry(ctx context.Context) error {
	if !a.batch3.residuePending.Load() {
		return nil
	}
	err := a.vaultSvc.PurgePlaintextResidue(ctx)
	waiting := storage.OnlyRetiredOffline(err)
	if err != nil && !waiting {
		return err
	}
	a.batch3.residuePending.Store(false)
	a.batch3.retiredWaiting.Store(waiting)
	return nil
}

/**
 * applyMoveOutcome 在 UI 线程丢弃旧副本、刷新列表与队列，并说明本次移动的结果。
 */
func (a *amberApp) applyMoveOutcome(out moveOutcome, target domain.Pinboard) {
	if out.privacyChanged && len(out.moved) > 0 {
		a.state.ForgetItems(out.moved)
		amberui.EvictThumbnails(out.plainMedia...)
		a.releaseItemWindows(out.moved)
		a.refreshQueueSnapshot()
		// 极速列表窗口复用内容，已转为私密的记录不能留在上一次的列表里。
		a.cursorList.Hide()
		a.cursorListState.Load(nil)
	}
	// 私密记录不支持专属热键，reloadAllData 会解除绑定，这里先记下以便说明。
	unbound := target.IsEncrypted && slices.ContainsFunc(a.boundClips, func(it domain.ClipItem) bool { return slices.Contains(out.moved, it.ID) })
	a.reloadAllData()

	var parts []string
	switch {
	case len(out.moved) > 1:
		if target.ID > 0 {
			parts = append(parts, locales.AppItemsGrouped(len(out.moved), target.DisplayName()))
		} else {
			parts = append(parts, locales.AppItemsUngrouped(len(out.moved)))
		}
	case len(out.moved) == 1:
		if target.ID > 0 {
			parts = append(parts, locales.AppItemGrouped(target.DisplayName()))
		} else {
			parts = append(parts, locales.AppItemUngrouped())
		}
	case out.err == nil && out.missing == 0:
		parts = append(parts, locales.AppAlreadyGrouped())
	}
	if out.disarmed > 0 {
		parts = append(parts, locales.AppSecretsKept())
	}
	if note := a.rearmedSecretNote(out.rearmed); note != "" {
		parts = append(parts, note)
	}
	if out.plainCopies > 0 {
		parts = append(parts, locales.AppPlainCopiesLeft(int(out.plainCopies)))
	}
	if unbound {
		parts = append(parts, locales.ManageShortcutUnbound())
	}
	if target.IsEncrypted && a.hasPinnedItem(out.moved) {
		parts = append(parts, locales.AppPinStillShown())
	}
	if out.missing > 0 {
		parts = append(parts, locales.AppItemsMissing(out.missing))
	}
	if a.batch3.residuePending.Load() && target.IsEncrypted {
		parts = append(parts, locales.AppResidueLeft())
	} else if a.batch3.retiredWaiting.Load() && target.IsEncrypted && len(out.moved) > 0 {
		parts = append(parts, locales.AppRetiredLibraryOffline())
	}
	if out.err != nil {
		reason := locales.AppRestNotMoved()
		if errors.Is(out.err, domain.ErrVaultLocked) {
			reason = locales.AppRestNotMovedLocked()
		}
		parts = append(parts, reason)
	}
	a.state.ShowToast(strings.Join(parts, theme.MetaSeparator))
}

/**
 * hasPinnedItem 判断是否有条目仍以桌面贴图形式展示。
 */
func (a *amberApp) hasPinnedItem(ids []int64) bool {
	return slices.ContainsFunc(a.pinMgr.ListPins(), func(info domain.PinWindowInfo) bool {
		return slices.Contains(ids, info.ClipItemID)
	})
}

/**
 * releaseItemWindows 关闭或清空仍持有指定条目旧副本的看图窗、标注窗、文本工坊与 OCR 浮窗。
 */
func (a *amberApp) releaseItemWindows(ids []int64) {
	a.mu.Lock()
	viewer := a.viewerState
	workshop := a.workshopState
	ocrState := a.ocrState
	ocrHeld := ocrState != nil && slices.Contains(ids, a.ocrItemID)
	if ocrHeld {
		a.ocrItemID = 0
	}
	editorHeld := a.editorWin != nil && slices.Contains(ids, a.editorItemID)
	a.mu.Unlock()

	if viewer != nil {
		items := viewer.Items.Peek()
		kept := slices.DeleteFunc(slices.Clone(items), func(it domain.ClipItem) bool { return slices.Contains(ids, it.ID) })
		if len(kept) != len(items) {
			viewer.SetItems(kept, 0)
			if len(kept) == 0 {
				a.hideImageViewerWindow()
			}
		}
	}
	if editorHeld {
		a.closeImageEditorWindow()
	}
	if workshop != nil && slices.Contains(ids, workshop.SourceItemID.Peek()) {
		workshop.LoadText("", 0)
		a.hideTextWorkshopWindow()
	}
	if ocrHeld {
		a.ocrReqSeq.Add(1)
		ocrState.SetAnalysis(ocr.AnalysisResult{})
		a.hideOCRWindow()
	}
}

/**
 * refreshQueueSnapshot 在条目加密或删除后刷新顺序队列；队列因此变空时收起胶囊，否则保持用户当前的显隐选择。
 */
func (a *amberApp) refreshQueueSnapshot() {
	snap, err := a.queueSvc.Snapshot(a.ctx)
	if err != nil {
		return
	}
	a.applyQueueSnapshotOnUI(snap, snap.Count == 0)
}

// ---------- 6. OCR 引擎与模型管理 ----------

/**
 * ocrFallbackNotice 返回最近一次识别从增强引擎回退的原因，未选择增强引擎时为空。
 */
func (a *amberApp) ocrFallbackNotice() string {
	if a.ocrRouter.ActiveEngine() != ocr.EngineLocalONNX {
		return ""
	}
	return a.ocrRouter.LastFallbackReason()
}

/**
 * syncOCRModelCard 在 UI 线程把当前模型的清单信息与安装状态写入设置页。
 */
func (a *amberApp) syncOCRModelCard() {
	st, ok := a.modelMgr.Status(a.settingsSvc.Current().OCRModelID)
	if !ok {
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelUnavailable, 0, "")
		return
	}
	a.state.Batch3.SetOCRModelInfo(ocrModelInfo(st.Spec))

	// 下载中的阶段与进度由下载任务写入。
	if a.batch3.modelCancel != nil {
		return
	}
	switch {
	case st.State == ocr.ModelStateReady:
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelReady, 1, "")
	case !st.Spec.SourceConfigured():
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelUnavailable, 0, "")
	case st.State == ocr.ModelStateError:
		a.showModelError(locales.AppModelFileInvalid)
	default:
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelNotInstalled, 0, "")
	}
}

/**
 * ocrModelInfo 以当前语言生成模型卡片的清单信息。
 */
func ocrModelInfo(spec ocr.ModelSpec) amberui.OCRModelCardInfo {
	info := amberui.OCRModelCardInfo{
		ModelID:     spec.ID,
		Name:        spec.Name,
		Description: spec.Description,
		SizeLabel:   "ONNX",
		SHA256Short: locales.AppModelSourceMissing(),
	}
	if spec.SizeBytes > 0 {
		info.SizeLabel = fmt.Sprintf("%.1f MB", float64(spec.SizeBytes)/1e6)
	}
	if digest := spec.SHA256; spec.SourceConfigured() && len(digest) > 10 {
		info.SHA256Short = digest[:6] + "…" + digest[len(digest)-4:]
	}
	return info
}

/**
 * syncOCRModelInfo 只重写卡片的清单信息，不触碰下载阶段与进度，供语言切换使用。
 */
func (a *amberApp) syncOCRModelInfo() {
	if st, ok := a.modelMgr.Status(a.settingsSvc.Current().OCRModelID); ok {
		a.state.Batch3.SetOCRModelInfo(ocrModelInfo(st.Spec))
	}
}

/**
 * showModelError 把模型卡片切换为失败状态并说明原因，原因跟随语言切换。须在界面线程调用。
 */
func (a *amberApp) showModelError(say func() string) {
	a.state.Batch3.SetOCRModelProgress(amberui.OCRModelFailed, 0, say())
	a.followText(a.state.Batch3.OCRModelError, say)
}

/**
 * startModelDownload 响应用户点击下载，是整个应用里唯一会为模型发起网络请求的入口。
 * 发布源未配置时只更新界面，不发出请求。
 */
func (a *amberApp) startModelDownload(modelID string) {
	if a.batch3.modelCancel != nil {
		a.state.ShowToast(locales.AppModelStillEnding())
		return
	}
	st, ok := a.modelMgr.Status(modelID)
	if !ok || !st.Spec.SourceConfigured() {
		a.state.Batch3.SetOCRModelProgress(amberui.OCRModelUnavailable, 0, "")
		a.state.ShowToast(locales.AppModelSourceUnavailable())
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	done := make(chan struct{})
	a.batch3.modelCancel, a.batch3.modelDone = cancel, done
	a.state.Batch3.SetOCRModelProgress(amberui.OCRModelDownloading, 0, "")
	a.goBackground(func() {
		defer close(done)
		defer cancel()
		_, err := a.modelMgr.Download(ctx, modelID, func(p ocr.ModelProgress) {
			phase := amberui.OCRModelDownloading
			if p.State == ocr.ModelStateVerifying {
				phase = amberui.OCRModelVerifying
			} else if p.State != ocr.ModelStateDownloading {
				return
			}
			a.postToUI(func() {
				if ctx.Err() == nil {
					a.state.Batch3.SetOCRModelProgress(phase, p.Percent/100, "")
				}
			})
		})
		a.postToUI(func() {
			a.batch3.modelCancel = nil
			a.syncOCRModelCard()
			switch {
			case err == nil:
				a.state.ShowToast(locales.AppModelReady())
			case errors.Is(err, context.Canceled):
				a.state.ShowToast(locales.AppModelCanceled())
			case errors.Is(err, domain.ErrModelChecksumMismatch):
				a.showModelError(locales.AppModelChecksumFailed)
			default:
				a.showModelError(locales.AppModelDownloadFailed)
			}
		})
	})
}

/**
 * cancelModelDownload 中止进行中的模型下载，界面立即回到未安装状态。
 */
func (a *amberApp) cancelModelDownload() {
	if a.batch3.modelCancel == nil {
		return
	}
	a.batch3.modelCancel()
	a.state.Batch3.SetOCRModelProgress(amberui.OCRModelNotInstalled, 0, "")
}

/**
 * stopModelDownload 取消进行中的下载并返回其退出信号，没有下载时返回 nil。
 */
func (a *amberApp) stopModelDownload() <-chan struct{} {
	if a.batch3.modelCancel == nil {
		return nil
	}
	a.cancelModelDownload()
	return a.batch3.modelDone
}

/**
 * deleteOCRModel 释放已加载的权重后删除本地模型文件。
 */
func (a *amberApp) deleteOCRModel(modelID string) {
	if a.batch3.modelCancel != nil {
		a.state.ShowToast(locales.AppModelDownloading())
		return
	}
	a.goBackground(func() {
		err := errors.Join(a.onnxSession.Release(), a.modelMgr.DeleteModel(modelID))
		a.postToUI(func() {
			a.syncOCRModelCard()
			if err != nil {
				log.Printf("amberclipper: 删除 OCR 模型失败: %v", err)
				a.state.ShowToast(locales.AppDeleteModelFailed())
				return
			}
			a.state.ShowToast(locales.AppModelDeleted())
		})
	})
}
