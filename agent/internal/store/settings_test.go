package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
)

// settings.json 的 local_rules：老文件没有这个键 = 空（别的设置照旧）；写进去再读回来一样；没有规则时不写这个键
func TestSettingsLocalRules(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	old := `{"enabled": true, "profile": "p1", "mixin": {"mode": "rule", "mixed_port": 7890, "rules": ["DOMAIN,nas.lan,DIRECT"]}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	cur := s.Get()
	if cur.LocalRules != nil || !cur.Enabled || cur.Profile != "p1" || len(cur.Mixin.Rules) != 1 {
		t.Fatalf("老文件：%+v", cur)
	}

	rules := []localrules.Rule{
		{Match: localrules.MatchSuffix, Value: "openai.com", Action: localrules.ActionProxy, Group: "🤖 AI"},
		{Match: localrules.MatchDomain, Value: "a.example", Action: localrules.ActionProxy},
		{Match: localrules.MatchIP, Value: "203.0.113.7", Action: localrules.ActionDirect},
	}
	if _, err := s.Update(func(c *Settings) error { c.LocalRules = rules; return nil }); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var raw struct {
		LocalRules []map[string]any `json:"local_rules"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"match": "suffix", "value": "openai.com", "action": "proxy", "group": "🤖 AI"},
		{"match": "domain", "value": "a.example", "action": "proxy"}, // 跟随主代理组：不带 group
		{"match": "ip", "value": "203.0.113.7", "action": "direct"},
	}
	if !reflect.DeepEqual(raw.LocalRules, want) {
		t.Fatalf("落盘的样子：%s", data)
	}
	again, err := OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get(); !reflect.DeepEqual(got.LocalRules, rules) || len(got.Mixin.Rules) != 1 {
		t.Fatalf("读回来：%+v", got.LocalRules)
	}

	if _, err := s.Update(func(c *Settings) error { c.LocalRules = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "local_rules") {
		t.Fatal("没有规则时不写这个键")
	}
}

// 同步状态文件：没有 / 读不出 = 都没同步过；改了落盘
func TestLocalRulesSyncFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local-rules-sync.json")
	l := OpenLocalRulesSync(path)
	if st := l.Get(); st.Scope != "" || len(st.Entries) != 0 {
		t.Fatalf("%+v", st)
	}
	rule := localrules.Rule{Match: localrules.MatchDomain, Value: "a.example", Action: localrules.ActionDirect}
	if err := l.Change(func(st localrules.SyncState) localrules.SyncState {
		return st.Marking([]string{rule.ID()}, []localrules.Rule{rule}, "panel.example|pkg:1")
	}); err != nil {
		t.Fatal(err)
	}
	if st := OpenLocalRulesSync(path).Get(); !st.IsSynced(rule, "panel.example|pkg:1") {
		t.Fatalf("%+v", st)
	}
	_ = os.WriteFile(path, []byte("not json"), 0o600)
	if st := l.Get(); st.IsSynced(rule, "panel.example|pkg:1") {
		t.Fatal("读不出应当算没同步过")
	}
}
