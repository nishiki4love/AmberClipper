package syncengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

// ---------- 内存广播与回环网络 ----------

/** lanBus 在内存中转发发现报文，TCP 只使用回环地址。 */
type lanBus struct {
	mu      sync.Mutex
	members map[*busConn]bool
	log     [][]byte
}

func newBus() *lanBus { return &lanBus{members: map[*busConn]bool{}} }

type busPacket struct {
	data []byte
	from net.Addr
}

type busConn struct {
	bus    *lanBus
	in     chan busPacket
	closed chan struct{}
	once   sync.Once
}

func (c *busConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case m := <-c.in:
		return copy(p, m.data), m.from, nil
	case <-c.closed:
		return 0, nil, net.ErrClosed
	}
}

func (c *busConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	c.bus.mu.Lock()
	defer c.bus.mu.Unlock()
	data := bytes.Clone(p)
	c.bus.log = append(c.bus.log, data)
	for m := range c.bus.members {
		select {
		case m.in <- busPacket{data, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}}:
		default:
		}
	}
	return len(p), nil
}

func (c *busConn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		c.bus.mu.Lock()
		delete(c.bus.members, c)
		c.bus.mu.Unlock()
	})
	return nil
}

func (c *busConn) LocalAddr() net.Addr              { return &net.UDPAddr{} }
func (c *busConn) SetDeadline(time.Time) error      { return nil }
func (c *busConn) SetReadDeadline(time.Time) error  { return nil }
func (c *busConn) SetWriteDeadline(time.Time) error { return nil }

/** testNetwork 记录引擎对网络的每一次使用。 */
type testNetwork struct {
	bus                             *lanBus
	listens, beacons, sends, dialed atomic.Int64
}

func (n *testNetwork) uses() int64 {
	return n.listens.Load() + n.beacons.Load() + n.sends.Load() + n.dialed.Load()
}

func (n *testNetwork) Listen() (net.Listener, error) {
	n.listens.Add(1)
	return net.Listen("tcp4", "127.0.0.1:0")
}

func (n *testNetwork) ListenBeacon() (net.PacketConn, error) {
	n.beacons.Add(1)
	c := &busConn{bus: n.bus, in: make(chan busPacket, 64), closed: make(chan struct{})}
	n.bus.mu.Lock()
	n.bus.members[c] = true
	n.bus.mu.Unlock()
	return c, nil
}

func (n *testNetwork) BroadcastAddrs() []net.Addr {
	n.sends.Add(1)
	return []net.Addr{&net.UDPAddr{IP: net.IPv4bcast, Port: DefaultBeaconPort}}
}

func (n *testNetwork) DialContext(ctx context.Context, addr string) (net.Conn, error) {
	n.dialed.Add(1)
	return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
}

// ---------- 引擎测试环境 ----------

type node struct {
	*device
	engine *Engine
	net    *testNetwork
	clock  *manualClock
	idDir  string
}

func lanSettings(name string) func() domain.AppSettings {
	return func() domain.AppSettings {
		s := domain.DefaultAppSettings()
		s.SyncEnabled, s.SyncTransport, s.SyncDeviceName, s.SyncIncludeImages = true, domain.SyncTransportLAN, name, true
		return s
	}
}

func newNode(t *testing.T, bus *lanBus, name string) *node {
	t.Helper()
	n := &node{device: newDevice(t, name), net: &testNetwork{bus: bus}, clock: newManualClock(), idDir: filepath.Join(t.TempDir(), "identity")}
	n.engine = newTestEngine(t, n.device, Config{Settings: lanSettings(name), IdentityDir: n.idDir, Network: n.net, Clock: n.clock})
	must(t, n.engine.Start(context.Background(), Credentials{}))
	return n
}

func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (n *node) nearbyID(name string) string {
	n.t.Helper()
	id := ""
	eventually(n.t, n.name+" 发现 "+name, func() bool {
		for _, d := range n.engine.Status().Nearby {
			if d.Name == name {
				id = d.ID
			}
		}
		return id != ""
	})
	return id
}

