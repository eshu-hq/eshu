# storage/cypher/edge/writer/kubernetes/correlation

Canonical `RUNS_IMAGE` edge writer linking `KubernetesWorkload` to
`ContainerImage` nodes. See `doc.go` for the package contract.

## Ownership

- Owner: reducer Kubernetes correlation materialization
  (`internal/app/reducer/graph`, `edge/materialized` registry).
- Inputs: resolved Kubernetes workload-image rows, scope/generation/evidence
  metadata, and `cypher.Executor`.
- Outputs: batched `MATCH-MATCH-MERGE` `RUNS_IMAGE` upserts and sequential
  scope-scoped retracts.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `WrapRetryableNeo4jError`.

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Keep retracts sequential via `dispatchRetract` and never fabricate missing
  `KubernetesWorkload` or `ContainerImage` endpoints.
