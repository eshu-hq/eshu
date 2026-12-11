# Collector Readiness Status (`go/internal/storage/postgres/status/collectors`)

## Purpose

This package owns the bounded PostgreSQL read model that aggregates collector
fleet readiness counts for security posture reporting without returning
per-instance identifiers or scanning `fact_records`.

## Ownership Boundary

- Owns `CollectorReadinessSummarySQL`, the typed `Summary` struct, and
  `SummaryStore` (`NewSummaryStore` / `SummarizeReadiness`).
- Depends only on `go/internal/storage/postgres/db`; it never imports the
  parent `storage/postgres` package or any `internal/query` package.
- Query-layer adapters (such as `go/internal/query/security`) delegate to this
  package so workflow-state SQL stays confined to the storage layer.

## Query Contract and Index Expectations

`CollectorReadinessSummarySQL` reads only `collector_instances` and
`workflow_work_items`:

- `disabled`: `NOT ci.enabled OR ci.deactivated_at IS NOT NULL` (takes
  precedence over terminal failures).
- `degraded`: enabled, active instances that appear in the distinct
  unresolved `status = 'failed_terminal'` set from `workflow_work_items`
  within the rolling 30-minute window (`updated_at >= $1::timestamptz`,
  matching `/status/collectors`'s `defaultCoordinatorRecentFailureWindow`) with
  no newer `status = 'completed'` work item on the same `(collector_kind,
  collector_instance_id, scope_id)`.
- `live`: enabled, active, non-degraded instances with
  `ci.last_observed_at > '1970-01-01T00:00:00Z'::timestamptz`.
- `zero_observations`: enabled, active, non-degraded instances with
  `ci.last_observed_at <= '1970-01-01T00:00:00Z'::timestamptz`.

The `terminal_failed` CTE is designed to execute as an index-only scan over
`workflow_work_items_failed_terminal_instance_updated_idx` with zero sequential
scans on `workflow_work_items` and zero access to `fact_records`.

## Exported Surface

- `CollectorReadinessSummarySQL`: exported constant so live PostgreSQL
  `EXPLAIN (ANALYZE, BUFFERS)` proofs measure the exact shipped statement text.
- `Summary`: aggregate counts (`Total`, `Live`, `ZeroObservations`, `Degraded`,
  `Disabled`).
- `SummaryStore`, `NewSummaryStore(reader db.Queryer) *SummaryStore`,
  `(*SummaryStore).SummarizeReadiness(ctx)`: bounded read-only store;
  `NewSummaryStore(nil)` returns `nil`, and all query/scan/iteration errors are
  wrapped with `%w`.

## Telemetry

This package emits no metrics or logs directly; callers in the query layer own
request-level spans, metrics, and degradation telemetry.

## Verification

- Unit tests: `cd go && go test -race -count=1 ./internal/storage/postgres/status/collectors/...`
- Live PostgreSQL classification and `EXPLAIN (ANALYZE, BUFFERS)` proof:
  `TestCollectorReadinessSummaryLive` in
  `go/internal/query/collector_readiness_live_test.go` (enrolled in the
  `postgres-scheduled` `disposable_query` group).
