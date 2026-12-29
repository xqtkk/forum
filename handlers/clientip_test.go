package handlers

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	t.Setenv("TRUSTED_PROXY_CIDRS", "172.31.50.2/32")
	req := func(remote string, xff ...string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return ClientIP(r)
	}
	if got := req("203.0.113.9:5000", "1.2.3.4"); got != "203.0.113.9" {
		t.Fatalf("untrusted peer believed its header: %s", got)
	}
	if got := req("172.31.50.2:5000", "198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("behind the proxy: %s", got)
	}
	if got := req("172.31.50.2:5000", "6.6.6.6, 198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("spoofed left entry won: %s", got)
	}
	// Behind Cloudflare the last hop is Cloudflare's edge.
	if got := req("172.31.50.2:5000", "198.51.100.7, 172.64.1.1"); got != "172.64.1.1" {
		t.Fatalf("Cloudflare trusted without BEHIND_CLOUDFLARE: %s", got)
	}
	t.Setenv("BEHIND_CLOUDFLARE", "1")
	if got := req("172.31.50.2:5000", "198.51.100.7, 172.64.1.1"); got != "198.51.100.7" {
		t.Fatalf("behind Cloudflare: %s", got)
	}
	if got := req("172.31.50.2:5000"); got != "172.31.50.2" {
		t.Fatalf("no header: %s", got)
	}
}
