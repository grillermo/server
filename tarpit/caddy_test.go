package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// These tests run the repo's real Caddyfile in a real Caddy, on any machine.
// Only what belongs to the Mac mini is swapped: each ":PORT {" gets a free
// port, /Users/grillermo/c and Caddy's log folder become temp folders, every
// app on localhost becomes one stub, and 127.0.0.1:8899 a test tarpit. The
// sites bound to LAN addresses are dropped. The paused :4050 block is
// uncommented, so it is known to work on the day it comes back.

// staticSites maps the port of each site without an app to its folder.
var staticSites = map[string]string{
	"80": "grillermo_com", "4050": "ayuyo/webpage", "7070": "git-sync/webpage",
	"8096": "elisa-www", "6640": "insultos-argentinos", "6650": "patata-smash",
}

var appSites = []string{"3000", "4000", "3200", "3050", "4020", "4025", "4040", "3020", "7080", "4330", "6660", "3070", "4326"}

type site struct {
	url  map[string]string // by the port in the Caddyfile
	home string            // stands for /Users/grillermo/c
	trap *httptest.Server  // stands for the tarpit
	pit  *tarpit
}

func caddyBinary(t *testing.T) string {
	for _, name := range []string{"/opt/homebrew/opt/caddy/bin/caddy", "caddy"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("caddy is not installed")
	return ""
}

func startCaddy(t *testing.T) site {
	t.Helper()
	bin := caddyBinary(t)
	source, err := os.ReadFile("../Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-App", "yes")
		fmt.Fprintf(w, `{"ok":true,"status":"ok"} %s`, r.URL.Path)
	}))
	t.Cleanup(app.Close)
	c := testConfig()
	c.maxPerIP = c.maxConns
	c.rate = 1024                    // encode leaves chunks up to 512 bytes alone anyway
	c.maxDuration = 10 * time.Second // a 10-chunk page, done in half a second
	pit := newTarpit(c)
	pit.tick = 50 * time.Millisecond
	trap := httptest.NewServer(pit)
	t.Cleanup(trap.Close)

	dir := t.TempDir()
	s := site{url: map[string]string{}, home: filepath.Join(dir, "c"), trap: trap, pit: pit}
	for _, folder := range staticSites {
		s.write(t, folder+"/index.html", "home")
	}
	s.write(t, "patata-smash/game.html", "game")

	text := string(source)
	text = regexp.MustCompile(`(?m)^#(:4050 \{\n(?:#.*\n)*?)#\}\n`).ReplaceAllStringFunc(text, func(block string) string {
		return regexp.MustCompile(`(?m)^#`).ReplaceAllString(block, "")
	})
	// A LAN site is one or more "http://ADDRESS:PORT" lines and a block.
	text = regexp.MustCompile(`(?m)^(?:http://.*\n)+(?:\t.*\n)+\}\n`).ReplaceAllString(text, "")
	text = strings.Replace(text, "127.0.0.1:8899", strings.TrimPrefix(trap.URL, "http://"), 1)
	text = regexp.MustCompile(`\blocalhost:\d+`).ReplaceAllString(text, strings.TrimPrefix(app.URL, "http://"))
	text = strings.ReplaceAll(text, "/Users/grillermo/c", s.home)
	text = strings.ReplaceAll(text, "/opt/homebrew/var/log", dir)
	text = strings.Replace(text, "grace_period 10s", "grace_period 1s\n\tadmin off\n\tpersist_config off", 1)
	var held []net.Listener // all open until the last is picked, so none repeats
	text = regexp.MustCompile(`(?m)^:(\d+) \{`).ReplaceAllStringFunc(text, func(head string) string {
		port := strings.Trim(head, ": {")
		ln, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, ln)
		free := ln.Addr().(*net.TCPAddr).Port
		s.url[port] = fmt.Sprintf("http://127.0.0.1:%d", free)
		return fmt.Sprintf(":%d {", free)
	})
	for _, ln := range held {
		ln.Close()
	}
	config := filepath.Join(dir, "Caddyfile")
	if err := os.WriteFile(config, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}

	log, err := os.Create(filepath.Join(dir, "caddy.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "run", "--config", config, "--adapter", "caddyfile")
	cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME="+dir, "XDG_CONFIG_HOME="+dir, "UPLOAD_TOKEN=test", "MEDIA_ROOT="+dir)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited; log.Close() })

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if res, err := http.Get(s.url["6660"] + "/health"); err == nil {
			res.Body.Close()
			return s
		}
		select {
		case <-exited:
			deadline = time.Time{}
		default:
		}
		if time.Now().After(deadline) {
			out, _ := os.ReadFile(log.Name())
			t.Fatalf("caddy did not start:\n%s", out)
		}
	}
}

