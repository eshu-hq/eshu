# internal/storage/postgres/internal/pgshared

The shared-helper leaf for the Postgres storage layer: the small set of
helpers every domain cluster in `go/internal/storage/postgres` calls, kept
below all of them so no cluster has to import the root package.

## Purpose

The postgres decomposition wave splits the postgres root package into domain subpackages.
A census of the root package found a handful of true cross-cluster hub
helpers — the read-snapshot fencing helpers, `cleanStringFilterValues`,
`listFactsByKindPageSize`, `rowsAffected`, `sleepContext`, and the winners
wake error classifier — called from the supply, queue, facts, and content
clusters alike. Its prep step hoists exactly those helpers here, byte-identical
in behavior, before any cluster moves. The `internal` path segment confines
the package to the postgres subtree, so the hoist adds no public API.

## Ownership boundary

This package owns only stateless helpers over the `db` contracts. It owns no
store, no queue, no schema, and no domain SQL beyond the three snapshot
statements its own helpers issue. Cluster-local helpers stay with their
cluster; a helper belongs here only when two or more clusters already call
it. The deferred wake-requeue counter (`deferWakeRequeues` in the root
package) deliberately did not move in 1A-0: its flush method and its emit
call site live in files an active sibling branch owns, so it moves with the
queue lane instead.

## Exported surface

- `WithReadOnlyRepeatableRead`, `WithLSNFencedOrRepeatableRead` — run a load
  in one read-only repeatable-read transaction, or on an LSN-fenced standby
  with the repeatable-read fallback.
- `CapturePrimaryWALLSN`, `ResolveCurrentPrimaryWALMinLSN`,
  `ResolveScopeGenerationCommittedLSN` — resolve the standby replay fence
  for multi-scope and single-generation reads.
- `SetBoundedReadTimeout`, `QueryScopeIDsRaw` — narrow `statement_timeout`
  inside a fenced read, and run a raw single-column scope-id query.
- `PrimaryCurrentWALLSNQuery`, `ScopeGenerationCommittedLSNQuery`,
  `SetBoundedReadTimeoutQuery` — the exact statements above, exported so
  root guard tests can keep pinning their plans.
- `CleanStringFilterValues` — trim, drop blanks, dedupe, and sort a filter
  list before it is bound into a query.
- `ListFactsByKindPageSize` — the 500-row fact hydration page size; the root
  package aliases its constant here and a test pins it to `factBatchSize`.
- `RowsAffected` — an Exec result's row count, zero when uncountable.
- `SleepContext` — wait for a duration or for context cancellation.
- `WinnersWakeContentionError`, `ClassifyWinnersWakeError`,
  `DefaultWinnersWakeLockTimeout`, `WinnersWakeLockTimeoutSQL` — the
  winners-wake lock-contention classification the supply lane and the
  queue lane both need.
- `ActiveFactWorkItemsScopeStateCTE`, `ActiveFactWorkItemsScopeJoinWhere`,
  `ActiveFactWorkItemsFromWhere`, `ActiveFactWorkItemsCTE`,
  `ActiveFactWorkItemsPerRowCTE`, `ActiveCollectorScopesCTE`,
  `RetentionHashID` — the active fact-work-item filter family and the
  active collector scope set the status store leaf (`status/store`) and
  the root observers compose verbatim, plus the retention-event hashed
  identifier the retention writer stamps and the changed-since read
  recomputes.
- `RelationshipDigest`, `RelationshipCandidateID`, `InsertCandidateSQL`,
  `InsertResolvedSQL`, `UpsertRelationshipCandidates`,
  `UpsertResolvedRelationships` — the relationship candidate and resolved
  write helpers shared by `RelationshipStore` and `intents` generation replace.
- `PriorFailureStaleSQL`, `PriorFailureWorkSQL` — the jsonb prior-failure
  fold expressions shared by queue supersede statements and retention chunk
  predrain.

## Dependencies

The standard library, `internal/storage/postgres/db` (the handle contracts),
`internal/storage/postgres/facts/payload` (leaf SQL binding helpers),
`internal/contract/relationship` and `internal/contract/cross/repo` (Layer 0
contracts), and `github.com/jackc/pgx/v5/pgconn` (the driver error type
`ClassifyWinnersWakeError` matches SQLSTATEs on). Never the postgres root
package, `internal/reducer`, or `internal/projector`: this package must
stay below every cluster that imports it.

## Telemetry

None. These helpers emit no metrics, spans, or logs of their own; callers
keep the instrumentation they already wrap around the statements.

## Gotchas / invariants

- Behavior is byte-identical to the root helpers this package replaces; the
  root package reaches each one through a `const`/`var`/`type` alias so the
  1A lanes can repoint their own callers file-by-file. Do not add forwarding
  `func` wrappers in root — they turn into deadcode-baseline debt.
- `SetBoundedReadTimeout` only ever narrows `statement_timeout`; the
  `LEAST(...)` arm in its statement is load-bearing for the standby cap.
- `ResolveScopeGenerationCommittedLSN` falls back to the primary WAL tip
  only on a missing or blank generation row, never on a hard query error.
- `CleanStringFilterValues` never returns nil; callers bind the result
  directly as a possibly-empty filter set.
- Every behavioral branch needs a test that fails when the branch flips;
  this package sits inside the diff-scoped mutation gate's postgres tree.
