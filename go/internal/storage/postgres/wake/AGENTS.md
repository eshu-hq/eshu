# Postgres Work-Wake Agent Rules

- NEVER acquire a `*sql.DB` pooled connection for `LISTEN`. Always use a single dedicated unpooled `*pgx.Conn` via `pgx.ConnectConfig`.
- Keep every channel identifier strictly `< 63` bytes (`<= 62` bytes), lowercase ASCII `[a-z0-9_]`, validated by `ValidateChannel`.
- Never emit `pg_notify` outside the work mutation's transaction when a transaction is active; keep `WithTxCoalescer` idempotent so at most one `pg_notify` per distinct channel runs per transaction.
- Any change to wake signals or reconnect behavior must pass `-race` tests against live PostgreSQL 18 (commit wake, rollback silence, `pg_terminate_backend` reconnect + immediate wake, and clean `ctx.Done()` teardown).
- Keep all Go and Markdown files in this package under 500 lines.
