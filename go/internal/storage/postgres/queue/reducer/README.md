# Postgres reducer work queue

## Purpose

This package holds `ReducerQueue`, the Postgres-backed claim/ack/fail
queue for reducer work over `fact_work_items`, and the reducer waiting
set-aside (`reducer_waiting_items`): the deferral map, the park, every
wake statement, the bounded narrowed park, the audit, and the backstop.

## Ownership boundary

This package owns reducer-row and waiting-row SQL, claim readiness
composition (the readiness SQL builders themselves live in
`internal/pgshared`), lease fencing, replay/reopen, and the
stale-generation sweep. The projector queue (`queue/projector`) imports
it for the wakes a projector Ack owes. The parent `postgres` package owns
the root stores (relationship, supply-chain winners, ingestion) that call
the exported wake surface. This package must not import the parent
`postgres` package.

Import it as `reducerqueue` at call sites that also import
`internal/reducer`.

## Exported surface

- `ReducerQueue`, `NewReducerQueue(database, leaseOwner, leaseDuration)`,
  `WithDatabase`: queue value and construction.
- `Enqueue` / `EnqueueReducerBatch`, `Claim`, `Ack` / `AckBatch`, `Fail`,
  heartbeat, `ReopenSucceeded` / `ReopenSucceededBatch`, replay entry
  points, and `ReducerStaleGenerationSweeper`.
- Waiting surface: `WaitingDeferral*`, `ReducerWaitingAuditor`, the
  `Wake*` post-commit and in-transaction wake statements, and the wake
  timeouts (`AckPostCommitWakeTimeout`, `PostCommitExactPhaseWakeTimeout`).
- `IsNonCountingReducerRetryFailureClass`,
  `NonCountingReducerRetryFailureClasses`, readiness and claim SQL
  fragments the root status surface composes against.
