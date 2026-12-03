package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
	"github.com/mmwx-group/meowx-fnos/agent/internal/store"
)

// 假内核：`panel local-rules <cmd> …` 的参数与标准输入记到 args-<cmd> / stdin-<cmd>，按 reply-<cmd> / code-<cmd> 应答
const fakeLocalRulesCore = `#!/bin/sh
dir="$(dirname "$0")"
printf '%s\n' "$@" > "$dir/args-$3"
cat > "$dir/stdin-$3"
cat "$dir/reply-$3"
exit "$(cat "$dir/code-$3" 2>/dev/null || echo 0)"
`

const localRulesTestProfile = `
proxies:
  - {name: a, type: ss, server: 1.2.3.4, port: 8388, cipher: aes-128-gcm, password: x}
proxy-groups:
  - {name: 节点选择, type: select, proxies: [a]}
  - {name: AI, type: select, proxies: [a]}
  - {name: 内部, type: select, proxies: [a], hidden: true}
rules:
  - MATCH,节点选择
`

// 一个带假内核的 App：订阅 p1（登录的主控 panel.example 的，订阅键 pkg:27）在用，内核关着（不会真的去起）
func newLocalRulesApp(t *testing.T) (*App, string) {
	t.Helper()
	t.Setenv("MEOWX_GEO_DIR", t.TempDir())
	dir := t.TempDir()
	bin := filepath.Join(dir, "meowx-core")
	write := func(path, content string, perm os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), perm); err != nil {
			t.Fatal(err)
		}
	}
	write(bin, fakeLocalRulesCore, 0o755)
	write(filepath.Join(dir, "profiles", "index.json"),
		`[{"id":"p1","name":"Pro","url":"https://sub.panel.example/x/abc","sub_key":"pkg:27","realtime_url":"https://Panel.Example"},
		  {"id":"p2","name":"","url":"https://airport.example/sub"}]`, 0o600)
	write(filepath.Join(dir, "profiles", "p1.yaml"), localRulesTestProfile, 0o600)
	write(filepath.Join(dir, "profiles", "p2.yaml"), "proxy-groups:\n  - {name: 机场, type: select, proxies: [DIRECT]}\n", 0o600)
	write(filepath.Join(dir, "panel", "panel.json"), `{"base":"https://panel.example","sub_base":"https://sub.panel.example"}`, 0o600)
	a, err := New("test", dir, bin, "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p1"; return nil }); err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func mustSave(t *testing.T, a *App, input, match, action, group string, toFront bool) {
	t.Helper()
	if applyErr, err := a.SaveLocalRule(context.Background(), input, match, action, group, "", toFront); err != nil || applyErr != nil {
		t.Fatalf("保存 %s：%v %v", input, err, applyErr)
	}
}

