package main

import (
	"net/http/httptest"
	"testing"
)

func TestLimiterCapsTotalAndPerIP(t *testing.T) {
	l := newLimiter(3, 2)
	if !l.acquire("a") || !l.acquire("a") {
		t.Fatal("the first two from one IP must pass")
	}
	if l.acquire("a") {
		t.Fatal("third from the same IP passed a per-IP cap of 2")
	}
	if !l.acquire("b") {
		t.Fatal("another IP must still get in")
	}
	if l.acquire("c") {
		t.Fatal("fourth passed a global cap of 3")
	}
	l.release("a")
	if !l.acquire("c") {
		t.Fatal("a released slot must be reusable")
	}
	for _, key := range []string{"a", "b", "c"} {
		l.release(key)
	}
	if l.activeConns() != 0 || len(l.perIP) != 0 {
		t.Fatalf("leaked: active=%d perIP=%v", l.activeConns(), l.perIP)
	}
}

func TestClientKey(t *testing.T) {
	for _, c := range []struct{ cf, real, remote, want string }{
		{"203.0.113.7", "127.0.0.1", "127.0.0.1:5000", "203.0.113.7"},
		{"", "192.168.1.9", "127.0.0.1:5000", "192.168.1.9"},
		{"", "", "127.0.0.1:5000", "127.0.0.1"},
		{"<script>", "", "127.0.0.1:5000", "127.0.0.1"},
		{"2001:db8:1:2:aaaa::1", "", "127.0.0.1:5000", "2001:db8:1:2::/64"},
		{"2001:db8:1:2:bbbb::9", "", "127.0.0.1:5000", "2001:db8:1:2::/64"},
		{"::ffff:203.0.113.7", "", "127.0.0.1:5000", "203.0.113.7"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		r.Header.Set("CF-Connecting-IP", c.cf)
		r.Header.Set("X-Real-IP", c.real)
		if got := clientKey(r); got != c.want {
			t.Errorf("clientKey(%+v) = %q", c, got)
		}
	}
}
