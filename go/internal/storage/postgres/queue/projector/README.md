# Postgres projector work queue

## Purpose

This package holds `ProjectorQueue`, the Postgres-backed claim/ack/fail
queue for projector work over `fact_work_items`. It owns the projector
claim scan, the ack (including the ack journal and the delta-baseline
fence), fail and heartbeat fencing, superseded-generation handling, the
config-state drift trigger hook, zombie-generation healing, and replay of
succeeded work.

## Ownership boundary

This package owns projector-row SQL and lease fencing. The reducer queue
(`queue/reducer`) owns reducer rows and the waiting set-aside; a projector
Ack calls it for the generation-active wake. Shared SQL fragments and the
waiting-wake requeue deferral live in `internal/pgshared`. The parent
`postgres` package owns ingestion, schema, and the root stores that call
this queue. This package must not import the parent `postgres` package.

## Exported surface

- `ProjectorQueue`, `NewProjectorQueue(database, leaseOwner, leaseDuration)`,
  `WithDatabase`, `WithClaimSourceSystem`: queue value and construction.
- Claim/ack/fail entry points used by the projector runtime and the root
  stores (`Claim`, `Ack`, `Fail`, heartbeat and reopen helpers).
- `ProjectorWorkItemID`: the work item id derivation activation also
  builds in SQL (the definition lives in `internal/pgshared`).
- `GoEvidenceFencer`: the consumer-side fence interface the fail path
  calls; structurally identical to the root retirements declaration.
- Exported SQL fragments and bounds the root package and its tests compose
  against (`ClaimProjectorWorkQuery`, `AckPostCommitWakeTimeout` via the
  reducer queue, journal and marker-fence queries).
