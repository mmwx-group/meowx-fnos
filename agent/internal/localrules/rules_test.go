package localrules

import (
	"reflect"
	"strings"
	"testing"
)

// 规范化：去协议头 / 用户名 / 路径 / 端口、小写、去尾点；通配符、网段、带 zone 的 v6 不合法（用例照客户端 CustomRulesTests）
func TestParse(t *testing.T) {
	ok := []struct {
		in, want string
		ip       bool
	}{
		{"Example.COM", "example.com", false},
		{"  https://user:pw@WWW.Example.com:8443/path?q=1#x ", "www.example.com", false},
		{"example.com.", "example.com", false},
		{"example.com:443", "example.com", false},
		{"http://example.com/8", "example.com", false}, // 有协议头：/8 是路径
		{"a_b.example-1.com", "a_b.example-1.com", false},
		{"1.2.3.4", "1.2.3.4", true},
		{"1.2.3.4:443", "1.2.3.4", true},
		{"https://1.2.3.4/x", "1.2.3.4", true},
		{"[2001:DB8::1]:443", "2001:db8::1", true},
		{"2001:0db8:0000::0001", "2001:db8::1", true},
		{"https://[2001:db8::1]/", "2001:db8::1", true},
	}
	for _, c := range ok {
		got, valid := Parse(c.in)
		if !valid || got.Value != c.want || got.IsIP != c.ip {
			t.Errorf("Parse(%q) = %+v %v，应当是 %q ip=%v", c.in, got, valid, c.want, c.ip)
		}
	}
	bad := []string{
		"", "   ", "*.example.com", "+.example.com", ".example.com", "exa mple.com", "example..com",
		"10.0.0.0/8", "2001:db8::/32", "fe80::1%en0", "[fe80::1%25en0]", "[2001:db8::1", "[2001:db8::1]x", "[1.2.3.4]",
		"example.com:abc", "例子.com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 127) + "a",
	}
	for _, in := range bad {
		if got, valid := Parse(in); valid {
			t.Errorf("Parse(%q) 应当不合法，得到 %+v", in, got)
		}
	}
}

// 输入是 IP 时按 IP 匹配；group 只对 proxy 保留
func TestMake(t *testing.T) {
	r, ok := Make("https://OpenAI.com/chat", MatchSuffix, ActionProxy, "🤖 AI")
	if !ok || r != (Rule{Match: MatchSuffix, Value: "openai.com", Action: ActionProxy, Group: "🤖 AI"}) {
		t.Fatalf("%+v %v", r, ok)
	}
	r, ok = Make("1.2.3.4:443", MatchSuffix, ActionDirect, "🤖 AI")
	if !ok || r != (Rule{Match: MatchIP, Value: "1.2.3.4", Action: ActionDirect}) {
		t.Fatalf("IP 输入应当按 IP 匹配、直连不带组：%+v %v", r, ok)
	}
	if r, _ := Make("a.com", MatchDomain, ActionReject, "X"); r.Group != "" {
		t.Fatalf("拒绝不带组：%+v", r)
	}
	for _, c := range [][3]string{{"a.com", MatchIP, ActionDirect}, {"a.com", "cidr", ActionDirect}, {"a.com", MatchDomain, "pass"}, {"*.a.com", MatchDomain, ActionDirect}} {
		if r, ok := Make(c[0], c[1], c[2], ""); ok {
			t.Errorf("Make(%v) 应当不成：%+v", c, r)
		}
	}
	if (Rule{Match: MatchSuffix, Value: "a.com"}).ID() != "suffix:a.com" {
		t.Fatal("ID")
	}
}

