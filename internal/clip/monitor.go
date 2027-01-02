package clip

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/settings"
	"github.com/nishiki4love/AmberClipper/modules/macbridge"
)

const (
	/** DefaultPollInterval 为剪贴板变更计数的默认低功耗轮询周期（300ms）。 */
	DefaultPollInterval = 300 * time.Millisecond
	/** DefaultSelfWriteTTL 为内部回写哈希防回环缓存的默认存活时间。 */
	DefaultSelfWriteTTL = 3 * time.Second

	/** SystemPinboardBookmarks 为链接条目自动归入的系统预置分组名称。 */
	SystemPinboardBookmarks = "网页书签"
	/** SystemPinboardCodeColor 为代码与色值条目自动归入的系统预置分组名称。 */
	SystemPinboardCodeColor = "代码与色值"
)

/**
 * SavedMedia 描述图片落盘回调返回原图、缩略图路径及元数据信息。
 */
type SavedMedia struct {
	/** OriginalPath 为原图落盘后的本地路径。 */
	OriginalPath string
	/** ThumbPath 为缩略图落盘后的本地路径。 */
	ThumbPath string
	/** Width 为图像像素宽度。 */
	Width int
	/** Height 为图像像素高度。 */
	Height int
	/** ByteSize 为落盘图像字节大小。 */
	ByteSize int64
}

/**
 * MediaSaver 为图片落盘注入点，将剪贴板 PNG 字节流持久化至媒体目录并生成缩略图。
 */
type MediaSaver func(ctx context.Context, pngData []byte, contentHash string) (SavedMedia, error)

/**
 * ChangeEvent 表示剪贴板监听引擎成功收录或去重刷新一条记录后向外广播的事件。
 */
type ChangeEvent struct {
	/** Item 为入库或刷新后的最新剪贴板记录。 */
	Item domain.ClipItem
	/** Deduped 为 true 表示命中内容哈希去重，仅刷新了排序与时间。 */
	Deduped bool
	/** Classification 为本次采集对应的内容分类扩展元数据。 */
	Classification Classification
}

/**
 * SmartRuleMatcher 定义新收录非敏感内容自动匹配智能分组的可选评估接口（由 internal/smartrule.Engine 实现）。
 */
type SmartRuleMatcher interface {
	EvaluateFirst(ctx context.Context, item domain.ClipItem) (pinboardID int64, matched bool)
}

/**
 * MonitorOptions 配置剪贴板低功耗监听引擎的全部依赖与运行参数。
 */
type MonitorOptions struct {
	/** Bridge 为 macOS 原生系统桥接（测试时可注入 FakeBridge）。 */
	Bridge macbridge.Bridge
	/** Repo 为统一本地资料库仓储。 */
	Repo domain.ClipRepository
	/** Guard 为剪贴板隐私拦截器；传 nil 时自动使用默认隐私拦截器。 */
	Guard *privacy.Guard
	/** Settings 可选的偏好设置服务，用于动态读取敏感凭证销毁时长与智能分组开关。 */
	Settings *settings.Service
	/** SmartRules 可选的智能分组规则评估引擎，注入后接管新收录非敏感内容的自动归类。 */
	SmartRules SmartRuleMatcher
	/** MediaSaver 可选的图片落盘回调。 */
	MediaSaver MediaSaver
	/** PollInterval 轮询间隔，非正值时默认采用 300ms。 */
	PollInterval time.Duration
	/** SelfWriteTTL 自身回写哈希抑制有效期，非正值时默认采用 3s。 */
	SelfWriteTTL time.Duration
	/** Clock 可注入时钟函数，默认使用 time.Now。 */
	Clock func() time.Time
	/** OnItem 可选的初始事件回调，在监听锁外触发以便上层安全切回 UI 线程。 */
	OnItem func(ChangeEvent)
	/** OnItemCaptured 可选的新条目捕获回调（常用于挂载顺序粘贴队列自动入队），自动跳过敏感凭证并在锁外触发。 */
	OnItemCaptured func(domain.ClipItem)
	/** OnError 轮询或入库遇到错误时的可选回调。 */
	OnError func(error)
}

