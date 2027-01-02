package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/theme"
)

/**
 * Service 负责管理应用偏好设置的加载、持久化、变更广播、主题解析、隐私/纯文本名单以及全局快捷键冲突校验。
 * 所有读操作均返回深拷贝快照；写事务通过 writeMu 串行化防止并发更新丢写；订阅回调在释放全部锁后触发以避免重入死锁。
 */
type Service struct {
	repo domain.SettingsRepository

	writeMu     sync.Mutex
	mu          sync.RWMutex
	current     domain.AppSettings
	nextSubID   int
	subscribers map[int]func(domain.AppSettings)
}

/**
 * NewService 创建绑定指定持久化仓储的偏好设置服务，初始状态载入 DefaultAppSettings。
 */
func NewService(repo domain.SettingsRepository) *Service {
	return &Service{
		repo:        repo,
		current:     domain.DefaultAppSettings(),
		subscribers: make(map[int]func(domain.AppSettings)),
	}
}

/**
 * Load 从持久化仓储加载设置并执行归一化；当仓储尚未写入记录（ErrNotFound）时安全回退为默认配置。
 */
func (s *Service) Load(ctx context.Context) (domain.AppSettings, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if s.repo == nil {
		s.mu.RLock()
		snap := s.current.Clone()
		s.mu.RUnlock()
		return snap, nil
	}

	loaded, err := s.repo.LoadSettings(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			defaults := domain.DefaultAppSettings()
			s.mu.Lock()
			s.current = defaults.Clone()
			s.mu.Unlock()
			return defaults, nil
		}
		return domain.AppSettings{}, err
	}

	normalized := loaded.Normalize()
	s.mu.Lock()
	s.current = normalized.Clone()
	s.mu.Unlock()
	return normalized, nil
}

/**
 * Current 返回当前生效偏好设置的只读深拷贝快照。
 */
func (s *Service) Current() domain.AppSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.Clone()
}

/**
 * Save 校验并持久化全量应用设置，成功后更新内存缓存并在锁外通知全部订阅者。
 * 若检测到全局快捷键冲突，返回包装 domain.ErrDuplicateShortcut 的错误并保持原配置不变。
 */
func (s *Service) Save(ctx context.Context, next domain.AppSettings) error {
	s.writeMu.Lock()
	saved, callbacks, err := s.saveWriteLocked(ctx, next)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	notifySubscribers(callbacks, saved)
	return nil
}

/**
 * Update 在写串行锁保护下读取当前设置、应用 mutate 修改并原子持久化，防止并发更新不同字段时发生覆盖丢失。
 */
func (s *Service) Update(ctx context.Context, mutate func(*domain.AppSettings)) (domain.AppSettings, error) {
	if mutate == nil {
		return s.Current(), nil
	}
	s.writeMu.Lock()
	draft := s.Current()
	mutate(&draft)
	saved, callbacks, err := s.saveWriteLocked(ctx, draft)
	s.writeMu.Unlock()
	if err != nil {
		return domain.AppSettings{}, err
	}
	notifySubscribers(callbacks, saved)
	return saved, nil
}

/**
 * saveWriteLocked 在调用方已持有 writeMu 的前提下执行归一化、快捷键冲突检测、落盘与内存更新，
 * 返回已提交的深拷贝快照与待在锁外触发的订阅回调切片。
 */
func (s *Service) saveWriteLocked(ctx context.Context, next domain.AppSettings) (domain.AppSettings, []func(domain.AppSettings), error) {
	normalized := next.Normalize()
	if conflicts := DetectAllShortcutConflicts(normalized.GlobalShortcuts); len(conflicts) > 0 {
		first := conflicts[0]
		return domain.AppSettings{}, nil, fmt.Errorf("%w: %s conflicts with %s on %s",
			domain.ErrDuplicateShortcut, first.Action, first.ConflictWith, first.NormalizedKey)
	}

	if s.repo != nil {
		if err := s.repo.SaveSettings(ctx, normalized); err != nil {
			return domain.AppSettings{}, nil, err
		}
	}

	s.mu.Lock()
	s.current = normalized.Clone()
	callbacks := make([]func(domain.AppSettings), 0, len(s.subscribers))
	for _, fn := range s.subscribers {
		callbacks = append(callbacks, fn)
	}
	s.mu.Unlock()

	return normalized.Clone(), callbacks, nil
}

