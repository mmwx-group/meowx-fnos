package app

// 本地规则（规格 miaomiaowuC/Design/local-rules.md）：连接页「选去向」与「本地规则」页写的规则存在 settings.json 的 local_rules，
// 生成运行配置时排在 po0 直连之后、混入设置的自定义规则之前（runcfg）；改了且内核在跑就让它热重载（不重启进程，已有连接不断），
// 开关开着但内核这会儿没在跑就只把新的运行配置写盘。
// 同步到主控经 `meowx-core panel local-rules preview|sync`（内核只转发），同步状态存 /data/local-rules-sync.json。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/mmwx-group/meowx-fnos/agent/internal/core"
	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
	"github.com/mmwx-group/meowx-fnos/agent/internal/runcfg"
	"github.com/mmwx-group/meowx-fnos/agent/internal/store"
)

// LocalRuleItem：一条规则 + 界面要的（规则文本、落到哪个目标、不生效的原因、同步了没有）
type LocalRuleItem struct {
	localrules.Rule
	Text     string `json:"text"`               // DOMAIN-SUFFIX,example.com
	Target   string `json:"target,omitempty"`   // 实际的规则目标（DIRECT / REJECT / 组名）；不生效时没有
	Inactive string `json:"inactive,omitempty"` // 不生效的原因
	Synced   bool   `json:"synced"`
}

// LocalRulesSyncInfo：能不能同步到主控、写进哪份订阅
type LocalRulesSyncInfo struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"` // 不能同步的原因（没登录主控、没有在用的订阅、不是这台主控的订阅、订阅没带订阅键）
	Name      string `json:"name,omitempty"`   // 当前订阅的名字
	Unsynced  int    `json:"unsynced"`         // 能同步时才数
}

// LocalRulesView：GET /api/local-rules
type LocalRulesView struct {
	Rules     []LocalRuleItem    `json:"rules"`
	MainGroup string             `json:"main_group"` // 「跟随主代理组」现在走的组；没有代理组时为空
	Groups    []string           `json:"groups"`     // 可以指定的代理组（订阅里的顺序，不含隐藏的与 GLOBAL）
	Max       int                `json:"max"`
	Sync      LocalRulesSyncInfo `json:"sync"`
}

// localRuleGroups：当前订阅 + 设置合成之后的代理组；没有在用的订阅（或读不出来）时是空的
func (a *App) localRuleGroups(s store.Settings) localrules.Groups {
	if s.Profile == "" {
		return localrules.Groups{}
	}
	profile, err := os.ReadFile(a.Profiles.Path(s.Profile))
	if err != nil {
		return localrules.Groups{}
	}
	groups, _ := runcfg.LocalRuleGroups(profile, runcfg.Inputs{Settings: s, MeshDirect: a.Mesh.DirectOn()})
	return groups
}

// localRulesTarget：同步写进哪份订阅（当前在用的那份）。reason 非空 = 现在不能同步，是给用户看的原因；
// scope 认「还是不是那份订阅」（主控主机|订阅键），不能同步时为空
func (a *App) localRulesTarget(s store.Settings) (p store.Profile, scope, reason string) {
	p, ok := a.Profiles.Get(s.Profile)
	scope, reason = syncAvailability(a.panelHosts(), p, s.Profile != "" && ok)
	return p, scope, reason
}

// syncAvailability：能不能把本地规则同步到主控，不用等预览时由内核说（原因的说法同 MeowX 客户端，顺序也一样）：
// 没登录主控；没有在用的订阅（或是上传的本地文件）；在用的不是登录的这台主控的订阅；订阅没带订阅键（别家机场、旧主控）。
// 「是不是这台主控的」与内核 local-rules 子命令同一个判法：订阅地址或主控给的实时通道地址的主机名等于主控地址或它的订阅域名；
// 两个地址都认不出主机名时这里不拦，留给内核判断。
func syncAvailability(panel store.PanelHosts, p store.Profile, active bool) (scope, reason string) {
	base := hostName(panel.Base)
	if base == "" {
		return "", "登录主控后才能同步"
	}
	if !active || p.URL == "" {
		return "", "当前没有在用的订阅"
	}
	known, mine := 0, false
	for _, u := range []string{p.URL, p.RealtimeURL} {
		if h := hostName(u); h != "" {
			known++
			mine = mine || h == base || h == hostName(panel.SubBase)
		}
	}
	if known > 0 && !mine {
		return "", "当前在用的不是登录的这台主控的订阅"
	}
	if p.SubKey == "" {
		return "", "这份订阅没有带订阅标识：刷新一次订阅再试；仍然没有说明主控版本太旧"
	}
	return localrules.Scope(base, p.SubKey), ""
}

