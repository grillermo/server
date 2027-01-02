# tarpit

Wastes the time of scanners and hacking agents. Caddy sends it the paths only
they ask for; it drips made-up pages that link to more made-up pages.

- Design: `../docs/superpowers/specs/2027-01-02-agent-tarpit-design.md`
- What is trapped: the `(tarpit)` snippet at the top of `../Caddyfile`. Every
  public site has `import tarpit`; `../routes` adds it to the blocks it writes.
  `import tarpit` must be the first line of a site, because a `handle` with its
  own matcher written above it wins.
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
rm ~/Library/LaunchAgents/me.chiq.tarpit.plist   # or it is back at the next login
```

Don't run `../reload` while the tests run on the Mac mini: it kills every Caddy
but the real one, and the tests start their own.
