# pg-readonly

A lightweight PostgreSQL CLI that enforces read-only transactions and AST-based SQL allowlisting, with bounded JSON output for AI agents, scripts, and everyday diagnostics.

## Status

Initial implementation. Validate against a temporary database before production use. PostgreSQL 17 and 18, Linux amd64 and macOS arm64 are tested in CI.

## Install

Build with Go 1.26.12 or later and a C compiler (CGO is required by the PostgreSQL parser).

```sh
CGO_ENABLED=1 go build -o pg-readonly ./cmd/pg-readonly
```

For published versions, download a native archive and verify SHA256SUMS from [Releases](https://github.com/sincerefly/pg-readonly/releases). The Linux amd64 archive requires glibc 2.34 or later (e.g. Debian 12 or Ubuntu 22.04; not Debian 11). On older Linux distributions, build from source with a compatible Go toolchain and C compiler.

## Query

Set PG_READONLY_DSN privately via your secret manager. Use a PostgreSQL URL with explicit username, nonempty password, host and database. URL-encode credentials. Port defaults to 5432. TLS always verifies both certificate and hostname. The only accepted URL parameters are sslmode=verify-full and sslrootcert (an explicit CA path or system). Keyword DSNs, Unix sockets, client certificates, service files and other PG environment variables are unsupported.

```sh
printf 'SELECT count(*) FROM public.orders;' | pg-readonly query --timeout 10s --max-rows 100
```

```json
{"columns":[{"name":"count","type_oid":20}],"rows":[["42"]]}
```

Text values use PostgreSQL's text representation, with JSON null for SQL NULL. The stable row positions preserve duplicate names. Empty results have an empty rows array. Only stdout contains results; check the exit code even when bytes were written.

Use `pg-readonly --help` for syntax, or `pg-readonly capabilities` for machine-readable discovery without connecting. Direct PostgreSQL connections are supported. PgBouncer and other poolers/proxies that filter startup parameters or multiplex transactions are not validated or supported. The client sets `application_name=pg-readonly/<version>`.

### SQL and limits

- One SELECT statement, with schema-qualified tables, ordinary joins, subqueries, nonrecursive read-only CTEs, aggregation, ordering and pagination.
- Supported expressions include common aggregates, date and string functions, window functions, regular expressions, arrays, VALUES, row comparisons and LIKE ESCAPE. Explicit function qualification may only be pg_catalog. Run `pg-readonly capabilities` for the current function and operator allowlists, blocked system relations and resource limits. Unknown explicit functions and syntax are rejected.
- No DML, DDL, COPY, row locks, SELECT INTO, recursive CTEs, table functions, EXPLAIN or transaction/session commands.
- Only UTF8 server databases are supported. Fixed session settings include UTF8, standard_conforming_strings=on, search_path=pg_catalog, UTC, ISO/YMD, ISO-8601 intervals, hexadecimal bytea and extra_float_digits=3. UTC/date settings affect query semantics. Specify a business time zone explicitly.
- 64 KiB SQL, 30 seconds total request budget, 5 seconds connection, 2 seconds lock wait, 1,000 rows, 128 columns, 8 MiB encoded JSON. Lower request limits with flags. A 16 MiB wire message body limit is additional protection, not a total RSS bound. Parsing and cleanup have separate practical cancellation limitations.
- The default is all-or-nothing. With explicit `--truncate`, only the first max-rows rows are retained, and a result exceeding that count includes `"truncated": true`. Once a complete extra row is observed, the client stops reading, attempts TLS cancellation, and closes the connection without awaiting the remaining result. Errors before that point, request deadlines, and output-byte or wire limits still fail with no stdout. A truncated result guarantees only the returned rows, not successful execution of the entire SQL. PostgreSQL may still perform substantial work before rows are returned. No automatic SQL rewriting or retry. Queries may still scan or sort large tables.
- stderr contains one JSON error object on normal error paths. Errors may provide a 1-based character position in the submitted SQL, a qualified identifier from that SQL, an AST node type and SQLSTATE. Unqualified table references (except in-scope CTEs) return SCHEMA_REQUIRED with the table name. Server-provided message/detail/hint text is never exposed. Connection errors distinguish DNS, TCP, TLS verification/configuration, authentication and connection timeouts where the driver provides sufficient evidence. Exit codes 1 (database/network/I/O), 2 (usage/config/syntax), 3 (policy or unconfirmed conditions), 4 (resource/time limit), 130 (interrupt).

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

### Release

To publish a new stable version, update the root `VERSION` file (one newline-terminated `vMAJOR.MINOR.PATCH` value), commit the change and push or merge it into `main`. CI detects a version increase and calls the Release workflow; it runs the full reusable checks exactly once before building and publishing native CGO archives, licenses, SHA256SUMS and GitHub build provenance attestations. Ordinary branch pushes and pull requests run checks only.

Explicit matching version tags and manual dispatch on main are also supported. The requested version must match `VERSION` and the commit must be in main history. Existing releases and tags pointing to different commits are never overwritten. If publication failed after creating the tag, rerun the release for the same commit and version.
