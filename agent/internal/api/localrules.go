package api

// 本地规则（规格 miaomiaowuC/Design/local-rules.md）：连接页「选去向」与「本地规则」页用的一组接口

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
)

// 回整份视图；applyErr = 存了但内核没换上（同 PUT /api/settings：200 + error，原因是内核说的原文）
func (s *Server) writeLocalRules(w http.ResponseWriter, applyErr error, extra map[string]any) {
	view := s.App.LocalRulesView()
	out := map[string]any{"rules": view.Rules, "main_group": view.MainGroup, "groups": view.Groups, "max": view.Max, "sync": view.Sync}
	for k, v := range extra {
		out[k] = v
	}
	if applyErr != nil {
		out["error"] = applyErr.Error()
	}
	writeJSON(w, out)
}

// GET /api/local-rules：规则（带规则文本、实际目标、不生效的原因、同步了没有）、主代理组、可以指定的代理组、能不能同步到主控
// （不能时带原因：没登录主控、没有在用的订阅、在用的不是登录的这台主控的订阅、订阅没带订阅键）
func (s *Server) localRules(w http.ResponseWriter, r *http.Request) {
	s.writeLocalRules(w, nil, nil)
}

// PUT /api/local-rules {"input","match","action","group"?,"replacing"?: {"match","value"},"to_front"?}：新增 / 改一条。
// input 是用户输入（域名、网址或 IP），控制服务规范化；同一个（匹配方式, 值）已有就原地改去向，否则放最前。
// 规则行变了且内核在跑就让它热重载（不重启内核，已有连接不断）。回整份视图
func (s *Server) localRuleSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Input     string `json:"input"`
		Match     string `json:"match"`
		Action    string `json:"action"`
		Group     string `json:"group"`
		Replacing *struct {
			Match string `json:"match"`
			Value string `json:"value"`
		} `json:"replacing"`
		ToFront bool `json:"to_front"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	replacing := ""
	if body.Replacing != nil {
		replacing = localrules.Rule{Match: body.Replacing.Match, Value: body.Replacing.Value}.ID()
	}
	applyErr, err := s.App.SaveLocalRule(r.Context(), body.Input, body.Match, body.Action, body.Group, replacing, body.ToFront)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.writeLocalRules(w, applyErr, nil)
}

// DELETE /api/local-rules?match=…&value=…：删一条。回整份视图，另带 was_synced（删掉的这条同步过：界面问「也从主控删掉吗」）
func (s *Server) localRuleDelete(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := localrules.Rule{Match: q.Get("match"), Value: q.Get("value")}.ID()
	wasSynced, applyErr, err := s.App.DeleteLocalRule(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.writeLocalRules(w, applyErr, map[string]any{"was_synced": wasSynced})
}

// POST /api/local-rules/preview {"on_missing": "skip"|"main"}：向主控预览（只算不写）。
// 回 {reply: 主控的应答原样, can_write, can_sync, digest}；不能同步（视图里那几种原因，或内核 / 主控说的：内核 / 主控太旧、登录失效…）回 502 + error
func (s *Server) localRulesPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OnMissing string `json:"on_missing"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	res, err := s.App.PreviewLocalRules(r.Context(), body.OnMissing)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, res)
}

// POST /api/local-rules/sync {"on_missing", "digest"}：确认后真的写入（digest 是预览给的）。回包同 preview；
// 成功后按应答的 synced 记同步状态。关掉网页不打断写入（不跟请求的 context）
func (s *Server) localRulesSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OnMissing string `json:"on_missing"`
		Digest    string `json:"digest"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := s.App.SyncLocalRules(ctx, body.OnMissing, body.Digest)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, res)
}

// POST /api/local-rules/remote-remove {"match","value"}：本机删掉了一条已同步的规则、用户选了「也从主控删掉」
func (s *Server) localRuleRemoteRemove(w http.ResponseWriter, r *http.Request) {
	var rule localrules.Rule
	if !readJSON(w, r, &rule) {
		return
	}
	if rule.Match == "" || rule.Value == "" {
		writeErr(w, http.StatusBadRequest, errors.New("缺 match / value"))
		return
	}
	if err := s.App.RemoveRemoteLocalRule(r.Context(), rule); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
