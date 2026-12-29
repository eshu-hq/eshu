# internal/app/reducer/handlers

Domain handler group builders, read-model and graph projectors, and
Postgres/graph adapter wiring for the `eshu-reducer` runtime.

## Responsibilities

- Assembles `reducer.DriftHandlers`, `reducer.SearchDocumentHandlers`,
  `reducer.CloudInventoryHandlers`, `reducer.KubernetesHandlers`,
  `reducer.CrossplaneHandlers`, `reducer.SupplyChainSecurityHandlers`,
  `reducer.IncidentRoutingHandlers`, `reducer.CodeEvidenceHandlers`, and
  `reducer.CrossScopeHandlers` (`wiring.go`).
- Wires admission decision, CI/CD completion, cloud inventory, cross-scope
  readiness, multi-cloud runtime drift, read models, secrets/IAM, service
  materialization, SSM host, value-flow fixpoint, fact write-stop, and
  status-summary adapters.
- Pins restricted-fence store compile-time assertions
  (`restricted_fence_store_assertions.go`).
- Selects the coordinator snapshot source for the status-summary writer:
  `ESHU_WORKFLOW_CLAIM_PLANE_URL` set reads it from eshu-workflow under the
  collector claim store's strict URL rule (startup fails naming the
  variable on an invalid URL); unset keeps the core Postgres read.

## Dependencies

- Imports `internal/app/reducer/graph`, `internal/reducer/**`,
  `internal/storage/postgres/**`, `internal/storage/cypher/**`,
  `internal/relationships/**`, `internal/graph/readport`, `internal/collector`,
  and `internal/telemetry`.
- Does not import parent `internal/app/reducer` or `maintenance`/`telemetry`/`ifa`.

## Telemetry and Operations

- Wires `*telemetry.Instruments`, `trace.Tracer`, and `*slog.Logger` onto
  stores, projectors, and drift/readiness loaders.
