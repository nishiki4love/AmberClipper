/**
 * Package syncengine 实现可选的端到端加密同步，支持用户自备的 WebDAV 服务与局域网直连两种传输。
 *
 * 引擎默认不做任何事：未启用时不建立连接、不监听端口、不发送广播。启用后，离开本机的内容全部以组密钥加密，
 * 服务器与局域网旁观者只能看到密文、大小与时间。敏感凭证、私密分组、文件路径、粘贴队列与设置永不离开本机。
 */
package syncengine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
	"github.com/nishiki4love/AmberClipper/internal/vault"
)

/**
 * Config 为引擎依赖。除 Store 与 Settings 外均有默认值。
 */
type Config struct {
	Store *storage.Store
	/** Settings 返回当前设置。引擎在 Start 时读取一次传输配置，修改后需要 Stop 再 Start。 */
	Settings func() domain.AppSettings
	/**
	 * IdentityDir 存放局域网设备私钥，应使用固定的引导目录。它代表这台电脑，不应随资料库迁移或复制。
	 * 只使用 WebDAV 时可以为空。
	 */
	IdentityDir string
	/** Secrets 为系统钥匙串，为空时凭证只在本次运行有效。正式环境传入 SystemSecretStore()。 */
	Secrets SecretStore
	/** OnApplied 在本机内容因同步发生变化后触发，界面据此刷新列表并让智能分组规则重新加载。 */
	OnApplied func(Summary)

	HTTPTransport http.RoundTripper
	Network       Network
	Clock         Clock
	Random        io.Reader
	/**
	 * MachineID 返回这台电脑的稳定标识，用于发现资料库被复制到了另一台电脑，为空时读取系统硬件标识。
	 * 返回错误或空串时不做校验，复制出的资料库改由 WebDAV 写入流分叉识别。
	 */
	MachineID func() (string, error)
	/** KDFParams 只影响新建的密钥文件，零值使用与私密分组相同的生产参数。 */
	KDFParams vault.KDFParams
}

/**
 * Credentials 为启动同步所需的凭证。引擎接管两个切片并在用完后清零，调用方不得再次使用。
 */
type Credentials struct {
	/** Passphrase 为同步口令，仅 WebDAV 需要。钥匙串中已有组密钥时可以为空。 */
	Passphrase     []byte
	WebDAVPassword []byte
	/** Remember 为 true 时把组密钥与 WebDAV 密码存入系统钥匙串。界面默认不应勾选。同步口令本身从不保存。 */
	Remember bool
	/** ResetRemote 表示用户确认在服务器上重新建立同步空间，见 ErrRemoteReset。 */
	ResetRemote bool
}

/**
 * State 表示引擎的总体状态。
 */
type State string

const (
	StateStopped State = "stopped"
	StateIdle    State = "idle"
	StateSyncing State = "syncing"
	/** StateBlocked 表示需要用户处理（口令错误、账号被拒等），自动同步暂停，直到再次 SyncNow 或重新启动。 */
	StateBlocked State = "blocked"
)

/**
 * Device 为参与同步的其他设备。
 */
type Device struct {
	ID           string
	Name         string
	Transport    domain.SyncTransport
	LastSyncedAt time.Time
}

/**
 * Status 为引擎状态快照。Revision 单调递增，回调可能并发到达，界面应丢弃较小的值。
 */
type Status struct {
	Revision  uint64
	State     State
	Transport domain.SyncTransport
	/** LastSyncedAt 为最近一次完整成功的时间，LastError 为最近一轮的错误，成功后清空。 */
	LastSyncedAt time.Time
	LastError    error
	LastSummary  Summary
	/**
	 * ClockHeldUntil 非零时，有记录的时间领先本机过多而暂未写入，说明某台设备的时钟不准，最迟到该时间全部取回。
	 * Summary.SkippedClock 只在读到记录的那一轮非零，不能用来判断是否仍有内容没有写入。
	 */
	ClockHeldUntil time.Time
	/** Notice 为不影响同步的提示，例如钥匙串不可用。 */
	Notice  error
	Nearby  []NearbyDevice
	Pairing *PairingStatus
}