/**
 * notifySubscribers 在全部互斥锁释放后依次向订阅者投递独立的深拷贝配置快照。
 */
func notifySubscribers(callbacks []func(domain.AppSettings), snapshot domain.AppSettings) {
	for _, fn := range callbacks {
		fn(snapshot.Clone())
	}
}

/**
 * Subscribe 注册偏好设置变更监听器，并返回用于取消订阅的幂等清理函数。
 */
func (s *Service) Subscribe(fn func(domain.AppSettings)) func() {
	if fn == nil {
		return func() {}
	}
	s.mu.Lock()
	id := s.nextSubID
	s.nextSubID++
	s.subscribers[id] = fn
	s.mu.Unlock()

	return func() {
		s.mu.Lock()
		delete(s.subscribers, id)
		s.mu.Unlock()
	}
}

/**
 * ResolveTheme 根据当前主题包、外观模式、面板不透明度与系统深浅色状态解析实时主题 Token。
 */
func (s *Service) ResolveTheme(systemDark bool) theme.Theme {
	cfg := s.Current()
	return theme.Resolve(cfg.ThemePack, cfg.AppearanceMode, systemDark).ApplyPanelOpacity(cfg.PanelOpacity)
}

/**
 * AddIgnoredBundleID 向隐私忽略名单新增一个应用 Bundle ID（自动去空白并按大小写不敏感去重）。
 */
func (s *Service) AddIgnoredBundleID(ctx context.Context, bundleID string) error {
	trimmed := strings.TrimSpace(bundleID)
	if trimmed == "" {
		return fmt.Errorf("%w: empty bundle id", domain.ErrInvalidArgument)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.IgnoredBundleIDs = appendUniqueBundleID(cfg.IgnoredBundleIDs, trimmed)
	})
	return err
}

/**
 * RemoveIgnoredBundleID 从隐私忽略名单移除指定应用 Bundle ID（大小写不敏感匹配）。
 */
func (s *Service) RemoveIgnoredBundleID(ctx context.Context, bundleID string) error {
	trimmed := strings.TrimSpace(bundleID)
	if trimmed == "" {
		return fmt.Errorf("%w: empty bundle id", domain.ErrInvalidArgument)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.IgnoredBundleIDs = removeBundleID(cfg.IgnoredBundleIDs, trimmed)
	})
	return err
}

/**
 * IsBundleIgnored 判断来源应用 Bundle ID 是否位于密码管理器及用户自定义隐私忽略名单中。
 */
func (s *Service) IsBundleIgnored(bundleID string) bool {
	trimmed := strings.TrimSpace(bundleID)
	if trimmed == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return containsBundleID(s.current.IgnoredBundleIDs, trimmed)
}

/**
 * ResetIgnoredBundleIDs 将隐私忽略名单恢复为内置主流密码管理器与系统钥匙串默认清单。
 */
func (s *Service) ResetIgnoredBundleIDs(ctx context.Context) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.IgnoredBundleIDs = domain.DefaultIgnoredBundleIDs()
	})
	return err
}

/**
 * AddForcePlainTextBundle 向强制纯文本粘贴目标应用名单新增一个应用 Bundle ID。
 */
func (s *Service) AddForcePlainTextBundle(ctx context.Context, bundleID string) error {
	trimmed := strings.TrimSpace(bundleID)
	if trimmed == "" {
		return fmt.Errorf("%w: empty bundle id", domain.ErrInvalidArgument)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ForcePlainTextBundles = appendUniqueBundleID(cfg.ForcePlainTextBundles, trimmed)
	})
	return err
}

/**
 * RemoveForcePlainTextBundle 从强制纯文本粘贴目标应用名单移除指定应用 Bundle ID。
 */
func (s *Service) RemoveForcePlainTextBundle(ctx context.Context, bundleID string) error {
	trimmed := strings.TrimSpace(bundleID)
	if trimmed == "" {
		return fmt.Errorf("%w: empty bundle id", domain.ErrInvalidArgument)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ForcePlainTextBundles = removeBundleID(cfg.ForcePlainTextBundles, trimmed)
	})
	return err
}