func TestUpsert(t *testing.T) {
	a := Rule{Match: MatchSuffix, Value: "a.com", Action: ActionDirect}
	b := Rule{Match: MatchDomain, Value: "b.com", Action: ActionReject}
	c := Rule{Match: MatchIP, Value: "1.2.3.4", Action: ActionProxy}
	// 新加的放最前
	list, _ := Upsert(nil, a, "", false)
	list, _ = Upsert(list, b, "", false)
	list, _ = Upsert(list, c, "", false)
	if !reflect.DeepEqual(list, []Rule{c, b, a}) {
		t.Fatalf("%+v", list)
	}
	// 同一个（匹配方式, 值）再选一次 = 原地改去向
	a2 := Rule{Match: MatchSuffix, Value: "a.com", Action: ActionProxy, Group: "G"}
	next, _ := Upsert(list, a2, "", false)
	if !reflect.DeepEqual(next, []Rule{c, b, a2}) || list[2] != a {
		t.Fatalf("原地改：%+v（原列表不该动：%+v）", next, list)
	}
	// 连接页点的：已有的也挪到最前
	next, _ = Upsert(list, a2, "", true)
	if !reflect.DeepEqual(next, []Rule{a2, c, b}) {
		t.Fatalf("挪到最前：%+v", next)
	}
	// 编辑时改了域名：新规则留在旧规则的位置
	d := Rule{Match: MatchDomain, Value: "d.com", Action: ActionDirect}
	next, _ = Upsert(list, d, b.ID(), false)
	if !reflect.DeepEqual(next, []Rule{c, d, a}) {
		t.Fatalf("替换：%+v", next)
	}
	// 编辑成另一条已有的：那条改去向，旧的去掉
	next, _ = Upsert(list, Rule{Match: MatchSuffix, Value: "a.com", Action: ActionReject}, b.ID(), false)
	if len(next) != 2 || next[1].Action != ActionReject || next[0] != c {
		t.Fatalf("并到已有的：%+v", next)
	}
	// 上限
	full := make([]Rule, MaxCount)
	for i := range full {
		full[i] = Rule{Match: MatchDomain, Value: strings.Repeat("x", i%60+1) + ".n" + string(rune('a'+i%26)) + ".com", Action: ActionDirect}
	}
	if _, ok := Upsert(full, a, "", false); ok {
		t.Fatal("超过上限应当不成")
	}
	if _, ok := Upsert(full, Rule{Match: full[5].Match, Value: full[5].Value, Action: ActionReject}, "", false); !ok {
		t.Fatal("满了也能改已有的")
	}
	if got := Remove(list, b.ID()); !reflect.DeepEqual(got, []Rule{c, a}) {
		t.Fatalf("Remove：%+v", got)
	}
}

func groupsCfg(rules ...any) map[string]any {
	return map[string]any{
		"proxy-groups": []any{
			map[string]any{"name": "auto", "type": "url-test"},
			map[string]any{"name": "🚀 节点选择", "type": "select"},
			map[string]any{"name": "🤖 AI", "type": "select"},
			map[string]any{"name": "内部", "type": "select", "hidden": true},
			map[string]any{"name": "GLOBAL", "type": "select"},
		},
		"rules": rules,
	}
}

// 主代理组：MATCH 指向的代理组 → 第一个 select 组 → GLOBAL → 第一个组；可选的组不含隐藏的与 GLOBAL
func TestGroupsOf(t *testing.T) {
	g := GroupsOf(groupsCfg("DOMAIN,a.com,DIRECT", "MATCH,🤖 AI"))
	if g.Main != "🤖 AI" {
		t.Fatalf("MATCH 指向的组：%q", g.Main)
	}
	if !reflect.DeepEqual(g.Selectable, []string{"auto", "🚀 节点选择", "🤖 AI"}) || len(g.All) != 5 || !g.Has("内部") || g.Has("没有") {
		t.Fatalf("%+v", g)
	}
	// MATCH 指向内置出站 / 不存在的组 / 没有 MATCH：第一个 select 组
	for _, rules := range [][]any{{"MATCH,DIRECT"}, {"MATCH,某个节点"}, {"DOMAIN,a.com,DIRECT"}, nil} {
		if g := GroupsOf(groupsCfg(rules...)); g.Main != "🚀 节点选择" {
			t.Fatalf("%v → %q", rules, g.Main)
		}
	}
	// 只看第一条 MATCH
	if g := GroupsOf(groupsCfg("MATCH,DIRECT", "MATCH,🤖 AI")); g.Main != "🚀 节点选择" {
		t.Fatalf("%q", g.Main)
	}
	noSelect := map[string]any{"proxy-groups": []any{
		map[string]any{"name": "auto", "type": "url-test"}, map[string]any{"name": "GLOBAL", "type": "fallback"}}}
	if g := GroupsOf(noSelect); g.Main != "GLOBAL" || len(g.Selectable) != 1 {
		t.Fatalf("没有 select 组时用 GLOBAL：%+v", g)
	}
	if g := GroupsOf(map[string]any{"proxy-groups": []any{map[string]any{"name": "auto", "type": "url-test"}}}); g.Main != "auto" {
		t.Fatalf("否则第一个组：%+v", g)
	}
	if g := GroupsOf(map[string]any{}); g.Main != "" || g.All != nil {
		t.Fatalf("没有代理组：%+v", g)
	}
}