/**
 * Engine 管理同步的生命周期。全部方法可以并发调用，状态回调在锁外触发。
 */
type Engine struct {
	cfg Config

	mu       sync.Mutex
	run      *session
	prev     chan struct{}
	status   Status
	revision uint64
	subs     map[int]func(Status)
	nextSub  int
}

/**
 * session 为一次启动期间的全部资源。
 */
type session struct {
	e         *Engine
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	done      chan struct{}
	settings  domain.AppSettings
	transport domain.SyncTransport
	device    string
	name      string
	wake      chan struct{}
	/** round 保证同一时间只有一轮同步，用通道实现以便等待时可以取消。 */
	round chan struct{}

	dav  *davSession
	lan  *lanRuntime
	ring *keyring

	remember bool
	/** parked 表示自动同步因需要用户处理而暂停，用户手动同步成功后恢复。 */
	parked atomic.Bool
}

/**
 * davSession 保存 WebDAV 凭证与解开后的组密钥，由 session.round 保护。
 */
type davSession struct {
	client     *davClient
	passphrase []byte
	password   []byte
	keys       *groupKeys
	reset      bool
	/** passwordChanged 表示用户只更换了 WebDAV 密码，口令沿用钥匙串中的组密钥，登录成功后需要单独保存密码。 */
	passwordChanged bool
}

/**
 * New 创建引擎并核对资料库是否仍在原来的电脑上。此时不访问网络与钥匙串。
 * 核对必须早于用户的第一次编辑，因此放在这里：等到启动同步时，复制出的资料库可能已经用旧标识署名了新的修改。
 */
func New(cfg Config) (*Engine, error) {
	if cfg.Store == nil || cfg.Settings == nil {
		return nil, fmt.Errorf("%w: sync engine requires store and settings", domain.ErrInvalidArgument)
	}
	if cfg.Clock == nil {
		cfg.Clock = systemClock{}
	}
	if cfg.Random == nil {
		cfg.Random = rand.Reader
	}
	if cfg.Network == nil {
		cfg.Network = systemNetwork{port: DefaultBeaconPort}
	}
	// 失败时由 Start 重新核对并报告，不影响不使用同步的用户。
	_, _ = bindDevice(context.Background(), cfg.Store.Sync(), cfg.machineID(), cfg.Random)
	return &Engine{cfg: cfg, status: Status{State: StateStopped}, subs: map[int]func(Status){}}, nil
}

/**
 * Start 按当前设置启动同步。网络操作在后台进行，离线时同样可以启动；口令错误等问题通过状态反映，
 * 需要立即得到结果时随后调用 SyncNow。
 * @param ctx 只控制启动过程，不影响之后的运行。
 * @returns 同步未启用时返回 ErrDisabled，且不产生任何网络活动。
 */
