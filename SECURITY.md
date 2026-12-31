# Security policy

Report suspected vulnerabilities privately via GitHub private vulnerability reporting or the repository maintainer. Please omit production credentials, raw query results and personal information.

## Trust model

SQL input can be untrusted. The database, its administrators, deployed objects, the local environment and connection settings are trusted. SQL AST validation and a verified READ ONLY transaction reduce accidental writes through the CLI. Views, RLS, operators, implicit casts, foreign tables, type I/O and extensions can have side effects. This is not an object sandbox or a substitute for a least-privilege database role.

TLS verification is required, including cancellation connections. Credentials are read from PG_READONLY_DSN, so processes sharing the local identity may access them. Output may contain sensitive data. No query, server error detail, credential or result logging is intended. The database itself may log queries. Result byte limits do not limit database execution memory or total process RSS. Cancellation can be best effort during network failure; server-side timeouts provide additional protection.


Direct references to selected sensitive pg_catalog relations (including pg_authid, pg_stat_activity, pg_stats, pg_statistic, pg_hba_file_rules and pg_largeobject) are denied. Other relations are governed by the role's privileges. This is a query-policy restriction, not a comprehensive data-access boundary; user-readable views and server-side objects may indirectly expose equivalent information.

PostgreSQL also supports functional field notation: a qualified missing field can resolve to a function accepting a whole row. The policy conservatively rejects qualified names matching non-allowlisted composite-compatible single-argument built-ins from the PG17/18 catalogs. Catalog integration tests detect new candidates. This can reject legitimate columns with these names; deployed objects and server-managed schemas must remain trusted. New functions, overloaded operators, custom type conversions and server-side views are not sandboxed by AST validation.

Diagnostic names are extracted from the submitted input and positions are numeric. Raw server error messages remain private, including for structural SQLSTATEs, because server-side code may emit arbitrary values using those SQLSTATEs.

Opt-in row truncation retains only the requested number of rows. Once a complete additional row is received, the tool attempts TLS cancellation and forcibly closes the dedicated connection without draining or requiring a successful terminal response. A truncated result does not certify the remainder of the query; errors observed before the extra row, resource limits and request deadlines still fail. Without truncation, a successful terminal response is required. Disconnecting the read-only connection rolls back its transaction. Cleanup I/O errors do not invalidate completed results; request deadlines still apply.
