package main

import (
	"net"
	"net/http"
	"net/netip"
	"sync"
)

// limiter caps how many responses drip at once, in total and per client.
type limiter struct {
	mu       sync.Mutex
	max      int
	maxPerIP int
	active   int
	perIP    map[string]int
}

func newLimiter(max, maxPerIP int) *limiter {
	return &limiter{max: max, maxPerIP: maxPerIP, perIP: map[string]int{}}
}

// acquire takes a slot for key, or reports false without waiting. Every true
// needs one release.
func (l *limiter) acquire(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active >= l.max || l.perIP[key] >= l.maxPerIP {
		return false
	}
	l.active++
	l.perIP[key]++
	return true
}

func (l *limiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active--
	l.perIP[key]--
	if l.perIP[key] == 0 {
		delete(l.perIP, key)
	}
}

func (l *limiter) activeConns() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active
}

// clientKey identifies who is asking: the address Cloudflare saw, else the one
// Caddy saw (X-Real-IP), else the TCP peer. An IPv6 client owns a whole /64,
// so that is the key; a header that is not an address is ignored.
func clientKey(r *http.Request) string {
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	for _, s := range []string{r.Header.Get("CF-Connecting-IP"), r.Header.Get("X-Real-IP"), peer} {
		addr, err := netip.ParseAddr(s)
		if err != nil {
			continue
		}
		addr = addr.Unmap().WithZone("")
		if addr.Is4() {
			return addr.String()
		}
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return "unknown"
}