/**
 * ShouldForcePlainText 判断向 targetBundleID 粘贴时是否应强制剥离富文本样式。
 * 当全局 DefaultPlainText 开启或目标应用命中强制纯文本名单时返回 true。
 */
func (s *Service) ShouldForcePlainText(targetBundleID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current.DefaultPlainText {
		return true
	}
	trimmed := strings.TrimSpace(targetBundleID)
	if trimmed == "" {
		return false
	}
	return containsBundleID(s.current.ForcePlainTextBundles, trimmed)
}

/**
 * ResetForcePlainTextBundles 将强制纯文本目标应用名单恢复为内置终端与代码编辑器默认清单。
 */
func (s *Service) ResetForcePlainTextBundles(ctx context.Context) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ForcePlainTextBundles = domain.DefaultForcePlainTextBundles()
	})
	return err
}

/**
 * SetShortcut 在写串行锁保护下更新单个全局快捷键动作的绑定组合；若与其他动作键位冲突则拒绝保存并返回 ErrDuplicateShortcut。
 */
func (s *Service) SetShortcut(ctx context.Context, action domain.ShortcutAction, combo string) error {
	if !action.Valid() {
		return fmt.Errorf("%w: unknown shortcut action %q", domain.ErrInvalidArgument, action)
	}
	normalized := NormalizeShortcut(combo)
	if normalized == "" {
		return fmt.Errorf("%w: empty shortcut combo", domain.ErrInvalidArgument)
	}

	s.writeMu.Lock()
	draft := s.Current()
	if conflict, found := DetectShortcutConflict(draft.GlobalShortcuts, action, normalized); found {
		s.writeMu.Unlock()
		return fmt.Errorf("%w: %s conflicts with %s on %s",
			domain.ErrDuplicateShortcut, conflict.Action, conflict.ConflictWith, conflict.NormalizedKey)
	}
	if draft.GlobalShortcuts == nil {
		draft.GlobalShortcuts = domain.DefaultGlobalShortcuts()
	}
	draft.GlobalShortcuts[action] = normalized
	saved, callbacks, err := s.saveWriteLocked(ctx, draft)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	notifySubscribers(callbacks, saved)
	return nil
}

/**
 * ResetShortcuts 一键将全部全局快捷键恢复为 Product.md 7.1 节规定的默认键位。
 */
func (s *Service) ResetShortcuts(ctx context.Context) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.GlobalShortcuts = domain.DefaultGlobalShortcuts()
	})
	return err
}

/**
 * ShortcutFor 返回指定全局快捷键动作当前的按键组合。
 */
func (s *Service) ShortcutFor(action domain.ShortcutAction) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.GlobalShortcuts[action]
}

/**
 * EffectiveScreenshotSaveDir 返回当前生效的截图保存目录；
 * 当用户未配置自定义目录时自动回退至 ~/Pictures/AmberClipper。
 * @returns 运行时用于保存截图的目录路径。
 */
func (s *Service) EffectiveScreenshotSaveDir() string {
	return s.Current().EffectiveScreenshotSaveDir()
}

/**
 * LastCaptureRegion 返回上次成功区域截图选区的独立深拷贝；尚未记录时返回 nil。
 * @returns 上次截图选区副本或 nil。
 */
func (s *Service) LastCaptureRegion() *domain.LastCaptureRegion {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current.LastCaptureRegion == nil {
		return nil
	}
	copyRegion := *s.current.LastCaptureRegion
	return &copyRegion
}

/**
 * SetLastCaptureRegion 持久化更新上次成功区域截图选区；
 * 传入 nil 表示清空记录，传入非空但宽高非法的选区时返回 ErrInvalidArgument。
 * @param ctx 上下文对象。
 * @param region 新的上次截图选区记录，或 nil。
 * @returns 参数非法或持久化失败时返回错误。
 */
func (s *Service) SetLastCaptureRegion(ctx context.Context, region *domain.LastCaptureRegion) error {
	var copyRegion *domain.LastCaptureRegion
	if region != nil {
		if !region.Valid() {
			return fmt.Errorf("%w: invalid last capture region", domain.ErrInvalidArgument)
		}
		cloned := *region
		copyRegion = &cloned
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.LastCaptureRegion = copyRegion
	})
	return err
}

