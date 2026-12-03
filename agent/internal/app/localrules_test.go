package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
	"github.com/mmwx-group/meowx-fnos/agent/internal/store"
)

// 假内核：`panel local-rules <cmd> …` 的参数与标准输入记到 args-<cmd> / stdin-<cmd>，按 reply-<cmd> / code-<cmd> 应答；
// 当成内核进程起（-d …）时只是挂着，外部控制由测试里的 httptest 服务扮演；试读配置（… -t）按 reply-test / code-test 应答
const fakeLocalRulesCore = `#!/bin/sh
dir="$(dirname "$0")"
case " $* " in *" -t "*)
  [ -f "$dir/reply-test" ] && cat "$dir/reply-test"
  exit "$(cat "$dir/code-test" 2>/dev/null || echo 0)";;
esac
[ "$1" = "-d" ] && exec sleep 300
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
	// 换成别家机场的订阅：组跟着变，指定的组不在了；不能同步，写原因，不数未同步
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p2"; return nil })
	v = a.LocalRulesView()
	if v.MainGroup != "机场" || v.Sync.Name != "airport.example" || v.Rules[0].Target != "机场" {
		t.Fatalf("%+v", v)
	}
	if v.Sync.Available || v.Sync.Reason != "当前在用的不是登录的这台主控的订阅" || v.Sync.Unsynced != 0 {
		t.Fatalf("%+v", v.Sync)
	}
	// 没有在用的订阅：不能同步，写原因；预览也不去调内核
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = ""; return nil })
	v = a.LocalRulesView()
	if v.Sync.Available || v.Sync.Reason != "当前没有在用的订阅" || v.MainGroup != "" || v.Rules[0].Inactive != "当前订阅没有代理组，暂不生效" {
		t.Fatalf("%+v", v)
	}
	if _, err := a.PreviewLocalRules(ctx, ""); err == nil || err.Error() != "当前没有在用的订阅" {
		t.Fatalf("%v", err)
	}
}

// 同步可用性：不用等预览时由内核说。原因的说法与先后同 MeowX 客户端；「是不是这台主控的」同内核的判法
func TestSyncAvailability(t *testing.T) {
	panel := store.PanelHosts{Base: "https://Panel.Example:8443", SubBase: "https://sub.panel.example"}
	const (
		notLoggedIn = "登录主控后才能同步"
		noProfile   = "当前没有在用的订阅"
		notMine     = "当前在用的不是登录的这台主控的订阅"
		noSubKey    = "这份订阅没有带订阅标识：刷新一次订阅再试；仍然没有说明主控版本太旧"
	)
	cases := []struct {
		name   string
		panel  store.PanelHosts
		p      store.Profile
		active bool
		scope  string
		reason string
	}{
		{"主控地址上的订阅", panel, store.Profile{URL: "https://panel.example/x/abc", SubKey: "pkg:27"}, true, "panel.example|pkg:27", ""},
		{"订阅域名上的订阅", panel, store.Profile{URL: "https://SUB.panel.example/x/abc", SubKey: "file:a.yaml"}, true, "panel.example|file:a.yaml", ""},
		{"订阅挂在别的域名、实时通道地址是主控", panel, store.Profile{URL: "https://cdn.example.net/x/abc", RealtimeURL: "https://panel.example", SubKey: "pkg:1"}, true, "panel.example|pkg:1", ""},
		{"没登录", store.PanelHosts{}, store.Profile{URL: "https://panel.example/x/abc", SubKey: "pkg:27"}, true, "", notLoggedIn},
		{"没登录也没订阅", store.PanelHosts{}, store.Profile{}, false, "", notLoggedIn},
		{"没有在用的订阅", panel, store.Profile{}, false, "", noProfile},
		{"上传的本地文件", panel, store.Profile{Name: "local"}, true, "", noProfile},
		{"别家机场", panel, store.Profile{URL: "https://airport.example/sub?token=x"}, true, "", notMine},
		{"别的妙妙屋X主控（有订阅键但不是这台）", panel, store.Profile{URL: "https://other.example/x/abc", RealtimeURL: "https://other.example", SubKey: "pkg:27"}, true, "", notMine},
		{"从账户导入但主机名对不上（内核也会拒）", panel, store.Profile{URL: "https://old-sub.example/x/abc", FromPanel: true, SubKey: "pkg:27"}, true, "", notMine},
		{"旧主控：没带订阅键", panel, store.Profile{URL: "https://panel.example/api/clash/subscribe?token=x"}, true, "", noSubKey},
		{"地址认不出主机名：不拦，留给内核", panel, store.Profile{URL: "not a url", SubKey: "pkg:3"}, true, "panel.example|pkg:3", ""},
	}
	for _, c := range cases {
		scope, reason := syncAvailability(c.panel, c.p, c.active)
		if scope != c.scope || reason != c.reason {
			t.Errorf("%s：scope=%q reason=%q，应当是 %q %q", c.name, scope, reason, c.scope, c.reason)
		}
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
	// 换成别家机场的订阅：不能同步，每条都不算已同步；换回来还认
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p2"; return nil })
	if v := a.LocalRulesView(); v.Sync.Available || v.Sync.Unsynced != 0 || v.Rules[2].Synced {
		t.Fatalf("%+v", v)
	}
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = "p1"; return nil })
	if v := a.LocalRulesView(); v.Sync.Unsynced != 2 || !v.Rules[2].Synced {
		t.Fatalf("%+v", v.Sync)
	}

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
	// 订阅没带订阅键（旧主控）：直接说原因，不去调内核
	idx := filepath.Join(dir, "profiles", "index.json")
	data, _ := os.ReadFile(idx)
	_ = os.WriteFile(idx, []byte(strings.Replace(string(data), `"sub_key":"pkg:27",`, "", 1)), 0o600)
	b, err := New("test", dir, filepath.Join(dir, "meowx-core"), "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "args-preview"))
	if _, err := b.PreviewLocalRules(ctx, ""); err == nil || !strings.HasPrefix(err.Error(), "这份订阅没有带订阅标识") {
		t.Fatalf("%v", err)
	}
	if v := b.LocalRulesView(); v.Sync.Available || !strings.HasPrefix(v.Sync.Reason, "这份订阅没有带订阅标识") {
		t.Fatalf("%+v", v.Sync)
	}
	if _, err := os.Stat(filepath.Join(dir, "args-preview")); err == nil {
		t.Fatal("判断得出不能同步时不该调内核")
	}
	// 判断不了的（两个地址都认不出主机名）：照常调内核，原因用它说的原文
	_ = os.WriteFile(idx, []byte(`[{"id":"p1","name":"Pro","url":"not a url","sub_key":"pkg:27"}]`), 0o600)
	c, err := New("test", dir, filepath.Join(dir, "meowx-core"), "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	fakeReply(t, dir, "preview", `{"success":false,"error":"当前在用的不是登录的这台主控的订阅"}`, "1")
	if _, err := c.PreviewLocalRules(ctx, ""); err == nil || err.Error() != "当前在用的不是登录的这台主控的订阅" {
		t.Fatalf("%v", err)
	}
	if got := fakeRead(t, dir, "args-preview"); !strings.Contains(got, "--sub-key\npkg:27\n--sub-url\nnot a url\n") {
		t.Fatalf("%q", got)
	}
}

// 假的内核外部控制：GET /version 回 200；PUT /configs 记下 payload，reject 非空时回 400 + 这句原因
type fakeController struct {
	mu       sync.Mutex
	payloads []string
	reject   string
}

func (f *fakeController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut && r.URL.Path == "/configs" {
		var body struct {
			Payload string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.payloads = append(f.payloads, body.Payload)
		reject := f.reject
		f.mu.Unlock()
		if reject != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": reject})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (f *fakeController) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.payloads)
}

func (f *fakeController) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.payloads) == 0 {
		return ""
	}
	return f.payloads[len(f.payloads)-1]
}

// 改本地规则 = 热重载：内核在跑时把新配置交给它（不重启进程），它换上了才落盘；规则行没变不打扰内核；
// 内核不认新配置时原因原样交回、磁盘上的运行配置不换、内核照旧在跑；内核没开只存设置
func TestLocalRulesHotReload(t *testing.T) {
	a, _ := newLocalRulesApp(t)
	ctx := context.Background()
	ctl := &fakeController{}
	srv := httptest.NewServer(ctl)
	defer srv.Close()
	a.Core.API = strings.TrimPrefix(srv.URL, "http://")
	configPath := a.Core.Paths.ConfigPath()
	readConfig := func() string {
		data, _ := os.ReadFile(configPath)
		return string(data)
	}

	// 开关关着：只存设置，不找内核、不写运行配置
	mustSave(t, a, "early.example", localrules.MatchDomain, localrules.ActionDirect, "", false)
	if ctl.count() != 0 || readConfig() != "" {
		t.Fatalf("开关关着时只存设置：%d 次 %q", ctl.count(), readConfig())
	}
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Enabled = true; return nil })

	// 把假内核起起来（进程只是挂着，外部控制是上面的 httptest）
	if err := a.Core.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Core.Stop()
	startedAt := a.Core.Status().StartedAt

	mustSave(t, a, "openai.com", localrules.MatchSuffix, localrules.ActionProxy, "AI", false)
	if ctl.count() != 1 || !strings.Contains(ctl.last(), "DOMAIN-SUFFIX,openai.com,AI") || !strings.Contains(ctl.last(), "DOMAIN,early.example,DIRECT") {
		t.Fatalf("应当把带新规则的整份配置交给内核：%d 次\n%s", ctl.count(), ctl.last())
	}
	if readConfig() != ctl.last() {
		t.Fatal("内核换上之后，磁盘上的运行配置应当就是交给它的那份")
	}

	// 规则行没变（指定的组不在当前订阅，暂不生效）：不打扰内核
	mustSave(t, a, "abema.tv", localrules.MatchSuffix, localrules.ActionProxy, "日本", false)
	if ctl.count() != 1 {
		t.Fatalf("规则行没变不该热重载：%d 次", ctl.count())
	}

	// 内核不认：原因原样交回，设置里留着，磁盘上的运行配置不换
	good := readConfig()
	ctl.mu.Lock()
	ctl.reject = "rules[0] [DOMAIN,bad.example,DIRECT] error: 内核说的原因"
	ctl.mu.Unlock()
	applyErr, err := a.SaveLocalRule(ctx, "bad.example", localrules.MatchDomain, localrules.ActionDirect, "", "", false)
	if err != nil || applyErr == nil || applyErr.Error() != "rules[0] [DOMAIN,bad.example,DIRECT] error: 内核说的原因" {
		t.Fatalf("%v %v", applyErr, err)
	}
	if ctl.count() != 2 || readConfig() != good {
		t.Fatal("内核不认时磁盘上的运行配置不该换")
	}
	if _, ok := localrules.Find(a.Settings.Get().LocalRules, "domain:bad.example"); !ok {
		t.Fatal("规则应当已经存进设置")
	}
	if a.LastError() != "" {
		t.Fatalf("热重载失败不算内核出错：%q", a.LastError())
	}

	// 删除同样走热重载；全程是同一个内核进程（没有重启过）
	ctl.mu.Lock()
	ctl.reject = ""
	ctl.mu.Unlock()
	if _, applyErr, err := a.DeleteLocalRule(ctx, "domain:bad.example"); err != nil || applyErr != nil {
		t.Fatalf("%v %v", applyErr, err)
	}
	if _, applyErr, err := a.DeleteLocalRule(ctx, "suffix:openai.com"); err != nil || applyErr != nil {
		t.Fatalf("%v %v", applyErr, err)
	}
	if ctl.count() != 4 || strings.Contains(readConfig(), "openai.com") || !strings.Contains(readConfig(), "DOMAIN,early.example,DIRECT") {
		t.Fatalf("删除后的运行配置不对（%d 次）：\n%s", ctl.count(), readConfig())
	}
	if st := a.Core.Status(); !st.Running || st.StartedAt != startedAt || st.Restarts != 0 {
		t.Fatalf("内核不该被重启：%+v", st)
	}

}

// 开关开着但内核这会儿没在跑（崩了、监管在退避等重启）时改规则：新的运行配置要写盘——内核下次起来读的就是它；
// 不能去找内核的控制接口，也不能在这里把内核拉起来。写盘前照「检查配置」的设置让内核试读，没通过不换。开关关着仍然只存设置
func TestLocalRulesWhileCoreDown(t *testing.T) {
	a, dir := newLocalRulesApp(t)
	ctx := context.Background()
	ctl := &fakeController{}
	srv := httptest.NewServer(ctl)
	defer srv.Close()
	a.Core.API = strings.TrimPrefix(srv.URL, "http://")
	configPath := a.Core.Paths.ConfigPath()
	readConfig := func() string {
		data, _ := os.ReadFile(configPath)
		return string(data)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	down := func(what string) {
		t.Helper()
		if ctl.count() != 0 {
			t.Fatalf("%s：内核没在跑，不该找它的控制接口", what)
		}
		if st := a.Core.Status(); st.Running {
			t.Fatalf("%s：不该把内核拉起来：%+v", what, st)
		}
	}

	// 开关关着：只存设置
	mustSave(t, a, "off.example", localrules.MatchDomain, localrules.ActionDirect, "", false)
	if readConfig() != "" {
		t.Fatal("开关关着时不该写运行配置")
	}
	down("开关关着")

	// 开关开着、内核没在跑：落盘的运行配置里有新规则（连同之前存下的）
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Enabled = true; return nil })
	mustSave(t, a, "openai.com", localrules.MatchSuffix, localrules.ActionProxy, "AI", false)
	cfg := readConfig()
	if !strings.Contains(cfg, "DOMAIN-SUFFIX,openai.com,AI") || !strings.Contains(cfg, "DOMAIN,off.example,DIRECT") || !strings.Contains(cfg, "MATCH,节点选择") {
		t.Fatalf("落盘的运行配置里应当有新规则：\n%s", cfg)
	}
	if strings.Index(cfg, "DOMAIN-SUFFIX,openai.com,AI") > strings.Index(cfg, "MATCH,节点选择") {
		t.Fatal("本地规则应当排在订阅规则之前")
	}
	down("改规则")

	// 规则行没变（指定的组不在当前订阅）：不重写
	_ = os.WriteFile(configPath, []byte("sentinel"), 0o600)
	mustSave(t, a, "abema.tv", localrules.MatchSuffix, localrules.ActionProxy, "日本", false)
	if readConfig() != "sentinel" {
		t.Fatal("规则行没变不该重写运行配置")
	}

	// 内核试读没通过：原因交回、运行配置不换，规则留在设置里
	write("reply-test", `time="2026-12-02T00:00:00Z" level=fatal msg="Parse config error: 试读说的原因"`+"\n")
	write("code-test", "1")
	applyErr, err := a.SaveLocalRule(ctx, "bad.example", localrules.MatchDomain, localrules.ActionDirect, "", "", false)
	if err != nil || applyErr == nil || !strings.Contains(applyErr.Error(), "试读说的原因") {
		t.Fatalf("%v %v", applyErr, err)
	}
	if readConfig() != "sentinel" {
		t.Fatal("试读没通过时不该换运行配置")
	}
	if _, ok := localrules.Find(a.Settings.Get().LocalRules, "domain:bad.example"); !ok {
		t.Fatal("规则应当已经存进设置")
	}

	// 关掉「检查配置」：不试读，直接写盘（同 Apply）；删除同样写盘
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.TestProfile = false; return nil })
	if _, applyErr, err := a.DeleteLocalRule(ctx, "suffix:openai.com"); err != nil || applyErr != nil {
		t.Fatalf("%v %v", applyErr, err)
	}
	cfg = readConfig()
	if strings.Contains(cfg, "openai.com") || !strings.Contains(cfg, "DOMAIN,bad.example,DIRECT") {
		t.Fatalf("删除后的运行配置不对：\n%s", cfg)
	}
	down("删除")

	// 没选订阅：生成不出运行配置，只存设置
	_, _ = a.Settings.Update(func(cur *store.Settings) error { cur.Profile = ""; return nil })
	_ = os.WriteFile(configPath, []byte("sentinel"), 0o600)
	mustSave(t, a, "noprofile.example", localrules.MatchDomain, localrules.ActionReject, "", false)
	if readConfig() != "sentinel" {
		t.Fatal("没选订阅时不该写运行配置")
	}
}
