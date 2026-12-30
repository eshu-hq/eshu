# storage/cypher/crossplane

Canonical `SATISFIED_BY` edge writer for Crossplane Claim -> XRD correlation.
See `doc.go` for the package contract.

## Ownership

- Owner: Crossplane relationship materialization (`internal/app/reducer/graph`,
  `internal/reducer/crossplane`).
- Inputs: resolved Claim -> XRD row maps, scope IDs, generation IDs, evidence
  source, and `cypher.Executor`.
- Outputs: batched `MATCH-MATCH-MERGE` upserts (grouped when supported) and
  sequential auto-commit retracts scoped by `scope_id` and `evidence_source`.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `WrapRetryableNeo4jError`.
- `internal/storage/cypher/canonical/crossplane` — Cypher templates, row
  shaping, and write-reason registry.

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Keep retracts routed sequentially through `dispatchRetract` (never
  `ExecuteGroup`) and never fabricate missing endpoint nodes.
