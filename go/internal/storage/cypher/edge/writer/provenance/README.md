# storage/cypher/edge/writer/provenance

Container image and artifact provenance edge writer (`PUBLISHES`, `BUILT_FROM`,
`DERIVED_FROM`) and bounded provenance count reader. See `doc.go` for the
package contract.

## Ownership

- Owner: reducer container-image/CI-CD provenance handlers and provenance
  telemetry wiring (`internal/app/reducer/graph`, `internal/app/reducer/telemetry`,
  `edge/materialized` registry).
- Inputs: provenance row maps, scope/generation/evidence metadata,
  `cypher.Executor`, and `ProvenanceCountReader`.
- Outputs: batched `MERGE` upserts, sequential scoped retracts, and bounded
  source-tool/file-language counts.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `WrapRetryableNeo4jError`.

## Telemetry

Feeds `ProvenanceCountStore` metrics wired in `internal/app/reducer/telemetry`.

## Change guidance

- Keep `Retract*` methods routed sequentially via `dispatchRetract` and never
  fabricate missing endpoint nodes.
