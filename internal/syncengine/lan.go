package syncengine

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

const (
	beaconInterval     = 30 * time.Second
	beaconPairInterval = 3 * time.Second
	nearbyTTL          = 2 * time.Minute
	maxNearby          = 64
	maxInbound         = 8
	handshakeTimeout   = 10 * time.Second
)

/**
 * NearbyDevice 为局域网中发现的设备。名称由对方自行声明，配对前不能当作身份依据。
 */
type NearbyDevice struct {
	/** ID 为对方本次启动的随机编号，传给 Engine.PairWith。 */
	ID      string
	Name    string
	Pairing bool

	addr     string
	lastSeen time.Time
	/** stranger 表示连接后发现不是已配对设备，本次运行内不再尝试。 */
	stranger bool
}

/**
 * lanRuntime 持有局域网同步的全部资源，随引擎启动创建、停止时全部关闭。
 */
type lanRuntime struct {
	ctx           context.Context
	spawn         func(func())
	clock         Clock
	random        io.Reader
	net           Network
	store         *storage.Store
	id            *identity
	ring          *keyring
	rejected      *rejected
	device        string
	name          string
	includeImages bool
	keepAfter     func(ctx context.Context) (time.Time, error)
	/** changed 通知界面刷新，synced 上报由对端发起的同步结果，arrived 表示出现了新设备。 */
	changed func()
	synced  func(Summary, error)
	arrived func()

	session  string
	listener net.Listener
	packets  net.PacketConn
	wake     chan struct{}
	inbound  chan struct{}

	/** peerMu 让设备记录的「核对再写入」与撤销互斥，先于 mu 获取。 */
	peerMu sync.Mutex

	mu     sync.Mutex
	nearby map[string]*NearbyDevice
	peers  []domain.SyncPeer
	conns  map[*tls.Conn]string
	pair   *pairing
}

/**
 * start 打开监听与发现。任何一步失败都会关闭已经打开的资源。
 */
func (l *lanRuntime) start() (err error) {
	session := make([]byte, 8)
	if _, err := io.ReadFull(l.random, session); err != nil {
		return err
	}
	l.session = hex.EncodeToString(session)
	l.wake, l.inbound = make(chan struct{}, 1), make(chan struct{}, maxInbound)
	l.nearby, l.conns = map[string]*NearbyDevice{}, map[*tls.Conn]string{}
	if err := l.reloadPeers(l.ctx); err != nil {
		return err
	}
	if l.listener, err = l.net.Listen(); err != nil {
		return fmt.Errorf("syncengine: listen on local network: %w", err)
	}
	if l.packets, err = l.net.ListenBeacon(); err != nil {
		_ = l.listener.Close()
		return fmt.Errorf("syncengine: open discovery socket: %w", err)
	}
	context.AfterFunc(l.ctx, func() {
		_ = l.listener.Close()
		_ = l.packets.Close()
		l.mu.Lock()
		defer l.mu.Unlock()
		for c := range l.conns {
			_ = c.Close()
		}
	})
	l.spawn(l.acceptLoop)
	l.spawn(l.beaconLoop)
	l.spawn(l.discoverLoop)
	return nil
}

func (l *lanRuntime) reloadPeers(ctx context.Context) error {
	all, err := l.store.Sync().ListPeers(ctx)
	if err != nil {
		return err
	}
	lan := slices.DeleteFunc(all, func(p domain.SyncPeer) bool {
		return p.Transport != domain.SyncTransportLAN || p.CertFingerprint == ""
	})
	l.mu.Lock()
	l.peers = lan
	l.mu.Unlock()
	return nil
}

