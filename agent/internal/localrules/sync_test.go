package localrules

import (
	"encoding/json"
	"reflect"
	"testing"
)

// 请求体：规则按线上格式（group 只在有值时带），remove 只带身份，on_missing 缺省 skip
func TestPayload(t *testing.T) {
	rules := []Rule{
		{Match: MatchSuffix, Value: "openai.com", Action: ActionProxy, Group: "🤖 AI <x>"},
		{Match: MatchIP, Value: "203.0.113.8", Action: ActionDirect},
	}
	data, err := json.Marshal(Payload(rules, []Rule{{Match: MatchDomain, Value: "a.example", Action: ActionReject}}, OnMissingMain))
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	_ = json.Unmarshal(data, &got)
	_ = json.Unmarshal([]byte(`{"rules":[{"match":"suffix","value":"openai.com","action":"proxy","group":"🤖 AI <x>"},
		{"match":"ip","value":"203.0.113.8","action":"direct"}],"remove":[{"match":"domain","value":"a.example"}],"on_missing":"main"}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s", data)
	}
	// 只带 remove 的同步：rules 是空数组不是 null
	data, _ = json.Marshal(Payload(nil, rules[:1], "whatever"))
	if string(data) != `{"on_missing":"skip","remove":[{"match":"suffix","value":"openai.com"}],"rules":[]}` {
		t.Fatalf("%s", data)
	}
}

// 主控处理器真的回出来的应答原文（主控仓库 local_rules_test.go 跑出来的，同客户端 LocalRulesTests.parsesRealPanelReplies）
const (
	replyAdminSync    = `{"success":true,"subscription":{"ok":true,"name":"A","reason":""},"template":{"write":true,"filename":"base.yaml","reason":""},"main_group":"节点选择","groups":["节点选择","AI"],"rules":[{"match":"suffix","value":"openai.com","status":"ok","target":"AI","line":"DOMAIN-SUFFIX,openai.com,AI"},{"match":"domain","value":"a.example","status":"ok","target":"节点选择","line":"DOMAIN,a.example,节点选择"}],"counts":{"add":2,"update":0,"unchanged":0,"skip":0,"remove":0,"remote_total":2},"synced":[{"match":"suffix","value":"openai.com"},{"match":"domain","value":"a.example"}]}`
	replyMissing      = `{"success":true,"subscription":{"ok":true,"name":"A","reason":""},"template":{"write":false,"filename":"","reason":""},"main_group":"节点选择","groups":["节点选择","AI"],"rules":[{"match":"suffix","value":"jp.example","status":"missing_group","group":"🇯🇵 日本"},{"match":"domain","value":"ai.example","status":"ok","target":"AI","line":"DOMAIN,ai.example,AI"}],"counts":{"add":1,"update":0,"unchanged":0,"skip":1,"remove":0,"remote_total":1},"synced":[{"match":"domain","value":"ai.example"}]}`
	replyTemplateOnly = `{"success":true,"subscription":{"ok":false,"name":"全部节点","reason":"这份订阅没有绑定套餐,规则只写进它用的模板"},"template":{"write":true,"filename":"base.yaml","reason":""},"main_group":"节点选择","groups":["节点选择","AI"],"rules":[{"match":"suffix","value":"openai.com","status":"ok","target":"AI","line":"DOMAIN-SUFFIX,openai.com,AI"},{"match":"domain","value":"a.example","status":"ok","target":"DIRECT","line":"DOMAIN,a.example,DIRECT"},{"match":"domain","value":"b.example","status":"missing_group","group":"没有这个组"}],"counts":{"add":2,"update":0,"unchanged":0,"skip":1,"remove":0,"remote_total":2},"template_only":true}`
)

func TestParseReply(t *testing.T) {
	admin, ok := ParseReply([]byte(replyAdminSync))
	if !ok || !admin.Success || !admin.Subscription.OK || !admin.Template.Write || !admin.CanWrite() || admin.TemplateOnly {
		t.Fatalf("%+v", admin)
	}
	if admin.Subscription.Name != "A" || admin.Template.Filename != "base.yaml" || admin.Counts.Add != 2 || admin.Counts.RemoteTotal != 2 || !admin.CanSync() {
		t.Fatalf("%+v", admin)
	}
	if !reflect.DeepEqual(admin.SyncedIDs(), []string{"suffix:openai.com", "domain:a.example"}) {
		t.Fatalf("%v", admin.SyncedIDs())
	}

	missing, _ := ParseReply([]byte(replyMissing))
	if missing.Template.Write || missing.Counts.Skip != 1 || !reflect.DeepEqual(missing.SyncedIDs(), []string{"domain:ai.example"}) {
		t.Fatalf("%+v", missing)
	}

	// 只写模板（没绑套餐的管理员订阅）：订阅那一半不写，但整次能同步
	only, _ := ParseReply([]byte(replyTemplateOnly))
	if !only.TemplateOnly || only.Subscription.OK || !only.CanWrite() || only.Changes() != 2 || !only.CanSync() || only.Subscription.Name != "全部节点" {
		t.Fatalf("%+v", only)
	}

	// 订阅写不了、也不是只写模板：不能同步
	denied, _ := ParseReply([]byte(`{"success":true,"subscription":{"ok":false,"name":"Pro","reason":"套餐覆写没有开给这个账号"},"template":{"write":true,"filename":"x.yaml"},"counts":{"add":3}}`))
	if denied.CanWrite() || denied.CanSync() || denied.Subscription.Reason != "套餐覆写没有开给这个账号" {
		t.Fatalf("%+v", denied)
	}
	// 只写模板但模板写不了
	if r, _ := ParseReply([]byte(`{"success":true,"template_only":true,"template":{"write":false,"reason":"模板不是 Clash YAML"},"counts":{"add":1}}`)); r.CanWrite() {
		t.Fatalf("%+v", r)
	}
	// 能写但没有改动：确认按钮不能点
	if r, _ := ParseReply([]byte(`{"success":true,"subscription":{"ok":true},"counts":{"unchanged":4,"skip":1,"remote_total":4}}`)); !r.CanWrite() || r.CanSync() {
		t.Fatalf("%+v", r)
	}
	// 只删：算改动
	if r, _ := ParseReply([]byte(`{"success":true,"subscription":{"ok":true},"counts":{"remove":1},"template":{"write":true,"skipped":2}}`)); !r.CanSync() || r.Template.Skipped != 2 {
		t.Fatalf("%+v", r)
	}
	// 出错应答、不是对象
	failed, ok := ParseReply([]byte(`{"success":false,"error":"写入失败","synced":[]}`))
	if !ok || failed.Success || failed.Error != "写入失败" || failed.CanWrite() {
		t.Fatalf("%+v", failed)
	}
	for _, bad := range []string{"[]", "null", "", "not json", `"x"`} {
		if _, ok := ParseReply([]byte(bad)); ok {
			t.Errorf("ParseReply(%q) 应当不认", bad)
		}
	}
}

// 同步状态：按「主控主机|订阅键」分；改了去向 / 组、换了订阅就变回未同步
func TestSyncState(t *testing.T) {
	ai := Rule{Match: MatchSuffix, Value: "openai.com", Action: ActionProxy, Group: "AI"}
	direct := Rule{Match: MatchDomain, Value: "a.example", Action: ActionDirect}
	extra := Rule{Match: MatchIP, Value: "1.2.3.4", Action: ActionReject}
	rules := []Rule{ai, direct, extra}
	scope := Scope("Panel.Example", "pkg:27")
	if scope != "panel.example|pkg:27" || Scope("", "pkg:27") != "" || Scope("panel.example", "") != "" {
		t.Fatalf("scope %q", scope)
	}

	var st SyncState // 没同步过（文件没有）
	if st.IsSynced(ai, scope) || st.Unsynced(rules, scope) != 3 {
		t.Fatal("空状态应当都没同步")
	}
	st = st.Marking([]string{ai.ID(), direct.ID(), "domain:gone.example"}, rules, scope)
	if !st.IsSynced(ai, scope) || !st.IsSynced(direct, scope) || st.IsSynced(extra, scope) || st.Unsynced(rules, scope) != 1 {
		t.Fatalf("%+v", st)
	}
	if _, kept := st.Entries["domain:gone.example"]; kept {
		t.Fatal("本机没有的规则不留记录")
	}
	// 改了组 / 改了动作 = 未同步；改回来又算已同步
	if st.IsSynced(Rule{Match: ai.Match, Value: ai.Value, Action: ActionProxy, Group: "别的组"}, scope) ||
		st.IsSynced(Rule{Match: ai.Match, Value: ai.Value, Action: ActionProxy}, scope) ||
		st.IsSynced(Rule{Match: ai.Match, Value: ai.Value, Action: ActionDirect}, scope) {
		t.Fatal("去向变了应当算未同步")
	}
	// 换了订阅 / 没登录（认不出是哪份）：都算未同步
	if st.IsSynced(ai, Scope("panel.example", "pkg:28")) || st.IsSynced(ai, Scope("other.example", "pkg:27")) || st.IsSynced(ai, "") {
		t.Fatal("换了订阅应当算未同步")
	}
	// 同一份订阅再同步：以前的记录留着（这次只生效了一条）
	st2 := st.Marking([]string{extra.ID()}, rules, scope)
	if st2.Unsynced(rules, scope) != 0 {
		t.Fatalf("%+v", st2)
	}
	// 同步到另一份订阅：旧的清空
	other := Scope("panel.example", "file:b.yaml")
	st3 := st2.Marking([]string{direct.ID()}, rules, other)
	if st3.Scope != other || len(st3.Entries) != 1 || !st3.IsSynced(direct, other) || st3.IsSynced(ai, other) {
		t.Fatalf("%+v", st3)
	}
	// 删掉一条
	st4 := st2.Removing(ai.ID())
	if st4.IsSynced(ai, scope) || !st4.IsSynced(direct, scope) || !st2.IsSynced(ai, scope) {
		t.Fatalf("%+v", st4)
	}
	// 存盘的样子
	data, _ := json.Marshal(st3)
	if string(data) != `{"scope":"panel.example|file:b.yaml","entries":{"domain:a.example":"direct|"}}` {
		t.Fatalf("%s", data)
	}
}
