// tarpit wastes the time of agents and scanners that probe the public sites.
// Caddy's (tarpit) snippet (../Caddyfile) sends it the paths nobody has a
// reason to visit: /sys-portal/*, *.php, /wp-admin*, /actuator* and the like.
// It answers 200 at once and then drips a made-up page, one chunk a second,
// full of links to more made-up pages.
//
// It must never cost the real apps anything, so everything is capped:
// concurrent responses in total and per client (over either cap: an immediate
// 429), bytes per second, and the length of a response. It keeps nothing per
// URL, writes nothing to disk, and never repeats any part of a request in an
// answer.
//
// Both listeners are loopback only. /stats is on its own port so that Caddy
// never proxies it:
//
//	curl -s http://127.0.0.1:8898/stats
//
// launchd keeps it running on the Mac mini (tarpit.plist).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type config struct {
	listen      string
	statsListen string
	maxConns    int
	maxPerIP    int
	rate        int // bytes per second
	maxDuration time.Duration
}

func (c config) validate() error {
	for _, addr := range []string{c.listen, c.statsListen} {
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || !ap.Addr().IsLoopback() {
			return fmt.Errorf("%q is not a loopback IP:PORT", addr)
		}
	}
	if c.maxConns < 1 || c.maxPerIP < 1 || c.rate < 1 {
		return fmt.Errorf("-max-conns, -max-per-ip and -rate must be positive")
	}
	// Cloudflare gives up on an origin response at 100 s.
	if c.maxDuration < time.Second || c.maxDuration >= 90*time.Second {
		return fmt.Errorf("-max-duration must be from 1s to under 90s")
	}
	return nil
}

const (
	maxTopHosts = 100
	maxHostLen  = 253 // the longest DNS name
)

type tarpit struct {
	config
	tick  time.Duration // between chunks; one second outside tests
	slots *limiter

	trapped  atomic.Int64
	rejected atomic.Int64
	sent     atomic.Int64

	mu    sync.Mutex
	hosts map[string]int64
}

func newTarpit(c config) *tarpit {
	return &tarpit{config: c, tick: time.Second, slots: newLimiter(c.maxConns, c.maxPerIP), hosts: map[string]int64{}}
}

func (t *tarpit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Answer without reading a request body: by default net/http would first
	// wait for up to 256 KB of it, and again when the handler returns.
	rc := http.NewResponseController(w)
	rc.EnableFullDuplex()
	defer func() { rc.SetReadDeadline(time.Now()) }()

	h := w.Header()
	h.Set("Connection", "close")
	// no-transform also keeps Caddy's encode from compressing the drip.
	h.Set("Cache-Control", "no-store, no-cache, private, no-transform")
	h.Set("X-Accel-Buffering", "no")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")

	key := clientKey(r)
	if !t.slots.acquire(key) {
		t.rejected.Add(1)
		h.Set("Content-Type", textType)
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte("Too Many Requests\n"))
		return
	}
	defer t.slots.release(key)
	t.trapped.Add(1)
	t.countHost(r.Host)

	if r.Method == http.MethodHead {
		h.Set("Content-Type", contentType(r.URL.Path))
		w.WriteHeader(http.StatusOK)
		return
	}
	body, ctype := page(r.URL.Path, t.rate*int(t.maxDuration/time.Second))
	h.Set("Content-Type", ctype)
	w.WriteHeader(http.StatusOK)
	t.drip(w, r, body)
}

// drip writes body one chunk per tick, the first one now, until it is all
// sent, the client leaves or maxDuration is over.
func (t *tarpit) drip(w http.ResponseWriter, r *http.Request, body []byte) {
	rc := http.NewResponseController(w)
	ticker := time.NewTicker(t.tick)
	defer ticker.Stop()
	end := time.NewTimer(t.maxDuration)
	defer end.Stop()
	for {
		n, err := w.Write(body[:min(t.rate, len(body))])
		t.sent.Add(int64(n))
		if err != nil || rc.Flush() != nil {
			return
		}
		if body = body[n:]; len(body) == 0 {
			return
		}
		select {
		case <-ticker.C:
		case <-end.C:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// countHost keeps the map small: the Host header is whatever a client sends.
func (t *tarpit) countHost(host string) {
	if len(host) > maxHostLen {
		host = strings.Clone(host[:maxHostLen]) // a slice would keep it all
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, known := t.hosts[host]; !known && len(t.hosts) >= maxTopHosts {
		host = "other"
	}
	t.hosts[host]++
}

type stats struct {
	ActiveConns      int              `json:"active_conns"`
	TotalTrapped     int64            `json:"total_trapped"`
	TotalRejectedCap int64            `json:"total_rejected_cap"`
	BytesSent        int64            `json:"bytes_sent"`
	CPUSeconds       float64          `json:"cpu_seconds"`
	TopHosts         map[string]int64 `json:"top_hosts"`
}

func (t *tarpit) serveStats(w http.ResponseWriter, _ *http.Request) {
	s := stats{
		ActiveConns:      t.slots.activeConns(),
		TotalTrapped:     t.trapped.Load(),
		TotalRejectedCap: t.rejected.Load(),
		BytesSent:        t.sent.Load(),
		CPUSeconds:       cpuSeconds(),
	}
	t.mu.Lock()
	s.TopHosts = maps.Clone(t.hosts)
	t.mu.Unlock()
	w.Header().Set("Content-Type", jsonType)
	json.NewEncoder(w).Encode(s)
}

// cpuSeconds is the user and system time this process has used.
func cpuSeconds() float64 {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0
	}
	return float64(ru.Utime.Nano()+ru.Stime.Nano()) / 1e9
}

func (t *tarpit) server() *http.Server {
	return &http.Server{
		Handler:           t,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      t.maxDuration + 10*time.Second,
		MaxHeaderBytes:    8192,
		// Otherwise net/http answers "OPTIONS *" itself, after waiting
		// without limit for a body.
		DisableGeneralOptionsHandler: true,
	}
}

func (t *tarpit) statsServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stats", t.serveStats)
	return &http.Server{Addr: t.statsListen, Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
}

func main() {
	var c config
	flag.StringVar(&c.listen, "listen", "127.0.0.1:8899", "loopback address Caddy proxies trap paths to")
	flag.StringVar(&c.statsListen, "stats-listen", "127.0.0.1:8898", "loopback address of /stats")
	flag.IntVar(&c.maxConns, "max-conns", 128, "responses dripping at once, in total")
	flag.IntVar(&c.maxPerIP, "max-per-ip", 4, "responses dripping at once, per client")
	flag.IntVar(&c.rate, "rate", 512, "bytes per second of one response")
	flag.DurationVar(&c.maxDuration, "max-duration", 45*time.Second, "longest response, under 90s")
	flag.Parse()
	if err := c.validate(); err != nil {
		log.Fatal("tarpit: ", err)
	}

	t := newTarpit(c)
	trap, err := net.Listen("tcp", c.listen)
	if err != nil {
		log.Fatal("tarpit: ", err)
	}
	go func() { log.Fatal("tarpit: ", t.statsServer().ListenAndServe()) }()

	log.Printf("tarpit on %s, stats on %s", c.listen, c.statsListen)
	log.Fatal("tarpit: ", t.server().Serve(trap))
}
