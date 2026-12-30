# storage/cypher/edge/writer/code/call

Code-call (`CALLS`, `REFERENCES`, `USES_METACLASS`, `INSTANTIATES`) row
shaping, label-anchored template routing, and atomic counted-write shortfall
reconciliation. See `doc.go` for the package contract.

## Ownership

- Owner: `storage/cypher/edge/writer` (`EdgeWriter` delegates
  `DomainCodeCalls` row building and batch execution here).
- Inputs: `contract/intent.Row` slices, `BatchConfig` (`Executor`, batch sizes,
  telemetry, logger, and EdgeWriter hooks), and evidence source.
- Outputs: label-anchored `UNWIND ... RETURN count(rel) AS matched` statements,
  `WriteReport` submitted/matched counts, and retryable shortfall/counting
  errors on enforced misses.

## Dependencies

- `internal/storage/cypher` — `Executor`, `CountedWriteExecutor`,
  `CountedWriteGroupExecutor`, `Statement`, `BuildEdgeRouteStatements`.
- `internal/storage/cypher/canonical/node`, `contract/domain`,
  `contract/failure`, `contract/intent`, `telemetry`,
  `eshu-sdk/runtimecontract/codeprovenance`.

## Telemetry

- `eshu_dp_shared_edge_target_miss_total{domain="code_calls"}` and WARN logs
  on matched-vs-submitted shortfalls or duplicate-uid surpluses.

## Change guidance

- Keep `RETURN count(rel) AS matched` on every code-call template and keep
  missing counted-write seam handling fail-closed (`CountingError`).