// 存取与视图：输入规范化、新加的在最前、去向落到哪、指定的组不在时标原因、可选的组
func TestLocalRulesView(t *testing.T) {
	a, _ := newLocalRulesApp(t)
	ctx := context.Background()
	if v := a.LocalRulesView(); len(v.Rules) != 0 || v.MainGroup != "节点选择" || !reflect.DeepEqual(v.Groups, []string{"节点选择", "AI"}) ||
		!v.Sync.Available || v.Sync.Name != "Pro" || v.Sync.Unsynced != 0 {
		t.Fatalf("空的视图：%+v", v)
	}
	mustSave(t, a, "203.0.113.7:443", localrules.MatchSuffix, localrules.ActionDirect, "", false)
	mustSave(t, a, "https://Chat.OpenAI.com/x", localrules.MatchSuffix, localrules.ActionProxy, "AI", false)
	mustSave(t, a, "abema.tv", localrules.MatchDomain, localrules.ActionProxy, "日本", false)
	mustSave(t, a, "a.example", localrules.MatchDomain, localrules.ActionProxy, "", false)
	v := a.LocalRulesView()
	got := make([]string, 0, len(v.Rules))
	for _, r := range v.Rules {
		got = append(got, r.Text+" → "+r.Target+" "+r.Inactive)
	}
	want := []string{
		"DOMAIN,a.example → 节点选择 ",
		"DOMAIN,abema.tv →  「日本」不在当前订阅，暂不生效",
		"DOMAIN-SUFFIX,chat.openai.com → AI ",
		"IP-CIDR,203.0.113.7/32 → DIRECT ",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if v.Sync.Unsynced != 4 || v.Rules[0].Synced {
		t.Fatalf("没同步过：%+v", v.Sync)
	}
	// 再选一次 = 原地改去向；连接页点的挪到最前
	mustSave(t, a, "chat.openai.com", localrules.MatchSuffix, localrules.ActionReject, "AI", false)
	if r := a.Settings.Get().LocalRules[2]; r != (localrules.Rule{Match: "suffix", Value: "chat.openai.com", Action: "reject"}) {
		t.Fatalf("%+v", r)
	}
	mustSave(t, a, "203.0.113.7", localrules.MatchDomain, localrules.ActionProxy, "", true)
	if r := a.Settings.Get().LocalRules[0]; r.Match != "ip" || r.Action != "proxy" {
		t.Fatalf("%+v", r)
	}
	// 编辑：改了域名，留在原位，旧的没了
	if _, err := a.SaveLocalRule(ctx, "b.example", localrules.MatchSuffix, localrules.ActionDirect, "", "domain:a.example", false); err != nil {
		t.Fatal(err)
	}
	rules := a.Settings.Get().LocalRules
	if len(rules) != 4 || rules[1] != (localrules.Rule{Match: "suffix", Value: "b.example", Action: "direct"}) {
		t.Fatalf("%+v", rules)
	}
	// 输入不合法：不存
	if _, err := a.SaveLocalRule(ctx, "*.example.com", localrules.MatchSuffix, localrules.ActionDirect, "", "", false); err == nil || err.Error() != localrules.InvalidInputMessage {
		t.Fatalf("%v", err)
	}
	if _, err := a.SaveLocalRule(ctx, "10.0.0.0/8", localrules.MatchSuffix, localrules.ActionDirect, "", "", false); err == nil {
		t.Fatal("网段应当不合法")
	}
	// 删
	if synced, _, err := a.DeleteLocalRule(ctx, "suffix:b.example"); err != nil || synced {
		t.Fatalf("%v %v", synced, err)
	}
	if len(a.Settings.Get().LocalRules) != 3 {
		t.Fatal("没删掉")
	}
	// 换成别家机场的订阅：组跟着变，指定的组不在了
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p2"; return nil })
	v = a.LocalRulesView()
	if v.MainGroup != "机场" || v.Sync.Name != "airport.example" || v.Rules[0].Target != "机场" {
		t.Fatalf("%+v", v)
	}
	// 没有在用的订阅：不能同步，写原因
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = ""; return nil })
	v = a.LocalRulesView()
	if v.Sync.Available || v.Sync.Reason != "当前没有在用的订阅" || v.MainGroup != "" || v.Rules[0].Inactive != "当前订阅没有代理组，暂不生效" {
		t.Fatalf("%+v", v)
	}
	if _, err := a.PreviewLocalRules(ctx, ""); err == nil || err.Error() != "当前没有在用的订阅" {
		t.Fatalf("%v", err)
	}
}

