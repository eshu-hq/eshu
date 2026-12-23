# Postgres queue failure/backoff helpers

## Purpose

This package holds the failure-classification and retry-backoff helpers
shared by the Postgres projector and reducer work queues. It is the
`queue/` leaf of the storage/postgres split (#6693) and, for now, holds only
the pure helper files the split hoisted out of the parent package and the
failure-class label bound (`failure_class_label.go`). The
queue types themselves (`ProjectorQueue`, `ReducerQueue`) stay in the parent
`postgres` package until their own later `queue/projector/` and
`queue/reducer/` moves.

## Ownership boundary

This package owns failure-cause reconciliation (`QueueFailureMetadata`,
`DeadLetterTriageMetadata`) and retry-delay computation
(`ComputeRetryDelay`, `DefaultRetryMaxDelayFallback`,
`DefaultJitterSource`), plus the shared `reopened_at` value of the
fact_work_items re-drive upserts (`ReopenedAtUpsertValue`, #9320), and the
replay retry-allowance SET fragment carried by the three operator replay paths
(#11182), the poison-liveness sweep (#11217), and the activation wake
re-enqueue (`activationWakeSetClause`, #11184)
(`ReplayRetryAllowanceAssignments`). The parent
`postgres` package owns the queue types
that call these helpers, the claim/fail/ack SQL, and the lease fencing.
`internal/projector/failure` owns the operator-facing triage classification
this package's dead-letter path defers to.

## Exported surface

- `QueueFailureMetadata(cause error, fallbackClass string) (string, string, string)`
- `DeadLetterTriageMetadata(cause error, stage string, retryable bool) (string, string, string)`
- `ComputeRetryDelay(baseDelay, maxDelay time.Duration, jitterFraction float64, attempt int, jitterSource func() float64) time.Duration`
- `MaxFailureDetailsBytes`, `MaxFailureMessageBytes` (consts, 4096 and 1024)
- `BoundedFailureClassLabel(class string) string` and `FailureClassOtherLabel` (const): bound a `failure_class` metric label to `^[a-z0-9_]{1,64}$`, else `other` (#7386)
- `DefaultRetryMaxDelayFallback time.Duration` (const)
- `DefaultJitterSource() float64`
- `OutstandingStatusesSQL` (const SQL text): the single-sourced
  `fact_work_items` status list that keeps the queue from draining
  (`'pending', 'retrying', 'claimed', 'running'`, #13218); both content search
  index drain predicates probe `status IN (OutstandingStatusesSQL)` so
  terminal failed, dead_letter, and superseded rows do not hold the drain open
- `ReopenedAtUpsertValue` (const SQL text): the `reopened_at` value of every
  `ON CONFLICT (work_item_id) DO UPDATE` that re-drives a fact work item to
  pending; stamps `EXCLUDED.updated_at` only when the conflicting row had
  finished (#9320)
- `ReplayRetryAllowanceAssignments` (const SQL text): the SET-list fragment of
  the five carriers: admin replay, recovery replay, bounded drain (#11182),
  the poison-liveness sweep (`storage/postgres/poison`, #11217), and the
  activation wake re-enqueue (`activationWakeSetClause`, #11184). It sets a
  projector or reducer row's `replay_attempt_baseline` to its kept
  `attempt_count` (#11184), resets `admission_wait_attempts` and
  `source_paced_waits` to 0, and consumes `cross_scope_replay_required`
  (the replayed run is the owed rerun, #11159), so a replayed or recovered
  row gets a new row's retries without lowering the claim fence

See `doc.go` for the godoc contract.

## Dependencies

- `internal/projector/failure` for `TriageFailure`.
- `math/rand/v2` for jitter.

## Telemetry

None. Every function here is a pure computation; the queue types that call
them own the retry-surge counters and failure-class attributes.

## Gotchas / invariants

- `ReopenedAtUpsertValue` reads `fact_work_items.status`, the conflicting
  row's status before the update. It only works inside an
  `INSERT INTO fact_work_items ... ON CONFLICT DO UPDATE` that does not alias
  the target table and whose inserted `updated_at` is the writer's timestamp. Keep `pending`, `retrying`,
  `claimed`, and `running` on the keep branch: stamping an expired claim that
  a sweep re-drives would understate its age and hide a stall.
- `OutstandingStatusesSQL` must list exactly the keep-branch statuses of
  `ReopenedAtUpsertValue` and `RequeueReasonUpsertValue`
  (`TestOutstandingStatusesSQLMatchesReopenBranches` pins this): the drain
  predicates and the reopen stamps share one definition of outstanding, so a
  status added to one and not the other either holds the drain open for a row
  the queue would re-drive, or drains past a row the queue still owns.
- `ReplayRetryAllowanceAssignments` must never lower `attempt_count`: every
  projector worker shares one lease owner, so `work_item_id` and
  `attempt_count` together are the claim fence (#11185). Its column references are unqualified so it fits both the
  aliased admin UPDATE and the recovery UPDATE; neither FROM list may expose a
  column named `stage`, `attempt_count`, `replay_attempt_baseline`, or
  `admission_wait_attempts`. Each carrier pairs the fragment with an
  `attempt_count` raise to at least 1 on projector and reducer rows (a dead letter can be
  at attempt 0). The five carriers are admin replay, recovery replay, bounded
  dead-letter drain, the poison-liveness sweep, and the activation wake
  re-enqueue (`activationWakeSetClause`, #11184). The lockstep tests read the
  five shipped SET lists (`TestReplayUpdateClauseCarriesRetryAllowance`,
  `TestRecoveryReplayTemplatesCarryRetryAllowance`,
  `TestReplayAllowanceCarriersRaiseAttemptCount`,
  `TestActivationWakeSetClauseMatchesReplayReset`).

- `QueueFailureMetadata` and `DeadLetterTriageMetadata` never change a
  self-classifying error's own class or details; they only supply a
  fallback. Changing that precedence changes which failure_class lands on
  retrying and dead-lettered rows.
- Failure text is bounded here, at the Fail-time writer, and nowhere else
  (#7407): the message to `MaxFailureMessageBytes` and the details to
  `MaxFailureDetailsBytes`, cut on a rune boundary after `sanitizeFailureText`,
  ending in `...[truncated: <original> bytes, kept <n>]`. The marker counts
  toward the limit. `failure_class` is not bounded; it only holds constants.
  The bound is deliberately not in SQL and not in the #7320 supersede fold, so
  the stored evidence and the `prior_failure` copy of it stay equal. The
  "was this the cause's own details" test compares the unbounded text, because
  the two limits differ.
- `ComputeRetryDelay`'s doubling loop is the actual overflow guard for a
  large attempt count against a multi-minute base delay; `maxBackoffShift`
  only bounds loop iterations. Do not "simplify" the loop to
  `baseDelay*(1<<attempt)` — that overflows `time.Duration` and wraps
  negative.
- Do not import the parent `postgres` package or `storage/postgres/poison`:
  both import this package, so either import is a cycle.

## Related docs

- [Postgres storage](../README.md)

## Verification

From `go/`, run `go test ./internal/storage/postgres/... -count=1` and
`go vet ./internal/storage/postgres/...`. From the repository root, run
`scripts/verify-package-docs.sh`.
