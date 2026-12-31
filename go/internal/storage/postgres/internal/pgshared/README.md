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

This package owns stateless helpers over the `db` contracts plus two narrow
registration seams wired by `queue/reducer` and `supply/impact` at `init` so
leaf subpackages can share supply, queue, and read-snapshot behavior without
importing root. It owns no store, no queue implementation, and no schema.
Cluster-local helpers stay with their cluster; a helper belongs here only
when two or more clusters (or root and a leaf) call it. The deferred
wake-requeue counter and cross-cluster queue SQL fragments moved here with
the queue lane in Wave 1A-L3.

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
  `AbandonedHistoricalFailedWorkItemsPredicateSQL`,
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
- `GoReachabilityScopePrefix`, `QueryTerminalMatchCount`, `ScanSingleCount`,
  `PriorFailureStaleSQL`, `PriorFailureWorkSQL`, `StampRetirementReadmitted` —
  terminal match count, supersede failure-evidence folding, and retirement
  readmission helpers shared by `retirement/store`, `content`, `queue/reducer`,
  and root.
- `ValidateClaimSelector`, `ValidateClaimMutation`,
  `ValidateClaimMutationTenantBoundary`, `ValidateCompleteClaimMutation`,
  `CollectorInstanceProjection*`, `CanonicalCollectorConfigurationsQuery`,
  `CanonicalizeCollectorConfigurations`, `ReducerClaimReadiness*`,
  `ClaimableReadySQL`, `ParkedWaitProbeSQL`, `SourceClaimableSignalQuery`,
  `SourceBackpressureLatchQuery`, `ReadSourceBackpressureLatches`,
  `SourceLatchState`, `EngagedFor`, `BuildSourceClaimableSignalQuery`,
  `BoundedSourceSignalQuery`, `UnpreparedSignalArgs` — workflow claim
  validation, collector-instance projection, reducer claim readiness CTE/gate
  SQL, and source backpressure pacing helpers shared by `workflow/control`,
  `queue/reducer`, and root.
- `FanOutHandles`, `FanOutReadTimeout`, `SetFanOutReadTimeoutQuery`,
  `ScopeIDReader`, `BeginBoundedFanOutRead`, `ClassifyFanOutReadError`,
  `ClaimedAtValue`, `UniqueNonEmptyStrings`,
  `FindInFlightSupplyChainImpactScopesQuery`, `GenerationFreshnessSQL`,
  `NewGenerationFreshnessCheck` — bounded holder-read handles, scope-id
  reader interface, timeout classification, and generation freshness check
  shared by the `supply/fanout` and `supply/evidence` leaves.
- `SupplyChainImpactSupportsBackfill*`,
  `SupplyChainImpactSupportsContractVersion`, `QueryBackfillFactIDs`,
  `SupplyChainImpactOwnerScopeIDExpr`,
  `SupplyChainImpactForeignMemberTokensFunction`,
  `SupplyChainImpactCanonicalKey*`, `SupplyChainImpactFindingIDCoalesce`,
  `SupplyChainImpactPriorityScoreExpr`,
  `SupplyChainImpactHasPayloadFindingIDExpr`,
  `SupplyChainImpactSuppressionStateExpr`,
  `SupplyChainImpactKnownExploitedFillExpr`,
  `AdvisoryGroupProjectionCause`,
  `SupplyChainImpactFactWriteStoppedFailureClass` — deterministic SQL
  expressions, constants, and supports-backfill marker statements shared by
  root, `queue/reducer`, and the supply leaves.
- `ScanSupplyChainImpactFact`, `ScanSizedSupplyChainImpactFact`,
  `ReducerWorkItemID`, `DeltaBaseRequest`, `DeltaBaseResolution`,
  `ResolveDeltaUnionChain`, `ResolveDeltaChainForTarget`,
  `ResolveDeltaBaseAtCommit`, `ResolveDeltaBases` — shared fact scanning,
  deterministic reducer work-item id derivation, and delta-union lineage/base
  resolution delegated from root and called directly by the supply and queue
  leaves.
- `factschema_decode_vulnerability_advisory.go`
  (`DecodeVulnerabilityAdvisorySourceClass`, `AdvisorySourceClassMatches`) —
  the vulnerability advisory source-class decode seam kept in a
  `factschema_decode*.go` file so the payload-usage manifest gate discovers
  it recursively under the postgres loader subtree.
- `FactDecodeError`, `NewFactDecodeError`, `FactschemaEnvelope`,
  `DefaultSchemaMajorVersion`, `PersistedVersionlessSchemaVersion` —
  classified factschema decode error wrapper and envelope adapter shared by
  root decoders and the `secret/trustchain` leaf.
