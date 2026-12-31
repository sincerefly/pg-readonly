# Initial validation

The initial implementation was tested with Go 1.26.12 on Linux amd64 using temporary PostgreSQL 17.12 and 18.7 servers with self-signed TLS certificates trusted explicitly by the fixture.

Passed locally:

- go test ./... and go test -race ./...
- go vet ./..., native Linux build, dependency integrity, govulncheck (no known vulnerabilities), and 10-second policy fuzz run (21,128 executions).
- both PostgreSQL versions: writable fixture role, rejection of a direct write inside READ ONLY, unchanged fixture, ordinary query, count, CTE, empty result, NULL, Unicode, duplicate names, row overflow, SQL execution error, large JSON result, oversized protocol message, lock wait cancellation, slow query cancellation with subsequent pg_stat_activity confirmation, invalid CA and hostname mismatch.
- conflicting PG environment settings and sentinel home files in a configuration unit test. Local strace was denied by the execution environment; CI has a separate file-access trace check.
- Extended Query protocol trace on both server versions verified exact user SQL in Parse messages and absence of user SQL when fixed session settings did not match. The trace is only enabled in fixture tests.

First remote CI run passed Linux native build, unit/race/fuzz/vulnerability checks, and both Docker integration jobs. The macOS job was canceled without a build result. Outstanding release evidence: native macOS CI, cancel-connection TLS traffic capture, file-access tracing on an unrestricted runner, and a high-latency performance baseline. Do not claim a process memory hard limit or advertise a release as validated until applicable checks pass.

The parser is built from PostgreSQL 17.7 (pg_query_go v6.2.5); PG18 is tested for the explicitly allowed syntax subset. Newer syntax is rejected if not recognized. The pgx v5.14.1 wire limit is configured to 16 MiB per message body. Query results are still limited independently to 8 MiB encoded JSON.

The CLI restricts DSNs to explicit password-bearing PostgreSQL URLs; client certificate authentication and keyword DSNs are out of scope for this implementation. Cancellation uses the pinned driver's TLS cancellation path and server timeout fallback.

## Local exploratory measurements

One run per case on each temporary instance. These are observations on the shared execution host. The Python parent reported cumulative maximum child RSS over the three invocations.

| PostgreSQL | SELECT 1 | 9 MB cell | 20 MB cell | Maximum child RSS |
|---|---:|---:|---:|---:|
| 17.12 | 446 ms | 175 ms | 242 ms | 34,008 KiB |
| 18.7 | 83 ms | 260 ms | 341 ms | 33,952 KiB |

The large-cell queries returned exit 4 and zero stdout bytes on both versions. The 20 MB cell exceeded the driver's protocol-message limit. These measurements include process launch, TLS connection, execution and cleanup.
