package syncengine

import (
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/vault"
)

const (
	alpnSync = "amberclipper-sync/1"
	alpnPair = "amberclipper-pair/1"

	frameTimeout  = time.Minute
	maxFrameBytes = maxMediaFile + 4<<10
	maxHelloBytes = 4 << 10
)

/**
 * frameConn 在 TLS 连接上收发带长度前缀的帧。组密钥确定之后，每帧再用它加密一次，
 * 附加数据绑定本次 TLS 会话、方向与序号，帧不能被挪到别的连接或重新排序。
 */
type frameConn struct {
	net.Conn
	initiator bool
	key       []byte
	binding   string
	out, in   uint64
}

func newFrameConn(c *tls.Conn, initiator bool) (*frameConn, error) {
	state := c.ConnectionState()
	binding, err := state.ExportKeyingMaterial("EXPORTER-amberclipper-sync-v1", nil, 32)
	if err != nil {
		return nil, fmt.Errorf("syncengine: bind tls session: %w", err)
	}
	return &frameConn{Conn: c, initiator: initiator, binding: fmt.Sprintf("%x", binding)}, nil
}

/**
 * secure 启用组密钥加密层，接管 key 的所有权。
 */
func (f *frameConn) secure(key []byte) { f.key, f.out, f.in = key, 0, 0 }

func (f *frameConn) release() { vault.ZeroBytes(f.key) }

func (f *frameConn) aad(fromInitiator bool, seq uint64) []byte {
	return fmt.Appendf(nil, "amberclipper:sync:frame|%s|%t|%d", f.binding, fromInitiator, seq)
}

func (f *frameConn) write(data []byte) error {
	if f.key != nil {
		sealed, err := vault.EncryptAEAD(f.key, data, f.aad(f.initiator, f.out))
		if err != nil {
			return err
		}
		f.out++
		data = sealed
	}
	if len(data) > maxFrameBytes {
		return ErrTooLarge
	}
	if err := f.SetWriteDeadline(time.Now().Add(frameTimeout)); err != nil {
		return err
	}
	buf := append(binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(data)), uint32(len(data))), data...)
	// 组密钥会经由未加封的帧在 TLS 内传递，缓冲区用完即清零。
	defer vault.ZeroBytes(buf)
	_, err := f.Write(buf)
	return err
}

func (f *frameConn) read(limit int, timeout time.Duration) ([]byte, error) {
	if err := f.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(head[:]))
	if f.key != nil {
		limit += 64
	}
	if n > limit {
		return nil, ErrTooLarge
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, err
	}
	if f.key == nil {
		return data, nil
	}
	plain, err := openSealed(f.key, data, string(f.aad(!f.initiator, f.in)))
	f.in++
	return plain, err
}

func (f *frameConn) send(v any) error {
	raw, err := marshal(v)
	if err != nil {
		return err
	}
	defer vault.ZeroBytes(raw)
	return f.write(raw)
}

func (f *frameConn) receive(v any, limit int) error {
	raw, err := f.read(limit, frameTimeout)
	if err != nil {
		return err
	}
	defer vault.ZeroBytes(raw)
	if json.Unmarshal(raw, v) != nil {
		return fmt.Errorf("%w: malformed message", ErrTampered)
	}
	return nil
}

/**
 * keyring 保存局域网组密钥。多条连接可能同时协商，替换只在锁内进行，各连接使用自己的副本。
 */
type keyring struct {
	mu       sync.Mutex
	random   io.Reader
	master   []byte
	id       string
	onChange func(master []byte)
}

/**
 * keyCopy 为某条连接持有的组密钥副本，用完清零。
 */
type keyCopy struct {
	master []byte
	id     string
}

func (k *keyCopy) zero() { vault.ZeroBytes(k.master) }

func (k *keyring) copy() *keyCopy {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.copyLocked()
}

func (k *keyring) copyLocked() *keyCopy {
	return &keyCopy{master: append([]byte(nil), k.master...), id: k.id}
}

/**
 * ensure 返回现有组密钥，没有时生成一把。
 */
func (k *keyring) ensure() (*keyCopy, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.id == "" {
		keys, err := generateGroupKeys(k.random)
		if err != nil {
			return nil, err
		}
		defer keys.zero()
		k.install(keys)
	}
	return k.copyLocked(), nil
}

/**
 * adopt 采用协商得到的密钥。已有密钥标识更小时保留原值：全组按同一规则取最小，最终会统一到同一把。
 */
func (k *keyring) adopt(master []byte) error {
	keys, err := newGroupKeys(append([]byte(nil), master...))
	if err != nil {
		return err
	}
	defer keys.zero()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.id == "" || keys.id < k.id {
		k.install(keys)
	}
	return nil
}

func (k *keyring) install(keys *groupKeys) {
	vault.ZeroBytes(k.master)
	k.master, k.id = append([]byte(nil), keys.master...), keys.id
	if k.onChange != nil {
		k.onChange(k.master)
	}
}

func (k *keyring) zero() {
	k.mu.Lock()
	defer k.mu.Unlock()
	vault.ZeroBytes(k.master)
	k.master, k.id = nil, ""
}

type keyOffer struct {
	ID string `json:"id"`
}

type keyMessage struct {
	Key []byte `json:"k"`
}

/**
 * agreeKey 在已经认证的连接上统一组密钥并启用帧加密。两端先交换密钥标识，再由持有较小标识的一端发送密钥；
 * 双方都没有时由发起方生成。调用前必须已经确认对端身份，否则等于把组密钥交给陌生人。
 */
func agreeKey(f *frameConn, ring *keyring) error {
	mine := ring.copy()
	defer func() { mine.zero() }()
	var peer keyOffer
	exchange := func() error {
		if f.initiator {
			if err := f.send(keyOffer{ID: mine.id}); err != nil {
				return err
			}
			return f.receive(&peer, maxHelloBytes)
		}
		if err := f.receive(&peer, maxHelloBytes); err != nil {
			return err
		}
		return f.send(keyOffer{ID: mine.id})
	}
	if err := exchange(); err != nil {
		return err
	}
	if peer.ID != "" && !hexName(peer.ID) {
		return fmt.Errorf("%w: malformed key id", ErrTampered)
	}
	sending := false
	switch {
	case mine.id == "" && peer.ID == "":
		if sending = f.initiator; sending {
			fresh, err := ring.ensure()
			if err != nil {
				return err
			}
			mine = fresh
		}
	case mine.id == peer.ID:
		return secureFrames(f, mine.master)
	default:
		sending = mine.id != "" && (peer.ID == "" || mine.id < peer.ID)
	}
	if sending {
		if err := f.send(keyMessage{Key: mine.master}); err != nil {
			return err
		}
		return secureFrames(f, mine.master)
	}
	var msg keyMessage
	if err := f.receive(&msg, maxHelloBytes); err != nil {
		return err
	}
	defer vault.ZeroBytes(msg.Key)
	if len(msg.Key) != groupKeySize {
		return fmt.Errorf("%w: malformed group key", ErrTampered)
	}
	if err := ring.adopt(msg.Key); err != nil {
		return err
	}
	return secureFrames(f, msg.Key)
}

func secureFrames(f *frameConn, master []byte) error {
	key, err := vault.DeriveSubkey(master, infoFrame)
	if err != nil {
		return err
	}
	f.secure(key)
	return nil
}
