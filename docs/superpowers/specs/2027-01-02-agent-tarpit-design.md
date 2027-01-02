# Agent Tarpit for Mac Mini Caddy Apps — Research & Design Spec

**Date:** 2027-01-02
**Scope:** Research open-source HTTP tarpit / anti-agent tools and specify a CPU-efficient tarpit exposed by every public Caddy app on the Mac Mini (`~/c/server`).
**Status:** Proposal for review (no code or config changes yet).

---

## 1. Goal & Constraints

Automated hacking and reconnaissance agents probe public endpoints on the Mac Mini looking for admin panels, leaked configs, PHP/WordPress targets, and exploitable routes. The goal is to expose a **never-ending, generated-content tarpit** on every Caddy-served site to waste an agent's time and context budget while keeping the Mac Mini's real apps completely unaffected.

Hard constraints from this environment (`~/c/server`):

- **CPU & RAM headroom:** The Mac Mini runs ~40 services (Rails/Puma, Go, FastAPI, Next.js, Postgres, Redis, Caddy, `cloudflared`). The tarpit must never be able to starve real apps, even under a bot swarm.
- **Uplink budget:** `Caddyfile` notes the Mac Mini's uplink is **~107 Mbit/s** (far narrower than its downlink). Unbounded fast page generation would saturate egress and drop the Cloudflare tunnel.
- **Caddy reload safety:** `Caddyfile` sets global `grace_period 10s` because long-lived connections once wedged `./reload`. `./reload` also expects Homebrew's Caddy binary at `/opt/homebrew/opt/caddy/bin/caddy` managed by `launchd` (`com.grillermo.caddy`).
- **Cloudflare Tunnel in front:** Every public site on `macmini-production` sits behind Cloudflare Tunnel (`cloudflared`), which enforces ~100 s origin timeouts and response buffering rules.
- **Generated Caddy blocks:** `./routes` owns everything between `# routes:begin` and `# routes:end` in `Caddyfile`, so any per-site Caddy integration must survive `./routes sync`.

---

## 2. Survey of Open-Source Tools

Every tool below was verified directly against its project page or repository on 2027-01-02. Claims without a published measurement on the project page are explicitly marked as unverified/unpublished.

