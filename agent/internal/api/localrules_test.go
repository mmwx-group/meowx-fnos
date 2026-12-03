package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mmwx-group/meowx-fnos/agent/internal/app"
)

func newTestServer(t *testing.T) (*app.App, http.Handler) {
	t.Helper()
	t.Setenv("MEOWX_GEO_DIR", t.TempDir())
	a, err := app.New("test", t.TempDir(), "/nonexistent/meowx-core", "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	return a, (&Server{App: a, Web: fstest.MapFS{}}).Handler()
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s：应答不是 JSON 对象：%s", method, path, rec.Body.String())
	}
	return rec.Code, out
}

// 本地规则的增 / 改 / 删接口：输入由控制服务规范化，回整份视图；输入不合法回 400 + 原因
func TestLocalRulesAPI(t *testing.T) {
	a, h := newTestServer(t)
	code, out := call(t, h, "GET", "/api/local-rules", "")
	if code != 200 || len(out["rules"].([]any)) != 0 || out["sync"].(map[string]any)["reason"] != "当前没有在用的订阅" || out["max"] != float64(1000) {
		t.Fatalf("%d %v", code, out)
	}
	code, out = call(t, h, "PUT", "/api/local-rules", `{"input":"https://WWW.Example.com/a","match":"suffix","action":"direct","to_front":true}`)
	if code != 200 || out["error"] != nil {
		t.Fatalf("%d %v", code, out)
	}
	rule := out["rules"].([]any)[0].(map[string]any)
	if rule["match"] != "suffix" || rule["value"] != "www.example.com" || rule["text"] != "DOMAIN-SUFFIX,www.example.com" || rule["target"] != "DIRECT" || rule["synced"] != false {
		t.Fatalf("%v", rule)
	}
	// 编辑：换成 IP（replacing 指原来那条）
	code, out = call(t, h, "PUT", "/api/local-rules", `{"input":"1.2.3.4","match":"suffix","action":"reject","replacing":{"match":"suffix","value":"www.example.com"}}`)
	if rules := out["rules"].([]any); code != 200 || len(rules) != 1 || rules[0].(map[string]any)["text"] != "IP-CIDR,1.2.3.4/32" {
		t.Fatalf("%d %v", code, out)
	}
	if code, out = call(t, h, "PUT", "/api/local-rules", `{"input":"*.example.com","match":"suffix","action":"direct"}`); code != 400 || !strings.HasPrefix(out["error"].(string), "格式不对") {
		t.Fatalf("%d %v", code, out)
	}
	if got := a.Settings.Get().LocalRules; len(got) != 1 || got[0].Value != "1.2.3.4" {
		t.Fatalf("%+v", got)
	}

	// PUT /api/settings 整份替换：本地规则保留（不带这个键、带着旧的都盖不掉）
	code, out = call(t, h, "GET", "/api/settings", "")
	delete(out, "local_rules")
	out["auto_update_hours"] = 6
	body, _ := json.Marshal(out)
	if code, _ = call(t, h, "PUT", "/api/settings?apply=0", string(body)); code != 200 {
		t.Fatalf("%d", code)
	}
	out["local_rules"] = []any{}
	body, _ = json.Marshal(out)
	_, _ = call(t, h, "PUT", "/api/settings?apply=0", string(body))
	if s := a.Settings.Get(); len(s.LocalRules) != 1 || s.AutoUpdateHours != 6 {
		t.Fatalf("%+v", s.LocalRules)
	}

	code, out = call(t, h, "DELETE", "/api/local-rules?match=ip&value="+url.QueryEscape("1.2.3.4"), "")
	if code != 200 || len(out["rules"].([]any)) != 0 || out["was_synced"] != false {
		t.Fatalf("%d %v", code, out)
	}
	// 没有在用的订阅：预览回原因
	if code, out = call(t, h, "POST", "/api/local-rules/preview", `{}`); code != 502 || out["error"] != "当前没有在用的订阅" {
		t.Fatalf("%d %v", code, out)
	}
}
