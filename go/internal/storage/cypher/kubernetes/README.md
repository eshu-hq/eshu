# Kubernetes Node Writers

## Purpose

This package materializes `kubernetes_live` facts into canonical graph nodes:
`NamespaceNodeWriter` writes `KubernetesNamespace` nodes (binding an
`Environment` node only for environment-bound rows) and retracts stale
`TARGETS_ENVIRONMENT` edges and absent nodes; `WorkloadNodeWriter` writes
`KubernetesWorkload` nodes (stamping `scope_id`, `generation_id`, and
`source_order_key`) and retracts absent prior-generation workload nodes on
complete cluster snapshots (fenced by `cluster_id`, `scope_id`,
`generation_id`, and monotonic `max_source_order_key`). Both write through the
backend-neutral `Executor` seam with batched `UNWIND` statements.

## Ownership boundary

The leaf owns the writer types, the Cypher templates, row shaping, batching,
and dispatch order. The parent `cypher` package owns the shared contracts
(`Executor`, `GroupExecutor`, `Statement`, operation/metadata keys,
`DefaultBatchSize`, `BuildBatchedStatements`, retry wrapping).

## Exported surface

- `NewNamespaceNodeWriter` / `NamespaceNodeWriter` — namespace upserts,
  stale-edge retract, absent-node sweep
- `NewWorkloadNodeWriter` / `WorkloadNodeWriter` — workload upserts and
  complete-snapshot absent-node sweep
- `CanonicalKubernetesNamespaceUpsertCypher`,
  `CanonicalKubernetesNamespaceWithEnvironmentUpsertCypher`,
  `RetractKubernetesNamespaceStaleTargetsEnvironmentCypher` — templates the
  edge/materialized sibling reads through

See `doc.go` for the package contract.

## Dependencies

Parent `cypher` package only (contracts listed above). The parent never
imports this leaf; callers migrate directly with no root facade.

## Telemetry

None. The writers dispatch through the existing `Executor` instrumentation;
statement metadata keys are unchanged.

## Gotchas / invariants

- An unbound namespace row (empty `environment`) must never reach the
  with-environment template: no `Environment` node, no
  `TARGETS_ENVIRONMENT` edge.
- The stale-edge retract dispatches through sequential `Execute`, never
  `ExecuteGroup`.
- `MERGE` is on the stable `uid` identity only; mutable properties are
  `SET` separately so retries converge.
- `buildBatchedRetractStatements` duplicates the parent helper (flux-seam
  precedent): unexported helpers cannot cross the package split, and the
  root copy stays for the canonical retract path.

## Related docs

- `docs/internal/gates/cypher-performance.md`
- `go/internal/storage/cypher/README.md`
