# storage/cypher/edge/writer/incident

Incident routing evidence and PagerDuty topology writer. See `doc.go` for the
package contract.

## Ownership

- Owner: reducer incident-routing and PagerDuty topology handlers
  (`internal/app/reducer/graph`, `edge/materialized` registry).
- Inputs: validated incident routing slot rows, PagerDuty topology rows, and
  `cypher.Executor`.
- Outputs: `IncidentRoutingEvidence` nodes, `HAS_INTENDED_ROUTING` /
  `HAS_APPLIED_ROUTING` / `HAS_LIVE_ROUTING` edges, and PagerDuty topology
  graphs via `observability.WriteTopology`.

## Dependencies

- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `Statement`,
  `ValidateStaticGraphToken`, `WrapRetryableNeo4jError`.
- `internal/storage/cypher/edge/writer/observability` — `WriteTopology`.

## Telemetry

None directly; execution spans and timings are recorded by the wrapped
`cypher.InstrumentedExecutor`.

## Change guidance

- Keep `IncidentRoutingEvidence` creation confined to `routing.go` (guarded by
  `evidenceNodeSoleCreators` in `edge/writer/retract_registry_contract_test.go`).
