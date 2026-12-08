# internal/reducer/kubernetes/topology

## Purpose

Materializes the `kubernetes_topology_materialization` reducer domain
(#12231): live Kubernetes topology nodes and the intra-cluster edges between
them and the existing `KubernetesWorkload` nodes.

| Node label | Source fact kind |
|---|---|
| `KubernetesService` | `kubernetes_live.service` |
| `KubernetesIngress` | `kubernetes_live.ingress` |
| `KubernetesNode` | `kubernetes_live.node` |
| `KubernetesPVC` | `kubernetes_live.persistent_volume_claim` (CSI fields from the bound PV) |
| `KubernetesSecret` | `kubernetes_live.secret_metadata` (metadata only) |
| `KubernetesExternalSecret` | `kubernetes_live.external_secret` |
| `KubernetesGatewayRoute` | `kubernetes_live.gateway_route` |
| `KubernetesGitOpsApplication` | `kubernetes_live.gitops_application` (credential-stripped `repo_url`) |

| Edge | Evidence |
|---|---|
| `OWNS_WORKLOAD` | `owner_reference` relationship, owner to owned |
| `SELECTS_POD` | `selector_match` relationship only |
| `ROUTES_TO_SERVICE` | `ingress_to_service`, Ingress `paths[].backend_service`, route core Service `backend_refs` |
| `SCHEDULED_ON` | pod `node_name` |
| `MOUNTS_PVC` | pod `pvc_refs` |
| `USES_SECRET_REF` | pod `secret_refs`, Ingress and route `tls_secret_names` |
| `MATERIALIZES_SECRET` | ExternalSecret `target_secret_name` |

## Truth rules

- Every edge joins two objects observed in the same generation.
- Name references resolve only inside the object's namespace. Route TLS
  secrets resolve only when every parent Gateway sits in one namespace.
- A name with no match is skipped as `unresolved`; a name two objects claim
  is skipped as `ambiguous`; a relationship whose endpoint was not observed is
  skipped as `endpoint_missing`. Skips are counted, never guessed.
- Tombstoned facts project nothing. Malformed facts are quarantined; every
  valid fact still projects.

## Write order and retraction

The handler waits for the `kubernetes_workload_uid` canonical-nodes phase,
then writes nodes, then edges, then retracts:

| Snapshot | Retract |
|---|---|
| `reconcile_complete` with `cluster_id`, no quarantined fact | stale edges and nodes cluster-wide |
| anything else | stale edges from observed sources only; nodes kept |

A retract runs after the writes, so a failure leaves stale state behind but
never removes current truth.

## Exported surface

| Symbol | What it is |
|---|---|
| `Handler` | the intent handler |
| `Writer` | the graph port; `storage/cypher/kubernetes/topology.GraphWriter` implements it |
| `Build` / `Snapshot` | the pure fact-to-row builder and its result |
| `DomainDefinition` | the additive domain definition |
| `FactKinds` | the `kubernetes_live` kinds the domain loads |
| `EvidenceSource` | the ownership stamp on every node and edge |
| `NodesNotReadyFailureClass` | the non-counting readiness retry class |

## Telemetry

- Span `reducer.kubernetes_topology_materialization` with node, edge, and
  skipped-reference counts.
- `eshu_dp_kubernetes_topology_writes_total{write_kind, graph_label}`.
- `eshu_dp_kubernetes_topology_refs_skipped_total{skip_reason}`.
- Completion log `kubernetes topology materialization completed` with the
  skip breakdown and the reconciliation mode.
