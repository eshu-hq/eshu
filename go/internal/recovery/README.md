# Recovery

## Purpose

`recovery` provides the operator-facing replay and refinalize operations for
the facts-first write plane. `Handler.ReplayFailed` resets dead-lettered or
failed projector or reducer work items back to pending so they re-enter the
queue. `Handler.DrainBacklog` is the safe dead-letter backlog drain for issue
#3560: it defaults to the transient `retry_exhausted` bucket, refuses
manual-review (poison) classes sourced from `internal/projector` triage, and
reports backlog depth before replaying so an operator can watch a drain make
progress. `Handler.Refinalize` re-enqueues projector work for an explicit list of
scopes so their active generations are projected again without rebuilding the
graph from scratch. `Handler.ReplayCollectorGenerations` marks collector
generation commit failures for source-level replay when those failures happened
before normal work-item replay could exist. The source collector clears those
requests only after a later successful commit for the same scope.

## Recovery flow

```mermaid
flowchart LR
    Admin["Admin/API recovery caller"]
    Handler["recovery.Handler"]
    Validate["Validate replay or refinalize filter"]
    Store["ReplayStore interface"]
    Postgres["storage/postgres adapter"]
    Queue["projector or reducer queue"]
    Pipeline["normal write pipeline"]
    Graph["graph/content projection"]

    Admin -->|"ReplayFailed, Refinalize, or ReplayCollectorGenerations"| Handler
    Handler --> Validate
    Validate -->|"invalid stage or empty scope list"| Handler
    Validate -->|"valid request + UTC now"| Store
    Store --> Postgres
    Postgres -->|"reset failed work, enqueue projections, or mark replay requests"| Queue
    Queue --> Pipeline
    Pipeline --> Graph
```

Recovery only changes durable queue or replay-request state. The collector,
projector, or reducer still owns the follow-up source read, graph write, and
content write.

## Ownership boundary

Owns the replay and refinalize value contracts (`ReplayFilter`,
`RefinalizeFilter`, `CollectorGenerationReplayFilter`, `ReplayResult`,
`RefinalizeResult`, `CollectorGenerationReplayResult`) and the `Handler` that
drives them through a `ReplayStore`. The store is implemented in
`internal/storage/postgres`. This package never touches Postgres, the graph
backend, or any network connection directly.

## Exported surface

- `Stage` — string alias for the pipeline stage enum.
- Stage constants: `StageProjector` (`"projector"`), `StageReducer`
  (`"reducer"`).
- `ReplayFilter` — filter for failed-item replay: `Stage` (required),
  `ScopeIDs` (empty means all), `FailureClass`, `ExcludeFailureClasses` (durable
  classes the store must never select, applied store-side), `Limit`.
- `ReplayResult` — outcome of a replay call: `Stage`, `Replayed` count,
  `WorkItemIDs`.
- `DrainableClass` — string alias for a failure class the drain may replay
  without operator force; `DrainableClassRetryExhausted` (`"retry_exhausted"`)
  is the safe transient default.
- `DrainFilter` — safe drain filter: `Stage` (required), `ScopeIDs`,
  `FailureClass` (defaults to `retry_exhausted`; a manual-review class is
  refused), `Limit`.
- `DrainResult` — outcome of a drain: `Stage`, `Replayed`,
  `BacklogDepthBefore`, `WorkItemIDs`.