func (e *Engine) Start(ctx context.Context, cred Credentials) (err error) {
	handedOver := false
	defer func() {
		if !handedOver {
			vault.ZeroBytes(cred.Passphrase)
			vault.ZeroBytes(cred.WebDAVPassword)
		}
	}()
	settings := e.cfg.Settings().Normalize()
	if !settings.SyncActive() {
		return ErrDisabled
	}

	// 上一次停止可能仍在收尾，等它释放端口与密钥。
	e.mu.Lock()
	prev := e.prev
	e.mu.Unlock()
	if prev != nil {
		select {
		case <-prev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	device, err := bindDevice(ctx, e.cfg.Store.Sync(), e.cfg.machineID(), e.cfg.Random)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s := &session{
		e: e, ctx: runCtx, cancel: cancel, done: make(chan struct{}), settings: settings, transport: settings.SyncTransport,
		device: device, name: cleanName(settings.SyncDeviceName), wake: make(chan struct{}, 1), round: make(chan struct{}, 1),
		remember: cred.Remember,
	}
	s.wg.Add(1)
	defer s.wg.Done()

	e.mu.Lock()
	if e.run != nil {
		e.mu.Unlock()
		cancel()
		return ErrAlreadyRunning
	}
	e.run = s
	e.mu.Unlock()
	handedOver = true
	if s.transport == domain.SyncTransportWebDAV {
		err = s.startWebDAV(cred)
	} else {
		vault.ZeroBytes(cred.Passphrase)
		vault.ZeroBytes(cred.WebDAVPassword)
		err = s.startLAN()
	}
	if err != nil {
		e.detach(s)
		return err
	}
	e.update(s, func(st *Status) {
		*st = Status{State: StateIdle, Transport: s.transport, Notice: st.Notice, LastSyncedAt: st.LastSyncedAt}
	})
	s.spawn(s.loop)
	return nil
}

func (s *session) startWebDAV(cred Credentials) error {
	d := &davSession{passphrase: cred.Passphrase, password: cred.WebDAVPassword, reset: cred.ResetRemote}
	s.dav = d
	base, err := parseWebDAVURL(s.settings.SyncWebDAVURL)
	if err != nil {
		return err
	}
	if len(d.passphrase) == 0 {
		master, err := loadSecret(s.e.cfg.Secrets, secretDAVKey)
		if err != nil {
			return err
		}
		if len(master) == 0 {
			return ErrPassphraseRequired
		}
		if d.keys, err = newGroupKeys(master); err != nil {
			return ErrPassphraseRequired
		}
		d.passwordChanged = len(d.password) > 0
		// 凭证来自钥匙串，密钥变化时继续保持更新。
		s.remember = true
	}
	if len(d.password) == 0 {
		if d.password, err = loadSecret(s.e.cfg.Secrets, secretDAVPass); err != nil && len(d.passphrase) == 0 {
			return err
		}
	}
	transport := s.e.cfg.HTTPTransport
	if transport == nil {
		own := defaultTransport().(*http.Transport)
		context.AfterFunc(s.ctx, own.CloseIdleConnections)
		transport = own
	}
	d.client = newDAVClient(base, s.settings.SyncWebDAVUsername, d.password, transport, s.e.cfg.Clock, (&davSync{random: s.e.cfg.Random}).randomName)
	return nil
}

func (s *session) startLAN() error {
	id, err := loadIdentity(s.e.cfg.IdentityDir, s.e.cfg.machineID(), s.e.cfg.Random)
	if err != nil {
		return err
	}
	s.ring = &keyring{random: s.e.cfg.Random}
	master, err := loadSecret(s.e.cfg.Secrets, secretLANKey)
	if err == nil && len(master) > 0 {
		s.remember = true
		err = s.ring.adopt(master)
		vault.ZeroBytes(master)
	}
	if err != nil {
		// 组密钥可以向任意已配对设备重新取得，钥匙串不可用不影响同步。
		s.e.update(s, func(st *Status) { st.Notice = err })
	}
	s.ring.onChange = func(master []byte) {
		s.saveSecrets(map[string][]byte{secretLANKey: append([]byte(nil), master...)})
	}
	l := &lanRuntime{
		ctx: s.ctx, spawn: s.spawn, clock: s.e.cfg.Clock, random: s.e.cfg.Random, net: s.e.cfg.Network, store: s.e.cfg.Store,
		id: id, ring: s.ring, rejected: &rejected{}, device: s.device, name: s.name, includeImages: s.settings.SyncIncludeImages,
		keepAfter: s.keepAfter,
		changed:   func() { s.e.update(s, nil) },
		synced:    func(sum Summary, err error) { s.report(sum, err, "") },
		arrived:   s.nudge,
	}
	s.lan = l
	return l.start()
}

/**
 * spawn 启动受管理的 goroutine。调用方自身必须已经计入 wg，这样 Stop 的等待不会与新增发生竞争。
 */
func (s *session) spawn(fn func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn()
	}()
}

/**
 * enter 取得当前会话并登记一次使用，返回的函数必须调用。
 */
func (e *Engine) enter() (*session, func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.run == nil {
		return nil, nil, ErrNotRunning
	}
	s := e.run
	s.wg.Add(1)
	return s, s.wg.Done, nil
}

/**
 * detach 结束会话：取消全部操作，等 goroutine 退出后清零密钥。密钥在仍有人使用时清零会产生以全零密钥加密的密文。
 */
func (e *Engine) detach(s *session) {
	e.mu.Lock()
	if e.run != s {
		e.mu.Unlock()
		return
	}
	e.run, e.prev = nil, s.done
	e.mu.Unlock()
	s.cancel()
	go func() {
		s.wg.Wait()
		if d := s.dav; d != nil {
			d.keys.zero()
			vault.ZeroBytes(d.passphrase)
			vault.ZeroBytes(d.password)
		}
		if s.ring != nil {
			s.ring.zero()
		}
		close(s.done)
	}()
}

/**
 * Stop 停止同步并清零内存中的密钥与密码。未启动时直接返回。
 * ctx 到期仍未退出时返回其错误，收尾会在后台继续，密钥随后仍会清零。不要在状态回调中同步调用。
 */
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	s, prev := e.run, e.prev
	e.mu.Unlock()
	if s != nil {
		e.detach(s)
		e.update(nil, func(st *Status) { *st = Status{State: StateStopped, LastSyncedAt: st.LastSyncedAt} })
		prev = s.done
	}
	if prev == nil {
		return nil
	}
	select {
	case <-prev:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ---------- 状态 ----------

/**
 * Status 返回当前状态快照。
 */
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

/**
 * Subscribe 订阅状态变化并返回取消函数。回调来自后台 goroutine，界面需要自行切回主线程。
 */
func (e *Engine) Subscribe(fn func(Status)) func() {
	e.mu.Lock()
	defer e.mu.Unlock()
	id := e.nextSub
	e.nextSub++
	e.subs[id] = fn
	return func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.subs, id)
	}
}

