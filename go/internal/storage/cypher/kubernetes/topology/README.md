# internal/storage/cypher/kubernetes/topology

## Purpose

Cypher writer for live Kubernetes topology. `GraphWriter` MERGEs the
nine topology node labels, the seven intra-cluster edge types, and the
six cross-domain/cross-cluster bridge types that the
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

Bridges (`bridge_edges.go`) target nodes other domains or cluster scopes own
and only MATCH them: `CloudResource`, `DNSRecord`, and `KubernetesWorkload`
by `uid`, `Repository` and `WorkloadInstance` by `id`.

| Bridge | Source label(s) | Target label(s) |
|---|---|---|
| `BACKED_BY` | `KubernetesCrossplaneResource`, `KubernetesNode`, `KubernetesPVC` | `CloudResource` |
| `EXPOSED_VIA` | `KubernetesIngress`, `KubernetesService`, `KubernetesGatewayRoute` | `CloudResource`, `DNSRecord` |
| `READS_REMOTE_SECRET` | `KubernetesExternalSecret` | `CloudResource` |
| `DEPLOYS_FROM` | `KubernetesGitOpsApplication` | `Repository` |
| `SYNCS_RESOURCE` | `KubernetesGitOpsApplication` | `KubernetesWorkload` |
| `BINDS_LIVE_WORKLOAD` | `KubernetesWorkload` | `WorkloadInstance` |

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
| `RetractStaleKubernetesTopologyNodes` | complete snapshot: `DETACH DELETE` stale prior-generation topology nodes |
| `RetractAbsentKubernetesTopologyNodesInLabel` | `reconcile_complete` snapshot: `DETACH DELETE` topology nodes of one label whose `uid` is absent from `keep_uids` (handles same-generation reopens and per-label quarantine isolation) |

| `RetractStaleKubernetesTopologyBridges` | any snapshot: per observed source, delete outbound bridges whose `TYPE\|target_key` is not in the keep list, and per observed `KubernetesWorkload`, delete inbound bridges whose `TYPE\|source.uid` is not in the keep list (generation-independent, so a same-generation reopen is correct for both single-cluster and hub-and-spoke `SYNCS_RESOURCE`) |
| `RetractStaleKubernetesTopologyBridgesInCluster` | complete snapshot: prior-generation outbound bridges cluster-wide per bridge source label, plus prior-generation inbound bridges targeting `KubernetesWorkload` nodes in the cluster |

The bridge retracts name the whole bridge alternation and fence on `scope_id`
and `evidence_source`, so `EXPOSED_VIA` and `DEPLOYS_FROM` edges that
`indirect_exposure` or `repo_dependency` wrote are never touched.
`TestKubernetesTopologyBridgesLiveDeltaTombstone` proves this on live Neo4j.

The caller runs retracts after the current generation's writes.

## Reads

`WorkloadInstanceReader.LookupWorkloadInstances` reads WorkloadInstance
candidates for GitOps source repositories through two `id`/`repo_id`
anchored reads (by `repo_id`, and by `DEPLOYMENT_SOURCE` to the Repository)
and, when environments and exact workload names are provided, an additional
`workload_instance_environment` index-anchored read (`WHERE wi.name IN $workload_names`),
merged and deduplicated in Go with the `repo_id` path first. It writes nothing.

The query-side topology reader (`internal/query/kubernetes`
`GraphTopologyReader`) reads the nodes and edges this package writes.
`TestKubernetesTopologyReaderProfileLive` (`reader_profile_live_test.go`)
seeds them through plain Cypher and PROFILEs every reader statement on live
Neo4j: each must start from `NodeUniqueIndexSeek` on the `uid` constraints
below, with no label scan. It runs `db.prepareForReplanning()` after seeding.
A constraint created moments earlier carries zero-row statistics, and the
planner then scans the whole `uid` index instead of seeking it (seen on
Neo4j 2026-community: 415 db hits scanning against 14 seeking). A running
graph re-samples an index once its updates pass
`db.index_sampling.update_percentage` (default 5, with
`db.index_sampling.background_enabled`). It replans a cached query when
statistics diverge past `dbms.cypher.statistics_divergence_threshold`
(default 0.75, checked every `dbms.cypher.min_replan_interval`). These are
the pinned image's `SHOW SETTINGS` values.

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
