package runcfg

import (
	"reflect"
	"testing"

	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
	"github.com/mmwx-group/meowx-fnos/agent/internal/store"
	"gopkg.in/yaml.v3"
)

const localRulesProfile = `
proxies:
  - {name: a, type: ss, server: 1.2.3.4, port: 8388, cipher: aes-128-gcm, password: x}
proxy-groups:
  - {name: 节点选择, type: select, proxies: [a]}
  - {name: AI, type: select, proxies: [a]}
  - {name: 内部, type: select, proxies: [a], hidden: true}
rules:
  - DOMAIN-SUFFIX,cn,DIRECT
  - MATCH,节点选择
`

var localRulesSample = []localrules.Rule{
	{Match: localrules.MatchSuffix, Value: "openai.com", Action: localrules.ActionProxy, Group: "AI"},
	{Match: localrules.MatchSuffix, Value: "abema.tv", Action: localrules.ActionProxy, Group: "日本"}, // 组不在这份订阅里
	{Match: localrules.MatchDomain, Value: "a.example", Action: localrules.ActionProxy},             // 跟随主代理组
	{Match: localrules.MatchIP, Value: "203.0.113.7", Action: localrules.ActionDirect},
	{Match: localrules.MatchIP, Value: "2001:db8::7", Action: localrules.ActionReject},
}

func buildRules(t *testing.T, profile string, mut func(*Inputs)) []string {
	t.Helper()
	in := Inputs{Settings: store.Defaults()}
	in.Settings.LocalRules = localRulesSample
	if mut != nil {
		mut(&in)
	}
	out, err := Build([]byte(profile), in)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Rules
}

// 本地规则排在 po0 直连之后、混入设置的自定义规则之前；指定的组不在当前配置里的不出规则行（不退回主代理组）；
// 跟随主代理组的落到兜底规则指向的组；IP 写成 /32、/128 加 no-resolve
func TestLocalRulesPosition(t *testing.T) {
	rules := buildRules(t, localRulesProfile, func(in *Inputs) {
		in.Settings.Mixin.BlockQUIC = true
		in.Settings.Mixin.Rules = []string{"DOMAIN,nas.lan,DIRECT"}
		in.Po0ReportURLs = []string{"https://5.6.7.8/api/firewall/x/add"}
	})
	want := []string{
		"AND,((NETWORK,UDP),(DST-PORT,443)),REJECT",
		"IP-CIDR,5.6.7.8/32,DIRECT,no-resolve",
		"DOMAIN-SUFFIX,openai.com,AI",
		"DOMAIN,a.example,节点选择",
		"IP-CIDR,203.0.113.7/32,DIRECT,no-resolve",
		"IP-CIDR6,2001:db8::7/128,REJECT,no-resolve",
		"DOMAIN,nas.lan,DIRECT",
		"DOMAIN-SUFFIX,cn,DIRECT",
		"MATCH,节点选择",
	}
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("规则顺序不对：\n%q", rules)
	}
}

// 没有本地规则 = 和以前一样（老的 settings.json）；只有本地规则时也能插进去
func TestLocalRulesEmptyAndAlone(t *testing.T) {
	rules := buildRules(t, localRulesProfile, func(in *Inputs) { in.Settings.LocalRules = nil })
	if !reflect.DeepEqual(rules, []string{"DOMAIN-SUFFIX,cn,DIRECT", "MATCH,节点选择"}) {
		t.Fatalf("%q", rules)
	}
	rules = buildRules(t, localRulesProfile, nil)
	if len(rules) != 6 || rules[0] != "DOMAIN-SUFFIX,openai.com,AI" || rules[4] != "DOMAIN-SUFFIX,cn,DIRECT" {
		t.Fatalf("%q", rules)
	}
	// 订阅没有 rules：本地规则照样在
	rules = buildRules(t, "proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\n", nil)
	if !reflect.DeepEqual(rules, []string{"DOMAIN,a.example,G", "IP-CIDR,203.0.113.7/32,DIRECT,no-resolve", "IP-CIDR6,2001:db8::7/128,REJECT,no-resolve"}) {
		t.Fatalf("%q", rules)
	}
	// 一个代理组都没有：跟随主代理组的也不出行，没有一条规则指向不存在的目标
	rules = buildRules(t, "rules:\n  - MATCH,DIRECT\n", nil)
	if !reflect.DeepEqual(rules, []string{"IP-CIDR,203.0.113.7/32,DIRECT,no-resolve", "IP-CIDR6,2001:db8::7/128,REJECT,no-resolve", "MATCH,DIRECT"}) {
		t.Fatalf("%q", rules)
	}
}

// 组存在与否、主代理组按最终的配置算：额外混入加的组算存在；额外混入的 meowx-rules 仍排在最前
func TestLocalRulesSeeExtraMixin(t *testing.T) {
	rules := buildRules(t, localRulesProfile, func(in *Inputs) {
		in.Settings.Mixin.Extra = "meowx-proxy-groups: [{name: 日本, type: select, proxies: [a]}]\nmeowx-rules: ['DOMAIN,x.com,REJECT']\n"
	})
	want := []string{"DOMAIN,x.com,REJECT", "DOMAIN-SUFFIX,openai.com,AI", "DOMAIN-SUFFIX,abema.tv,日本", "DOMAIN,a.example,节点选择"}
	if !reflect.DeepEqual(rules[:4], want) {
		t.Fatalf("%q", rules)
	}
	for _, r := range rules {
		if r == localRulesSlot {
			t.Fatal("占位不该留在配置里")
		}
	}
	// 额外混入整份换掉了 rules：前缀（po0、本地规则、自定义规则）都不在了，占位也不留
	rules = buildRules(t, localRulesProfile, func(in *Inputs) { in.Settings.Mixin.Extra = "rules: ['MATCH,AI']\n" })
	if !reflect.DeepEqual(rules, []string{"MATCH,AI"}) {
		t.Fatalf("%q", rules)
	}
}

// 出站模式不是「规则」时规则照样写进配置：全局 / 直连模式下内核本来就不走规则（等于不生效），
// 而概览页切模式是运行中直接改内核、不重新生成配置——不写的话切回规则模式本地规则就没了
func TestLocalRulesKeptInOtherModes(t *testing.T) {
	for _, mode := range []string{"global", "direct"} {
		rules := buildRules(t, localRulesProfile, func(in *Inputs) { in.Settings.Mixin.Mode = mode })
		if len(rules) != 6 || rules[0] != "DOMAIN-SUFFIX,openai.com,AI" {
			t.Fatalf("%s: %q", mode, rules)
		}
	}
}

// 界面看的代理组与生成规则时看的是同一份
func TestLocalRuleGroups(t *testing.T) {
	in := Inputs{Settings: store.Defaults()}
	in.Settings.Mixin.Extra = "meowx-proxy-groups: [{name: 日本, type: select, proxies: [a]}, {name: GLOBAL, type: select, proxies: [a]}]\n"
	g, err := LocalRuleGroups([]byte(localRulesProfile), in)
	if err != nil {
		t.Fatal(err)
	}
	if g.Main != "节点选择" || !reflect.DeepEqual(g.Selectable, []string{"日本", "节点选择", "AI"}) || !g.Has("内部") || !g.Has("GLOBAL") {
		t.Fatalf("%+v", g)
	}
	if _, err := LocalRuleGroups([]byte("proxies: [unclosed"), in); err == nil {
		t.Fatal("订阅不是合法的 YAML 应当报错")
	}
}