- Registration seams wired by `queue/reducer` and `supply/impact` at `init`:
  - `NewReducerBatchEnqueuer` (with `ReducerBatchEnqueuer` and
    `EnqueueReducerBatch`) — lets the `supply/fanout` leaf admit reducer
    reopen batches through `queue/reducer`'s `ReducerQueue` without importing
    root.
  - `NonCountingFailureClasses` (read by
    `ReducerNonCountingFailureClassPredicateSQL`) — lets the supply leaves
    render the SQL predicate for failure classes exempt from the reducer
    retry budget without duplicating `queue/reducer`'s retry-policy list.
- `DeferredWakeRequeues`, `DeferWakeRequeues`, `WithDeferredWakeRequeues`,
  `RecordWaitingWakeRequeue`, `EmitWaitingWakeRequeue` — the waiting-wake
  requeue counter deferral queue-side wakes record into and root-side
  transaction owners flush after commit.
- `ClaimConflictClass` — the deadlock/serialization classification both
  claim loops share.
- `SQLDB`, `SQLTx` — the `*sql.DB` / `*sql.Tx` adapters over the `db`
  contracts the queue packages and their tests drive; byte-identical core
  methods to the root adapter (which keeps the schema-bootstrap,
  locked-write-batch, and search-COPY methods).
- `ProjectorWorkItemID` — the projector work item id the Ack passes to
  activation.Insert; activation's catch-up query builds it in SQL too.
- `OwnGateCountingClasses`, `OwnGateConsumerDomainStrings`, `SQLStringList`,
  `ActivationWakeSetClause`, `WakeProducerTerminalConsumersSQL`,
  `RecordOwnGateWake`, `WakeOutcome` — the own-gate wake surface.
- Cross-cluster queue SQL fragments: `SupersedeInactiveReducer*` fragments,
  `SupplyChainFanOutDebtSpareSQL`, `ActiveGenerationPredicate`,
  `IncompleteScopeRelationshipGenerationsPredicate`,
  `DeltaSyncBaselineQuery`, `ReprojectReopenedCTE`,
  `UncoveredProjectionWritersQuery`, `ChangedSinceClassificationCTEs`
  and kin, `GraphProjectionPhaseStateSchemaSQL`, `ColumnsPerFactRow`, and
  `EC2InstanceNodeAcceptanceUnitPrefix`.

## Dependencies

The standard library, `github.com/eshu-hq/eshu-sdk/factschema`,
`internal/storage/postgres/db` (the handle contracts),
`internal/storage/postgres/deltachain`,
`internal/storage/postgres/facts/payload` (leaf SQL binding helpers),
`internal/facts/envelope`, `internal/facts`, `internal/scope`,
`internal/telemetry`, `pkg/log`,
`internal/contract/domain`, `internal/contract/model/supply`,
`internal/contract/phase`, `internal/contract/projector`,
`internal/contract/relationship`, `internal/contract/schedule`,
`internal/contract/cross/repo` (Layer 0 contracts),
`internal/workflow`, `internal/workflow/component`,
`internal/storage/postgres/queue`, `internal/storage/postgres/freshness/links`,
`github.com/jackc/pgx/v5`, and
`github.com/jackc/pgx/v5/pgconn` (the driver error type the wake,
claim-conflict, and fan-out read classifiers match SQLSTATEs on). Never the
postgres root package, `internal/reducer`, or `internal/projector`: this
package must stay below every cluster that imports it.

## Telemetry

None. These helpers emit no metrics or spans of their own; callers keep the
instrumentation they already wrap around the statements. `ResolveDeltaBases`
accepts an optional `*slog.Logger` to emit the caller's retention-probe
debug line when non-nil.

## Gotchas / invariants

- Behavior is byte-identical to the root helpers this package replaces; the
  root package reaches each one through a `const`/`var`/`type` alias or thin
  method delegate so the 1A lanes can repoint their own callers without
  duplicating production logic. Do not add forwarding `func` wrappers for
  package-level functions in root — they turn into deadcode-baseline debt.
- `factschema_decode_vulnerability_advisory.go` must keep the
  `factschema_decode*.go` filename pattern so the payload-usage manifest
  gate discovers and checks its `factschema` field reads.
- `NewReducerBatchEnqueuer` and `NonCountingFailureClasses` are populated by
  `queue/reducer` and `supply/impact` at `init`; `EnqueueReducerBatch` fails
  closed if no enqueuer is registered.
- `SetBoundedReadTimeout` only ever narrows `statement_timeout`; the
  `LEAST(...)` arm in its statement is load-bearing for the standby cap.
- `ResolveScopeGenerationCommittedLSN` falls back to the primary WAL tip
  only on a missing or blank generation row, never on a hard query error.
- `CleanStringFilterValues` never returns nil; callers bind the result
  directly as a possibly-empty filter set.
- Every behavioral branch needs a test that fails when the branch flips;
  this package sits inside the diff-scoped mutation gate's postgres tree.