- `UnsafeReplayFailureClasses` — the sorted durable failure classes that must
  not be replayed blindly (`input_invalid`, `unsafe_payload`, and the
  manual-review triage classes). It is the one source of that set: the admin
  replay endpoint refuses these classes without force, and the supply-chain
  impact holder fan-out does not reopen a dead letter in one of them (#11147).
- `UnsafeReplayFailureClassGuidance` — a copy of the same set mapped to the
  operator guidance the admin refusal returns.
- `RefinalizeFilter` — filter for scope re-projection: `ScopeIDs` (a non-empty
  list) or `AllScopes` (every recoverable scope: active with an active generation, or
  failed with a newest non-superseded generation).
  Exactly one of the two.
- `RefinalizeResult` — outcome of a refinalize call: `Enqueued` count,
  `ScopeIDs`, plus the five rebuild-reset counts `ReducerWorkDeleted`,
  `SharedIntentsReopened`, `ReadinessPhasesCleared`, `GenerationsRetired`, and
  `SharedProjectionAcceptanceCleared`.
  Those five are how an
  operator tells a rebuild that will restore the whole graph from one that will
  come back with only its source-local layer; see
  `docs/public/operate/graph-rebuild-from-facts.md`. `Skipped` reports the
  scopes left out, and `DeltaActive` the re-enqueued scopes whose generation is
  a delta (#7797).
- `DeltaActiveScopes` / `DeltaActiveScopesReport` — the delta-active report
  and its wire form, by the closed outcomes `reindex_requested` (a git
  default-branch scope; the refinalize recorded a per-repository reindex
  watermark in its transaction) and `reindex_unsupported`. A delta generation
  carries only its changed files, so after a graph wipe those scopes stay
  incomplete until a full generation activates. `Report` always returns
  non-nil maps; `Detail` is `DeltaActiveDetail` when the total is non-zero.
  `ReindexRequestsWritten` returns `ReindexRequestsWrittenReport`, the
  `reindex_requests_written` wire form: the exact count of watermarks written
  and up to `DeltaActiveScopeSampleLimit` of their scope ids (never null).
- `DeltaActiveGeneration` / `LogDeltaActive` — one delta-active pair
  (scope, generation, outcome) and the bounded log writer for a committed
  refinalize: the first `DeltaActiveScopeSampleLimit` pairs log at WARN, the
  rest at INFO with the same fields, then one summary WARN ("refinalize
  re-projected delta generations; ... see the response's delta_active_scopes
  for samples") with `delta_active_total`, `reindex_requested`,
  `reindex_unsupported`, `per_scope_warn_limit`, and `per_scope_info_count`. The postgres recovery store calls it after commit.
- `IsGitDefaultBranchScope` / `GitRepositoryScopePrefix` — the one predicate
  for "this scope id names a git default-branch repository scope", the only
  kind a per-repository reindex watermark can force. It trims surrounding
  whitespace, requires the exact prefix and a non-blank remainder, and rejects
  a ref scope (`@`). The refinalize delta-active classification
  (`storage/postgres/rebuild/reset`) and the admin reindex route
  (`query/admin`) both call it; a test in `query/admin` keeps it in agreement
  with `querycontract.CanonicalRepositoryIDForScopeID`, because this package
  must not import the query layer.
- `CollectorGenerationReplayFilter` — filter for collector generation replay
  requests: `CollectorKind` (required and non-blank), `ScopeIDs`,
  `FailureClass`, `Limit`.
- `CollectorGenerationReplayResult` — outcome of a collector generation replay
  request: `Replayed` count and `GenerationIDs`.
- Filter bounds (#10203) — every filter's `Validate` also caps `ScopeIDs` at
  1000 entries and a positive `Limit` at 10000, and rejects a negative
  `Limit`, before any store call. `Limit` 0 keeps its existing meaning
  (unlimited for replay and drain, store-chosen default for collector
  generations); `RefinalizeFilter` has no `Limit`, so only the scope cap
  applies there.
- `ReplayStore` — interface the `Handler` calls: `ReplayFailedWorkItems`,
  `CountDeadLetterBacklog`, and `RefinalizeScopeProjections`, plus
  `ReplayCollectorGenerations`.
- `Handler` — orchestrates recovery through the store; construct with
  `NewHandler`.
- `NewHandler(store ReplayStore) (*Handler, error)` — returns an error if
  `store` is nil.
- `Handler.ReplayFailed(ctx, filter)` — validates filter, delegates to
  `ReplayStore.ReplayFailedWorkItems`.
- `Handler.DrainBacklog(ctx, filter)` — validates the drain filter (refusing
  manual-review classes), reads `CountDeadLetterBacklog` for the before-depth,
  then replays only the drainable rows with the manual-review exclusion applied
  store-side.
- `Handler.Refinalize(ctx, filter)` — validates filter, delegates to
  `ReplayStore.RefinalizeScopeProjections`.
- `Handler.ReplayCollectorGenerations(ctx, filter)` — validates filter,
  delegates to `ReplayStore.ReplayCollectorGenerations`.

See `doc.go` for the full godoc contract.

## Dependencies

Standard library (`context`, `errors`, `fmt`, `strings`, `time`) plus
`internal/projector` for the drain's drainable/manual-review triage classes, so
the drain's safe-bucket default and poison exclusion stay sourced from the single
triage authority rather than re-listed here, and `internal/semanticqueue` for the
`unsafe_payload` quarantine status in the unsafe-replay set. The `ReplayStore` interface is the
only store injection point; the Postgres adapter lives in
`internal/storage/postgres`.

## Telemetry

This package emits no metrics, spans, or logs. Observability around recovery
calls belongs in the `ReplayStore` implementation and the admin handler that
invokes `Handler`.

## Gotchas / invariants

- `ReplayFilter.Stage` must be `StageProjector` or `StageReducer`; any other
  value fails `Validate` and the call returns an error before touching the
  store.
- `DrainBacklog` refuses a manual-review (`projection_bug`,
  `resource_exhausted`) `FailureClass` before any store read or write, so an
  operator cannot drain poison by naming its class. An unscoped drain still
  carries the manual-review exclusion to the store, so a broad selector can
  never replay a poison row. Replaying those classes requires the forced admin
  replay path (moved to `eshu-api`), not the drain.
- A `RefinalizeFilter` must state its breadth: a non-empty `ScopeIDs`, or
  `AllScopes`. An empty filter is rejected, and so is one setting both.
  `AllScopes` serves disaster recovery — rebuilding the graph from preserved
  Postgres facts after a restore, when the operator has no scope list. It is a
  separate field rather than an "empty means all" reading of `ScopeIDs`, so a
  caller bug that drops the scope list cannot turn into a full re-projection of
  the deployment. See
  [Rebuild the graph from facts](../../../docs/public/operate/graph-rebuild-from-facts.md).
- `CollectorGenerationReplayFilter.CollectorKind` is required and must not be
  blank. Collector generation replay is intentionally source-level because the
  original fact stream is not durable when the commit boundary fails before
  queue rows exist.
- `Handler.time()` returns UTC unconditionally. Test assertions against the
  `now` value passed to the store must use UTC.
- Recovery is queue replay, not direct graph mutation. After a replay, the
  projector or reducer re-runs the normal write pipeline including graph writes,
  phase-state publication, and content indexing. Domains that consume
  reducer-derived state still depend on the bootstrap-index phase ordering
  after a mass replay.

## Related docs

- `docs/public/deployment/service-runtimes.md` — admin recovery entry points
- `docs/public/architecture.md` — facts-first bootstrap ordering
- `docs/public/reference/runtime-admin-api.md` — runtime-local recovery route
  shape