/**
 * Monitor 实现低功耗剪贴板后台监听引擎：
 * 1. 仅轮询 PasteboardChangeCount()，计数未变化时零额外桥接调用、零内存分配。
 * 2. 通过 changeCount + 近期哈希 + TransientType 三重机制抑制自身回写死循环。
 * 3. 串联隐私过滤、10 类自动分类、SHA-256 去重哈希、系统预置分组自动归类、图片落盘与 UI 事件通知。
 */
type Monitor struct {
	bridge         macbridge.Bridge
	repo           domain.ClipRepository
	guard          *privacy.Guard
	settings       *settings.Service
	smartRules     SmartRuleMatcher
	mediaSaver     MediaSaver
	pollInterval   time.Duration
	selfWriteTTL   time.Duration
	clock          func() time.Time
	onItemCaptured func(domain.ClipItem)
	onError        func(error)

	pollMu            sync.Mutex
	mu                sync.Mutex
	lastChangeCount   int64
	suppressedCounts  map[int64]struct{}
	recentSelfHashes  map[string]time.Time
	selfWritesActive  int
	selfWriteGen      uint64
	systemPinboardIDs map[string]int64
	pinboardsLoaded   bool
	/** failedCount 为最近一次没能入库的剪贴板变更计数，0 表示没有，供 RetryFailed 重新收录。 */
	failedCount int64
	running     bool
	cancelFunc  context.CancelFunc
	doneCh      chan struct{}

	subMu       sync.RWMutex
	nextSubID   int
	subscribers map[int]func(ChangeEvent)
}

/**
 * NewMonitor 创建剪贴板低功耗监听引擎，并记录启动瞬间的初始剪贴板变更计数以避免重复采集旧数据。
 * @param opts 监听引擎依赖与配置选项。
 * @returns 初始化完成的 Monitor 实例。
 */
func NewMonitor(opts MonitorOptions) *Monitor {
	interval := opts.PollInterval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	selfTTL := opts.SelfWriteTTL
	if selfTTL <= 0 {
		selfTTL = DefaultSelfWriteTTL
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	guard := opts.Guard
	if guard == nil {
		guard = privacy.NewGuard(opts.Settings)
	}

	var initialCount int64
	if opts.Bridge != nil {
		initialCount = opts.Bridge.PasteboardChangeCount()
	}

	m := &Monitor{
		bridge:            opts.Bridge,
		repo:              opts.Repo,
		guard:             guard,
		settings:          opts.Settings,
		smartRules:        opts.SmartRules,
		mediaSaver:        opts.MediaSaver,
		pollInterval:      interval,
		selfWriteTTL:      selfTTL,
		clock:             clock,
		onItemCaptured:    opts.OnItemCaptured,
		onError:           opts.OnError,
		lastChangeCount:   initialCount,
		suppressedCounts:  make(map[int64]struct{}),
		recentSelfHashes:  make(map[string]time.Time),
		systemPinboardIDs: make(map[string]int64),
		subscribers:       make(map[int]func(ChangeEvent)),
	}
	if opts.OnItem != nil {
		m.Subscribe(opts.OnItem)
	}
	return m
}

/**
 * Subscribe 注册新条目入库或去重刷新监听器，返回幂等取消订阅函数。
 * 回调始终在内部锁外触发，避免上层 UI 线程切换或回调内读取状态发生死锁。
 * @param fn 事件回调函数。
 * @returns 取消订阅函数。
 */
func (m *Monitor) Subscribe(fn func(ChangeEvent)) func() {
	if fn == nil {
		return func() {}
	}
	m.subMu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subscribers[id] = fn
	m.subMu.Unlock()

	return func() {
		m.subMu.Lock()
		delete(m.subscribers, id)
		m.subMu.Unlock()
	}
}

/**
 * SetSmartRuleMatcher 动态注入或替换智能分组自动归类评估引擎（并发安全）。
 * @param matcher 智能规则匹配器，传 nil 时回退内置系统预置分组匹配。
 */
func (m *Monitor) SetSmartRuleMatcher(matcher SmartRuleMatcher) {
	m.mu.Lock()
	m.smartRules = matcher
	m.mu.Unlock()
}

/**
 * BeginSelfWrite 在自身写入剪贴板之前登记，返回的函数须在 MarkSelfWrite 之后调用一次（重复调用无效果）。
 *
 * 写入与登记变更计数之间存在空隙，后台轮询落在这段时间会把自身写入当成外部复制。私密分组的内容一旦这样被收录，
 * 就会以明文落盘。图片经系统剪贴板往返后字节可能变化，只靠内容哈希拦不住，所以写入期间的轮询直接作废，
 * 且不推进游标，下一轮会看到已登记的变更计数。
 */
func (m *Monitor) BeginSelfWrite() func() {
	m.mu.Lock()
	m.selfWritesActive++
	m.selfWriteGen++
	m.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			m.selfWritesActive--
			m.mu.Unlock()
		})
	}
}

