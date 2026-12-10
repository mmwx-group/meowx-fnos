package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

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
		{`{"action":"panel-reset","key":"panel.example.com#7","address":"ignored"}`, "panel po0 panel-reset panel.example.com#7"},
		{`{"action":"add","address":"1.2.3.4","token":"pgnfw_FAKEtoken0000TEST","note":"家"}`, "panel po0 add 1.2.3.4 pgnfw_FAKEtoken0000TEST 家"},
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
