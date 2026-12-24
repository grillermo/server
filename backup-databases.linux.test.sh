#!/usr/bin/env bash
# Tests backup-databases.linux.sh on throwaway databases, with a fake ntfy and a fake aws.
# Touches no real database, archive, bucket or phone.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2], got [$3]"; fails=$((fails + 1)); fi; }

export PROJECTS="$TMP/c" LIST="$TMP/list" LOCAL_DIR="$TMP/archives" NTFY="$TMP/bin/ntfy"
mkdir -p "$PROJECTS/app/data" "$TMP/bin" "$LOCAL_DIR"
printf '#!/bin/sh\necho "$1: $2" >>"%s"\n' "$TMP/pushes" >"$NTFY"
printf '#!/bin/sh\nexit 1\n' >"$TMP/bin/aws" # no credentials
chmod +x "$NTFY" "$TMP/bin/aws"
export PATH="$TMP/bin:$PATH"
backup() { "$HERE/backup-databases.linux.sh" >"$TMP/out" 2>&1; echo $?; }
pushes() { grep -c "$1" "$TMP/pushes" 2>/dev/null; }

db="$PROJECTS/app/data/app.db"
printf '# a comment\n\napp/data/app.db   # the app\n' >"$LIST"

# A row that is still in the write-ahead log, held there by an open connection.
mkfifo "$TMP/sql"
sqlite3 "$db" <"$TMP/sql" >/dev/null &
exec 3>"$TMP/sql"
echo "pragma journal_mode=wal; create table t(x); insert into t values('in the wal');" >&3
for _ in $(seq 1 50); do [ "$(sqlite3 "$db" 'select count(*) from t' 2>/dev/null)" = 1 ] && break; sleep 0.1; done
check "the row is in the WAL" yes "$([ -s "$db-wal" ] && echo yes)"

for i in 1 2 3 4 5 6 7 8; do touch -d "2020-01-0$i" "$LOCAL_DIR/pc-dbs-2020-01-0$i.tar.gz"; done
check "local run succeeds" 0 "$(NO_UPLOAD=1 backup)"
exec 3>&-
wait
check "keeps the last 7 archives" 7 "$(find "$LOCAL_DIR" -name 'pc-dbs-*.tar.gz' | wc -l)"
tar -xzf "$LOCAL_DIR/pc-dbs-$(date +%F).tar.gz" -C "$TMP"
check "the copy has the WAL's row" "in the wal" "$(sqlite3 "$TMP/sqlite/app__data__app.db" 'select x from t')"
check "success sends no push" 0 "$([ -f "$TMP/pushes" ] && wc -l <"$TMP/pushes" || echo 0)"

check "no AWS credentials fails" 1 "$(backup)"
check "and says there is no off-site copy" 1 "$(pushes 'no off-site copy')"

echo "app/data/gone.db" >>"$LIST"
check "a missing database fails" 1 "$(NO_UPLOAD=1 backup)"
check "and is named" 1 "$(pushes 'app/data/gone.db')"
check "but the rest is backed up" 1 "$(grep -c '^sqlite: 1 copied, 1 missing' "$TMP/out")"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
