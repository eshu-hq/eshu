# storage/cypher/edge/writer/advisory

Canonical `AdvisoryGroup` node and `AFFECTED_BY` edge reconciler. See `doc.go`
for the package contract.

## Ownership

- Owner: reducer advisory-group projection (`internal/app/reducer/graph`,
  `edge/materialized` registry).
- Inputs: `contract/model/advisory.Group` desired state and
  `cypher.Executor`.
- Outputs: idempotent `AdvisoryGroup` node upserts, `AFFECTED_BY` edge
  reconciliation, and empty-group deletion.

## Dependencies

- `internal/storage/cypher` — `Executor`, `Statement`, `WrapRetryableNeo4jError`.
- `internal/contract/model/advisory` (imported locally as `advisorygroup`).

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Preserve conditional `SET` semantics so identical replays set zero properties.
