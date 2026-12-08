# internal/storage/cypher/kubernetes/topology

## Purpose

Cypher writer for live Kubernetes topology (#12231). `GraphWriter` MERGEs the
eight topology node labels and the seven intra-cluster edge types that the
`kubernetes_topology_materialization` reducer domain
(`go/internal/reducer/kubernetes/topology`) resolves, and it retracts what a
newer generation did not refresh.

## Vocabulary

The vocabulary is closed. Labels and edge types are interpolated into the
Cypher text, so the writer rejects any row outside it before it reaches the
graph.

| Edge | Source label(s) | Target label |
|---|---|---|
| `OWNS_WORKLOAD` | `KubernetesWorkload` | `KubernetesWorkload` |
| `ROUTES_TO_SERVICE` | `KubernetesIngress`, `KubernetesGatewayRoute` | `KubernetesService` |
| `SELECTS_POD` | `KubernetesService` | `KubernetesWorkload` |
| `SCHEDULED_ON` | `KubernetesWorkload` | `KubernetesNode` |
| `MOUNTS_PVC` | `KubernetesWorkload` | `KubernetesPVC` |
| `USES_SECRET_REF` | `KubernetesWorkload`, `KubernetesIngress`, `KubernetesGatewayRoute` | `KubernetesSecret` |
| `MATERIALIZES_SECRET` | `KubernetesExternalSecret` | `KubernetesSecret` |

`KubernetesWorkload` is only MATCHed. The workload materialization domain owns
it, and this writer never MERGEs or deletes it.

## Write contract

- Nodes: `UNWIND $rows` then `MERGE (n:<Label> {uid: row.uid})` and `SET` of
  every declared property. A property the row lacks is set to null, so a
  property the object lost is cleared. An undeclared key fails the whole
  write, so Secret data, key names, or annotations cannot reach the graph.
  `KubernetesSecret.observation_source` must be `inferred_ref` or
  `live_metadata`.
- Edges: `UNWIND`, `MATCH` source by uid, `MATCH` target by uid, then
  `MERGE` the typed relationship. A missing endpoint writes nothing, so the
  writer never invents a node.
- Every node and edge carries `scope_id`, `generation_id`, and
  `evidence_source`.

## Retract contract

Each retract runs as its own sequential statement, one per source label, and
matches only rows whose `scope_id` and `evidence_source` match the caller's
and whose `generation_id` differs from the current one.

| Method | Use |
|---|---|
| `RetractStaleKubernetesTopologyEdges` | complete snapshot: stale edges cluster-wide |
| `RetractStaleKubernetesTopologyEdgesBySources` | partial snapshot: stale edges from the observed source uids only |
| `RetractStaleKubernetesTopologyNodes` | complete snapshot: `DETACH DELETE` stale topology nodes |

The caller runs retracts after the current generation's writes.

## Indexes

Each topology label has a `<label>_uid_unique` constraint and a
`kubernetes_<label>_cluster_id` index, both defined in `go/internal/graph`.
The uid constraint anchors MERGE and MATCH. The cluster index anchors the
cluster-wide retracts.

## Lockstep guards

- `TestInterpolatedLabelsAreAnchorLabels`: every interpolated label is a
  uid-anchored schema label (anchor census).
- `TestNodeLabelsAreRetractableInTheRootReplayDenominator`: labels and edge
  types match the replay-depth retractable lists.
- The reducer leaf's `TestLabelsMatchWriterVocabulary` and
  `TestBuiltRowsPassTheWriterValidation` hold the domain's rows to this
  vocabulary.
