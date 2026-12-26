# HTTP Story Routes

Use story routes when a caller needs a bounded narrative, its evidence handles,
or an investigation packet. Response envelopes and completeness disclosures
follow the [shared response contract](context-and-stories.md#shared-response-contract).
Deployment-specific topology and cloud-resource rules live in
[Deployment trace and influence](deployment-trace-and-influence.md).

## Story Route Map

| Area | Route |
| --- | --- |
| Repository story | `GET /api/v0/repositories/{repo_id}/story` |
| Workload story | `GET /api/v0/workloads/{workload_id}/story` |
| Service story | `GET /api/v0/services/{service_name}/story` |
| Service API surface endpoints | `GET /api/v0/services/{service_name}/api-surface/endpoints` |
| Service downstream consumers | `GET /api/v0/services/{service_name}/downstream-consumers` |
| Intelligence report | `GET /api/v0/services/{service_name}/intelligence-report` |
| Service investigation | `GET /api/v0/investigations/services/{service_name}` |

## Intelligence report

The intelligence-report route composes the service story into an operator-ready
[service intelligence report](../operator-digest.md#service-intelligence-report)
(schema `service_intelligence_report.v1`): identity, code-to-runtime trace,
deployment/configuration, supply-chain, and incident/support sections, each
preserving the source truth label and evidence handles, plus deterministic
suggested investigations. It runs no LLM path. The live route sources
`supply_chain` from reducer-owned supply-chain impact inventory and
`incidents_support` from durable incident-routing evidence; either section stays
`unsupported` with its fallback next call when its evidence is empty or the load
fails. It accepts the same `service_id`, `repo`, and `environment` selectors as
the service story route and returns the same capability (`501`), not-found (`404`),
and ambiguity (`409`) contracts. The MCP tool `get_service_intelligence_report`
dispatches to this route, so API and MCP return the same report.

## Story response details

Story routes return structured narrative first and drilldown handles second. They are
the right entry point for onboarding, support, service explanation, and documentation
generation prompts.

Service story takes these query parameters:

- `service_id` for an exact workload/service ID
- `repo` for repository-scoped disambiguation
- `environment` for environment-scoped disambiguation
- `evidence_detail`: `full` (HTTP default) or `handles` (MCP default); see [Context Evidence Budget](repositories-ingesters-bundles.md#context-evidence-budget)
- `downstream_read_limit` for the `dependents` and `consumer_repositories` reads; see [Context Evidence Budget](repositories-ingesters-bundles.md#context-evidence-budget)

Repository story takes `evidence_detail` (`full` HTTP default, `handles` MCP default);
under `handles` bulky row families ship as identity rows and every reduced family is
named with its total in `truth.omissions`. Any other value returns `400 invalid_argument`
before any read runs.

Both repository story and service story include a bounded `deployed_infrastructure`
summary (`total_items`, counts by kind, up to 10 sample handles per kind across live
`CloudResource`, `TerraformStateResource`, and `DNSRecord` hops, `drilldown_path`, and
`drilldown_tool`) plus a `deployed_infrastructure` narrative section pointing to
`GET /api/v0/repositories/{repo_id}/deployed-infrastructure` /
`trace_repo_to_infrastructure`. Under `evidence_detail=handles`, those bounded handles
remain preserved without firing a redundant truncation error.

Service story also carries a `live_kubernetes` section when the service's repository
has live Kubernetes objects bound to it: up to 25 objects found through the graph
GitOps binding and filtered by the caller's grant, omitted when nothing is bound. If
the live read fails, the story still answers with `status: read_failed` and no objects.

The dossiers keep a 50-row `api_surface` preview; page the full ordered set through
the endpoint route above (`limit` default 50 max 100, `offset` default 0, `next_offset`
absent when complete) and MCP `list_service_api_endpoints`. Downstream lists render to
the read bound; page past that bound through the downstream-consumers route (`limit`
default 50 max 100, `after_repository`+`after_repo_id` cursor, absent `next_cursor`
ends the walk; `lower_bound` is true only when a bound fired) and MCP
`list_service_downstream_consumers`. See [Context Evidence Budget](repositories-ingesters-bundles.md#context-evidence-budget).

The story's `result_limits` carries three downstream numbers and a bound flag:
`downstream_entries` is the sum of `dependents` and `consumer_repositories` list lengths
(a repository present in both counts twice), `downstream_count` is its deprecated alias,
and `downstream_repository_count` counts distinct repositories across the two lists.
`lower_bound` is always present and true whenever either read hit its bound; the text
summary renders the distinct count with a `+` suffix (for example `consumers 7+`) and
`support_overview` names `list_service_downstream_consumers`. `upstream_dependencies`
rows are one row per upstream edge (incoming deployment-artifact edges, repository
dependency rows, and provisioning source chains), sorted by relationship type then source.

A name matching several workloads returns HTTP `409` with `error.code=ambiguous`,
`data=null`, and candidates each carrying a `next_selector` (`service_id` to pass next).
It never picks the first match; `repo` separates only services in different repositories.
A candidate marked `legacy_id: true` is a leftover name-only workload; see
[Service story ambiguity](selector-and-read-failures.md#service-story-ambiguity).

### Target documentation and support evidence

Service and repository story `documentation_overview` may include `target_documentation`
when admissible external documentation ties to the selected target, using the bounded
vocabulary: `findings`, `finding_count`, `related_facts`, `related_fact_count`,
`coverage`, `missing_evidence`, `limit`, and `source`. Generic text mentions are not
enough; the fact or finding must carry non-empty `candidate_refs`, `evidence_refs`, or
`linked_entities` (missing key or JSON `null` counts as no refs). When external
documentation source facts exist without structured target refs, stories and
`GET /api/v0/documentation/findings` keep counts at zero and report
`target_link_not_modeled` with aggregate `coverage.source_only_count` (exact snapshot
aggregate over active, non-tombstoned facts) and `coverage.source_only_fact_kinds`;
`GET /api/v0/documentation/facts` stays target-scoped and excludes source-only rows.

Service and repository story `support_overview` may include `target_support`
(`evidence`, `evidence_count`, `work_item_count`, `incident_routing_count`,
`ambiguous_evidence`, `ambiguous_count`, `coverage`, `missing_evidence`, `limit`,
`source`) from three durable links (title text and generic mentions never attach):

- `work_item.external_link` carrying `linked_repository_id` (canonical repository ID
  from confident GitHub PR or GitLab MR links; `link_basis: "linked_repository"`).
- `work_item.record` or `work_item.transition` sharing `scope_id`, active generation,
  and non-blank `provider_work_item_id` with such a link
  (`link_basis: "issue_linked_repository"`, `linked_via_fact_id` set to the lowest-id
  qualifying link; an issue linked to two repositories counts in both stories).
- PagerDuty applied (`incident_routing.applied_pagerduty_resource`, class `service`)
  or observed (`incident_routing.observed_pagerduty_service`) facts joined through an
  active `exact` or `derived`, non-provenance-only
  `reducer_incident_repository_correlation` row (`link_basis: "incident_repository_correlation"`).

On repository stories, links and routing rank first, then records, then transitions,
each newest first. On service stories, the same links attach only when one bounded
`Repository-[:DEFINES]->Workload` read shows that repository defines solely the selected
workload (`link_basis: "repository_sole_workload"`). When the repository defines several
workloads including the selected one, rows go to `ambiguous_evidence` with
`link_basis: "repository_multiple_workloads"`, `evidence_count` stays zero, and
`missing_evidence` reports `support_correlation_ambiguous`;
`coverage.repository_workload_count` reports the count capped at three. Unavailable or
failed graph reads, identity-only contexts, or non-matching repositories fail closed.
`work_item.*_metadata`, `metadata_warning`, `incident_routing.coverage_warning`,
non-service PagerDuty resources, and unlinked records/transitions are always source-only.
Missing target facts report `support_target_facts_absent`; unlinked active source facts
report `support_source_only_not_target_linked` with `coverage.source_only_count`,
`coverage.work_item_source_only_count`, and `coverage.incident_routing_source_only_count`.
Stage events (`support_target_evidence` / `target_support`) log the counts, missing
reason, and graph workload signals.

### Deployment, CI/CD, API spec, and supply-chain trace

Repository story uses the same deployment-evidence read path as repository context and
service story. When repository-scoped deployment evidence exists without a materialized
workload node, it populates deployment overview counts, tool families, environments,
relationship types, and delivery paths without emitting `deployment_surface_unknown`
(`workload_surface_unknown` may remain). Both stories also include `ci_cd_evidence`
mirroring `GET /api/v0/ci-cd/run-correlations` (reused in `code_to_runtime_trace.ci_cd`).
`support_overview.spec_count` derives from the same bounded `api_surface` aggregate and
`spec_paths` evidence as `api_surface.spec_count` so API and MCP agree.

Service story `code_to_runtime_trace.image_package` attaches supply-chain evidence only
when a target deployment image reference resolves to an exact container image identity
and admissible SBOM attachment; ambiguous tags, stale rows, missing identities, and
unattached SBOMs stay fail-closed in `missing_evidence` (valid images stay attached
alongside missing ones). Identity and SBOM pages probe one row past cap and treat
over-limit pages as ambiguous. Registry-qualified repository-only values from Helm
config stay candidates without creating tag, digest, SBOM, or impact truth.
`image_package.missing_evidence_details[]` reports bounded per-candidate reasons:
`deployment_image_reference_repo_only`, `oci_registry_target_outside_scope` (with
`candidate_repository_id`), `oci_registry_target_unreadable` (with `failure_class`),
`oci_registry_target_collection_pending`, `container_image_identity_scanned_missing`,
and `sbom_attachment_missing`.

## Story read cost

Story routes keep their Postgres reads bounded as corpora grow:

- **Documentation target facts (both stories):** read as two bounded branches joined by
  `UNION ALL` — the mention and claim kinds (covered by partial GIN
  `fact_records_documentation_target_refs_idx`) and `semantic.documentation_observation`
  (covered by partial GIN `fact_records_documentation_semantic_target_refs_idx`).
- **Repository coverage:** derives entity total, newest `indexed_at`, and type
  distribution from one grouped `content_entities` pass instead of three scans.
- **Repository story file list:** reads files once in `semantic_overview` (reporting
  `file_count`) and shares that list with infrastructure, deployment, narrative, and
  CI/CD stages. The semantic overview and file list cap at 5,000 rows plus one sentinel;
  hitting the sentinel adds `repository_semantic_read_truncated_at_5000` to `limitations`
  and sets `answer_metadata.truncated`, making file-derived stages lower bounds.
- **Deployment artifacts:** each repository hydrates its first 50 config-artifact
  candidates plus a share of a 12,000 budget (anchor first, then repository-id order),
  each related list reading a sentinel row. Exceeding bounds adds
  `deployment_artifacts_candidates_budget_reached`,
  `deployment_artifacts_related_file_list_truncated_at_5000`, and (on service routes)
  `deployment_artifacts_anchor_file_list_truncated_at_5000` to `limitations` (setting
  `truncated`) or `partial_reasons`. See [logs](../telemetry/logs.md).
- **Live Kubernetes objects:** service story adds one graph binding read and at most
  one keyed `kubernetes_live_objects_current` lookup of 26 rows (25 plus sentinel),
  logged as the `live_kubernetes` stage; grantless scoped callers skip both reads and
  repositories with no bound objects skip the lookup.

## Investigation packets

The service-investigation route accepts optional `environment`, `intent`, and `question`.
It returns an investigation packet rather than a polished story: repositories considered,
repositories with evidence, evidence families found, coverage summary, findings, and
recommended next calls. Use it when the caller should not need to know which deployment,
GitOps, Terraform, workflow, support, or documentation repositories to inspect first.

## CLI support endpoints

Pure core logic over client-supplied artifacts for the extracted thin CLI. Every
handler is a pure function of its request body with no graph, Postgres, collector, or
queue reads; malformed JSON, unknown fields, and trailing values return `400`, payloads
above the cap return `413`, errors use the standard error envelope, and auth/metrics use
the standard API layers. These routes have no MCP tools and no capability-matrix entries.

| Route | Behavior and limits |
| --- | --- |
| `POST /api/v0/investigation/packet/render` | Renders a supplied investigation evidence packet (`packet.packet_id` required) into raw `application/json`, `text/markdown; charset=utf-8`, or `text/html; charset=utf-8` bytes (not an envelope). Unknown formats return `400`. Cap: `1 MiB` (`413` above). |
| `POST /api/v0/service/report/compose` | Composes a service intelligence report from a captured service-story dossier, its truth envelope, and an optional captured supply-chain inventory (plus truth) via `FromServiceStory` / `FromSupplyChainInventory` / `Compose`. Missing dossier returns `400`. Cap: `1 MiB` (`413` above). |
| `POST /api/v0/report/bundle/capture` | Redacts, digests, and validates supplied capture inputs (surface, target, full query envelope) into a `wrong_answer_report.v1` bundle without issuing queries. Credential-bearing targets and other capture failures return `422` without echoing secrets; missing required fields return `400`. Cap: `8 MiB` (`413` above). |
| `POST /api/v0/report/bundle/validate` | Runs the share-safe validation gate over supplied bundle bytes (`require_public` mirrors `--require-public`). Always answers `200` with `{valid, message}` on well-formed input. Cap: `1 MiB` (`413` above). |
| `POST /api/v0/answer-quality/score` | Scores redacted answer evidence against dogfood criteria, returning a scorecard verdict envelope. Missing evidence version returns `400`. Cap: `1 MiB` (`413` above). |
