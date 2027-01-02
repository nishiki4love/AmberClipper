package privacy

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * DefaultScreenShareBundleIDs 返回内置的主流视频会议与屏幕录制应用默认标识名单（直接复用 domain 唯一来源）。
 * @returns 去重保序的内置默认会议与录屏名单副本。
 */
func DefaultScreenShareBundleIDs() []string {
	return domain.DefaultScreenShareProcessList()
}

/**
 * ScreenShareState 描述屏幕共享安全模糊守卫当前的实时检测与生效状态快照。
 */
type ScreenShareState struct {
	/** AutoEnabled 表示用户是否开启了「屏幕共享或录屏时自动开启安全模糊」开关。 */
	AutoEnabled bool
	/** ManualSafeBlur 表示用户手动开启的安全模糊状态（独立于自动检测，绝不被自动退出覆盖）。 */
	ManualSafeBlur bool
	/** AutoSafeBlur 表示当前是否因检测到命中会议或录屏进程而自动激活了安全模糊。 */
	AutoSafeBlur bool
	/** EffectiveSafeBlur 表示最终生效的安全模糊状态（严格等于 ManualSafeBlur || AutoSafeBlur）。 */
	EffectiveSafeBlur bool
	/** DetectedApps 为当前运行且命中监控名单的应用展示名称或 Bundle ID 列表。 */
	DetectedApps []string
	/** ProcessList 为当前生效的监控进程/Bundle ID 名单副本。 */
	ProcessList []string
}

/**
 * ScreenShareGuardOptions 配置低功耗事件驱动屏幕共享安全模糊守卫。
 */
type ScreenShareGuardOptions struct {
	/** Bridge 提供 RunningApps 与 WatchWorkspaceApps 原生零轮询能力（测试时注入 FakeBridge）。 */
	Bridge macbridge.Bridge
	/** InitialAutoEnabled 初始自动检测开关状态。 */
	InitialAutoEnabled bool
	/** InitialManualBlur 初始手动安全模糊状态。 */
	InitialManualBlur bool
	/** ProcessList 初始监控名单；为空时自动采用 DefaultScreenShareBundleIDs()。 */
	ProcessList []string
	/** OnStateChange 当最终生效模糊态、自动模糊态或命中应用列表变化时在锁外触发。 */
	OnStateChange func(state ScreenShareState)
	/** OnError 当底层应用枚举或监听注册出错时在锁外触发。 */
	OnError func(err error)
}

/**
 * ScreenShareGuard 监听 macOS NSWorkspace 应用启停通知，低功耗检测主流会议与录屏进程。
 * 核心不变量：
 * 1. 严格拆分 manualSafeBlur 与 autoSafeBlur，最终生效 effective = manualSafeBlur || autoSafeBlur；
 *    当会议或录屏软件退出导致 autoSafeBlur 归零时，绝不覆盖用户手动开启的 manualSafeBlur。
 * 2. 仅在启动、设置变更及系统广播应用启停瞬间比对名单，平时零轮询、0% 空闲 CPU。
 */
type ScreenShareGuard struct {
	bridge        macbridge.Bridge
	onStateChange func(ScreenShareState)
	onError       func(error)

	mu             sync.Mutex
	autoEnabled    bool
	manualSafeBlur bool
	autoSafeBlur   bool
	processList    []string
	detectedApps   []string
	watcher        io.Closer
	started        bool
	closed         bool

	/** configGen 在开关或名单变化时递增，锁外扫描据此识别自己依据的配置已经过期。 */
	configGen uint64
	/** scanSeq 为最近开始的扫描序号，appliedScan 为已写入结果的最大序号，较早的扫描后到时不得覆盖。 */
	scanSeq, appliedScan uint64
}

/**
 * NewScreenShareGuard 创建一个新的屏幕共享自动模糊守卫实例（尚未注册原生通知监听）。
 * @param opts 守卫依赖与初始状态配置。
 * @returns 初始化完成的 ScreenShareGuard 指针。
 */
func NewScreenShareGuard(opts ScreenShareGuardOptions) *ScreenShareGuard {
	list := normalizeProcessList(opts.ProcessList)
	if len(list) == 0 {
		list = DefaultScreenShareBundleIDs()
	}
	return &ScreenShareGuard{
		bridge:         opts.Bridge,
		onStateChange:  opts.OnStateChange,
		onError:        opts.OnError,
		autoEnabled:    opts.InitialAutoEnabled,
		manualSafeBlur: opts.InitialManualBlur,
		processList:    list,
	}
}

