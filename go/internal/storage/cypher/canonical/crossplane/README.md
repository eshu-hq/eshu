# Canonical Crossplane Satisfied-By Edges

## Purpose

This package builds Crossplane Claim/XR (`K8sResource`) -> XRD (`CrossplaneXRD`)
`SATISFIED_BY` and `CrossplaneComposition` -> XRD (`CrossplaneXRD`) `IMPLEMENTS`
edge rows and statement-free write parts: batched
`MATCH`-`MATCH`-`MERGE` upserts partitioned by `rel_type` and both
scope-plus-evidence-source retracts.

## Ownership boundary

The leaf owns query templates, row shaping, the write-reason registry, and
part ordering. The parent `cypher` package owns executable `Statement`
wrapping, the writer API, and `Executor` dispatch.

## Exported surface

- `BuildUpsertParts` — partition rows by `rel_type` (`SATISFIED_BY`, `IMPLEMENTS`; fail closed on unknown) and build batched upsert parts
- `BuildRetractParts` — build both stale-edge retract parts (`K8sResource` and `CrossplaneComposition` anchors)
- `CloneRowsWithScope` — copy rows with scope/generation/evidence injected
- `Part` — statement-free Cypher plus parameters and execution flags
- `MaterializedEdgeTypes` — registry the blast-radius coverage gate merges in
- `SatisfiedByEdgeUpsertCypher`, `CompositionImplementsEdgeUpsertCypher`,
  `RetractSatisfiedByEdgesCypher`, `RetractCompositionImplementsEdgesCypher`,
  `Phase`, `EdgeLabel`, `ImplementsEdgeLabel`, `EvidenceSource` — template and
  metadata constants

See `doc.go` for the package contract.

## Dependencies

None. This leaf is dependency-free by design so it never imports its parent.

## Telemetry

None. The parent writer executes parts through its existing instrumentation.

## Gotchas / invariants

- A missing Claim or XRD endpoint is a no-op (two `MATCH`es, never a
  `MERGE` on nodes), so edges self-heal once both endpoints commit.
- The retract filters on the edge's own `scope_id` and `evidence_source`;
  endpoint nodes carry no reducer `scope_id`.
- Retracts dispatch sequentially, never grouped (the graph backend DELETE pitfall).
- The `Part` metadata key values (`_eshu_phase`, `_eshu_entity_label`,
  `_eshu_statement_summary`) must stay identical to the parent `cypher`
  package's `StatementMetadata*Key` values; the root adapter copies
  parameters through untouched.

## Related docs

- `docs/internal/gates/cypher-performance.md`
- `the graph backend pitfalls notes`
- `go/internal/storage/cypher/README.md`