func (n *node) pairingState() PairingState {
	if p := n.engine.Status().Pairing; p != nil {
		return p.State
	}
	return ""
}

func (n *node) waitPairing(state PairingState) PairingStatus {
	n.t.Helper()
	eventually(n.t, fmt.Sprintf("%s 配对状态 %s", n.name, state), func() bool { return n.pairingState() == state })
	return *n.engine.Status().Pairing
}

/** confirm 以此刻界面上显示的编号与配对码提交核对结果。 */
func (n *node) confirm(match bool) error {
	p := n.engine.Status().Pairing
	return n.engine.ConfirmPairing(p.ID, p.Code, match)
}

func (n *node) peers() []domain.SyncPeer {
	n.t.Helper()
	p, err := n.store.Sync().ListPeers(context.Background())
	must(n.t, err)
	return p
}

/** begin 由 a 向 b 发起配对并等待两端都显示配对码。 */
func begin(t *testing.T, a, b *node) (codeA, codeB string, result chan error) {
	t.Helper()
	must(t, a.engine.OpenPairing())
	must(t, b.engine.OpenPairing())
	id := a.nearbyID(b.name)
	result = make(chan error, 1)
	go func() { result <- a.engine.PairWith(id) }()
	return a.waitPairing(PairingComparing).Code, b.waitPairing(PairingComparing).Code, result
}

func pairNodes(t *testing.T, a, b *node) {
	t.Helper()
	codeA, codeB, result := begin(t, a, b)
	if codeA != codeB || len(codeA) != 6 {
		t.Fatalf("两端配对码应相同: %q %q", codeA, codeB)
	}
	must(t, a.confirm(true))
	must(t, b.confirm(true))
	must(t, <-result)
	b.waitPairing(PairingDone)
}

func (n *node) keyID() string {
	n.engine.mu.Lock()
	ring := n.engine.run.ring
	n.engine.mu.Unlock()
	k := ring.copy()
	defer k.zero()
	return k.id
}

// ---------- 用例 ----------

/**
 * TestLANPairAndSync 覆盖完整流程：发现、配对、双向同步、第三台设备加入、重启后免配对继续、撤销后无法连接。
 */
func TestLANPairAndSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bus := newBus()
	a, b := newNode(t, bus, "Alpha"), newNode(t, bus, "Beta")
	a.addText("from alpha")
	a.addImage(5, "alpha shot")
	b.addText("from beta")
	pairNodes(t, a, b)
	if a.keyID() == "" || a.keyID() != b.keyID() {
		t.Fatalf("两端应持有同一把组密钥: %q %q", a.keyID(), b.keyID())
	}
	must(t, a.engine.SyncNow(ctx))
	if a.state() != b.state() || b.find("alpha shot") == nil || a.find("from beta") == nil {
		t.Fatalf("未收敛:\n%s", diff(a.state(), b.state()))
	}
	if devices, err := a.engine.Devices(ctx); err != nil || len(devices) != 1 || devices[0].Name != "Beta" || devices[0].LastSyncedAt.IsZero() {
		t.Errorf("设备列表: %+v %v", devices, err)
	}

	c := newNode(t, bus, "Gamma")
	c.addText("from gamma")
	pairNodes(t, c, b)
	must(t, c.engine.SyncNow(ctx))
	must(t, a.engine.SyncNow(ctx))
	if a.state() != c.state() || a.find("from gamma") == nil {
		t.Errorf("经由 Beta 应传到全部设备:\n%s", diff(a.state(), c.state()))
	}
	if a.keyID() != b.keyID() || b.keyID() != c.keyID() {
		t.Errorf("组密钥应统一: %s %s %s", a.keyID(), b.keyID(), c.keyID())
	}

	// 没有保存到钥匙串时，重启后组密钥从已配对设备重新取得，不需要再次配对。
	must(t, a.engine.Stop(ctx))
	must(t, a.engine.Start(ctx, Credentials{}))
	a.addText("after restart")
	a.nearbyID("Beta")
	must(t, a.engine.SyncNow(ctx))
	if b.find("after restart") == nil || a.keyID() != b.keyID() {
		t.Error("重启后应能继续同步")
	}

	old := b.peers()[slices.IndexFunc(b.peers(), func(p domain.SyncPeer) bool { return p.DeviceID == a.id })]
	must(t, b.engine.RevokeDevice(ctx, a.id, domain.SyncTransportLAN))
	b.engine.mu.Lock()
	lan := b.engine.run.lan
	b.engine.mu.Unlock()
	// 撤销时恰好结束的同步不得把设备写回去。
	wantErr(t, lan.refreshPeer(old, old.DeviceID), ErrRevoked)
	a.addText("after revoke")
	wantErr(t, a.engine.SyncNow(ctx), ErrRevoked)
	if b.find("after revoke") != nil || len(b.peers()) != 1 {
		t.Errorf("撤销后不应再接受该设备: %+v", b.peers())
	}

	// 发现报文只有设备名、端口、随机编号与配对标志。
	bus.mu.Lock()
	defer bus.mu.Unlock()
	identities := []string{a.id, b.id, c.id}
	for _, n := range []*node{a, b, c} {
		id, err := loadIdentity(n.idDir, "", rand.Reader)
		must(t, err)
		identities = append(identities, id.fingerprint, id.fingerprint[:12])
	}
	for _, p := range bus.log {
		for _, secret := range identities {
			if bytes.Contains(p, []byte(secret)) {
				t.Errorf("发现报文含有可识别信息: %s", p)
			}
		}
		if b, ok := decodeBeacon(p); !ok || b.Port == 0 {
			t.Errorf("报文格式: %s", p)
		}
	}
}

/**
 * TestPairingRequiresBothSides 验证任意一端拒绝或未确认时，两端都不保存设备、不传递密钥与设备标识。
 */
func TestPairingRequiresBothSides(t *testing.T) {
	t.Parallel()
	bus := newBus()
	a, b := newNode(t, bus, "Alpha"), newNode(t, bus, "Beta")
	a.addText("private note")
	_, _, result := begin(t, a, b)
	must(t, a.confirm(true))
	a.waitPairing(PairingConfirmed)
	time.Sleep(50 * time.Millisecond)
	if len(a.peers())+len(b.peers()) != 0 || a.keyID() != "" || b.keyID() != "" {
		t.Fatalf("只有一端确认时不得保存设备或产生密钥")
	}
	must(t, b.confirm(false))
	wantErr(t, <-result, ErrPairingRejected)
	a.waitPairing(PairingFailed)
	b.waitPairing(PairingFailed)
	if len(a.peers())+len(b.peers()) != 0 || a.keyID() != "" || b.keyID() != "" || len(b.texts()) != 0 {
		t.Errorf("拒绝后不应留下任何配对结果")
	}
	// 窗口仍在，可以重试。
	pairNodes(t, a, b)
}

/**
 * TestPairingWindow 验证窗口到期与失败次数上限。
 */
func TestPairingWindow(t *testing.T) {
	t.Parallel()
	bus := newBus()
	a, b := newNode(t, bus, "Alpha"), newNode(t, bus, "Beta")
	id := a.nearbyID("Beta")
	wantErr(t, a.engine.PairWith(id), ErrPairingClosed)

	// 只有发起方打开窗口时，对端拒绝连接。
	must(t, a.engine.OpenPairing())
	if err := a.engine.PairWith(id); err == nil {
		t.Error("对端未打开窗口时应失败")
	}

	_, _, result := begin(t, a, b)
	b.clock.advance(pairingWindow + time.Second)
	b.waitPairing(PairingClosed)
	if err := <-result; err == nil {
		t.Error("窗口到期应中止配对")
	}
	if len(a.peers())+len(b.peers()) != 0 {
		t.Error("到期后不应保存设备")
	}

	for i := 1; i <= maxPairingAttempts; i++ {
		if i == 1 {
			must(t, a.engine.OpenPairing())
			must(t, b.engine.OpenPairing())
		}
		res := make(chan error, 1)
		go func() { res <- a.engine.PairWith(id) }()
		a.waitPairing(PairingComparing)
		b.waitPairing(PairingComparing)
		must(t, b.confirm(false))
		err := <-res
		if i < maxPairingAttempts {
			wantErr(t, err, ErrPairingRejected)
			b.waitPairing(PairingFailed)
		}
	}
	if st := b.waitPairing(PairingClosed); !errors.Is(st.Err, ErrPairingLocked) {
		t.Errorf("达到上限应关闭窗口: %+v", st)
	}
	if err := a.engine.PairWith(id); err == nil {
		t.Error("达到上限后不应再接受配对")
	}
}

