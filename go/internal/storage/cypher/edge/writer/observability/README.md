# storage/cypher/edge/writer/observability

Observability coverage (`AWS_COVERS_*`) and observability topology graph
writers, closed vocabulary screeners, and Cypher templates. See `doc.go` for
the package contract.

## Ownership

- Owner: reducer observability coverage and topology projection paths
  (`internal/app/reducer/graph`, `edge/writer/incident` via `WriteTopology`,
  and `edge/materialized` registry).
- Inputs: resolved coverage/topology node and edge rows, `cypher.Executor`,
  scope/generation/evidence metadata, and `complete` generation flag.
- Outputs: batched `MERGE` upserts, AlertRule `DOCUMENTED_IN` bridge updates,
  and complete-generation-only desired-set retracts and stale sweeps.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `WrapRetryableNeo4jError`.
- `internal/storage/cypher/edge/writer/document` — `AlertRuleBridgeStatements`.
- `internal/graph/edgetype`.

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Keep the topology node and edge vocabularies strictly closed (redaction fence
  against log bodies, trace payloads, and routing keys).
- Keep all topology retracts and sweeps gated on `complete == true`.
