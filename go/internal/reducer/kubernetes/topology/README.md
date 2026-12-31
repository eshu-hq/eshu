# internal/reducer/kubernetes/topology

## Purpose

Materializes the `kubernetes_topology_materialization` reducer domain:
live Kubernetes topology nodes and the intra-cluster edges between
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
| `KubernetesGitOpsApplication` | `kubernetes_live.gitops_application` (concrete Applications only — ApplicationSets and unrendered `{{...}}` templates excluded; credential-stripped `repo_url`, `source_repo_urls`, `destination_server`, `destination_cluster_id`) |
| `KubernetesCrossplaneResource` | `kubernetes_live.platform_resource` (`family == "crossplane"`, credential-stripped `package_ref`, `ready_status`, `synced_status`; `correlation_anchors` stay off the node) |

| Edge | Evidence |
|---|---|
| `OWNS_WORKLOAD` | `owner_reference` relationship, owner to owned |
| `SELECTS_POD` | `selector_match` relationship only |
| `ROUTES_TO_SERVICE` | `ingress_to_service`, Ingress `paths[].backend_service`, route core Service `backend_refs` |
| `SCHEDULED_ON` | pod `node_name` |
| `MOUNTS_PVC` | pod `pvc_refs` |
| `USES_SECRET_REF` | pod `secret_refs`, Ingress and route `tls_secret_names` |
| `MATERIALIZES_SECRET` | ExternalSecret `target_secret_name` |

### Cross-domain and cross-cluster bridges

Each bridge reads truth another scope committed and writes only when exactly
one candidate matches; zero is `unresolved`, more than one is `ambiguous`.