/**
 * DefaultWindowShadowCapture 返回窗口吸附截图是否默认启用独立窗口透明阴影捕获。
 * @returns 开启返回 true，关闭返回 false。
 */
func (s *Service) DefaultWindowShadowCapture() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.DefaultWindowShadowCapture
}

/**
 * SetDefaultWindowShadowCapture 持久化更新窗口吸附截图默认透明阴影捕获开关。
 * @param ctx 上下文对象。
 * @param enabled 是否默认保留窗口原生透明背景与阴影。
 * @returns 持久化失败时返回错误。
 */
func (s *Service) SetDefaultWindowShadowCapture(ctx context.Context, enabled bool) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.DefaultWindowShadowCapture = enabled
	})
	return err
}

/**
 * BeautifySettings 返回当前生效的本地截图美化偏好快照。
 * @returns 当前归一化后的 BeautifySettings。
 */
func (s *Service) BeautifySettings() domain.BeautifySettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.Beautify
}

/**
 * SetBeautifySettings 校验、归一化并持久化本地截图美化偏好设置。
 * @param ctx 上下文对象。
 * @param next 新的美化偏好配置（越界内边距、圆角或非法预设将自动归一化）。
 * @returns 归一化并持久化后的最终 BeautifySettings 及可能的错误。
 */
func (s *Service) SetBeautifySettings(ctx context.Context, next domain.BeautifySettings) (domain.BeautifySettings, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.Beautify = next.Normalize()
	})
	if err != nil {
		return domain.BeautifySettings{}, err
	}
	return saved.Beautify, nil
}

/**
 * CollageSettings 返回当前生效的多选图片一键拼图偏好快照。
 * @returns 当前归一化后的 CollageSettings。
 */
func (s *Service) CollageSettings() domain.CollageSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.Collage
}

/**
 * SetCollageSettings 校验、归一化并持久化多选图片拼图偏好设置。
 * @param ctx 上下文对象。
 * @param next 新的拼图偏好配置（非法模式、对齐、色值或越界间距/外边距将自动归一化）。
 * @returns 归一化并持久化后的最终 CollageSettings 及可能的错误。
 */
func (s *Service) SetCollageSettings(ctx context.Context, next domain.CollageSettings) (domain.CollageSettings, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.Collage = next.Normalize()
	})
	if err != nil {
		return domain.CollageSettings{}, err
	}
	return saved.Collage, nil
}

/**
 * TrashRetentionHours 返回当前生效的本地回收站保留小时数（默认 24 小时）。
 * @returns 归一化后的回收站保留小时数。
 */
func (s *Service) TrashRetentionHours() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current.TrashRetentionHours <= 0 {
		return domain.DefaultTrashRetentionHours
	}
	return s.current.TrashRetentionHours
}

/**
 * SetTrashRetentionHours 校验、边界归一化并持久化本地回收站保留小时数。
 * @param ctx 上下文对象。
 * @param hours 目标保留小时数（非正值回退 24，上限 168 小时）。
 * @returns 归一化后的最终小时数及可能的持久化错误。
 */
func (s *Service) SetTrashRetentionHours(ctx context.Context, hours int) (int, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.TrashRetentionHours = hours
	})
	if err != nil {
		return 0, err
	}
	return saved.TrashRetentionHours, nil
}

/**
 * PasteQueueSettings 返回当前生效的顺序粘贴队列运行配置快照。
 * @returns 当前归一化后的 PasteQueueSettings。
 */
func (s *Service) PasteQueueSettings() domain.PasteQueueSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.PasteQueue
}

/**
 * SetPasteQueueSettings 校验、归一化并持久化顺序粘贴队列运行配置。
 * @param ctx 上下文对象。
 * @param next 新的队列配置（非法出队方向或附加按键自动回退默认值）。
 * @returns 归一化并持久化后的 PasteQueueSettings 及可能的错误。
 */
func (s *Service) SetPasteQueueSettings(ctx context.Context, next domain.PasteQueueSettings) (domain.PasteQueueSettings, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.PasteQueue = next.Normalize()
	})
	if err != nil {
		return domain.PasteQueueSettings{}, err
	}
	return saved.PasteQueue, nil
}

