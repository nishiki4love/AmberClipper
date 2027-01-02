/**
 * @file internal/app/sync.go
 * @description 端到端加密同步的应用编排：按设置启停引擎、设置热生效、锁屏与退出时清零密钥、
 * 网络变化与睡眠唤醒后的退避重试、局域网配对、冲突副本，以及远端改动落库后的界面刷新。
 *
 * 启停只有 restartSync 一个入口，由 opMu 串行。调用方先修改设置或暂停标记，再请求重启，
 * 因此无论事件以什么顺序到达，最后一次重启看到的都是最终状态。
 * 引擎回调来自后台线程，界面状态一律经 postToUI 写回。标注「仅界面线程」的字段不得在别处访问。
 */
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/syncengine"
	amberui "github.com/nishiki4love/AmberClipper/internal/ui"
	"github.com/nishiki4love/AmberClipper/internal/vault"
	"github.com/nishiki4love/AmberClipper/locales"
)

const (
	/** syncRestartDelay 合并连续的设置变更，也让随后提交的凭证取代只带新地址的重启，避免把旧密码发给新服务器。 */
	syncRestartDelay = 300 * time.Millisecond
	/** syncStopWait 为等待引擎停止的上限，超时后收尾在后台继续，密钥随后仍会清零。 */
	syncStopWait = 5 * time.Second
	/** syncNetworkCheckInterval 为核对本机网络地址的间隔，只在同步运行期间进行，不产生网络流量。 */
	syncNetworkCheckInterval = 30 * time.Second
	/** syncDiscoverWait 为手动搜索附近设备时等待对方应答的时间。 */
	syncDiscoverWait = 3 * time.Second
	/** syncConflictLimit 为设置页一次展示的冲突副本数量。 */
	syncConflictLimit = 100
	/** minSyncPassphrase 为重建同步空间时口令的最短字符数，与引擎一致。 */
	minSyncPassphrase = 8
)

/** defaultSyncBackoff 为网络恢复后的重试间隔。刚唤醒时无线网络往往还没有连上，逐次放慢。 */
var defaultSyncBackoff = []time.Duration{2 * time.Second, 10 * time.Second, 45 * time.Second, 3 * time.Minute}

/** errSyncOtherServer 表示服务器已更换，钥匙串里的密码属于原来的服务器，不能发给新服务器。 */
var errSyncOtherServer = errors.New("amberclipper: saved webdav password belongs to another server")

/** errSyncTemporary 表示本次运行临时使用默认位置的资料库，不参与同步。 */
var errSyncTemporary = errors.New("amberclipper: sync is disabled for the temporary library")

/** errSyncHeld 表示同步因锁屏、迁移或退出而暂停，本次请求没有启动引擎。 */
var errSyncHeld = errors.New("amberclipper: sync is on hold")

/**
 * powerEvents 抽象系统电源与会话事件，生产环境为 mygo.Power。
 */
type powerEvents interface {
	OnResume(fn func()) (off func())
	OnLockScreen(fn func()) (off func())
	OnUnlockScreen(fn func()) (off func())
}

/**
 * syncRuntime 保存同步编排的运行期状态。
 */
type syncRuntime struct {
	engine  *syncengine.Engine
	secrets *boundSecrets
	/** starting 为启动引擎时固定的设置快照。归属核对与实际登录必须针对同一个地址，而设置随时可能被界面修改。 */
	starting atomic.Pointer[domain.AppSettings]

	/** opMu 串行化引擎启停，只在后台线程获取。 */
	opMu sync.Mutex
	/** gen 标记最近一次启停请求，排队中的旧请求据此让位。 */
	gen atomic.Uint64
	/** suspended 与 screenLocked 为 true 时引擎保持停止。 */
	suspended    atomic.Bool
	screenLocked atomic.Bool
	/** stopWatch 结束网络监视，由 opMu 保护。 */
	stopWatch context.CancelFunc

	retryMu     sync.Mutex
	cancelRetry context.CancelFunc

	/** credentialSeq 为读取钥匙串状态的序号，读取可能并发进行，较旧的结果不再写回界面。 */
	credentialSeq atomic.Uint64

	/** 以下字段仅界面线程访问。startErr 为最近一次启动失败的原因，引擎自身不记录。 */
	status   syncengine.Status
	startErr error
	/** notice 为最近提示过的错误类别，pairingErr 为配对区正在展示的失败原因。 */
	notice     error
	pairingErr error
	/** pairing 为最近处理过的配对快照，outgoing 表示当前配对由本机发起，dismissed 为用户已经拒绝的那次配对的编号。 */
	pairing   syncengine.PairingStatus
	outgoing  bool
	dismissed string
	/** credentialShown 为界面已经采用的凭证状态序号，clockHeld 表示已经提示过时钟不准。 */
	credentialShown uint64
	clockHeld       bool
}

/**
 * initSync 创建同步引擎并订阅状态。引擎会读写一次资料库以核对它是否仍在原来的电脑上，此时不访问网络与钥匙串。
 */