/**
 * MarkSelfWrite 记录一次由 AmberClipper 自身执行的剪贴板回写，防止监听引擎将其误采为新的外部复制。
 * @param changeCount 回写完成后系统剪贴板的变更计数（传 <= 0 时仅记录哈希）。
 * @param contentHash 回写内容对应的 SHA-256 哈希（可为空）。
 */
func (m *Monitor) MarkSelfWrite(changeCount int64, contentHash string) {
	now := m.clock()
	m.mu.Lock()
	if changeCount > 0 {
		m.suppressedCounts[changeCount] = struct{}{}
	}
	if trimmed := strings.TrimSpace(contentHash); trimmed != "" {
		m.recentSelfHashes[trimmed] = now.Add(m.selfWriteTTL)
	}
	m.pruneSelfHashesLocked(now)
	m.mu.Unlock()
}

/**
 * PollOnce 执行单次低功耗检查周期：
 * 1. 首先仅读取 PasteboardChangeCount()，若与上次相同则立即返回 (nil, nil)，零额外调用与分配。
 * 2. 若命中自身回写记录的 changeCount，则同步游标并直接跳过快照读取。
 * 3. 读取完整快照，依次执行隐私拦截、分类、哈希计算、防回环校验、图片落盘、自动分组与仓储写入。
 * @param ctx 上下文对象。
 * @returns 成功收录或去重刷新时返回 ChangeEvent 指针；无变化或被拦截时返回 nil。
 */
