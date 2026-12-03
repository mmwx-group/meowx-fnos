// Package localrules：本地规则——「这个域名走直连 / 代理 / 指定代理组 / 拒绝」（规格 miaomiaowuC/Design/local-rules.md，
// 五端同一份；行为照 MeowX 客户端的 CustomRules.swift / LocalRulesSync.swift）。
//
// 这里都是纯值与纯函数：规则的规范化与增删、去向怎么落成内核的规则行、同步到主控的请求体 / 应答 / 本机同步状态。
// 存哪（settings.json 的 local_rules、local-rules-sync.json）在 store，拼进运行配置在 runcfg，调内核在 app。
package localrules

import (
	"net/netip"
	"strings"
)

const (
	MatchDomain = "domain" // DOMAIN：仅此域名
	MatchSuffix = "suffix" // DOMAIN-SUFFIX：含子域名
	MatchIP     = "ip"     // IP-CIDR,x/32 / IP-CIDR6,x/128（no-resolve）：连接只有 IP、没有域名时用

	ActionDirect = "direct"
	ActionProxy  = "proxy"
	ActionReject = "reject"

	// MaxCount 上限（同客户端）
	MaxCount = 1000

	// InvalidInputMessage 输入不合法时给用户看的话（同客户端）
	InvalidInputMessage = "格式不对：填域名或单个 IP，如 example.com、1.2.3.4（不支持通配符与网段）"
)

// Rule：一条本地规则。字段名就是上主控的线上格式（settings.json 里存的也是它）。
// 列表顺序 = 匹配顺序，新加的放最前；身份 = match + value，同一个只有一条。
type Rule struct {
	Match string `json:"match"`
	// 域名（小写、规范化过）或单个 IP 地址
	Value  string `json:"value"`
	Action string `json:"action"`
	// 指定走哪个代理组；空 = 跟随主代理组。只对 action = proxy 有意义（别的动作不带）。旧数据没有这个键
	Group string `json:"group,omitempty"`
}

// New：group 只对 proxy 保留
func New(match, value, action, group string) Rule {
	if action != ActionProxy {
		group = ""
	}
	return Rule{Match: match, Value: value, Action: action, Group: group}
}

// ID 身份：同一个（匹配方式, 值）只有一条
func (r Rule) ID() string { return r.Match + ":" + r.Value }

// Signature 同步状态的指纹：去向变了（动作或组）就不再算「已同步」
func (r Rule) Signature() string { return r.Action + "|" + r.Group }

func (r Rule) isV6() bool { return strings.Contains(r.Value, ":") }

// Text：`DOMAIN-SUFFIX,example.com` 这种写法（界面列表用；IP 写成单个地址的网段）
func (r Rule) Text() string {
	switch r.Match {
	case MatchDomain:
		return "DOMAIN," + r.Value
	case MatchSuffix:
		return "DOMAIN-SUFFIX," + r.Value
	}
	if r.isV6() {
		return "IP-CIDR6," + r.Value + "/128"
	}
	return "IP-CIDR," + r.Value + "/32"
}

// valid：值与匹配方式对得上（手改过 settings.json 的、别的版本写的不合法条目，生成规则时跳过）
func (r Rule) valid() bool {
	if r.Action != ActionDirect && r.Action != ActionProxy && r.Action != ActionReject {
		return false
	}
	t, ok := Parse(r.Value)
	if !ok || t.Value != r.Value {
		return false
	}
	switch r.Match {
	case MatchDomain, MatchSuffix:
		return !t.IsIP
	case MatchIP:
		return t.IsIP
	}
	return false
}

// ---------- 规范化 ----------