func (a *amberApp) initSync() error {
	secrets := a.opts.SyncSecrets
	if secrets == nil {
		secrets = syncengine.SystemSecretStore()
	}
	a.sync.secrets = &boundSecrets{
		SecretStore: secrets, state: a.store.Sync(),
		onSaved: func() { a.goBackground(a.refreshSavedCredentials) },
	}
	engine, err := syncengine.New(syncengine.Config{
		Store:    a.store,
		Settings: a.syncSettings,
		// 设备私钥代表这台电脑，固定在引导目录，不随资料库移动或复制。
		IdentityDir:   a.bootstrapDir,
		Secrets:       a.sync.secrets,
		OnApplied:     a.handleSyncApplied,
		HTTPTransport: a.opts.SyncHTTPTransport,
		Network:       a.opts.SyncNetwork,
		KDFParams:     a.opts.VaultKDF,
	})
	if err != nil {
		return fmt.Errorf("amberclipper: 初始化同步引擎失败: %w", err)
	}
	a.sync.engine = engine
	a.addCleanup(engine.Subscribe(func(st syncengine.Status) {
		a.postToUI(func() { a.applySyncStatus(st) })
	}))
	return nil
}

/**
 * syncSettings 返回引擎使用的设置快照。没有填写设备名时使用电脑名称，与设置页的说明一致。
 */
func (a *amberApp) syncSettings() domain.AppSettings {
	if pinned := a.sync.starting.Load(); pinned != nil {
		return pinned.Clone()
	}
	cfg := a.settingsSvc.Current()
	if strings.TrimSpace(cfg.SyncDeviceName) == "" {
		if host, err := os.Hostname(); err == nil {
			cfg.SyncDeviceName = strings.TrimSuffix(host, ".local")
		}
	}
	return cfg
}

/**
 * startSyncRuntime 订阅系统事件，并在用户已启用同步时启动引擎。未启用时不产生任何网络活动。
 */
func (a *amberApp) startSyncRuntime() {
	var power powerEvents = mygo.Power
	if a.opts.PowerEvents != nil {
		power = a.opts.PowerEvents
	}
	a.addCleanup(power.OnResume(a.retrySync))
	// 锁屏后没有人在使用，停止同步并清零内存中的密钥，解锁后从钥匙串恢复。
	a.addCleanup(power.OnLockScreen(func() {
		a.sync.screenLocked.Store(true)
		a.requestSyncRestart(0)
	}))
	a.addCleanup(power.OnUnlockScreen(func() {
		a.sync.screenLocked.Store(false)
		a.requestSyncRestart(0)
	}))
	if a.settingsSvc.Current().SyncActive() && !a.migration.temporary {
		a.requestSyncRestart(0)
	}
}

// ---------- 1. 启停 ----------

/**
 * applySyncSettings 响应与同步有关的设置变更。关闭立即生效，其余修改合并后重启引擎。
 */
func (a *amberApp) applySyncSettings(cfg, prev domain.AppSettings) {
	type view struct {
		active, images  bool
		transport       domain.SyncTransport
		url, user, name string
		intervalMinutes int
	}
	of := func(c domain.AppSettings) view {
		v := view{active: c.SyncActive()}
		if v.active {
			v.images, v.transport, v.name, v.intervalMinutes = c.SyncIncludeImages, c.SyncTransport, c.SyncDeviceName, c.SyncIntervalMinutes
			if v.transport == domain.SyncTransportWebDAV {
				v.url, v.user = c.SyncWebDAVURL, c.SyncWebDAVUsername
			}
		}
		return v
	}
	next := of(cfg)
	if next == of(prev) {
		return
	}
	if usesWebDAV(cfg) && (!usesWebDAV(prev) || cfg.SyncWebDAVURL != prev.SyncWebDAVURL) {
		// 分页打开时只在已经使用 WebDAV 的情况下读过钥匙串，之后才启用或切换过来时需要补读。
		a.goBackground(a.refreshSavedCredentials)
	}
	delay := syncRestartDelay
	if !next.active {
		delay = 0
	}
	a.requestSyncRestart(delay)
}

/**
 * requestSyncRestart 在后台按最新设置重启引擎，等待期间有更新的请求时放弃本次。可在任意线程调用。
 */
func (a *amberApp) requestSyncRestart(delay time.Duration) {
	gen := a.sync.gen.Add(1)
	a.goBackground(func() {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-a.ctx.Done():
				return
			}
		}
		if a.sync.gen.Load() != gen {
			return
		}
		a.reportSyncStart(a.restartSync(a.ctx, syncengine.Credentials{}, ""))
	})
}

/**
 * restartSync 停止当前同步并按最新设置重新启动。停止会清零内存中的密钥，没有新凭证时从钥匙串恢复。
 * @param origin 新密码所属的服务器，见 amberui.WebDAVOrigin。设置在此期间换到别的服务器时拒绝启动，密码不会发错地方。
 * @returns 未启用时返回 syncengine.ErrDisabled，处于暂停状态时返回 errSyncHeld。
 */
