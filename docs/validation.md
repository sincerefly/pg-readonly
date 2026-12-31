# Initial validation

The initial implementation was tested with Go 1.26.12 on Linux amd64 using temporary PostgreSQL 17.12 and 18.7 servers with self-signed TLS certificates trusted explicitly by the fixture.

Passed locally:

- go test ./... and go test -race ./...
- go vet ./..., native Linux build, dependency integrity, govulncheck (no known vulnerabilities), and 10-second policy fuzz run (21,128 executions).
- both PostgreSQL versions: writable fixture role, rejection of a direct write inside READ ONLY, unchanged fixture, ordinary query, count, CTE, empty result, NULL, Unicode, duplicate names, row overflow, SQL execution error, large JSON result, oversized protocol message, lock wait cancellation, slow query cancellation with subsequent pg_stat_activity confirmation, invalid CA and hostname mismatch.
- conflicting PG environment settings and sentinel home files in a configuration unit test. Local strace was denied by the execution environment; the dedicated file-access trace check passed in Linux CI (run 52897529696).
- Extended Query protocol trace on both server versions verified exact user SQL in Parse messages and absence of user SQL when fixed session settings did not match. The trace is only enabled in fixture tests.

Remote CI at 6c77c72 (run 52897529696) passed Linux native build, unit/race/fuzz/vulnerability checks, both Docker integration jobs and the configuration file-access trace. The macOS job was canceled before build because macos-14 was unsupported. CI and the release workflow now select macos-15 with the arm64 assertion unchanged. Outstanding release evidence: a successful native macOS CI job and a high-latency performance baseline. Do not claim a process memory hard limit or advertise a release as validated until applicable checks pass.

The parser is built from PostgreSQL 17.7 (pg_query_go v6.2.5); PG18 is tested for the explicitly allowed syntax subset. Newer syntax is rejected if not recognized. The pgx v5.14.1 wire limit is configured to 16 MiB per message body. Query results are still limited independently to 8 MiB encoded JSON.

The CLI restricts DSNs to explicit password-bearing PostgreSQL URLs; client certificate authentication and keyword DSNs are out of scope for this implementation. Cancellation uses the pinned driver's TLS cancellation path and server timeout fallback.

## Follow-up validation

- A dedicated loopback PostgreSQL protocol fixture exercises the production connection configuration and the executor cleanup path with a separate cancel socket. A trusted certificate permits an SSLRequest followed by a TLS handshake and the expected encrypted CancelRequest. Wrong hostname, untrusted issuer and a server refusing TLS all cause cancellation to fail without delivering the cancel payload. This is separate from the real PostgreSQL slow-query test and requires no statement_timeout fallback.
- The integration workflow builds the actual CLI and pipes SQL to its stdin on both PostgreSQL versions. It checks exact column names, type OIDs, NULL and Unicode JSON values, exit 0 and empty stderr; a division-by-zero database error returns exit 1, SQLSTATE 22012 and empty stdout; a row-limit violation returns exit 4 and empty stdout.
- Local Go vet and race tests (including the cancel fixture) and the binary integration checks on PostgreSQL 17.12 and 18.7 pass.

## Local exploratory measurements

One run per case on each temporary instance. These are observations on the shared execution host. The Python parent reported cumulative maximum child RSS over the three invocations.

| PostgreSQL | SELECT 1 | 9 MB cell | 20 MB cell | Maximum child RSS |
|---|---:|---:|---:|---:|
| 17.12 | 446 ms | 175 ms | 242 ms | 34,008 KiB |
| 18.7 | 83 ms | 260 ms | 341 ms | 33,952 KiB |

The large-cell queries returned exit 4 and zero stdout bytes on both versions. The 20 MB cell exceeded the driver's protocol-message limit. These measurements include process launch, TLS connection, execution and cleanup.
