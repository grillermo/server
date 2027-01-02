package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testConfig() config {
	return config{
		listen: "127.0.0.1:8899", statsListen: "127.0.0.1:8898",
		maxConns: 128, maxPerIP: 4, rate: 512, maxDuration: 45 * time.Second,
	}
}

// start serves a tarpit the way main does, with the given time between chunks.
func start(t *testing.T, c config, tick time.Duration) (*tarpit, string) {
	t.Helper()
	pit := newTarpit(c)
	pit.tick = tick
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := pit.server()
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return pit, "http://" + ln.Addr().String()
}

func get(t *testing.T, url, ip string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("CF-Connecting-IP", ip)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestHeadersAndWholePage(t *testing.T) {
	_, url := start(t, testConfig(), time.Millisecond)
	res := get(t, url+"/wp-login.php?q=zzquery", "203.0.113.1")
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("status %d, err %v", res.StatusCode, err)
	}
	for name, want := range map[string]string{
		"Content-Type":            htmlType,
		"Cache-Control":           "no-store, no-cache, private, no-transform",
		"X-Accel-Buffering":       "no",
		"Content-Security-Policy": "default-src 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"X-Robots-Tag":            "noindex, nofollow, noarchive",
		"Set-Cookie":              "",
	} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if want, _ := page("/wp-login.php", fullSize); string(body) != string(want) {
		t.Error("body is not the page of that path")
	}
	if strings.Contains(string(body), "zzquery") {
		t.Error("query reflected")
	}
}

func TestDripsOneChunkPerTick(t *testing.T) {
	c := testConfig()
	c.maxDuration = 4 * time.Second // a 4-chunk page
	_, url := start(t, c, 200*time.Millisecond)
	began := time.Now()
	res := get(t, url+"/sys-portal/", "203.0.113.1")
	if _, err := io.ReadFull(res.Body, make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	if first := time.Since(began); first > 150*time.Millisecond {
		t.Errorf("first chunk took %v", first)
	}
	io.Copy(io.Discard, res.Body)
	if total := time.Since(began); total < 550*time.Millisecond || total > 2*time.Second {
		t.Errorf("4 chunks at 200ms took %v, want about 600ms", total)
	}
}

func TestMaxDurationEndsTheResponse(t *testing.T) {
	c := testConfig()
	c.maxDuration = 100 * time.Millisecond
	pit := newTarpit(c)
	pit.tick = time.Minute // so only the deadline can end a longer body
	rec := httptest.NewRecorder()
	began := time.Now()
	pit.drip(rec, httptest.NewRequest("GET", "/", nil), make([]byte, 5000))
	if took := time.Since(began); took < 90*time.Millisecond || took > 2*time.Second {
		t.Errorf("ended after %v, want about 100ms", took)
	}
	if rec.Body.Len() != 512 {
		t.Errorf("sent %d bytes, want one chunk", rec.Body.Len())
	}
}

func TestCapsRejectAtOnce(t *testing.T) {
	c := testConfig()
	c.maxConns, c.maxPerIP = 3, 2
	pit, url := start(t, c, time.Minute)
	for i, want := range []struct {
		ip     string
		status int
	}{
		{"203.0.113.1", 200}, {"203.0.113.1", 200}, {"203.0.113.1", 429}, // per IP
		{"203.0.113.2", 200}, {"203.0.113.3", 429}, // global
	} {
		began := time.Now()
		res := get(t, url+"/sys-portal/", want.ip)
		if res.StatusCode != want.status {
			t.Errorf("request %d: %d, want %d", i, res.StatusCode, want.status)
		}
		if took := time.Since(began); took > 500*time.Millisecond {
			t.Errorf("request %d: headers took %v", i, took)
		}
	}
	if a, r := pit.slots.activeConns(), pit.rejected.Load(); a != 3 || r != 2 {
		t.Errorf("active %d, rejected %d; want 3 and 2", a, r)
	}
}

func TestSlotIsFreedWhenTheClientLeaves(t *testing.T) {
	pit, url := start(t, testConfig(), time.Minute)
	get(t, url+"/sys-portal/", "203.0.113.1").Body.Close()
	for deadline := time.Now().Add(2 * time.Second); pit.slots.activeConns() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("slot still taken 2s after the client left")
		}
	}
}

