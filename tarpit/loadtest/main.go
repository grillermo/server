// loadtest opens more connections than the tarpit accepts and checks that its
// caps and its cost hold. Run it on the machine that runs the tarpit, while
// nothing else is trapped (active_conns is 0). It takes about 50 seconds.
//
//	go run ./loadtest -pid "$(pgrep -x tarpit)"
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	target   = flag.String("url", "http://127.0.0.1:8899/sys-portal/", "trap URL, straight at the tarpit")
	statsURL = flag.String("stats", "http://127.0.0.1:8898/stats", "its stats endpoint")
	pid      = flag.Int("pid", 0, "its process ID, to sample memory")
	conns    = flag.Int("conns", 150, "connections to open, each from its own fake client IP")
	maxConns = flag.Int("max-conns", 128, "the tarpit's -max-conns")
	maxPerIP = flag.Int("max-per-ip", 4, "the tarpit's -max-per-ip")
)

var client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

type sample struct {
	ActiveConns int     `json:"active_conns"`
	BytesSent   int64   `json:"bytes_sent"`
	CPUSeconds  float64 `json:"cpu_seconds"`
}

func main() {
	flag.Parse()
	if *pid == 0 {
		fatal("pass -pid \"$(pgrep -x tarpit)\"")
	}
	before := readStats()
	if before.ActiveConns != 0 {
		fatal("%d connections already active; try again when it is idle", before.ActiveConns)
	}

	// 1. Saturate it: one connection from each of *conns clients.
	began := time.Now()
	var ok, rejected, slow atomic.Int64
	var open sync.WaitGroup
	var answered sync.WaitGroup
	for i := range *conns {
		answered.Add(1)
		open.Go(func() {
			res, took := request(context.Background(), fmt.Sprintf("198.51.%d.%d", 100+i/250, 1+i%250))
			defer res.Body.Close()
			count(res, took, &ok, &rejected, &slow)
			answered.Done()
			io.Copy(io.Discard, res.Body)
		})
	}
	answered.Wait()
	check("accepted", ok.Load() == int64(*maxConns), "%d of %d, want %d", ok.Load(), *conns, *maxConns)
	check("rejected with 429", rejected.Load() == int64(*conns-*maxConns), "%d, want %d", rejected.Load(), *conns-*maxConns)
	check("answered within 1s", slow.Load() == 0, "%d slower", slow.Load())

	// 2. Its cost over 30 seconds of the drip.
	first, start := readStats(), time.Now()
	maxRSS := 0
	for range 30 {
		time.Sleep(time.Second)
		maxRSS = max(maxRSS, rssKB())
	}
	last, secs := readStats(), time.Since(start).Seconds()
	cpu := (last.CPUSeconds - first.CPUSeconds) / secs * 100
	rate := float64(last.BytesSent-first.BytesSent) / secs / 1000
	check("still saturated", last.ActiveConns == *maxConns, "%d active", last.ActiveConns)
	check("CPU < 5% of a core", cpu < 5, "%.2f%%", cpu)
	check("RSS < 32 MB", maxRSS > 0 && maxRSS < 32*1024, "%.1f MB", float64(maxRSS)/1024)
	check("throughput < 100 KB/s", rate > 0 && rate < 100, "%.1f KB/s", rate)
	open.Wait()
	took := time.Since(began).Seconds()
	check("responses end by 46s", took > 40 && took < 46, "%.1fs", took)

	// 3. One client alone gets no more than its own share.
	ok.Store(0)
	rejected.Store(0)
	ctx, cancel := context.WithCancel(context.Background())
	for range *maxPerIP + 2 {
		res, took := request(ctx, "203.0.113.9")
		defer res.Body.Close()
		count(res, took, &ok, &rejected, &slow)
	}
	cancel()
	check("per-IP cap", ok.Load() == int64(*maxPerIP) && rejected.Load() == 2, "%d accepted, %d rejected", ok.Load(), rejected.Load())

	if failed {
		os.Exit(1)
	}
}

func request(ctx context.Context, ip string) (*http.Response, time.Duration) {
	req, err := http.NewRequestWithContext(ctx, "GET", *target, nil)
	if err != nil {
		fatal("%v", err)
	}
	req.Header.Set("CF-Connecting-IP", ip)
	began := time.Now()
	res, err := client.Do(req)
	if err != nil {
		fatal("%v", err)
	}
	return res, time.Since(began)
}

func count(res *http.Response, took time.Duration, ok, rejected, slow *atomic.Int64) {
	switch res.StatusCode {
	case http.StatusOK:
		ok.Add(1)
	case http.StatusTooManyRequests:
		rejected.Add(1)
	}
	if took > time.Second {
		slow.Add(1)
	}
}

func readStats() (s sample) {
	res, err := client.Get(*statsURL)
	if err != nil {
		fatal("%v", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&s); err != nil {
		fatal("%s: %v", *statsURL, err)
	}
	return s
}

// rssKB asks ps, which reports kilobytes on macOS and Linux alike.
func rssKB() int {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(*pid)).Output()
	if err != nil {
		fatal("ps: %v", err)
	}
	kb, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return kb
}

var failed bool

func check(name string, pass bool, format string, args ...any) {
	verdict := "ok  "
	if !pass {
		verdict, failed = "FAIL", true
	}
	fmt.Printf("%s %-22s %s\n", verdict, name, fmt.Sprintf(format, args...))
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "loadtest: "+format+"\n", args...)
	os.Exit(1)
}
