package syncengine

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"unicode"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** DefaultBeaconPort 为局域网发现使用的 UDP 端口。 */
	DefaultBeaconPort = 47653
	beaconMagic       = "ACB1"
	maxBeaconBytes    = 512
)

/**
 * Network 抽象局域网访问。引擎未启用局域网同步时不会调用其中任何方法。
 */
type Network interface {
	/** Listen 打开接受对端连接的 TCP 监听。 */
	Listen() (net.Listener, error)
	/** ListenBeacon 打开收发发现报文的 UDP 套接字。 */
	ListenBeacon() (net.PacketConn, error)
	/** BroadcastAddrs 返回当前各局域网接口的广播地址。 */
	BroadcastAddrs() []net.Addr
	DialContext(ctx context.Context, addr string) (net.Conn, error)
}

type systemNetwork struct{ port int }

func (systemNetwork) Listen() (net.Listener, error) { return net.Listen("tcp4", ":0") }

func (n systemNetwork) ListenBeacon() (net.PacketConn, error) {
	return net.ListenUDP("udp4", &net.UDPAddr{Port: n.port})
}

func (n systemNetwork) BroadcastAddrs() []net.Addr {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Addr
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok {
				if ip := broadcastOf(ipnet); ip != nil {
					out = append(out, &net.UDPAddr{IP: ip, Port: n.port})
				}
			}
		}
	}
	return out
}

/**
 * broadcastOf 计算私有 IPv4 网段的广播地址，公网地址所在的接口不参与发现。
 */
func broadcastOf(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	if ip == nil || !n.IP.IsPrivate() || len(n.Mask) != net.IPv4len {
		return nil
	}
	out := make(net.IP, net.IPv4len)
	for i := range out {
		out[i] = ip[i] | ^n.Mask[i]
	}
	return out
}

func (systemNetwork) DialContext(ctx context.Context, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
}

/**
 * localAddr 判断地址是否属于局域网或本机。发现报文可以伪造来源，不加限制会被诱导连接公网主机。
 */
func localAddr(addr string) bool {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback()
}

/**
 * beacon 为发现报文。除用户设置的设备名外只有端口与本次启动的随机编号，不含设备标识与证书指纹，
 * 旁观者无法跨越两次启动追踪同一台设备。
 */
type beacon struct {
	Session string `json:"s"`
	Name    string `json:"n"`
	Port    int    `json:"p"`
	Pairing bool   `json:"o,omitempty"`
}

func encodeBeacon(b beacon) ([]byte, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return append([]byte(beaconMagic), raw...), nil
}

func decodeBeacon(data []byte) (beacon, bool) {
	var b beacon
	if len(data) > maxBeaconBytes || !strings.HasPrefix(string(data), beaconMagic) {
		return b, false
	}
	if json.Unmarshal(data[len(beaconMagic):], &b) != nil || !hexName(b.Session) || b.Port <= 0 || b.Port > 65535 {
		return b, false
	}
	b.Name = cleanName(b.Name)
	return b, true
}

/**
 * cleanName 去掉设备名中的控制与格式字符并限制长度。名称来自网络，可能夹带改变显示方向的字符来冒充其他设备。
 */
func cleanName(raw string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\uFFFD' {
			return -1
		}
		return r
	}, raw)
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > domain.MaxSyncDeviceNameRunes {
		name = strings.TrimSpace(string(runes[:domain.MaxSyncDeviceNameRunes]))
	}
	// 广播报文有总长限制，多字节名称再按字节截断。
	for len(name) > 256 {
		r := []rune(name)
		name = string(r[:len(r)-1])
	}
	if name == "" {
		return domain.SelfAppName
	}
	return name
}