func (a *amberApp) restartSync(ctx context.Context, cred syncengine.Credentials, origin string) error {
	a.sync.opMu.Lock()
	defer a.sync.opMu.Unlock()
	a.cancelSyncRetry()
	if a.sync.stopWatch != nil {
		a.sync.stopWatch()
		a.sync.stopWatch = nil
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), syncStopWait)
	defer cancel()
	if err := a.sync.engine.Stop(stopCtx); err != nil {
		log.Printf("amberclipper: 同步未能及时停止，将在后台继续收尾: %v", err)
	}
	reject := func(err error) error {
		vault.ZeroBytes(cred.Passphrase)
		vault.ZeroBytes(cred.WebDAVPassword)
		return err
	}
	switch {
	case a.migration.temporary:
		// 默认位置的旧库与原资料库共用设备标识，两边各自同步会让其他设备把不同的修改当成同一个版本。
		return reject(errSyncTemporary)
	case ctx.Err() != nil || a.sync.suspended.Load() || a.sync.screenLocked.Load():
		return reject(errSyncHeld)
	}
	cfg := a.syncSettings()
	a.sync.starting.Store(&cfg)
	defer a.sync.starting.Store(nil)
	if usesWebDAV(cfg) {
		server := amberui.WebDAVOrigin(cfg.SyncWebDAVURL)
		if len(cred.WebDAVPassword) == 0 {
			if err := a.sync.secrets.authorize(ctx, server); err != nil {
				return reject(err)
			}
		} else if origin != server {
			return reject(errSyncOtherServer)
		} else {
			a.sync.secrets.claim(cred.WebDAVPassword, server)
		}
	}
	if err := a.sync.engine.Start(ctx, cred); err != nil {
		return err
	}
	watchCtx, stop := context.WithCancel(a.ctx)
	a.sync.stopWatch = stop
	a.goBackground(func() { a.watchNetwork(watchCtx) })
	return nil
}

/**
 * suspendSync 在迁移前停止同步，返回时引擎已经停下。
 */
func (a *amberApp) suspendSync(ctx context.Context) {
	a.sync.suspended.Store(true)
	a.sync.gen.Add(1)
	_ = a.restartSync(ctx, syncengine.Credentials{}, "")
}

/**
 * resumeSync 在迁移结束后恢复同步，未启用时没有影响。
 */
func (a *amberApp) resumeSync() {
	a.sync.suspended.Store(false)
	a.requestSyncRestart(0)
}

/**
 * closeSync 在退出时停止同步并清零密钥。须在取消 a.ctx 之后调用，仍在等待启动的请求会因此放弃。
 */
func (a *amberApp) closeSync() {
	a.sync.gen.Add(1)
	a.sync.suspended.Store(true)
	_ = a.restartSync(a.ctx, syncengine.Credentials{}, "")
}

// ---------- 2. 网络变化与唤醒后的重试 ----------

/**
 * watchNetwork 在同步运行期间核对本机地址，变化后触发重试。系统没有提供统一的网络变化通知，
 * 引擎自身的重试最长要等一个同步周期。
 */
func (a *amberApp) watchNetwork(ctx context.Context) {
	fingerprint := a.opts.NetworkFingerprint
	if fingerprint == nil {
		fingerprint = localNetworkFingerprint
	}
	interval := a.opts.NetworkCheckInterval
	if interval <= 0 {
		interval = syncNetworkCheckInterval
	}
	last := fingerprint()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if cur := fingerprint(); cur != last {
			last = cur
			if cur != "" {
				a.retrySync()
			}
		}
	}
}

/**
 * localNetworkFingerprint 概括本机当前的非回环地址，离线时为空。只读取系统接口列表。
 */
func localNetworkFingerprint() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	var out []string
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok && ipnet.IP.IsGlobalUnicast() {
			out = append(out, ipnet.String())
		}
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

/**
 * retrySync 在网络变化或系统唤醒后按退避间隔重试，成功即止。新的事件会取代进行中的重试。
 * 引擎停止或需要用户处理时不重试，否则会反复触发口令派生，或让服务器锁定账号。
 */
func (a *amberApp) retrySync() {
	ctx, cancel := context.WithCancel(a.ctx)
	a.sync.retryMu.Lock()
	if a.sync.cancelRetry != nil {
		a.sync.cancelRetry()
	}
	a.sync.cancelRetry = cancel
	a.sync.retryMu.Unlock()

	backoff := a.opts.SyncRetryBackoff
	if backoff == nil {
		backoff = defaultSyncBackoff
	}
	a.goBackground(func() {
		defer cancel()
		for _, wait := range backoff {
			switch a.sync.engine.Status().State {
			case syncengine.StateStopped, syncengine.StateBlocked:
				return
			}
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
			if err := a.sync.engine.SyncNow(ctx); err == nil || ctx.Err() != nil || errors.Is(err, syncengine.ErrNotRunning) {
				return
			}
		}
	})
}

func (a *amberApp) cancelSyncRetry() {
	a.sync.retryMu.Lock()
	defer a.sync.retryMu.Unlock()
	if a.sync.cancelRetry != nil {
		a.sync.cancelRetry()
		a.sync.cancelRetry = nil
	}
}

// ---------- 3. 状态呈现 ----------

/**
 * handleSyncApplied 在远端改动落库后刷新规则缓存、列表、队列与冲突副本。由引擎在后台线程调用。
 */
func (a *amberApp) handleSyncApplied(sum syncengine.Summary) {
	if sum.BoardsChanged {
		a.smartRules.Invalidate()
	}
	a.postToUI(func() {
		a.reloadAfterBackgroundChange()
		a.refreshQueueSnapshot()
		// 浏览中的速览自动换成新版本；正在编辑时只提示，由保存动作核对基线。
		a.state.RefreshQuickLook(a.loadLatestItem)
		if sum.Conflicts > 0 {
			a.reloadSyncConflicts()
			a.state.ShowToast(locales.AppSyncConflicts(sum.Conflicts))
		}
	})
}