// 去向怎么落到内核：指定的组不在当前配置里 = 不出规则行（不退回主代理组）
func TestResolveAndLines(t *testing.T) {
	g := GroupsOf(groupsCfg("MATCH,🚀 节点选择"))
	rules := []Rule{
		{Match: MatchSuffix, Value: "openai.com", Action: ActionProxy, Group: "🤖 AI"},
		{Match: MatchSuffix, Value: "abema.tv", Action: ActionProxy, Group: "🇯🇵 日本"}, // 组不在
		{Match: MatchDomain, Value: "api.example.cn", Action: ActionDirect},
		{Match: MatchSuffix, Value: "googlevideo.com", Action: ActionProxy}, // 跟随主代理组
		{Match: MatchSuffix, Value: "ads.example.net", Action: ActionReject},
		{Match: MatchIP, Value: "203.0.113.7", Action: ActionDirect},
		{Match: MatchIP, Value: "2001:db8::1", Action: ActionProxy, Group: "内部"}, // 隐藏的组照样能当目标
		{Match: MatchSuffix, Value: "*.bad.com", Action: ActionDirect},           // 手改出来的不合法条目
		{Match: MatchIP, Value: "bad.com", Action: ActionDirect},
		{Match: MatchDomain, Value: "1.2.3.4", Action: ActionDirect},
		{Match: MatchDomain, Value: "x.com", Action: "pass"},
	}
	want := []string{
		"DOMAIN-SUFFIX,openai.com,🤖 AI",
		"DOMAIN,api.example.cn,DIRECT",
		"DOMAIN-SUFFIX,googlevideo.com,🚀 节点选择",
		"DOMAIN-SUFFIX,ads.example.net,REJECT",
		"IP-CIDR,203.0.113.7/32,DIRECT,no-resolve",
		"IP-CIDR6,2001:db8::1/128,内部,no-resolve",
	}
	if got := Lines(rules, g); !reflect.DeepEqual(got, want) {
		t.Fatalf("规则行：\n%s", strings.Join(got, "\n"))
	}
	if target, reason := rules[1].Resolve(g); target != "" || reason != "「🇯🇵 日本」不在当前订阅，暂不生效" {
		t.Fatalf("%q %q", target, reason)
	}
	// 一个代理组都没有：跟随主代理组的不生效，直连 / 拒绝照常
	none := Groups{}
	if target, reason := rules[3].Resolve(none); target != "" || reason != "当前订阅没有代理组，暂不生效" {
		t.Fatalf("%q %q", target, reason)
	}
	if got := Lines(rules[2:5], none); !reflect.DeepEqual(got, []string{"DOMAIN,api.example.cn,DIRECT", "DOMAIN-SUFFIX,ads.example.net,REJECT"}) {
		t.Fatalf("%v", got)
	}
	// 名字里带逗号的组当不了规则目标
	comma := Groups{All: []string{"a,b"}, Main: "a,b"}
	if got := Lines(rules[3:4], comma); got != nil {
		t.Fatalf("%v", got)
	}
	if rules[5].Text() != "IP-CIDR,203.0.113.7/32" || rules[6].Text() != "IP-CIDR6,2001:db8::1/128" || rules[2].Text() != "DOMAIN,api.example.cn" {
		t.Fatal("Text")
	}
}