func (m *Monitor) PollOnce(ctx context.Context) (*ChangeEvent, error) {
	if m.bridge == nil || m.repo == nil {
		return nil, nil
	}

	m.pollMu.Lock()
	defer m.pollMu.Unlock()

	m.mu.Lock()
	if m.selfWritesActive > 0 {
		m.mu.Unlock()
		return nil, nil
	}
	writeGen := m.selfWriteGen
	m.mu.Unlock()

	cc := m.bridge.PasteboardChangeCount()

	m.mu.Lock()
	if cc == m.lastChangeCount {
		m.mu.Unlock()
		return nil, nil
	}
	if _, selfWrite := m.suppressedCounts[cc]; selfWrite {
		delete(m.suppressedCounts, cc)
		m.lastChangeCount = cc
		m.mu.Unlock()
		return nil, nil
	}
	m.mu.Unlock()

	snap, err := m.bridge.ReadPasteboardSnapshot()
	if err != nil {
		if m.onError != nil {
			m.onError(err)
		}
		return nil, err
	}

	effectiveCC := cc
	if snap.ChangeCount > effectiveCC {
		effectiveCC = snap.ChangeCount
	}
	m.mu.Lock()
	if m.selfWriteGen != writeGen {
		// 读取快照期间发生过自身写入，无法确认快照属于谁，留给下一轮按变更计数判断。
		m.mu.Unlock()
		return nil, nil
	}
	if _, selfWrite := m.suppressedCounts[effectiveCC]; selfWrite {
		delete(m.suppressedCounts, effectiveCC)
		m.lastChangeCount = effectiveCC
		m.mu.Unlock()
		return nil, nil
	}
	prevCC := m.lastChangeCount
	m.lastChangeCount = effectiveCC
	m.mu.Unlock()
	// 监听在入库途中被停止（例如开始迁移资料库）时退回游标，恢复监听后会重新收录，不会漏掉这次复制。
	rewindIfStopped := func() {
		if ctx.Err() == nil {
			return
		}
		m.mu.Lock()
		if m.lastChangeCount == effectiveCC {
			m.lastChangeCount = prevCC
		}
		m.mu.Unlock()
	}

	noteFailed := func() {
		m.mu.Lock()
		m.failedCount = effectiveCC
		m.mu.Unlock()
		rewindIfStopped()
	}

	// 1. 隐私拦截器强制过滤（Concealed / Transient / AutoGenerated / 密码管理器忽略名单）。
	if decision := m.guard.ShouldIgnore(snap); decision.Blocked {
		return nil, nil
	}

	// 2. 跳过空快照（无文本、无图片、无文件）。
	if strings.TrimSpace(snap.Text) == "" && len(snap.ImagePNG) == 0 && len(snap.FileURLs) == 0 {
		return nil, nil
	}

	// 3. 10 类内容自动分类。
	cls := Classify(snap)
	contentText := snap.Text
	if (cls.ContentType == domain.ContentTypeFile || cls.ContentType == domain.ContentTypeFolder) && strings.TrimSpace(contentText) == "" {
		contentText = strings.Join(cls.FilePaths, "\n")
	}

	// 4. 计算确定性 SHA-256 去重哈希，并校验近期自身回写哈希防回环。
	contentHash := ComputeContentHash(cls.ContentType, contentText, snap.HTML, snap.ImagePNG, cls.FilePaths)
	now := m.clock()
	if m.consumeSelfWriteHash(contentHash, now) {
		return nil, nil
	}

	// 5. 组装领域实体元数据。
	item := domain.ClipItem{
		ContentType:    cls.ContentType,
		Title:          cls.Title,
		ContentText:    contentText,
		ContentHash:    contentHash,
		SourceApp:      strings.TrimSpace(snap.FrontmostAppName),
		SourceBundleID: strings.TrimSpace(snap.FrontmostBundleID),
		SourceType:     domain.SourceTypeSystemCopy,
		ImageWidth:     cls.ImageWidth,
		ImageHeight:    cls.ImageHeight,
		CharCount:      utf8.RuneCountInString(contentText),
		CreatedAt:      now,
		LastCopiedAt:   now,
	}

	if cls.ContentType == domain.ContentTypeRichText {
		item.RichHTML = snap.HTML
		item.ByteSize = int64(len(contentText) + len(snap.HTML))
	} else if cls.ContentType == domain.ContentTypeLink && strings.TrimSpace(snap.HTML) != "" {
		// 保留浏览器复制链接附带的锚文本 HTML，便于链接卡片优先渲染人类可读摘要。
		item.RichHTML = snap.HTML
		item.ByteSize = int64(len(contentText))
	} else if cls.ContentType == domain.ContentTypeImage {
		item.ByteSize = int64(len(snap.ImagePNG))
	} else {
		item.ByteSize = int64(len(contentText))
	}

	// 6. 敏感凭证标记与动态过期时间计算。
	if cls.ContentType == domain.ContentTypeSecret {
		item.IsSecret = true
		ttl := domain.SecretTTL90
		if m.settings != nil {
			ttl = m.settings.Current().SecretTTLSeconds
		}
		item.ExpiresAt = privacy.CalculateSecretExpiry(now, ttl)
	}

	// 7. 自动归入智能分组（强制跳过敏感凭证；受 SmartRuleAutoAssign 开关控制）。
	autoAssign := true
	if m.settings != nil {
		autoAssign = m.settings.Current().SmartRuleAutoAssign
	}
	if autoAssign && !item.IsSecret && cls.ContentType != domain.ContentTypeSecret {
		m.mu.Lock()
		matcher := m.smartRules
		m.mu.Unlock()
		if matcher != nil {
			if boardID, ok := matcher.EvaluateFirst(ctx, item); ok && boardID > 0 {
				idCopy := boardID
				item.PinboardID = &idCopy
			}
		} else if boardID, ok := m.resolveAutoPinboardID(ctx, cls.ContentType); ok {
			idCopy := boardID
			item.PinboardID = &idCopy
		}
	}

	// 8. 若为图片且注入了 MediaSaver，先按哈希检查是否已存在已落盘记录，避免重复编码缩略图与写盘。
	if cls.ContentType == domain.ContentTypeImage && m.mediaSaver != nil {
		needSave := true
		if existing, findErr := m.repo.FindByHash(ctx, contentHash); findErr == nil && existing != nil && existing.MediaOriginalPath != "" {
			needSave = false
			item.MediaOriginalPath = existing.MediaOriginalPath
			item.MediaThumbPath = existing.MediaThumbPath
			if existing.ImageWidth > 0 {
				item.ImageWidth = existing.ImageWidth
			}
			if existing.ImageHeight > 0 {
				item.ImageHeight = existing.ImageHeight
			}
			if existing.ByteSize > 0 {
				item.ByteSize = existing.ByteSize
			}
		}
		if needSave {
			saved, saveErr := m.mediaSaver(ctx, snap.ImagePNG, contentHash)
			if saveErr != nil {
				noteFailed()
				if m.onError != nil {
					m.onError(saveErr)
				}
				return nil, saveErr
			}
			item.MediaOriginalPath = saved.OriginalPath
			item.MediaThumbPath = saved.ThumbPath
			if saved.Width > 0 {
				item.ImageWidth = saved.Width
			}
			if saved.Height > 0 {
				item.ImageHeight = saved.Height
			}
			if saved.ByteSize > 0 {
				item.ByteSize = saved.ByteSize
			}
		}
		if item.ImageWidth > 0 && item.ImageHeight > 0 {
			item.Title = buildImageTitle(item.ImageWidth, item.ImageHeight)
		}
	}

	// 9. 按内容哈希去重写入仓储。
	deduped, err := m.repo.UpsertByHash(ctx, &item)
	if err != nil {
		noteFailed()
		if m.onError != nil {
			m.onError(err)
		}
		return nil, err
	}

	ev := ChangeEvent{
		Item:           item,
		Deduped:        deduped,
		Classification: cls,
	}
	m.notifySubscribers(ev)
	return &ev, nil
}