| Bridge | Target | Match |
|---|---|---|
| `KubernetesNode BACKED_BY` | EC2 `CloudResource` | `providerID` instance id, same region when known |
| `KubernetesPVC BACKED_BY` | EBS or EFS `CloudResource` | CSI volume handle for `ebs.csi.aws.com` / `efs.csi.aws.com` |
| `KubernetesCrossplaneResource BACKED_BY` | AWS `CloudResource` | exact AWS ARN (`arn:aws:`, `arn:aws-cn:`, `arn:aws-us-gov:`) from `correlation_anchors` (`crossplane_correlation_anchor_arn`), excluding `pkg.crossplane.io` and `providerconfigs`, filtered by cluster AWS scope when known (global services allowed) |
| `Ingress / Service / GatewayRoute EXPOSED_VIA` | load balancer `CloudResource` | status load-balancer hostname; bare IP literals are ignored |
| `Ingress / Service / GatewayRoute EXPOSED_VIA` | `DNSRecord` | A/AAAA/CNAME name with no disagreeing target, or an alias target equal to exactly one object's LB hostname. Several records under one (name, type), such as split-horizon private and public zones, each bind only when every one has exactly one comparable target and all agree |
| `GatewayRoute EXPOSED_VIA` (`dns_alias_load_balancer_hostname`) | load balancer `CloudResource` | for a route with no LB hostname of its own (an IP-only Envoy Gateway): the one alias target every bound DNS record carries, matching exactly one ELB in the cluster's AWS scope |
| `ExternalSecret READS_REMOTE_SECRET` | Secrets Manager or SSM `CloudResource` | remote key by ARN or name (ARN only when the provider is not declared aws) |
| `GitOpsApplication SYNCS_RESOURCE` | `KubernetesWorkload` | Argo CD tracking annotation or `app.kubernetes.io/instance` matched across in-snapshot and active cross-scope concrete Argo CD Applications; explicit destination cluster/name (including cloud-region-suffixed names such as `<cluster>-us-east-1`) or same-cluster legacy matches bind on either tracking method, foreign `destination_name` is hard-excluded when the workload carries a `cluster_id`, and external-server candidates bind cross-cluster on the tracking annotation (`argocd_tracking_annotation_cross_cluster`) after passing server-to-cluster, compound cluster/env label, app-name cluster/env suffix, and server-hostname compatibility checks, or on `app.kubernetes.io/instance` (`argocd_instance_label_cross_cluster`) only when affirmatively pinned to the workload cluster by server map, cluster/environment label, or `-<cluster_id>` app-name suffix |
| `GitOpsApplication DEPLOYS_FROM` | `Repository` | canonical repo URLs from `source_repo_urls` union `repo_url` (multi-source supported); templated URLs skip per URL silently; hub scope owns `DEPLOYS_FROM` |
| `KubernetesWorkload BINDS_LIVE_WORKLOAD` | `WorkloadInstance` | synced workloads with resolved app repos first search the combined repo pool (`repo_id` or `DEPLOYMENT_SOURCE`) by exact workload name, disambiguated by bound namespace environment then `workload.cluster_id` (exact match, then canonical env token), deduped on `InstanceID` with `repo_id` precedence; a bounded `workload_instance_environment` exact-name fallback (`gitops_workload_name_env`) runs when the syncing app's repo pool has zero candidates for the workload's exact name (including synced apps with no ingested repos) OR when a GitOps-tracked workload (`ArgoName != ""`) has no ambiguous sync conflict, carries a cluster-compatible Argo app reference, and has no live `SYNCS_RESOURCE` edge (for example when its managing split-hub collector is unavailable), failing closed on 0 or >1 distinct `InstanceID`s and requiring exact cluster or bound namespace match for unsynced instance-label workloads; untracked workloads never bind |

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
| `reconcile_complete` with `cluster_id`, no quarantined fact | stale edges cluster-wide, plus per-label desired-uid absent-node retract when `AbsentNodeRetractor` is wired (superseding `RetractStaleKubernetesTopologyNodes` under the 1:1 `scope_id`/`cluster_id` assumption; otherwise `RetractStaleKubernetesTopologyNodes` runs) |
| `reconcile_complete` with `cluster_id`, quarantined fact(s) | stale edges from observed sources only; per-label desired-uid absent-node retract runs only for labels whose fact kind had zero quarantined facts (reported as `reconciliation="per_label"` with `absent_retract_labels` and `absent_retract_blocked_labels` when any label is swept; a quarantined `kubernetes_live.warning` or unrecognized kind blocks all 9 labels fail-closed); Postgres ownership pruning stays observed-only (`Complete: false`) and reconciles eventually once a zero-quarantine complete snapshot runs |
| partial snapshot (`reconcile_complete` false) with `cluster_id` | stale edges from observed sources only and Postgres ownership stays observed-only (`Complete: false`); when `AbsentNodeRetractor` is wired, `KubernetesGitOpsApplication` absent nodes retract by desired uid set (`reconciliation="per_label"`, `absent_retract_labels=["KubernetesGitOpsApplication"]`) ONLY when at least one concrete `KubernetesGitOpsApplication` was built, zero GitOps/warning/unrecognized facts were quarantined, and every `kubernetes_live.warning` is safe (`reason == "invalid_owner_reference"` or `resource_scope` in `crossplane_composites`, `crossplane_managed_resources`); any unsafe warning or quarantine fails closed into `absent_retract_blocked_labels=["KubernetesGitOpsApplication"]` |
| anything else | stale edges from observed sources only; nodes kept |

Bridges retract by desired set: each observed source keeps exactly the
outbound bridges resolved now, and each observed `KubernetesWorkload` keeps
exactly its inbound bridges (covering hub-to-spoke `SYNCS_RESOURCE`), so a
same-generation reopen stays correct. A complete snapshot also sweeps
prior-generation outbound and inbound workload bridges cluster-wide. Every
bridge retract is fenced on `scope_id` and `evidence_source`, so EXPOSED_VIA
and DEPLOYS_FROM edges another producer wrote survive.

A retract runs after the writes, so a failure leaves stale state behind but
never removes current truth. After the retracts the handler records the
bridge-target reopen epoch it probed, so the deferred-maintenance pass reopens
the item only when an upstream AWS, DNS, workload, Kubernetes topology, or
repository generation moved.

## Exported surface