/** tlsPipe 在回环 TCP 上建立一对已握手的 TLS 连接。 */
func tlsPipe(t testing.TB, client, server *tls.Config) (*tls.Conn, *tls.Conn) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	type result struct {
		c   *tls.Conn
		err error
	}
	done := make(chan result, 1)
	go func() {
		raw, err := l.Accept()
		if err != nil {
			done <- result{err: err}
			return
		}
		c := tls.Server(raw, server)
		done <- result{c, c.Handshake()}
	}()
	raw, err := net.Dial("tcp4", l.Addr().String())
	must(t, err)
	c := tls.Client(raw, client)
	must(t, c.Handshake())
	r := <-done
	must(t, r.err)
	t.Cleanup(func() { _ = c.Close(); _ = r.c.Close() })
	return c, r.c
}

func testIdentity(t testing.TB) *identity {
	t.Helper()
	id, err := loadIdentity(t.TempDir(), "", rand.Reader)
	must(t, err)
	return id
}

func pairConfig(id *identity) *tls.Config { return (&lanRuntime{id: id}).tlsConfig(alpnPair) }

func framePipe(t testing.TB, a, b *identity) (*frameConn, *frameConn) {
	t.Helper()
	ca, cb := tlsPipe(t, pairConfig(a), pairConfig(b))
	fa, err := newFrameConn(ca, true)
	must(t, err)
	fb, err := newFrameConn(cb, false)
	must(t, err)
	return fa, fb
}

func remoteFP(t testing.TB, f *frameConn) string {
	t.Helper()
	fp, err := peerFingerprint(f.Conn.(*tls.Conn).ConnectionState())
	must(t, err)
	return fp
}

/**
 * TestPairingMITM 让攻击者以自己的证书分别与两端完成 TLS 并忠实执行协议，两端显示的配对码必须不同；
 * 攻击者原样转发报文，或揭示与承诺不符的随机数时，配对在显示配对码之前中止。
 */
