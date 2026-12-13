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

1. `ComponentRetractCypher` and `ComponentIndexRetractCypher` (SBOMDocument
   only): drop CONTAINS_COMPONENT edges under a digest that is no longer the
   subject, and, when every component decoded, edges outside the keep list,
   on a `:ContainerImage` and on a `:ContainerImageIndex`. They run first so
   they can read the stored subject digest.
2. `NodeCreateCypherTemplate`: MERGE on id, ON CREATE stamps.
3. `NodeUpdateCypherTemplate`: fence newer-or-equal and content hash changed.
   It returns the fence-rejected row count.
4. `EdgeMergeCypherTemplate` per owned edge and per physical anchor label
   (an image anchor renders once for `:ContainerImage` and once for
   `:ContainerImageIndex`), then the component merges for both labels.
5. `EdgeRetractCypherTemplate`: owned edges outside the desired set.

Deletions run after every label: `ComponentDeleteCypher`,
`ComponentIndexDeleteCypher`, then `NodeDeleteCypherTemplate` (which also
returns the fence-rejected row count).

## Fence

Every fenced row binds `generation_id`, `fencing_token`, and
`observed_at_ns`. The rule is generation-aware (#12769): the fencing token is
the work item's lease token and restarts at 1 every generation, so the same
generation compares the token, then `observed_at_ns`; different generations
compare `observed_at_ns`, then the token, then the greater `generation_id`, so
two generations with the same `(observed_at_ns, fencing_token)` never both
win and the node never flaps between them. `fenceIsWinner` (edge merges and
retracts) requires the stored node to carry the row's exact generation,
token, and `observed_at_ns`.

`ReconcileAdvisoryGroupImpactEdges` MERGEs the image and workload edges and
retracts the ones outside the group's current sets. A digest is merged on
both image labels (`ImpactImageMergeCypher`, `ImpactImageIndexMergeCypher`)
and retracted by one group-anchored statement per label
(`ImpactImageRetractCypher`, `ImpactImageIndexRetractCypher`). A workload
key is an exact id (`ImpactWorkloadMergeCypher`) or a repository-scoped
`workload:<repository id>` (`ImpactWorkloadRepoMergeCypher`, through
`(:Repository {id})-[:DEFINES]->(:Workload)`); `ImpactWorkloadRetractCypher`
keeps a workload when its id is kept or a kept repository DEFINES it, the
same two rules.

## Anchors

| Anchor | Matched on | Backing |
| --- | --- | --- |
| ContainerImage | `digest` | `container_image_digest` index |
| ContainerImageIndex | `digest` | `container_image_index_digest` index |
| Repository | `id` | unique constraint |
| Environment | `name` | unique constraint |
| AdvisoryGroup | `id` | unique constraint |
| Package | `uid` | unique constraint |
| PackageVersion | `package_id`, `version` | `package_version_package_id` index, ambiguity guard |
| Workload | `id` | unique constraint |
| Workload (repo-scoped key) | `(:Repository {id})-[:DEFINES]->` | Repository unique constraint, bounded by the repository's workloads |

## Rules

- Never MERGE an anchor. Never store a property outside the label's list.
- Keep retracts sequential; do not move them onto `ExecuteGroup`.
- A change to a template needs a live Neo4j run of
  `writer_live_test.go` and `writer_anchor_live_test.go` (build tag
  `live_nornicdb_answer_truth`).

## Telemetry

The writer returns `graphmodel.WriteStats` from the driver counters, plus
`FenceRejected` from the node update and delete statements when the executor
implements `sourcecypher.CountedWriteExecutor` (production does; a plain
executor reports 0). The graphmodel `Projector` records
`eshu_dp_supply_chain_graph_writes_total` (including `fence_rejected`) and
the completion log; the advisory group handler folds the impact counts
into its own projection metrics.
