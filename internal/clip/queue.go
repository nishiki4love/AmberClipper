package clip

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

/**
 * QueueServiceOptions 配置顺序粘贴队列领域服务的全部外部依赖与可选时钟。
 */
type QueueServiceOptions struct {
	/** Repo 为持久化队列仓储（通常为 storage.Store.Queue()）。 */
	Repo domain.PasteQueueRepository
	/** Paster 为多策略粘贴执行器，用于出队粘贴与全部合并粘贴。 */
	Paster *PasteExecutor
	/** Bridge 为 macOS 原生系统桥接，用于出队直贴后附加 Tab 或回车键。 */
	Bridge macbridge.Bridge
	/** Settings 为偏好设置服务，用于读取与持久化 FIFO/LIFO、附加按键、自动入队、暂停与分隔符。 */
	Settings *settings.Service
	/** Clock 为可选时钟注入点，默认使用 time.Now。 */
	Clock func() time.Time
	/** SuffixKeyDelay 为模拟 ⌘V 粘贴完成后发送附加按键（Tab/↵）前的短暂间隔，测试可设 0 或禁用。 */
	SuffixKeyDelay time.Duration
	/** DisableSuffixDelay 为 true 时跳过附加按键前等待，用于高速确定性单元测试。 */
	DisableSuffixDelay bool
}

/**
 * QueuePasteResult 封装单次顺序出队粘贴的执行结果，包含出队条目、粘贴结果及是否附加了后缀按键。
 */
type QueuePasteResult struct {
	Item        domain.PasteQueueItem
	Paste       PasteResult
	SuffixSent  bool
	SuffixKey   domain.PasteQueueSuffixKey
	Remaining   int
	CanUndoMore bool
}

/**
 * dequeuedChecker 为可选仓储能力接口，便于判断当前是否存在可撤销的已出队记录。
 */
type dequeuedChecker interface {
	HasDequeued(ctx context.Context) (bool, error)
}

/**
 * QueueService 封装顺序粘贴队列（F-09）的全部核心业务逻辑：
 * 1. 单条、多选批量与按换行/逗号/Tab 拆分入队，强制过滤敏感凭证防泄露；
 * 2. 自动入队钩子（仅在 AutoEnqueue && !Paused 且非敏感凭证时生效）；
 * 3. FIFO / LIFO 出队粘贴、粘贴后自动附加 Tab / ↵（无辅助功能权限平滑降级不报错）；
 * 4. 拖拽重排、单条移除、暂停/继续、撤销上一次出队回队头、全部合并粘贴与清空；
 * 5. 并发安全的锁外事件广播（QueueSnapshot），实时驱动底栏 QueueCount 与边缘悬浮胶囊。
 */
type QueueService struct {
	repo           domain.PasteQueueRepository
	paster         *PasteExecutor
	bridge         macbridge.Bridge
	settings       *settings.Service
	clock          func() time.Time
	suffixKeyDelay time.Duration

	opMu         sync.Mutex
	mu           sync.RWMutex
	fallbackCfg  domain.PasteQueueSettings
	localUndoCnt int

	subMu       sync.RWMutex
	nextSubID   int
	subscribers map[int]func(domain.QueueSnapshot)
}

/**
 * NewQueueService 创建顺序粘贴队列领域服务实例。
 * @param opts 仓储、粘贴器、原生桥接与设置依赖。
 * @returns 初始化完成的 QueueService 指针。
 */
func NewQueueService(opts QueueServiceOptions) *QueueService {
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	delay := opts.SuffixKeyDelay
	if opts.DisableSuffixDelay {
		delay = 0
	} else if delay <= 0 {
		delay = 25 * time.Millisecond
	}

	cfg := domain.DefaultPasteQueueSettings()
	if opts.Settings != nil {
		cfg = opts.Settings.PasteQueueSettings()
	}

	return &QueueService{
		repo:           opts.Repo,
		paster:         opts.Paster,
		bridge:         opts.Bridge,
		settings:       opts.Settings,
		clock:          clock,
		suffixKeyDelay: delay,
		fallbackCfg:    cfg,
		subscribers:    make(map[int]func(domain.QueueSnapshot)),
	}
}

