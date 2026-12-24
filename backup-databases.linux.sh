#!/usr/bin/env bash
# Backup of the live SQLite databases on the PC, run several times a day by
# db-backup.linux.timer. The PC holds no AWS credentials: it sends the copies to the macmini,
# whose own nightly backup-databases puts them in its archive and uploads that to S3 (they are
# listed in backup-sqlite.list).
#
# Every file listed in backup-sqlite.linux.list is copied with sqlite3 .backup (safe while
# the server writes) and checked with PRAGMA quick_check. The archive is kept in
# ~/backups/databases (one per day, last 7), and each copy goes to the macmini's
# ~/backups/pc-databases, where it replaces the previous one only once its checksum matches.
# Any failure, a listed file that is missing included, sends an ntfy notification and exits 1.
#
#   ./backup-databases.linux.sh            full run
#   NO_SEND=1 ./backup-databases.linux.sh  keep the local archive, send nothing
#
# Install (once, on the PC):
#   systemctl --user link ~/c/server/db-backup.linux.service
#   systemctl --user enable --now ~/c/server/db-backup.linux.timer
# Restore one: stop its server, extract the archive, move the live .db, .db-wal and .db-shm
# aside, and put the copy in place of the .db.
set -eEuo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
PROJECTS="${PROJECTS:-$HOME/c}"
LIST="${LIST:-$HERE/backup-sqlite.linux.list}"
LOCAL_DIR="${LOCAL_DIR:-$HOME/backups/databases}"
NTFY="${NTFY:-$HOME/c/agents-configs/bin/ntfy_machines.sh}"
KEEP_LOCAL=7
DEST_HOST="macmini"
DEST_DIR="backups/pc-databases" # relative to the macmini's home

fail() {
  trap - ERR
  echo "$(date '+%F %T') FAILED: $*" >&2
  "$NTFY" "PC DB backup FAILED" "$*" high >/dev/null 2>&1 || echo "ntfy failed" >&2
  exit 1
}
trap 'fail "line $LINENO: $BASH_COMMAND"' ERR

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir "$work/sqlite"
echo "$(date '+%F %T') backup starting"

copied=0 missing=()
while read -r rel _; do
  case "$rel" in '' | '#'*) continue ;; esac
  src="$PROJECTS/$rel"
  [ -f "$src" ] || { missing+=("$rel"); continue; }
  dst="$work/sqlite/${rel//\//__}"
  sqlite3 "$src" ".timeout 30000" ".backup '$dst'"
  check="$(sqlite3 "$dst" 'pragma quick_check')"
  [ "$check" = ok ] || fail "SQLite copy of $rel failed quick_check: $check"
  copied=$((copied + 1))
done <"$LIST"
echo "sqlite: $copied copied, ${#missing[@]} missing"
[ "$copied" -gt 0 ] || fail "nothing to back up; missing: ${missing[*]:-none listed}"

mkdir -p "$LOCAL_DIR"
archive="$LOCAL_DIR/pc-dbs-$(date +%F).tar.gz"
tar -czf "$archive.partial" -C "$work" sqlite
mv "$archive.partial" "$archive"
size="$(stat -c %s "$archive")"
echo "archive: $archive ($((size / 1024)) KB)"
# shellcheck disable=SC2012  # names are fixed-format, ls -t is fine
ls -1t "$LOCAL_DIR"/pc-dbs-*.tar.gz | tail -n +$((KEEP_LOCAL + 1)) | xargs -r rm -f --

remote() { ssh -o BatchMode=yes -o ConnectTimeout=15 "$DEST_HOST" "$1"; }
if [ "${NO_SEND:-}" = 1 ]; then
  echo "NO_SEND=1, not sending to $DEST_HOST"
else
  for copy in "$work"/sqlite/*; do
    name="$(basename "$copy")"
    dest="$DEST_DIR/$name"
    want="$(sha256sum "$copy" | cut -d' ' -f1)"
    got="$(remote "umask 077; mkdir -p '$DEST_DIR' && cat >'$dest.partial' && shasum -a 256 '$dest.partial'" <"$copy" | cut -d' ' -f1)" ||
      fail "could not send $name to $DEST_HOST. Local copy kept at $archive"
    [ "$got" = "$want" ] || fail "$name reached $DEST_HOST damaged. Local copy kept at $archive"
    remote "mv '$dest.partial' '$dest'" </dev/null || fail "could not put $name in place on $DEST_HOST"
    echo "$(date '+%F %T') sent $DEST_HOST:$dest"
  done
fi

[ "${#missing[@]}" -eq 0 ] || fail "backed up the rest, but these are gone; fix backup-sqlite.linux.list: ${missing[*]}"