/**
 * Start 启动事件驱动监听并立即执行一次当前运行应用扫描。
 * 重复调用幂等安全；若已调用 Close 则直接返回。
 * @param ctx 控制监听注册生命周期的上下文。
 * @returns 监听注册失败时返回错误。
 */
func (g *ScreenShareGuard) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if g.closed || g.started {
		g.mu.Unlock()
		return nil
	}
	g.started = true
	bridge := g.bridge
	g.mu.Unlock()

	if bridge != nil {
		closer := bridge.WatchWorkspaceApps(func() {
			g.EvaluateNow()
		})
		g.mu.Lock()
		if g.closed {
			g.mu.Unlock()
			if closer != nil {
				_ = closer.Close()
			}
			return nil
		}
		g.watcher = closer
		g.mu.Unlock()
	}

	g.EvaluateNow()
	return nil
}

/**
 * Close 幂等停止工作区应用启停监听并释放底层观察者资源。
 * @returns 关闭监听句柄时的错误（如有）。
 */
func (g *ScreenShareGuard) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	closer := g.watcher
	g.watcher = nil
	g.mu.Unlock()

	if closer != nil {
		return closer.Close()
	}
	return nil
}

/**
 * State 返回当前守卫状态的深拷贝快照。
 * @returns 当前 ScreenShareState 快照。
 */
func (g *ScreenShareGuard) State() ScreenShareState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked()
}

/**
 * SetManualSafeBlur 更新用户手动安全模糊开关。
 * 无论自动检测是否命中，最终生效态均保持 ManualSafeBlur || AutoSafeBlur。
 * @param enabled true 手动开启安全模糊，false 手动关闭安全模糊。
 * @returns 更新后的最新状态快照。
 */
func (g *ScreenShareGuard) SetManualSafeBlur(enabled bool) ScreenShareState {
	g.mu.Lock()
	prev := g.snapshotLocked()
	g.manualSafeBlur = enabled
	next := g.snapshotLocked()
	cb := g.onStateChange
	g.mu.Unlock()

	if cb != nil && stateChanged(prev, next) {
		cb(next)
	}
	return next
}

/**
 * SetAutoEnabled 开启或关闭「屏幕共享或录屏时自动开启安全模糊」开关。
 * 开启后立即执行一次扫描；关闭时仅清除 AutoSafeBlur，绝不改动 ManualSafeBlur。
 * @param enabled 是否启用自动检测。
 * @returns 更新后的最新状态快照。
 */
func (g *ScreenShareGuard) SetAutoEnabled(enabled bool) ScreenShareState {
	g.mu.Lock()
	prev := g.snapshotLocked()
	g.autoEnabled = enabled
	g.configGen++
	if !enabled {
		g.autoSafeBlur = false
		g.detectedApps = nil
		next := g.snapshotLocked()
		cb := g.onStateChange
		g.mu.Unlock()
		if cb != nil && stateChanged(prev, next) {
			cb(next)
		}
		return next
	}
	g.mu.Unlock()

	return g.EvaluateNow()
}

/**
 * SetProcessList 更新监控的会议与录屏 Bundle ID / 进程名称名单，并在自动检测开启时立即重新评估。
 * 传入空切片时会归一化为空列表（若需恢复内置默认值请调用 ResetProcessList）。
 * @param list 新的监控名单。
 * @returns 更新后的最新状态快照。
 */
func (g *ScreenShareGuard) SetProcessList(list []string) ScreenShareState {
	normalized := normalizeProcessList(list)
	g.mu.Lock()
	g.processList = normalized
	g.configGen++
	autoOn := g.autoEnabled
	g.mu.Unlock()

	if autoOn {
		return g.EvaluateNow()
	}
	return g.State()
}

/**
 * ResetProcessList 将监控名单恢复为 Builtin DefaultScreenShareBundleIDs() 并按需重新扫描。
 * @returns 更新后的最新状态快照。
 */
func (g *ScreenShareGuard) ResetProcessList() ScreenShareState {
	return g.SetProcessList(DefaultScreenShareBundleIDs())
}

