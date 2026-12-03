package localrules

import (
	"encoding/json"
	"strings"
)

// 本地规则同步到主控（规格 §3）：只上传、用户手动点、先预览再确认。请求经 `meowx-core panel local-rules preview|sync`
// 发出去（内核只替外壳转发），这里是请求体、应答里控制服务要看的字段、本机的同步状态。

const (
	OnMissingSkip = "skip" // 指定的组在主控那份里没有：跳过这条（缺省）
	OnMissingMain = "main" // 改走主代理组
)

// Payload：preview / sync 共用的请求体（订阅键由内核的 --sub-key 给，不写在这里）。remove 只带身份。
func Payload(rules, remove []Rule, onMissing string) map[string]any {
	if onMissing != OnMissingMain {
		onMissing = OnMissingSkip
	}
	if rules == nil {
		rules = []Rule{}
	}
	identities := make([]map[string]string, 0, len(remove))
	for _, r := range remove {
		identities = append(identities, map[string]string{"match": r.Match, "value": r.Value})
	}
	return map[string]any{"rules": rules, "remove": identities, "on_missing": onMissing}
}

// Reply：preview / sync 的应答里控制服务用得到的部分（整份应答原样交给网页；逐条结果、组名这些由网页直接读）。
// 缺的字段按零值算，不认识的忽略。
type Reply struct {
	Success      bool   `json:"success"`
	Error        string `json:"error"`
	Subscription struct {
		OK     bool   `json:"ok"`
		Name   string `json:"name"`
		Reason string `json:"reason"`
	} `json:"subscription"`
	Template struct {
		Write    bool   `json:"write"`
		Filename string `json:"filename"`
		Reason   string `json:"reason"`
		Skipped  int    `json:"skipped"` // 进了订阅但没进模板的条数（模板里没有那个组）
	} `json:"template"`
	// 这份订阅在主控上没有地方单独存规则（没绑套餐的管理员订阅 pkg:0），这次只写模板：
	// Subscription.OK 为假但整次能同步，counts / synced 说的都是模板那一半
	TemplateOnly bool `json:"template_only"`
	Counts       struct {
		Add         int `json:"add"`
		Update      int `json:"update"`
		Unchanged   int `json:"unchanged"`
		Skip        int `json:"skip"`
		Remove      int `json:"remove"`
		RemoteTotal int `json:"remote_total"`
	} `json:"counts"`
	// sync 才有：这次生效的条目
	Synced []struct {
		Match string `json:"match"`
		Value string `json:"value"`
	} `json:"synced"`
}

// ParseReply：不是 JSON 对象返回 false
func ParseReply(data []byte) (Reply, bool) {
	var r Reply
	if !strings.HasPrefix(strings.TrimSpace(string(data)), "{") || json.Unmarshal(data, &r) != nil {
		return Reply{}, false
	}
	return r, true
}

// CanWrite 这次有地方可写：订阅写得了，或者只写模板且模板写得了
func (r Reply) CanWrite() bool {
	return r.Subscription.OK || (r.TemplateOnly && r.Template.Write)
}

// Changes 这次会让主控上的内容变的条数
func (r Reply) Changes() int { return r.Counts.Add + r.Counts.Update + r.Counts.Remove }

// CanSync 确认按钮能不能点：有地方可写、且有改动
func (r Reply) CanSync() bool { return r.CanWrite() && r.Changes() > 0 }

// SyncedIDs：synced 里的条目 → 本机的规则 ID
func (r Reply) SyncedIDs() []string {
	ids := make([]string, 0, len(r.Synced))
	for _, s := range r.Synced {
		ids = append(ids, Rule{Match: s.Match, Value: s.Value}.ID())
	}
	return ids
}

// SyncState 本机记的同步状态：哪份订阅（Scope = 主控主机|订阅键）、每条规则上次同步成功时的去向指纹。
// 「已同步」= 还是那份订阅、且这条规则现在的（去向, 组）与记下的一样；换了订阅 / 改了去向就变回「未同步」。
type SyncState struct {
	Scope   string            `json:"scope"`
	Entries map[string]string `json:"entries"`
}

// Scope：主控主机或订阅键缺一个就是空（= 认不出是哪份订阅，全部算未同步）
func Scope(panelHost, subKey string) string {
	if panelHost == "" || subKey == "" {
		return ""
	}
	return strings.ToLower(panelHost) + "|" + subKey
}

func (s SyncState) IsSynced(rule Rule, scope string) bool {
	if scope == "" || scope != s.Scope {
		return false
	}
	sig, ok := s.Entries[rule.ID()]
	return ok && sig == rule.Signature()
}

func (s SyncState) Unsynced(rules []Rule, scope string) int {
	n := 0
	for _, r := range rules {
		if !s.IsSynced(r, scope) {
			n++
		}
	}
	return n
}

// Marking 同步成功：synced 里的 ID 按 rules 现在的去向记下。换了订阅时先清空旧的；本机已经没有的规则不留记录。
func (s SyncState) Marking(synced []string, rules []Rule, scope string) SyncState {
	next := SyncState{Scope: scope, Entries: map[string]string{}}
	byID := make(map[string]Rule, len(rules))
	for _, r := range rules {
		if _, dup := byID[r.ID()]; !dup {
			byID[r.ID()] = r
		}
	}
	if scope == s.Scope {
		for id, sig := range s.Entries {
			if _, ok := byID[id]; ok {
				next.Entries[id] = sig
			}
		}
	}
	for _, id := range synced {
		if r, ok := byID[id]; ok {
			next.Entries[id] = r.Signature()
		}
	}
	return next
}

// Removing 本机删掉了一条规则：不再记它的同步状态
func (s SyncState) Removing(id string) SyncState {
	next := SyncState{Scope: s.Scope, Entries: make(map[string]string, len(s.Entries))}
	for k, v := range s.Entries {
		if k != id {
			next.Entries[k] = v
		}
	}
	return next
}
