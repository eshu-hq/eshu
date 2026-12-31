# storage/postgres/retirement

Package `retirement` is the lease-claim store over `repository_retirements`
for the repository retirement runner, the `ScopeRetirementStore` over
`scope_retirements` for standalone non-repository collector scope retirement
(`standalone.go`, `standalone_sql.go`, `standalone_purge.go`), and the
schema retirement table census (`table_census.go`). The reducer's retirement
runners drive both claim/purge flows through this package while `retirement/store`
owns single-transaction repository mark, fence, and purge.

## Ownership boundary

This package owns the repository runner's statements: `ClaimNext`, `Heartbeat`,
`CompareAndSetPlanHash`, `Park`, and `Fail` (`store.go`, `lease.go`), the
S2 stage writes in `barrier.go` — `AdvancePhase`, `StampIntentBarrier`,
and `DeleteSharedIntentsBatch` — and the S3 durable graph progress in
`graph_cursor.go` — `AdvanceGraphCursor`. `ClaimNext` also returns the
`RowsDeleted` ledger so a resumed census can read flags earlier stages
recorded (notably `ParameterRetractSkippedKey`). Tombstone mutations write only
`repository_retirements`; `DeleteSharedIntentsBatch` also deletes chunked
2b rows from `shared_projection_intents` and
`shared_projection_unroutable_intents` while atomically updating
`repository_retirements.rows_deleted` in the same statement.

It also owns standalone collector scope retirement (`ScopeRetirementStore`,
`standalone.go`, `standalone_sql.go`, `standalone_purge.go`), including
`PreviewScopes`, `FenceScopes`, `GetByID`, `ClaimNextPending`,
`RecordGraphRetracted`, `ScheduleRetry`, `PurgeStandaloneScope`,
`IsRepositoryScope`, and `IsSupportedStandaloneCollectorKind`, plus the
schema retirement census (`RetirementCensusUnclassified`, `table_census.go`).
It depends only on `internal/storage/postgres/db`, `facts/keys`,
and contract/scope packages, never on the parent `postgres` package.

## Claim contract

- A row is claimable when it is open (`readmitted_at IS NULL`), fenced
  (`fenced_at IS NOT NULL`, migration 552 + the phase-1 fence stamp), and due:
  `pending`/`blocked`/`repairing_graph` with `next_attempt_at <= NOW()`, or
  `running` with an expired (or null) `claim_until`.
- Selection orders by `next_attempt_at`, `requested_at`, `retirement_id` and
  locks `FOR UPDATE SKIP LOCKED LIMIT 1` in the same statement as the claim
  update, so concurrent claimers take disjoint rows without waiting.
- Each claim increments `lease_epoch` and `attempt_count`, sets
  `claim_until = NOW() + leaseTTL`, clears `blocked_reason`, stamps
  `takeover_at` when the previous state was `running` (`TookOver`), and
  returns `intent_barrier_at` so a resumed barrier never re-stamps blindly.

## Stage writes (S2)

- `AdvancePhase` moves `phase` forward only from the caller's expected
  phase; `ErrPhaseMismatch` names a drifted phase under a live lease.
- `StampIntentBarrier` stamps `intent_barrier_at = clock_timestamp()` and
  returns it.
- `DeleteSharedIntentsBatch` locks the tombstone row `FOR UPDATE` under
  the lease guard on `($1, $2, $3)`, deletes at most `limit` rows per
  table (default 10,000) matching `repository_id = $4 OR scope_id = ANY($5)`
  through a `WITH doomed ... LIMIT $6` delete, and atomically merges the
  deleted count into `repository_retirements.rows_deleted` (`jsonb_set`)
  in the same statement so committed chunks are never uncounted and a
  stale runner gets `ErrLeaseLost` without touching a re-admitted
  repository. Blank lease, repository, or scope ids fail closed.

## Stage writes (S3)

- `AdvanceGraphCursor` records one completed graph-retract step:
  `graph_step_cursor` advances monotonically under the lease guard plus
  the caller's expected phase, and a non-zero delta merges into
  `rows_deleted` under the step's key in the same statement (a keyless
  or negative delta fails closed before any statement). A stored phase
  or cursor already past the caller reports `ErrPhaseMismatch`; a lost
  lease reports `ErrLeaseLost`.

## Claimed purge helpers (S4)

- `purge_claim.go` owns the lease-guarded claimed-purge tombstone helpers
  (`ClaimPurgeTombstone`, `ProbeClaimedPurge`, `MergeLedgerAdditive`,
  `FinalizeClaimedTombstone`, `ResolvePurgeTxTimeout`,
  `ResolvePurgeMaxGenerations`) driven by the parent `postgres` package's
  single-transaction `PurgeClaimedRetirement`. Both claim and finalize
  guard on `(retirement_id, readmitted_at IS NULL, state = 'running',
  phase = 'purge', lease_owner, lease_epoch, claim_until > clock_timestamp())`.

## Lease fencing

Every post-claim tombstone mutation guards on `(retirement_id,
readmitted_at IS NULL, state = 'running', lease_owner, lease_epoch)`. Zero
guarded rows means `ErrLeaseLost` and no write, so a stale owner after
takeover cannot heartbeat, park, fail, re-plan, advance, stamp, or ledger
the row. `CompareAndSetPlanHash` returns `ErrPlanHashMismatch`, and
`AdvancePhase` returns `ErrPhaseMismatch`, when the lease holds but the
stored value drifted; callers fail closed on both.

## Telemetry

This package emits none. The runner records claim, heartbeat, and stage
outcomes on `eshu_dp_repository_retirement_runner_claims_total`,
`eshu_dp_repository_retirement_runner_heartbeats_total`, and
`eshu_dp_repository_retirement_runner_stages_total`; see the runner package
and the Retirement Trigger And Purge telemetry reference.
