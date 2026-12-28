# internal/reducer/crossplane

## Purpose

Materializes the `crossplane_satisfied_by_materialization` reducer domain:
Crossplane Claim -> XRD classification decisions projected
into canonical `SATISFIED_BY` graph edges between a `K8sResource` node (the
Claim) and the `CrossplaneXRD` node it resolved against. A Claim is never
parser-labeled — it is a generic `K8sResource` content-entity row that this
package classifies by resolving `(group, kind)` — derived from
`api_version`/`kind` — against exactly one XRD's `(spec.group,
spec.claimNames.kind)`.

The join is cross-scope: a platform repo's XRDs are joined against Claims in
app repos through `ListActiveCrossplaneXRDFacts`, mirroring
`kubernetesCorrelationSourceFactLoader`'s cross-scope OCI source join. adds the cross-scope redrive path: when an app repo's
Claim projects before its XRD repo, the handler resolves zero edges on that
pass, and a later redrive sweep (`internal/storage/postgres`) re-enqueues the
same intent once the XRD activates.

The handler reads through `ListActiveCrossplaneSatisfiedByFacts` when the
loader offers it (`postgres.FactStore` does): the intent scope's active
claims and every scope's active XRDs on one read-only snapshot, each
delta-active scope overlaid on its base full generation. The handler retracts every edge of the scope before it writes, so a
delta-only load deleted the edge of an unchanged claim beside a changed one,
and of a claim whose XRD sits in a file the delta never touched. A loader
without that read keeps the generation-keyed path (the intent generation's
own content_entity rows plus `ListActiveCrossplaneXRDFacts`). The
active-generation read is the intent's own because `Runtime.execute` runs
the handler only while the intent's generation is active.

## Ownership boundary

**Owns:** `CrossplaneSatisfiedByMaterializationHandler` (the reducer intent
handler), its loader/writer ports, the row-extraction/resolution logic
(`ExtractCrossplaneSatisfiedByEdgeRows`), and the post-write edge-existence
confirmation that gates the redrive ledger write.

**Does not own:** the Cypher `MATCH-MATCH-MERGE` write itself
(`cypher.CrossplaneSatisfiedByEdgeWriter`,
`internal/storage/cypher/crossplane_satisfied_by_edge_writer.go`), the
durable redrive ledger and cross-scope redrive sweep
(`internal/storage/postgres/crossplane/*.go`), or the
projector-side intent trigger that enqueues this domain's intent
(`internal/projector/crossplane/satisfaction`).

## Exported surface

| symbol | what it is |
|---|---|
| `CrossplaneSatisfiedByMaterializationHandler` | the reducer intent handler |
| `CrossplaneSatisfiedByEdgeWriter` | the graph write/retract port |
| `CrossplaneRedriveTargetLedgerWriter` | the cross-scope Claim redrive-ledger write port |
| `CompositionTargetKey` | composite `(composite_group, composite_kind)` identity for Composition redrive |
| `CompositionTargetStore` | per-scope Composition target-key and confirmed-XRD persistence port |
| `ExtractCrossplaneSatisfiedByEdgeRows` | pure in-memory hash-join row extraction, O(n) over candidates |
| `CrossplaneSatisfiedByMaterializationDomainDefinition()` | `DomainDefinition` constructor for root's additive-domain registration |
| `GraphQueryRunner` | locally-declared port (see Dependencies) |

The reducer root wires `CrossplaneHandlers` (`defaults_handlers.go`) to this
package's interfaces and constructs the handler in
`defaults_additive_domains_crossplane.go`. `cmd/reducer` constructs the
concrete Cypher edge writer and the Postgres-backed redrive ledger and
existence reader (`wiring_handlers.go`'s `buildReducerCrossplaneHandlers`).

## Dependencies

`internal/reducer/contract` (the `Intent`/`Result`/`Domain` shapes, aliased
`reducercontract`), `internal/reducer/factload` (`FactLoader`, fact-kind
constants, `LoadFactsForKinds`/`ClassifyFactLoadError`),
`internal/reducer/payloadcore` (`AnyToString`/`PayloadStr`), `internal/facts`,
`internal/graph/edgetype`, and `internal/telemetry`. No dependency on the
reducer root, and none of the root's other family subpackages.

`GraphQueryRunner` (the graph read port `EdgeExistenceReader` uses) is
**locally redeclared** in `graph_ports.go` rather than imported from the
reducer root: root's own `GraphQueryRunner`
(`infrastructure_platform_lookup.go`) is shared by several families that have
not moved out of root yet, so importing it would violate the "a family never
imports the reducer root" rule. Go interfaces are satisfied
structurally, so the same concrete graph-query implementation `cmd/reducer`
wires into other families' readers also satisfies this local declaration
with no logic duplicated.

## Telemetry

`eshu_dp_crossplane_satisfied_by_edges_total` (dimensioned by
`resolution_mode`: `group_claim_kind`, `group_composite_kind`, or
`composition_composite_ref`), plus the standard `eshu_dp_reducer_executions_total` /
`eshu_dp_reducer_run_duration_seconds` for handler execution and
`eshu_dp_canonical_write_duration_seconds` for the graph write. The handler
also emits one structured "crossplane satisfied-by materialization
completed" log per intent. The store records each delta-overlay decision of
the read on `eshu_dp_crossplane_satisfied_by_read_delta_union_total` by
`read` (`claim`, `composition`, or `xrd`) and `outcome`, with a WARN line starting
"crossplane satisfied-by read" for a refused base or a mismatch. A refused
base or a mismatch on either leg then fails the intent before the retract
with the non-retryable failure class `crossplane_satisfied_by_delta_base_refused`
(`postgres.CrossplaneDeltaBaseRefusedError`), so the intent dead-letters
with the scope's edges intact. A failed retention-probe statement fails the
read with a retryable error instead. See
`docs/internal/observability/telemetry-coverage.md`'s "Crossplane" rows.

## Gotchas / invariants

- **`GraphQueryRunner` is intentionally re-declared here, not imported.** Do
  not "fix" this by importing the reducer root — see Dependencies above. If a
  future move hoists it to a shared leaf package, replace the declaration
  with an import of that leaf, not with a root import.
- **The redrive ledger is written only after the edge write is confirmed
  present in the graph** (issue P1-b), never merely after
  `WriteCrossplaneSatisfiedByEdges` returns nil: the writer's
  `MATCH-MATCH-MERGE` deliberately no-ops (nil error, no edge) when an
  endpoint node is absent, so a nil write error alone does not prove a row's
  edge committed. Do not shortcut `recordRedriveLedgerForConfirmedEdges` to
  skip the existence-check read.
- **Ambiguous candidates (2+ matching XRDs) never fabricate a representative
  edge.** They are counted in the tally's `ambiguousSkipped` and produce no
  row. Do not "resolve" an ambiguity by picking the first match.
- **`ExtractCrossplaneSatisfiedByEdgeRows` dedupes XRD candidates by uid per
  join key** because the fallback `loadEdgeFacts` path appends the
  cross-scope `ListActiveCrossplaneXRDFacts` load unconditionally to the
  own-scope content_entity facts, so a same-repo XRD can appear twice in
  `envelopes`.
  Do not remove the uid-dedup or a same-repo Claim/XRD pair will read as a
  false ambiguity (this exact regression is the B-7 golden-corpus rc-151
  assertion `satisfied_by_edge_rows_test.go` guards).
- **Cross-scope Composition redrive uses `crossplane_composition_targets`, never the Claim redrive ledger.** `ReplaceScopeTargets` runs before graph writes under a per-scope advisory lock and active-generation fence; when it inserts a new key that had zero initial `IMPLEMENTS` matches, a single Dekker reload re-reads active XRD facts before retract/write. Post-write, `IMPLEMENTS` edges are confirmed with `(scope_id, evidence_source)` and `UpdateConfirmedXRD` stamps `confirmed_xrd_uid` only when every resolved `IMPLEMENTS` row for a key confirms against the same XRD UID; unresolved, ambiguous, or partially confirmed keys reset to `""` so future XRD activations re-drive the scope. Composition `IMPLEMENTS` rows remain excluded from `crossplane_satisfied_by_redrive_target_ledger`.

## Related docs

- `go/internal/projector/crossplane/satisfaction/README.md` — the projector-side intent trigger this package's handler consumes
- `go/internal/storage/cypher/crossplane_satisfied_by_edge_writer.go` — the concrete graph write this package's `CrossplaneSatisfiedByEdgeWriter` port wraps
- `go/internal/storage/postgres/README.md` — the cross-scope redrive ledger and sweep
- `docs/internal/observability/telemetry-coverage.md` — the coverage rows for this domain
- `docs/public/languages/crossplane.md` — the language-support entry for Crossplane Claims