| Symbol | What it is |
|---|---|
| `Handler` | the intent handler |
| `Writer` | the graph port; `storage/cypher/kubernetes/topology.GraphWriter` implements it |
| `AbsentNodeRetractor` | optional desired-uid per-label absent-node retract port; the same `GraphWriter` implements it |
| `BridgeWriter` | the bridge graph port; the same `GraphWriter` implements it |
| `BridgeDependencies` | what the bridges need; its zero value keeps topology intra-cluster |
| `CrossScopeLookup` / `CrossScopeSources` | the cross-scope read port and its composition of `CloudLookup`, `RepositoryLister`, `WorkloadInstanceLookup` |
| `ResolveBridges` / `Bridges` | the bridge resolver and its rows, observed sources, skips, and Crossplane AWS ARN outcomes |
| `Build` / `Snapshot` / `CollectionWarning` | the pure fact-to-row builder, its result, and decoded collection warnings |
| `DomainDefinition` | the additive domain definition |
| `FactKinds` | the `kubernetes_live` kinds the domain loads |
| `EvidenceSource` | the ownership stamp on every node and edge |
| `NodesNotReadyFailureClass` | the non-counting readiness retry class |

### Derived ownership

Bridge resolution also fills `Bridges.Ownership`: one owning-repository row
per object, reproducible from the bridges written in the same generation.
A local concrete GitOps application (ApplicationSets and unrendered templates
are excluded) with exactly one resolved repository and no ambiguous source key
gets a `deploys_from` row.
A bound or synced workload gets `binds_live_workload` whenever
`BINDS_LIVE_WORKLOAD` uniquely resolves a declaring repository — covering
syncing-app pool matches, environment-indexed fallback bindings on multi-source
or ambiguous-key applications, and tracked split-hub spoke workloads whose hub
collector is unavailable — and otherwise `gitops_deploys_from` when the syncing
application (hub applications included) resolves to exactly one repository with
no ambiguous key. An unresolved external source key (an un-ingested chart
repository) is tolerated; ambiguous keys and multiple resolved repositories
fail closed into `Bridges.OwnershipSkipped` (`ambiguous` / `multi_repo`).
Nothing propagates through `OWNS_WORKLOAD`, so child objects without a direct
`SYNCS_RESOURCE` or `BINDS_LIVE_WORKLOAD` get no row. After the bridge
retracts, the handler persists the rows through `OwnershipWriter` into
`kubernetes_live_object_ownership_current` and propagates `owning_repo_id` to
`kubernetes_live_objects_current`; bridges off or a nil writer skips both the
write and its retract. Logic version 6 (#13679) reopens every recorded item
once on deploy, so existing clusters backfill live-object ownership propagation
and reconcile spoke bindings.

| Symbol | What it is |
|---|---|
| `OwnershipWriter` | the ownership store port on `BridgeDependencies`; `storage/postgres/kubernetes.Store` implements it |
| `Bridges.Ownership` / `OwnershipSkipped` | the derived rows (sorted by cluster, object) and the fail-closed counts |

## Telemetry

- Span `reducer.kubernetes_topology_materialization` with node, edge,
  bridge, and skipped-reference counts.
- `eshu_dp_kubernetes_topology_writes_total{write_kind, graph_label}`;
  bridges use `write_kind="bridge"`.
- `eshu_dp_kubernetes_topology_refs_skipped_total{skip_reason}`.
- `eshu_dp_kubernetes_topology_crossplane_aws_bridge_total{outcome}`: one count
  per exact AWS ARN anchor on a Crossplane managed resource (for example an
  `iam.aws.upbound.io` Role), with `outcome` = `linked` \| `unresolved` \|
  `ambiguous`. Emitted after the bridge write and retracts succeed, so a failed
  write that retries does not double-count `linked`. Unresolved and ambiguous
  anchors are also in `refs_skipped_total`.
- `eshu_dp_kubernetes_topology_ownership_total{outcome}`: `written` and
  `pruned` count ownership rows changed, `superseded` counts generations
  skipped for a newer active one, and `skipped_ambiguous` /
  `skipped_multi_repo` count objects that failed closed. The span carries
  `ownership_written_count`, `ownership_pruned_count`, and
  `ownership_superseded`.
- Completion log `kubernetes topology materialization completed` and span
  attributes with the skip breakdown, `reconciliation` (`complete`,
  `per_label`, or `by_source`), `absent_retract_labels`, and
  `absent_retract_blocked_labels`.