/**
 * update 修改状态并在锁外通知订阅者。
 * @param s 发起修改的会话，已经被停止或替换时忽略，避免迟到的结果覆盖「已停止」。
 */
func (e *Engine) update(s *session, fn func(*Status)) {
	e.mu.Lock()
	run := e.run
	e.mu.Unlock()
	// 附近设备与配对状态由局域网模块自己的锁保护，先取快照避免嵌套加锁。
	var nearby []NearbyDevice
	var pair *PairingStatus
	if run != nil && run.lan != nil {
		nearby, pair = run.lan.snapshot()
	}
	e.mu.Lock()
	if s != nil && e.run != s {
		e.mu.Unlock()
		return
	}
	if fn != nil {
		fn(&e.status)
	}
	if e.run == run {
		e.status.Nearby, e.status.Pairing = nearby, pair
	}
	e.revision++
	e.status.Revision = e.revision
	st := e.status
	subs := slices.Collect(maps.Values(e.subs))
	e.mu.Unlock()
	for _, sub := range subs {
		sub(st)
	}
}

/**
 * report 记录一轮同步的结果并通知内容变化。
 * @param state 结束后的状态，为空时保持不变：对端发起的同步不影响本机正在进行的一轮。
 */
func (s *session) report(sum Summary, err error, state State) {
	if s.ctx.Err() != nil {
		return
	}
	now := s.e.cfg.Clock.Now()
	held := sum.retryAt
	if s.dav != nil {
		// 游标已经落库，重启之后不必重新读到那些记录也能知道仍有内容没有写入。
		if cursors, cursorErr := davCursors(s.ctx, s.e.cfg.Store.Sync()); cursorErr == nil {
			for _, c := range cursors {
				held = max(held, c.RetryAt)
			}
		}
	}
	s.e.update(s, func(st *Status) {
		st.LastSummary, st.LastError = sum, err
		if s.lan != nil {
			// 局域网可能同时与多台设备同步，其中一台没有超前的记录不代表其他设备也没有。
			held = max(held, unixNano(st.ClockHeldUntil))
		}
		st.ClockHeldUntil = time.Time{}
		if held > now.UnixNano() {
			st.ClockHeldUntil = time.Unix(0, held)
		}
		if state != "" {
			st.State = state
		}
		if err == nil {
			st.LastSyncedAt = now
		}
	})
	if s.e.cfg.OnApplied != nil && (sum.Downloaded > 0 || sum.Deleted > 0 || sum.Conflicts > 0 || sum.BoardsChanged) {
		s.e.cfg.OnApplied(sum)
	}
}

