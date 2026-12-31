# Initial validation

The initial implementation was tested with Go 1.26.12 on Linux amd64 using temporary PostgreSQL 17.12 and 18.7 servers with self-signed TLS certificates trusted explicitly by the fixture.

Passed locally:

- go test ./... and go test -race ./...
- go vet ./..., native Linux build, dependency integrity, govulncheck (no known vulnerabilities), and 10-second policy fuzz run (21,128 executions).
- both PostgreSQL versions: writable fixture role, rejection of a direct write inside READ ONLY, unchanged fixture, ordinary query, count, CTE, empty result, NULL, Unicode, duplicate names, row overflow, SQL execution error, large JSON result, oversized protocol message, lock wait cancellation, slow query cancellation with subsequent pg_stat_activity confirmation, invalid CA and hostname mismatch.
- conflicting PG environment settings and sentinel home files in a configuration unit test. Local strace was denied by the execution environment; the dedicated file-access trace check passed in Linux CI (run 52897529696).
- Extended Query protocol trace on both server versions verified exact user SQL in Parse messages and absence of user SQL when fixed session settings did not match. The trace is only enabled in fixture tests.

Remote CI at 6c77c72 (run 52897529696) passed Linux native build, unit/race/fuzz/vulnerability checks, both Docker integration jobs and the configuration file-access trace. The macOS job was canceled before build because macos-14 was unsupported. CI and the release workflow now select macos-15 with the arm64 assertion unchanged. CI at 1a51519 (run 52899996248) subsequently passed all five jobs, including native macOS arm64. Do not claim a process memory hard limit or advertise a release as validated until applicable checks pass.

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

## Pre-release P1–P3 follow-up

- Policy v2 reports safe diagnostics (AST node/name and character position), static structural SQLSTATE hints, SQL-origin identifiers and connection-stage classifications. Server errors never contain raw server-provided message/detail/hint strings.
- Initialization sends two fixed-statement pipelines with separate Sync/ReadyForQuery boundaries. A protocol trace test counts both Sync messages before the original SQL, and still verifies no user SQL is sent when settings do not match.
- Idle errors close without a cancel connection; successful terminal results are retained despite cleanup I/O failures. Busy errors continue to use the verified TLS cancellation path.
- Expanded SQL cases and whole-row function guard are tested against both PostgreSQL major versions. Sensitive direct catalog reads remain blocked, and PgBouncer remains unsupported.
- New CLI tests exercise explicit row truncation, diagnostic names, JSON escaping and failure without stdout. Startup application_name is checked by the integration test.
- Release checks now fail early on an existing tag or failed tag lookup. Actions are pinned to upstream commit IDs; archive provenance is generated by the release build job (not exercised until a release run).

### 100 ms RTT approximation

On a temporary PG 17.12 database, the TLS pass-through proxy in `tests/latency.py` delays forwarded chunks by 50 ms in each direction. Three invocations per query and binary, including process startup, database authentication, execution and cleanup. The old binary was built using the production Go sources at 1a51519.

| Query | 1a51519 median | Follow-up median | TCP connections (old → new) |
|---|---:|---:|---|
| SELECT 1 | 1623 ms | 1174 ms | 1 → 1 |
| SELECT 1/0 | 1997 ms | 1247 ms | 2 → 1 |

This local approximation shows improved latency and removal of the unnecessary cancel connection. Exact timings depend on network packet grouping and machine load. CI asserts two initialization Sync messages and one dial on a normal SQL failure, which avoids fragile wall-clock thresholds.

Local unit/race and vet checks, both PostgreSQL integration suites, CLI tests and 10-second invariant fuzzing (29,239 executions) passed.

## v0.1.2 follow-up

- Early truncation now stops after one complete extra DataRow, attempts TLS cancellation and disconnects without draining the remainder. A real integration fixture sends early 4 KiB rows followed by a deliberately slow tail: protocol tracing confirms exactly two DataRow messages for max-rows=1, connection closure, and no remaining active marked query. The fixture completed in about 90–100 ms on temporary PG17.12 and PG18.7 servers; this is a local observation, not a general latency guarantee.
- CLI integration covers zero/exact/overflow rows, an error before the extra row (failure), an error after the extra row (truncated success), qualified and quoted identifiers, missing schema and the four additional sensitive catalogs.
- Only successful socket connections are counted in the cleanup test, so IPv6-to-IPv4 fallback does not create a false failure.
- Native Linux builds and release packaging now check the highest required glibc symbol version against the 2.34 baseline. Locally built artifacts required GLIBC_2.34.
- Local Go vet, race tests, real PG17.12/18.7 TLS integration and CLI tests passed. Temporary PostgreSQL instances are isolated fixtures.
