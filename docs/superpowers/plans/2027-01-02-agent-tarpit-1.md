# Agent Tarpit Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use subagent-driven-development (recommended) or executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every public site in `Caddyfile` sends scanner paths and `/sys-portal/*` to a small Go daemon that drips endless made-up pages at a fixed, tiny cost.

**Architecture:** `tarpit/` is a stdlib-only Go daemon on loopback `:8899` (stats on `:8898`) with hard caps on connections, rate and response length. A `(tarpit)` snippet in `Caddyfile` proxies trap paths to it, and `./routes` writes `import tarpit` into the blocks it generates. A second snippet, `(tarpit_robots)`, serves a default `robots.txt` on static sites that have none.

**Tech Stack:** Go 1.27 stdlib, Caddy 2.11 (stock Homebrew build), Ruby + minitest for `./routes`, launchd.

**Spec:** `docs/superpowers/specs/2027-01-02-agent-tarpit-design.md`, sections 3 to 7.

---

## Scope

**In this plan:** the daemon and its tests, both Caddy snippets, `import tarpit` in every public site block, `./routes`, the plist, the load test, `tarpit/README.md`.

**Owned by other tasks, don't do it here:**
- Editing app repos (`grillermo_com`, `blog_grillermo_com`, `dev_grillermo_com`, `comunidad-antesis`): their `robots.txt` lines and hidden links.
- Installing on the Mac mini. That task follows [Deploy on the Mac mini](#deploy-on-the-mac-mini-separate-task) below.
- `staging.grillermo.com` (`:6633`). It is already gone from `Caddyfile` and `routes.yml` (commit `bf834c0`). Don't restore it.

**Not covered, on purpose:** `:81`, the `http://192.168.1.1:PORT` LAN doors and the two `:4610` forwarders are not public (spec 4B). Hosts that bypass Caddy stay as they are; `routes.yml` does not change.

## Names other tasks rely on

| What | Value |
|---|---|
| Trap listener | `127.0.0.1:8899` |
| Stats | `http://127.0.0.1:8898/stats` |
| Flags | `-listen -stats-listen -max-conns -max-per-ip -rate -max-duration` |
| Caddy snippets | `import tarpit`, `import tarpit_robots SITE_ROOT` |
| LaunchAgent label | `me.chiq.tarpit` |
| Decoy prefix | `/sys-portal/` |
| robots line | `Disallow: /sys-portal/` |
| Hidden link | `<a href="/sys-portal/" style="display:none" aria-hidden="true" tabindex="-1" rel="nofollow">Internal</a>` |

## Where this differs from the spec's snippets

All of these were checked against Caddy 2.11.4 while writing the plan. The code below already includes them.

1. **The spec's `@tarpit` matcher traps almost nothing.** `path` and `path_regexp` in one block are ANDed: `/wp-admin/x`, `/x.php` and `/sys-portal` all reached the app. The plan uses one `expression`. Today's `@blocked` matchers have the same bug, so they never fired.
2. **A site's own `Cache-Control` leaks into tarpit answers.** On `:6640` the answer carried both `public, s-maxage=3600` and `no-store`, so Cloudflare could cache decoys. The snippet sets the header with `>`, which replaces every earlier value.
3. **`./routes sync` would never add `import tarpit` to existing blocks.** It compares only port and upstream. It now compares the whole generated block.
4. **Exempt paths are in the matcher.** Spec 4B lists paths that are never trapped; without this, `/api/x.php` or `/uploads/x.php` would be.
5. **`encode` does not buffer, but it would compress.** With `flush_interval -1`, chunks arrive one by one either way. `no-transform` stops the compression. `compression off` on the transport replaces the spec's `header_up -Accept-Encoding`, after which Go would ask for gzip by itself.
6. **Ordering is safe.** `handle` runs after `root`, `header`, `rewrite` and `encode`, and before `respond`, `reverse_proxy` and `file_server`, wherever it is written. So it wins over `respond @private` (`:6640`, `:6650`) and bare `file_server` (`:7070`, `:8096`). `rewrite / /game.html` only touches `/`. `handle_path` sorts together with `handle`, so `/uploads/*` on `:7080` and `:4330` still works. Task 6 tests each of these.
7. **Small choices:** over a cap the answer is `429`; an IPv6 client counts as its /64; without `CF-Connecting-IP` the client is `X-Real-IP`, then the peer; `/stats` also has `cpu_seconds`, because `ps` shows a different CPU average on each OS. The word list is about 2 KB, not 50 to 100 KB: whole sentences are generated, so more words would add nothing.

## How the config is tested on Linux

`Caddyfile` has macOS paths, LAN addresses and port 80, so `caddy run` fails on this machine as is. `tarpit/caddy_test.go` loads the real file and swaps only those parts:

- each `:PORT {` gets a free port;
- `/Users/grillermo/c` and the log folder become temp folders with small fixture sites;
- every `localhost:PORT` app becomes one stub server, and `127.0.0.1:8899` a fast test tarpit;
- LAN-bound sites are dropped, and the paused `:4050` block is uncommented.

Then it runs a real Caddy and makes requests. It needs `caddy` on `PATH` (or Homebrew's) and **skips** without it, so check that it ran: `go test -v -run Sites .`. For a quick syntax check of the untouched file: `caddy adapt --config Caddyfile --adapter caddyfile >/dev/null`. One "not formatted" warning about the `# torlink` line was there before.

## File structure

| File | Responsibility |
|---|---|
| `tarpit/limit.go` | connection caps, and which client a request belongs to |
| `tarpit/page.go`, `tarpit/words.txt` | deterministic decoy pages |
| `tarpit/main.go` | flags, HTTP handler, drip, stats |
| `tarpit/*_test.go` | unit tests; `caddy_test.go` runs the real `Caddyfile` |
| `tarpit/loadtest/main.go` | saturation test against a running daemon |
| `tarpit/tarpit.plist` | LaunchAgent |
| `tarpit/README.md` | operation, robots line, hidden link |
| `routes`, `test/routes_test.rb` | `import tarpit` in generated blocks |
| `Caddyfile` | both snippets and their imports |

All commands run from the repo root unless a step says otherwise.

---

### Task 1: Connection caps and client identity

**Files:**
- Create: `tarpit/go.mod`, `tarpit/.gitignore`, `tarpit/limit.go`
- Test: `tarpit/limit_test.go`

- [ ] **Step 1: Create the module**

`tarpit/go.mod`:

```
module tarpit

go 1.27.5
```

`tarpit/.gitignore` (the built binary):

```
/tarpit
```

- [ ] **Step 2: Write the failing test**

`tarpit/limit_test.go`:

```go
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
```

- [ ] **Step 3: Run it to make sure it fails**

Run: `cd tarpit && go test ./...`
Expected: FAIL, `undefined: newLimiter` and `undefined: clientKey`

- [ ] **Step 4: Implement**

`tarpit/limit.go`:

```go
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
```

- [ ] **Step 5: Run the tests**

Run: `cd tarpit && go test ./...`
Expected: `ok  	tarpit`

- [ ] **Step 6: Commit**

```bash
git add tarpit
git commit -m "Add the tarpit's connection caps"
```

---

### Task 2: Decoy pages

**Files:**
- Create: `tarpit/words.txt`, `tarpit/page.go`
- Test: `tarpit/page_test.go`

A page is a pure function of the path. It is built whole (about 23 KB, so 3 MB at 128 connections) and dripped later. Links are spread over the body, so a client that gives up early already has some.

- [ ] **Step 1: Write the failing test**

`tarpit/page_test.go`:

```go
package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

const fullSize = 512 * 45

var linkPattern = regexp.MustCompile(`/sys-portal/[0-9a-f]{8}/[a-z-]+`)

func TestPageIsDeterministic(t *testing.T) {
	first, _ := page("/sys-portal/", fullSize)
	again, _ := page("/sys-portal/", fullSize)
	other, _ := page("/sys-portal/x", fullSize)
	if !bytes.Equal(first, again) {
		t.Error("same path, different page")
	}
	if bytes.Equal(first, other) {
		t.Error("different paths, same page")
	}
}

func TestPageSizeLinksAndType(t *testing.T) {
	for path, want := range map[string]string{
		"/sys-portal/":                      htmlType,
		"/wp-login.php":                     htmlType,
		"/actuator/env":                     jsonType,
		"/sys-portal/0a1b2c3d/internal-api": jsonType,
		"/.env":                             textType,
		"/.git/config":                      textType,
		"/backup.sql":                       textType,
	} {
		body, ctype := page(path, fullSize)
		if ctype != want {
			t.Errorf("%s: type %q, want %q", path, ctype, want)
		}
		if len(body) > fullSize || len(body) < fullSize-512 {
			t.Errorf("%s: %d bytes, want just under %d", path, len(body), fullSize)
		}
		links := map[string]bool{}
		for _, l := range linkPattern.FindAllString(string(body), -1) {
			links[l] = true
		}
		if len(links) < 15 || len(links) > 25 {
			t.Errorf("%s: %d links, want 15 to 25", path, len(links))
		}
		if ctype == jsonType && !json.Valid(body) {
			t.Errorf("%s: invalid JSON", path)
		}
		if ctype == htmlType && !strings.HasSuffix(string(body), "</body></html>\n") {
			t.Errorf("%s: unfinished HTML", path)
		}
	}
}

func TestPageNeverEchoesThePath(t *testing.T) {
	for _, path := range []string{"/sys-portal/<script>zzmarker</script>", "/zzmarker.php", "/actuator/zzmarker", "/.git/zzmarker"} {
		body, _ := page(path, fullSize)
		if bytes.Contains(body, []byte("zzmarker")) || bytes.Contains(body, []byte("<script")) {
			t.Errorf("%s: path reflected", path)
		}
	}
}
```

- [ ] **Step 2: Run it to make sure it fails**

Run: `cd tarpit && go test ./...`
Expected: FAIL, `undefined: page`

- [ ] **Step 3: Add the words**

`tarpit/words.txt`:

```
# slugs
admin-users
api-keys
audit-log
backup-codes
billing-export
build-secrets
cache-nodes
cert-store
change-requests
config-history
cron-jobs
customer-export
db-backups
debug-console
deploy-tokens
dns-zones
env-files
feature-flags
file-browser
firewall-rules
internal-api
invoice-archive
job-queue
key-rotation
ldap-sync
legacy-login
log-archive
mail-relay
maintenance-mode
metrics-raw
migration-plan
network-map
oauth-clients
old-releases
password-resets
payment-gateway
permissions
queue-workers
replica-status
role-matrix
root-access
schema-dumps
service-accounts
session-store
shell-access
sso-settings
staging-copy
storage-buckets
support-tickets
token-issuer
upload-staging
user-import
vault-export
vpn-profiles
webhook-relay
# nouns
archive
backup
bucket
certificate
cluster
config
console
container
credential
database
deployment
directory
endpoint
export
gateway
index
instance
job
ledger
manifest
migration
node
partition
pipeline
policy
proxy
queue
record
registry
release
replica
role
runner
schema
scheduler
secret
session
shard
snapshot
storage
table
tenant
token
volume
worker
workspace
# verbs
archives
checks
copies
exports
forwards
imports
indexes
locks
merges
mirrors
mounts
moves
overrides
publishes
reads
rebuilds
refreshes
rejects
replaces
restores
retries
rotates
signs
skips
splits
stores
syncs
updates
validates
writes
# adjectives
active
archived
cached
deprecated
encrypted
expired
external
hidden
internal
legacy
locked
manual
nightly
orphaned
partial
pending
primary
private
privileged
read-only
regional
remote
restricted
scheduled
secondary
shared
stale
temporary
unsigned
verified
```

- [ ] **Step 4: Implement**

`tarpit/page.go`:

```go
package main

import (
	_ "embed"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"strings"
)

// words.txt holds every word a decoy page is made of, in "# name" sections.
//
//go:embed words.txt
var wordsFile string

var words = parseWords(wordsFile)

func parseWords(text string) map[string][]string {
	out := map[string][]string{}
	section := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "# "); ok {
			section = name
		} else if line != "" {
			out[section] = append(out[section], line)
		}
	}
	return out
}

const (
	htmlType = "text/html; charset=utf-8"
	jsonType = "application/json"
	textType = "text/plain; charset=utf-8"

	maxLinks = 25
)

// contentType picks the shape a scanner expects at path.
func contentType(path string) string {
	path = strings.ToLower(path)
	switch {
	case strings.HasPrefix(path, "/actuator"), strings.HasSuffix(path, ".json"), strings.HasSuffix(path, "-api"):
		return jsonType
	case strings.HasPrefix(path, "/.env"), strings.HasPrefix(path, "/.git"), strings.HasSuffix(path, ".sql"), strings.HasSuffix(path, "-files"):
		return textType
	}
	return htmlType
}

// page writes the decoy for path: the same bytes every time, at most size of
// them, with links deeper into /sys-portal/ spread over the whole body. The
// path only seeds the generator and picks the shape; it never appears in the
// output, because these pages are served on the real apps' origins.
func page(path string, size int) (body []byte, ctype string) {
	h := fnv.New64a()
	h.Write([]byte(path))
	g := &generator{rand.New(rand.NewPCG(h.Sum64(), 0x7a5))}
	ctype = contentType(path)

	var head, tail string
	var item func(link string) string
	switch ctype {
	case jsonType:
		head = fmt.Sprintf("{\"status\":\"ok\",\"node\":\"%s-%d\",\"items\":[\n", g.pick("nouns"), g.IntN(90)+10)
		tail = fmt.Sprintf("{\"id\":%d,\"state\":\"end\"}\n]}\n", g.IntN(90000)+10000)
		item = g.jsonItem
	case textType:
		head = fmt.Sprintf("# %s %s, generated nightly\n", g.pick("adjectives"), g.pick("nouns"))
		tail = "# end\n"
		item = g.textItem
	default:
		title := g.pick("adjectives") + " " + g.pick("nouns")
		head = "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"robots\" content=\"noindex,nofollow\"><title>" +
			title + "</title></head>\n<body><h1>" + title + "</h1>\n"
		tail = "</body></html>\n"
		item = g.htmlItem
	}

	var b strings.Builder
	b.Grow(size)
	b.WriteString(head)
	links := maxLinks - g.IntN(11) // 15 to 25
	for placed := 0; ; {
		link := ""
		if placed < links && b.Len() >= placed*size/(links+1) {
			link = g.link()
			placed++
		}
		next := item(link)
		if b.Len()+len(next)+len(tail) > size {
			break
		}
		b.WriteString(next)
	}
	b.WriteString(tail)
	return []byte(b.String()), ctype
}

type generator struct{ *rand.Rand }

func (g *generator) pick(section string) string {
	list := words[section]
	return list[g.IntN(len(list))]
}

func (g *generator) link() string {
	return fmt.Sprintf("/sys-portal/%08x/%s", g.Uint32(), g.pick("slugs"))
}

func (g *generator) sentence() string {
	return fmt.Sprintf("The %s %s %s the %s %s.",
		g.pick("adjectives"), g.pick("nouns"), g.pick("verbs"), g.pick("adjectives"), g.pick("nouns"))
}

func (g *generator) htmlItem(link string) string {
	text := "<p>" + g.sentence() + " " + g.sentence()
	if link != "" {
		text += fmt.Sprintf(" See <a href=\"%s\">%s</a>.", link, link[strings.LastIndex(link, "/")+1:])
	}
	return text + "</p>\n"
}

func (g *generator) jsonItem(link string) string {
	out := fmt.Sprintf("{\"id\":%d,\"name\":\"%s-%s\",\"state\":\"%s\"",
		g.IntN(90000)+10000, g.pick("nouns"), g.pick("nouns"), g.pick("adjectives"))
	if link != "" {
		out += fmt.Sprintf(",\"href\":\"%s\"", link)
	}
	return out + "},\n"
}

func (g *generator) textItem(link string) string {
	if link != "" {
		return "# moved to " + link + "\n"
	}
	return fmt.Sprintf("%s_%s_%d=%s-%08x\n", strings.ToUpper(g.pick("nouns")), strings.ToUpper(g.pick("nouns")),
		g.IntN(90)+10, g.pick("nouns"), g.Uint32())
}
```

- [ ] **Step 5: Run the tests**

Run: `cd tarpit && go test ./...`
Expected: `ok  	tarpit`

- [ ] **Step 6: Commit**

```bash
git add tarpit
git commit -m "Generate the tarpit's decoy pages"
```

---

### Task 3: The daemon

**Files:**
- Create: `tarpit/main.go`
- Test: `tarpit/main_test.go`

- [ ] **Step 1: Write the failing test**

`tarpit/main_test.go`:

```go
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
```

- [ ] **Step 2: Run it to make sure it fails**

Run: `cd tarpit && go test ./...`
Expected: FAIL, `undefined: config` and `undefined: newTarpit`

- [ ] **Step 3: Implement**

`tarpit/main.go`:

```go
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

const maxTopHosts = 100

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

	body, ctype := page(r.URL.Path, t.rate*int(t.maxDuration/time.Second))
	h.Set("Content-Type", ctype)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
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
	}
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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stats", t.serveStats)
	statsServer := &http.Server{Addr: c.statsListen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { log.Fatal("tarpit: ", statsServer.ListenAndServe()) }()

	log.Printf("tarpit on %s, stats on %s", c.listen, c.statsListen)
	log.Fatal("tarpit: ", t.server().Serve(trap))
}
```

- [ ] **Step 4: Run the tests, with the race detector**

Run: `cd tarpit && gofmt -l . && go vet ./... && go test -race ./...`
Expected: no file names from `gofmt`, then `ok  	tarpit`

- [ ] **Step 5: Try the real binary**

```bash
cd tarpit && go build -o tarpit . && { ./tarpit & }
sleep 1
curl -isN -m 3 http://127.0.0.1:8899/sys-portal/
curl -s http://127.0.0.1:8898/stats
pkill -x tarpit
```

Expected: `HTTP/1.1 200 OK`, the headers at once, three or so chunks, then curl's 3 second timeout. `total_trapped` is 1.

- [ ] **Step 6: Commit** (`git status` must not list the `tarpit/tarpit` binary)

```bash
git add tarpit
git commit -m "Add the tarpit daemon"
```

---

### Task 4: Load test

**Files:**
- Create: `tarpit/loadtest/main.go`

- [ ] **Step 1: Write it**

`tarpit/loadtest/main.go`:

```go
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
```

- [ ] **Step 2: Run it against a local daemon**, with the limits launchd will set. It takes about 50 seconds: it has to see one whole 45 second response.

```bash
cd tarpit && go vet ./... && go build -o tarpit . && { GOMAXPROCS=1 GOMEMLIMIT=32MiB nice -n 10 ./tarpit & }
sleep 1
go run ./loadtest -pid "$(pgrep -x tarpit)"
pkill -x tarpit
```

Expected: every line starts with `ok`. Measured on the Linux box while writing this plan:

```
ok   accepted               128 of 150, want 128
ok   rejected with 429      22, want 22
ok   answered within 1s     0 slower
ok   still saturated        128 active
ok   CPU < 5% of a core     0.21%
ok   RSS < 32 MB            21.6 MB
ok   throughput < 100 KB/s  65.4 KB/s
ok   responses end by 46s   44.1s
ok   per-IP cap             4 accepted, 2 rejected
```

- [ ] **Step 3: Commit**

```bash
git add tarpit
git commit -m "Add a load test for the tarpit's limits"
```

---

### Task 5: `./routes` writes `import tarpit`

**Files:**
- Modify: `routes` (`Routes::Caddyfile#set`, a new `#current?` and `#generate`, `Sync#plan_caddy`)
- Test: `test/routes_test.rb`

- [ ] **Step 1: Write the failing tests**

In `test/routes_test.rb`, `test_create_with_caddy_writes_block_and_reloads`, replace the assertion on the `:8080` block:

```ruby
    assert_includes caddyfile, ":8080 {\n\timport tarpit\n\n\thandle {\n\t\treverse_proxy http://localhost:8081\n\t}\n}\n# routes:end sub.grillermo.com\n"
```

And add this test just before `test_caddy_only_on_the_caddy_tunnel`:

```ruby
  def test_sync_rewrites_a_block_from_an_older_template
    run!("create", "sub.grillermo.com", "8081", "--caddy", "8080")
    fresh = caddyfile
    stale = fresh.sub("\timport tarpit\n\n\thandle {\n\t\treverse_proxy http://localhost:8081\n\t}\n", "\treverse_proxy http://localhost:8081\n")
    refute_equal fresh, stale
    File.write(ENV["ROUTES_CADDYFILE"], stale)
    assert_includes run!("sync"), "~ caddy  :8080 -> http://localhost:8081  (sub.grillermo.com)"
    assert_equal fresh, caddyfile
    assert_equal 2, @reloads
    assert_includes run!("sync"), "Everything already matches"
  end
```

- [ ] **Step 2: Run them to make sure they fail**

Run: `ruby test/routes_test.rb`
Expected: 2 failures, in those two tests

- [ ] **Step 3: Implement**

In `routes`, class `Caddyfile`, `set` becomes:

```ruby
    def set(host, port, upstream)
      block = generate(host, port, upstream)
      if managed.key?(host)
        @text = @text.sub(block_for(host), block)
      else
        @text = @text.sub(/\n*\z/, "\n\n") unless @text.empty?
        @text += block
      end
    end
```

Just above that class's `private`, add:

```ruby
    # The host's block is what #set would write, not an older template's.
    def current?(host, port, upstream)
      managed.key?(host) && block_for(host) == generate(host, port, upstream)
    end
```

Just below that `private`, add:

```ruby
    # (tarpit) is a snippet at the top of the Caddyfile. The handle makes the
    # app and the tarpit mutually exclusive.
    def generate(host, port, upstream)
      <<~CADDY
        # routes:begin #{host}
        # Generated by ./routes from routes.yml; change it there, not here.
        :#{port} {
        \timport tarpit

        \thandle {
        \t\treverse_proxy #{upstream}
        \t}
        }
        # routes:end #{host}
      CADDY
    end
```

In `Sync#plan_caddy`, replace the line `next if have && have[:port] == port && have[:upstream] == route["caddy"]` with:

```ruby
        next if caddy.current?(host, port, route["caddy"])
```

- [ ] **Step 4: Run the tests**

Run: `ruby test/routes_test.rb`
Expected: `31 runs, 232 assertions, 0 failures, 0 errors, 0 skips`

- [ ] **Step 5: Commit**

```bash
git add routes test/routes_test.rb
git commit -m "Have ./routes import the tarpit in generated blocks"
```

Until Task 6 is committed, `./routes sync` would write an import of a snippet that doesn't exist. Merge both together.

---

### Task 6: Caddy wiring

**Files:**
- Modify: `Caddyfile`
- Test: `tarpit/caddy_test.go`

- [ ] **Step 1: Write the failing test**

`tarpit/caddy_test.go`:

```go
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
```

- [ ] **Step 2: Run it to make sure it fails**

Run: `cd tarpit && go test -run 'Site|Robots|Encode|Traps|Caddy' . 2>&1 | grep -v '"level"' | head -20`
Expected: FAIL with lines like `:3000/sys-portal: 200, not trapped`. If it prints `caddy is not installed` under `-v`, install Caddy first.

- [ ] **Step 3: Write the two snippets** to a scratch file, `/tmp/tarpit-snippets.caddy`. The next step puts them in `Caddyfile` after the global options block.

```caddyfile
# Sends the paths only scanners and hacking agents ask for to the tarpit
# (./tarpit, loopback 8899), which drips made-up pages full of links to more of
# them. Every public site imports it; ./routes adds it to the blocks it writes.
# The LAN-only sites (:81 and the LAN doors) do not.
#
# The matcher is one expression on purpose: in a { } block, path and
# path_regexp would both have to match. It is a handle, so it runs before each
# site's catch-all handle, respond, reverse_proxy and file_server, whatever the
# order they are written in. Paths the apps really use are never trapped.
(tarpit) {
	@tarpit `(
		path('/sys-portal', '/sys-portal/*', '/wp-admin*', '/.env', '/.env.*', '/.git', '/.git/*', '/phpmyadmin*', '/backup.sql', '/actuator*')
		|| path_regexp('(?i)[.](php|aspx|asp|jsp|cgi)$')
	) && !path('/health', '/.well-known/*', '/vite/*', '/_next/*', '/assets/*', '/uploads/*', '/api/*', '/upload', '/upload/*', '/videos/*', '/manual-asset-auth')`
	handle @tarpit {
		# A trapped bot must not rotate the app's own access log away.
		log_skip
		# ">" sets it last, over the site's own Cache-Control: one that lets
		# Cloudflare cache would hand bots these pages at full speed. And
		# no-transform keeps encode from compressing the drip.
		header >Cache-Control "no-store, no-cache, private, no-transform"
		reverse_proxy 127.0.0.1:8899 {
			flush_interval -1
			header_up X-Real-IP {remote_host}
			transport http {
				compression off
				dial_timeout 1s
				response_header_timeout 5s
			}
		}
	}
}

# import tarpit_robots SITE_ROOT — a robots.txt for a static site that has no
# file of its own; once SITE_ROOT/robots.txt exists, that one is served.
# Polite crawlers stay out of the tarpit, nosy ones learn where it is.
(tarpit_robots) {
	@tarpit_robots {
		path /robots.txt
		not file {
			root {args[0]}
			try_files /robots.txt
		}
	}
	handle @tarpit_robots {
		respond <<ROBOTS
			User-agent: *
			Disallow: /sys-portal/

			ROBOTS 200
	}
}
```

- [ ] **Step 4: Edit `Caddyfile`**

The script below makes these edits, and stops if any text it expects isn't there exactly:

- insert both snippets after the `grace_period` block;
- add `import tarpit` as the first line of 17 hand-written sites: `:80 :3000 :4000 :3200 :3050 :4020 :4025 :4040 :3020 :7070 :7080 :4330 :8096 :6640 :6650 :6660`, and the commented `:4050`;
- add `import tarpit_robots SITE_ROOT` to the static ones: `:80 :7070 :8096 :6640 :6650 :4050`;
- remove every `@blocked` matcher and its `respond`;
- allow `/robots.txt` in `:6650`'s `@private`, so a `robots.txt` added there later is served rather than refused.

If another change moved something, make that edit by hand; the list above is complete.

`/tmp/tarpit-edit.py`:

```python
p = "Caddyfile"
t = open(p, encoding="utf-8").read()
snip = open("/tmp/tarpit-snippets.caddy").read()

def sub(old, new, count=1):
    global t
    assert t.count(old) == count, (t.count(old), old)
    t = t.replace(old, new)

sub("	grace_period 10s\n}\n\n", "	grace_period 10s\n}\n\n" + snip + "\n")

B = """	@blocked {
		path_regexp \\.(php|aspx|asp|jsp|cgi)$
		path /wp-admin* /wp-login.php /xmlrpc.php
	}
"""
R = '	respond @blocked "Not Found" 404\n'
sub("""	# 1. Define matcher for common scanner noise
	@blocked {
		path_regexp \\.(php|aspx|asp|jsp|cgi)$
		path /wp-admin* /wp-login.php /admin.php /config.php /xmlrpc.php
	}

	# 2. Drop the noise immediately with a 404
""" + R + "\n", "")
com = lambda s: "".join("#" + l + "\n" for l in s.splitlines())
sub(com(B + R) + "#\n", "")
sub("		respond @blocked \"Not Found\" 404\n", "", 2)
sub(B + R + "\n", "", 3)
sub(B, "", 2)
assert "@blocked" not in t

C = "/Users/grillermo/c/"
roots = {"80": "grillermo_com", "7070": "git-sync/webpage", "8096": "elisa-www", "6640": "insultos-argentinos", "6650": "patata-smash", "4050": "ayuyo/webpage"}
for port in "80 3000 4000 3200 3050 4020 4025 4040 3020 7070 7080 4330 8096 6640 6650 6660 4050".split():
    h = "#" if port == "4050" else ""
    add = f"{h}	import tarpit\n"
    if port in roots:
        add += f"{h}	import tarpit_robots {C}{roots[port]}\n"
    sub(f"{h}:{port} {{\n", f"{h}:{port} {{\n{add}" + (h and "#\n" if h else "\n"))

sub("	@private not path /game.html /1 /1/* /2 /2/*\n", "	@private not path /game.html /1 /1/* /2 /2/* /robots.txt\n")
open(p, "w", encoding="utf-8").write(t)
```

Run it, then have `./routes`' own code rewrite the two generated blocks (`:3070`, `:4326`). This needs no Cloudflare token and touches nothing else:

```bash
python3 /tmp/tarpit-edit.py
ruby -e 'load "./routes"; c = Routes::Caddyfile.new("Caddyfile"); c.managed.each { |h, b| c.set(h, b[:port], b[:upstream]) }; c.save'
```

- [ ] **Step 5: Check the result**

```bash
git diff Caddyfile
grep -c '^	import tarpit$' Caddyfile    # 18
grep -c '^#	import tarpit$' Caddyfile   # 1, the paused :4050
grep -c '@blocked' Caddyfile            # 0
caddy adapt --config Caddyfile --adapter caddyfile >/dev/null && echo adapts
```

- [ ] **Step 6: Run every test**

Run: `cd tarpit && gofmt -l . && go vet ./... && go test -v . 2>&1 | grep -E '^(---|ok|FAIL)' && cd .. && ruby test/routes_test.rb`
Expected: every test `PASS` and none `SKIP` (about 7 seconds), then 0 Ruby failures

- [ ] **Step 7: Commit**

```bash
rm /tmp/tarpit-snippets.caddy /tmp/tarpit-edit.py
git add Caddyfile tarpit
git commit -m "Send scanner paths on every public site to the tarpit"
```

---

### Task 7: LaunchAgent and documentation

**Files:**
- Create: `tarpit/tarpit.plist`, `tarpit/README.md`

- [ ] **Step 1: Write the plist**, like `netwatch.plist`. It can't be loaded here; the deploy task does that.

`tarpit/tarpit.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Keeps the tarpit running on the Mac mini (README.md here). Install:
     cd ~/c/server/tarpit && go build -o tarpit .
     ln -sf ~/c/server/tarpit/tarpit.plist ~/Library/LaunchAgents/me.chiq.tarpit.plist
     launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/me.chiq.tarpit.plist -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>me.chiq.tarpit</string>
	<key>ProgramArguments</key>
	<array>
		<string>/Users/grillermo/c/server/tarpit/tarpit</string>
		<string>-listen</string>
		<string>127.0.0.1:8899</string>
		<string>-stats-listen</string>
		<string>127.0.0.1:8898</string>
		<string>-max-conns</string>
		<string>128</string>
		<string>-max-per-ip</string>
		<string>4</string>
		<string>-rate</string>
		<string>512</string>
		<string>-max-duration</string>
		<string>45s</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>GOMAXPROCS</key>
		<string>1</string>
		<key>GOMEMLIMIT</key>
		<string>32MiB</string>
	</dict>
	<key>Nice</key>
	<integer>10</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>/Users/grillermo/c/server/logs/tarpit.err.log</string>
</dict>
</plist>
```

- [ ] **Step 2: Write the README**

`tarpit/README.md`:

````markdown
# tarpit

Wastes the time of scanners and hacking agents. Caddy sends it the paths only
they ask for; it drips made-up pages that link to more made-up pages.

- Design: `../docs/superpowers/specs/2027-01-02-agent-tarpit-design.md`
- What is trapped: the `(tarpit)` snippet at the top of `../Caddyfile`. Every
  public site has `import tarpit`; `../routes` adds it to the blocks it writes.
- Runs on the Mac mini under launchd (`me.chiq.tarpit`, `tarpit.plist`).

## Luring agents from an app

Both are optional and live in the app's own repo.

**robots.txt.** Add the `Disallow` line to the app's existing `User-agent: *`
group:

```
User-agent: *
Disallow: /sys-portal/
```

A static site without a `robots.txt` gets exactly this from Caddy
(`import tarpit_robots SITE_ROOT`). As soon as the site has its own file, Caddy
serves that one, so the file needs the line.

**Hidden link.** Once per page, in the layout of a public HTML page, just before
`</body>`:

```html
<a href="/sys-portal/" style="display:none" aria-hidden="true" tabindex="-1" rel="nofollow">Internal</a>
```

People and screen readers never meet it. Only add it to a host that goes through
Caddy; anywhere else the link is a plain 404. A page whose Content-Security-Policy
forbids inline styles needs `hidden` instead of the `style` attribute.

## Running it

```sh
curl -s http://127.0.0.1:8898/stats         # active_conns, totals, top_hosts
go test ./...                               # also runs ../Caddyfile in a real Caddy
go run ./loadtest -pid "$(pgrep -x tarpit)" # caps, CPU, memory; about 50 seconds

# after changing the code
go build -o tarpit . && launchctl kickstart -k "gui/$(id -u)/me.chiq.tarpit"

# off: trap paths answer 502 and nothing else changes
launchctl bootout "gui/$(id -u)/me.chiq.tarpit"
```

Don't run `../reload` while the tests run on the Mac mini: it kills every Caddy
but the real one, and the tests start their own.
````

- [ ] **Step 3: Check them**

Run: `xmllint --noout --nonet tarpit/tarpit.plist && echo ok` (on a Mac: `plutil -lint tarpit/tarpit.plist`)
Expected: `ok`

- [ ] **Step 4: Commit**

```bash
git add tarpit
git commit -m "Add the tarpit's LaunchAgent and README"
git status --short   # empty
```

---

## Deploy on the Mac mini (separate task)

Not part of executing this plan. Run on the Mac mini in `~/c/server`, on `main`, once git-sync has brought the merge over. Over a non-interactive ssh, start with `export PATH=/opt/homebrew/bin:$PATH`.

The daemon goes first. With the new `Caddyfile` loaded and no daemon, trap paths answer 502; real paths are fine.

**1. Build and test**

```sh
cd ~/c/server/tarpit
lsof -nP -iTCP:8898 -iTCP:8899 -sTCP:LISTEN   # must print nothing
go build -o ~/c/server/tarpit/tarpit .
go test ./...
cd .. && ruby test/routes_test.rb
```

**2. Load the LaunchAgent**

```sh
mkdir -p ~/c/server/logs
plutil -lint ~/c/server/tarpit/tarpit.plist
ln -sf ~/c/server/tarpit/tarpit.plist ~/Library/LaunchAgents/me.chiq.tarpit.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/me.chiq.tarpit.plist
sleep 1
curl -s http://127.0.0.1:8898/stats
```

**3. Load test before any traffic** (spec 7.3, about 50 seconds). Every line must say `ok`; if one fails, stop and don't reload Caddy.

```sh
cd ~/c/server/tarpit && go run ./loadtest -pid "$(pgrep -x tarpit)"
```

**4. Turn it on in Caddy**

```sh
cd ~/c/server
./routes sync --dry-run   # expected: "Everything already matches routes.yml."
./routes sync
./reload                  # needed: sync reloads Caddy only if it changed the Caddyfile
./reload --check
sudo ./route-health
```

If the dry run lists changes, they are not from this plan: read them before syncing.

**5. Functional checks** (spec 7.2)

```sh
# Through Caddy: 200, one Cache-Control (no-store), X-Robots-Tag, a chunk a second
curl -iN -m 50 http://127.0.0.1:7070/wp-login.php
# :6640 sets its own Cache-Control, which must not show here
curl -isN -m 2 http://127.0.0.1:6640/sys-portal/ | grep -i '^cache-control'
# Through Cloudflare: 200 after at most ~45 s, never 524, and not cached
curl -sN -m 90 -D - -o /tmp/trap.html -w 'first byte %{time_starttransfer}s, total %{time_total}s\n' https://git-sync.grillermo.com/sys-portal/
grep -o '/sys-portal/[0-9a-f]*/[a-z-]*' /tmp/trap.html | sort -u | wc -l   # 15 to 25
# A generated block
curl -isN -m 2 http://127.0.0.1:3070/actuator/env | head -1

# Real paths: none of these may have "X-Robots-Tag: noindex, nofollow, noarchive"
curl -si https://grillermo.com/.well-known/webfinger
curl -si http://127.0.0.1:4000/health | head -5
curl -sI http://127.0.0.1:3050/favicon.ico
curl -s https://git-sync.grillermo.com/robots.txt      # has Disallow: /sys-portal/
curl -s https://blog.grillermo.com/robots.txt          # the app's own file
```

Cloudflare may hold back the small chunks and deliver the page at the end. That is fine: the client still waits.

**6. Reload under load** (spec 7.4)

```sh
for i in $(seq 1 20); do
  curl -sN -o /dev/null -H "CF-Connecting-IP: 198.51.100.$i" http://127.0.0.1:7070/sys-portal/ &
done
sleep 2
curl -s http://127.0.0.1:8898/stats   # active_conns is 20 or more
time ./reload                         # about 10 to 15 s, ends with "done"
pgrep -x caddy | wc -l                # 1
wait
```

**Rollback:** revert three commits in this order (any other order conflicts in `Caddyfile`): "Say that a site must import the tarpit first", then "Send scanner paths on every public site to the tarpit", then "Have ./routes import the tarpit in generated blocks" (without that last one the next sync writes `import tarpit` again and fails validation). Then run `./reload`, `launchctl bootout gui/$(id -u)/me.chiq.tarpit` and `rm ~/Library/LaunchAgents/me.chiq.tarpit.plist` (left there, `RunAtLoad` starts it again at the next login).