// Target：用户输入规范化后的结果
type Target struct {
	Value string
	IsIP  bool
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Parse 把用户输入规范化：去协议头、用户名、路径 / 查询、端口，小写，去掉结尾的点。
// IP 字面量（含 `[v6]:端口` 与裸 v6）出 IP；其余按域名校验（标签只含 a-z0-9-_）。
// 通配符（`*.` / `+.` / 前导点）、网段（`10.0.0.0/8`）、带 zone 的 v6（`fe80::1%en0`）一律不合法。
func Parse(raw string) (Target, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	hadScheme := false
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
		hadScheme = true
	}
	if cut := strings.IndexAny(s, "/?#"); cut >= 0 {
		// 没有协议头、斜杠后全是数字的是网段写法：别把 `/8` 当路径切掉、悄悄变成单个地址
		tail := s[cut+1:]
		if !hadScheme && s[cut] == '/' && tail != "" && allDigits(tail) {
			return Target{}, false
		}
		s = s[:cut]
	}
	if at := strings.LastIndex(s, "@"); at >= 0 {
		s = s[at+1:]
	}
	if strings.Contains(s, "%") {
		return Target{}, false
	}
	// 端口：`[v6]:443`、`host:443`；两个以上冒号、又没有方括号的是裸 v6
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]")
		if end < 0 {
			return Target{}, false
		}
		rest := s[end+1:]
		if rest != "" && (rest[0] != ':' || !allDigits(rest[1:])) {
			return Target{}, false
		}
		ip, err := netip.ParseAddr(s[1:end])
		if err != nil || !ip.Is6() {
			return Target{}, false
		}
		return Target{Value: ip.String(), IsIP: true}, true
	} else if strings.Count(s, ":") == 1 {
		colon := strings.Index(s, ":")
		if !allDigits(s[colon+1:]) {
			return Target{}, false
		}
		s = s[:colon]
	}
	if ip, err := netip.ParseAddr(s); err == nil {
		return Target{Value: ip.String(), IsIP: true}, true
	}
	s = strings.TrimRight(s, ".")
	if s == "" || len(s) > 253 {
		return Target{}, false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return Target{}, false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return Target{}, false
			}
		}
	}
	return Target{Value: s, IsIP: false}, true
}

// Make：输入规范化后建规则。输入是 IP 时自动按 IP 匹配、忽略所选的域名匹配方式；输入是域名而选了 ip、输入或动作不合法都不成。
func Make(input, match, action, group string) (Rule, bool) {
	if action != ActionDirect && action != ActionProxy && action != ActionReject {
		return Rule{}, false
	}
	t, ok := Parse(input)
	if !ok {
		return Rule{}, false
	}
	if t.IsIP {
		return New(MatchIP, t.Value, action, group), true
	}
	if match != MatchDomain && match != MatchSuffix {
		return Rule{}, false
	}
	return New(match, t.Value, action, group), true
}

// Upsert 把一条规则加进列表：同一个（匹配方式, 值）已有就原地改去向，否则放到最前。超过上限返回 false。
// replacing：编辑前那条的 ID（改了域名或匹配方式时，新规则留在旧规则的位置）。
// toFront：已有的那条也挪到最前（连接页点的：原地改的话可能被排在前面、更宽的规则挡住，点了没效果）。
func Upsert(rules []Rule, rule Rule, replacing string, toFront bool) ([]Rule, bool) {
	out := append([]Rule(nil), rules...)
	index := func(id string) int {
		for i, r := range out {
			if r.ID() == id {
				return i
			}
		}
		return -1
	}
	if i := index(rule.ID()); i >= 0 {
		if toFront && replacing == "" {
			out = append(out[:i], out[i+1:]...)
			return append([]Rule{rule}, out...), true
		}
		out[i] = rule
		if replacing != "" && replacing != rule.ID() {
			out = Remove(out, replacing)
		}
		return out, true
	}
	if replacing != "" {
		if i := index(replacing); i >= 0 {
			out[i] = rule
			return out, true
		}
	}
	if len(out) >= MaxCount {
		return rules, false
	}
	return append([]Rule{rule}, out...), true
}

// Remove 去掉这个 ID 的规则（没有就原样）
func Remove(rules []Rule, id string) []Rule {
	out := make([]Rule, 0, len(rules))
	for _, r := range rules {
		if r.ID() != id {
			out = append(out, r)
		}
	}
	return out
}

