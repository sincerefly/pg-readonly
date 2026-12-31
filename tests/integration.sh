#!/usr/bin/env bash
set -euo pipefail
version="${1:?PostgreSQL major required}"
[[ "$version" == 17 || "$version" == 18 ]]
tmp="$(mktemp -d)"
container="pgro-test-${RANDOM}-$$"
trap 'docker rm -f "$container" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -keyout "$tmp/server.key" -out "$tmp/server.crt" -subj /CN=localhost -addext subjectAltName=DNS:localhost >/dev/null 2>&1
docker run -d --name "$container" -e POSTGRES_PASSWORD=fixture-password -p 127.0.0.1::5432 "postgres:$version" >/dev/null
for i in {1..60}; do if docker exec "$container" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; then break; fi; sleep 1; done
docker cp "$tmp/server.crt" "$container:/tmp/pgro.crt"
docker cp "$tmp/server.key" "$container:/tmp/pgro.key"
docker exec -u root "$container" sh -c 'chown postgres:postgres /tmp/pgro.crt /tmp/pgro.key; chmod 600 /tmp/pgro.key'
docker exec -u postgres "$container" psql -v ON_ERROR_STOP=1 -c "ALTER SYSTEM SET ssl = 'on'" -c "ALTER SYSTEM SET ssl_cert_file = '/tmp/pgro.crt'" -c "ALTER SYSTEM SET ssl_key_file = '/tmp/pgro.key'" -c 'SELECT pg_reload_conf()'
port="$(docker port "$container" 5432/tcp | head -1 | cut -d: -f2)"
export PG_READONLY_TEST_DSN="postgresql://postgres:fixture-password@localhost:$port/postgres?sslmode=verify-full&sslrootcert=$tmp/server.crt"
go test -count=1 -race ./internal/executor -run TestIntegration -v
CGO_ENABLED=1 go build -trimpath -o "$tmp/pg-readonly" ./cmd/pg-readonly
python3 tests/cli-integration.py "$tmp/pg-readonly"