/**
 * reportSyncStart 把启动结果写回界面。引擎只记录运行中的错误，启动失败需要在这里补上。
 */
func (a *amberApp) reportSyncStart(err error) {
	if errors.Is(err, syncengine.ErrDisabled) || errors.Is(err, errSyncTemporary) || errors.Is(err, errSyncHeld) || errors.Is(err, context.Canceled) {
		err = nil
	}
	if err != nil {
		log.Printf("amberclipper: 启动同步失败: %v", err)
	}
	a.postToUI(func() {
		a.sync.startErr = err
		a.renderSyncStatus()
	})
}

/**
 * applySyncStatus 处理一次引擎状态，较旧的快照直接丢弃。须在界面线程调用。
 */
func (a *amberApp) applySyncStatus(st syncengine.Status) {
	if st.Revision < a.sync.status.Revision {
		return
	}
	prev := a.sync.status
	a.sync.status = st
	if st.State != syncengine.StateStopped {
		a.sync.startErr = nil
	}
	a.renderSyncStatus()
	a.renderNearbyDevices()
	a.applyPairingStatus(st.Pairing)
	if st.State == syncengine.StateIdle && st.Transport == domain.SyncTransportWebDAV && !st.LastSyncedAt.Equal(prev.LastSyncedAt) {
		a.reloadSpaceDevices()
	}
	// 停止期间没有结论，保留上次的判断，重新启动后不会把同一个问题再提示一遍。
	if st.State == syncengine.StateIdle {
		held := !st.ClockHeldUntil.IsZero()
		if held && !a.sync.clockHeld {
			a.state.ShowToast(locales.AppSyncClockWrong())
		}
		a.sync.clockHeld = held
	}

	// 以错误类别判断是否已经提示过，语言切换不会让同一条提示再出现一次。
	var kind error
	if st.Notice != nil {
		var say func() string
		kind, say = syncErrorKind(st.Notice)
		if kind != a.sync.notice {
			a.state.ShowToast(say())
		}
	}
	a.sync.notice = kind
}

/**
 * renderSyncStatus 把引擎状态与启动错误合成为设置页的一句状态。
 */
func (a *amberApp) renderSyncStatus() {
	st, err := a.sync.status, a.sync.status.LastError
	if a.sync.startErr != nil {
		err = a.sync.startErr
	}
	out := amberui.SyncStatus{
		Phase: amberui.SyncPhaseIdle, LastSyncedAt: st.LastSyncedAt,
		Uploaded: st.LastSummary.Uploaded, Downloaded: st.LastSummary.Downloaded,
		RemoteMissing: errors.Is(err, syncengine.ErrRemoteReset), ClockHeldUntil: st.ClockHeldUntil,
	}
	switch {
	case st.State == syncengine.StateSyncing:
		out.Phase = amberui.SyncPhaseSyncing
	case err != nil && !errors.Is(err, syncengine.ErrNoDeviceReachable) && !errors.Is(err, context.Canceled):
		// 对方设备不在线是局域网同步的常态，不显示为故障。
		out.Phase, out.Error = amberui.SyncPhaseFailed, syncErrorText(err)
	}
	a.state.Sync.SetStatus(out)
}

func (a *amberApp) renderNearbyDevices() {
	devices := make([]amberui.SyncDiscoveredDevice, 0, len(a.sync.status.Nearby))
	for _, d := range a.sync.status.Nearby {
		devices = append(devices, amberui.SyncDiscoveredDevice{DeviceID: d.ID, Name: d.Name})
	}
	if !slices.Equal(devices, a.state.Sync.Discovered.Peek()) {
		a.state.Sync.SetDiscovered(devices)
	}
}

/** errSyncUnknown 为没有专门说明的同步错误的类别。 */
var errSyncUnknown = errors.New("amberclipper: unrecognized sync error")

/**
 * syncErrorText 把同步错误转换为可操作的说明，不包含地址、账号与任何凭证。
 */
func syncErrorText(err error) string {
	_, say := syncErrorKind(err)
	return say()
}

/**
 * syncErrorKind 返回错误所属的类别与对应说明，后者每次按当前语言生成。
 */