// 地址里的主机名（小写、不带端口）；认不出回空
func hostName(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func (a *App) LocalRulesView() LocalRulesView {
	s := a.Settings.Get()
	groups := a.localRuleGroups(s)
	p, scope, reason := a.localRulesTarget(s)
	state := a.RuleSync.Get()
	name := p.Name
	if name == "" {
		name = hostName(p.URL) // 订阅没名字时用链接的主机名（同订阅页）
	}
	view := LocalRulesView{
		Rules: make([]LocalRuleItem, 0, len(s.LocalRules)), MainGroup: groups.Main, Groups: groups.Selectable, Max: localrules.MaxCount,
		Sync: LocalRulesSyncInfo{Available: reason == "", Reason: reason, Name: name},
	}
	if reason == "" { // 不能同步时不数「未同步」（界面也不显示每行的同步状态）
		view.Sync.Unsynced = state.Unsynced(s.LocalRules, scope)
	}
	if view.Groups == nil {
		view.Groups = []string{}
	}
	for _, r := range s.LocalRules {
		target, inactive := r.Resolve(groups)
		view.Rules = append(view.Rules, LocalRuleItem{Rule: r, Text: r.Text(), Target: target, Inactive: inactive, Synced: state.IsSynced(r, scope)})
	}
	return view
}

// SaveLocalRule 新增 / 改一条。input 是用户输入（域名、网址或 IP，这里规范化）；replacing = 编辑前那条的 ID；
// toFront = 已有的那条也挪到最前（连接页点的）。返回的 error 是输入的问题（没存）；applyErr 是「存了，但内核没换上」。
func (a *App) SaveLocalRule(ctx context.Context, input, match, action, group, replacing string, toFront bool) (applyErr, err error) {
	rule, ok := localrules.Make(input, match, action, strings.TrimSpace(group))
	if !ok {
		return nil, errors.New(localrules.InvalidInputMessage)
	}
	if replacing != "" && replacing != rule.ID() {
		// 改了域名或匹配方式：旧的那条等于在本机删掉了
		_ = a.RuleSync.Change(func(st localrules.SyncState) localrules.SyncState { return st.Removing(replacing) })
	}
	return a.changeLocalRules(ctx, func(rules []localrules.Rule) ([]localrules.Rule, error) {
		next, ok := localrules.Upsert(rules, rule, replacing, toFront)
		if !ok {
			return nil, fmt.Errorf("最多 %d 条", localrules.MaxCount)
		}
		return next, nil
	})
}

// DeleteLocalRule 删一条。wasSynced = 删掉的这条同步过（界面据此问「也从主控删掉吗」）
func (a *App) DeleteLocalRule(ctx context.Context, id string) (wasSynced bool, applyErr, err error) {
	s := a.Settings.Get()
	removed, ok := localrules.Find(s.LocalRules, id)
	if !ok {
		return false, nil, nil
	}
	_, scope, _ := a.localRulesTarget(s)
	wasSynced = a.RuleSync.Get().IsSynced(removed, scope)
	_ = a.RuleSync.Change(func(st localrules.SyncState) localrules.SyncState { return st.Removing(id) })
	applyErr, err = a.changeLocalRules(ctx, func(rules []localrules.Rule) ([]localrules.Rule, error) {
		return localrules.Remove(rules, id), nil
	})
	return wasSynced, applyErr, err
}

// changeLocalRules 改规则表、存盘；开关开着且生成出来的规则行变了，就让运行配置跟上（reloadConfig）。
// 开关关着、规则行没变（比如加了一条暂不生效的）：只存设置
func (a *App) changeLocalRules(ctx context.Context, fn func([]localrules.Rule) ([]localrules.Rule, error)) (applyErr, err error) {
	before := a.Settings.Get()
	saved, err := a.Settings.Update(func(cur *store.Settings) error {
		next, err := fn(cur.LocalRules)
		if err != nil {
			return err
		}
		cur.LocalRules = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !saved.Enabled {
		return nil, nil
	}
	groups := a.localRuleGroups(saved)
	if slices.Equal(localrules.Lines(before.LocalRules, groups), localrules.Lines(saved.LocalRules, groups)) {
		return nil, nil
	}
	return a.reloadConfig(ctx), nil
}

// reloadConfig 按当前设置重新生成运行配置并让它生效，只给本地规则用——别的设置照旧走 Apply（重启内核）。开关关着什么都不做。
//
// 内核在跑：热重载（core.Supervisor.Reload：不重启进程，监听端口 / TUN 不重建，已有连接不断）。内核先整份解析新配置，
// 不认就原样不动、把原因交回来，这时磁盘上的 config.yaml 也不换（内核日后自己重启读到的仍是能用的那份）；换上之后才落盘。
//
// 开关开着但内核这会儿没在跑（崩了、监管正在退避等重启，或上次启动没成）：只把新的运行配置写盘，内核下次起来读到的就是它。
// 不在这里启动内核——监管自己会按退避重启，这里再起一个会和它撞上。写盘之前照「检查配置」的设置让内核试读一遍（同 Apply），
// 没通过就不换。
//
// 两种情况下没换上的规则都留在设置里，下次套用时再生效。
func (a *App) reloadConfig(ctx context.Context) error {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	s := a.Settings.Get()
	if !s.Enabled || s.Profile == "" {
		return nil
	}
	profile, err := os.ReadFile(a.Profiles.Path(s.Profile))
	if err != nil {
		return fmt.Errorf("读订阅内容：%w", err)
	}
	cfg, err := a.buildConfig(profile)
	if err != nil {
		return err
	}
	running := a.Core.Status().Running
	if running {
		err = a.Core.Reload(ctx, cfg)
	} else if s.TestProfile {
		err = a.Core.Test(ctx, cfg)
	}
	if err != nil {
		a.Log.Add("agent", "本地规则没能套用（运行配置保持不变）："+err.Error())
		return err
	}
	if err := store.WriteFileAtomic(a.Core.Paths.ConfigPath(), cfg, 0o600); err != nil {
		return err
	}
	if running {
		a.Log.Add("agent", "本地规则已更新，内核已重新载入配置")
	} else {
		a.Log.Add("agent", "本地规则已更新，内核没在运行：运行配置已写好，下次启动时生效")
	}
	return nil
}

// ---------- 同步到主控 ----------

// LocalRulesPreview：preview / sync 回给网页的东西
type LocalRulesPreview struct {
	Reply    json.RawMessage `json:"reply"`     // 主控的应答原样（写到哪里、逐条结果、计数）
	CanWrite bool            `json:"can_write"` // 有地方可写：订阅写得了，或只写模板且模板写得了
	CanSync  bool            `json:"can_sync"`  // 确认按钮能不能点：有地方可写且有改动
	Digest   string          `json:"digest"`    // 这次预览的是哪一份规则；确认同步时带回来，对不上（预览之后改过）就不写
}

// localRulesCall 调 `meowx-core panel local-rules <cmd>`：请求体走标准输入，订阅键与订阅地址由这里给（内核自己取不到）。
// 主控的应答原样拿回；success 为 false、内核报错（没登录、不是这台主控的订阅、主控太旧…）都换成 error，说法用内核 / 主控的原文
func (a *App) localRulesCall(ctx context.Context, cmd string, p store.Profile, payload map[string]any) (json.RawMessage, localrules.Reply, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, localrules.Reply{}, err
	}
	args := []string{"local-rules", cmd}
	if p.SubKey != "" {
		args = append(args, "--sub-key", p.SubKey)
	}
	// 订阅地址与主控给的实时通道地址：内核拿它们核对这份订阅是不是登录的这台主控的（不同主控的订阅键会撞号）
	for _, u := range []string{p.URL, p.RealtimeURL} {
		if u != "" {
			args = append(args, "--sub-url", u)
		}
	}
	out, err := a.Core.PanelInput(ctx, body, args...)
	if err != nil {
		var pe *core.PanelError
		if errors.As(err, &pe) && strings.HasPrefix(pe.Msg, "unknown command") {
			// 随包的内核还没有这个子命令
			return nil, localrules.Reply{}, errors.New("内核版本太旧，更新后才能同步")
		}
		return nil, localrules.Reply{}, err
	}
	reply, ok := localrules.ParseReply(out)
	if !ok {
		return nil, localrules.Reply{}, errors.New("主控应答无法解析")
	}
	if !reply.Success {
		msg := reply.Error
		if msg == "" {
			msg = reply.Subscription.Reason
		}
		if msg == "" {
			msg = "主控拒绝了这次请求"
		}
		return nil, reply, errors.New(msg)
	}
	return out, reply, nil
}

func localRulesDigest(p store.Profile, payload map[string]any) string {
	body, _ := json.Marshal(payload)
	sum := sha256.Sum256(append([]byte(p.ID+"\n"+p.SubKey+"\n"), body...))
	return hex.EncodeToString(sum[:])
}

// PreviewLocalRules 向主控预览（只算不写）
func (a *App) PreviewLocalRules(ctx context.Context, onMissing string) (LocalRulesPreview, error) {
	s := a.Settings.Get()
	p, _, reason := a.localRulesTarget(s)
	if reason != "" {
		return LocalRulesPreview{}, errors.New(reason)
	}
	payload := localrules.Payload(s.LocalRules, nil, onMissing)
	out, reply, err := a.localRulesCall(ctx, "preview", p, payload)
	if err != nil {
		return LocalRulesPreview{}, err
	}
	return LocalRulesPreview{Reply: out, CanWrite: reply.CanWrite(), CanSync: reply.CanSync(), Digest: localRulesDigest(p, payload)}, nil
}

// SyncLocalRules 真的写入。digest 是预览时给的：本机规则 / 在用的订阅在预览之后变了就不写，让用户重新预览
func (a *App) SyncLocalRules(ctx context.Context, onMissing, digest string) (LocalRulesPreview, error) {
	s := a.Settings.Get()
	p, scope, reason := a.localRulesTarget(s)
	if reason != "" {
		return LocalRulesPreview{}, errors.New(reason)
	}
	payload := localrules.Payload(s.LocalRules, nil, onMissing)
	if localRulesDigest(p, payload) != digest {
		return LocalRulesPreview{}, errors.New("本地规则或在用的订阅在预览之后变了，请重新预览")
	}
	out, reply, err := a.localRulesCall(ctx, "sync", p, payload)
	if err != nil {
		a.Log.Add("agent", "本地规则同步失败："+err.Error())
		return LocalRulesPreview{}, err
	}
	if scope != "" {
		if err := a.RuleSync.Change(func(st localrules.SyncState) localrules.SyncState {
			return st.Marking(reply.SyncedIDs(), s.LocalRules, scope)
		}); err != nil {
			a.Log.Add("agent", "本地规则的同步状态没存下来："+err.Error())
		}
	}
	note := ""
	if reply.Template.Write {
		verb := "同时写了"
		if reply.TemplateOnly {
			verb = "只写了"
		}
		note = fmt.Sprintf("（%s模板 %s）", verb, reply.Template.Filename)
	}
	a.Log.Add("agent", fmt.Sprintf("本地规则已同步到主控：新增 %d、更新 %d、删除 %d、跳过 %d%s",
		reply.Counts.Add, reply.Counts.Update, reply.Counts.Remove, reply.Counts.Skip, note))
	return LocalRulesPreview{Reply: out, CanWrite: reply.CanWrite(), CanSync: reply.CanSync()}, nil
}

// RemoveRemoteLocalRule 本机删掉了一条已同步的规则、用户选了「也从主控删掉」：发一次只带 remove 的同步
func (a *App) RemoveRemoteLocalRule(ctx context.Context, rule localrules.Rule) error {
	p, _, reason := a.localRulesTarget(a.Settings.Get())
	if reason != "" {
		return errors.New(reason)
	}
	if _, _, err := a.localRulesCall(ctx, "sync", p, localrules.Payload(nil, []localrules.Rule{rule}, "")); err != nil {
		return err
	}
	a.Log.Add("agent", "已从主控删掉本地规则 "+rule.Text())
	return nil
}
