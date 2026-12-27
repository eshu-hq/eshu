# Postgres generic collector scope cursors

## Purpose

This package owns the PostgreSQL persistence boundary for
`collector_scope_cursors` (migration
`556_collector_scope_cursors.sql`): one CAS-fenced cursor row per
`(collector_instance_id, collector_kind, scope_id)` enabling non-Git satellite
collectors to perform conditional upstream fetches (`If-None-Match` / ETag,
Terraform state serial checks, updated-since watermarks, Kubernetes
`resourceVersion` watch resume) and commit cursor updates atomically with
generation facts or under a claim-fenced unchanged transaction.

## Ownership boundary

This package owns:
- `collector_scope_cursors` Go DDL parity (`SchemaSQL`) and `EnsureSchema`.
- Bounded validation (`ValidateKey`, `ValidateUpdate`) matching the table's
  `CHECK` constraints.
- Point reads (`Store.GetCursor`) and `ExecContext` + `RowsAffected()` CAS
  mutations (`CompareAndAdvance`, `TouchUnchanged`).
- `collector.GenerationStateWriter` adapters (`CompareAndAdvanceWriter`,
  `TouchUnchangedWriter`) with optional CAS-conflict handling callbacks.

This package does not own:
- Satellite wire decoding or `Request.Config["host_scope_cursor"]` injection
  (owned by `internal/collector/extensionhost`).
- Ingestion or claim-fenced transaction orchestration (owned by
  `internal/storage/postgres` and `internal/collector`).
- Legacy monotonic vulnerability rolling-window cursor tables
  (`vulnerability_nvd_window_cursors`, `vulnerability_ghsa_window_cursors`),
  which remain in `internal/storage/postgres/vulnerability`.

## Exported surface

- `Key`, `Cursor`, `Update`, `Outcome` (`OutcomeComplete`, `OutcomePartial`,
  `OutcomeUnchanged`) — typed cursor key, stored snapshot, and write payload.
- `ErrCASConflict`, `CASConflictError` — sentinel and non-terminal typed CAS
  mismatch error (`Unwrap() -> ErrCASConflict`, `TerminalFailure() -> false`).
- `ValidateKey`, `ValidateUpdate` — fail-closed boundary validation enforcing
  key non-blankness, byte caps, control-character bans, and compact JSON
  metadata bounds (`<= 4096` bytes, `<= 16` entries).
- `Store`, `NewStore`, `SchemaSQL`, `GetCursor`, `CompareAndAdvance`,
  `TouchUnchanged` — schema, read, and CAS write operations.
- `CompareAndAdvanceWriter`, `TouchUnchangedWriter`, `WriterOption`
  (`WithIgnoreCASConflict`, `WithOnCASConflict`, `WithOnSuccess`) —
  `collector.GenerationStateWriter` builders for in-transaction cursor updates.
- `GetCursorQuery`, `InsertInitialCursorQuery`,
  `CompareAndAdvanceCursorQuery`, `TouchUnchangedCursorQuery` — shipped SQL
  constants pinned by live `EXPLAIN (ANALYZE, BUFFERS)` tests.

See `doc.go` for the full godoc contract.

## Dependencies

- `internal/collector` — `GenerationStateWriter` and `CommitExecutor` types.
- `internal/storage/postgres/db` — narrow `ExecQueryer` and `Executor` SQL
  interfaces.

## Telemetry

None directly. Callers such as `extensionhost` supply `WithOnCASConflict` and
observe cursor decisions through `eshu_dp_collector_cursor_decisions_total`.

## Gotchas / invariants

- **Never import the parent `internal/storage/postgres` package.** Keep this
  leaf independent like `vulnerability/` and `db/`.
- **Do not widen `collector.CommitExecutor`.** Both `CompareAndAdvance` and
  `TouchUnchanged` rely exclusively on `ExecContext` + `RowsAffected()`.
- **PG18 `jsonb_out` headroom:** Go validates compact JSON metadata at
  `<= 4096` bytes while the database `CHECK` allows `<= 4224` bytes of
  `metadata::text` to accommodate PostgreSQL's `: ` / `, ` formatting spaces.
- **`TouchUnchanged` never increments `cas_version`.** It checks
  `cas_version = $expected` and updates only `last_unchanged_at`,
  `last_generation_id`, and `last_outcome = 'unchanged'`.
- **`CASConflictError` leaves `FailureClass()` unset** so `ClaimedService`
  records retryable `commit_failure` without introducing an unregistered
  failure-class label.

## Related docs

- [Postgres storage](../README.md)
- [Migrations](../migrations/README.md)
- Design rationale: `docs/internal/design/generic-collector-cursors-and-delta-infra.md`