func syncErrorKind(err error) (kind error, say func() string) {
	for _, c := range []struct {
		target error
		say    func() string
	}{
		{syncengine.ErrPairingLocked, locales.AppSyncPairingLocked},
		{syncengine.ErrPairingRejected, locales.AppSyncPairingRejected},
		{syncengine.ErrPairingBusy, locales.AppSyncPairingBusy},
		{syncengine.ErrPairingInterrupted, locales.AppSyncPairingInterrupted},
		{syncengine.ErrPairingChanged, locales.AppSyncPairingChanged},
		{syncengine.ErrPairingClosed, locales.AppSyncPairingClosed},
		{syncengine.ErrSameDevice, locales.AppSyncSameDevice},
		{syncengine.ErrRevoked, locales.AppSyncRevoked},
		{syncengine.ErrRemoteReset, locales.AppSyncRemoteReset},
		{syncengine.ErrWrongPassphrase, locales.AppSyncWrongPassphrase},
		{syncengine.ErrWeakPassphrase, func() string { return locales.AppSyncWeakPassphrase(minSyncPassphrase) }},
		{syncengine.ErrPassphraseRequired, locales.AppSyncPassphraseRequired},
		{syncengine.ErrUnauthorized, locales.AppSyncUnauthorized},
		{syncengine.ErrInsecureURL, locales.AppSyncInsecureURL},
		{syncengine.ErrRemoteQuota, locales.AppSyncRemoteQuota},
		{syncengine.ErrTooLarge, locales.AppSyncTooLarge},
		{syncengine.ErrTampered, locales.AppSyncTampered},
		{syncengine.ErrRollback, locales.AppSyncRollback},
		{syncengine.ErrMissingBatch, locales.AppSyncMissingBatch},
		{syncengine.ErrNoDeviceReachable, locales.AppSyncNoDevice},
		{syncengine.ErrSecretStore, locales.AppSyncKeychain},
		{errSyncOtherServer, locales.AppSyncOtherServer},
		{errSyncTemporary, locales.AppTemporarySync},
		{errSyncHeld, locales.AppSyncHeld},
		{domain.ErrInvalidArgument, locales.AppSyncIncomplete},
	} {
		if errors.Is(err, c.target) {
			return c.target, c.say
		}
	}
	return errSyncUnknown, locales.AppSyncFailed
}

// ---------- 4. 设置页动作 ----------

/**
 * syncSettingsActions 返回同步分页的回调。总开关、传输方式、间隔、名称与图片开关由界面直接保存，
 * 经 handleSettingsChanged 统一生效，这里不重复处理。
 */
func (a *amberApp) syncSettingsActions() amberui.SyncSettingsActions {
	return amberui.SyncSettingsActions{
		OnOpen:              a.refreshSyncPage,
		OnSubmitWebDAV:      a.submitWebDAV,
		OnSyncNow:           a.syncNow,
		OnRecreateRemote:    a.recreateRemote,
		OnChangePassphrase:  a.changeSyncPassphrase,
		OnForgetCredentials: a.forgetSyncCredentials,
		OnRefreshDevices:    a.refreshNearbyDevices,
		OnSetPairingWindow:  a.setPairingWindow,
		OnStartPairing:      a.startPairing,
		OnConfirmPairing: func(string) {
			// 在点击的一刻取下界面显示的配对码，引擎据此拒绝用户没有核对过的连接。
			id, code := a.sync.pairing.ID, a.state.Sync.Pairing.Peek().Code
			a.pairingAction(func() error { return a.sync.engine.ConfirmPairing(id, code, true) })
		},
		OnCancelPairing:   func(string) { a.cancelPairing() },
		OnRevokePeer:      a.revokeSyncPeer,
		OnReloadConflicts: a.reloadSyncConflicts,
		OnRestoreConflict: a.restoreSyncConflict,
		OnDismissConflict: a.dismissSyncConflict,
	}
}

/**
 * refreshSyncPage 在分页展示时读取本机已有的信息，不联网。
 */
func (a *amberApp) refreshSyncPage() {
	a.renderSyncStatus()
	a.reloadSyncPeers()
	a.reloadSyncConflicts()
	// 读取钥匙串可能弹出系统授权，只在确实使用 WebDAV 时进行。其他情况凭资料库中的归属判断是否留有凭证。
	if usesWebDAV(a.settingsSvc.Current()) && !a.migration.temporary {
		a.goBackground(a.refreshSavedCredentials)
		a.reloadSpaceDevices()
		return
	}
	a.goBackground(func() {
		if owner, err := a.sync.secrets.owner(a.ctx); err == nil {
			a.postToUI(func() { a.state.Sync.SetPasswordServer(owner) })
		}
	})
}

/**
 * reloadSpaceDevices 重新读取同一 WebDAV 同步空间中的其他设备，只读本机记录，不联网。
 */
func (a *amberApp) reloadSpaceDevices() {
	a.goBackground(func() {
		list, err := a.sync.engine.Devices(a.ctx)
		if err != nil {
			if a.ctx.Err() == nil {
				log.Printf("amberclipper: 读取同步空间中的设备失败: %v", err)
			}
			return
		}
		out := make([]amberui.SyncSpaceDevice, 0, len(list))
		for _, d := range list {
			if d.Transport == domain.SyncTransportWebDAV {
				out = append(out, amberui.SyncSpaceDevice{DeviceID: d.ID, Name: d.Name, LastSeenAt: d.LastSyncedAt})
			}
		}
		a.postToUI(func() { a.state.Sync.SetSpaceDevices(out) })
	})
}

func (a *amberApp) refreshSavedCredentials() {
	seq := a.sync.credentialSeq.Add(1)
	saved, err := a.sync.engine.HasRemembered(domain.SyncTransportWebDAV)
	if err != nil {
		log.Printf("amberclipper: 读取系统钥匙串失败: %v", err)
	}
	owner, err := a.sync.secrets.owner(a.ctx)
	if err != nil && a.ctx.Err() == nil {
		log.Print(err)
	}
	// 引擎总是同时保存密码与组密钥。归属不明的密码不会被使用，界面上同样视为没有保存。
	a.postToUI(func() {
		if seq < a.sync.credentialShown {
			return
		}
		a.sync.credentialShown = seq
		a.state.Sync.SetPasswordServer(owner)
		a.state.Sync.SetCredentialsSaved(saved && owner != "", saved)
	})
}