func fakeReply(t *testing.T, dir, cmd, reply, code string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "reply-"+cmd), []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "code-"+cmd), []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fakeRead(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// 同步到主控：先预览（请求走标准输入、带订阅键与订阅地址、应答原样拿回），确认后写入并按 synced 记同步状态；
// 改了去向变回未同步；删掉已同步的那条时知道它同步过，再发一次只带 remove 的同步
func TestLocalRulesSync(t *testing.T) {
	a, dir := newLocalRulesApp(t)
	ctx := context.Background()
	mustSave(t, a, "a.example", localrules.MatchDomain, localrules.ActionProxy, "", false)
	mustSave(t, a, "jp.example", localrules.MatchSuffix, localrules.ActionProxy, "🇯🇵 日本", false)
	mustSave(t, a, "openai.com", localrules.MatchSuffix, localrules.ActionProxy, "AI", false)

	previewReply := `{"success":true,"subscription":{"ok":true,"name":"A","reason":""},"template":{"write":true,"filename":"base.yaml","reason":""},"main_group":"节点选择","groups":["节点选择","AI"],"rules":[{"match":"suffix","value":"openai.com","status":"ok","target":"AI","line":"DOMAIN-SUFFIX,openai.com,AI"},{"match":"suffix","value":"jp.example","status":"missing_group","group":"🇯🇵 日本"},{"match":"domain","value":"a.example","status":"ok","target":"节点选择","line":"DOMAIN,a.example,节点选择"}],"counts":{"add":2,"update":0,"unchanged":0,"skip":1,"remove":0,"remote_total":2}}`
	fakeReply(t, dir, "preview", previewReply, "0")
	pre, err := a.PreviewLocalRules(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if string(pre.Reply) != previewReply || !pre.CanWrite || !pre.CanSync || pre.Digest == "" {
		t.Fatalf("%+v", pre)
	}
	if got := fakeRead(t, dir, "args-preview"); got != "panel\nlocal-rules\npreview\n--sub-key\npkg:27\n--sub-url\nhttps://sub.panel.example/x/abc\n--sub-url\nhttps://Panel.Example\n" {
		t.Fatalf("参数：%q", got)
	}
	var sent, want any
	_ = json.Unmarshal([]byte(fakeRead(t, dir, "stdin-preview")), &sent)
	_ = json.Unmarshal([]byte(`{"rules":[{"match":"suffix","value":"openai.com","action":"proxy","group":"AI"},
		{"match":"suffix","value":"jp.example","action":"proxy","group":"🇯🇵 日本"},{"match":"domain","value":"a.example","action":"proxy"}],
		"remove":[],"on_missing":"skip"}`), &want)
	if !reflect.DeepEqual(sent, want) {
		t.Fatalf("请求体：%s", fakeRead(t, dir, "stdin-preview"))
	}

	// 预览之后规则变了 / 换了处理方式：不写，让用户重新预览
	syncReply := strings.TrimSuffix(previewReply, "}") + `,"synced":[{"match":"suffix","value":"openai.com"},{"match":"domain","value":"a.example"}]}`
	fakeReply(t, dir, "sync", syncReply, "0")
	if _, err := a.SyncLocalRules(ctx, "main", pre.Digest); err == nil || !strings.Contains(err.Error(), "重新预览") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "args-sync")); err == nil {
		t.Fatal("对不上预览时不该调内核")
	}
	res, err := a.SyncLocalRules(ctx, "skip", pre.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Reply) != syncReply {
		t.Fatalf("%s", res.Reply)
	}
	if fakeRead(t, dir, "stdin-sync") != fakeRead(t, dir, "stdin-preview") || !strings.HasPrefix(fakeRead(t, dir, "args-sync"), "panel\nlocal-rules\nsync\n--sub-key\npkg:27\n") {
		t.Fatal("sync 发的应当就是预览的那一份")
	}
	v := a.LocalRulesView()
	if v.Sync.Unsynced != 1 || !v.Rules[0].Synced || v.Rules[1].Synced || !v.Rules[2].Synced {
		t.Fatalf("同步状态：%+v %+v", v.Sync, v.Rules)
	}
	if st := a.RuleSync.Get(); st.Scope != "panel.example|pkg:27" {
		t.Fatalf("%+v", st)
	}

	// 改了组：变回未同步
	mustSave(t, a, "openai.com", localrules.MatchSuffix, localrules.ActionProxy, "", false)
	if v := a.LocalRulesView(); v.Rules[0].Synced || v.Sync.Unsynced != 2 {
		t.Fatalf("%+v", v.Sync)
	}
	// 换了订阅：都算未同步；换回来还认
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p2"; return nil })
	if v := a.LocalRulesView(); v.Sync.Unsynced != 3 {
		t.Fatalf("%+v", v.Sync)
	}
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p1"; return nil })

	// 删掉一条已同步的：知道它同步过；选「也从主控删掉」= 只带 remove 的 sync
	synced, _, err := a.DeleteLocalRule(ctx, "domain:a.example")
	if err != nil || !synced {
		t.Fatalf("%v %v", synced, err)
	}
	if synced, _, _ := a.DeleteLocalRule(ctx, "suffix:jp.example"); synced {
		t.Fatal("没同步过的不该问")
	}
	fakeReply(t, dir, "sync", `{"success":true,"subscription":{"ok":true},"counts":{"remove":1},"synced":[]}`, "0")
	if err := a.RemoveRemoteLocalRule(ctx, localrules.Rule{Match: "domain", Value: "a.example", Action: "proxy"}); err != nil {
		t.Fatal(err)
	}
	if got := fakeRead(t, dir, "stdin-sync"); got != `{"on_missing":"skip","remove":[{"match":"domain","value":"a.example"}],"rules":[]}` {
		t.Fatalf("%s", got)
	}
}