/** unixNano 把零值时间映射为 0，time.Time 零值自身的 UnixNano 没有意义。 */
func unixNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

// ---------- 同步循环 ----------

func (s *session) nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

/**
 * blocking 判断错误是否需要用户处理。自动重试只会反复触发昂贵的口令派生，或让服务器锁定账号。
 */
func blocking(err error) bool {
	for _, target := range []error{ErrWrongPassphrase, ErrPassphraseRequired, ErrWeakPassphrase, ErrUnauthorized, ErrRemoteReset, ErrInsecureURL} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func (s *session) loop() {
	interval := time.Duration(s.settings.SyncIntervalMinutes) * time.Minute
	failures := 0
	for {
		err := s.sync(s.ctx)
		if s.ctx.Err() != nil {
			return
		}
		wait := interval
		switch {
		case blocking(err):
			wait = 0
			s.parked.Store(true)
		case err != nil && !errors.Is(err, ErrNoDeviceReachable):
			// 失败后从一分钟开始逐次翻倍，不超过用户设定的间隔。
			failures = min(failures+1, 10)
			wait = min(interval, time.Minute<<(failures-1))
		default:
			failures = 0
		}
		var timer <-chan time.Time
		stop := func() {}
		if wait > 0 {
			timer, stop = s.e.cfg.Clock.NewTimer(wait)
		}
		select {
		case <-s.ctx.Done():
			stop()
			return
		case <-timer:
		case <-s.wake:
		}
		stop()
		s.parked.Store(false)
	}
}

/**
 * SyncNow 立即同步一轮并返回结果。已有一轮正在进行时等待它结束后再执行。
 */
func (e *Engine) SyncNow(ctx context.Context) error {
	s, leave, err := e.enter()
	if err != nil {
		return err
	}
	defer leave()
	ctx, cancel := s.bind(ctx)
	defer cancel()
	if err := s.sync(ctx); err != nil {
		return err
	}
	if s.parked.Load() {
		s.nudge()
	}
	return nil
}

/**
 * bind 让调用方的 ctx 在会话停止时一并取消，Stop 才能在限定时间内返回。
 */
func (s *session) bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

func (s *session) sync(ctx context.Context) error {
	select {
	case s.round <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.round }()
	s.e.update(s, func(st *Status) { st.State = StateSyncing })
	var sum Summary
	var err error
	if s.lan != nil {
		sum, err = s.lan.round(ctx)
	} else {
		sum, err = s.syncWebDAV(ctx)
	}
	next := StateIdle
	if blocking(err) {
		next = StateBlocked
	}
	// 已经应用的部分同样需要通知界面，即使这一轮最终失败。
	s.report(sum, err, next)
	return err
}

/**
 * keepAfter 计算新条目的最早复制时间，早于它的内容会被本机保留策略立即清除。
 */
func (s *session) keepAfter(ctx context.Context) (time.Time, error) {
	current := s.e.cfg.Settings()
	floor, err := s.e.cfg.Store.Sync().RetentionFloor(ctx, current.RetentionCount)
	if err != nil {
		return time.Time{}, err
	}
	if current.RetentionDays > 0 {
		if cutoff := s.e.cfg.Clock.Now().Add(-time.Duration(current.RetentionDays) * 24 * time.Hour); cutoff.After(floor) {
			floor = cutoff
		}
	}
	return floor, nil
}

func (s *session) syncWebDAV(ctx context.Context) (Summary, error) {
	d := s.dav
	repo := s.e.cfg.Store.Sync()
	if d.keys == nil {
		keys, err := openSpace(ctx, d.client, repo, d.passphrase, s.e.cfg.KDFParams, s.e.cfg.Random, d.reset)
		if err != nil {
			return Summary{}, err
		}
		d.keys = keys
		vault.ZeroBytes(d.passphrase)
		d.passphrase, d.reset = nil, false
		if s.remember {
			s.saveSecrets(map[string][]byte{
				secretDAVKey: append([]byte(nil), keys.master...), secretDAVPass: append([]byte(nil), d.password...),
			})
		}
	} else if err := verifyGroup(ctx, d.client, d.keys); err != nil {
		return Summary{}, err
	} else if d.passwordChanged {
		d.passwordChanged = false
		s.saveSecrets(map[string][]byte{secretDAVPass: append([]byte(nil), d.password...)})
	}
	keep, err := s.keepAfter(ctx)
	if err != nil {
		return Summary{}, err
	}
	round := &davSync{
		dav: d.client, keys: d.keys, store: s.e.cfg.Store, clock: s.e.cfg.Clock, random: s.e.cfg.Random,
		device: s.device, name: s.name, includeImages: s.settings.SyncIncludeImages, keepAfter: keep,
	}
	sum, err := round.run(ctx)
	// 发现资料库另有副本在使用时，本轮会更换设备标识。
	s.device = round.device
	return sum, err
}

/**
 * saveSecrets 在后台写入钥匙串并清零传入的副本。用户没有选择记住时不写入。
 */
func (s *session) saveSecrets(values map[string][]byte) {
	zero := func() {
		for _, v := range values {
			vault.ZeroBytes(v)
		}
	}
	if !s.remember || s.e.cfg.Secrets == nil {
		zero()
		if s.remember {
			s.notice(ErrSecretStore)
		}
		return
	}
	s.spawn(func() {
		defer zero()
		for key, v := range values {
			if err := s.e.cfg.Secrets.Set(key, v); err != nil {
				s.notice(fmt.Errorf("%w: %w", ErrSecretStore, err))
				return
			}
		}
	})
}

func (s *session) notice(err error) {
	s.spawn(func() { s.e.update(s, func(st *Status) { st.Notice = err }) })
}

/**
 * ChangePassphrase 更换 WebDAV 同步口令并生成新的组密钥。其他设备必须输入新口令才能继续同步，
 * 因此它也是让丢失的设备无法再读取新内容的唯一办法。服务器上旧的密文不会自动删除，丢失的设备仍可解开它们。
 */
func (e *Engine) ChangePassphrase(ctx context.Context, next []byte) error {
	defer vault.ZeroBytes(next)
	s, leave, err := e.enter()
	if err != nil {
		return err
	}
	defer leave()
	if s.dav == nil {
		return ErrNotRunning
	}
	ctx, cancel := s.bind(ctx)
	defer cancel()
	select {
	case s.round <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.round }()
	if s.dav.keys == nil {
		return ErrPassphraseRequired
	}
	if err := verifyGroup(ctx, s.dav.client, s.dav.keys); err != nil {
		return err
	}
	keys, err := generateGroupKeys(e.cfg.Random)
	if err != nil {
		return err
	}
	file, err := sealKeyFile(keys, next, e.cfg.KDFParams, e.cfg.Random)
	if err == nil {
		err = s.dav.client.put(ctx, davKeyPath, file)
	}
	if err != nil {
		keys.zero()
		return err
	}
	s.dav.keys.zero()
	s.dav.keys = keys
	if s.remember {
		s.saveSecrets(map[string][]byte{secretDAVKey: append([]byte(nil), keys.master...)})
	}
	s.nudge()
	return nil
}

/**
 * RecreateRemote 在用户确认之后重新建立服务器上的同步空间并立即同步一轮，用于 ErrRemoteReset。
 * 沿用当前会话的登录密码。密钥文件由口令包裹而口令从不保存，组密钥来自钥匙串时必须重新提供口令，否则返回 ErrPassphraseRequired。
 * @param passphrase 同步口令，由引擎接管并清零；本次运行刚输入过口令时可以为空。
 */
func (e *Engine) RecreateRemote(ctx context.Context, passphrase []byte) error {
	s, leave, err := e.enter()
	if err != nil {
		vault.ZeroBytes(passphrase)
		return err
	}
	defer leave()
	if s.dav == nil {
		vault.ZeroBytes(passphrase)
		return ErrNotRunning
	}
	ctx, cancel := s.bind(ctx)
	defer cancel()
	select {
	case s.round <- struct{}{}:
	case <-ctx.Done():
		vault.ZeroBytes(passphrase)
		return ctx.Err()
	}
	d := s.dav
	if len(passphrase) > 0 {
		vault.ZeroBytes(d.passphrase)
		d.passphrase = passphrase
	}
	ready := len(d.passphrase) > 0
	if ready {
		d.keys.zero()
		d.keys, d.reset = nil, true
	}
	<-s.round
	if !ready {
		return ErrPassphraseRequired
	}
	if err := s.sync(ctx); err != nil {
		return err
	}
	if s.parked.Load() {
		s.nudge()
	}
	return nil
}

// ---------- 设备与配对 ----------

func (e *Engine) lanSession() (*lanRuntime, func(), error) {
	s, leave, err := e.enter()
	if err != nil {
		return nil, nil, err
	}
	if s.lan == nil {
		leave()
		return nil, nil, ErrNotRunning
	}
	return s.lan, leave, nil
}

/**
 * OpenPairing 打开两分钟的配对窗口。两台设备都要打开，随后在任意一端用 PairWith 发起。
 */
func (e *Engine) OpenPairing() error {
	l, leave, err := e.lanSession()
	if err != nil {
		return err
	}
	defer leave()
	l.openPairing()
	return nil
}

/**
 * PairWith 与 Status.Nearby 中的设备配对，阻塞到配对完成、失败或窗口到期。配对码通过状态回调给出。
 */
func (e *Engine) PairWith(nearbyID string) error {
	l, leave, err := e.lanSession()
	if err != nil {
		return err
	}
	defer leave()
	if !l.pairingOpen() {
		return ErrPairingClosed
	}
	return l.pairWith(nearbyID)
}

/**
 * ConfirmPairing 提交用户对配对码的核对结果。只有两端都确认一致，才会保存设备并传递组密钥。
 * @param id 与 code 为用户核对时界面显示的 PairingStatus.ID 与 Code，必须在点击的一刻取自界面，不能临时再读引擎状态：
 * 连接可能已经换成另一台设备，用户的确认只对他看到的那一个码有效。
 * @returns 当前比对已经更换时返回 ErrPairingChanged，没有正在进行的比对时返回 ErrPairingClosed。
 */
func (e *Engine) ConfirmPairing(id, code string, match bool) error {
	l, leave, err := e.lanSession()
	if err != nil {
		return err
	}
	defer leave()
	return l.confirmPairing(id, code, match)
}

/**
 * ClosePairing 关闭配对窗口并中止进行中的尝试。
 */
func (e *Engine) ClosePairing() error {
	l, leave, err := e.lanSession()
	if err != nil {
		return err
	}
	defer leave()
	l.mu.Lock()
	p := l.pair
	l.mu.Unlock()
	if p != nil {
		l.closePairing(p, ErrPairingRejected)
	}
	return nil
}

/**
 * Devices 列出已配对的局域网设备与出现在 WebDAV 空间中的其他设备。引擎未启动时同样可用。
 */
func (e *Engine) Devices(ctx context.Context) ([]Device, error) {
	repo := e.cfg.Store.Sync()
	peers, err := repo.ListPeers(ctx)
	if err != nil {
		return nil, err
	}
	var out []Device
	for _, p := range peers {
		d := Device{ID: p.DeviceID, Name: p.Name, Transport: p.Transport}
		if p.LastSyncedAt != nil {
			d.LastSyncedAt = *p.LastSyncedAt
		}
		out = append(out, d)
	}
	cursors, err := davCursors(ctx, repo)
	if err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(cursors)) {
		c := cursors[key]
		if c.Device == "" {
			continue
		}
		out = append(out, Device{ID: c.Device, Name: cleanName(c.Name), Transport: domain.SyncTransportWebDAV, LastSyncedAt: time.Unix(0, c.At)})
	}
	return out, nil
}

