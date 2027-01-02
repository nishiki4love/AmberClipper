package privacy

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/locales"
)

/**
 * DefaultExpiryCheckInterval 为敏感凭证后台销毁调度器的默认低频检查间隔。
 */
const DefaultExpiryCheckInterval = time.Second

/**
 * SecretPurger 抽象敏感凭证到期清理所需的最小仓储接口，天然兼容 domain.ClipRepository。
 */
type SecretPurger interface {
	/** PurgeExpiredSecrets 彻底清除到期时间早于或等于 now 的敏感凭证记录。 */
	PurgeExpiredSecrets(ctx context.Context, now time.Time) (domain.CleanupResult, error)
}

/**
 * ExpirySchedulerOptions 配置后台低功耗敏感凭证销毁调度器的依赖与回调。
 */
type ExpirySchedulerOptions struct {
	/** Repo 负责执行到期敏感凭证的数据库与磁盘彻底清理。 */
	Repo SecretPurger
	/** Settings 可选的偏好设置服务，用于动态读取 30s / 90s / 300s / 0（关闭）销毁档位。 */
	Settings *settings.Service
	/** CheckInterval 定时检查间隔，非正值时默认采用 1 秒。 */
	CheckInterval time.Duration
	/** Clock 可注入时钟函数，默认使用 time.Now，便于单元测试实现确定性时间推进。 */
	Clock func() time.Time
	/** OnPurged 当成功清理至少一条到期敏感凭证后触发的可选回调（用于通知 UI 刷新）。 */
	OnPurged func(result domain.CleanupResult)
	/** OnError 后台扫描遇到仓储错误时触发的可选回调。 */
	OnError func(err error)
}

/**
 * ExpiryScheduler 在后台以低功耗方式定期扫描并彻底销毁已到期的敏感凭证记录。
 * 支持动态响应设置中的销毁时长开关（30 秒 / 90 秒 / 300 秒 / 0 关闭）与上下文取消。
 */
type ExpiryScheduler struct {
	repo     SecretPurger
	settings *settings.Service
	interval time.Duration
	clock    func() time.Time
	onPurged func(domain.CleanupResult)
	onError  func(error)

	wakeCh chan struct{}

	mu         sync.Mutex
	running    bool
	cancelFunc context.CancelFunc
	doneCh     chan struct{}
	nextHint   time.Time
}

/**
 * NewExpiryScheduler 创建后台敏感凭证销毁调度器。
 * @param opts 调度器依赖与定时选项。
 * @returns 初始化完成的 ExpiryScheduler 实例。
 */