// Find 按 ID 找
func Find(rules []Rule, id string) (Rule, bool) {
	for _, r := range rules {
		if r.ID() == id {
			return r, true
		}
	}
	return Rule{}, false
}

// ---------- 去向怎么落到内核 ----------

// Groups：当前配置（订阅 + 设置合成之后）里的代理组
type Groups struct {
	All        []string // 全部代理组名，订阅里的顺序（含隐藏的：隐藏的组照样能当目标，只是不进菜单）
	Selectable []string // 菜单里可选的：去掉 hidden: true 的与 GLOBAL
	Main       string   // 主代理组（「跟随主代理组」实际走的组）；一个代理组都没有时为空
}

func (g Groups) Has(name string) bool {
	for _, n := range g.All {
		if n == name {
			return true
		}
	}
	return false
}

// GroupsOf 从配置里读代理组。主代理组：兜底规则 MATCH 指向的代理组；MATCH 指向 DIRECT / REJECT 等内置出站、指向不存在的组、
// 指向单个节点、或没有 MATCH 时，用第一个 select 组；再没有就用名叫 GLOBAL 的组，否则第一个组。
func GroupsOf(cfg map[string]any) Groups {
	var g Groups
	firstSelect := ""
	list, _ := cfg["proxy-groups"].([]any)
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			continue
		}
		g.All = append(g.All, name)
		if hidden, _ := m["hidden"].(bool); !hidden && name != "GLOBAL" {
			g.Selectable = append(g.Selectable, name)
		}
		if kind, _ := m["type"].(string); firstSelect == "" && strings.EqualFold(kind, "select") {
			firstSelect = name
		}
	}
	rules, _ := cfg["rules"].([]any)
	for _, it := range rules {
		line, _ := it.(string)
		fields := strings.Split(line, ",")
		if len(fields) >= 2 && strings.EqualFold(strings.TrimSpace(fields[0]), "MATCH") {
			if target := strings.TrimSpace(fields[1]); g.Has(target) {
				g.Main = target
			}
			break
		}
	}
	switch {
	case g.Main != "":
	case firstSelect != "":
		g.Main = firstSelect
	case g.Has("GLOBAL"):
		g.Main = "GLOBAL"
	case len(g.All) > 0:
		g.Main = g.All[0]
	}
	return g
}

// Resolve：这条规则落到哪里。target = 规则目标（DIRECT / REJECT / 组名）；不生效时 target 为空、reason 是给用户看的原因：
// 指定的组不在当前配置里（不退回主代理组，交给后面的订阅规则，组回来了自动恢复），或跟随主代理组而订阅里一个代理组都没有。
func (r Rule) Resolve(g Groups) (target, reason string) {
	switch r.Action {
	case ActionDirect:
		return "DIRECT", ""
	case ActionReject:
		return "REJECT", ""
	}
	if r.Group != "" {
		if g.Has(r.Group) {
			return r.Group, ""
		}
		return "", "「" + r.Group + "」不在当前订阅，暂不生效"
	}
	if g.Main == "" {
		return "", "当前订阅没有代理组，暂不生效"
	}
	return g.Main, ""
}

// Lines 生成内核的规则行（按列表顺序）。不生效的、值不合法的不出行：内核遇到指向不存在的目标的规则会拒载整份配置，
// 所以组存在与否必须在这里先校验。
func Lines(rules []Rule, g Groups) []string {
	var out []string
	for _, r := range rules {
		if !r.valid() {
			continue
		}
		target, _ := r.Resolve(g)
		// 规则行按逗号切：名字里带逗号的组当不了规则目标（订阅自己的规则也引用不了它）
		if target == "" || strings.Contains(target, ",") {
			continue
		}
		line := r.Text() + "," + target
		if r.Match == MatchIP {
			line += ",no-resolve"
		}
		out = append(out, line)
	}
	return out
}
