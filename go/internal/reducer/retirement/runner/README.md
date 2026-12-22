# reducer/retirement/runner

Package `runner` is the reducer side-runner that drives operator repository
retirements from fenced `repository_retirements` tombstones (#10822).

## S1 scaffold posture

Slice S1 wires no stages. The reducer builds the runner only when
`ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED=true` (default `false`), and
`Run` logs a WARN at start when the stage list is empty. A claim then runs
the full lease discipline — claim, heartbeat, plan-hash stamp — and parks
back to `pending` at `EmptyStagesBackoff`, so enabling the runner in S1
proves the claim path without changing any retirement outcome. The API
trigger's inline purge remains the production path until the S5 cutover;
graph retraction (S3) and purge stages land behind the same `Stage` seam.

## Contract

- `Store` is the claim-store seam; production wiring passes
  `storage/postgres/retirement.Store` directly.
- `RunOnce` claims at most one tombstone. The heartbeat goroutine renews
  every `HeartbeatInterval` (clamped below the lease TTL); `ErrLeaseLost`
  cancels the per-attempt context, and the goroutine is joined before
  `RunOnce` returns on every path.
- With `PlanHash` set, an unstamped row is stamped by compare-and-set and a
  drifted stored hash fails the row with `plan_hash_mismatch` instead of
  resuming under a different plan.
- Stages run sequentially under `context.WithDeadline(attemptCtx,
  rec.ClaimUntil)`: no stage statement may outlive the lease. After the
  stage list (or a stage failure) the row parks back to `pending`; stages
  own durable progress through the tombstone's phase and cursor.

## Telemetry

- `eshu_dp_repository_retirement_runner_claims_total{outcome}` —
  `claimed`, `empty`, `error`, once per `RunOnce`.
- `eshu_dp_repository_retirement_runner_heartbeats_total{outcome}` —
  `renewed`, `lease_lost`, `error`, once per heartbeat attempt. A sustained
  `lease_lost` rate means attempts outlive their lease (raise the TTL or
  find the slow stage); `error` means the heartbeat statement itself is
  failing while the lease may still lapse.
- WARN logs: empty stage list at start, plan-hash mismatch fail-closed,
  cycle failures. The 3 AM question "is the runner claiming, and are its
  leases surviving?" is answerable from the two counters alone.
