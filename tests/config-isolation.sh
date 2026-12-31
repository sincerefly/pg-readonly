#!/usr/bin/env bash
set -euo pipefail
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/.postgresql"
for f in .pgpass .pg_service.conf .postgresql/root.crt .postgresql/postgresql.crt .postgresql/postgresql.key; do
  printf sentinel > "$tmp/$f"
done
go build -o "$tmp/pg-readonly" ./cmd/pg-readonly
printf 'SELECT 1' > "$tmp/query"
set +e
HOME="$tmp" PGHOST=evil.invalid PGSERVICE=sentinel PGOPTIONS='-c search_path=bad' PGPASSFILE="$tmp/.pgpass" PGSERVICEFILE="$tmp/.pg_service.conf" PGSSLROOTCERT="$tmp/.postgresql/root.crt" PG_READONLY_DSN='postgresql://fixture:password@127.0.0.1:1/db' strace -f -e trace=file -o "$tmp/trace" "$tmp/pg-readonly" query --timeout 2s < "$tmp/query" > "$tmp/out" 2> "$tmp/err"
status=$?
set -e
[[ "$status" == 1 || "$status" == 4 ]]
[[ ! -s "$tmp/out" ]]
grep -Eq 'CONNECTION_FAILED|TCP_CONNECT_FAILED|CONNECT_TIMEOUT|TIMEOUT' "$tmp/err"
if grep -E '\.pgpass|\.pg_service\.conf|/\.postgresql/' "$tmp/trace"; then
  echo 'Unexpected access to implicit PostgreSQL configuration' >&2
  exit 1
fi
