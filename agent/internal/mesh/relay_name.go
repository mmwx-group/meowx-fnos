package mesh

import (
	"context"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 喵窝设备中继：认出中继设备的名字（规格 miaomiaowuC/Design/mesh-peer-relay.md §2.4，与 meowx-core / OpenWrt 同一套规则）。
// tailscale 只给中继地址（PeerRelay「ip:port:vni:N」，也认「ip:port:N」，IPv6「[ip]:port:…」），拿它的 IP 去对设备列表里
// 各设备上报的公网端点（Peer.Addrs）。同一公网 IP 后面常有好几台（家里路由器、电脑、手机共用出口）：对上不止一台时先只留
// 授权给本机的中继（对本机有 tailscale.com/cap/relay-target 能力），还不止一台再看端口也对上的，仍不止一台就不认（空串，
// 网页写「经设备中继」，不猜）。

// relayEndpoint 从 PeerRelay 取出中继的地址与端口（端口认不出时为 0，只按 IP 对）
func relayEndpoint(relay string) (netip.Addr, uint16, bool) {
	var host, rest string
	if strings.HasPrefix(relay, "[") {
		end := strings.Index(relay, "]")
		if end < 0 {
			return netip.Addr{}, 0, false
		}
		host, rest = relay[1:end], strings.TrimPrefix(relay[end+1:], ":")
	} else {
		i := strings.Index(relay, ":")
		if i < 0 {
			return netip.Addr{}, 0, false
		}
		host, rest = relay[:i], relay[i+1:]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	portText, _, _ := strings.Cut(rest, ":")
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		port = 0
	}
	return addr.Unmap(), uint16(port), true
}

// shortName 设备名：HostName，没有时取 DNSName 的第一段（去掉 MagicDNS 后缀）
func shortName(p *tsPeer) string {
	if p.HostName != "" {
		return p.HostName
	}
	name, _, _ := strings.Cut(strings.TrimSuffix(p.DNSName, "."), ".")
	return name
}

// relayViaName target 走设备中继时的中继设备名；peers 是全部对端，isRelayTarget 为 nil = 不知道谁授权了本机
func relayViaName(target *tsPeer, peers []*tsPeer, isRelayTarget func(*tsPeer) bool) string {
	addr, port, ok := relayEndpoint(target.PeerRelay)
	if !ok {
		return ""
	}
	var byIP, byPort []*tsPeer
	for _, q := range peers {
		if q == target {
			continue
		}
		ipHit, portHit := false, false
		for _, a := range q.Addrs {
			ap, err := netip.ParseAddrPort(a)
			if err != nil || ap.Addr().Unmap() != addr {
				continue
			}
			ipHit = true
			if port != 0 && ap.Port() == port {
				portHit = true
			}
		}
		if ipHit {
			byIP = append(byIP, q)
		}
		if portHit {
			byPort = append(byPort, q)
		}
	}
	switch len(byIP) {
	case 0:
		return ""
	case 1:
		return shortName(byIP[0])
	}
	if isRelayTarget != nil {
		var targets []*tsPeer
		for _, q := range byIP {
			if isRelayTarget(q) {
				targets = append(targets, q)
			}
		}
		if len(targets) == 1 {
			return shortName(targets[0])
		}
		if len(targets) > 1 {
			byIP = targets
		}
	}
	var hit *tsPeer
	for _, q := range byPort {
		for _, c := range byIP {
			if q == c {
				if hit != nil {
					return ""
				}
				hit = q
			}
		}
	}
	if hit == nil {
		return ""
	}
	return shortName(hit)
}

// relayCaps 「这台是不是授权给本机的中继」的缓存（tailscale whois 的 CapMap，网页几秒一刷，每台 5 分钟问一次）
type relayCaps struct {
	mu sync.Mutex
	m  map[string]relayCap
}

type relayCap struct {
	ok bool
	at time.Time
}

const relayCapTTL = 5 * time.Minute

// isRelayTarget 问 tailscale whois：对方对本机有没有 relay-target 能力
func (m *Manager) isRelayTarget(ctx context.Context, p *tsPeer) bool {
	if len(p.TailscaleIPs) == 0 {
		return false
	}
	ip := p.TailscaleIPs[0]
	m.caps.mu.Lock()
	if c, ok := m.caps.m[ip]; ok && time.Since(c.at) < relayCapTTL {
		m.caps.mu.Unlock()
		return c.ok
	}
	m.caps.mu.Unlock()
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ok := false
	if out, err := m.tsStdout(c, "whois", "--json", ip); err == nil {
		var who struct {
			CapMap map[string]json.RawMessage
		}
		if json.Unmarshal([]byte(out), &who) == nil {
			_, ok = who.CapMap["tailscale.com/cap/relay-target"]
		}
	}
	m.caps.mu.Lock()
	if m.caps.m == nil {
		m.caps.m = map[string]relayCap{}
	}
	m.caps.m[ip] = relayCap{ok: ok, at: time.Now()}
	m.caps.mu.Unlock()
	return ok
}