/**
 * submitWebDAV 使用新凭证重启同步并立即核对。凭证由引擎在登录成功后写入系统钥匙串，
 * 同步口令本身不保存，只保存由它解开的组密钥。
 */
func (a *amberApp) submitWebDAV(cfg amberui.SyncWebDAVSubmission) {
	a.connectWebDAV(syncengine.Credentials{
		Passphrase: []byte(cfg.Passphrase), WebDAVPassword: []byte(cfg.Password), Remember: true,
	}, amberui.WebDAVOrigin(cfg.URL), func(err error) {
		switch {
		case cfg.Test && err != nil:
			a.state.Sync.SetTestResult(false, syncErrorText(err))
			a.followText(a.state.Sync.TestMessage, func() string { return syncErrorText(err) })
		case cfg.Test:
			a.state.Sync.SetTestResult(true, "")
		case err != nil:
			a.showSettingsError(func() string { return locales.AppSyncSavedNotConnected(syncErrorText(err)) })
		default:
			a.state.ShowToast(locales.AppSyncSaved())
		}
	})
}

/**
 * connectWebDAV 在后台以给定凭证重启并同步一轮。
 * @param origin 新密码所属的服务器。
 * @param done 在界面线程接收结果。
 */
func (a *amberApp) connectWebDAV(cred syncengine.Credentials, origin string, done func(error)) {
	// 取代刚刚由地址变更触发、尚未执行的重启。
	a.sync.gen.Add(1)
	a.goBackground(func() {
		err := a.restartSync(a.ctx, cred, origin)
		a.reportSyncStart(err)
		if err == nil {
			err = a.sync.engine.SyncNow(a.ctx)
		}
		a.postToUI(func() { done(err) })
		a.refreshSavedCredentials()
	})
}

/**
 * syncNow 立即同步一轮。引擎没有运行时先尝试启动，例如上次因缺少口令而没有启动。
 */
func (a *amberApp) syncNow() {
	a.goBackground(func() {
		var err error
		if a.sync.engine.Status().State == syncengine.StateStopped {
			err = a.restartSync(a.ctx, syncengine.Credentials{}, "")
			a.reportSyncStart(err)
		}
		if err == nil {
			err = a.sync.engine.SyncNow(a.ctx)
		}
		a.postToUI(func() {
			// 界面在点击时已经切到进行中，必须写回最终状态。
			a.renderSyncStatus()
			if errors.Is(err, syncengine.ErrNoDeviceReachable) {
				a.state.ShowToast(syncErrorText(err))
			}
		})
	})
}

/**
 * recreateRemote 在用户确认后重建服务器上的同步空间。刚刚输入过口令时直接沿用，否则需要先在表单里重新填写：
 * 密钥文件由口令包裹，而口令从不保存。
 */
func (a *amberApp) recreateRemote() {
	y := a.state.Sync
	pass := y.PassphraseDraft.Peek()
	if pass != "" && (utf8.RuneCountInString(pass) < minSyncPassphrase || pass != y.PassphraseConfirmDraft.Peek()) {
		a.showText(y.FormError, locales.AppSyncRebuildNeedsPassphrase)
		return
	}
	y.FormError.Set("")
	y.ClearSecrets()
	a.goBackground(func() {
		err := a.sync.engine.RecreateRemote(a.ctx, []byte(pass))
		a.postToUI(func() {
			switch {
			case errors.Is(err, syncengine.ErrPassphraseRequired):
				a.showText(y.FormError, locales.AppSyncRebuildNeedsPassphrase)
			case err != nil:
				a.showSettingsError(func() string { return locales.AppSyncRebuildFailed(syncErrorText(err)) })
			default:
				a.state.ShowToast(locales.AppSyncRebuilt())
			}
		})
		a.refreshSavedCredentials()
	})
}

/**
 * changeSyncPassphrase 更换同步口令。引擎没有运行时先以已保存的凭证启动。
 * @param next 新口令，界面已经核对过长度与两次输入。
 */
func (a *amberApp) changeSyncPassphrase(next string) {
	a.goBackground(func() {
		var err error
		if a.sync.engine.Status().State == syncengine.StateStopped {
			err = a.restartSync(a.ctx, syncengine.Credentials{}, "")
			a.reportSyncStart(err)
		}
		if err == nil {
			err = a.sync.engine.ChangePassphrase(a.ctx, []byte(next))
		}
		if errors.Is(err, syncengine.ErrPassphraseRequired) {
			// 刚启动、还没有完成首轮时没有解开旧密钥，先同步一轮再试。
			if err = a.sync.engine.SyncNow(a.ctx); err == nil {
				err = a.sync.engine.ChangePassphrase(a.ctx, []byte(next))
			}
		}
		if err != nil {
			log.Printf("amberclipper: 更换同步口令失败: %v", err)
		}
		a.postToUI(func() {
			a.state.Sync.FinishPassphraseChange()
			if err != nil {
				// 服务器可能已经收下新的密钥文件，只是回应没有送达。
				a.showSettingsError(func() string { return locales.AppSyncPassphraseNotChanged(syncErrorText(err)) })
				return
			}
			a.state.ShowToast(locales.AppSyncPassphraseChanged())
		})
	})
}

