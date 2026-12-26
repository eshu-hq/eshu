# HTTP Deployment Trace And Influence Routes

Use these routes to trace deployment topology or identify the repositories and
files that influence deployed configuration. Their envelopes and completeness
rules follow the [shared response contract](context-and-stories.md#shared-response-contract).
For repository, workload, and service narratives, use
[Story routes](story-routes.md).

## Impact Route Map

| Area | Route |
| --- | --- |
| Deployment chain | `POST /api/v0/impact/trace-deployment-chain` |
| Configuration influence | `POST /api/v0/impact/deployment-config-influence` |

## Section selection and evidence detail

The deployment chain route above accepts two optional request fields that
bound the response size without changing any per-family cap:

- `sections` names which families to emit. The selectable names are
  `instances`, `topology_edges`, `provisioned_platforms`,
  `deployment_sources`, `cloud_resources`, `uncorrelated_cloud_resources`,
  `k8s_resources`, `k8s_relationships`, `image_registry_truth`,
  `deployment_facts`, `controller_driven_paths`, `delivery_paths`,
  `deployment_evidence`, `artifact_lineage`, `hostnames`, `entrypoints`,
  `network_paths`, `api_surface`, `dependents`, `consumer_repositories`,
  `provisioning_source_chains`, `story`, and `overviews` (`story_sections`
  plus the deployment, controller, gitops, runtime, provenance,
  documentation, and support overviews).
- `evidence_detail` is `full` or `handles`. It sets how emitted rows are
  shaped.

When both are absent, the route returns today's full response. On HTTP,
`evidence_detail` defaults to `full`. The MCP `trace_deployment_chain` tool
defaults to `handles` when `sections` is absent and to `full` when `sections`
is named.

Under `handles` with no `sections`, primary families ship as handle rows: the
same key names as the full row, limited to the row's identity keys
(for example `instances[]` keeps `instance_id`, `environment`,
`platform_name`, and `platform_kind`). `deployment_evidence` keeps its counts
and family lists, projects `artifacts[]` to `id`, `relationship_type`, and
`resolved_id`, and drops `evidence_index`. `api_surface` keeps its counts and
drops `endpoints`. The families derived from primary rows are omitted:
`delivery_paths`, `deployment_facts`, `controller_driven_paths`,
`k8s_relationships`, `topology_edges`, `artifact_lineage`, `network_paths`,
and `entrypoints`. Counts, the story, the overviews, and
`deployment_fact_summary` are computed from the full lists before any cut.

Identity keys, `image_refs`, `deployment_fact_summary`, every `*_limits` and
`*_truncated` key, `drilldowns`, `evidence_boundaries`, `evidence_detail`, and
`section_detail` are always returned. An unselected family's key is absent,
never an empty list, because an empty list would claim no rows exist.

Every response reports what it withheld in two places that share one
vocabulary:

- `data.section_detail` has one entry per selectable family:
  `detail` (`full`, `handles`, or `omitted`), `returned` (rows emitted), and
  `total` (rows the route held before the cut; `*_limits` still report query
  caps). A family not returned in full also carries `drilldown_tool`
  (`trace_deployment_chain`) and `drilldown_arguments`
  (`service_name`, `sections: [<family>]`, `evidence_detail: full`, and the
  `direct_only`, `max_depth`, and `include_related_module_usage` the response
  was built with, so replaying it builds the same families; the MCP tool
  defaults `direct_only` to true, which would otherwise skip the consumer and
  provisioning families). Under `handles`, the values that
  `deployment_evidence` builds from repository content when the graph holds no
  evidence are dropped and counted in
  `section_detail.deployment_evidence.total`: the lists `shared_config_paths`,
  `delivery_paths`, `delivery_family_paths`, and `delivery_workflows`; the
  sentence lists `topology_story` and `delivery_family_story`; and
  `deployment_artifacts`, a map of lists (`controller_artifacts`,
  `workflow_artifacts`, `deployment_artifacts`, `config_paths`) whose rows are
  counted across the lists; and `relationship_overview`, counted by its
  `relationship_count` because its partition lists repeat the same rows. Each
  has no row cap of its own.
  An empty `sections` list names nothing and is read as the mode's default set.
- `truth.omissions` lists `{section, detail, total}` for the same non-full
  families. It is absent when every family ships in full.

An unknown `sections` or `evidence_detail` value returns
`400 invalid_argument` naming the allowed values.

## Deployment trace relationships

The deployment trace route keeps deployment-source
relationship families distinct. Every `deployment_sources[]` row includes
`relationship_type`, canonical `source_id`, and canonical `target_id`:

- `DEPLOYMENT_SOURCE` is `WorkloadInstance -> Repository` runtime admission
  evidence.
- `DEPLOYS_FROM` is `Repository -> Repository` deployment configuration
  evidence.

`deployment_fact_summary.deployment_truth_tier` classifies the strongest
deployment evidence available for the traced workload using the closed
[deployment truth tier vocabulary](../truth-label-protocol.md#deployment-truth-tiers):
`runtime_confirmed`, `provenance_ci_declared`, `declared_ref`, or
`config_only`. The tier is additive; existing `overall_confidence` and
`overall_confidence_reason` fields are unchanged.

`deployment_fact_summary.instance_count` counts configured `WorkloadInstance`
nodes. Its `instance_count_source` is `configured_workload_instances` and its
`instance_count_evidence_tier` is `config_only`. When an exact ECS service ARN is bound to the traced workload by graph
evidence, or its own single-workload repository declares the same literal ECS
service name and full cluster ARN, and active AWS service and task facts agree,
`ecs_running_task_count` reports distinct running task ARNs. Its source is
`aws_ecs_describe_services_tasks`, its evidence tier is `runtime_confirmed`, and
`ecs_matched_container` names the first matching container in sorted order,
while `ecs_matched_containers` lists every matching container name. Multiple
containers in one task still count as one task.
A service observed with zero running tasks reports zero; missing, conflicting,
truncated, or unauthorized evidence omits the count and uses
`ecs_running_task_count_unavailable_reason`. This read-side count does not
create `WorkloadInstance` nodes or independently change the overall deployment
truth tier. `live_instance_count` separately counts Kubernetes ready replicas
and names `kubernetes_live.pod_template` as its source.

Consumers must render the returned direction and endpoints. A deployment-source
repository name is display text, not permission to convert an instance edge into
a repository edge. Deployment-source expansion is capped at 50 rows. The
`deployment_source_limits` object reports the returned and observed counts,
per-family observed counts, deterministic ordering, truncation, and whether the
observed count is only a lower bound because a graph query reached its sentinel.

Impact graph consumers may report `complete within bounds` only when four
independent metadata families are present and internally consistent:
`runtime_topology_limits`, `deployment_source_limits`,
`cloud_resource_limits`, and `k8s_resource_limits`. The runtime block contains
separate bounds for instances, direct platform edges, and provisioned
platforms. The Kubernetes block contains separate content and
deployment-source probes because those inputs are merged and deduplicated
before the public cap. Missing, malformed, or contradictory metadata means
`completeness unverified`; it never proves a complete empty collection.

`cloud_resource_limits` describes only canonical resources returned from a
materialized workload-instance `USES` relationship. It separately reports the
resource bound and the pre-aggregation relationship-observation bound; a true
`observation_count_is_lower_bound` means an observation or resource sentinel
prevented an exact global observation count. Observation-only truncation does
not prove that a whole resource identity was omitted, so consumers must not
invent an omitted-resource count from that signal. When the handler reuses
older context rows that were not sentinel-probed, it omits this block and the
consumer must fail completeness closed.

`hostnames`, `entrypoints`, and `network_paths` (one row per entrypoint that
matches a runtime instance) are each capped at 50 rows. `hostname_limits`,
`entrypoint_limits`, and `network_path_limits` report `limit`, the pre-cut
`total`, `truncated`, and `drilldown_tool` (`get_workload_context`); the
drilldown returns the same 50-row cut and its totals, and no route returns the
remainder. `deployment_overview` keeps the full `hostname_count`,
`entrypoint_count`, and `network_path_count`, and no longer repeats the arrays;
read them from the top level of the response.

Workload and service context apply the same 50-row cap and report the totals as
`result_limits.hostname_count`, `result_limits.entrypoint_count`, and
`result_limits.network_path_count`; a cut sets `result_limits.truncated` and adds
`hostnames_truncated`, `entrypoints_truncated`, or `network_paths_truncated` to
`partial_reasons`. The workload story route ships a narrative and none of these
arrays, so it reports the same totals but never a cut for lists it does not emit.

The 50 kept rows are the first 50 in the response's deterministic order. The
entrypoints sort by `type`, then `target`, so `docs_route` (internal) rows sort
before `hostname` (public) rows. A service with 50 or more docs routes therefore
keeps no public hostname entrypoint after the cap; `entrypoints_truncated` and
`entrypoint_limits.total` disclose the cut, and `hostnames` (sorted by hostname)
still carries the hostnames themselves. `network_paths` sort by `path_type`, then
`from`. Read the totals, not the array length, to count entrypoints.

`WorkloadInstance`, `INSTANCE_OF`, `RUNS_ON`, and `USES` do not currently carry
canonical repository ownership. Repository-scoped callers therefore receive no
runtime-instance, direct-platform, or materialized cloud-resource evidence from
those global relationships. This fails closed instead of treating a selected
repository's `DEFINES` edge as ownership of every shared workload observation.
All-scope and shared sessions continue to receive this topology.

`controller_overview.entity_limits`
separately bounds service-matched controller entities and discloses source-scan
saturation. `image_refs` contains images from returned bounded Kubernetes rows
only; images belonging solely to omitted rows are not returned.

`image_registry_truth_limits` discloses the bound on the OCI registry-truth
read that resolves `image_refs` into `image_registry_truth` (issue #6590).
Every underlying tag-observation and image-by-digest statement carries
`LIMIT $row_limit` (`statement_row_limit`, 750 = `max_keys_per_statement` x 3);
`image_registry_truth_complete` is `false` only when an image ref's row set
could not be resolved within that bound, in which case it is withheld
entirely -- never a placeholder row in `image_registry_truth` -- and named in
`truncated_image_refs` with `image_registry_truth_incomplete_reason` set to
`oci_registry_truth_row_limit_reached`. A tag ref one of whose observations
resolves to a withheld digest is withheld too, rather than silently reporting
whichever other digest it also observed as the only match.
`deployment_overview.image_registry_match_count` and
`canonical_image_match_count` only count rows that actually resolved, so a
withheld ref never inflates either count. `image_registry_truth_limits` is
present whenever the read ran (`image_refs` non-empty); absent otherwise.

The top-level `topology_edges[]` array carries the selected subject backbone:
`DEFINES` from `repo_id` to `workload_id`, plus `INSTANCE_OF` from every
returned `instance_id` to that workload. Consumers should treat a missing or
mismatched backbone edge as incomplete topology rather than reconnecting rows
by name.

`instances[].platforms[].platform_id` is the canonical platform identity;
`platform_name` is only its label. Instance platforms carry
`topology_basis=direct_runtime` and exact `RUNS_ON` topology edges from their
containing instance to that platform.

Repository-level provisioning is returned separately in
`provisioned_platforms[]`, where `topology_basis=provisioning_fallback` preserves
two relationship families:

- `PROVISIONS_DEPENDENCY_FOR` from the infrastructure repository to the
  service repository; and
- `PROVISIONS_PLATFORM` from the infrastructure repository to the platform.

Consumers must not copy a provisioned platform beneath every instance or turn
repository provisioning into `RUNS_ON`. The instance
`environment` field is structured runtime evidence, not proof of a graph edge
to an `Environment` node.

Repository context relationship rows expose the same correlation confidence
metadata as relationship evidence drilldown: `confidence`, `confidence_basis`,
`resolution_source`, `evidence_type`, and `evidence_kinds` when the reducer or
graph edge has that data. `relationships` includes outgoing rows; the
`relationship_overview.relationships` section includes both incoming and
outgoing rows plus the same compact evidence pointers.

## Cloud-resource candidates

Deployment trace responses are evidence-first and may include deployment,
GitOps, controller, runtime, cloud, Kubernetes, image, relationship, and
fact-summary sections. Mapping modes are:

- `controller`
- `iac`
- `evidence_only`
- `none`

Service story and deployment trace keep canonical `cloud_resources` separate
from `uncorrelated_cloud_resources`. `cloud_resources` requires a materialized
workload-to-cloud relationship owned by the reducer. Exact service anchors and
explicit `READS_CONFIG_FROM` deployment evidence stay candidate or
missing-evidence inputs until that reducer-owned `USES` edge exists. Plain
service-name substrings are not enough to promote a cloud dependency.
`uncorrelated_cloud_resources` is a bounded candidate list for cloud resources
whose safe identity or anchor handles match the service, including `name`,
`id`, `kind`, `resource_type`, `resource_id`, `arn`, `service_kind`,
`account_id`, `region`, `source`, `source_system`, `config_path`, or
`service_anchor_name_tokens`. These rows still lack the workload-to-cloud
relationship, exact service anchor, or exact config-read evidence; callers
should treat them as missing evidence to investigate, not as attached
dependencies.
Deployment-config `READS_CONFIG_FROM` matches use the same candidate bucket:
they can explain why a resource should be investigated, but they do not create
the reducer-owned workload-to-cloud relationship. All candidate rows expose
`candidate_status` and `missing_relationship`. Deployment-config candidates
also expose `match_basis`; free-text candidates instead preserve their service-
anchor status, so `candidate_status` can be `uncorrelated`, `ambiguous_anchor`,
`stale_anchor`, or `weak_anchor`.
`uncorrelated_cloud_resources_truncated=true` reports that candidate discovery
was incomplete because the returned list was capped or deployment-config
evidence or anchor input was truncated. Additional candidates may therefore
exist even when no candidate rows were returned. Deployment-config candidates
are globally ordered by resource name and canonical ID before the response
bound is applied; deployment-evidence artifact order does not decide which
config-derived candidates survive that bound. Free-text candidate selection is
a separate query path and does not use deployment-evidence artifact order.

```bash
cd go && go test ./internal/query -run 'TestTraceDeploymentChainKeepsConfigDerivedCloudResourcesAsUncorrelatedCandidates|TestConfigDerivedCloudResourceDependenciesRequireConfigReadEvidence|TestBuildDeploymentTraceResponseExplainsUncorrelatedCloudCandidates' -count=1
```

This proves deployment trace keeps canonical `cloud_resources` limited to
materialized workload-instance `USES` relationships. Explicit
`READS_CONFIG_FROM` matches remain bounded `uncorrelated_cloud_resources`
candidates with their config-evidence basis and missing relationship disclosed.

## Deployment configuration influence

The deployment configuration influence route accepts `service_name` or
`workload_id`, optional `environment`, and optional `limit`. Use it when the
caller asks which repositories and files influence image tags, runtime
settings, resource limits, values layers, or rendered Kubernetes resources.
The response preserves `deployment_source_limits` and `k8s_resource_limits` and
folds upstream truncation or lower-bound state into `coverage`. Deployment
configuration influence reports missing or inconsistent bound metadata in
`limitations` and fails coverage closed.
Ambiguous service or workload selectors return HTTP 409. A name selector that
matches more workloads than the bounded lookup reads also returns HTTP 409 with
fixed text asking the caller to retry with a workload id; the response never
reports how many workloads matched. This applies to both deployment-trace and
deployment-config-influence requests. Rendered targets and
image sources are derived only from rows that survived the published bounds.

### Deployment-trace typed 404

The `trace-deployment-chain` and `deployment-config-influence` routes (see the
route map above) answer a selector that
resolves to no workload context (no materialized workload matched and the
repository read model held no workload identity for it) with `404` and error
code `service_not_found`. Under the envelope `Accept` header `error.details`
carries `references` (the granted `ArgoCDApplication`, `ArgoCDApplicationSet`,
and `HelmChart` entities exactly matching the requested name, as
`repo_id`/`relative_path`/`entity_type`/`entity_name` file handles, sorted, at
most 20) and `truncated` (whether further granted records exist). The list
never names a workload id, and an ungranted name answers exactly like an
unknown one: an empty grant probes nothing, every hint is bound to the
caller's grant, and a reader failure fails closed to the empty list. Without
the envelope header the body is the historical bare 404, byte for byte.

## DNS records and reverse provenance

Both `POST /api/v0/impact/resource-investigation` (`investigate_resource`) and
`POST /api/v0/impact/trace-resource-to-code` (`trace_resource_to_code`) resolve
`:DNSRecord` targets by UID, `record_name`, or lowercase dot-trimmed
`normalized_record_name`, traverse `ROUTES_TO` and `IN_ZONE` edges to the
underlying `:CloudResource` nodes, and attach `dns_metadata` and `dns_targets`.
When multiple granted `:DNSRecord` nodes match an ambiguous selector,
`investigate_resource` stops at `target_resolution.status = "ambiguous"` and
`trace_resource_to_code` fails closed with HTTP `409`.

Both routes also surface structured reverse-provenance objects alongside
existing paths and workloads:

- `provisioning_repo`: resolved from `APPLIED_AS` <- `MATCHES_STATE` /
  `TRACKS_STATE` or direct `owning_repo_id` (`status` is `exact`, `ambiguous`,
  or `unresolved`; `ambiguous` omits top-level `repo_id` and preserves sorted
  `candidates`).
- `build_repo`: resolved from `RUNS_IMAGE` / `AWS_lambda_function_uses_image` ->
  `BUILT_FROM` on the cloud resource or its `WorkloadInstance` (`status` is
  `exact`, `ambiguous`, or `unresolved`, failing closed without top-level
  `repo_id` on multiple build repos). On `investigate_resource` for a
  `:CloudResource` with no container provenance, a static GitHub Actions
  `aws lambda update-function-code` deploy target (derived
  `DERIVED_OWNED_BY`, `match_basis: workflow_lambda_deploy_target`) yields
  `status: "derived"` and `confidence: "derived"` with workflow
  `evidence_refs`; it never replaces exact container provenance.
- `consuming_workloads`: bounded slice of `WorkloadInstance` nodes connected by
  `USES`, joined with `INSTANCE_OF -> Workload` and filtered strictly by the
  caller's repository grant so ungranted repositories and foreign workloads never
  leak.
- `cloud_consumers` (`investigate_resource`, `:CloudResource` anchors): bounded
  incoming cloud-to-cloud consumer edges from an allowlist of AWS trigger and
  invoke relationships (Cognito user pool Lambda triggers, Lambda event source
  mappings, API Gateway integrations, EventBridge rule targets, SNS
  deliveries, Step Functions references, and similar). When any are visible,
  `resource_usage_relationship_missing` is omitted from `missing_evidence`.

## Live Kubernetes objects on a resource

When `investigate_resource` or `trace_resource_to_code` resolves a
`:CloudResource` or `:DNSRecord`, the response can carry a `live_kubernetes`
section. It lists, up to 25, the live Kubernetes objects that reach that
resource through the live topology bridges:

| Edge | From | To |
| --- | --- | --- |
| `BACKED_BY` | Node, PersistentVolumeClaim | `:CloudResource` (instance, volume) |
| `EXPOSED_VIA` | Service, Ingress, gateway route | `:CloudResource` (load balancer) or `:DNSRecord` |
| `READS_REMOTE_SECRET` | ExternalSecret | `:CloudResource` (secret store entry) |

The objects come from the live object read model and are filtered by the
caller's grant. The section appears only when objects are bound
(`status: attached`) or the live read failed (`status: read_failed`, no
objects); a failed live read never fails the route. Other resource kinds,
including static `K8sResource` manifests, have no exact key to a live object
and never carry the section. Read an object's full neighborhood with
`GET /api/v0/kubernetes/topology/{object_id}`.
