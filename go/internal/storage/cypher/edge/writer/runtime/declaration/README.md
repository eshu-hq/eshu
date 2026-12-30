# storage/cypher/edge/writer/runtime/declaration

Canonical `RuntimeDeclaration` node and `DECLARES_RUNTIME` edge writer. See
`doc.go` for the package contract.

## Ownership

- Owner: reducer runtime-declaration handler and retirement adapter
  (`internal/app/reducer/graph`, `internal/reducer/retirement/graphadapter`,
  `edge/materialized` registry).
- Inputs: runtime declaration rows, repository IDs, delta file paths, and
  `cypher.Executor`.
- Outputs: five-part-keyed `RuntimeDeclaration` nodes, `DECLARES_RUNTIME`
  edges, and repository- or path-scoped retracts.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `WrapRetryableNeo4jError`.

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Keep path-scoped retracts bound per repository so repeated pin file paths
  across repositories never cross-retract.
