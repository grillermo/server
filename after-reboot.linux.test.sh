#!/usr/bin/env bash
# Tests the claudio-runner block of after-reboot.linux.sh and the pane
# keep-list, on a private tmux server with a fake runner. Never touches the
# real tmux server or the real claudio-runner.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
SCRIPT="${SCRIPT:-$HERE/after-reboot.linux.sh}"
TMP="$(mktemp -d)"
unset TMUX TMUX_PANE
export TMUX_TMPDIR="$TMP"
trap 'tmux kill-server 2>/dev/null; rm -rf "$TMP"' EXIT
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2], got [$3]"; fails=$((fails + 1)); fi; }

bash -n "$SCRIPT" || exit 1

# Only the runner block and the clean-up pipeline, cut out of the real script.
sed -n '/^# --- claudio-runner /,/^fi$/p' "$SCRIPT" >"$TMP/block.sh"
sed -n '/^tmux list-panes -t "=$SESSION:"/,/kill-pane/p' "$SCRIPT" >"$TMP/cleanup.sh"
[ -s "$TMP/block.sh" ] || { echo "FAIL no claudio-runner block in $SCRIPT"; exit 1; }
[ -s "$TMP/cleanup.sh" ] || { echo "FAIL no clean-up pipeline in $SCRIPT"; exit 1; }

# A runner that stays up and records its PATH; a pgrep that sees only it.
mkdir -p "$TMP/bin"
cat >"$TMP/bin/fake-runner" <<EOF
#!/bin/sh
echo "\$PATH" >"$TMP/path"
echo "\$\$" >"$TMP/pid"
exec sleep 300
EOF
cat >"$TMP/bin/pgrep" <<EOF
#!/bin/sh
[ -f "$TMP/pid" ] && kill -0 "\$(cat "$TMP/pid")" 2>/dev/null
EOF
chmod +x "$TMP/bin/fake-runner" "$TMP/bin/pgrep"

SESSION=gpu
# shellcheck disable=SC2034 # read by serve-in-place.sh
APP_DIR="$TMP"
# shellcheck source=/dev/null
. "$HERE/serve-in-place.sh"
export PATH="$TMP/bin:$PATH"
tmux -f /dev/null new-session -d -s "$SESSION" -n main -x 200 -y 60
tmux select-pane -t "=$SESSION:" -T stray

run_block() { # shellcheck source=/dev/null
  . "$TMP/block.sh"
}
runner_panes() { tmux list-panes -s -t "=$SESSION" -F '#{@serve-title}' | grep -c '^runner$'; }
wait_pid() { for _ in $(seq 1 50); do [ -s "$TMP/pid" ] && return 0; sleep 0.1; done; return 1; }

RUNNER_BIN="$TMP/bin/absent"
run_block >"$TMP/out"
check "missing binary: says so" 1 "$(grep -c 'missing, run' "$TMP/out")"
check "missing binary: no pane" 0 "$(runner_panes)"

RUNNER_BIN="$TMP/bin/fake-runner"
run_block >/dev/null
wait_pid || { echo "FAIL runner did not start"; exit 1; }
first=$(cat "$TMP/pid")
check "starts one runner pane" 1 "$(runner_panes)"
check "runner PATH has pnpm" 1 "$(grep -c "$HOME/.local/share/pnpm/bin" "$TMP/path")"

run_block >/dev/null
check "second run keeps the process" "$first" "$(cat "$TMP/pid")"
check "second run adds no pane" 1 "$(runner_panes)"

rm "$TMP/pid"
kill "$first"
run_block >/dev/null
wait_pid || { echo "FAIL runner was not revived"; exit 1; }
check "revives a dead runner in one pane" 1 "$(runner_panes)"

# shellcheck source=/dev/null
. "$TMP/cleanup.sh"
check "clean-up keeps only the runner" runner \
  "$(tmux list-panes -s -t "=$SESSION" -F '#{?#{@serve-title},#{@serve-title},#{pane_title}}' | tr '\n' ' ' | sed 's/ $//')"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
