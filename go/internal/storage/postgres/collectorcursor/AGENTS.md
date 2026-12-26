# collectorcursor Agent Rules

Scoped instructions for `go/internal/storage/postgres/collectorcursor/`.
Repository root `AGENTS.md` and `go/internal/storage/postgres/README.md` still
apply.

## Invariants

- Never import `github.com/eshu-hq/eshu/go/internal/storage/postgres` from
  non-test files in this package.
- Keep `collectorScopeCursorSchemaSQL` in `sql.go` in exact parity with
  `migrations/556_collector_scope_cursors.sql` (`TestDDLMigrationParity`).
- Never widen `collector.CommitExecutor` to add `QueryContext` or
  `QueryRowContext`; keep `CompareAndAdvance` and `TouchUnchanged` on
  `ExecContext` + `RowsAffected()`.
- Preserve `TouchUnchanged` leaving `cas_version` unchanged and checking
  `WHERE ... AND cas_version = $expected`.
- Keep `CASConflictError` non-terminal (`TerminalFailure() bool { return false }`)
  and without an unregistered `FailureClass()` method unless the central
  failure-class registry explicitly registers one.
- Keep `collector_scope_cursors` free of secondary indexes and row triggers:
  all queries must remain primary-key `Index Scan` operations proven by
  `store_live_test.go` against live PostgreSQL 18.