// 只写模板（没绑套餐的管理员订阅）：订阅那一半不写，但整次能同步
func TestLocalRulesTemplateOnly(t *testing.T) {
	a, dir := newLocalRulesApp(t)
	mustSave(t, a, "openai.com", localrules.MatchSuffix, localrules.ActionProxy, "AI", false)
	fakeReply(t, dir, "preview", `{"success":true,"subscription":{"ok":false,"name":"全部节点","reason":"这份订阅没有绑定套餐,规则只写进它用的模板"},"template":{"write":true,"filename":"base.yaml","reason":""},"counts":{"add":1,"remote_total":1},"template_only":true}`, "0")
	pre, err := a.PreviewLocalRules(context.Background(), "")
	if err != nil || !pre.CanWrite || !pre.CanSync {
		t.Fatalf("%+v %v", pre, err)
	}
	// 订阅写不了、也不是只写模板：预览拿得到（界面显示原因），但不能确认
	fakeReply(t, dir, "preview", `{"success":true,"subscription":{"ok":false,"name":"Pro","reason":"套餐覆写没有开给这个账号"},"template":{"write":false},"counts":{"add":1}}`, "0")
	pre, err = a.PreviewLocalRules(context.Background(), "")
	if err != nil || pre.CanWrite || pre.CanSync {
		t.Fatalf("%+v %v", pre, err)
	}
}

// 出错：内核 / 主控说的原因原样给用户；内核太旧（没有这个子命令）换成一句人话
func TestLocalRulesSyncErrors(t *testing.T) {
	a, dir := newLocalRulesApp(t)
	ctx := context.Background()
	mustSave(t, a, "openai.com", localrules.MatchSuffix, localrules.ActionProxy, "AI", false)
	cases := []struct{ reply, code, want string }{
		{`{"success":false,"error":"登录主控后才能同步"}`, "1", "登录主控后才能同步"},
		{`{"success":false,"error":"当前在用的不是登录的这台主控的订阅"}`, "1", "当前在用的不是登录的这台主控的订阅"},
		{`{"success":false,"error":"这台主控还不支持同步本地规则，请先更新主控","http_status":404}`, "1", "这台主控还不支持同步本地规则，请先更新主控"},
		{`{"success":false,"error":"unknown command \"local-rules\""}`, "1", "内核版本太旧，更新后才能同步"},
		{`{"success":false,"error":"套餐覆写没有开给这个账号","subscription":{"ok":false,"reason":"套餐覆写没有开给这个账号"},"synced":[]}`, "0", "套餐覆写没有开给这个账号"},
		{`{"success":false,"subscription":{"ok":false,"reason":"找不到这份订阅"}}`, "0", "找不到这份订阅"},
		{`{"success":false}`, "0", "主控拒绝了这次请求"},
		{`[]`, "0", "主控应答无法解析"},
	}
	for _, c := range cases {
		fakeReply(t, dir, "preview", c.reply, c.code)
		if _, err := a.PreviewLocalRules(ctx, ""); err == nil || err.Error() != c.want {
			t.Errorf("%s → %v，应当是 %s", c.reply, err, c.want)
		}
	}
	// sync 失败：同步状态不动
	fakeReply(t, dir, "preview", `{"success":true,"subscription":{"ok":true},"counts":{"add":1}}`, "0")
	pre, err := a.PreviewLocalRules(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	fakeReply(t, dir, "sync", `{"success":false,"error":"写入失败","synced":[]}`, "0")
	if _, err := a.SyncLocalRules(ctx, "", pre.Digest); err == nil || err.Error() != "写入失败" {
		t.Fatalf("%v", err)
	}
	if v := a.LocalRulesView(); v.Sync.Unsynced != 1 {
		t.Fatalf("%+v", v.Sync)
	}
	if err := a.RemoveRemoteLocalRule(ctx, localrules.Rule{Match: "domain", Value: "a.example"}); err == nil || err.Error() != "写入失败" {
		t.Fatalf("%v", err)
	}
	// 订阅没带订阅键：不传 --sub-key，由内核说原因
	idx := filepath.Join(dir, "profiles", "index.json")
	data, _ := os.ReadFile(idx)
	_ = os.WriteFile(idx, []byte(strings.Replace(string(data), `"sub_key":"pkg:27",`, "", 1)), 0o600)
	b, err := New("test", dir, filepath.Join(dir, "meowx-core"), "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	fakeReply(t, dir, "preview", `{"success":false,"error":"这份订阅没有带订阅标识：刷新一次订阅再试；仍然没有说明主控版本太旧"}`, "1")
	if _, err := b.PreviewLocalRules(ctx, ""); err == nil || !strings.HasPrefix(err.Error(), "这份订阅没有带订阅标识") {
		t.Fatalf("%v", err)
	}
	if got := fakeRead(t, dir, "args-preview"); strings.Contains(got, "--sub-key") || !strings.Contains(got, "--sub-url\nhttps://sub.panel.example/x/abc\n") {
		t.Fatalf("%q", got)
	}
}