/**
 * SmartRuleAutoAssign 返回新收录非敏感内容是否自动按智能分组规则归类。
 */
func (s *Service) SmartRuleAutoAssign() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.SmartRuleAutoAssign
}

/**
 * SetSmartRuleAutoAssign 持久化更新智能分组自动归类总开关。
 */
func (s *Service) SetSmartRuleAutoAssign(ctx context.Context, enabled bool) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.SmartRuleAutoAssign = enabled
	})
	return err
}

/**
 * ScreenShareAutoBlur 返回屏幕共享或录屏检测自动开启安全模糊开关状态。
 */
func (s *Service) ScreenShareAutoBlur() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.ScreenShareAutoBlur
}

/**
 * SetScreenShareAutoBlur 持久化更新屏幕共享/录屏自动安全模糊开关。
 */
func (s *Service) SetScreenShareAutoBlur(ctx context.Context, enabled bool) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ScreenShareAutoBlur = enabled
	})
	return err
}

/**
 * ScreenShareProcessList 返回当前生效的会议与录屏进程匹配名单深拷贝。
 */
func (s *Service) ScreenShareProcessList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.current.ScreenShareProcessList))
	copy(out, s.current.ScreenShareProcessList)
	return out
}

/**
 * AddScreenShareProcess 向会议与录屏检测名单新增进程名或 Bundle 关键词（大小写不敏感去重）。
 */
func (s *Service) AddScreenShareProcess(ctx context.Context, proc string) error {
	trimmed := strings.TrimSpace(proc)
	if trimmed == "" {
		return fmt.Errorf("%w: empty screen share process name", domain.ErrInvalidArgument)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ScreenShareProcessList = appendUniqueBundleID(cfg.ScreenShareProcessList, trimmed)
	})
	return err
}

/**
 * RemoveScreenShareProcess 从会议与录屏检测名单移除指定进程名或 Bundle 关键词。
 */
func (s *Service) RemoveScreenShareProcess(ctx context.Context, proc string) error {
	trimmed := strings.TrimSpace(proc)
	if trimmed == "" {
		return fmt.Errorf("%w: empty screen share process name", domain.ErrInvalidArgument)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ScreenShareProcessList = removeBundleID(cfg.ScreenShareProcessList, trimmed)
	})
	return err
}

/**
 * ResetScreenShareProcessList 一键恢复主流视频会议与录屏软件默认检测名单。
 */
func (s *Service) ResetScreenShareProcessList(ctx context.Context) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.ScreenShareProcessList = domain.DefaultScreenShareProcessList()
	})
	return err
}

/**
 * VaultAutoLockSeconds 返回加密私密分组默认的空闲自动锁定秒数（0 表示主面板隐藏即锁）。
 */
func (s *Service) VaultAutoLockSeconds() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.VaultAutoLockSeconds
}

/**
 * SetVaultAutoLockSeconds 校验、边界归一化并持久化私密分组空闲自动锁定秒数（0..3600，负值回退默认 300 秒）。
 */
func (s *Service) SetVaultAutoLockSeconds(ctx context.Context, seconds int) (int, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.VaultAutoLockSeconds = seconds
	})
	if err != nil {
		return 0, err
	}
	return saved.VaultAutoLockSeconds, nil
}

/**
 * OCREngine 返回当前配置的离线 OCR 识别后端枚举（apple_vision 或 local_onnx）。
 */
func (s *Service) OCREngine() domain.OCREngine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.current.OCREngine.Valid() {
		return domain.OCREngineAppleVision
	}
	return s.current.OCREngine
}

/**
 * SetOCREngine 校验并持久化当前离线 OCR 识别引擎偏好。
 */
func (s *Service) SetOCREngine(ctx context.Context, engine domain.OCREngine) (domain.OCREngine, error) {
	if !engine.Valid() {
		return "", fmt.Errorf("%w: invalid ocr engine %q", domain.ErrInvalidArgument, engine)
	}
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.OCREngine = engine
	})
	if err != nil {
		return "", err
	}
	return saved.OCREngine, nil
}

/**
 * OCRModelID 返回当前选定的本地增强 ONNX OCR 模型标识。
 */
