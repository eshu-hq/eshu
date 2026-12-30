<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/ingestion/reopen

Pure deferred-maintenance reopen planning, circuit-breaker reporting, durable
owed-set SQL, partition-memo gating, and epoch-gated candidate SQL.

## Ownership

- `PlanMaintenanceReopenWave` admits whole partitions under the storm-bound
  budget and records deferred partitions into `deferred_maintenance_reopen_owed`.
- `ApplyReopenPartitionMemoGate` filters succeeded `deployment_mapping` and
  `code_import_repo_edge` work items against the same-pass skip set.
- `EpochReopenCandidatesQuery` and `RecordEpochReopenQuery` build the
  changed-evidence epoch gates for container identity, Kubernetes correlation,
  and Kubernetes topology.

## Dependencies

Depends on `backfill`, `db`, `facts/active`, `internal/pgshared`,
`contract/domain`, and `telemetry`. Never imports `storage/postgres` root or
`storage/postgres/ingestion`.

## Telemetry

`ReportReopenCircuitBreakerOpen` increments
`eshu_dp_maintenance_reopen_parked_by_breaker_total` and logs
`maintenance_reopen_circuit_breaker_open`; `ApplyReopenPartitionMemoGate`
increments `eshu_dp_reopen_skipped_by_partition_memo_total`.

## Gotchas / invariants

- `DeferredMaintenanceReopenOwedSchemaSQL` must stay byte-identical to
  migration 369 (`TestDDLMigrationParity`).
- `PlanMaintenanceReopenWave` treats a `nil` skip-set (one-shot callers) as
  unbounded reopen, distinct from an empty non-nil skip-set (periodic pass).