func (l *lanRuntime) savePeer(p domain.SyncPeer) error {
	l.peerMu.Lock()
	defer l.peerMu.Unlock()
	// 对端更换过设备标识后重新配对时，同一证书只保留一条记录。
	if old, ok := l.peerByFingerprint(p.CertFingerprint); ok && old.DeviceID != p.DeviceID {
		if err := l.store.Sync().DeletePeer(l.ctx, old.DeviceID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return l.savePeerLocked(p)
}

/**
 * refreshPeer 更新仍处于配对状态的设备。同步结束与撤销可能同时发生，不加互斥会把刚撤销的设备重新写回去。
 * @param device 对端此刻使用的设备标识，与记录不同时以它为准。
 */
func (l *lanRuntime) refreshPeer(p domain.SyncPeer, device string) error {
	l.peerMu.Lock()
	defer l.peerMu.Unlock()
	if _, ok := l.peerByFingerprint(p.CertFingerprint); !ok {
		return ErrRevoked
	}
	old := p.DeviceID
	if device == old {
		return l.savePeerLocked(p)
	}
	l.mu.Lock()
	taken := slices.ContainsFunc(l.peers, func(o domain.SyncPeer) bool { return o.DeviceID == device })
	l.mu.Unlock()
	if taken {
		return fmt.Errorf("%w: device id belongs to another paired device", ErrTampered)
	}
	p.DeviceID = device
	if err := l.store.Sync().UpsertPeer(l.ctx, p); err != nil {
		return err
	}
	if err := l.store.Sync().DeletePeer(l.ctx, old); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	return l.reloadPeers(l.ctx)
}

func (l *lanRuntime) savePeerLocked(p domain.SyncPeer) error {
	if err := l.store.Sync().UpsertPeer(l.ctx, p); err != nil {
		return err
	}
	return l.reloadPeers(l.ctx)
}

func (l *lanRuntime) peerByFingerprint(fp string) (domain.SyncPeer, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.peers {
		if p.CertFingerprint == fp {
			return p, true
		}
	}
	return domain.SyncPeer{}, false
}

/**
 * revoke 解除配对并立即断开该设备的连接。
 */
func (l *lanRuntime) revoke(ctx context.Context, deviceID string) error {
	l.peerMu.Lock()
	defer l.peerMu.Unlock()
	l.mu.Lock()
	var fp string
	for _, p := range l.peers {
		if p.DeviceID == deviceID {
			fp = p.CertFingerprint
		}
	}
	l.mu.Unlock()
	if err := l.store.Sync().DeletePeer(ctx, deviceID); err != nil {
		return err
	}
	if err := l.reloadPeers(ctx); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for c, got := range l.conns {
		if got == fp {
			_ = c.Close()
		}
	}
	return nil
}

// ---------- TLS ----------

func peerFingerprint(cs tls.ConnectionState) (string, error) {
	if len(cs.PeerCertificates) != 1 {
		return "", errors.New("syncengine: peer must present exactly one certificate")
	}
	return sumHex(cs.PeerCertificates[0].Raw), nil
}

/**
 * tlsConfig 生成单次握手使用的配置。自签证书无法由系统信任链验证，因此关闭默认校验，改由 VerifyConnection 固定指纹。
 * @param alpn 同步连接要求指纹已配对；配对连接接受任意证书，随后由配对码认证。
 */
func (l *lanRuntime) tlsConfig(alpn string) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{l.id.cert},
		ClientAuth:             tls.RequireAnyClientCert,
		InsecureSkipVerify:     true,
		NextProtos:             []string{alpn},
		SessionTicketsDisabled: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			fp, err := peerFingerprint(cs)
			if err != nil {
				return err
			}
			if cs.NegotiatedProtocol != alpn {
				return errors.New("syncengine: unexpected protocol")
			}
			if alpn == alpnSync {
				if _, ok := l.peerByFingerprint(fp); !ok {
					return errStranger
				}
			}
			return nil
		},
	}
}

var errStranger = errors.New("syncengine: certificate is not paired")

func (l *lanRuntime) pairingOpen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pair != nil && l.pair.ctx.Err() == nil && l.clock.Now().Before(l.pair.status.ExpiresAt)
}

func (l *lanRuntime) serverConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			switch {
			case slices.Equal(hello.SupportedProtos, []string{alpnSync}):
				return l.tlsConfig(alpnSync), nil
			case slices.Equal(hello.SupportedProtos, []string{alpnPair}) && l.pairingOpen():
				return l.tlsConfig(alpnPair), nil
			}
			return nil, errors.New("syncengine: connection refused")
		},
	}
}

func (l *lanRuntime) track(c *tls.Conn, fp string) func() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.conns[c] = fp
	if l.ctx.Err() != nil {
		_ = c.Close()
	}
	return func() {
		_ = c.Close()
		l.mu.Lock()
		delete(l.conns, c)
		l.mu.Unlock()
	}
}

func (l *lanRuntime) acceptLoop() {
	for {
		raw, err := l.listener.Accept()
		if err != nil {
			if l.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			if sleep(l.ctx, l.clock, time.Second) != nil {
				return
			}
			continue
		}
		if !localAddr(raw.RemoteAddr().String()) {
			_ = raw.Close()
			continue
		}
		select {
		case l.inbound <- struct{}{}:
		default:
			_ = raw.Close()
			continue
		}
		l.spawn(func() {
			defer func() { <-l.inbound }()
			l.handle(tls.Server(raw, l.serverConfig()))
		})
	}
}

func (l *lanRuntime) handshake(ctx context.Context, c *tls.Conn) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	if err := c.HandshakeContext(ctx); err != nil {
		return "", err
	}
	return peerFingerprint(c.ConnectionState())
}