/**
 * Subscribe 注册顺序粘贴队列状态快照监听器，返回幂等取消订阅函数。
 * 回调始终在释放内部锁之后触发，避免 UI 线程投递或回调内读状态死锁。
 * @param fn 队列快照回调函数。
 * @returns 取消订阅清理函数。
 */
func (s *QueueService) Subscribe(fn func(domain.QueueSnapshot)) func() {
	if fn == nil {
		return func() {}
	}
	s.subMu.Lock()
	id := s.nextSubID
	s.nextSubID++
	s.subscribers[id] = fn
	s.subMu.Unlock()

	return func() {
		s.subMu.Lock()
		delete(s.subscribers, id)
		s.subMu.Unlock()
	}
}

/**
 * EnqueueItem 将单条剪贴板记录加入顺序粘贴队列；敏感凭证（IsSecret）与私密分组条目（IsEncrypted）将被安全跳过并返回 0。
 * @param ctx 上下文对象。
 * @param item 待入队的剪贴板记录。
 * @returns 实际入队条数（0 或 1）及可能的错误。
 */
func (s *QueueService) EnqueueItem(ctx context.Context, item domain.ClipItem) (int, error) {
	return s.EnqueueItems(ctx, []domain.ClipItem{item})
}

/**
 * EnqueueItems 将多条剪贴板记录按顺序批量加入队列，强制跳过全部敏感凭证（IsSecret）、私密分组条目（IsEncrypted）与无效空条目。
 * @param ctx 上下文对象。
 * @param items 待入队的剪贴板条目切片。
 * @returns 实际成功入队的条目数量及可能的错误。
 */
func (s *QueueService) EnqueueItems(ctx context.Context, items []domain.ClipItem) (int, error) {
	if s.repo == nil {
		return 0, fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}
	now := s.clock().UTC()
	batch := make([]domain.PasteQueueItem, 0, len(items))
	for _, it := range items {
		// 敏感凭证（密钥、私钥、JWT、证件号、银行卡）强制禁止进入持久化顺序队列。
		if it.IsSecret || it.ContentType == domain.ContentTypeSecret {
			continue
		}
		// 私密分组条目解密后只应停留在内存；队列表保存明文，入队等于把内容重新写回磁盘。
		if it.IsEncrypted {
			continue
		}
		qItem := clipItemToQueueItem(it, now)
		if strings.TrimSpace(qItem.ContentText) == "" && strings.TrimSpace(qItem.MediaPath) == "" {
			continue
		}
		batch = append(batch, qItem)
	}
	if len(batch) == 0 {
		return 0, nil
	}

	s.opMu.Lock()
	err := s.repo.Enqueue(ctx, batch)
	s.opMu.Unlock()
	if err != nil {
		return 0, err
	}

	s.broadcastSnapshot(ctx)
	return len(batch), nil
}

/**
 * EnqueueSplitText 将单段文本按指定分隔符（换行、逗号或 Tab）拆分为多条非空片段顺序入队。
 * @param ctx 上下文对象。
 * @param text 原始多段文本。
 * @param delimiter 拆分分隔符策略（newline / comma / tab）。
 * @returns 实际拆出并入队的条数及可能的错误。
 */
func (s *QueueService) EnqueueSplitText(ctx context.Context, text string, delimiter domain.QueueSplitDelimiter) (int, error) {
	if s.repo == nil {
		return 0, fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}
	if !delimiter.Valid() {
		return 0, fmt.Errorf("%w: invalid split delimiter %q", domain.ErrInvalidArgument, delimiter)
	}

	parts := splitTextForQueue(text, delimiter)
	if len(parts) == 0 {
		return 0, nil
	}

	now := s.clock().UTC()
	batch := make([]domain.PasteQueueItem, 0, len(parts))
	for _, part := range parts {
		batch = append(batch, domain.PasteQueueItem{
			PayloadType: domain.ContentTypeText,
			Title:       truncateSingleLine(part, 48),
			ContentText: part,
			Status:      domain.PasteQueueStatusPending,
			CreatedAt:   now,
		})
	}

	s.opMu.Lock()
	err := s.repo.Enqueue(ctx, batch)
	s.opMu.Unlock()
	if err != nil {
		return 0, err
	}

	s.broadcastSnapshot(ctx)
	return len(batch), nil
}

