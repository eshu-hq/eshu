# Runtime PostgreSQL reader access (`go/internal/runtime/postgres`)

`Access` owns one writer pool and either one private reader pool or an opt-in
inventory of direct physical-reader pools. Runtime callers use `Writer()` for
primary access, `ReadAtOrAfterLSN` (`db.LSNFencedReader`) for bounded
LSN-fenced standby reads with primary fallback, `Ping` and `Stats` for
readiness and pool telemetry, and `OpenStandbyGaugeReaderOrPrimary` for
background queue-depth gauge refreshers.

See `doc.go` for the package godoc contract.

## Ownership boundary

This package owns:

- Writer/reader pool configuration (`LoadConfig`, `Config`, `ReadRouting`,
  `LoadRoleAttestedConfig`, `ConfigureRoleAttestors`).
- Physical primary lineage validation, same-cluster restart recovery, and
  divergent-lineage latching (`Open`, `Ping`, `Close`, `OpenFailureSummary`).
- Direct physical reader member qualification, allocator reservations, and
  in-place standby requalification (`reader_members.go`, `reader_allocator.go`,
  `reader_fleet.go`, `reader_requalify.go`).
- LSN-fenced standby read routing (`ReadAtOrAfterLSN`, `LSNFencedDecision`) for
  bounded heavy supply-chain reducer reads (`#11938`).
- Shared-snapshot export build qualification tracking and startup logs
  (`snapshot_export_qualification.go`, `snapshot_export_logs.go`, `#7957`).
- Bounded standby gauge reader construction (`OpenStandbyGaugeReaderOrPrimary`,
  `#11233`).
- Reader stage, pool, member, snapshot-export, and LSN-fenced telemetry
  (`Observer`, `ContextObserver`, `NewObserver`, `RegisterPoolMetrics`).

## Configuration

- `ESHU_POSTGRES_DSN` selects the writer (`ESHU_CONTENT_STORE_DSN` is the
  fallback).
- `ESHU_POSTGRES_READ_DSN` selects physical streaming reader candidates. When
  omitted, it resolves to the writer DSN at startup with a separate read-only
  session pool on the primary.
- `ESHU_POSTGRES_READ_TOPOLOGY` (`primary` or `standby`) explicitly declares
  the reader route; required with a distinct reader DSN when the Postgres role
  boundary (`ESHU_POSTGRES_ROLE_CONTRACT_JSON`) is enabled.
- `ESHU_POSTGRES_READ_ROUTING` selects the routing mode (`off` default, or
  `lsn-fenced` for LSN-fenced standby reads).
- `ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT` (default `15s`, max `15s`)
  caps one LSN-fenced standby read statement via `SET LOCAL statement_timeout`.
- `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` (default `250ms`, max `500ms`) bounds
  standby WAL replay catchup polling in `ReadAtOrAfterLSN` before falling back
  to primary.
- `ESHU_POSTGRES_MAX_OPEN_CONNS` and `ESHU_POSTGRES_MAX_IDLE_CONNS` are totals
  shared across writer and reader pools; `ESHU_POSTGRES_READ_MAX_OPEN_CONNS`
  and `ESHU_POSTGRES_READ_MAX_IDLE_CONNS` tune the reader share.
- `ESHU_POSTGRES_EXPECTED_SYSTEM_ID` optionally pins writer bootstrap to an
  externally supplied physical cluster ID.
- `ESHU_POSTGRES_READ_MEMBERS` optionally names one or more physical standbys
  as JSON objects with `id`, direct `host`, and numeric `port` fields,
  inheriting credentials, database, and TLS from `ESHU_POSTGRES_READ_DSN`.
- `ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS` optionally declares PostgreSQL
  reader builds qualified for shared-snapshot export below PostgreSQL 18.7
  (`#7957`).
- `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT` bounds server session lifetime after a
  client stops answering (see `storage/postgres/deadclient`).

## LSN-fenced standby routing and lineage safety

`ReadAtOrAfterLSN` verifies borrowed standby connections against the published
writer lineage (`fenceReaderIdentity`), polls `pg_last_wal_replay_lsn() >= $1`
within `LSNWaitTimeout`, and executes the caller callback inside a read-only
repeatable-read transaction with `SET LOCAL default_transaction_read_only = on`
and `SET LOCAL statement_timeout`. When routing is off, `minLSN` is blank, the
standby lags past `LSNWaitTimeout`, or the standby fails with `SQLSTATE 40001`
or a transport/recovery/timeout error, `ReadAtOrAfterLSN` falls back once to a
read-only repeatable-read transaction on `Writer()`. Deterministic callback
errors return directly without retrying on primary.