func TestPairingMITM(t *testing.T) {
	t.Parallel()
	type outcome struct {
		code string
		err  error
	}
	negotiate := func(f *frameConn, name string, own *identity) chan outcome {
		out := make(chan outcome, 1)
		go func() {
			code, _, err := negotiateCode(f, rand.Reader, name, own.fingerprint, remoteFP(t, f))
			out <- outcome{code, err}
		}()
		return out
	}
	victimA, victimB, attacker := testIdentity(t), testIdentity(t), testIdentity(t)

	honestA, honestB := framePipe(t, victimA, victimB)
	waitA, waitB := negotiate(honestA, "A", victimA), negotiate(honestB, "B", victimB)
	ra, rb := <-waitA, <-waitB
	if ra.err != nil || rb.err != nil || ra.code != rb.code {
		t.Fatalf("直连时配对码应一致: %+v %+v", ra, rb)
	}

	same := 0
	for range 20 {
		aSide, mToA := framePipe(t, victimA, attacker)
		mToB, bSide := framePipe(t, attacker, victimB)
		a, b := negotiate(aSide, "A", victimA), negotiate(bSide, "B", victimB)
		ma, mb := negotiate(mToA, "B", attacker), negotiate(mToB, "A", attacker)
		ra, rb := <-a, <-b
		if (<-ma).err != nil || (<-mb).err != nil || ra.err != nil || rb.err != nil {
			t.Fatalf("攻击者忠实执行协议时应能走到比对: %+v %+v", ra, rb)
		}
		if ra.code == rb.code {
			same++
		}
	}
	if same > 0 {
		t.Errorf("中间人场景下 %d 次出现相同配对码", same)
	}

	// 原样转发：承诺绑定了发送方自己的证书指纹，与接收方在 TLS 中看到的不符。
	aSide, mToA := framePipe(t, victimA, attacker)
	mToB, bSide := framePipe(t, attacker, victimB)
	a, b := negotiate(aSide, "A", victimA), negotiate(bSide, "B", victimB)
	relay := func(from, to *frameConn) {
		for {
			data, err := from.read(maxHelloBytes, 5*time.Second)
			if err != nil {
				_ = to.Close()
				return
			}
			if to.write(data) != nil {
				return
			}
		}
	}
	go relay(mToA, mToB)
	go relay(mToB, mToA)
	first, second := <-b, outcome{}
	_ = bSide.Close()
	second = <-a
	if !errors.Is(first.err, ErrTampered) || second.err == nil {
		t.Errorf("原样转发应被识破: %v %v", first.err, second.err)
	}

	// 先看到对方随机数再更换自己的随机数。
	fa, fb := framePipe(t, victimA, attacker)
	victim := negotiate(fa, "A", victimA)
	var peer pairCommit
	must(t, fb.receive(&peer, maxHelloBytes))
	must(t, fb.send(pairCommit{Name: "B", Commit: commitment(false, attacker.fingerprint, "B", make([]byte, pairNonceSize))}))
	var reveal pairReveal
	must(t, fb.receive(&reveal, maxHelloBytes))
	must(t, fb.send(pairReveal{Nonce: hex.EncodeToString(bytes.Repeat([]byte{7}, pairNonceSize))}))
	if r := <-victim; !errors.Is(r.err, ErrTampered) || r.code != "" {
		t.Errorf("更换随机数应被识破: %+v", r)
	}
}

/**
 * TestUnpairedDeviceRejected 验证未配对证书无法完成同步连接，配对协议在窗口关闭时同样不可用。
 */
func TestUnpairedDeviceRejected(t *testing.T) {
	t.Parallel()
	bus := newBus()
	a := newNode(t, bus, "Alpha")
	a.addText("private note")
	a.engine.mu.Lock()
	addr := a.engine.run.lan.listener.Addr().String()
	a.engine.mu.Unlock()
	stranger := testIdentity(t)
	for _, alpn := range []string{alpnSync, alpnPair, "h2"} {
		raw, err := net.Dial("tcp4", addr)
		must(t, err)
		cfg := pairConfig(stranger)
		cfg.NextProtos, cfg.VerifyConnection = []string{alpn}, nil
		c := tls.Client(raw, cfg)
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		err = c.Handshake()
		if err == nil {
			_, err = c.Write([]byte{0, 0, 0, 2, '{', '}'})
			if err == nil {
				_, err = c.Read(make([]byte, 1))
			}
		}
		if err == nil {
			t.Errorf("%s: 未配对设备得到了响应", alpn)
		}
		_ = c.Close()
	}
}

/**
 * TestLANRandomConvergence 在真实 TLS 连接上用清单同步，随机中断连接，最终三台设备一致。
 */
