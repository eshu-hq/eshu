# storage/postgres/retirement

Package `retirement` is the lease-claim store over `repository_retirements`
for the repository retirement runner (#10822 S1). The reducer's retirement
runner claims fenced tombstones through it; the parent `postgres` package
still owns opening, fencing, purging, and reading tombstones.

## Ownership boundary

This package owns only the claim statements: `ClaimNext`, `Heartbeat`,
`CompareAndSetPlanHash`, `Park`, and `Fail` on `Store`. It writes no table
other than `repository_retirements` and depends only on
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
  `claim_until = NOW() + leaseTTL`, clears `blocked_reason`, and stamps
  `takeover_at` when the previous state was `running` (`TookOver`).

## Lease fencing

Every post-claim mutation guards on `(retirement_id, readmitted_at IS NULL,
state = 'running', lease_owner, lease_epoch)`. Zero guarded rows means
`ErrLeaseLost` and no write, so a stale owner after takeover cannot
heartbeat, park, fail, or re-plan the row. `CompareAndSetPlanHash` returns
`ErrPlanHashMismatch` instead when the lease holds but the stored plan hash
drifted; callers fail closed on it.

## Telemetry

This package emits none. The runner records claim and heartbeat outcomes on
`eshu_dp_repository_retirement_runner_claims_total` and
`eshu_dp_repository_retirement_runner_heartbeats_total`; see the runner
package and the Retirement Trigger And Purge telemetry reference.