/**
 * RevokeDevice 撤销一台设备。局域网设备立即断开且不能再连接，需要在每台与它配对过的设备上分别撤销。
 * WebDAV 没有逐台撤销的手段：这里只清除本机对它的读取记录，要阻止它继续读取必须使用 ChangePassphrase，
 * 并在服务器上更换账号密码。
 */
func (e *Engine) RevokeDevice(ctx context.Context, deviceID string, transport domain.SyncTransport) error {
	repo := e.cfg.Store.Sync()
	if transport == domain.SyncTransportLAN {
		if l, leave, err := e.lanSession(); err == nil {
			defer leave()
			return l.revoke(ctx, deviceID)
		}
		return repo.DeletePeer(ctx, deviceID)
	}
	cursors, err := davCursors(ctx, repo)
	if err != nil {
		return err
	}
	found := false
	for key, c := range cursors {
		if c.Device == deviceID {
			found = true
			if err := repo.DeleteState(ctx, key); err != nil {
				return err
			}
		}
	}
	if !found {
		return domain.ErrNotFound
	}
	return nil
}

func davCursors(ctx context.Context, repo *storage.SyncRepository) (map[string]streamCursor, error) {
	raw, err := repo.StatesWithPrefix(ctx, cursorKey)
	if err != nil {
		return nil, err
	}
	out := make(map[string]streamCursor, len(raw))
	for key, value := range raw {
		var c streamCursor
		if unmarshalStrict([]byte(value), &c) == nil {
			out[key] = c
		}
	}
	return out, nil
}

