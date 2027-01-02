package privacy

import (
	"context"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
)

const (
	/** DefaultTrashCheckInterval 表示 24 小时回收站后台低频清理的默认检查周期（15 分钟）。 */
	DefaultTrashCheckInterval = 15 * time.Minute
	/** DefaultTrashRetention 表示本地轻量回收站的默认保留时长（24 小时）。 */
	DefaultTrashRetention = 24 * time.Hour
)

/**
 * TrashPurger 抽象 24 小时回收站物理清理所需的最小仓储契约，天然兼容 domain.ClipRepository。
 */
type TrashPurger interface {
	/** PurgeExpiredTrash 彻底清除删除时间早于或等于 cutoff 的软删除记录及其零引用磁盘媒体。 */
	PurgeExpiredTrash(ctx context.Context, cutoff time.Time) (domain.CleanupResult, error)
}

/**
 * TrashSchedulerOptions 配置 24 小时轻量回收站后台物理清理调度器的依赖与回调。
 */
type TrashSchedulerOptions struct {
	/** Repo 负责执行过期回收站条目的数据库删除与孤立媒体文件清理。 */
	Repo TrashPurger
	/** Settings 可选的偏好设置服务，用于动态读取 TrashRetentionHours（默认 24 小时）。 */
	Settings *settings.Service
	/** CheckInterval 定时检查间隔，非正值时默认采用 15 分钟。 */
	CheckInterval time.Duration
	/** Retention 未注入 Settings 时的保留时长覆盖，非正值时默认采用 24 小时。 */
	Retention time.Duration
	/** Clock 可注入时钟函数，默认使用 time.Now，便于单元测试确定性推进时间。 */
	Clock func() time.Time
	/** OnPurged 成功彻底清理至少一条过期回收站记录时触发的可选回调（传入实际清理条数）。 */
	OnPurged func(count int64)
	/** OnError 后台扫描遇到仓储错误时触发的可选回调。 */
	OnError func(err error)
}

/**
 * TrashScheduler 在后台以低功耗方式自动清理超过 24 小时（或配置保留时长）的本地回收站记录与磁盘媒体。
 * 启动时会立即执行一次补扫（处理应用退出期间已过期的记录），随后按低频周期唤醒，确保空闲 CPU 占用近零。
 */
type TrashScheduler struct {
	repo      TrashPurger
	settings  *settings.Service
	interval  time.Duration
	retention time.Duration
	clock     func() time.Time
	onPurged  func(int64)
	onError   func(error)

	mu         sync.Mutex
	running    bool
	cancelFunc context.CancelFunc
	doneCh     chan struct{}
}

/**
 * NewTrashScheduler 创建 24 小时回收站自动物理清理调度器。
 * @param opts 调度器依赖与定时选项。
 * @returns 初始化完成的 TrashScheduler 指针。
 */
func NewTrashScheduler(opts TrashSchedulerOptions) *TrashScheduler {
	interval := opts.CheckInterval
	if interval <= 0 {
		interval = DefaultTrashCheckInterval
	}
	retention := opts.Retention
	if retention <= 0 {
		retention = DefaultTrashRetention
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	return &TrashScheduler{
		repo:      opts.Repo,
		settings:  opts.Settings,
		interval:  interval,
		retention: retention,
		clock:     clock,
		onPurged:  opts.OnPurged,
		onError:   opts.OnError,
	}
}

/**
 * EffectiveRetention 返回当前生效的回收站保留时长（优先动态读取 settings.Service 中的配置）。
 * @returns 当前生效的保留时长。
 */
func (s *TrashScheduler) EffectiveRetention() time.Duration {
	if s.settings != nil {
		if hours := s.settings.TrashRetentionHours(); hours > 0 {
			return time.Duration(hours) * time.Hour
		}
	}
	return s.retention
}

/**
 * PurgeOnce 同步执行一次过期回收站扫描与物理清理（deleted_at <= now - retention）。
 * @param ctx 上下文对象。
 * @returns 本次清理的统计结果与可能的错误。
 */
func (s *TrashScheduler) PurgeOnce(ctx context.Context) (domain.CleanupResult, error) {
	if s.repo == nil {
		return domain.CleanupResult{}, nil
	}
	cutoff := s.clock().UTC().Add(-s.EffectiveRetention())
	res, err := s.repo.PurgeExpiredTrash(ctx, cutoff)
	if err != nil {
		if s.onError != nil {
			s.onError(err)
		}
		return domain.CleanupResult{}, err
	}
	if res.Count > 0 && s.onPurged != nil {
		s.onPurged(int64(res.Count))
	}
	return res, nil
}

/**
 * Run 在当前 goroutine 中运行后台回收站定时清理循环直至 ctx 取消。
 * 入口立即执行一次补扫，再进入低频 Ticker 等待。
 * @param ctx 控制生命周期的上下文。
 */
func (s *TrashScheduler) Run(ctx context.Context) {
	_, _ = s.PurgeOnce(ctx)

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.PurgeOnce(ctx)
		}
	}
}

/**
 * Start 在独立后台 goroutine 中启动回收站定时清理调度器（幂等调用）。
 * @param ctx 上级上下文，取消时自动停止调度器。
 */
func (s *TrashScheduler) Start(ctx context.Context) {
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
 * Stop 优雅停止后台回收站清理调度器并等待协程安全退出（支持幂等多次调用）。
 */
func (s *TrashScheduler) Stop() {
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
