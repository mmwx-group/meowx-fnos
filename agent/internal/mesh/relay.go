package mesh

// 喵窝设备中继（规格 miaomiaowuC/Design/mesh-peer-relay.md §5.3，主控接口 MEOWX_MESH_PEER_RELAY_API.md）：
// 上报、对账、DDNS 都在内核的 `meowx-core panel mesh tick` 里（OpenWrt 版同一份），这里只管：
//   - 每分钟调一次 tick（App.Loop），入网后立刻带 --force 对账一次（tailscale up --reset 会清掉中继设置）；
//   - 按 tick 输出的 firewall.relay_port 开 / 撤放行规则（nft：inet meowx_mesh 表的 relay 链；iptables：MEOWX_MESH_RELAY 链），
//     上一次防火墙的错误随下一轮 tick 报给主控（--fw-error）；
//   - 网页要的中继设置 / 路径 / NAT 情况。

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var digits = regexp.MustCompile(`^[0-9]+$`)

func (m *Manager) relayStateDir() string { return filepath.Join(m.Dir, "relay") }

func (m *Manager) tsCLI() string { return filepath.Join(m.Bin, "tailscale") }

// Tick：一轮设备中继 / 路径上报。喵窝关着或 tailscaled 没在跑时撤掉端口放行。同一时刻只跑一轮（正在跑就跳过）
func (m *Manager) Tick(ctx context.Context, force bool) map[string]any {
	if !m.tickMu.TryLock() {
		return map[string]any{"success": true, "skipped": "busy"}
	}
	defer m.tickMu.Unlock()
	if !m.Settings.Get().Mesh.Enabled || !m.DaemonRunning() {
		m.setRelayFirewall(0)
		return map[string]any{"success": true, "skipped": "off"}
	}
	args := []string{"tick", "--tailscale", m.tsCLI(), "--socket", m.socket(), "--state", m.relayStateDir()}
	if force {
		args = append(args, "--force")
	}
	m.relayMu.Lock()
	fwErr := m.relayFWErr
	m.relayMu.Unlock()
	if fwErr != "" {
		args = append(args, "--fw-error", fwErr)
	}
	out, err := m.panel(ctx, args...)
	if err != nil {
		if strings.Contains(err.Error(), "unknown mesh command") {
			err = fmt.Errorf("内核版本太旧，没有设备中继（升级 MeowX）")
		}
		// 一时出错：防火墙照旧，别来回开撤
		return map[string]any{"success": false, "error": err.Error()}
	}
	if fw, ok := out["firewall"].(map[string]any); ok {
		port := 0
		if p, ok := fw["relay_port"].(float64); ok && p > 0 && p < 65536 {
			port = int(p)
		}
		m.setRelayFirewall(port)
	}
	out["at"] = time.Now().Unix()
	m.relayMu.Lock()
	out["fw_error"] = m.relayFWErr
	m.lastTick = out
	m.relayMu.Unlock()
	return out
}

// setRelayFirewall：放行中继的 UDP 端口（0 = 撤掉）。和上次一样就不动；喵窝的整套防火墙重下发时（firewallApply 会先清空）记得调 relayFirewallReset
func (m *Manager) setRelayFirewall(port int) {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	if port == m.relayPort && m.relayFWErr == "" {
		return
	}
	if err := relayFirewall(port); err != nil {
		m.relayFWErr = "防火墙：" + err.Error()
		m.Log.Add("mesh", "设备中继的端口放行没下发成功："+err.Error())
		return
	}
	m.relayFWErr = ""
	if port != m.relayPort {
		if port > 0 {
			m.Log.Add("mesh", fmt.Sprintf("设备中继：放行 UDP %d", port))
		} else if m.relayPort > 0 {
			m.Log.Add("mesh", "设备中继：撤掉 UDP 端口放行")
		}
	}
	m.relayPort = port
}

// relayFirewallReset：喵窝的防火墙整套撤掉 / 重下发过（中继那条跟着没了），下一轮 tick 按需重开
func (m *Manager) relayFirewallReset() {
	m.relayMu.Lock()
	m.relayPort = 0
	m.relayMu.Unlock()
}

// selfID：本机在主控设备列表里的编号（tailscale status 的 Self.ID，Headscale 下是数字）
func (m *Manager) selfID(ctx context.Context) string {
	if !m.DaemonRunning() {
		return ""
	}
	st := m.status(ctx)
	if st == nil || st.BackendState != "Running" || st.Self == nil || !digits.MatchString(st.Self.ID) {
		return ""
	}
	return st.Self.ID
}

