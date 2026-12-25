# Postgres AWS freshness trigger store

## Purpose

This package persists AWS Config/EventBridge event-driven refresh triggers
(`aws_freshness_triggers`) so the workflow coordinator can claim, hand off,
or fail them without losing a trigger to a crash between claim and
completion. It is the `freshness/aws/` leaf of the storage/postgres split
(#6693).

## Ownership boundary

This package owns the DDL, upsert, claim, reap, and completion SQL for
`aws_freshness_triggers`, and the `AWSFreshnessStore` type that runs them.
`cmd/webhook-intake` builds the store to normalize and coalesce inbound AWS
events; the eshu-workflow satellite builds it to claim queued triggers, hand
them off to a planned workflow, or fail them. `internal/coordinator/aws/freshness`
owns the `Trigger`/`StoredTrigger`/`TriggerStatus` domain types this package
persists and reads back.

This is one of the three `freshness/{aws,gcp,incident}/` trigger stores that
share a `StoreTrigger`/`ClaimQueuedTriggers`/`ReapExpiredTriggerClaims`/
`MarkTriggersHandedOff`/`MarkTriggersFailed` lifecycle the coordinator and
webhook listener build (#6693 decision N4). `vulnerability/`'s source-state
store has none of that lifecycle and did not follow them into this split.

## Exported surface

- `AWSFreshnessStore` with `NewAWSFreshnessStore(database db.ExecQueryer)`.
- `EnsureSchema`, `StoreTrigger`, `ClaimQueuedTriggers`,
  `ReapExpiredTriggerClaims`, `MarkTriggersHandedOff`, `MarkTriggersFailed`,
  `MarkTriggersDeferred`.
- `AWSFreshnessSchemaSQL()` returns the DDL.

See `doc.go` for the godoc contract.

## Dependencies

- `internal/storage/postgres/db` for the shared `ExecQueryer`/`Rows`
  contracts.
- `internal/coordinator/aws/freshness` for the `Trigger`/`StoredTrigger`/
  `TriggerStatus`/`EventKind` domain types this package persists and scans.

## Telemetry

None of its own. `cmd/webhook-intake` and the eshu-workflow satellite wrap
the injected `db.ExecQueryer` in their own `InstrumentedDB`
(`StoreName: "aws_freshness_triggers"`) before constructing this store, so
call-level tracing and metrics are the caller's responsibility, not this
package's.

## Gotchas / invariants

- `ClaimQueuedTriggers` sets a `claim_expires_at` lease
  (`claimedAt+leaseDuration`) so a mid-batch handoff abort or coordinator
  crash cannot strand a row at `claimed` forever; `ReapExpiredTriggerClaims`
  requeues it once the lease expires (#4576).
- Every claim bumps `claim_fencing_token`, and `MarkTriggersHandedOff`/
  `MarkTriggersFailed` only complete a row whose current token still matches
  the token the caller received from `ClaimQueuedTriggers`: a stale claimant
  whose lease was reaped and re-claimed by a different owner cannot complete
  a claim it no longer holds (#4576, raised in PR #4682 review).
- `MarkTriggersDeferred` (#12470) returns a fenced claim to `queued` with a
  `not_before` time, clears the claim fields, and keeps the fencing token.
  `ClaimQueuedTriggers` skips a queued row whose `not_before` is later than
  the claim time. The coordinator uses this when a component-routed trigger
  could not get a work item yet (its bucket's run already exists, or the
  target is open in another run). The claim scan still walks
  `aws_freshness_triggers_status_received_idx`; `not_before` is a row filter.
  Migration `488_aws_freshness_triggers_not_before.sql` adds the column.
  Rollback window: a binary from before #12470 claims `queued` rows without
  looking at `not_before`, and fails a trigger no in-tree instance
  authorizes as `unauthorized_target`. Rolling the coordinator back while
  rows are deferred therefore fails those rows instead of letting them
  wait. The exposure is the rows deferred within the last bucket (1h by
  default, 24h at most); the next delivery for the same freshness key or
  the next scheduled scan covers them.
- `StoreTrigger`'s `ON CONFLICT (freshness_key)` upsert never overwrites a
  `claimed` row's ownership fields; it only bumps `duplicate_count` and lets
  a genuinely new (non-claimed) trigger's fields replace the stored ones.
  It never writes `not_before`, so a new delivery for a deferred key stays
  deferred until the stored wait ends.
- Do not import the parent `postgres` package: that is an import cycle.
  `cmd/webhook-intake` and the eshu-workflow satellite import this package
  directly instead.

## Related docs

- [Postgres storage](../../README.md)

## Verification

From `go/`, run `go test ./internal/storage/postgres/... -race -count=1` and
`go vet ./internal/storage/postgres/...`. From the repository root, run
`scripts/verify-package-docs.sh`.
