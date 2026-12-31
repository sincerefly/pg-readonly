# Security policy

Report suspected vulnerabilities privately via GitHub private vulnerability reporting or the repository maintainer. Please omit production credentials, raw query results and personal information.

## Trust model

SQL input can be untrusted. The database, its administrators, deployed objects, the local environment and connection settings are trusted. SQL AST validation and a verified READ ONLY transaction reduce accidental writes through the CLI. Views, RLS, operators, implicit casts, foreign tables, type I/O and extensions can have side effects. This is not an object sandbox or a substitute for a least-privilege database role.

TLS verification is required, including cancellation connections. Credentials are read from PG_READONLY_DSN, so processes sharing the local identity may access them. Output may contain sensitive data. No query, server error detail, credential or result logging is intended. The database itself may log queries. Result byte limits do not limit database execution memory or total process RSS. Cancellation can be best effort during network failure; server-side timeouts provide additional protection.
