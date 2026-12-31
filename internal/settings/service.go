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