/**
 * HandleAutoEnqueue 响应剪贴板监听引擎的新条目捕获回调：
 * 仅当配置开启 AutoEnqueue、队列未处于 Paused 暂停态且条目非敏感凭证时自动入队。
 * @param ctx 上下文对象。
 * @param item 监听引擎捕获的最新剪贴板条目。
 * @returns 是否成功自动入队及可能的错误。
 */
func (s *QueueService) HandleAutoEnqueue(ctx context.Context, item domain.ClipItem) (bool, error) {
	cfg := s.currentConfig()
	if !cfg.AutoEnqueue || cfg.Paused {
		return false, nil
	}
	if item.IsSecret || item.ContentType == domain.ContentTypeSecret {
		return false, nil
	}
	added, err := s.EnqueueItem(ctx, item)
	return added > 0, err
}

/**
 * PasteNext 按当前出队顺序（FIFO 取队首或 LIFO 取队尾）出队一条记录并执行粘贴：
 * 1. 若队列为空返回 domain.ErrQueueEmpty；
 * 2. 通过 PasteExecutor 执行直接粘贴或降级复制；
 * 3. 在仓储中标记该条目为 dequeued（支持撤销出队）；
 * 4. 若配置了附加按键（tab / enter）且本次成功执行了直接粘贴，则通过 bridge.SimulateKey 发送按键，
 *    缺少辅助功能权限返回 ErrAccessibilityDenied 时平滑降级且不阻断成功流程。
 * @param ctx 上下文对象。
 * @returns 出队条目、粘贴结果与附加按键状态。
 */
func (s *QueueService) PasteNext(ctx context.Context) (*domain.PasteQueueItem, error) {
	res, err := s.PasteNextWithResult(ctx, PasteOptions{})
	if err != nil {
		return nil, err
	}
	itemCopy := res.Item
	return &itemCopy, nil
}

/**
 * PasteNextWithResult 执行一次顺序或倒序出队粘贴，并返回包含降级与附加按键详情的完整结果。
 * @param ctx 上下文对象。
 * @param pasteOpts 透传给 PasteExecutor 的可选单次粘贴选项。
 * @returns 完整的 QueuePasteResult 及可能的错误。
 */
