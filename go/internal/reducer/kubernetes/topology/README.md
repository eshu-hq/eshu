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

| `SYNCS_RESOURCE` | GitOpsApplication to workload, from the Argo tracking annotation or `app.kubernetes.io/instance`, exactly one Argo Application |

### Cross-domain bridges

Each bridge reads truth another scope committed and writes only when exactly
one candidate matches; zero is `unresolved`, more than one is `ambiguous`.

| Bridge | Target | Match |
|---|---|---|
| `KubernetesNode BACKED_BY` | EC2 `CloudResource` | `providerID` instance id, same region when known |
| `KubernetesPVC BACKED_BY` | EBS or EFS `CloudResource` | CSI volume handle for `ebs.csi.aws.com` / `efs.csi.aws.com` |
| `Ingress / Service / GatewayRoute EXPOSED_VIA` | load balancer `CloudResource` | status load-balancer hostname; bare IP literals are ignored |
| `Ingress / Service / GatewayRoute EXPOSED_VIA` | `DNSRecord` | A/AAAA/CNAME name with no disagreeing target, or an alias target equal to exactly one object's LB hostname. Several records under one (name, type), such as split-horizon private and public zones, each bind only when every one has exactly one comparable target and all agree |
| `GatewayRoute EXPOSED_VIA` (`dns_alias_load_balancer_hostname`) | load balancer `CloudResource` | for a route with no LB hostname of its own (an IP-only Envoy Gateway): the one alias target every bound DNS record carries, matching exactly one ELB in the cluster's AWS scope |
| `ExternalSecret READS_REMOTE_SECRET` | Secrets Manager or SSM `CloudResource` | remote key by ARN or name (ARN only when the provider is not declared aws) |
| `GitOpsApplication DEPLOYS_FROM` | `Repository` | canonical repo URL; templated URLs skip |
| `KubernetesWorkload BINDS_LIVE_WORKLOAD` | `WorkloadInstance` | synced app's repository plus workload name, namespace environment when bound |

The cluster's AWS scope is the one (account, region) its matched EC2 nodes
agree on. When it is known, PVC and load-balancer bridges consider only
candidates in that scope; when it is not, they still need one exact key match.
Secret bridges and the DNS-alias balancer bridge require the scope and skip
as `cluster_scope_unknown` without it: a secret name can repeat across
accounts, and a DNS alias is indirect evidence. Records whose alias targets
disagree, or where only some are aliases, leave the route ambiguous. DNS and
hostname matches are exact; wildcards never expand.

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
resolves the bridges (every cross-scope read happens before any write), then
writes nodes, edges, and bridges, then retracts:

| Snapshot | Retract |
|---|---|
| `reconcile_complete` with `cluster_id`, no quarantined fact | stale edges and nodes cluster-wide |
| anything else | stale edges from observed sources only; nodes kept |

Bridges retract by desired set: each observed source keeps exactly the
bridges resolved now, so a same-generation reopen stays correct. A complete
snapshot also sweeps prior-generation bridges cluster-wide. Every bridge
retract is fenced on `scope_id` and `evidence_source`, so EXPOSED_VIA and
DEPLOYS_FROM edges another producer wrote survive.

A retract runs after the writes, so a failure leaves stale state behind but
never removes current truth. After the retracts the handler records the
bridge-target reopen epoch it probed, so the deferred-maintenance pass reopens
the item only when an upstream AWS, DNS, workload, or repository generation
moved.

## Exported surface

| Symbol | What it is |
|---|---|
| `Handler` | the intent handler |
| `Writer` | the graph port; `storage/cypher/kubernetes/topology.GraphWriter` implements it |
| `BridgeWriter` | the bridge graph port; the same `GraphWriter` implements it |
| `BridgeDependencies` | what the bridges need; its zero value keeps topology intra-cluster |
| `CrossScopeLookup` / `CrossScopeSources` | the cross-scope read port and its composition of `CloudLookup`, `RepositoryLister`, `WorkloadInstanceLookup` |
| `ResolveBridges` / `Bridges` | the bridge resolver and its rows, observed sources, and skips |
| `Build` / `Snapshot` | the pure fact-to-row builder and its result |
| `DomainDefinition` | the additive domain definition |
| `FactKinds` | the `kubernetes_live` kinds the domain loads |
| `EvidenceSource` | the ownership stamp on every node and edge |
| `NodesNotReadyFailureClass` | the non-counting readiness retry class |

## Telemetry

- Span `reducer.kubernetes_topology_materialization` with node, edge,
  bridge, and skipped-reference counts.
- `eshu_dp_kubernetes_topology_writes_total{write_kind, graph_label}`;
  bridges use `write_kind="bridge"`.
- `eshu_dp_kubernetes_topology_refs_skipped_total{skip_reason}`.
- Completion log `kubernetes topology materialization completed` with the
  skip breakdown and the reconciliation mode.