// ---------- 冲突 ----------

/**
 * Conflicts 按时间倒序列出保留下来的落败版本。
 */
func (e *Engine) Conflicts(ctx context.Context, limit int) ([]domain.SyncConflict, error) {
	return e.cfg.Store.Sync().ListConflicts(ctx, limit)
}

/**
 * RestoreConflict 把落败版本恢复为独立条目，不影响当前版本，返回条目主键。
 * 两个版本只有标题不同时，恢复标题即可，再建一条内容相同的记录会被去重规则合并掉。
 */
func (e *Engine) RestoreConflict(ctx context.Context, id int64) (int64, error) {
	repo := e.cfg.Store.Sync()
	list, err := repo.ListConflicts(ctx, 1<<30)
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(list, func(c domain.SyncConflict) bool { return c.ID == id })
	if i < 0 {
		return 0, domain.ErrNotFound
	}
	c := list[i]
	clips := e.cfg.Store.Clips()
	existing, err := clips.FindByHash(ctx, c.Item.ContentHash)
	switch {
	case err == nil:
		if strings.TrimSpace(c.Item.Title) != "" && existing.Title != c.Item.Title {
			if err := clips.UpdateTitle(ctx, existing.ID, c.Item.Title); err != nil {
				return 0, err
			}
		}
		return existing.ID, repo.DeleteConflict(ctx, id)
	case !errors.Is(err, domain.ErrNotFound):
		return 0, err
	}
	item := c.Item
	item.ID, item.CreatedAt, item.LastCopiedAt = 0, time.Time{}, time.Time{}
	if err := clips.Create(ctx, &item); err != nil {
		return 0, err
	}
	// 先写入再删除副本：中途崩溃最多留下一份多余的副本，不会丢失内容。
	return item.ID, repo.DeleteConflict(ctx, id)
}

/**
 * DismissConflict 放弃一份落败版本。
 */
func (e *Engine) DismissConflict(ctx context.Context, id int64) error {
	return e.cfg.Store.Sync().DeleteConflict(ctx, id)
}
