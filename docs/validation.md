# Initial validation

The initial implementation was tested with Go 1.26.12 on Linux amd64 using temporary PostgreSQL 17.12 and 18.7 servers with self-signed TLS certificates trusted explicitly by the fixture.

Passed locally:

- go test ./... and go test -race ./...
- go vet ./... and native Linux build
- both PostgreSQL versions: writable fixture role, rejection of a direct write inside READ ONLY, unchanged fixture, ordinary query, count, CTE, empty result, NULL, Unicode, duplicate names, row overflow, SQL execution error, large JSON result, oversized protocol message, lock wait cancellation, invalid CA and hostname mismatch.
- conflicting PG environment settings and sentinel home files in a configuration unit test.

Outstanding release evidence: native macOS CI, Docker-based CI, protocol capture showing the exact ordered Extended Query messages and cancel traffic, file-access tracing on an unrestricted runner, observed server-side termination after client cancellation, RSS measurements and high-latency performance baseline. Do not claim a process memory hard limit or advertise a release as validated until applicable checks pass.

The parser is built from PostgreSQL 17.7 (pg_query_go v6.2.5); PG18 is tested for the explicitly allowed syntax subset. Newer syntax is rejected if not recognized. The pgx v5.14.1 wire limit is configured to 16 MiB per message body. Query results are still limited independently to 8 MiB encoded JSON.

The CLI restricts DSNs to explicit password-bearing PostgreSQL URLs; client certificate authentication and keyword DSNs are out of scope for this implementation. Cancellation uses the pinned driver's TLS cancellation path and server timeout fallback.