/**
 * RetryFailed 让最近一次没能入库的复制在下一轮重新收录，供资料库恢复可用之后调用。
 * 剪贴板已经换成别的内容时，原来的内容无从取回。
 * @returns 是否会重新收录。
 */
func (m *Monitor) RetryFailed() bool {
	if m.bridge == nil {
		return false
	}
	current := m.bridge.PasteboardChangeCount()
	m.mu.Lock()
	defer m.mu.Unlock()
	failed := m.failedCount
	m.failedCount = 0
	if failed == 0 || m.lastChangeCount != failed || current != failed {
		return false
	}
	m.lastChangeCount = failed - 1
	return true
}

/**
 * Run 在当前 goroutine 中按固定低功耗间隔轮询剪贴板变化，直至 ctx 被取消。
 * @param ctx 控制监听生命周期的上下文。
 */
func (m *Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = m.PollOnce(ctx)
		}
	}
}

/**
 * Start 在独立后台 goroutine 中启动监听引擎（幂等调用）。
 * @param ctx 上级上下文，取消时自动停止监听。
 */
func (m *Monitor) Start(ctx context.Context) {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	m.running = true
	m.cancelFunc = cancel
	m.doneCh = doneCh
	m.mu.Unlock()

	go func() {
		defer close(doneCh)
		defer func() {
			m.mu.Lock()
			m.running = false
			m.mu.Unlock()
		}()
		m.Run(runCtx)
	}()
}

