# internal/storage/cypher/edge/writer/supplychain

Neo4j writer for the supply-chain graph (#12258). The reducer builds the
desired state in `internal/reducer/supplychain/graphmodel`; this package
turns it into batched `UNWIND` Cypher.

## Ownership

- Owner: graph write path. `go/cmd/reducer` builds one `Writer` over the
  reducer Neo4j executor and passes it as the graphmodel `Writer` and the
  advisory group `ImpactWriter`.
- Inputs: `graphmodel.Write` (one family per call) and `advisorygroup.Group`.
- Outputs: Cypher statements tagged with phase `supply_chain_graph`.

## Statement order per label

1. `ComponentRetractCypher` (SBOMDocument only): drop CONTAINS_COMPONENT
   edges under a digest that is no longer the subject, and, when every
   component decoded, edges outside the keep list. It runs first so it can
   read the stored subject digest.
2. `NodeCreateCypherTemplate`: MERGE on id, ON CREATE stamps.
3. `NodeUpdateCypherTemplate`: fence newer-or-equal and content hash changed.
4. `EdgeMergeCypherTemplate` per owned edge, then the component merges.
5. `EdgeRetractCypherTemplate`: owned edges outside the desired set.

Deletions run after every label: `ComponentDeleteCypher` then
`NodeDeleteCypherTemplate`.

`ReconcileAdvisoryGroupImpactEdges` MERGEs the image and workload edges and
retracts the ones outside the group's current sets.

## Anchors

| Anchor | Matched on | Backing |
| --- | --- | --- |
| ContainerImage | `digest` | `container_image_digest` index |
| Repository | `id` | unique constraint |
| Environment | `name` | unique constraint |
| AdvisoryGroup | `id` | unique constraint |
| Package | `uid` | unique constraint |
| PackageVersion | `package_id`, `version` | `package_version_package_id` index, ambiguity guard |
| Workload | `id` | unique constraint |

## Rules

- Never MERGE an anchor. Never store a property outside the label's list.
- Keep retracts sequential; do not move them onto `ExecuteGroup`.
- A change to a template needs a live Neo4j run of
  `writer_live_test.go` (build tag `live_nornicdb_answer_truth`).

## Telemetry

The writer returns `graphmodel.WriteStats` from the driver counters. The
graphmodel `Projector` records `eshu_dp_supply_chain_graph_writes_total`
and the completion log; the advisory group handler folds the impact counts
into its own projection metrics.
