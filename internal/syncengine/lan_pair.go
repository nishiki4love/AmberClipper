package syncengine

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	pairingWindow      = 2 * time.Minute
	maxPairingAttempts = 3
	pairNonceSize      = 32
)

/**
 * PairingState 表示配对进行到的阶段。
 */
type PairingState string

const (
	/** PairingOpen 表示窗口已打开，等待任意一端发起。 */
	PairingOpen PairingState = "open"
	/** PairingComparing 表示两端正在显示配对码，等待用户核对。 */
	PairingComparing PairingState = "comparing"
	/** PairingConfirmed 表示本机已经确认，等待对端确认。 */
	PairingConfirmed PairingState = "confirmed"
	/** PairingDone 表示配对完成。 */
	PairingDone PairingState = "done"
	/** PairingFailed 表示本次尝试在显示配对码之前失败，或被任意一端拒绝，窗口仍在时可以重试。 */
	PairingFailed PairingState = "failed"
	/** PairingClosed 表示窗口已到期、被取消、因失败次数过多或核对期间连接中断而关闭。 */
	PairingClosed PairingState = "closed"
)

/**
 * PairingStatus 供界面显示当前配对进度。ID 与 Code 只在 Comparing 与 Confirmed 阶段非空，
 * 用户点击确认时必须把他看到的这两项原样交给 Engine.ConfirmPairing。
 */
type PairingStatus struct {
	State PairingState
	/** ID 为本次比对的随机编号，每次显示新的配对码都会更换。 */
	ID        string
	Code      string
	PeerName  string
	ExpiresAt time.Time
	Attempts  int
	Err       error
}

/**
 * pairing 为一次配对窗口。全部字段由 lanRuntime.mu 保护。
 */
type pairing struct {
	status PairingStatus
	active bool
	decide chan pairVerdict
	cancel context.CancelFunc
	ctx    context.Context
}

/**
 * pairVerdict 为用户对某一次比对的核对结果。
 */
type pairVerdict struct {
	id    string
	match bool
}

type pairCommit struct {
	Name   string `json:"n"`
	Commit string `json:"c"`
}

type pairReveal struct {
	Nonce string `json:"r"`
}

type pairDecision struct {
	OK bool `json:"ok"`
}

type pairIdentity struct {
	Device string `json:"d"`
}

/**
 * commitment 绑定角色、自己的证书指纹、名称与随机数。角色防止把对方的承诺原样反射回去。
 */
