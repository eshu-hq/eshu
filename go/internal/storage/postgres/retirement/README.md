# storage/postgres/retirement

Package `retirement` is the lease-claim store over `repository_retirements`
for the repository retirement runner (#10822). The reducer's retirement
runner claims fenced tombstones through it; the parent `postgres` package
still owns opening, fencing, purging, and reading tombstones.

## Ownership boundary

This package owns the runner's statements: `ClaimNext`, `Heartbeat`,
`CompareAndSetPlanHash`, `Park`, and `Fail` (`store.go`, `lease.go`), plus
the S2 stage writes in `barrier.go` — `AdvancePhase`, `StampIntentBarrier`,
`DeleteSharedIntentsBatch`, and `AddRowsDeleted`. Tombstone mutations write
only `repository_retirements`; `DeleteSharedIntentsBatch` is the exception
(the chunked 2b delete over `shared_projection_intents` and
`shared_projection_unroutable_intents`). It depends only on
`internal/storage/postgres/db` (`db.ExecQueryer`), never on the parent
package, so the parent directory stays within its file budget.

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
- `DeleteSharedIntentsBatch` deletes at most `limit` rows per table
  (default 10,000) matching `repository_id = $4 OR scope_id = ANY($5)`
  behind an `EXISTS (SELECT 1 FROM repository_retirements WHERE ...)`
  lease guard on `($1, $2, $3)` through a `WITH doomed ... LIMIT` delete,
  and fails closed on a blank lease, repository, or scope id so a stale
  runner cannot touch a re-admitted repository and the predicate can never
  widen.
- `AddRowsDeleted` additively merges a per-table count into the
  `rows_deleted` JSONB ledger (`jsonb_set` on the existing total), so the
  2b totals survive after both intent tables read zero at purge time.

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
