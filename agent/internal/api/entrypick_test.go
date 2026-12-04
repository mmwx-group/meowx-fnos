package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mmwx-group/meowx-fnos/agent/internal/store"
)

// 管理员自选转发链入口（miaomiaowuC/Design/entry-pick.md）：网页经 /api/core/ 调内核的四个接口，
// 方法、路径、查询串、正文原样转过去，带上内核的密钥；内核回的 400 {"message"} 原样回给网页。
// 设了网页密码时没登录不转。
func TestEntryPickCoreProxy(t *testing.T) {
	type seen struct{ method, uri, body, auth string }
	var got []seen
	kernel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Method, r.URL.RequestURI(), string(b), r.Header.Get("Authorization")})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "PUT" && r.URL.Path == "/meowx/entries/pin" && strings.Contains(string(b), "198.51.100.9"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"message":"这个入口现在被主控判定不可用"}`)
		case r.Method == "PUT" && r.URL.Path == "/meowx/entries/pin":
			_, _ = io.WriteString(w, `{"pinned":{"ip":"198.51.100.7","pinnedAt":1794000123456}}`)
		case r.Method == "DELETE" && r.URL.Path == "/meowx/entries/pin":
			_, _ = io.WriteString(w, `{"cleared":true}`)
		case r.Method == "POST" && r.URL.Path == "/meowx/entries/probe":
			_, _ = io.WriteString(w, `[{"ip":"203.0.113.11","ms":14},{"ip":"198.51.100.7"}]`)
		case r.Method == "GET" && r.URL.Path == "/meowx/entries":
			_, _ = io.WriteString(w, `{"entries":[{"server":"hk.example.com","ips":["203.0.113.11"],"chainId":7,"active":true,"nodes":["香港 01"],`+
				`"candidates":[{"ip":"203.0.113.11","healthy":true,"exitMs":38}],"group":"香港入口组","strategy":"lowest_latency",`+
				`"pinned":{"ip":"203.0.113.11","pinnedAt":1}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer kernel.Close()

	a, _ := newTestServer(t)
	a.Core.API = strings.TrimPrefix(kernel.URL, "http://")
	h := (&Server{App: a}).Handler()

	code, out := call(t, h, "GET", "/api/core/meowx/entries", "")
	if e := out["entries"].([]any)[0].(map[string]any); code != 200 || e["strategy"] != "lowest_latency" || e["pinned"] == nil || len(e["candidates"].([]any)) != 1 {
		t.Fatalf("%d %v", code, out)
	}
	code, out = call(t, h, "PUT", "/api/core/meowx/entries/pin", `{"chainId":7,"ip":"198.51.100.7","source":"https://panel.example.com"}`)
	if code != 200 || out["pinned"].(map[string]any)["ip"] != "198.51.100.7" {
		t.Fatalf("%d %v", code, out)
	}
	code, out = call(t, h, "PUT", "/api/core/meowx/entries/pin", `{"chainId":7,"ip":"198.51.100.9"}`)
	if code != 400 || out["message"] != "这个入口现在被主控判定不可用" {
		t.Fatalf("%d %v", code, out)
	}
	code, out = call(t, h, "DELETE", "/api/core/meowx/entries/pin?chainId=7&source=https%3A%2F%2Fpanel.example.com", "")
	if code != 200 || out["cleared"] != true {
		t.Fatalf("%d %v", code, out)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/core/meowx/entries/probe", strings.NewReader(`{"chainId":7}`)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `{"ip":"198.51.100.7"}`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}

	want := []seen{
		{"GET", "/meowx/entries", "", ""},
		{"PUT", "/meowx/entries/pin", `{"chainId":7,"ip":"198.51.100.7","source":"https://panel.example.com"}`, ""},
		{"PUT", "/meowx/entries/pin", `{"chainId":7,"ip":"198.51.100.9"}`, ""},
		{"DELETE", "/meowx/entries/pin?chainId=7&source=https%3A%2F%2Fpanel.example.com", "", ""},
		{"POST", "/meowx/entries/probe", `{"chainId":7}`, ""},
	}
	if len(got) != len(want) {
		t.Fatalf("内核收到 %d 个请求：%+v", len(got), got)
	}
	for i, w := range want {
		g := got[i]
		if g.method != w.method || g.uri != w.uri || g.body != w.body || g.auth != "Bearer "+a.Core.Secret {
			t.Errorf("第 %d 个：%+v，想要 %+v（密钥 Bearer %s）", i, g, w, a.Core.Secret)
		}
	}

	// 设了网页密码、没登录：不转给内核
	if _, err := a.Settings.Update(func(s *store.Settings) error { s.Web.Password = "pw"; return nil }); err != nil {
		t.Fatal(err)
	}
	n := len(got)
	if code, _ = call(t, h, "PUT", "/api/core/meowx/entries/pin", `{"chainId":7,"ip":"198.51.100.7"}`); code != 401 || len(got) != n {
		t.Fatalf("%d，内核收到 %d 个", code, len(got)-n)
	}
}

// 内核输出里认出固定入口的自动回退后，/api/status 带上最近一条（没登录时不带）
func TestStatusEntryPinNotice(t *testing.T) {
	a, h := newTestServer(t)
	if _, out := call(t, h, "GET", "/api/status", ""); out["entry_pin"] != nil {
		t.Fatalf("%v", out)
	}
	a.Core.OnLine(`time="x" level=warning msg="[Entry] chain 7：固定的入口 深圳入口 C（198.51.100.7） 不可用（主控判定异常），回到跟随主控（香港入口 A）"`)
	_, out := call(t, h, "GET", "/api/status", "")
	n, _ := out["entry_pin"].(map[string]any)
	if n == nil || n["seq"] != float64(1) || n["chainId"] != float64(7) || n["name"] != "深圳入口 C" || n["cause"] != "unhealthy" ||
		n["following"].([]any)[0] != "香港入口 A" {
		t.Fatalf("%v", out)
	}
	if _, err := a.Settings.Update(func(s *store.Settings) error { s.Web.Password = "pw"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, out = call(t, h, "GET", "/api/status", ""); out["entry_pin"] != nil || out["need_login"] != true {
		t.Fatalf("%v", out)
	}
}
