# storage/cypher/edge/writer/code/evidence

Code taint (`CodeTaintEvidence` / `HAS_TAINT_EVIDENCE`) and interprocedural
dataflow (`TAINT_FLOWS_TO`) graph writers. See `doc.go` for the package
contract.

## Ownership

- Owner: reducer code taint and interprocedural evidence handlers and
  retirement adapters (`internal/app/reducer/graph`,
  `internal/reducer/retirement/graphadapter`, `edge/materialized` registry).
- Inputs: taint/interproc evidence rows, scope/generation/evidence metadata,
  UIDs for ledger-anchored retracts, and `cypher.Executor`.
- Outputs: batched `MERGE` upserts and sequential scoped/UID-anchored retracts.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `WrapRetryableNeo4jError`.

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Keep `CodeTaintEvidence` node creation confined to `taint.go` (guarded by
  `evidenceNodeSoleCreators` in `edge/writer/retract_registry_contract_test.go`).
- Always send explicit `nil` values for optional UNWIND keys (`why_trail_json`,
  `why_trail_truncated`).
