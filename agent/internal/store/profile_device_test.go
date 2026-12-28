package store

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDeviceProfileNoFallbackOnRejection(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("proxies: []"))
	}))
	defer srv.Close()
	s, err := OpenProfiles(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	s.DeviceFetch = func(ctx context.Context, raw, ua, mesh string, push bool) ([]byte, http.Header, bool, error) {
		attempts++
		if attempts == 1 {
			return []byte("proxies:\n  - {name: a, type: ss, server: 1.2.3.4, port: 1, cipher: aes-128-gcm, password: x}\n"), http.Header{"Mmwx-Sub-Rev": {"v1"}}, true, nil
		}
		if !push {
			t.Fatal("missing realtime marker")
		}
		return nil, nil, true, errors.New("HTTP 409")
	}
	p, err := s.AddSubscription(context.Background(), srv.URL+"/x/first", "device", true)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(s.Path(p.ID))
	updated, err := s.Update(WithPushRefresh(context.Background()), p.ID)
	current, _ := os.ReadFile(s.Path(p.ID))
	if err == nil || !strings.Contains(err.Error(), "409") || hits.Load() != 0 || string(old) != string(current) || len(current) == 0 || updated.SubRev != "v1" {
		t.Fatal("rejected request fell back or updated profile")
	}
}
