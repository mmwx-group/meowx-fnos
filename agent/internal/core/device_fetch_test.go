package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceFetchCommand(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "core")
	// Ensure the process list contains no subscription credentials.
	script := `#!/bin/sh
[ "$1 $2 $3" = "panel subscription-fetch linux" ] && [ "$#" -eq 4 ] || exit 1
case "$*" in *sensitive*) exit 1;; esac
read -r url; read -r ua; read -r mesh; read -r refresh
case "$url" in
 */public) exit 3;;
 */deny) printf '409'; exit 22;;
 */unsafe) printf 'sensitive'; exit 22;;
esac
[ "$ua" = "MeowX" ] && [ "$mesh" = "on" ] && [ "$refresh" = "push" ] || exit 1
printf 'Mmwx-Sub-Rev: rev\r\nSubscription-Userinfo: upload=45\r\n' >"$4"
printf 'proxies: []'`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := Supervisor{Paths: Paths{Binary: binary, Panel: dir}}
	call := func(path string) (bool, error) {
		body, h, handled, err := s.FetchDeviceSubscription(context.Background(), "https://host/"+path, "MeowX", "on", true)
		if handled && err == nil && (string(body) != "proxies: []" || h.Get("Mmwx-Sub-Rev") != "rev" || h.Get("Subscription-Userinfo") != "upload=45") {
			t.Fatal("response or metadata missing")
		}
		return handled, err
	}
	if h, err := call("x/sensitive"); !h || err != nil {
		t.Fatal("trusted request failed", err)
	}
	if h, err := call("public"); h || err != nil {
		t.Fatal("ordinary request was handled")
	}
	if h, err := call("deny"); !h || err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatal("error not preserved")
	}
	if h, err := call("unsafe"); !h || err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal("secret leaked")
	}
}