func (s site) write(t *testing.T, name, text string) {
	t.Helper()
	path := filepath.Join(s.home, name)
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fetch returns the answer to a GET, and its first n bytes (all for -1).
func fetch(t *testing.T, url string, n int64) (*http.Response, string) {
	t.Helper()
	res := get(t, url, "203.0.113.1")
	var from io.Reader = res.Body
	if n >= 0 {
		from = io.LimitReader(from, n)
	}
	body, err := io.ReadAll(from)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func trapped(res *http.Response) bool {
	return strings.Contains(res.Header.Get("X-Robots-Tag"), "noindex")
}

func TestEveryPublicSiteTrapsScannerPaths(t *testing.T) {
	s := startCaddy(t)
	ports := append([]string{}, appSites...)
	for port := range staticSites {
		ports = append(ports, port)
	}
	if len(s.url) != len(ports)+1 { // :81 is the LAN-only directory
		t.Errorf("the Caddyfile has %d sites, this test knows %d and :81", len(s.url), len(ports))
	}
	for _, port := range ports {
		for _, path := range []string{"/sys-portal", "/sys-portal/", "/sys-portal/0a1b2c3d/db-backups", "/wp-admin/", "/wp-login.php",
			"/old/INDEX.PHP", "/x.aspx", "/.env", "/.env.local", "/.git/config", "/phpmyadmin/", "/backup.sql", "/actuator/env"} {
			res, _ := fetch(t, s.url[port]+path, 16)
			if res.StatusCode != 200 || !trapped(res) {
				t.Errorf(":%s%s: %d, not trapped", port, path, res.StatusCode)
			}
			// The site's own Cache-Control (:6640, :6650) must not survive.
			if got := res.Header.Values("Cache-Control"); len(got) != 1 || !strings.HasPrefix(got[0], "no-store") {
				t.Errorf(":%s%s: Cache-Control %q", port, path, got)
			}
			res.Body.Close()
		}
		for _, path := range []string{"/", "/health", "/robots.txt", "/favicon.ico", "/api/a.php", "/uploads/a.php", "/.well-known/a.php", "/sys-portals", "/environment"} {
			if res, _ := fetch(t, s.url[port]+path, -1); trapped(res) {
				t.Errorf(":%s%s: trapped", port, path)
			}
		}
	}
	if res, _ := fetch(t, s.url["81"]+"/wp-login.php", -1); trapped(res) {
		t.Error(":81 is LAN-only and must not use the tarpit")
	}
}

func TestSitesStillAnswerAsBefore(t *testing.T) {
	s := startCaddy(t)
	s.write(t, "comunidad-antesis/public/vite/a.js", "asset")
	s.write(t, "dev_grillermo_com/uploads/a.png", "upload")
	s.write(t, "blog_grillermo_com/uploads/a.png", "upload")
	s.write(t, "cal.diy/apps/web/.next/static/a.js", "chunk")
	for _, c := range []struct {
		port, path string
		status     int
		body       string
	}{
		{"80", "/", 200, "home"},
		{"80", "/.well-known/webfinger", 200, `{"subject":"acct:hola@grillermo.com"`},
		{"6650", "/", 200, "game"},
		{"6650", "/index.html", 404, ""},
		{"6640", "/", 200, "home"},
		{"6640", "/docs/x", 404, ""},
		{"6640", "/package.json", 404, ""},
		{"8096", "/", 200, "home"},
		{"7070", "/", 200, "home"},
		{"4020", "/vite-ssr/x.js", 404, "Not Found"},
		{"4020", "/vite/a.js", 200, "asset"},
		{"7080", "/uploads/a.png", 200, "upload"},
		{"7080", "/post", 200, `{"ok":true,"status":"ok"} /post`},
		{"4330", "/uploads/a.png", 200, "upload"},
		{"4330", "/post", 200, `{"ok":true,"status":"ok"} /post`},
		{"3020", "/_next/static/a.js", 200, "chunk"},
		{"3070", "/x", 200, `{"ok":true,"status":"ok"} /x`},
		{"4326", "/x", 200, `{"ok":true,"status":"ok"} /x`},
	} {
		res, body := fetch(t, s.url[c.port]+c.path, -1)
		if res.StatusCode != c.status || !strings.HasPrefix(body, c.body) {
			t.Errorf(":%s%s: %d %.60q, want %d %q", c.port, c.path, res.StatusCode, body, c.status, c.body)
		}
	}
	if res, _ := fetch(t, s.url["6640"]+"/", -1); !strings.Contains(res.Header.Get("Cache-Control"), "s-maxage=3600") {
		t.Error(":6640 lost its Cache-Control")
	}
	res, err := http.Post(s.url["3050"]+"/upload", "text/plain", strings.NewReader("x"))
	if err != nil || res.StatusCode != 401 {
		t.Errorf(":3050 POST /upload without a token: %v, %v", res, err)
	}
}

func TestRobotsOnlyWhereThereIsNone(t *testing.T) {
	s := startCaddy(t)
	for port, folder := range staticSites {
		if res, body := fetch(t, s.url[port]+"/robots.txt", -1); res.StatusCode != 200 || body != "User-agent: *\nDisallow: /sys-portal/\n" {
			t.Errorf(":%s default: %d %q", port, res.StatusCode, body)
		}
		s.write(t, folder+"/robots.txt", "its own")
		if _, body := fetch(t, s.url[port]+"/robots.txt", -1); body != "its own" {
			t.Errorf(":%s has a robots.txt, got %q", port, body)
		}
	}
	for _, port := range appSites {
		if res, _ := fetch(t, s.url[port]+"/robots.txt", -1); res.Header.Get("X-App") != "yes" {
			t.Errorf(":%s: robots.txt did not come from the app", port)
		}
	}
}

func TestEncodeDoesNotBufferTheDrip(t *testing.T) {
	s := startCaddy(t)
	for _, port := range []string{"4020", "4025", "4040", "3020", "4050", "7070", "7080", "4330", "6660"} {
		req, _ := http.NewRequest("GET", s.url[port]+"/sys-portal/", nil)
		req.Header.Set("Accept-Encoding", "zstd, gzip")
		began := time.Now()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Header.Get("Content-Encoding"); got != "" {
			t.Errorf(":%s: compressed with %s", port, got)
		}
		io.ReadFull(res.Body, make([]byte, 512))
		first := time.Since(began)
		io.Copy(io.Discard, res.Body)
		if all := time.Since(began); first > 250*time.Millisecond || all < 400*time.Millisecond {
			t.Errorf(":%s: first chunk after %v, last after %v; want 0 and 450ms", port, first, all)
		}
		res.Body.Close()
	}
}

func TestTrapsStayOutOfAccessLogs(t *testing.T) {
	s := startCaddy(t)
	fetch(t, s.url["3200"]+"/wp-login.php", -1)
	fetch(t, s.url["3200"]+"/real-page", -1)
	path := filepath.Join(s.home, "yosubee/log/caddy_access.log")
	var log []byte
	for range 40 {
		if log, _ = os.ReadFile(path); strings.Contains(string(log), "/real-page") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(string(log), "/real-page") || strings.Contains(string(log), "/wp-login.php") {
		t.Errorf("access log should have /real-page only:\n%s", log)
	}
}

func TestWithoutTheTarpitOnlyTrapsFail(t *testing.T) {
	s := startCaddy(t)
	s.trap.Close()
	if res, _ := fetch(t, s.url["4330"]+"/wp-login.php", -1); res.StatusCode != 502 {
		t.Errorf("trap path: %d, want 502", res.StatusCode)
	}
	if res, _ := fetch(t, s.url["4330"]+"/post", -1); res.StatusCode != 200 {
		t.Errorf("real path: %d, want 200", res.StatusCode)
	}
}

// flush_interval -1 is documented to keep the upstream request going after the
// client leaves; a slot held for that long would let few bots fill the tarpit.
func TestCaddyFreesTheSlotWhenTheClientLeaves(t *testing.T) {
	s := startCaddy(t)
	s.pit.maxDuration = 80 * time.Second // a page that drips for 4 seconds
	get(t, s.url["4330"]+"/sys-portal/", "203.0.113.1").Body.Close()
	for deadline := time.Now().Add(2 * time.Second); s.pit.slots.activeConns() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("slot still taken 2s after the client left")
		}
	}
}