| Tool | Type | Language | License | Last release / push | macOS support | Caddy integration | CPU & memory cost (verified vs. unpublished) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **[Anubis](https://github.com/TecharoHQ/anubis)** (`TecharoHQ/anubis`) | Proof-of-work gate (SHA-256) | Go | MIT | `v1.29.1` (2026-12-20); pushed 2027-01-02 | Builds natively with Go (no official Homebrew formula) | Reverse proxy *between* Caddy and each backend (one instance per service per official docs) | **Sourced:** docs budget ~128–160 MB RAM per instance; PoW runs on client (JS/WASM), server validates tokens, though high-traffic sites have reported CPU spikes under heavy challenge validation. |
| **[Nepenthes](https://zadzmo.org/code/nepenthes/)** (`zadzmo.org`) | Infinite Markov link maze + slow drip-feed | Lua 5.4 + luarocks | MIT (3rd-party deps MIT/X11 as of v2.0) | `v2.8` (page modified 2026-10-08) | Docker or manual Lua 5.4 + native rocks (`cqueues`/`lua-http`); official guides target Alpine, Debian, FreeBSD | `reverse_proxy` with `flush_interval -1` | **Sourced:** in-memory corpus since v2.0 (40× faster than SQLite, several seconds startup training for ~60k lines). Project page explicitly warns: *"YOU ARE LIKELY TO EXPERIENCE SIGNIFICANT CONTINUOUS CPU LOAD"* and *"trivially easy to misconfigure in a way that can take your server offline."* |
| **[iocaine](https://git.madhouse-project.org/iocaine/iocaine)** (`madhouse-project`) | Infinite Markov garbage maze + Roto scripting + optional PoW | Rust (MSRV 1.88) | MIT | `v3.6.0` (2026-11-13); updated 2026-12-19 | Builds via `cargo` on macOS (no Homebrew bottle) | `reverse_proxy` from Caddy (routes unwanted visitors into maze) | **Sourced (qualitative):** README states garbage generation is *"pretty much on par with serving a static file from the filesystem."* No formal CPU/RAM benchmark figures published on the repo. No built-in global egress byte/s cap verified. |
| **[Quixotic + linkmaze](https://marcusb.org/hacks/quixotic.html)** (`marcusb.org`) | Offline static Markov rewriter (`quixotic`) + dynamic flat-path link maze (`linkmaze`) | Rust | MIT | `v0.12` (published 2024-12-26; page updated 2025-03-28) | Builds via `cargo` on macOS | `reverse_proxy` with path rewrite (only accepts flat `/file.html`, 404s on subdirectories) | **Unpublished:** no CPU, RAM, or concurrency figures published; no built-in drip-feed throttling or connection limits documented on the project page. |
| **[caddy-defender](https://github.com/JasonLovesDoggo/caddy-defender)** (`JasonLovesDoggo/caddy-defender`) | Caddy middleware plugin (IP CIDR matchers + `block`/`drop`/`garbage`/`tarpit` responders) | Go | MIT | `v0.10.2` (2026-10-11); pushed 2026-12-28 | Requires custom `xcaddy` build on macOS (replaces Homebrew Caddy) | Native `defender` directive inside Caddy | **Sourced (qualitative):** fast IP prefix matching via `bart` table; `tarpit` streams throttled data with timeout. Runs **in-process inside Caddy**, so open tarpit sockets share Caddy's FD and memory pool. No formal benchmark published. |
| **[die-net/http-tarpit](https://github.com/die-net/http-tarpit)** (`die-net/http-tarpit`) | Pure slow-drip HTTP tarpit (1 byte every `16s`, up to 10 MB) | Go | Apache-2.0 | Last push 2022-06-28 (**unmaintained**) | Builds natively with Go | `reverse_proxy` with `flush_interval -1` | **Sourced (measured by author on 64-bit CentOS 6):** ~1.5 KB RAM/conn; 500,000 connections used ~740 MB RAM, 1 CPU core, ~20 Mbit/s. Serves raw bytes only (no HTML/links). |
| **[Sarracenia](https://github.com/amenyxia/Sarracenia)** (`amenyxia/Sarracenia`) | Nepenthes-inspired infinite Markov link maze backed by SQLite | Go | MIT | Pushed 2026-12-03 (16 stars, small community) | Builds natively with Go | `reverse_proxy` from Caddy | **Unpublished:** designed for low RAM by keeping Markov models in SQLite on disk; no published CPU/RAM benchmarks. |
| **Custom Go daemon (`~/c/server/tarpit`)** | Hybrid slow-drip + deterministic template/Markov decoy maze | Go (stdlib only, matching `directory/` and `gpu-gate/`) | Repo-internal | Maintained here | Native macOS binary (`go build`), zero extra toolchains | `reverse_proxy 127.0.0.1:8899` with `flush_interval -1` inside reusable `(tarpit)` snippet | **Calculated estimate** (to be measured in §7): ~15–20 MB RSS, <1–2% of 1 core at 128 concurrent connections, hard-capped at `GOMAXPROCS=1`, `GOMEMLIMIT=32MiB`, ~0.5 Mbit/s egress. |

### Anubis: PoW gate, not a tarpit — worth using alongside?

**Confirmed:** Anubis (`TecharoHQ/anubis`) is a **proof-of-work gate**, not an endless tarpit. When a client whose `User-Agent` contains `"Mozilla"` requests a non-exempt path, Anubis serves a client-side SHA-256 puzzle (default 5 leading zeroes) in JS/WASM, verifies the answer, and sets a signed JWT cookie before forwarding to the backend.

**Should we run Anubis alongside the tarpit?**

- **Not globally across all 19 Caddy ports:**
  1. Anubis's own installation docs state: *"One instance of Anubis must be used per service you are protecting."* At ~128–160 MB RAM per instance, covering ~19 ports would consume **~2.5–3 GB RAM** just for gatekeeper processes.
  2. Real human visitors hit a visible PoW loading screen on first visit.
  3. Non-browser API clients (iOS apps like PatataTube, webhooks, CLI tools) risk breaking if their `User-Agent` or paths aren't carefully exempted, whereas automated hacking tools that omit `"Mozilla"` bypass Anubis's default challenge matcher anyway.
- **Potentially useful later, selectively:** If a specific public, browser-only site (e.g. `blog.grillermo.com`, `dev.grillermo.com`, or public pages of `comunidad.antesis.com.mx`) gets hammered by browser-impersonating scrapers, one Anubis instance in front of that single site complements the tarpit well.

```radio
Should we also deploy Anubis (PoW gate) alongside the tarpit?
- No — tarpit only (recommended)
  Avoids human interstitials, API breakage, and ~128–160 MB RAM per protected site.
- Yes — add Anubis only in front of selected public browser-only sites
  For example `blog.grillermo.com` and `dev.grillermo.com`, keeping API/iOS apps untouched.
- Defer — ship the tarpit first and revisit Anubis if scraper load justifies it
```

---

## 3. Recommendation: CPU-Efficient Custom Go Tarpit Daemon

### Why a small custom Go daemon beats off-the-shelf tools here

Off-the-shelf tarpits split into two camps, neither of which fits our exact threat model and hardware constraints cleanly:

1. **AI-poisoning mazes (`iocaine`, `Nepenthes`, `Quixotic/linkmaze`, `Sarracenia`)** are built to poison LLM training data with literary Markov prose. `Nepenthes` explicitly warns of heavy continuous CPU load and lacks macOS packaging; `iocaine` and `linkmaze` serve pages as fast as possible (great for poisoning, dangerous for a 107 Mbit/s uplink without external rate limits) and require installing a Rust toolchain on the Mac Mini.
2. **Pure byte-drip tarpits (`die-net/http-tarpit`, `caddy-defender`)** hold sockets open slowly, which works against dumb TCP scanners, but an LLM-driven hacking agent sees empty/garbage bytes, hits its HTTP timeout, and leaves. `caddy-defender` also requires replacing Homebrew's Caddy binary with a custom `xcaddy` build (breaking `brew upgrade caddy` and `./reload`'s hardcoded `/opt/homebrew/opt/caddy/bin/caddy`) and runs inside Caddy's own process.

A **~350-line, stdlib-only Go daemon (`~/c/server/tarpit`)** combines the best of both worlds and matches the repo's existing Go services (`directory/` and `gpu-gate/`, already on Go 1.27.5):

- **Tailored for automated hacking agents:** Serves plausible-looking decoy HTML/JSON/text (fake admin directories, fake config listings, fake API endpoint indices, and short Markov paragraphs) with 15–25 deterministic links deeper into the maze. Unlike pure byte-drip, an autonomous agent actually parses the response, burns tokens reasoning about fake endpoints, and follows the next link.
- **Deterministic & stateless:** Seeds a fast PRNG (`math/rand/v2`) from the SHA-256/FNV hash of the request path. Every URL deterministically produces the same decoy page and child links with **zero database, zero disk I/O, and zero per-URL memory**.
- **Pre-built / startup-loaded corpus:** Embeds a small (~50–100 KB) decoy vocabulary + HTML/JSON templates via `//go:embed` (parsed once at startup). Zero regex or template parsing on the hot path.
- **Slow drip-feed + finite page duration:** Immediately sends `200 OK` and headers (<50 ms TTFB, preventing Cloudflare 524s), then writes one ~512-byte HTML chunk every ~1 second (`http.Flusher`) for `max_duration = 45s` (producing a complete ~23 KB HTML page with 15–25 links). The agent waits 45 seconds per hop, gets a valid document full of new decoy links, and requests the next hop.

### Hard Resource Ceilings (Non-Negotiable)

| Limit | Recommended default | Why |
| :--- | :--- | :--- |
| **Global concurrent connections** | `128` | Caps worst-case goroutines, FDs, and memory. Excess requests get an immediate, zero-cost `404` or `429` without holding the socket. |
| **Per-IP concurrent connections** | `4` (keyed on `CF-Connecting-IP`, fallback `RemoteAddr`) | Prevents one bot from consuming all 128 slots while still stalling parallel scanners. |
| **Per-connection drip rate** | `~512 B/s` (1 chunk/s) | Fast enough to keep HTTP clients & Cloudflare alive; slow enough to waste agent time. |
| **Worst-case total egress** | `128 × 512 B/s = 64 KB/s` (**~0.5 Mbit/s**) | **< 0.5%** of the Mac Mini's ~107 Mbit/s uplink. Cannot saturate the line or drop the tunnel. |
| **Max duration per response** | `45s` (configurable, always `< 90s`) | Safely under Cloudflare's 100 s timeout; bounds `./reload` drain; delivers complete HTML with next-hop links. |
| **CPU ceiling** | `GOMAXPROCS=1` + `launchd` `Nice: 10` | Physically capped to at most 1 core at lowest scheduling priority; real apps always win CPU. |
| **Memory ceiling** | `GOMEMLIMIT=32MiB` | Hard Go runtime soft-memory limit; prevents any allocation spike from affecting the host. |
| **Request read limits** | `ReadHeaderTimeout: 5s`, `MaxHeaderBytes: 8192`, ignore body | Prevents slowloris or giant-POST memory/bandwidth attacks against the tarpit itself. |

### Cost Figures (Sourced vs. Calculated)

- **Sourced baseline:** `die-net/http-tarpit` (Go) measured **~1.5 KB RAM per connection** using raw sockets (500,000 connections = ~740 MB RAM and 1 CPU core on 64-bit CentOS 6).
- **Calculated estimate for `tarpit` (using Go `net/http`):**
  - Base Go `net/http` binary + embedded corpus/templates: **~10–15 MB RSS**.
  - Per active connection (`net/http` reader/writer buffers + goroutine stack): **~16–24 KB** → at 128 concurrent connections, **~2–3 MB**.
  - Total steady-state memory: **~15–20 MB RSS** (well inside `GOMEMLIMIT=32MiB`).
  - CPU at full 128-connection saturation: 128 timer wakes/sec writing 512 B of precomputed/PRNG text → **< 1–2% of 1 CPU core** on Apple Silicon.
  - *Note:* These are engineering calculations; §7 defines the exact load test to measure real CPU and RSS on the Mac Mini before rollout.

```radio
Which tarpit implementation should we use?
- Custom Go daemon in `~/c/server/tarpit` (recommended)
  ~350 LOC stdlib-only Go, matches `directory/` and `gpu-gate/`, hard CPU/RAM/egress/duration caps, decoy content tailored for hacking agents.
- `iocaine` (Rust, MIT, v3.6.0)
  Actively maintained off-the-shelf Markov maze; requires installing Rust 1.88+ on the Mac Mini and external rate-limiting to protect the 107 Mbit/s uplink.
- `Sarracenia` (Go, MIT)
  Off-the-shelf Go Markov tarpit backed by SQLite; small project (16 stars) and less control over egress/duration caps.
- `caddy-defender` (Caddy plugin, MIT)
  Native Caddy middleware, but requires replacing Homebrew Caddy with a custom `xcaddy` build and runs in-process inside Caddy.
```

---

## 4. How Every Caddy App Exposes It

### Reusable `(tarpit)` Caddy Snippet

Define one snippet at the top of `Caddyfile` (right after the global `{ grace_period 10s }` block) and add `import tarpit` to every public site block:

```caddyfile
(tarpit) {
	@tarpit {
		path /sys-portal /sys-portal/*
		path_regexp \.(php|aspx|asp|jsp|cgi)$
		path /wp-admin* /wp-login.php /admin.php /config.php /xmlrpc.php
		path /.env /.env.* /.git /.git/* /phpmyadmin* /backup.sql /actuator*
	}
	handle @tarpit {
		# Keep tarpit traffic out of per-app access logs (tarpit daemon tracks its own counters)
		log_skip
		reverse_proxy 127.0.0.1:8899 {
			# Stream drip-fed chunks immediately without Caddy buffering
			flush_interval -1
			# Skip upstream/proxy compression on tarpit junk (avoids buffering & saves CPU)
			header_up -Accept-Encoding
			header_up X-Real-IP {remote_host}
			header_up X-Forwarded-Host {host}
			transport http {
				dial_timeout 1s
				response_header_timeout 5s
			}
		}
	}
}
```

Key Caddy mechanics verified against the current `Caddyfile`:

- **`handle` precedence:** Caddy evaluates `handle` blocks before bare directives and sorts path-matched `handle` blocks before catch-all `handle { ... }`. Using `handle @tarpit` ensures the tarpit intercepts trap paths *before* `reverse_proxy` or `file_server` without colliding with specific app handlers (`/.well-known/webfinger`, `/vite/*`, `/_next/static/*`, `/assets/*`, `/videos/*/stream`, `/health`).
- **Replacing existing `@blocked` matchers:** Six active blocks (`:3200`, `:4040`, `:3020`, `:7070`, `:7080`, `:4330`) and the paused `:4050` block currently define an ad-hoc `@blocked` 404 matcher for `*.php`, `/wp-admin*`, `/xmlrpc.php`, etc. Importing `(tarpit)` replaces those duplicated matchers and extends scanner-path coverage to all 19 active Caddy ports.
- **No `encode` buffering:** Sites with `encode zstd gzip` (`:4020`, `:4025`, `:4040`, `:3020`, `:7070`, `:7080`, `:4330`, `:6660`) must not buffer tarpit chunks. Setting `Cache-Control: no-transform` (or scoping `encode` / skipping compression on `Content-Type` or via `header -Accept-Encoding` inside the tarpit response) prevents Caddy's encoder from buffering the drip-feed and saves CPU.
- **Graceful failure if tarpit is down:** If `127.0.0.1:8899` is stopped, `dial_timeout 1s` fails fast with `502` on trap paths only — real app paths never touch `127.0.0.1:8899`.

### Handling `./routes`-Generated Blocks

`./routes` (`Routes::Caddyfile#set` in `routes`) currently generates:

```caddyfile
# routes:begin daisolar-crm.grillermo.com
# Generated by ./routes from routes.yml; change it there, not here.
:3070 {
	reverse_proxy http://localhost:3072
}
# routes:end daisolar-crm.grillermo.com
```

Because `./routes sync` rewrites everything between `# routes:begin` and `# routes:end`, hand-editing those blocks would be overwritten. Instead, update `Routes::Caddyfile#set` (and `test/routes_test.rb`) to emit `import tarpit` inside every generated block:

```caddyfile
:3070 {
	import tarpit
	handle {
		reverse_proxy http://localhost:3072
	}
}
```

(Wrapping `reverse_proxy` in `handle { ... }` guarantees Caddy treats it as mutually exclusive with `handle @tarpit`.) Re-running `./routes sync` on the Mac Mini then updates both generated blocks (`daisolar-crm.grillermo.com` on `:3070` and `daisolar-chat-relay.chiq.me` on `:4326`) cleanly.

### How Agents Discover the Tarpit

1. **Scanner & exploit paths (always on):** Automated agents and scanners routinely probe `/wp-login.php`, `/wp-admin`, `/.env`, `/.git/config`, `/phpmyadmin`, `/actuator/env`, `/backup.sql`, `*.php`, etc. Routing these straight into the tarpit catches hostile probes with zero false positives on real users or apps.
2. **Dedicated decoy prefix (`/sys-portal/*`):** Every trap response links deeper into `/sys-portal/<hash>/<plausible-slug>` (e.g. `/sys-portal/8a4f/db-backups`, `/sys-portal/3c91/api-keys`, `/sys-portal/7e20/admin-users`), keeping an agent looping indefinitely.
3. **`robots.txt` decoy `Disallow: /sys-portal/` (optional):** Polite search engines obey `Disallow:` and stay out; recon agents parse `/robots.txt` looking for "hidden" paths and walk right in. *Important:* Caddy should **not** blindly overwrite `/robots.txt` on apps that serve their own (`blog.grillermo.com`, `dev.grillermo.com`, `comunidad.antesis.com.mx`, `grillermo.com`); add the `Disallow:` line in each app's `robots.txt` (or serve a default only where none exists).
4. **Hidden decoy link in HTML (optional, per-app opt-in):** Public HTML apps that want to catch crawlers starting at `/` can add a single hidden `<a href="/sys-portal/" style="display:none" aria-hidden="true" tabindex="-1">Internal</a>` in their layout. Do **not** rewrite HTML inside Caddy (unnecessary CPU overhead and breaks streaming/caching).

```checkbox
Which tarpit discovery mechanisms should be enabled?
- Route scanner/exploit paths (`*.php`, `/wp-admin*`, `/.env`, `/.git/*`, etc.) into the tarpit (recommended)
- Dedicated decoy prefix (`/sys-portal/*`) with deterministic infinite links (recommended)
- Add `Disallow: /sys-portal/` to `robots.txt` on apps that want to lure recon agents
- Add a hidden decoy link in selected public HTML apps (manual per-app opt-in)
```

### Coverage Map: What to Include vs. Exclude

#### A. Active `Caddyfile` blocks — Include (19 ports, 22 public hosts + 1 paused)

All 19 active public ports in `Caddyfile` are safe to `import tarpit`:

- **Static sites (6 active + 1 paused):** `:80` (`grillermo.com` — `/.well-known/webfinger` stays untouched), `:6633` (`staging.grillermo.com`), `:7070` (`git-sync.grillermo.com`), `:8096` (`bluey.chiq.me`), `:6640` (`insultos-argentinos.grillermo.com` — keep `/docs/*`, `/test/*`, `/bin/*`, `/package.json` as 404), `:6650` (`smash.chiq.me`), and paused `#:4050` (`boton-de-panico.grillermo.com`, ready when uncommented).
- **Dynamic web apps (10 hand-written + 2 `./routes`-generated):** `:3000` (`auto-email-classifier.chiq.me`), `:4000` (`readitsoon.app`), `:3200` (`yosubee.com`, `yosubee.chiq.me`, `yoto_uploader.chiq.me`), `:4020` (`comunidad.antesis.com.mx`), `:4025` (`comunidad-antesis.chiq.me`), `:4040` (`devin.grillermo.com`), `:3020` (`cal.grillermo.com`), `:7080` (`dev.grillermo.com`), `:4330` (`blog.grillermo.com`), `:6660` (`jobs.chiq.me`), `:3070` (`daisolar-crm.grillermo.com`), `:4326` (`daisolar-chat-relay.chiq.me`).
- **Web + iOS API hybrid (1):** `:3050` (`patatatube.chiq.me`, `videos.chiq.me`) — safe because the iOS app only uses `/upload*`, `/videos/*/stream`, `/assets/*`, and FastAPI routes, never `/sys-portal/*` or `*.php`/`/.env`.

#### B. `Caddyfile` blocks — Exclude

- **`:81` (`directory`):** LAN-only (already returns `403` outside `192.168.1.0/24`, `127.0.0.1/8`, `::1`).
- **`http://192.168.1.1:PORT` (16 LAN doors):** Home LAN only; not reachable from the internet.
- **`http://192.168.1.1:4610` and `http://100.113.180.3:4610`:** Temporary `claudio` LAN/Tailscale forwarders to the PC.
- **Always-exempt paths:** `/`, `/health`, `/.well-known/*`, `/robots.txt`, `/favicon.ico`, `/vite/*`, `/_next/*`, `/assets/*`, `/uploads/*`, `/api/*`, `/upload*`, `/videos/*`, `/manual-asset-auth`.

#### C. `macmini-production` Hosts That Bypass Caddy (35 hosts across 32 ports)

These routes in `routes.yml` point `cloudflared` straight at an app port and **never pass through Caddy** (even when a LAN door exists for the same port in `Caddyfile`, that door only listens on `192.168.1.1`, not `localhost`):

| Group | Hosts (port → app) | Recommendation |
| :--- | :--- | :--- |
| **High-value auth & file services (4 hosts)** | `id.grillermo.com` (`:1411`, Pocket ID), `files.chiq.me` & `f.chiq.me` (`:33333`, `file_server`), `files.grillermo.com` (`:33334`, `file_server`) | **Consider moving behind Caddy in Phase 2** (`./routes modify --caddy`). `id.grillermo.com` is an OIDC provider (high-value target); `file_server` hosts are publicly exposed. |
| **Public / business web apps (20 hosts)** | `articles.chiq.me` (`:8787`), `awh.chiq.me` (`:3060`), `bank-app-parser.chiq.me` (`:4030`), `books.chiq.me` (`:3011`), `chat.chiq.me` (`:8090`), `compras.chiq.me` (`:4031`), `daisolar-bot.chiq.me` (`:4311`), `daisolar-cotizaciones.grillermo.com` & `whatsapp.chiq.me` (`:3080`), `eslabony.chiq.me` & `rulinky.chiq.me` (`:3002`), `labs.chiq.me` (`:3009`), `music.chiq.me` (`:4533`), `my-apps.chiq.me` (`:8097`), `news.chiq.me` (`:33842`), `serve.chiq.me` (`:8009`), `sheralo.chiq.me` (`:8420`), `sota-llms.chiq.me` (`:8091`), `tubehaus.chiq.me` (`:4630`), `ventas.chiq.me` (`:8093`) | **Optional Phase 2.** Moving any of them behind Caddy is a one-line `./routes modify HOST URL --caddy PORT` once the tarpit is proven on the 19 existing Caddy ports. |
| **Streaming, push, WebSocket & personal/paused tools (11 hosts)** | `plex.chiq.me` (`:32400`), `media.chiq.me` (`:8095`), `ntfy.chiq.me` (`:5333`, SSE/WS push), `hidpad.chiq.me` (`:19481`, low-latency HID), `draw.chiq.me` (`:19450`), `var.chiq.me` (`:9998`), `ipad-send.chiq.me` (`:7777`), `machines.chiq.me` (`:5320`), `my-claude-usage.chiq.me` (`:5001`), `torlink.chiq.me` (`:5173`), `telegram-bot.chiq.me` (`:3073`, paused) | **Leave direct (do not put behind Caddy).** Proxying Plex/media/SSE/HID through Caddy adds overhead and `grace_period 10s` disconnects on `./reload` for little security benefit. |

*(Note: `macbookpro-development` (8 routes) and `pc` (5 routes) run on other machines and do not use this `Caddyfile`.)*

```radio
Should the tarpit also cover any of the 35 direct `macmini-production` hosts that currently bypass Caddy?
- No for now — cover the 19 active Caddy ports (22 hosts) first (recommended)
  Zero `routes.yml` churn; easy to migrate individual direct hosts later with `./routes modify --caddy`.
- Yes — also put `id.grillermo.com` and the `file_server` hosts behind Caddy
  Covers the highest-value direct targets right away.
- Yes — put all 24 non-streaming direct web apps behind Caddy
  Broadest coverage, at the cost of assigning 21 new Caddy ports in `routes.yml`.
```

---

## 5. Risks & Mitigations

### 1. Real users, search engines, and API clients (iOS apps)
- **Real users:** Trap paths are never linked from visible UI. Even if a user types `/sys-portal/` manually, there is **no IP banning** — they just see a slow decoy page and can navigate back to the real app immediately.
- **Search engines:** Every tarpit response sends `X-Robots-Tag: noindex, nofollow, noarchive` so polite crawlers never index decoy pages even if they ignore or miss `robots.txt`. Never tarpit `/`, `/robots.txt`, `/sitemap.xml`, or real content routes.
- **API clients & iOS apps:** Triggering strictly on disjoint trap/scanner paths (never on `User-Agent` heuristics) guarantees PatataTube iOS, webhooks, and CLI tools are never trapped.

### 2. Cloudflare timeouts, buffering, caching, and Terms of Service
- **100 s origin timeout (Error 524):** Sending headers immediately (<50 ms TTFB), dripping chunks every ~1 s, and finishing each response at `45s` avoids 524 timeouts completely.
- **Buffering:** `flush_interval -1` in Caddy + `Cache-Control: no-store, no-transform` + `X-Accel-Buffering: no` disables proxy buffering. *Note:* `cloudflared` / Cloudflare edge may still coalesce small HTTP/1.1 HTML chunks; even if edge buffers a 45 s response and delivers it at completion, the client still stalls 45 s per hop. Live verification through Cloudflare is included in §7.
- **Caching:** `Cache-Control: no-store, no-cache, private` ensures Cloudflare never caches tarpit responses (which would let bots fetch cached junk at wire speed).
- **Terms of Service:** Serving bounded, low-bandwidth HTML (`≤ 0.5 Mbit/s` global ceiling) stays well within Cloudflare's Self-Serve Terms (no disproportionate non-HTML media streaming or abusive traffic amplification).

### 3. Limited uplink (~107 Mbit/s)
- Without a global egress cap, a parallel crawler hitting a fast Markov maze can easily saturate 107 Mbit/s and starve real apps and the tunnel.
- With `128 max_conns × 512 B/s = 64 KB/s (~0.5 Mbit/s)`, worst-case tarpit egress is **< 0.5% of uplink**.

### 4. Effects on `./reload`, health checks, and access logs
- **`./reload` & `grace_period 10s`:** If tarpit connections are active when `./reload` runs, Caddy waits up to `10s` (`grace_period 10s`) to drain them and then force-closes them. `./reload` will **not** wedge, though it may take ~10 s instead of <1 s while bots are trapped. `./reload`'s own port probe hits `http://127.0.0.1:$port/` (root `/`), which is never tarpitted.
- **Health checks (`route-health` and Caddy `health_uri /health`):** Both probe `/` or `/health` — completely unaffected.
- **Access logs:** Per-app Caddy logs rotate at `100mb × 10`. Without filtering, a trapped bot could rotate real app logs away. Adding `log_skip` inside `handle @tarpit` keeps per-app logs clean while the tarpit daemon keeps lightweight in-memory counters (and optional summary logging).

### 5. Security of the tarpit process itself
- **Loopback only:** Binds `127.0.0.1:8899` only (never `0.0.0.0` or `192.168.1.1`).
- **Zero secrets, zero disk writes:** No `.env` file, no database, no write permissions needed; corpus embedded in the binary.
- **No XSS / origin pollution:** Tarpit pages are served on the real app's origin (`https://app.example.com/sys-portal/...`). Therefore the tarpit must **never** echo raw request paths, query strings, or headers into the HTML (all generated links and text come strictly from the deterministic PRNG + static wordlists), must **never** set cookies, and must send:
  - `Content-Security-Policy: default-src 'none'`
  - `X-Content-Type-Options: nosniff`
  - `Referrer-Policy: no-referrer`
  - `X-Robots-Tag: noindex, nofollow, noarchive`
- **No request-body DoS:** Discard/ignore request bodies without reading them, with `ReadHeaderTimeout: 5s` and `MaxHeaderBytes: 8192`.

---

## 6. Running It on the Mac Mini

Follow the repo's existing `launchd` pattern (matching `netwatch.plist` and `com.grillermo.caddy`):

- **Binary:** Built in `~/c/server/tarpit` (`go build -o ~/c/server/tarpit/tarpit .`).
- **LaunchAgent:** `~/c/server/tarpit/tarpit.plist` symlinked to `~/Library/LaunchAgents/me.chiq.tarpit.plist` and loaded with `launchctl bootstrap gui/$(id -u) ...`.
  - `RunAtLoad: true`, `KeepAlive: true` (auto-starts on reboot alongside Caddy and auto-restarts on crash).
  - `Nice: 10` (lowest CPU priority so real apps always preempt it).
  - `EnvironmentVariables`: `GOMAXPROCS=1`, `GOMEMLIMIT=32MiB`.
  - `StandardErrorPath`: `/Users/grillermo/c/server/logs/tarpit.err.log`.
  - Flags: `-listen 127.0.0.1:8899 -max-conns 128 -max-per-ip 4 -rate 512 -max-duration 45s`.
- **Observability:** Expose a loopback-only stats endpoint on a separate admin/local path or port (e.g. `127.0.0.1:8898/stats`, never proxied by Caddy) returning JSON counters: `active_conns`, `total_trapped`, `total_rejected_cap`, `bytes_sent`, `top_hosts`.

---

## 7. Verification & Measurement Plan

Once implemented, verify on the Mac Mini before considering rollout complete:

1. **Unit & config tests:**
   - `go test ./...` in `~/c/server/tarpit` (determinism, concurrency cap, per-IP cap, rate limiting, `max_duration` termination, no reflection of raw input, security headers).
   - `ruby test/routes_test.rb` (updated for `import tarpit` in generated blocks).
   - `./reload --check` and `sudo ./route-health` (all 19 Caddy ports and all routes healthy).
2. **Functional check (local & through Cloudflare):**
   - `curl -iN http://127.0.0.1:7070/wp-login.php` and `curl -iN https://git-sync.grillermo.com/sys-portal/` — confirm `200 OK`, security & `X-Robots-Tag` headers, `Cache-Control: no-store`, steady ~1 s chunks (or ~45 s stall through Cloudflare with no `524`), and valid HTML with `/sys-portal/*` links.
   - Confirm real endpoints (`https://grillermo.com/.well-known/webfinger`, `/health`, PatataTube `/assets/*`) behave identically to before.
3. **CPU, memory, and egress benchmark under saturation:**
   - Run a small local load harness opening **150 concurrent connections** (exceeding `max-conns=128`) with varied `CF-Connecting-IP` headers against `127.0.0.1:8899`:
     - Verify connections 129–150 return immediately (`429`/`404`) and >4 connections from one IP are rejected.
     - Sample CPU and RSS during the 45 s window:
       ```sh
       ps -o pid,%cpu,rss,vsz,command -p "$(pgrep -x tarpit)"
       ```
       Pass criteria: **< 5% of 1 CPU core**, **< 32 MB RSS**, and aggregate throughput **< 100 KB/s (< 1 Mbit/s)**.
4. **Reload-under-load check:**
   - While 20 tarpit connections are actively streaming through Caddy, run `./reload`. Confirm it completes cleanly in ~10–12 s (`grace_period 10s`) and leaves exactly one Caddy process owning every port.
