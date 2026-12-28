package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mmwx-group/meowx-fnos/agent/internal/app"
)

func TestMkcloudAPIOnlyPassesKeyOnStdin(t *testing.T) {
	t.Setenv("MEOWX_GEO_DIR", t.TempDir())
	bin := filepath.Join(t.TempDir(), "mock")
	script := `#!/bin/sh
test "$*" = "panel mkcloud set 42" || exit 1
test "$(cat)" = "pwl_example123" || exit 1
echo '{"success":true,"products":[{"hosting_id":"42"}]}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a, err := app.New("test", t.TempDir(), bin, "/nonexistent", "")
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{App: a, Web: fstest.MapFS{}}).Handler()
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"action":"set","hosting_id":"42","key":"pwl_example123"}`, 200},
		{`{"action":"unknown"}`, 400},
		{`{"action":"set","hosting_id":"99","key":"pwl_example123"}`, 502},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/panel/mkcloud", strings.NewReader(c.body))
		request.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(recorder, request)
		if recorder.Code != c.code || strings.Contains(recorder.Body.String(), "pwl_") {
			t.Fatalf("unexpected response, got status %d, expected %d", recorder.Code, c.code)
		}
	}
}