func commitment(initiator bool, fingerprint, name string, nonce []byte) string {
	h := sha256.New()
	for _, p := range [][]byte{[]byte("amberclipper:pair:commit:v1"), fmt.Appendf(nil, "%t", initiator), []byte(fingerprint), []byte(name), nonce} {
		_ = binary.Write(h, binary.BigEndian, uint32(len(p)))
		h.Write(p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

/**
 * pairingCode 由两端证书指纹与双方随机数计算出 6 位码。
 * 6 位码只用于人工比对，从不作为密钥：它的熵只有约 20 比特，任何由它加密的内容都能被离线穷举。
 * 安全性来自承诺：中间人必须在看到对方随机数之前就固定自己的随机数，每次尝试只有百万分之一的机会碰巧一致。
 */
func pairingCode(fpInitiator, fpResponder, nameInitiator, nameResponder string, nonceInitiator, nonceResponder []byte) string {
	h := sha256.New()
	for _, p := range [][]byte{
		[]byte("amberclipper:pair:sas:v1"), []byte(fpInitiator), []byte(fpResponder),
		[]byte(nameInitiator), []byte(nameResponder), nonceInitiator, nonceResponder,
	} {
		_ = binary.Write(h, binary.BigEndian, uint32(len(p)))
		h.Write(p)
	}
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(h.Sum(nil))%1_000_000)
}

/**
 * negotiateCode 执行先承诺后揭示的交换并返回配对码与对端名称。此时只交换了设备名、承诺与随机数。
 */
func negotiateCode(f *frameConn, random io.Reader, name, ownFP, peerFP string) (code, peerName string, err error) {
	nonce := make([]byte, pairNonceSize)
	if _, err := io.ReadFull(random, nonce); err != nil {
		return "", "", err
	}
	swap := func(mine, theirs any) error {
		if f.initiator {
			if err := f.send(mine); err != nil {
				return err
			}
			return f.receive(theirs, maxHelloBytes)
		}
		if err := f.receive(theirs, maxHelloBytes); err != nil {
			return err
		}
		return f.send(mine)
	}
	var peer pairCommit
	if err := swap(pairCommit{Name: name, Commit: commitment(f.initiator, ownFP, name, nonce)}, &peer); err != nil {
		return "", "", err
	}
	var reveal pairReveal
	if err := swap(pairReveal{Nonce: hex.EncodeToString(nonce)}, &reveal); err != nil {
		return "", "", err
	}
	peerNonce, err := hex.DecodeString(reveal.Nonce)
	if err != nil || len(peerNonce) != pairNonceSize {
		return "", "", fmt.Errorf("%w: malformed pairing nonce", ErrTampered)
	}
	want := commitment(!f.initiator, peerFP, peer.Name, peerNonce)
	if subtle.ConstantTimeCompare([]byte(want), []byte(peer.Commit)) != 1 {
		return "", "", fmt.Errorf("%w: pairing commitment mismatch", ErrTampered)
	}
	if f.initiator {
		code = pairingCode(ownFP, peerFP, name, peer.Name, nonce, peerNonce)
	} else {
		code = pairingCode(peerFP, ownFP, peer.Name, name, peerNonce, nonce)
	}
	return code, cleanName(peer.Name), nil
}

// ---------- 配对窗口 ----------

/**
 * openPairing 打开配对窗口。窗口期间才接受未配对设备的连接，到期自动关闭。
 */
func (l *lanRuntime) openPairing() {
	l.mu.Lock()
	if l.pair != nil {
		l.pair.cancel()
	}
	ctx, cancel := context.WithCancel(l.ctx)
	p := &pairing{ctx: ctx, cancel: cancel, decide: make(chan pairVerdict, 1)}
	p.status = PairingStatus{State: PairingOpen, ExpiresAt: l.clock.Now().Add(pairingWindow)}
	l.pair = p
	l.mu.Unlock()
	l.announce()
	l.changed()
	l.spawn(func() {
		expired, stop := l.clock.NewTimer(pairingWindow)
		defer stop()
		select {
		case <-ctx.Done():
		case <-expired:
			l.closePairing(p, ErrPairingClosed)
		}
	})
}

func (l *lanRuntime) closePairing(p *pairing, reason error) {
	l.mu.Lock()
	if l.pair != p || p.status.State == PairingDone || p.status.State == PairingClosed {
		l.mu.Unlock()
		return
	}
	p.status = PairingStatus{State: PairingClosed, Attempts: p.status.Attempts, Err: reason}
	p.cancel()
	l.mu.Unlock()
	l.announce()
	l.changed()
}

/**
 * claimPairing 占用窗口开始一次尝试。开始即计入次数，对端中途断开同样消耗机会，否则可以无限次重试碰运气。
 */
func (l *lanRuntime) claimPairing() (*pairing, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.pair
	switch {
	case p == nil || p.ctx.Err() != nil || p.status.State == PairingClosed || p.status.State == PairingDone,
		!l.clock.Now().Before(p.status.ExpiresAt):
		return nil, ErrPairingClosed
	case p.active:
		return nil, ErrPairingBusy
	case p.status.Attempts >= maxPairingAttempts:
		return nil, ErrPairingLocked
	}
	p.active = true
	p.status.Attempts++
	p.status.ID, p.status.Code, p.status.PeerName, p.status.Err = "", "", "", nil
	// 丢弃上一次尝试遗留的确认，避免它被用在新的配对码上。
	select {
	case <-p.decide:
	default:
	}
	return p, nil
}

/**
 * confirmPairing 提交核对结果。编号与配对码都要与当前这次比对一致，用户对旧码的确认不能落到后来的连接上。
 */
func (l *lanRuntime) confirmPairing(id, code string, match bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.pair
	if p == nil || p.status.State != PairingComparing {
		return ErrPairingClosed
	}
	if id == "" || code == "" || p.status.ID != id || p.status.Code != code {
		return ErrPairingChanged
	}
	select {
	case p.decide <- pairVerdict{id, match}:
		return nil
	default:
		return ErrPairingBusy
	}
}

func (l *lanRuntime) updatePairing(p *pairing, fn func(s *PairingStatus)) {
	l.mu.Lock()
	if l.pair == p && p.status.State != PairingClosed {
		fn(&p.status)
	}
	l.mu.Unlock()
	l.changed()
}

/**
 * pairOver 在未认证的 TLS 连接上执行整个配对流程。
 */
func (l *lanRuntime) pairOver(f *frameConn, peerFP, addr string) error {
	p, err := l.claimPairing()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(p.ctx, func() { _ = f.Close() })
	defer stop()
	err = l.runPairing(p, f, peerFP, addr)
	if err == nil {
		l.updatePairing(p, func(s *PairingStatus) { s.State, s.ID, s.Code = PairingDone, "", "" })
		l.mu.Lock()
		p.active = false
		l.mu.Unlock()
		p.cancel()
		l.announce()
		return nil
	}
	if p.ctx.Err() != nil {
		err = ErrPairingClosed
	}
	l.mu.Lock()
	p.active = false
	locked := p.status.Attempts >= maxPairingAttempts
	shown := p.status.Code != ""
	l.mu.Unlock()
	switch {
	case locked:
		err = errors.Join(ErrPairingLocked, err)
	case shown && !errors.Is(err, ErrPairingRejected):
		// 用户可能正拿着刚才的配对码与另一台设备核对。窗口若继续开放，切断连接的人就能立即顶替上来。
		if !errors.Is(err, ErrSameDevice) && !errors.Is(err, ErrTampered) {
			err = errors.Join(ErrPairingInterrupted, err)
		}
	default:
		l.updatePairing(p, func(s *PairingStatus) { s.State, s.ID, s.Code, s.Err = PairingFailed, "", "", err })
		return err
	}
	l.closePairing(p, err)
	return err
}

func (l *lanRuntime) runPairing(p *pairing, f *frameConn, peerFP, addr string) error {
	code, peerName, err := negotiateCode(f, l.random, l.name, l.id.fingerprint, peerFP)
	if err != nil {
		return err
	}
	raw := make([]byte, 8)
	if _, err := io.ReadFull(l.random, raw); err != nil {
		return err
	}
	id := hex.EncodeToString(raw)
	l.updatePairing(p, func(s *PairingStatus) { s.State, s.ID, s.Code, s.PeerName = PairingComparing, id, code, peerName })

	// 对端可能先确认，也可能先拒绝。提前读取它的决定，拒绝时本机界面可以立即结束等待。
	type result struct {
		ok  bool
		err error
	}
	theirs := make(chan result, 1)
	// 对端确认之后继续读取下一帧，连接在用户核对期间中断时才能立即得知，否则界面会一直显示失效的配对码。
	type identified struct {
		pairIdentity
		err error
	}
	identity := make(chan identified, 1)
	l.spawn(func() {
		raw, err := f.read(maxHelloBytes, pairingWindow+frameTimeout)
		var d pairDecision
		if err == nil {
			err = unmarshalStrict(raw, &d)
		}
		theirs <- result{d.OK, err}
		if err != nil || !d.OK {
			return
		}
		var id identified
		if raw, id.err = f.read(maxHelloBytes, pairingWindow+frameTimeout); id.err == nil {
			id.err = unmarshalStrict(raw, &id.pairIdentity)
		}
		identity <- id
	})
	decided, peerOK := false, false
	for !decided || !peerOK {
		// 本机尚未决定时，对端不会再发来任何内容，此时读到的只能是连接中断。
		var broken chan identified
		if peerOK {
			broken = identity
		}
		select {
		case <-p.ctx.Done():
			return p.ctx.Err()
		case v := <-p.decide:
			if v.id != id {
				continue
			}
			if err := f.send(pairDecision{OK: v.match}); err != nil {
				// 对端可能先拒绝再断开，已经到达的拒绝比发送失败更能说明原因。
				if !peerOK {
					select {
					case r := <-theirs:
						if r.err == nil && !r.ok {
							return ErrPairingRejected
						}
					case <-p.ctx.Done():
					case <-time.After(time.Second):
					}
				}
				return err
			}
			if !v.match {
				return ErrPairingRejected
			}
			decided = true
			l.updatePairing(p, func(s *PairingStatus) { s.State = PairingConfirmed })
		case r := <-theirs:
			if r.err != nil {
				return r.err
			}
			if !r.ok {
				return ErrPairingRejected
			}
			peerOK = true
		case id := <-broken:
			if id.err != nil {
				return id.err
			}
			return fmt.Errorf("%w: identity sent before confirmation", ErrTampered)
		}
	}

	// 两端都已确认，此前没有发送过设备标识与任何密钥。
	if f.initiator {
		if err := f.send(pairIdentity{Device: l.device}); err != nil {
			return err
		}
	}
	peer := <-identity
	if peer.err != nil {
		return peer.err
	}
	if !f.initiator {
		if err := f.send(pairIdentity{Device: l.device}); err != nil {
			return err
		}
	}
	if !wireUUID.MatchString(peer.Device) {
		return fmt.Errorf("%w: malformed device id", ErrTampered)
	}
	if peer.Device == l.device {
		return ErrSameDevice
	}
	if err := agreeKey(f, l.ring); err != nil {
		return err
	}
	now := l.clock.Now()
	return l.savePeer(domain.SyncPeer{
		DeviceID: peer.Device, Name: peerName, Transport: domain.SyncTransportLAN, Address: addr,
		CertFingerprint: peerFP, PairedAt: now, LastSeenAt: &now,
	})
}