func TestLANRandomConvergence(t *testing.T) {
	t.Parallel()
	for seed := uint64(1); seed <= 3; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			sim := newSimulation(t, seed, 3)
			ids, rings := map[*device]*identity{}, map[*device]*keyring{}
			for _, d := range sim.devices {
				ids[d], rings[d] = testIdentity(t), &keyring{random: rand.Reader}
			}
			exchange := func(x, y *device, cut time.Duration) (Summary, error) {
				fx, fy := framePipe(t, ids[x], ids[y])
				defer fx.Close()
				defer fy.Close()
				if cut > 0 {
					stop := time.AfterFunc(cut, func() { _ = fx.Close() })
					defer stop.Stop()
				}
				run := func(d, peer *device, f *frameConn) (Summary, error) {
					l := &lanExchange{store: d.store, device: d.id, name: d.name, includeImages: true, rejected: &rejected{}, ring: rings[d]}
					sum, _, err := l.run(context.Background(), f, domain.SyncPeer{DeviceID: peer.id})
					if err != nil {
						_ = f.Close()
					}
					return sum, err
				}
				var other error
				done := make(chan struct{})
				go func() { defer close(done); _, other = run(y, x, fy) }()
				sum, err := run(x, y, fx)
				<-done
				return sum, errors.Join(err, other)
			}
			pick := func() (*device, *device) {
				p := sim.rng.Perm(3)
				return sim.devices[p[0]], sim.devices[p[1]]
			}
			for range 70 {
				sim.step()
				if sim.rng.IntN(4) == 0 {
					x, y := pick()
					cut := time.Duration(0)
					if sim.rng.IntN(2) == 0 {
						cut = time.Duration(1+sim.rng.IntN(15)) * time.Millisecond
					}
					if _, err := exchange(x, y, cut); err != nil && cut == 0 {
						t.Fatal(err)
					}
				}
			}
			for range 3 {
				for i := range 3 {
					if _, err := exchange(sim.devices[i], sim.devices[(i+1)%3], 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			sim.check()
			if sum, err := exchange(sim.devices[0], sim.devices[1], 0); err != nil || sum.Downloaded != 0 || sum.Uploaded != 0 {
				t.Errorf("一致之后不应再传输内容: %+v %v", sum, err)
			}
		})
	}
}

/**
 * TestLANServesOnlyOffered 验证对端不能索取清单之外的条目或图片。
 */
func TestLANServesOnlyOffered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newDevice(t, "A")
	secret := textItem("HIDDEN SECRET")
	secret.ContentType, secret.IsSecret = domain.ContentTypeSecret, true
	must(t, a.store.Clips().Create(ctx, secret))
	a.addText("public")
	gone := a.addText("sealed later")
	shot := a.addImage(8, "hidden image")
	must(t, a.store.Clips().SoftDelete(ctx, []int64{shot.ID}, time.Now()))
	var secretUUID string
	must(t, a.store.DB().QueryRow(`SELECT sync_uuid FROM clip_items WHERE id = ?`, secret.ID).Scan(&secretUUID))

	l := &lanExchange{store: a.store, device: a.id, includeImages: true}
	repo := a.store.Sync()
	x, err := newExporter(ctx, repo, true)
	must(t, err)
	o, err := l.buildOffer(ctx, x)
	must(t, err)
	if len(o.clips) != 2 {
		t.Fatalf("清单应只有公开条目: %+v", o.clips)
	}
	pubUUID, goneUUID := a.mustFind("public").Meta.UUID, a.mustFind("sealed later").Meta.UUID
	must(t, a.store.Clips().SoftDelete(ctx, []int64{gone.ID}, time.Now()))
	a.addText("not listed")
	lateUUID := a.mustFind("not listed").Meta.UUID
	reply, err := l.clips(ctx, repo, x, o, []string{secretUUID, pubUUID, goneUUID, lateUUID})
	must(t, err)
	if len(reply.Clips) != 1 || !slices.Equal(reply.Gone, []string{secretUUID, goneUUID, lateUUID}) {
		t.Errorf("应只提供公开条目: %s %v", reply.Clips, reply.Gone)
	}
	if data, err := l.media(ctx, repo, x, o, sumHex(testPNG(t, 8))); err != nil || data[0] != 0 {
		t.Errorf("回收站中的图片不应提供: %v", err)
	}
}

/**
 * TestIdentityFile 验证私钥文件权限、复用与损坏处理，以及组密钥协商始终收敛到同一把。
 */
func TestIdentityFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "id")
	first, err := loadIdentity(dir, "", rand.Reader)
	must(t, err)
	path := filepath.Join(dir, identityFileName)
	info, err := os.Stat(path)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("权限 %v", info.Mode())
	}
	must(t, os.Chmod(path, 0o644))
	again, err := loadIdentity(dir, "", rand.Reader)
	must(t, err)
	info, err = os.Stat(path)
	must(t, err)
	if again.fingerprint != first.fingerprint || info.Mode().Perm() != 0o600 {
		t.Errorf("应复用身份并收紧权限: %v", info.Mode())
	}
	must(t, os.WriteFile(path, []byte("garbage"), 0o600))
	if _, err := loadIdentity(dir, "", rand.Reader); err == nil {
		t.Error("损坏的身份不应被悄悄重建")
	}
	if other := testIdentity(t); other.fingerprint == first.fingerprint {
		t.Error("不同设备的身份应不同")
	}

	a, b := testIdentity(t), testIdentity(t)
	for _, have := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
		ra, rb := &keyring{random: rand.Reader}, &keyring{random: rand.Reader}
		for i, r := range []*keyring{ra, rb} {
			if have[i] {
				k, err := r.ensure()
				must(t, err)
				k.zero()
			}
		}
		fa, fb := framePipe(t, a, b)
		done := make(chan error, 1)
		go func() { done <- agreeKey(fb, rb) }()
		must(t, agreeKey(fa, ra))
		must(t, <-done)
		if ra.id == "" || ra.id != rb.id || !bytes.Equal(ra.master, rb.master) {
			t.Errorf("%v: 未协商到同一把密钥", have)
		}
		go func() { done <- fa.write([]byte("ping")) }()
		if data, err := fb.read(64, time.Second); err != nil || string(data) != "ping" {
			t.Errorf("加密帧: %q %v", data, err)
		}
		must(t, <-done)
		master := ra.master
		ra.zero()
		if !bytes.Equal(master, make([]byte, groupKeySize)) {
			t.Error("停用后组密钥应清零")
		}
	}
}

func TestBeaconAndAddresses(t *testing.T) {
	t.Parallel()
	for addr, ok := range map[string]bool{
		"192.168.1.2:80": true, "10.0.0.1:1": true, "172.16.3.4:5": true, "127.0.0.1:9": true, "169.254.1.1:9": true,
		"8.8.8.8:53": false, "172.32.0.1:5": false, "example.com:80": false, "": false,
	} {
		if localAddr(addr) != ok {
			t.Errorf("localAddr(%q) != %t", addr, ok)
		}
	}
	_, n, _ := net.ParseCIDR("192.168.5.0/22")
	n.IP = net.IPv4(192, 168, 5, 7)
	if ip := broadcastOf(n); ip.String() != "192.168.7.255" {
		t.Errorf("广播地址 %v", ip)
	}
	n.IP = net.IPv4(8, 8, 8, 8)
	if broadcastOf(n) != nil {
		t.Error("公网接口不应参与发现")
	}
	if got := cleanName("\u202eevil\x00\n name "); got != "evil name" {
		t.Errorf("名称清洗: %q", got)
	}
	long, err := encodeBeacon(beacon{Session: strings.Repeat("ab", 8), Name: cleanName(strings.Repeat("书", 500)), Port: 65535, Pairing: true})
	if err != nil || len(long) > maxBeaconBytes {
		t.Errorf("最长名称的报文应能发出: %d %v", len(long), err)
	}
	if _, ok := decodeBeacon(long); !ok {
		t.Error("报文应能解析")
	}
	for _, bad := range []string{"", "ACB1", "ACB1{}", `ACB1{"s":"../../x","p":1}`, `ACB1{"s":"abababababababab","p":70000}`, "HTTP/1.1 200"} {
		if _, ok := decodeBeacon([]byte(bad)); ok {
			t.Errorf("应拒绝 %q", bad)
		}
	}
}
