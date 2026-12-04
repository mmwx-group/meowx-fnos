package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// 内核的 hook（同一个地址）按 kind 分：entry_pin_released 记成最近一条回退（/api/status 的 entry_pin）、写日志，
// 不当订阅变更（它没有 key，当成订阅变更会重拉这个主控的全部订阅）；没有 kind 的旧正文、subscription_changed 照旧重拉
func TestHookEntryPinReleased(t *testing.T) {
	var hits atomic.Int32
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "proxies:\n  - {name: a, type: ss, server: 1.2.3.4, port: 1, cipher: aes-128-gcm, password: x}\n")
	}))
	defer sub.Close()
	a, h := newTestServer(t)
	a.Profiles.Validate = nil // 测试里没有内核可试读
	if _, err := a.Profiles.AddSubscription(context.Background(), sub.URL+"/x/abc", "测试", true); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("添加订阅拉了 %d 次", hits.Load())
	}
	hook := func(body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", a.RealtimeHookPath(), strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:50000"
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if _, out := call(t, h, "GET", "/api/status", ""); out["entry_pin"] != nil {
		t.Fatalf("%v", out)
	}

	pin := `{"kind":"entry_pin_released","panel":"` + sub.URL + `","chainId":7,"ip":"198.51.100.7","name":"深圳入口 C","group":"香港入口组",` +
		`"reason":"unhealthy","following":["香港入口 A"],"ips":["203.0.113.11"],"at":1796378082809}`
	if code := hook(pin); code != 200 {
		t.Fatalf("%d", code)
	}
	_, out := call(t, h, "GET", "/api/status", "")
	n, _ := out["entry_pin"].(map[string]any)
	if n == nil || n["seq"] != float64(1) || n["chainId"] != float64(7) || n["ip"] != "198.51.100.7" || n["name"] != "深圳入口 C" ||
		n["reason"] != "unhealthy" || n["panel"] != sub.URL || n["at"] != float64(1796378082809) || n["following"].([]any)[0] != "香港入口 A" {
		t.Fatalf("%v", out)
	}
	lines := a.Log.Since(0, "agent")
	if last := lines[len(lines)-1].Text; last != "[Entry] chain 7：固定的入口 深圳入口 C（198.51.100.7） 不可用（主控判定异常），回到跟随主控（香港入口 A）" {
		t.Fatalf("%q", last)
	}
	// 第二次：序号加一；following 为空写「回到 DNS」
	if code := hook(`{"kind":"entry_pin_released","panel":"x","chainId":8,"ip":"10.0.0.1","reason":"deleted"}`); code != 200 {
		t.Fatalf("%d", code)
	}
	if _, out = call(t, h, "GET", "/api/status", ""); out["entry_pin"].(map[string]any)["seq"] != float64(2) ||
		len(out["entry_pin"].(map[string]any)["following"].([]any)) != 0 {
		t.Fatalf("%v", out)
	}
	if lines = a.Log.Since(0, "agent"); !strings.HasSuffix(lines[len(lines)-1].Text, "（链已删除），回到跟随主控（回到 DNS）") {
		t.Fatalf("%q", lines[len(lines)-1].Text)
	}
	if code := hook(`{"kind":"entry_pin_released","chainId":0}`); code != 400 {
		t.Fatalf("缺字段应 400：%d", code)
	}
	if code := hook(`{"kind":"something_new","base":"` + sub.URL + `"}`); code != 200 {
		t.Fatalf("%d", code)
	}
	time.Sleep(500 * time.Millisecond)
	if hits.Load() != 1 {
		t.Fatalf("入口固定解除 / 不认识的事件不该重拉订阅，拉了 %d 次", hits.Load()-1)
	}

	// 对照：旧正文（没有 kind）与 subscription_changed 照旧重拉
	for i, body := range []string{`{"key":"","rev":"","base":"` + sub.URL + `"}`, `{"kind":"subscription_changed","key":"","rev":"","base":"` + sub.URL + `"}`} {
		if code := hook(body); code != 200 {
			t.Fatalf("%d", code)
		}
		deadline := time.Now().Add(5 * time.Second)
		for hits.Load() != int32(2+i) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if hits.Load() != int32(2+i) {
			t.Fatalf("订阅变更 %s 没重拉（%d 次）", body, hits.Load())
		}
	}

	// 不是回环来源 / 凭证不对：不认
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", a.RealtimeHookPath(), strings.NewReader(pin)))
	if rec.Code != 403 {
		t.Fatalf("%d", rec.Code)
	}
	if _, err := a.Settings.Update(func(s *store.Settings) error { s.Web.Password = "pw"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, out = call(t, h, "GET", "/api/status", ""); out["entry_pin"] != nil || out["need_login"] != true {
		t.Fatalf("没登录时不带 entry_pin：%v", out)
	}
}