func (l *lanRuntime) handle(c *tls.Conn) {
	untrack := l.track(c, "")
	defer untrack()
	fp, err := l.handshake(l.ctx, c)
	if err != nil {
		return
	}
	l.mu.Lock()
	l.conns[c] = fp
	l.mu.Unlock()
	f, err := newFrameConn(c, false)
	if err != nil {
		return
	}
	defer f.release()
	if c.ConnectionState().NegotiatedProtocol == alpnPair {
		_ = l.pairOver(f, fp, "")
		return
	}
	// 握手与登记之间可能刚被撤销，以登记之后的状态为准。
	peer, ok := l.peerByFingerprint(fp)
	if !ok {
		return
	}
	sum, err := l.exchange(l.ctx, f, peer, "")
	if l.ctx.Err() == nil {
		l.synced(sum, err)
	}
}

func (l *lanRuntime) exchange(ctx context.Context, f *frameConn, peer domain.SyncPeer, addr string) (Summary, error) {
	keep, err := l.keepAfter(ctx)
	if err != nil {
		return Summary{}, err
	}
	x := &lanExchange{
		store: l.store, device: l.device, name: l.name, includeImages: l.includeImages,
		keepAfter: keep, rejected: l.rejected, ring: l.ring, now: l.clock.Now,
	}
	sum, theirs, err := x.run(ctx, f, peer)
	if err != nil {
		return sum, err
	}
	now := l.clock.Now()
	peer.Name, peer.LastSeenAt, peer.LastSyncedAt = theirs.Name, &now, &now
	if addr != "" {
		peer.Address = addr
	}
	return sum, l.refreshPeer(peer, theirs.Device)
}

// ---------- 主动同步 ----------

/**
 * round 依次与全部可达的已配对设备同步。
 */
func (l *lanRuntime) round(ctx context.Context) (Summary, error) {
	type target struct{ addr, session string }
	var targets []target
	l.mu.Lock()
	peers := len(l.peers)
	for id, n := range l.nearby {
		if !n.stranger {
			targets = append(targets, target{n.addr, id})
		}
	}
	for _, p := range l.peers {
		if p.Address != "" && !slices.ContainsFunc(targets, func(t target) bool { return t.addr == p.Address }) {
			targets = append(targets, target{addr: p.Address})
		}
	}
	l.mu.Unlock()
	var total Summary
	if peers == 0 {
		return total, nil
	}
	done := map[string]bool{}
	var errs []error
	for _, t := range targets {
		if len(done) == peers {
			break
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
		sum, device, err := l.syncWith(ctx, t.addr, done)
		total.add(sum)
		switch {
		case errors.Is(err, errStranger):
			l.mu.Lock()
			if n := l.nearby[t.session]; n != nil {
				n.stranger = true
			}
			l.mu.Unlock()
		case err != nil && device != "":
			errs = append(errs, err)
		case err == nil && device != "":
			done[device] = true
		}
	}
	if ctx.Err() != nil {
		return total, ctx.Err()
	}
	if len(done) == 0 && len(errs) == 0 {
		return total, ErrNoDeviceReachable
	}
	return total, errors.Join(errs...)
}

/**
 * syncWith 连接一个地址并同步。返回的设备标识为空表示没有连上已配对设备，这类失败不算同步错误。
 */
func (l *lanRuntime) syncWith(ctx context.Context, addr string, done map[string]bool) (Summary, string, error) {
	c, fp, err := l.dial(ctx, addr, alpnSync)
	if err != nil {
		return Summary{}, "", err
	}
	untrack := l.track(c, fp)
	defer untrack()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	peer, ok := l.peerByFingerprint(fp)
	if !ok || done[peer.DeviceID] {
		return Summary{}, "", nil
	}
	f, err := newFrameConn(c, true)
	if err != nil {
		return Summary{}, peer.DeviceID, err
	}
	defer f.release()
	sum, err := l.exchange(ctx, f, peer, addr)
	// TLS 1.3 中服务端在客户端完成握手之后才校验客户端证书，拒绝以告警的形式出现在首次读取时。
	var alert *net.OpError
	if errors.As(err, &alert) && alert.Op == "remote error" {
		err = ErrRevoked
	}
	return sum, peer.DeviceID, err
}

func (l *lanRuntime) dial(ctx context.Context, addr, alpn string) (*tls.Conn, string, error) {
	if !localAddr(addr) {
		return nil, "", errStranger
	}
	dialCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	raw, err := l.net.DialContext(dialCtx, addr)
	if err != nil {
		return nil, "", err
	}
	c := tls.Client(raw, l.tlsConfig(alpn))
	fp, err := l.handshake(ctx, c)
	if err != nil {
		_ = c.Close()
		return nil, "", err
	}
	return c, fp, nil
}

/**
 * pairWith 主动与发现的设备配对。
 */
func (l *lanRuntime) pairWith(session string) error {
	l.mu.Lock()
	n := l.nearby[session]
	addr := ""
	if n != nil {
		addr = n.addr
	}
	l.mu.Unlock()
	if addr == "" {
		return domain.ErrNotFound
	}
	c, fp, err := l.dial(l.ctx, addr, alpnPair)
	if err != nil {
		return err
	}
	untrack := l.track(c, fp)
	defer untrack()
	f, err := newFrameConn(c, true)
	if err != nil {
		return err
	}
	defer f.release()
	if err := l.pairOver(f, fp, addr); err != nil {
		return err
	}
	l.mu.Lock()
	if n := l.nearby[session]; n != nil {
		n.stranger = false
	}
	l.mu.Unlock()
	l.arrived()
	return nil
}

// ---------- 发现 ----------

func (l *lanRuntime) announce() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *lanRuntime) beaconLoop() {
	port := 0
	if _, p, err := net.SplitHostPort(l.listener.Addr().String()); err == nil {
		port, _ = strconv.Atoi(p)
	}
	for {
		open := l.pairingOpen()
		if data, err := encodeBeacon(beacon{Session: l.session, Name: l.name, Port: port, Pairing: open}); err == nil {
			for _, addr := range l.net.BroadcastAddrs() {
				// 单个接口暂时不可用不影响其他接口，下个周期会再次尝试。
				_, _ = l.packets.WriteTo(data, addr)
			}
		}
		l.expireNearby()
		wait := beaconInterval
		if open {
			wait = beaconPairInterval
		}
		timer, stop := l.clock.NewTimer(wait)
		select {
		case <-l.ctx.Done():
			stop()
			return
		case <-l.wake:
		case <-timer:
		}
		stop()
	}
}