Startup validates a writable primary and its system/database identity, reads
its postmaster-start microseconds (incarnation), insert timeline, and flushed
WAL position, and publishes that identity to both pools. A same-cluster restart
on the same timeline at or past the flushed-LSN watermark recovers in place; a
promoted primary (new timeline) or restored snapshot (flushed WAL behind the
watermark) latches `Access` to `ErrWrongTopology` until restart.

A restarted direct reader member whose frozen incarnation or resolved addresses
changed is requalified once per fleet borrow (`tryRequalifyMember`): the fleet
re-reads its identity over a throwaway connection and republishes the pinning
only after proving the lined-up system identifier, database, and standby role.

`ErrWrongTopology`, `ErrReaderStale`, and `ErrReaderUnavailable` re-export the
shared `storage/postgres/db` sentinels. Driver errors from the writer pool are
wrapped with `boundederr.NewConnector` (`#7253`); reader errors use fixed
`privateError` texts while preserving `errors.Is`/`errors.As` unwrapping and
redaction-safe `OpenFailureSummary` diagnostics (`#8486`).

The application database roles need `EXECUTE` on
`pg_catalog.pg_control_system()` on both writer and reader connections.

## Background gauge standby reader

`OpenStandbyGaugeReaderOrPrimary` (`config.go`, `#11233`) gives `cmd/reducer`
and `cmd/ingester` a bounded (`<= 4` open connections) read-only
(`default_transaction_read_only=on`, `target_session_attrs=standby`) `*sql.DB`
for background Family 16 `QueueObserverStore` gauge refreshers whenever
`ESHU_POSTGRES_READ_DSN` names a distinct standby endpoint (with optional
`ESHU_POSTGRES_READ_MEMBERS`), falling back to the primary `*sql.DB` with a
no-op closer otherwise.

## Operator signals

- `NewObserver` emits `eshu_dp_postgres_reader_stage_duration_seconds`
  (`role`, `stage`, `outcome`), `eshu_dp_postgres_reader_member_attempts_total`
  (`member_ordinal`, `outcome`),
  `eshu_dp_postgres_reader_snapshot_export_denials_total` (`reason`,
  registered for contract compatibility; denial emission lives in `eshu-api`),
  `eshu_dp_postgres_reader_lsn_fenced_decisions_total` (`decision`),
  `eshu_dp_postgres_reader_lsn_fenced_wait_duration_seconds`, and
  `postgres.reader_access` stage spans (parented to the request span via
  `ContextObserver`) plus `postgres.reader_query_start` span events with
  backend PID and peer address on recording spans.
- `RegisterPoolMetrics` registers `eshu_dp_postgres_reader_pool_connections`,
  `eshu_dp_postgres_reader_pool_waits_total`,
  `eshu_dp_postgres_reader_pool_wait_duration_seconds`,
  `eshu_dp_postgres_reader_member_qualified`,
  `eshu_dp_postgres_reader_member_connections`,
  `eshu_dp_postgres_reader_member_reservations`,
  `eshu_dp_postgres_reader_member_waiters`, and
  `eshu_dp_postgres_reader_snapshot_export_qualified` from in-memory pool,
  allocator, and atomic verdict state with no SQL during scrapes.
- `Access.observe` also adds reader stage durations to `db.StageTimingsFrom(ctx)`
  when present.
- Structured logs: `postgres.writer.lineage`, `postgres.reader.member_requalified`,
  `postgres.reader.snapshot_export_declaration`,
  `postgres.reader.snapshot_export_qualification`, and `postgres.store.error`.

## Verification

From `go/`, run:

```bash
go vet ./internal/runtime/postgres/...
go test -race -count=1 ./internal/runtime/postgres/...
```

Env-gated disposable live proofs (`ESHU_READER_TEST_WRITER_DSN`,
`ESHU_READER_TEST_READER_DSN`, `ESHU_READER_TEST_SECOND_READER_DSN`,
`ESHU_READER_TEST_RESTART_PRIMARY=1`, `ESHU_READER_TEST_LINEAGE_SWAP=1`) skip
cleanly when unset.