func TestAnswersWithoutWaitingForTheBody(t *testing.T) {
	_, url := start(t, testConfig(), time.Millisecond)
	conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(conn, "POST /xmlrpc.php HTTP/1.1\r\nHost: x\r\nContent-Length: 100000\r\n\r\npartial")
	answer, err := io.ReadAll(conn) // ends only when the server closes
	if err != nil || !strings.HasPrefix(string(answer), "HTTP/1.1 200 OK") {
		t.Fatalf("err %v, answer %.40q", err, answer)
	}
}

func TestOptionsStarDoesNotWaitForTheBody(t *testing.T) {
	_, url := start(t, testConfig(), time.Millisecond)
	conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(conn, "OPTIONS * HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n")
	answer, err := io.ReadAll(conn) // ends only when the server closes
	if err != nil || !strings.HasPrefix(string(answer), "HTTP/1.1 200 OK") {
		t.Fatalf("err %v, answer %.40q", err, answer)
	}
}

func TestHeadBuildsNoPage(t *testing.T) {
	pit := newTarpit(testConfig())
	req := httptest.NewRequest("HEAD", "/actuator/env", nil)
	var rec *httptest.ResponseRecorder
	allocs := testing.AllocsPerRun(10, func() {
		rec = httptest.NewRecorder()
		pit.ServeHTTP(rec, req)
	})
	if got := rec.Header().Get("Content-Type"); got != jsonType {
		t.Errorf("Content-Type %q, want %q", got, jsonType)
	}
	if allocs > 100 { // a whole page takes hundreds
		t.Errorf("%v allocations", allocs)
	}
}

func TestLongHostIsCut(t *testing.T) {
	pit := newTarpit(testConfig())
	pit.countHost(strings.Repeat("a", 5000))
	if pit.hosts[strings.Repeat("a", 253)] != 1 {
		t.Errorf("host kept whole")
	}
}

func TestStatsServerTimesOut(t *testing.T) {
	srv := newTarpit(testConfig()).statsServer()
	if srv.ReadTimeout != 5*time.Second || srv.WriteTimeout != 5*time.Second {
		t.Errorf("read %v, write %v; want 5s", srv.ReadTimeout, srv.WriteTimeout)
	}
}

func TestHeadReturnsAtOnce(t *testing.T) {
	pit, url := start(t, testConfig(), time.Minute)
	res, err := http.Head(url + "/wp-login.php")
	if err != nil || res.StatusCode != 200 || pit.sent.Load() != 0 {
		t.Fatalf("err %v, res %v, sent %d", err, res, pit.sent.Load())
	}
}

func TestStats(t *testing.T) {
	pit, url := start(t, testConfig(), time.Millisecond)
	io.Copy(io.Discard, get(t, url+"/sys-portal/", "203.0.113.1").Body)
	for i := range maxTopHosts + 50 { // the request above already took one entry
		pit.countHost(fmt.Sprintf("host%d", i))
	}
	rec := httptest.NewRecorder()
	pit.serveStats(rec, nil)
	var s stats
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.TotalTrapped != 1 || s.TotalRejectedCap != 0 || s.BytesSent < fullSize-512 || s.CPUSeconds <= 0 {
		t.Errorf("stats %+v", s)
	}
	if len(s.TopHosts) != maxTopHosts+1 || s.TopHosts["other"] != 51 {
		t.Errorf("%d hosts, other=%d; want %d and 51", len(s.TopHosts), s.TopHosts["other"], maxTopHosts+1)
	}
}

func TestValidate(t *testing.T) {
	if err := testConfig().validate(); err != nil {
		t.Errorf("defaults refused: %v", err)
	}
	for name, change := range map[string]func(*config){
		"public listen": func(c *config) { c.listen = "0.0.0.0:8899" },
		"lan stats":     func(c *config) { c.statsListen = "192.168.1.1:8898" },
		"no conns":      func(c *config) { c.maxConns = 0 },
		"no rate":       func(c *config) { c.rate = 0 },
		"too long":      func(c *config) { c.maxDuration = 90 * time.Second },
	} {
		c := testConfig()
		change(&c)
		if c.validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
