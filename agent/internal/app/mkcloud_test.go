package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMkcloudNetworkChangeAndRetry(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mkcloud-results.json")
	if !mkcloudNeedsRetry("same", "same", p) {
		t.Fatal("missing status not retried")
	}
	for _, c := range []struct {
		data  string
		retry bool
	}{
		{`{"3":{"ip":"8.8.8.8"}}`, false},
		{`{"3":{"ip":"8.8.8.8"},"5":{"retry":true}}`, true},
		{`{"3":{"error":"永久错误"}}`, false},
	} {
		if err := os.WriteFile(p, []byte(c.data), 0600); err != nil {
			t.Fatal(err)
		}
		if mkcloudNeedsRetry("a", "a", p) != c.retry || !mkcloudNeedsRetry("a", "b", p) {
			t.Fatalf("network retry incorrect for %s", c.data)
		}
	}
}
