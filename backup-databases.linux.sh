#!/usr/bin/env bash
# Nightly backup of the live SQLite databases on the PC, run by db-backup.linux.timer. The
# small counterpart of backup-databases, which the macmini runs (Postgres, uploads and all).
#
# Every file listed in backup-sqlite.linux.list is copied with sqlite3 .backup (safe while
# the server writes) and checked with PRAGMA quick_check. The archive is kept in
# ~/backups/databases (last 7) and uploaded to the macmini backups' S3 prefix, but only
# after a probe proves that prefix is not anonymously readable. Any failure, a listed file
# that is missing included, sends an ntfy notification and exits 1.
#
#   ./backup-databases.linux.sh              full run
#   NO_UPLOAD=1 ./backup-databases.linux.sh  skip S3, keep the local archive
#
# Install (once, on the PC; needs AWS credentials in ~/.aws for the upload):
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
BUCKET="guillermo-public"
PREFIX="mac-mini-postgres-databases"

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

if [ "${NO_UPLOAD:-}" = 1 ]; then
  echo "NO_UPLOAD=1, skipping S3"
else
  aws sts get-caller-identity >/dev/null 2>&1 ||
    fail "no working AWS credentials, so no off-site copy. Local copy kept at $archive"
  # Refuse to upload into a prefix anyone can read.
  probe="$PREFIX/.public-probe-pc"
  echo probe | aws s3 cp - "s3://$BUCKET/$probe" --only-show-errors
  code="$(curl -s -o /dev/null -w '%{http_code}' "https://$BUCKET.s3.amazonaws.com/$probe")"
  aws s3 rm "s3://$BUCKET/$probe" --only-show-errors
  [ "$code" = 403 ] || fail "s3://$BUCKET/$PREFIX/ is publicly readable (HTTP $code), not uploading. Local copy kept at $archive"
  key="$PREFIX/$(basename "$archive")"
  aws s3 cp "$archive" "s3://$BUCKET/$key" --only-show-errors
  remote_size="$(aws s3api head-object --bucket "$BUCKET" --key "$key" --query ContentLength --output text)"
  [ "$remote_size" = "$size" ] || fail "S3 size mismatch for $key: local $size, remote $remote_size"
  echo "$(date '+%F %T') uploaded s3://$BUCKET/$key"
fi

[ "${#missing[@]}" -eq 0 ] || fail "backed up the rest, but these are gone; fix backup-sqlite.linux.list: ${missing[*]}"