/**
 * EvaluateNow 查询当前运行应用并按最新名单重新计算 AutoSafeBlur 与 EffectiveSafeBlur。
 * 状态发生实际变化时在锁外触发 OnStateChange 回调。
 * 扫描在锁外进行，期间开关或名单变化、守卫关闭，或更晚开始的扫描已经写入结果时，本次结果作废。
 * @returns 计算完成后的最新状态快照。
 */
func (g *ScreenShareGuard) EvaluateNow() ScreenShareState {
	g.mu.Lock()
	if g.closed {
		snap := g.snapshotLocked()
		g.mu.Unlock()
		return snap
	}
	bridge := g.bridge
	if !g.autoEnabled || bridge == nil {
		prev := g.snapshotLocked()
		g.autoSafeBlur = false
		g.detectedApps = nil
		next := g.snapshotLocked()
		cb := g.onStateChange
		g.mu.Unlock()
		if cb != nil && stateChanged(prev, next) {
			cb(next)
		}
		return next
	}
	list := slices.Clone(g.processList)
	onErr := g.onError
	gen := g.configGen
	g.scanSeq++
	seq := g.scanSeq
	g.mu.Unlock()

	apps, err := bridge.RunningApps()
	if err != nil {
		if onErr != nil {
			onErr(err)
		}
		return g.State()
	}

	detected := matchScreenShareApps(apps, list)

	g.mu.Lock()
	if g.closed || g.configGen != gen || seq < g.appliedScan {
		snap := g.snapshotLocked()
		g.mu.Unlock()
		return snap
	}
	g.appliedScan = seq
	prev := g.snapshotLocked()
	g.detectedApps = detected
	g.autoSafeBlur = len(detected) > 0
	next := g.snapshotLocked()
	cb := g.onStateChange
	g.mu.Unlock()

	if cb != nil && stateChanged(prev, next) {
		cb(next)
	}
	return next
}

func (g *ScreenShareGuard) snapshotLocked() ScreenShareState {
	return ScreenShareState{
		AutoEnabled:       g.autoEnabled,
		ManualSafeBlur:    g.manualSafeBlur,
		AutoSafeBlur:      g.autoSafeBlur,
		EffectiveSafeBlur: g.manualSafeBlur || g.autoSafeBlur,
		DetectedApps:      slices.Clone(g.detectedApps),
		ProcessList:       slices.Clone(g.processList),
	}
}

func matchScreenShareApps(apps []macbridge.AppInfo, rules []string) []string {
	if len(apps) == 0 || len(rules) == 0 {
		return nil
	}

	lowerRules := make([]string, 0, len(rules))
	for _, r := range rules {
		if trimmed := strings.ToLower(strings.TrimSpace(r)); trimmed != "" {
			lowerRules = append(lowerRules, trimmed)
		}
	}
	if len(lowerRules) == 0 {
		return nil
	}

	seen := make(map[string]struct{})
	var detected []string
	for _, app := range apps {
		bundleLower := strings.ToLower(strings.TrimSpace(app.BundleID))
		nameLower := strings.ToLower(strings.TrimSpace(app.Name))
		if bundleLower == "" && nameLower == "" {
			continue
		}
		matched := false
		for _, rule := range lowerRules {
			if bundleLower != "" && (bundleLower == rule || strings.HasPrefix(bundleLower, rule+".")) {
				matched = true
				break
			}
			if nameLower != "" && strings.Contains(nameLower, rule) {
				matched = true
				break
			}
			if bundleLower != "" && !strings.Contains(rule, ".") && strings.Contains(bundleLower, rule) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		display := strings.TrimSpace(app.Name)
		if display == "" {
			display = strings.TrimSpace(app.BundleID)
		}
		key := strings.ToLower(bundleLower + "|" + display)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		detected = append(detected, display)
	}
	return detected
}

func normalizeProcessList(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, raw := range list {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func stateChanged(a, b ScreenShareState) bool {
	return a.AutoEnabled != b.AutoEnabled ||
		a.ManualSafeBlur != b.ManualSafeBlur ||
		a.AutoSafeBlur != b.AutoSafeBlur ||
		a.EffectiveSafeBlur != b.EffectiveSafeBlur ||
		!slices.Equal(a.DetectedApps, b.DetectedApps)
}
