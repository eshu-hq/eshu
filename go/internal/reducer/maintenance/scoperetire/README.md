# Standalone Scope Retirement Runner

Owns the lease-claimed reducer maintenance runner for operator-initiated
standalone non-repository collector scope retirement (#12770).

## Ownership

- Claims due `scope_retirements` rows in `state = 'pending'` using
  `FOR UPDATE SKIP LOCKED` with a bounded lease (`lease_owner`, `claim_until`).
- Requires a non-nil `GraphRetractor` (`ErrGraphRetractorRequired`) and never
  falls through to Postgres purge without Neo4j graph retraction.
- Retracts Neo4j graph state for the retired `scope_id` (index-anchored edges
  first, then zero-degree orphan node deletion and shared-node demotion; never
  bare `DETACH DELETE`).
- Runs the census-derived Postgres purge (`PurgeStandaloneScope`) and completes
  the tombstone.
- Releases the lease with bounded backoff on transient graph or Postgres errors.

## Dependencies

- `go/internal/telemetry`: structured reduction phase attributes.
- `go/pkg/log`: structured error logging.
- Storage and graph retraction are injected via narrow local interfaces (`Store`, `GraphRetractor`) from `go/cmd/reducer`.

## Telemetry

Emits structured `slog` events with `telemetry.PhaseAttr(telemetry.PhaseReduction)`,
`retirement_id`, `scope_id_hash` (never raw scope secrets), `collector_kind`,
`graph_nodes_deleted`, `graph_relationships_deleted`, `rows_deleted`, and
bounded `failure_class` on retry.

## Operational Context

Wired as a reducer side runner (`Service.ScopeRetirementRunner`) under the
optional shared `maintgate.Gate` (`LoopScopeRetirement`). Respects context
cancellation for clean shutdown.
