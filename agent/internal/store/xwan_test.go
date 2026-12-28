package store

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestXwanLinkList(t *testing.T) {
	raw := []byte("xwan://example.invalid:443")
	for _, body := range []string{string(raw), base64.StdEncoding.EncodeToString(raw), base64.RawStdEncoding.EncodeToString(raw)} {
		if err := clashShape([]byte(body)); err == nil || !strings.Contains(err.Error(), "节点链接") {
			t.Fatalf("expected link-list diagnostic, got %v", err)
		}
	}
	if err := clashShape([]byte("proxies:\n  - {name: local, type: xwan}\n")); err != nil {
		t.Fatal(err)
	}
}

func TestXwanSubscriptionUserAgent(t *testing.T) {
	for platform, os := range map[string]string{"fnos": "fnOS", "docker": "Docker", "synology": "Synology", "qnap": "QNAP", "ugreen": "UGREEN"} {
		t.Run(platform, func(t *testing.T) {
			t.Setenv("MEOWX_PLATFORM", platform)
			s, err := OpenProfiles(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s.Version = "1.2.3"
			ua := "mihomo/1.19.0 MeowX/" + s.Version + " (" + os + ")"
			var calls []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.UserAgent())
				if r.UserAgent() == ua {
					w.Write([]byte("xwan://example.invalid:443"))
					return
				}
				w.Write([]byte("proxies:\n  - {name: local, type: xwan}\n"))
			}))
			defer srv.Close()
			s.Client = srv.Client()
			if _, err := s.AddSubscription(context.Background(), srv.URL+"/sub", "", false); err != nil {
				t.Fatal(err)
			}
			if len(calls) != 2 || calls[0] != ua || calls[1] != fallbackUserAgent {
				t.Fatalf("unexpected user agents: %v", calls)
			}
		})
	}
}
