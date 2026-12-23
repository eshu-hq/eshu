# reducer/retirement/runner

Package `runner` is the reducer side-runner that drives operator repository
retirements from fenced `repository_retirements` tombstones (#10822).

## S2 posture

The reducer builds the runner only when
`ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED=true` (default `false` until the
S5 cutover), wiring `QuiesceStage` then `BarrierStage`. The API trigger's
inline purge remains the production path until S5; graph retraction (S3)
and purge/finalize (S4) land behind the same `Stage` seam. A claim that
clears both S2 stages parks back to `pending` at `graph_retract`.

- `QuiesceStage` (2q) re-asserts the fence predicates over the captured
  graph scopes: live projector/reducer leases park the row `blocked`
  (`projector_lease_live`, `reducer_lease_live`), live generations or
  actionable reducer rows fail it closed (`quiesce_not_reached`), and a
  missing graph capture fails it closed (`missing_graph_capture`). Quiet
  scopes advance `fenced`/`quiesce` to `barrier`.
- `BarrierStage` (2b/2b') deletes the repository's shared and unroutable
  intents in chunks (recording the totals in `rows_deleted`), stamps
  `intent_barrier_at` only when it deleted rows or no stamp exists yet (a
  resume that deletes nothing preserves the stamp), then waits until no
  pre-barrier `repo_graph_writer` lease remains live
  (`shared_lease_live`; maintenance leases never block) before advancing
  `barrier` to `graph_retract`. Each stage is a no-op past its phase, so a
  resumed attempt never re-runs completed work.

## Contract

- `Store` is the claim-store seam; production wiring passes
  `storage/postgres/retirement.Store` directly. Stages take their own
  narrow store seams (`QuiesceStore`, `BarrierStore`) plus function seams
  the wiring adapts from `storage/postgres`, so this package never imports
  the parent postgres package.
- `RunOnce` claims at most one tombstone. The heartbeat goroutine renews
  every `HeartbeatInterval` (clamped below the lease TTL); `ErrLeaseLost`
  cancels the per-attempt context, and the goroutine is joined before
  `RunOnce` returns on every path.
- With `PlanHash` set, an unstamped row is stamped by compare-and-set and a
  drifted stored hash fails the row with `plan_hash_mismatch` instead of
  resuming under a different plan.
- Stages run sequentially under a live lease-deadline context initialized
  to `rec.ClaimUntil` and extended whenever `Heartbeat` renews
  `claim_until`: long stages stay live under a renewed lease while a
  lapsed lease cancels with `context.DeadlineExceeded`, so no stage
  statement can outlive the lease. Stages return `ParkError` (park
  `blocked`) or `FailError` (fail closed) instead of writing terminal
  state themselves; `RunOnce` stops the heartbeat before the park/fail
  write, reports the outcome, and returns no error for a designed
  park/fail. Other stage errors park back to `pending` at the retry
  backoff and return wrapped.

## Telemetry

- `eshu_dp_repository_retirement_runner_claims_total{outcome}` —
  `claimed`, `empty`, `error`, once per `RunOnce`.
- `eshu_dp_repository_retirement_runner_heartbeats_total{outcome}` —
  `renewed`, `lease_lost`, `error`, once per heartbeat attempt. A sustained
  `lease_lost` rate means attempts outlive their lease (raise the TTL or
  find the slow stage); `error` means the heartbeat statement itself is
  failing while the lease may still lapse.
- `eshu_dp_repository_retirement_runner_stages_total{stage,outcome}` —
  `stage` `quiesce` or `barrier`; `outcome` `advanced`, `parked`,
  `failed`, or `error`, once per stage execution (a stage skipped on
  resume records nothing). A `parked` rate names which wait holds
  retirements (pair it with the tombstone's `blocked_reason`); `failed`
  names rows an operator must re-fence.
- Structured logs on `PhaseReduction`: quiesce lease waits and advance,
  barrier intent-delete totals, barrier stamp, pre-barrier lease waits
  naming the oldest blocking lease, designed parks, and fail-closed rows.
  The 3 AM question "is the runner claiming, are its leases surviving, and
  where are tombstones waiting?" is answerable from these signals.
