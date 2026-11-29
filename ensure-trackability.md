# Service trackability

The machines monitor (`~/c/my-machines-monitor`) names every process after the
project it belongs to, automatically. Nothing to register.

## How a process gets its project

The monitor walks each process's parents until one matches:

1. **A tmux pane.** The project is the pane's first folder under `~/c`
   (its start path, else its current path, else the tmux session name). The
   role is the rest of that path plus the pane's `@serve-title`, joined by
   `-`: `~/c/daisolar/cotizacion-generator` + `web` → `daisolar ·
   cotizacion-generator-web`.
2. **A `~/c/<project>/` path** in the process's executable or command line,
   for processes started outside tmux (launchd, brew services).

Neither: the process keeps its plain name. Processes on
`my-machines-monitor/monitord/config/process-exclusions.txt` are never
attributed, nor is anything they start.

## What a service needs

Start it the usual way and it is named: `after-reboot.sh` opens a tmux
session per entry in `SERVICES`, and a `./serve` that sources
`serve-in-place.sh` runs each server in a pane started in the project folder
with `@serve-title` set (`serve_pane web …` → role `web`).

## Process titles (optional)

A process may still set its own `[project-role]` title; when it starts with
the project name, its role wins over the pane's (`[readitsoon-puma]` →
`readitsoon · puma`). Useful to tell apart several processes in one pane.

```ruby
Process.setproctitle("[readitsoon-puma]")
```

```js
process.title = "[blog_grillermo_com-web]"; // Node; Bun ignores this on macOS
```

```bash
exec -a "[readability-web]" bun server.js 4002   # any runtime, from the launcher
```