/**
 * forgetSyncCredentials 停止同步后删除钥匙串中的全部同步凭证。先停止，正在运行的同步才不会把密钥重新写回。
 * 仍启用 WebDAV 时随后重新启动会失败，状态区据此提示需要重新填写。
 */
func (a *amberApp) forgetSyncCredentials() {
	a.sync.gen.Add(1)
	a.goBackground(func() {
		a.sync.opMu.Lock()
		ctx, cancel := context.WithTimeout(a.ctx, syncStopWait)
		err := a.sync.engine.Stop(ctx)
		cancel()
		if err == nil {
			err = a.sync.engine.ForgetCredentials()
		}
		a.sync.opMu.Unlock()
		if err != nil {
			log.Printf("amberclipper: 清除同步凭证失败: %v", err)
		}
		a.reportSyncStart(a.restartSync(a.ctx, syncengine.Credentials{}, ""))
		if usesWebDAV(a.settingsSvc.Current()) || err != nil {
			a.refreshSavedCredentials()
		} else {
			seq := a.sync.credentialSeq.Add(1)
			a.postToUI(func() {
				a.sync.credentialShown = seq
				a.state.Sync.SetPasswordServer("")
				a.state.Sync.SetCredentialsSaved(false, false)
			})
		}
		a.postToUI(func() {
			if err != nil {
				a.showSettingsError(locales.AppSyncCredentialsNotCleared)
				return
			}
			a.state.ShowToast(locales.AppSyncCredentialsCleared())
		})
	})
}

// ---------- 5. 局域网配对 ----------

/**
 * refreshNearbyDevices 等待一次应答窗口后写回附近设备。发现由引擎持续进行，这里只负责结束界面的搜索态。
 */
func (a *amberApp) refreshNearbyDevices() {
	a.goBackground(func() {
		select {
		case <-time.After(syncDiscoverWait):
		case <-a.ctx.Done():
			return
		}
		st := a.sync.engine.Status()
		a.postToUI(func() {
			a.state.Sync.Discovering.Set(false)
			if st.Revision >= a.sync.status.Revision {
				a.sync.status.Nearby = st.Nearby
			}
			a.renderNearbyDevices()
		})
	})
}

/**
 * pairingAction 在后台执行配对操作，失败时提示。
 */
func (a *amberApp) pairingAction(run func() error) {
	a.goBackground(func() {
		if err := run(); err != nil {
			a.postToUI(func() { a.showSettingsError(func() string { return pairingErrorText(err) }) })
		}
	})
}

func pairingErrorText(err error) string {
	if errors.Is(err, syncengine.ErrNotRunning) {
		return locales.AppSyncLANNotReady()
	}
	return syncErrorText(err)
}

/**
 * refreshPairingError 在语言切换后重写配对区仍在展示的失败原因。须在界面线程调用。
 */
func (a *amberApp) refreshPairingError() {
	p := a.state.Sync.Pairing.Peek()
	if p.Phase != amberui.SyncPairingFailed || a.sync.pairingErr == nil {
		return
	}
	p.Error = pairingErrorText(a.sync.pairingErr)
	a.state.Sync.SetPairing(p)
}

func (a *amberApp) setPairingWindow(open bool) {
	run := a.sync.engine.ClosePairing
	if open {
		run = a.sync.engine.OpenPairing
	}
	a.pairingAction(run)
}

/**
 * startPairing 向附近的设备发起配对。两端都要处于可配对状态，本机的窗口在这里自动打开。
 */
func (a *amberApp) startPairing(deviceID string) {
	a.sync.outgoing, a.sync.dismissed = true, ""
	open := a.state.Sync.PairingWindow.Peek()
	a.goBackground(func() {
		var err error
		if !open {
			err = a.sync.engine.OpenPairing()
		}
		if err == nil {
			err = a.sync.engine.PairWith(deviceID)
		}
		if err == nil {
			return
		}
		a.postToUI(func() {
			a.sync.outgoing = false
			p := a.state.Sync.Pairing.Peek()
			// 引擎状态已经展示过的失败不再覆盖，用户主动取消的也不再提示。
			if p.Phase == amberui.SyncPairingConnecting {
				a.sync.pairingErr = err
				p.Phase, p.Error = amberui.SyncPairingFailed, pairingErrorText(err)
				a.state.Sync.SetPairing(p)
			}
		})
	})
}

/**
 * cancelPairing 拒绝当前配对。已经显示配对码时通知对方，否则直接关闭窗口以中断连接。
 */
func (a *amberApp) cancelPairing() {
	a.sync.outgoing = false
	a.sync.dismissed = a.sync.pairing.ID
	shown := a.sync.pairing
	comparing := shown.State == syncengine.PairingComparing
	a.goBackground(func() {
		if comparing && a.sync.engine.ConfirmPairing(shown.ID, shown.Code, false) == nil {
			return
		}
		// 窗口可能已经自行关闭，此时没有需要中断的连接。
		_ = a.sync.engine.ClosePairing()
	})
}

/**
 * applyPairingStatus 把引擎的配对进展映射到设置页。对方发起时设置页可能没有打开，需要主动呈现配对码。
 */