/**
 * Stop 优雅停止已启动的后台监听引擎并等待协程退出。
 */
func (m *Monitor) Stop() {
	m.mu.Lock()
	cancel := m.cancelFunc
	doneCh := m.doneCh
	m.cancelFunc = nil
	m.doneCh = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		<-doneCh
	}
}

/**
 * ComputeContentHash 按内容类型与关键载荷计算稳定的 SHA-256 十六进制去重摘要。
 * @param contentType 归类后的内容类型。
 * @param text 纯文本内容。
 * @param richHTML HTML 富文本内容。
 * @param imagePNG PNG 图像字节流。
 * @param fileURLs 文件路径列表。
 * @returns 64 位小写十六进制 SHA-256 哈希字符串。
 */
func ComputeContentHash(contentType domain.ContentType, text, richHTML string, imagePNG []byte, fileURLs []string) string {
	return domain.ComputeContentHash(contentType, text, richHTML, imagePNG, fileURLs)
}

/**
 * consumeSelfWriteHash 检查内容哈希是否命中近期自身回写记录，命中时消费该条目并返回 true。
 */
func (m *Monitor) consumeSelfWriteHash(contentHash string, now time.Time) bool {
	if contentHash == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneSelfHashesLocked(now)

	exp, ok := m.recentSelfHashes[contentHash]
	if !ok {
		return false
	}
	delete(m.recentSelfHashes, contentHash)
	return !now.After(exp)
}

/**
 * pruneSelfHashesLocked 清理已过期的自身回写哈希缓存项，防止长期驻留产生内存增长。
 */
func (m *Monitor) pruneSelfHashesLocked(now time.Time) {
	for k, exp := range m.recentSelfHashes {
		if now.After(exp) {
			delete(m.recentSelfHashes, k)
		}
	}
}

/**
 * resolveAutoPinboardID 查询链接、代码与色值对应的系统预置分组 ID（带轻量缓存）。
 */
func (m *Monitor) resolveAutoPinboardID(ctx context.Context, contentType domain.ContentType) (int64, bool) {
	var targetName string
	switch contentType {
	case domain.ContentTypeLink:
		targetName = SystemPinboardBookmarks
	case domain.ContentTypeCode, domain.ContentTypeColor:
		targetName = SystemPinboardCodeColor
	default:
		return 0, false
	}

	m.mu.Lock()
	if id, ok := m.systemPinboardIDs[targetName]; ok && id > 0 {
		m.mu.Unlock()
		return id, true
	}
	loaded := m.pinboardsLoaded
	m.mu.Unlock()

	if loaded {
		return 0, false
	}

	boards, err := m.repo.ListPinboards(ctx)
	if err != nil {
		return 0, false
	}

	m.mu.Lock()
	for _, b := range boards {
		// 系统分组也可能被用户改成私密分组，明文内容不得自动归入。
		if b.IsEncrypted {
			continue
		}
		if b.IsSystem || b.Name == SystemPinboardBookmarks || b.Name == SystemPinboardCodeColor {
			m.systemPinboardIDs[b.Name] = b.ID
		}
	}
	if len(boards) > 0 {
		m.pinboardsLoaded = true
	}
	id, ok := m.systemPinboardIDs[targetName]
	m.mu.Unlock()
	return id, ok && id > 0
}

/**
 * notifySubscribers 在读锁外向全部注册的观察者广播剪贴板变更事件。
 */
func (m *Monitor) notifySubscribers(ev ChangeEvent) {
	m.subMu.RLock()
	callbacks := make([]func(ChangeEvent), 0, len(m.subscribers))
	for _, fn := range m.subscribers {
		callbacks = append(callbacks, fn)
	}
	m.subMu.RUnlock()

	for _, fn := range callbacks {
		fn(ev)
	}
	if m.onItemCaptured != nil && !ev.Item.IsSecret && ev.Item.ContentType != domain.ContentTypeSecret {
		m.onItemCaptured(ev.Item)
	}
}
