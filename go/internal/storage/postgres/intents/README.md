# internal/storage/postgres/intents

PostgreSQL stores for shared projection intents, partition leases, bounded-unit
acceptance rows, same-generation repo-dependency replacement, and unroutable
intent quarantine records.

## Purpose

This package isolates the shared-projection persistence surface from the
`go/internal/storage/postgres` root package. It persists durable intents across
shared projection domains, coordinates partition lease claims and releases,
tracks monotonic bounded-unit acceptance generations, replaces same-generation
repo-dependency projections atomically, and quarantines unroutable intents.

## Ownership boundary

This package owns the PostgreSQL read/write stores and DDL helpers for:

- `shared_projection_intents` and `shared_projection_partition_leases`
- `shared_projection_acceptance`
- `shared_projection_unroutable_intents`

It does not own reducer queue scheduling, relationship generation activation,
or accepted-generation lookup adapters that bridge `RelationshipStore` (those
stay in `go/internal/storage/postgres`).

## Exported surface

- `SharedIntentStore`, `NewSharedIntentStore`, `SharedIntentFilter`,
  `SharedIntentSchemaSQL`, `ListStaleEpochRepoDepCandidatesSQL` — intent reads,
  batched upserts, completion marking (with monotonic `projection_epoch`
  stamping via `MarkIntentsCompletedWithEpoch`), bounded stale-epoch reopen
  (`ReopenStaleEpochIntents`), history/fence queries, generation probes, and
  partition lease claim/release.
- `SharedProjectionAcceptanceStore`, `NewSharedProjectionAcceptanceStore`,
  `SharedProjectionAcceptance`, `SharedProjectionAcceptanceSchemaSQL` —
  advance-only acceptance upserts, single/batched lookups, and row estimates.
- `SharedIntentAcceptanceWriter`, `NewSharedIntentAcceptanceWriter`,
  `NewSharedIntentAcceptanceWriterWithInstruments` — atomic intent plus
  acceptance persistence and same-generation repo-dependency replace.
- `SharedProjectionUnroutableIntentStore`,
  `NewSharedProjectionUnroutableIntentStore`,
  `SharedProjectionUnroutableIntentSchemaSQL` — durable unroutable-intent
  quarantine writer.
- `ColumnsPerSharedIntent`, `AcceptanceColumnsPerRow`,
  `DeleteStaleResolvedSQL`, `ListRepoDependencyPrunedReposSQL`,
  `LookupAcceptanceBatchSQL`, `PartitionLeaseClaimSummary`,
  `PartitionLeaseReleaseSummary` — shared SQL and span-summary constants used
  by storage guards and cross-store tests.

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/storage/postgres/db` — database handle, transaction, and locked
  write batch contracts.
- `go/internal/storage/postgres/lock` — sorted deferred-maintenance advisory
  repository locks.
- `go/internal/storage/postgres/array` — PostgreSQL array binding helpers.
- `go/internal/storage/postgres/internal/pgshared` — shared relationship
  candidate/resolved write and digest helpers.
- `go/internal/contract/intent`, `go/internal/contract/domain`,
  `go/internal/contract/cross/repo`, `go/internal/contract/code/call`,
  `go/internal/contract/relationship` — Layer 0 domain and intent contracts.
- `go/internal/telemetry` — acceptance upsert and stale-write metric
  instruments and structured log attributes.

## Telemetry

- Metrics: `eshu_dp_shared_acceptance_upserts_total`,
  `eshu_dp_shared_acceptance_upsert_duration_seconds`, and
  `eshu_dp_shared_acceptance_stale_writes_total` (emitted by
  `SharedIntentAcceptanceWriter` when instruments are wired);
  `SharedProjectionAcceptanceStore.AcceptanceRowCount` backs
  `eshu_dp_shared_acceptance_rows`.
- Spans: `ClaimPartitionLease` and `ReleasePartitionLease` label locked write
  batches with `PartitionLeaseClaimSummary` and `PartitionLeaseReleaseSummary`.
- Logs: `WARN` `"shared acceptance stale write skipped; stored generation is newer"`
  with phase `shared` when the advance-only acceptance guard skips stale rows.

## Gotchas / invariants

- `ClaimPartitionLease` and `ReleasePartitionLease` require a handle
  implementing `db.LockedWriteBatcher`; other handles return
  `db.ErrLockedWriteBatchUnsupported` without executing SQL.
- `SharedProjectionAcceptanceStore.UpsertReportingStale` enforces advance-only
  monotonicity and locks rows in byte-sorted primary-key order (`COLLATE "C"`)
  matching `buildSharedProjectionAcceptanceRows`.
- `SharedIntentAcceptanceWriter.ReplaceRepoDependencyGenerationIntents`
  acquires sorted advisory repo locks before locking the claimant work row or
  pruning rows, rolling back and retrying on a wider lock set rather than
  locking incrementally.
- `SharedIntentStore.UpsertIntents` preserves existing `completed_at` values via
  `COALESCE`; only explicit retract reopening, rebuild reset, or stale-epoch
  backfill (`ReopenStaleEpochIntents`) clears `completed_at`.
- `ReopenStaleEpochIntents` classifies rows with the runner's
  `accepted.GateOnActive` authority: cross-repo source runs
  (`repo_dependency[:<scope>]`) reopen only when `relationship_generations`
  is active. Rows awaiting scope or relationship activation are neither
  reopened nor stamped. Only rows with no live acceptance are stamped, and
  that predicate is re-checked under the row lock. The one-row-per-unit
  reopen bound is per call, not across overlapping calls.

## Related docs

- `go/internal/storage/postgres/exported-surface-guide.md`
- `docs/internal/observability/telemetry-coverage-reducer-core.md`