func (s *Service) OCRModelID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if strings.TrimSpace(s.current.OCRModelID) == "" {
		return domain.DefaultOCRModelID
	}
	return s.current.OCRModelID
}

/**
 * SetOCRModelID 持久化更新选定的本地增强 ONNX OCR 模型标识（空串自动回退默认模型标识）。
 */
func (s *Service) SetOCRModelID(ctx context.Context, modelID string) (string, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.OCRModelID = strings.TrimSpace(modelID)
	})
	if err != nil {
		return "", err
	}
	return saved.OCRModelID, nil
}

/**
 * SetSyncEnabled 持久化更新多设备同步总开关。是否真正运行还取决于传输方式，见 domain.AppSettings.SyncActive。
 */
func (s *Service) SetSyncEnabled(ctx context.Context, enabled bool) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) { cfg.SyncEnabled = enabled })
	return err
}

/**
 * SetSyncTransport 校验并持久化同步传输方式。
 */
func (s *Service) SetSyncTransport(ctx context.Context, transport domain.SyncTransport) error {
	if !transport.Valid() {
		return fmt.Errorf("%w: invalid sync transport %q", domain.ErrInvalidArgument, transport)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) { cfg.SyncTransport = transport })
	return err
}

/**
 * SetSyncWebDAV 校验并持久化 WebDAV 地址与用户名，密码由调用方写入系统钥匙串。
 * 地址非法或夹带凭证时返回 ErrInvalidArgument 并保持原配置，错误文本不包含地址内容。
 * @returns 归一化后的地址。
 */
func (s *Service) SetSyncWebDAV(ctx context.Context, url, username string) (string, error) {
	normalized, err := domain.NormalizeWebDAVURL(url)
	if err != nil {
		return "", err
	}
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) {
		cfg.SyncWebDAVURL = normalized
		cfg.SyncWebDAVUsername = username
	})
	return saved.SyncWebDAVURL, err
}

/**
 * SetSyncIntervalMinutes 归一化并持久化自动同步间隔（非正值回退 15 分钟，上限 24 小时）。
 */
func (s *Service) SetSyncIntervalMinutes(ctx context.Context, minutes int) (int, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) { cfg.SyncIntervalMinutes = minutes })
	return saved.SyncIntervalMinutes, err
}

/**
 * SetSyncDeviceName 归一化并持久化本机在其他设备上的展示名称，空值由同步模块采用电脑名称。
 */
func (s *Service) SetSyncDeviceName(ctx context.Context, name string) (string, error) {
	saved, err := s.Update(ctx, func(cfg *domain.AppSettings) { cfg.SyncDeviceName = name })
	return saved.SyncDeviceName, err
}

/**
 * SetSyncIncludeImages 持久化更新是否同步图片原图。
 */
func (s *Service) SetSyncIncludeImages(ctx context.Context, enabled bool) error {
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) { cfg.SyncIncludeImages = enabled })
	return err
}

/**
 * InterfaceLanguage 返回界面语言偏好，空值表示跟随系统。
 */
func (s *Service) InterfaceLanguage() domain.InterfaceLanguage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.InterfaceLanguage
}

/**
 * SetInterfaceLanguage 校验并持久化界面语言偏好。
 */
func (s *Service) SetInterfaceLanguage(ctx context.Context, language domain.InterfaceLanguage) error {
	if !language.Valid() {
		return fmt.Errorf("%w: unsupported interface language %q", domain.ErrInvalidArgument, language)
	}
	_, err := s.Update(ctx, func(cfg *domain.AppSettings) { cfg.InterfaceLanguage = language })
	return err
}

/**
 * appendUniqueBundleID 按大小写不敏感去重规则向名单追加 Bundle ID。
 */
func appendUniqueBundleID(list []string, target string) []string {
	if containsBundleID(list, target) {
		return list
	}
	return append(list, target)
}

/**
 * removeBundleID 从名单中移除大小写不敏感匹配的 Bundle ID。
 */
func removeBundleID(list []string, target string) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		if !strings.EqualFold(item, target) {
			out = append(out, item)
		}
	}
	return out
}

/**
 * containsBundleID 判断名单中是否已包含指定 Bundle ID（大小写不敏感）。
 */
func containsBundleID(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return false
}