func (s *QueueService) PasteNextWithResult(ctx context.Context, pasteOpts PasteOptions) (QueuePasteResult, error) {
	if s.repo == nil {
		return QueuePasteResult{}, fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}

	s.opMu.Lock()
	pending, err := s.repo.ListPending(ctx)
	if err != nil {
		s.opMu.Unlock()
		return QueuePasteResult{}, err
	}
	if len(pending) == 0 {
		s.opMu.Unlock()
		return QueuePasteResult{}, domain.ErrQueueEmpty
	}

	cfg := s.currentConfig()
	target := pending[0]
	if cfg.Order == domain.PasteQueueOrderLIFO {
		target = pending[len(pending)-1]
	}

	var pasteRes PasteResult
	if s.paster != nil {
		clipItem := queueItemToClipItem(target)
		pRes, pErr := s.paster.PasteItem(ctx, clipItem, pasteOpts)
		if pErr != nil {
			s.opMu.Unlock()
			return QueuePasteResult{}, pErr
		}
		pasteRes = pRes
	}

	now := s.clock().UTC()
	if err := s.repo.MarkDequeued(ctx, target.ID, now); err != nil {
		s.opMu.Unlock()
		return QueuePasteResult{}, err
	}
	s.mu.Lock()
	s.localUndoCnt++
	s.mu.Unlock()
	s.opMu.Unlock()

	target.Status = domain.PasteQueueStatusDequeued
	target.DequeuedAt = &now

	// 仅在实际执行了直接粘贴且配置了 Tab 或回车附加按键时发送模拟按键，无 AX 权限时平滑降级。
	suffixSent := false
	if pasteRes.Action == PasteActionPasted && s.bridge != nil &&
		(cfg.SuffixKey == domain.PasteQueueSuffixTab || cfg.SuffixKey == domain.PasteQueueSuffixEnter) {
		if s.suffixKeyDelay > 0 {
			timer := time.NewTimer(s.suffixKeyDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		keyName := "tab"
		if cfg.SuffixKey == domain.PasteQueueSuffixEnter {
			keyName = "return"
		}
		if keyErr := s.bridge.SimulateKey(keyName); keyErr == nil {
			suffixSent = true
		} else if !errors.Is(keyErr, macbridge.ErrAccessibilityDenied) {
			// 非权限类按键异常同样不回滚已完成的出队粘贴，仅标记未发送后缀键。
			suffixSent = false
		}
	}

	snap := s.broadcastSnapshot(ctx)
	return QueuePasteResult{
		Item:        target,
		Paste:       pasteRes,
		SuffixSent:  suffixSent,
		SuffixKey:   cfg.SuffixKey,
		Remaining:   snap.Count,
		CanUndoMore: snap.CanUndo,
	}, nil
}

/**
 * UndoLastDequeue 撤销最近一次出队操作，将该条目恢复回队头待出队位置并广播最新快照。
 * 若没有可撤销记录，返回 domain.ErrNotFound。
 * @param ctx 上下文对象。
 * @returns 恢复后的队列条目及可能的错误。
 */
func (s *QueueService) UndoLastDequeue(ctx context.Context) (*domain.PasteQueueItem, error) {
	if s.repo == nil {
		return nil, fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}
	s.opMu.Lock()
	restored, err := s.repo.RestoreLastDequeued(ctx)
	if err == nil {
		s.mu.Lock()
		if s.localUndoCnt > 0 {
			s.localUndoCnt--
		}
		s.mu.Unlock()
	}
	s.opMu.Unlock()
	if err != nil {
		return nil, err
	}

	s.broadcastSnapshot(ctx)
	return restored, nil
}

/**
 * MergePasteAll 按当前 MergeSeparator 将队列中全部待出队文本项合并后执行一次粘贴并清空队列。
 * 当处于 LIFO 倒序模式时，合并顺序同样遵循当前出队顺序。
 * @param ctx 上下文对象。
 * @returns 合并粘贴的执行结果与可能的错误（空队列返回 domain.ErrQueueEmpty）。
 */
func (s *QueueService) MergePasteAll(ctx context.Context) (PasteResult, error) {
	return s.MergePasteAllWithOptions(ctx, PasteOptions{ForcePlainText: true})
}

/**
 * MergePasteAllWithOptions 支持传入自定义粘贴选项的全部待出队项合并粘贴并清空队列。
 * @param ctx 上下文对象。
 * @param pasteOpts 单次粘贴选项。
 * @returns 合并粘贴的执行结果及可能的错误。
 */
func (s *QueueService) MergePasteAllWithOptions(ctx context.Context, pasteOpts PasteOptions) (PasteResult, error) {
	if s.repo == nil {
		return PasteResult{}, fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}

	s.opMu.Lock()
	pending, err := s.repo.ListPending(ctx)
	if err != nil {
		s.opMu.Unlock()
		return PasteResult{}, err
	}
	if len(pending) == 0 {
		s.opMu.Unlock()
		return PasteResult{}, domain.ErrQueueEmpty
	}

	cfg := s.currentConfig()
	ordered := pending
	if cfg.Order == domain.PasteQueueOrderLIFO {
		ordered = make([]domain.PasteQueueItem, len(pending))
		for i := range pending {
			ordered[i] = pending[len(pending)-1-i]
		}
	}

	parts := make([]string, 0, len(ordered))
	for _, it := range ordered {
		text := it.ContentText
		if text == "" {
			text = it.Title
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		s.opMu.Unlock()
		return PasteResult{}, fmt.Errorf("%w: paste queue has no mergeable text items", domain.ErrInvalidArgument)
	}

	merged := strings.Join(parts, cfg.MergeSeparator)
	var pasteRes PasteResult
	if s.paster != nil {
		synthetic := domain.ClipItem{
			ContentType: domain.ContentTypeText,
			Title:       truncateSingleLine(merged, 48),
			ContentText: merged,
			ContentHash: ComputeContentHash(domain.ContentTypeText, merged, "", nil, nil),
		}
		pRes, pErr := s.paster.PasteItem(ctx, synthetic, pasteOpts)
		if pErr != nil {
			s.opMu.Unlock()
			return PasteResult{}, pErr
		}
		pasteRes = pRes
	}

	if err := s.repo.ClearAll(ctx); err != nil {
		s.opMu.Unlock()
		return PasteResult{}, err
	}
	s.mu.Lock()
	s.localUndoCnt = 0
	s.mu.Unlock()
	s.opMu.Unlock()

	s.broadcastSnapshot(ctx)
	return pasteRes, nil
}

/**
 * Remove 从队列中移除指定主键的单条待出队项并广播最新快照。
 */
func (s *QueueService) Remove(ctx context.Context, id int64) error {
	if s.repo == nil {
		return fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}
	s.opMu.Lock()
	err := s.repo.Remove(ctx, id)
	s.opMu.Unlock()
	if err != nil {
		return err
	}
	s.broadcastSnapshot(ctx)
	return nil
}

/**
 * Reorder 按悬浮胶囊拖拽后的主键顺序持久化重排待出队列表并广播最新快照。
 */
func (s *QueueService) Reorder(ctx context.Context, orderedIDs []int64) error {
	if s.repo == nil {
		return fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}
	s.opMu.Lock()
	err := s.repo.Reorder(ctx, orderedIDs)
	s.opMu.Unlock()
	if err != nil {
		return err
	}
	s.broadcastSnapshot(ctx)
	return nil
}

/**
 * Clear 彻底清空队列中的全部待出队与已出队记录并广播空快照。
 */
func (s *QueueService) Clear(ctx context.Context) error {
	if s.repo == nil {
		return fmt.Errorf("%w: paste queue repository is nil", domain.ErrInvalidArgument)
	}
	s.opMu.Lock()
	err := s.repo.ClearAll(ctx)
	if err == nil {
		s.mu.Lock()
		s.localUndoCnt = 0
		s.mu.Unlock()
	}
	s.opMu.Unlock()
	if err != nil {
		return err
	}
	s.broadcastSnapshot(ctx)
	return nil
}

/**
 * SetPaused 切换队列暂停或继续状态并持久化偏好设置。
 */
func (s *QueueService) SetPaused(ctx context.Context, paused bool) error {
	return s.updateConfig(ctx, func(cfg *domain.PasteQueueSettings) {
		cfg.Paused = paused
	})
}

/**
 * SetOrder 切换出队顺序策略（FIFO / LIFO）并持久化偏好设置。
 */
func (s *QueueService) SetOrder(ctx context.Context, order domain.PasteQueueOrder) error {
	if !order.Valid() {
		return fmt.Errorf("%w: invalid queue order %q", domain.ErrInvalidArgument, order)
	}
	return s.updateConfig(ctx, func(cfg *domain.PasteQueueSettings) {
		cfg.Order = order
	})
}

/**
 * SetSuffixKey 切换每次出队粘贴后自动附加的键盘按键（none / tab / enter）并持久化。
 */
func (s *QueueService) SetSuffixKey(ctx context.Context, key domain.PasteQueueSuffixKey) error {
	if !key.Valid() {
		return fmt.Errorf("%w: invalid suffix key %q", domain.ErrInvalidArgument, key)
	}
	return s.updateConfig(ctx, func(cfg *domain.PasteQueueSettings) {
		cfg.SuffixKey = key
	})
}

/**
 * SetAutoEnqueue 开启或关闭新复制条目自动入队开关并持久化。
 */
func (s *QueueService) SetAutoEnqueue(ctx context.Context, enabled bool) error {
	return s.updateConfig(ctx, func(cfg *domain.PasteQueueSettings) {
		cfg.AutoEnqueue = enabled
	})
}

/**
 * Snapshot 查询当前待出队列表、条数、是否可撤销以及队列配置快照。
 * @param ctx 上下文对象。
 * @returns 完整的 domain.QueueSnapshot 及可能的仓储查询错误。
 */
func (s *QueueService) Snapshot(ctx context.Context) (domain.QueueSnapshot, error) {
	if s.repo == nil {
		return domain.QueueSnapshot{
			Items:    []domain.PasteQueueItem{},
			Settings: s.currentConfig(),
		}, nil
	}

	s.opMu.Lock()
	items, err := s.repo.ListPending(ctx)
	if err != nil {
		s.opMu.Unlock()
		return domain.QueueSnapshot{}, err
	}
	canUndo := false
	if checker, ok := s.repo.(dequeuedChecker); ok {
		if has, hErr := checker.HasDequeued(ctx); hErr == nil {
			canUndo = has
		}
	} else {
		s.mu.RLock()
		canUndo = s.localUndoCnt > 0
		s.mu.RUnlock()
	}
	s.opMu.Unlock()

	if items == nil {
		items = []domain.PasteQueueItem{}
	}
	return domain.QueueSnapshot{
		Items:    items,
		Count:    len(items),
		CanUndo:  canUndo,
		Settings: s.currentConfig(),
	}, nil
}

func (s *QueueService) updateConfig(ctx context.Context, mutate func(*domain.PasteQueueSettings)) error {
	next := s.currentConfig()
	mutate(&next)
	next = next.Normalize()

	if s.settings != nil {
		saved, err := s.settings.SetPasteQueueSettings(ctx, next)
		if err != nil {
			return err
		}
		next = saved
	}
	s.mu.Lock()
	s.fallbackCfg = next
	s.mu.Unlock()

	s.broadcastSnapshot(ctx)
	return nil
}

func (s *QueueService) currentConfig() domain.PasteQueueSettings {
	if s.settings != nil {
		return s.settings.PasteQueueSettings()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.fallbackCfg
}

func (s *QueueService) broadcastSnapshot(ctx context.Context) domain.QueueSnapshot {
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return domain.QueueSnapshot{}
	}

	s.subMu.RLock()
	callbacks := make([]func(domain.QueueSnapshot), 0, len(s.subscribers))
	for _, fn := range s.subscribers {
		callbacks = append(callbacks, fn)
	}
	s.subMu.RUnlock()

	for _, fn := range callbacks {
		copied := snap
		copied.Items = append([]domain.PasteQueueItem(nil), snap.Items...)
		fn(copied)
	}
	return snap
}

func clipItemToQueueItem(it domain.ClipItem, now time.Time) domain.PasteQueueItem {
	var clipID *int64
	if it.ID > 0 {
		idCopy := it.ID
		clipID = &idCopy
	}
	payloadType := it.ContentType
	if !payloadType.Valid() {
		payloadType = domain.ContentTypeText
	}
	title := strings.TrimSpace(it.Title)
	if title == "" {
		title = truncateSingleLine(it.ContentText, 48)
	}
	mediaPath := strings.TrimSpace(it.MediaOriginalPath)
	if mediaPath == "" {
		mediaPath = strings.TrimSpace(it.MediaThumbPath)
	}
	return domain.PasteQueueItem{
		ClipItemID:  clipID,
		PayloadType: payloadType,
		Title:       title,
		ContentText: it.ContentText,
		RichHTML:    it.RichHTML,
		MediaPath:   mediaPath,
		Status:      domain.PasteQueueStatusPending,
		CreatedAt:   now,
	}
}

func queueItemToClipItem(q domain.PasteQueueItem) domain.ClipItem {
	var id int64
	if q.ClipItemID != nil {
		id = *q.ClipItemID
	}
	ct := q.PayloadType
	if !ct.Valid() {
		ct = domain.ContentTypeText
	}
	return domain.ClipItem{
		ID:                id,
		ContentType:       ct,
		Title:             q.Title,
		ContentText:       q.ContentText,
		RichHTML:          q.RichHTML,
		MediaOriginalPath: q.MediaPath,
	}
}

/**
 * splitTextForQueue 按换行、中英文逗号或 Tab 拆分文本，清理首尾空白并过滤所有空片段。
 */
func splitTextForQueue(raw string, delimiter domain.QueueSplitDelimiter) []string {
	var pieces []string
	switch delimiter {
	case domain.QueueSplitComma:
		normalized := strings.ReplaceAll(raw, "，", ",")
		pieces = strings.Split(normalized, ",")
	case domain.QueueSplitTab:
		pieces = strings.Split(raw, "\t")
	default:
		normalized := strings.ReplaceAll(raw, "\r\n", "\n")
		normalized = strings.ReplaceAll(normalized, "\r", "\n")
		pieces = strings.Split(normalized, "\n")
	}

	out := make([]string, 0, len(pieces))
	for _, p := range pieces {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