func NewExpiryScheduler(opts ExpirySchedulerOptions) *ExpiryScheduler {
	interval := opts.CheckInterval
	if interval <= 0 {
		interval = DefaultExpiryCheckInterval
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	return &ExpiryScheduler{
		repo:     opts.Repo,
		settings: opts.Settings,
		interval: interval,
		clock:    clock,
		onPurged: opts.OnPurged,
		onError:  opts.OnError,
		wakeCh:   make(chan struct{}, 1),
	}
}

/**
 * CurrentTTL 动态读取当前生效的敏感凭证自动销毁时长配置。
 * 当未注入 Settings 服务时，默认采用 Product.md 5.5 节规定的 90 秒。
 * @returns 当前生效的 SecretTTLSeconds 档位。
 */
func (s *ExpiryScheduler) CurrentTTL() domain.SecretTTLSeconds {
	if s.settings == nil {
		return domain.SecretTTL90
	}
	return s.settings.Current().SecretTTLSeconds
}

/**
 * ComputeExpiresAt 根据当前设置动态计算新入库敏感凭证的到期时间。
 * 当自动销毁被关闭（SecretTTLDisabled == 0）时返回 nil。
 * @param now 当前入库时间点。
 * @returns 到期时间指针；自动销毁关闭时返回 nil。
 */
func (s *ExpiryScheduler) ComputeExpiresAt(now time.Time) *time.Time {
	return CalculateSecretExpiry(now, s.CurrentTTL())
}

/**
 * CalculateSecretExpiry 按给定销毁时长档位计算敏感凭证的到期时间。
 * @param now 起始时间。
 * @param ttl 敏感凭证销毁时长档位（30s / 90s / 300s / 0 关闭）。
 * @returns 到期时间指针；当 ttl <= 0 时返回 nil。
 */
func CalculateSecretExpiry(now time.Time, ttl domain.SecretTTLSeconds) *time.Time {
	d := ttl.Duration()
	if d <= 0 {
		return nil
	}
	exp := now.Add(d)
	return &exp
}

/**
 * FormatCountdown 将敏感凭证剩余存活时间格式化为当前语言的界面警示文案（例如 "82s 销毁"）。
 * @param expiresAt 到期时间指针，为 nil 表示未启用自动销毁。
 * @param now 当前时间。
 * @returns 倒计时提示文本；未启用自动销毁时返回空字符串。
 */
func FormatCountdown(expiresAt *time.Time, now time.Time) string {
	if expiresAt == nil {
		return ""
	}
	rem := expiresAt.Sub(now)
	if rem <= 0 {
		return locales.DomainExpiringNow()
	}
	secs := int(math.Ceil(rem.Seconds()))
	return locales.DomainExpiresIn(secs)
}

/**
 * NotifyNextExpiry 向调度器提示下一条即将到期的敏感凭证时间，促使定时器在不增加轮询开销的前提下精准唤醒。
 * @param expiresAt 最近一条敏感凭证的到期时间。
 */
func (s *ExpiryScheduler) NotifyNextExpiry(expiresAt time.Time) {
	if expiresAt.IsZero() {
		return
	}
	s.mu.Lock()
	if s.nextHint.IsZero() || expiresAt.Before(s.nextHint) {
		s.nextHint = expiresAt
	}
	s.mu.Unlock()

	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

/**
 * PurgeOnce 同步执行一次到期敏感凭证扫描与清理。
 * 若当前配置将 SecretTTLSeconds 设为 0（关闭自动销毁），则跳过本次清理并返回零值结果。
 * @param ctx 上下文对象。
 * @returns 本次清理的统计结果与可能发生的错误。
 */
func (s *ExpiryScheduler) PurgeOnce(ctx context.Context) (domain.CleanupResult, error) {
	if s.repo == nil {
		return domain.CleanupResult{}, nil
	}
	if s.CurrentTTL() == domain.SecretTTLDisabled {
		return domain.CleanupResult{}, nil
	}

	now := s.clock()
	res, err := s.repo.PurgeExpiredSecrets(ctx, now)
	if err != nil {
		if s.onError != nil {
			s.onError(err)
		}
		return domain.CleanupResult{}, err
	}

	s.mu.Lock()
	if !s.nextHint.IsZero() && !s.nextHint.After(now) {
		s.nextHint = time.Time{}
	}
	s.mu.Unlock()

	if res.Count > 0 && s.onPurged != nil {
		s.onPurged(res)
	}
	return res, nil
}

/**
 * Run 在当前 goroutine 中运行后台敏感凭证销毁循环，直至 ctx 被取消。
 * 结合低频检查间隔与精准到期时间提示，确保后台空闲时 CPU 占用接近于零。
 * @param ctx 控制调度器生命周期的上下文。
 */
func (s *ExpiryScheduler) Run(ctx context.Context) {
	timer := time.NewTimer(s.nextWaitDuration())
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			_, _ = s.PurgeOnce(ctx)
			timer.Reset(s.nextWaitDuration())
		case <-s.wakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(s.nextWaitDuration())
		}
	}
}

/**
 * Start 在独立后台 goroutine 中启动调度器（幂等调用，重复启动不会拉起多个协程）。
 * @param ctx 上级上下文，取消时自动停止调度器。
 */
func (s *ExpiryScheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	s.running = true
	s.cancelFunc = cancel
	s.doneCh = doneCh
	s.mu.Unlock()

	go func() {
		defer close(doneCh)
		defer func() {
			s.mu.Lock()
			s.running = false
			s.mu.Unlock()
		}()
		s.Run(runCtx)
	}()
}

/**
 * Stop 优雅停止已通过 Start 启动的后台调度器并等待其退出。
 */
func (s *ExpiryScheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancelFunc
	doneCh := s.doneCh
	s.cancelFunc = nil
	s.doneCh = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		<-doneCh
	}
}

/**
 * nextWaitDuration 计算下一次定时唤醒所需等待的时间间隔。
 * 若存在更早的到期提示时间，则取其与默认检查间隔中的较小值（保留最小保护阈值防忙等）。
 * @returns 下次等待时长。
 */
func (s *ExpiryScheduler) nextWaitDuration() time.Duration {
	wait := s.interval
	s.mu.Lock()
	hint := s.nextHint
	s.mu.Unlock()

	if !hint.IsZero() {
		rem := hint.Sub(s.clock())
		if rem <= 0 {
			return minDuration(wait, 5*time.Millisecond)
		}
		if rem < wait {
			wait = rem
		}
	}
	return wait
}

/**
 * minDuration 返回两个时间间隔中的较小值。
 */
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
