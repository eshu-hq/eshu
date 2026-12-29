# internal/app/reducer/graph

Neo4j adapter, backpressure gate, canonical graph writer, and graph-lookup
wiring for the `eshu-reducer` runtime.

## Responsibilities

- Opens Neo4j Bolt sessions and adapts them to `sourcecypher.Executor`,
  `reducer.CypherExecutor`, `node.CypherReader`, and `readport.GraphQuery`
  (`neo4j_wiring.go`, `neo4j_counted_write.go`, `neo4j_write_timeout.go`,
  `executor_adapters.go`).
- Bounds canonical and semantic graph writes with permit pools
  (`write_backpressure_wiring.go`).
- Constructs canonical graph writers, owner/lock gates, startup ledger
  backfills, endpoint-presence pairs, and shared-projection edge writers
  (`canonical_writers.go`, `endpoint_presence_wiring.go`).
- Wires graph orphan sweep, scope retirement, and repository retirement
  runners (`orphan_sweep_wiring.go`, `orphan_sweep_config.go`).
- Provides graph-backed workload dependency, retraction, sibling, and ECS
  binding lookups (`workload_*.go`, `ecs_binding_lookups.go`).

## Dependencies

- Leaf package under `internal/app/reducer`; does not import parent
  `internal/app/reducer` or sibling subpackages.
- Imports `internal/storage/cypher/**`, `internal/storage/postgres/**`,
  `internal/graph/**`, `internal/reducer/**`, `internal/runtime`, and
  `internal/telemetry`.

## Telemetry and Operations

- Propagates `*telemetry.Instruments` onto persistent `RetryingExecutor`,
  backpressure gates, owner/lock gates, and edge writers.
- See `doc.go` for package contract details and `go/cmd/reducer/OPERATIONS.md`
  for operator runbooks.
