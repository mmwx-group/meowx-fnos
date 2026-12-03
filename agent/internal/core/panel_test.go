package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 假内核：把参数、标准输入、MEOWX_PANEL_STATE 记到自己所在的目录，按 reply / code 两个文件应答
const fakeCore = `#!/bin/sh
dir="$(dirname "$0")"
printf '%s\n' "$@" > "$dir/args"
printf '%s' "$MEOWX_PANEL_STATE" > "$dir/env"
cat > "$dir/stdin"
cat "$dir/reply"
[ -f "$dir/stderr" ] && cat "$dir/stderr" >&2
exit "$(cat "$dir/code" 2>/dev/null || echo 0)"
`

func newFake(t *testing.T) (*Supervisor, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "meowx-core")
	if err := os.WriteFile(bin, []byte(fakeCore), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Supervisor{Paths: Paths{Binary: bin, HomeDir: filepath.Join(dir, "run"), Panel: filepath.Join(dir, "panel")}}, dir
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// PanelInput：请求走标准输入、参数原样、带上 panel 的环境变量；退出码 0 时应答原样拿回（success=false 的也是）
func TestPanelInput(t *testing.T) {
	s, dir := newFake(t)
	request := `{"rules":[{"match":"suffix","value":"openai.com","action":"proxy","group":"🤖 AI <x>"}],"remove":[],"on_missing":"skip"}`
	reply := `{"success":true,"subscription":{"ok":false,"name":"Pro","reason":"套餐覆写没有开给这个账号"},"future_field":[1,2]}` + "\n"
	put(t, dir, "reply", reply)
	out, err := s.PanelInput(context.Background(), []byte(request), "local-rules", "preview", "--sub-key", "pkg:27", "--sub-url", "https://panel.example/x/a b")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != reply {
		t.Fatalf("应答没有原样拿回：%s", out)
	}
	if got := read(t, dir, "stdin"); got != request {
		t.Fatalf("标准输入：%s", got)
	}
	if got := read(t, dir, "args"); got != "panel\nlocal-rules\npreview\n--sub-key\npkg:27\n--sub-url\nhttps://panel.example/x/a b\n" {
		t.Fatalf("参数：%q", got)
	}
	if got := read(t, dir, "env"); got != filepath.Join(s.Paths.Panel, "panel.json") {
		t.Fatalf("MEOWX_PANEL_STATE：%q", got)
	}

	// 退出码 0、success=false（sync 时 subscription.ok=false）：也是原样拿回，不当成出错
	refused := `{"success":false,"error":"套餐覆写没有开给这个账号","subscription":{"ok":false},"synced":[]}`
	put(t, dir, "reply", refused)
	if out, err := s.PanelInput(context.Background(), []byte("{}"), "local-rules", "sync"); err != nil || string(out) != refused {
		t.Fatalf("%s %v", out, err)
	}
}

// 退出码 1：内核写的出错对象 → PanelError（error 原文、主控的状态码）
func TestPanelInputFailure(t *testing.T) {
	s, dir := newFake(t)
	put(t, dir, "code", "1")
	put(t, dir, "reply", `{"success":false,"error":"这台主控还不支持同步本地规则，请先更新主控","http_status":404}`)
	_, err := s.PanelInput(context.Background(), []byte("{}"), "local-rules", "preview")
	var pe *PanelError
	if !errors.As(err, &pe) || pe.Msg != "这台主控还不支持同步本地规则，请先更新主控" || pe.HTTPStatus != 404 {
		t.Fatalf("%v", err)
	}
	put(t, dir, "reply", `{"success":false,"error":"登录主控后才能同步"}`)
	if _, err := s.PanelInput(context.Background(), nil, "local-rules", "preview"); !errors.As(err, &pe) || pe.Msg != "登录主控后才能同步" || pe.HTTPStatus != 0 {
		t.Fatalf("%v", err)
	}
	// 没按约定写出错对象：带出它说的最后一句
	put(t, dir, "code", "2")
	put(t, dir, "reply", "")
	put(t, dir, "stderr", "usage: meowx-core panel login <link> | status\n")
	if _, err := s.PanelInput(context.Background(), nil, "local-rules"); err == nil || !strings.Contains(err.Error(), "usage: meowx-core panel") {
		t.Fatalf("%v", err)
	}
	// 内核不在
	s.Paths.Binary = filepath.Join(dir, "nope")
	if _, err := s.PanelInput(context.Background(), nil, "local-rules", "preview"); err == nil {
		t.Fatal("内核不在应当报错")
	}
}

// Reload：PUT /configs，配置原文放在 payload 里、不带 force（代理端口的监听不重建）、带外部控制的密钥；
// 内核不认时把它说的原因原样交回；控制接口不通也是出错
func TestReload(t *testing.T) {
	var got struct {
		method, path, query, auth, payload string
	}
	reject := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload string `json:"payload"`
			Path    string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.method, got.path, got.query, got.auth, got.payload = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), body.Payload
		if reject != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(reject))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	s := &Supervisor{API: strings.TrimPrefix(srv.URL, "http://"), Secret: "s3cret"}
	config := "mode: rule\nrules:\n  - \"DOMAIN-SUFFIX,openai.com,🤖 AI\"\n"
	if err := s.Reload(context.Background(), []byte(config)); err != nil {
		t.Fatal(err)
	}
	if got.method != "PUT" || got.path != "/configs" || got.query != "" || got.auth != "Bearer s3cret" || got.payload != config {
		t.Fatalf("%+v", got)
	}
	reject = `{"message":"proxy group[2]: 🤖 AI: not found"}`
	if err := s.Reload(context.Background(), []byte(config)); err == nil || err.Error() != "proxy group[2]: 🤖 AI: not found" {
		t.Fatalf("%v", err)
	}
	reject = "oops"
	if err := s.Reload(context.Background(), []byte(config)); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("%v", err)
	}
	srv.Close()
	if err := s.Reload(context.Background(), []byte(config)); err == nil || !strings.Contains(err.Error(), "内核的控制接口不通") {
		t.Fatalf("%v", err)
	}
}
