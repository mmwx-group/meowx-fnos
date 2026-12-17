package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mmwx-group/meowx-fnos/agent/internal/app"
)

// 改主控登记的 po0（规格 miaomiaowuC/Design/po0-panel-override.md）：控制服务把界面给的字段翻成 panel po0 panel-set 的 名字=值 参数——
// 没给的字段不传（行上的开关只给 enabled），token 留空不传（= 不改），slot 为空串 = 不带槽位；没有 key 直接 400。
// 内核用一个只记参数的假脚本代替
func TestPanelPo0Edit(t *testing.T) {
	t.Setenv("MEOWX_GEO_DIR", t.TempDir())
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "meowx-core")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + argsFile + "\necho '{\"success\":true,\"enabled\":true,\"panel\":[],\"custom\":[],\"report_now\":true}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := app.New("test", t.TempDir(), bin, "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{App: a, Web: fstest.MapFS{}}).Handler()
	lastArgs := func() string {
		data, _ := os.ReadFile(argsFile)
		_ = os.Remove(argsFile)
		return strings.TrimSpace(strings.ReplaceAll(string(data), "\n", " "))
	}

	cases := []struct{ body, want string }{
		{`{"action":"panel-set","key":"panel.example.com#7","address":" 1.2.3.4:9443 ","token":"","slot":"","enabled":true}`,
			"panel po0 panel-set panel.example.com#7 address=1.2.3.4:9443 slot= enabled=1"},
		{`{"action":"panel-set","key":"panel.example.com#7","enabled":false}`, "panel po0 panel-set panel.example.com#7 enabled=0"},
		{`{"action":"panel-set","key":"panel.example.com#7","token":"pgnfw_FAKEtoken0000TEST","slot":"3"}`,
			"panel po0 panel-set panel.example.com#7 token=pgnfw_FAKEtoken0000TEST slot=3"},
		{`{"action":"panel-set","key":"panel.example.com#7","version":"v2","address":"1.2.3.4","service_id":" 4321 ","token":"","slot":"0","enabled":true}`,
			"panel po0 panel-set panel.example.com#7 version=v2 address=1.2.3.4 service_id=4321 slot=0 enabled=1"},
		{`{"action":"panel-reset","key":"panel.example.com#7","address":"ignored"}`, "panel po0 panel-reset panel.example.com#7"},
		{`{"action":"add","address":"1.2.3.4","token":"pgnfw_FAKEtoken0000TEST","note":"家"}`, "panel po0 add 1.2.3.4 pgnfw_FAKEtoken0000TEST 家"},
		{`{"action":"add-v2","address":"ignored","service_id":"4321","token":"pgnfw_FAKEtoken0000TEST@1"}`, "panel po0 add-v2 4321 pgnfw_FAKEtoken0000TEST@1"},
	}
	for _, c := range cases {
		code, out := call(t, h, "POST", "/api/panel/po0", c.body)
		if code != 200 || out["success"] != true || out["report_now"] != true {
			t.Fatalf("%s: %d %v", c.body, code, out)
		}
		if got := lastArgs(); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.body, got, c.want)
		}
	}
	if code, _ := call(t, h, "POST", "/api/panel/po0", `{"action":"panel-set","key":" "}`); code != 400 {
		t.Fatalf("没有 key 应该 400：%d", code)
	}
}

// 内核的 hook po0_changed（规格 miaomiaowuC/Design/po0-v2-clients.md §5）：po0 加白关着不拉；开着重拉列表，
// 实际上报的地址变了才记日志（并重载、补报）；不当订阅变更去重拉订阅
func TestHookPo0Changed(t *testing.T) {
	t.Setenv("MEOWX_GEO_DIR", t.TempDir())
	dir := t.TempDir()
	argsFile, next := filepath.Join(dir, "args"), filepath.Join(dir, "next")
	bin := filepath.Join(dir, "meowx-core")
	data := t.TempDir()
	a, err := app.New("test", data, bin, "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(a.Core.Paths.Panel, "po0.json")
	// 假内核：先换上新列表、再记参数（测试等到参数文件出现就算跑完）
	script := "#!/bin/sh\ncp " + next + " " + state + "\necho \"$*\" >> " + argsFile + "\necho '{\"success\":true}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.Core.Paths.Panel, 0o700); err != nil {
		t.Fatal(err)
	}
	h := (&Server{App: a, Web: fstest.MapFS{}}).Handler()
	run := func(now, fetched string) (args string, changed int) {
		t.Helper()
		_ = os.Remove(argsFile)
		_ = os.WriteFile(state, []byte(now), 0o600)
		_ = os.WriteFile(next, []byte(fetched), 0o600)
		logged := len(a.Log.Since(0, "agent"))
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", a.RealtimeHookPath(), strings.NewReader(`{"kind":"po0_changed","base":"https://panel.example.com"}`))
		req.RemoteAddr = "127.0.0.1:50000"
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		time.Sleep(time.Second)
		out, _ := os.ReadFile(argsFile)
		for _, l := range a.Log.Since(0, "agent")[logged:] {
			if l.Text == "po0 列表变了，重载" {
				changed++
			}
		}
		return strings.TrimSpace(string(out)), changed
	}
	const urlA = `{"enabled":true,"report_urls":["https://1.2.3.4/api/firewall/pgnfw_FAKEtoken0000TEST/add"]}`
	const urlB = `{"enabled":true,"report_urls":["https://console.po0.io/modules/servers/penguin/api/firewall.php?action=add&serviceId=4321&token=pgnfw_FAKEtoken0000TEST"]}`
	for _, c := range []struct {
		name, now, fetched, args string
		changed                  int
	}{
		{"关着不拉", `{"enabled":false}`, urlB, "", 0},
		{"没变", urlA, urlA, "panel po0 fetch", 0},
		{"v1 换成 v2", urlA, urlB, "panel po0 fetch", 1},
		{"从没有到有", `{"enabled":true}`, urlB, "panel po0 fetch", 1},
	} {
		if args, changed := run(c.now, c.fetched); args != c.args || changed != c.changed {
			t.Errorf("%s：内核收到 %q（想要 %q），重载 %d 次（想要 %d）", c.name, args, c.args, changed, c.changed)
		}
	}
}
