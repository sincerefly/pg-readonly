# pg-readonly

A lightweight PostgreSQL CLI that enforces read-only transactions and AST-based SQL allowlisting, with bounded JSON output for AI agents, scripts, and everyday diagnostics.

## Status

Initial implementation. Validate against a temporary database before production use. The support targets are PostgreSQL 17 and 18, Linux amd64 and macOS arm64. The release workflow tests these targets.

## Install

Build with Go 1.26.12 or later and a C compiler (CGO is required by the PostgreSQL parser).

```sh
CGO_ENABLED=1 go build -o pg-readonly ./cmd/pg-readonly
```

For published versions, download a native archive and verify SHA256SUMS from [Releases](https://github.com/sincerefly/pg-readonly/releases).

## Query

Set PG_READONLY_DSN privately via your secret manager. Use a PostgreSQL URL with explicit username, nonempty password, host and database. URL-encode credentials. Port defaults to 5432. TLS always verifies both certificate and hostname. The only accepted URL parameters are sslmode=verify-full and sslrootcert (an explicit CA path or system). Keyword DSNs, Unix sockets, client certificates, service files and other PG environment variables are unsupported.

```sh
printf 'SELECT count(*) FROM public.orders;' | pg-readonly query --timeout 10s --max-rows 100
```

```json
{"columns":[{"name":"count","type_oid":20}],"rows":[["42"]]}
```

Text values use PostgreSQL's text representation, with JSON null for SQL NULL. The stable row positions preserve duplicate names. Empty results have an empty rows array. Only stdout contains results; check the exit code even when bytes were written.

### SQL and limits

- One SELECT statement, with schema-qualified tables, ordinary joins, subqueries, nonrecursive read-only CTEs, aggregation, ordering and pagination.
- Supported functions include count, sum, avg, min, max, lower, upper, length, trim, abs, round, now, date_trunc, extract and timezone. Explicit qualification may only be pg_catalog. Unknown SQL constructs are rejected. See internal/policy and its test corpus for the precise subset.
- No DML, DDL, COPY, row locks, SELECT INTO, recursive CTEs, table functions, EXPLAIN or transaction/session commands.
- Only UTF8 server databases are supported. Fixed session settings include UTF8, standard_conforming_strings=on, search_path=pg_catalog, UTC, ISO/YMD, ISO-8601 intervals, hexadecimal bytea and extra_float_digits=3. UTC/date settings affect query semantics. Specify a business time zone explicitly.
- 64 KiB SQL, 30 seconds total request budget, 5 seconds connection, 2 seconds lock wait, 1,000 rows, 128 columns, 8 MiB encoded JSON. Lower request limits with flags. A 16 MiB wire message body limit is additional protection, not a total RSS bound. Parsing and cleanup have separate practical cancellation limitations.
- No automatic LIMIT, partial success, or automatic retry. Queries may still scan or sort large tables.
- stderr contains one JSON error object on normal error paths. Exit codes 1 (database/network/I/O), 2 (usage/config/syntax), 3 (policy or unconfirmed conditions), 4 (resource/time limit), 130 (interrupt).

## Security

See [SECURITY.md](SECURITY.md). The tool constrains queries made through this CLI on a trusted database. Use a dedicated least-privilege role in production. The tool cannot prevent the same credentials from being used in another client. It does not sandbox server objects or redact returned data.

## Development

```sh
go mod verify
go vet ./...
go test -race ./...
go test ./internal/policy -run '^$' -fuzz FuzzValidate -fuzztime 10s
bash tests/integration.sh 17
bash tests/integration.sh 18
```

Integration tests require Docker, OpenSSL and Go. They create a disposable TLS-enabled PostgreSQL container and never use a production DSN.

Release workflow runs on explicit version tags or manual dispatch on main. It tests before publication, builds native CGO archives, includes licenses and publishes SHA256SUMS. Existing releases are not overwritten. Ordinary pushes only run CI.
