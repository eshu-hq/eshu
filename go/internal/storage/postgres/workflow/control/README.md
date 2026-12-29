# internal/storage/postgres/workflow/control

The workflow control plane: `WorkflowControlStore` and the SQL it issues
over the workflow runs, work items, claims, scanner targets, and
collector-instance tables.

## Purpose

The coordinator drives ingestion through this store. It creates runs and
work items under open-target and quota guards, claims and heartbeats them
with fencing and lease rules, paces reducer and scanner claims, advances
scanner discovery cursors and target admission, repairs collector-instance
projections, retires never-claimed work, expires stale runs, and reconciles
run state. The coordinator-state, queue-depth, fairness, claim-statistics,
and source-backpressure consults read the same tables for the coordinator
loop and status publication.

## Ownership boundary

This package owns the control tables' statements and the store's claim,
pacing, quota, scanner, reconciliation, and retirement behavior. It does
not own status publication (the root status readers), fact storage, or the
reducer claim path. Helpers shared with the root package — collector
projection derivation, claim-readiness SQL, claim validation, and pacing
latch fragments — live in `internal/pgshared`, so this package never
imports the root package and the root reaches the store only through
compatibility aliases.

## Exported surface

- `WorkflowControlStore`, `NewWorkflowControlStore` — the store and its
  constructor over a `db.ExecQueryer`.
- `WorkflowControlSchemaSQL`, `WorkflowCoordinatorStateSchemaSQL` — the
  schema statements `EnsureSchema` applies, also registered in the root
  bootstrap.
- `BackfillCollectorInstanceProjections` — the collector-instance
  projection repair entry point.
- Claim, pacing, quota, scanner, and retirement error values
  (`ErrWorkflowClaimRejected`, `ErrScannerTargetNotAuthorized`, and peers)
  that callers classify retry and rejection behavior with.