func (m *Manager) version(ctx context.Context) string {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := m.ts(c, "version")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
}

func (m *Manager) lastTickCopy() map[string]any {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	return m.lastTick
}

// RelayView：网页中继一节——本机编号、主控里这台的中继配置与状态、本机中继（LocalAPI）、上次 tick
func (m *Manager) RelayView(ctx context.Context) map[string]any {
	id := m.selfID(ctx)
	out := map[string]any{"success": true, "device_id": id, "min_version": "1.86.0", "last": m.lastTickCopy()}
	if v := m.version(ctx); v != "" {
		out["version"] = v
	}
	if m.DaemonRunning() {
		if local, err := m.panel(ctx, "relay", "local", "--socket", m.socket()); err == nil {
			out["local"] = local
		}
	}
	if id != "" {
		if r, err := m.panel(ctx, "relay", "get", id); err != nil {
			out["relay"] = map[string]any{"success": false, "error": err.Error()}
		} else {
			out["relay"] = r
		}
	}
	return out
}

// RelayConfig：PUT /user/mesh/devices/{id}/relay 的正文
type RelayConfig struct {
	Enabled         bool     `json:"enabled"`
	Port            int      `json:"port"`
	StaticEndpoints []string `json:"static_endpoints"`
	DDNSHost        string   `json:"ddns_host"`
	Share           string   `json:"share,omitempty"`
}

// SaveRelay：中继配置存到主控（主控保存的是唯一依据），成功后在后台对账一次
func (m *Manager) SaveRelay(ctx context.Context, cfg RelayConfig) (map[string]any, error) {
	id := m.selfID(ctx)
	if id == "" {
		return nil, fmt.Errorf("本机还没有入网（tailscaled 不在运行）")
	}
	if cfg.Port == 0 {
		cfg.Port = 40000
	}
	if cfg.StaticEndpoints == nil {
		cfg.StaticEndpoints = []string{}
	}
	cfg.DDNSHost = strings.TrimSpace(cfg.DDNSHost)
	if cfg.Share != "all" && cfg.Share != "self" {
		cfg.Share = ""
	}
	body, _ := json.Marshal(cfg)
	res, err := m.panel(ctx, "relay", "set", id, string(body))
	if err != nil {
		return nil, err
	}
	state := "关闭"
	if cfg.Enabled {
		state = fmt.Sprintf("开启（UDP %d）", cfg.Port)
	}
	m.Log.Add("mesh", "设备中继："+state)
	go m.Tick(context.Background(), true)
	return res, nil
}

// Paths：主控汇总的路径（本机为一端）+ 上次 tick；主控读不到时带本机中继会话。网页每 15 秒一次，顺手在后台 tick
func (m *Manager) Paths(ctx context.Context) map[string]any {
	id := m.selfID(ctx)
	out := map[string]any{"success": true, "device_id": id, "last": m.lastTickCopy()}
	if id == "" {
		return out
	}
	go m.Tick(context.Background(), false)
	if p, err := m.panel(ctx, "paths", "--device", id); err != nil {
		out["paths"] = map[string]any{"success": false, "error": err.Error()}
		if local, err := m.panel(ctx, "relay", "local", "--socket", m.socket()); err == nil {
			out["local"] = local
		}
	} else {
		out["paths"] = p
	}
	return out
}

// Netcheck：NAT 情况（tailscale netcheck；有网络开销，只在网页打开中继一节时调）
func (m *Manager) Netcheck(ctx context.Context) map[string]any {
	if !m.DaemonRunning() {
		return map[string]any{"success": false, "error": "tailscaled 没在运行"}
	}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := m.tsStdout(c, "netcheck", "--format=json")
	var r struct {
		UDP, IPv4, IPv6       bool
		GlobalV4, GlobalV6    string
		MappingVariesByDestIP *bool
		UPnP, PMP, PCP        *bool
	}
	if err != nil || json.Unmarshal([]byte(raw), &r) != nil {
		return map[string]any{"success": false, "error": "tailscale netcheck 没有结果"}
	}
	return map[string]any{"success": true, "udp": r.UDP, "ipv4": r.IPv4, "ipv6": r.IPv6, "global_v4": r.GlobalV4, "global_v6": r.GlobalV6,
		"mapping_varies": r.MappingVariesByDestIP, "upnp": r.UPnP, "pmp": r.PMP, "pcp": r.PCP}
}