func (l *lanRuntime) expireNearby() {
	l.mu.Lock()
	gone := false
	for id, n := range l.nearby {
		if l.clock.Now().Sub(n.lastSeen) > nearbyTTL {
			delete(l.nearby, id)
			gone = true
		}
	}
	l.mu.Unlock()
	if gone {
		l.changed()
	}
}

func (l *lanRuntime) discoverLoop() {
	buf := make([]byte, maxBeaconBytes+1)
	for {
		n, from, err := l.packets.ReadFrom(buf)
		if err != nil {
			if l.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			if sleep(l.ctx, l.clock, time.Second) != nil {
				return
			}
			continue
		}
		b, ok := decodeBeacon(buf[:n])
		if !ok || b.Session == l.session {
			continue
		}
		host, _, err := net.SplitHostPort(from.String())
		addr := net.JoinHostPort(host, strconv.Itoa(b.Port))
		if err != nil || !localAddr(addr) {
			continue
		}
		l.discovered(b, addr)
	}
}

func (l *lanRuntime) discovered(b beacon, addr string) {
	l.mu.Lock()
	n := l.nearby[b.Session]
	fresh := n == nil
	if fresh {
		if len(l.nearby) >= maxNearby {
			l.mu.Unlock()
			return
		}
		n = &NearbyDevice{ID: b.Session}
		l.nearby[b.Session] = n
	}
	updated := fresh || n.Name != b.Name || n.Pairing != b.Pairing
	n.Name, n.Pairing, n.addr, n.lastSeen = b.Name, b.Pairing, addr, l.clock.Now()
	paired := len(l.peers) > 0
	l.mu.Unlock()
	if updated {
		l.changed()
	}
	if fresh {
		// 新出现的设备也要尽快收到本机的报文，不必等到下个周期。
		l.announce()
		if paired {
			l.arrived()
		}
	}
}

func (l *lanRuntime) snapshot() ([]NearbyDevice, *PairingStatus) {
	l.mu.Lock()
	defer l.mu.Unlock()
	list := make([]NearbyDevice, 0, len(l.nearby))
	for _, n := range l.nearby {
		list = append(list, NearbyDevice{ID: n.ID, Name: n.Name, Pairing: n.Pairing})
	}
	slices.SortFunc(list, func(a, b NearbyDevice) int {
		if a.Name != b.Name {
			if a.Name < b.Name {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	if l.pair == nil {
		return list, nil
	}
	status := l.pair.status
	return list, &status
}

func unmarshalStrict(raw []byte, v any) error {
	if json.Unmarshal(raw, v) != nil {
		return fmt.Errorf("%w: malformed message", ErrTampered)
	}
	return nil
}