func (a *amberApp) applyPairingStatus(p *syncengine.PairingStatus) {
	y := a.state.Sync
	var next syncengine.PairingStatus
	if p != nil {
		next = *p
	}
	prev := a.sync.pairing
	a.sync.pairing = next
	if next.State == prev.State && next.ID == prev.ID && next.Code == prev.Code && next.Attempts == prev.Attempts && next.ExpiresAt.Equal(prev.ExpiresAt) {
		return
	}

	shown := y.Pairing.Peek()
	fail := func() {
		if shown.Phase != amberui.SyncPairingNone && shown.Phase != amberui.SyncPairingFailed {
			a.sync.pairingErr = cmpErr(next.Err, syncengine.ErrPairingClosed)
			shown.Phase, shown.Code, shown.Error = amberui.SyncPairingFailed, "", pairingErrorText(a.sync.pairingErr)
			y.SetPairing(shown)
		}
		a.sync.outgoing = false
	}
	switch next.State {
	case syncengine.PairingOpen:
		y.SetPairingWindow(true)
	case syncengine.PairingComparing:
		y.SetPairingWindow(true)
		if next.ID == a.sync.dismissed {
			return
		}
		y.SetPairing(amberui.SyncPairing{
			Phase: amberui.SyncPairingCompare, DeviceID: shown.DeviceID, DeviceName: next.PeerName,
			Code: next.Code, Incoming: !a.sync.outgoing,
		})
		if !a.sync.outgoing {
			a.presentSyncPage()
		}
	case syncengine.PairingConfirmed:
		shown.Phase, shown.DeviceName = amberui.SyncPairingWaiting, next.PeerName
		y.SetPairing(shown)
	case syncengine.PairingDone:
		y.SetPairingWindow(false)
		y.FinishPairing()
		a.sync.outgoing = false
		a.reloadSyncPeers()
		a.state.ShowToast(locales.AppSyncPaired(next.PeerName))
	case syncengine.PairingFailed:
		// 窗口仍然打开，可以继续尝试。
		fail()
	default:
		y.SetPairingWindow(false)
		fail()
	}
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

/**
 * presentSyncPage 让同步分页出现在用户面前，优先使用已经打开的独立设置窗。
 */
func (a *amberApp) presentSyncPage() {
	a.mu.Lock()
	prefs, panel := a.prefsWin, a.panelCtrl
	a.mu.Unlock()
	if prefs != nil && prefs.IsVisible() {
		a.state.SettingsTab.Set(amberui.SettingsTabSync)
		prefs.Focus()
		return
	}
	a.state.OpenSettings(amberui.SettingsTabSync)
	if panel != nil && !panel.IsVisible() {
		panel.Show()
	}
}

/**
 * reloadSyncPeers 重新读取已配对的局域网设备。
 */
func (a *amberApp) reloadSyncPeers() {
	a.goBackground(func() {
		peers, err := a.store.Sync().ListPeers(a.ctx)
		if err != nil {
			if a.ctx.Err() == nil {
				log.Printf("amberclipper: 读取已配对设备失败: %v", err)
			}
			return
		}
		peers = slices.DeleteFunc(peers, func(p domain.SyncPeer) bool {
			return p.Transport != domain.SyncTransportLAN || p.CertFingerprint == ""
		})
		a.postToUI(func() { a.state.Sync.SetPeers(peers) })
	})
}

func (a *amberApp) revokeSyncPeer(deviceID string) {
	a.goBackground(func() {
		err := a.sync.engine.RevokeDevice(a.ctx, deviceID, domain.SyncTransportLAN)
		a.postToUI(func() {
			a.reloadSyncPeers()
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				log.Printf("amberclipper: 撤销配对失败: %v", err)
				a.showSettingsError(locales.AppSyncRevokeFailed)
				return
			}
			a.state.ShowToast(locales.AppSyncPairingRevoked())
		})
	})
}

// ---------- 6. 冲突副本 ----------

func (a *amberApp) reloadSyncConflicts() {
	a.goBackground(func() {
		conflicts, err := a.sync.engine.Conflicts(a.ctx, syncConflictLimit)
		if err != nil {
			if a.ctx.Err() == nil {
				log.Printf("amberclipper: 读取冲突副本失败: %v", err)
			}
			return
		}
		a.postToUI(func() { a.state.Sync.SetConflicts(conflicts) })
	})
}

func (a *amberApp) restoreSyncConflict(id int64) {
	a.goBackground(func() {
		_, err := a.sync.engine.RestoreConflict(a.ctx, id)
		a.postToUI(func() {
			a.reloadSyncConflicts()
			if err != nil {
				log.Printf("amberclipper: 恢复冲突副本失败: %v", err)
				a.showSettingsError(locales.AppSyncConflictRestoreFailed)
				return
			}
			a.reloadAllData()
			a.state.ShowToast(locales.AppSyncConflictRestored())
		})
	})
}

func (a *amberApp) dismissSyncConflict(id int64) {
	a.goBackground(func() {
		err := a.sync.engine.DismissConflict(a.ctx, id)
		a.postToUI(func() {
			a.reloadSyncConflicts()
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				log.Printf("amberclipper: 删除冲突副本失败: %v", err)
				a.showSettingsError(locales.AppSyncConflictDeleteFailed)
				return
			}
			a.state.ShowToast(locales.AppSyncConflictDeleted())
		})
	})
}
