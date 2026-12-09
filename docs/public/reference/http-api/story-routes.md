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

The intelligence-report route composes the service story
into an operator-ready [service intelligence report](../service-intelligence-report.md)
(schema `service_intelligence_report.v1`): identity, code-to-runtime trace,
deployment/configuration, supply-chain, and incident/support sections, each
preserving the source truth label and evidence handles, plus deterministic
suggested investigations. It runs no LLM path. The live route sources
`supply_chain` from reducer-owned supply-chain impact inventory and
`incidents_support` from durable incident-routing evidence; either section stays
`unsupported` with its fallback next call when its evidence is empty or the load
fails. It accepts the same `service_id`, `repo`, and `environment` selectors as
the service story route and returns the same capability (501), not-found (404),
and ambiguity (409) contracts. The MCP tool `get_service_intelligence_report`
dispatches to this route, so API and MCP return the same report.

## Story response details

Story routes return structured narrative first and drilldown handles second. They are
the right entry point for onboarding, support, service explanation, and documentation generation prompts.

Service story takes these query parameters:

- `service_id` for an exact workload/service ID
- `repo` for repository-scoped disambiguation
- `environment` for environment-scoped disambiguation
- `evidence_detail`, `full` (HTTP default) or `handles` (MCP default); see [Context Evidence Budget](context-evidence-budget.md)
- `downstream_read_limit` for the dependents and consumer_repositories reads; see [Context Evidence Budget](context-evidence-budget.md)

Repository story takes one query parameter: `evidence_detail`, `full` (HTTP
default) or `handles` (MCP default); see [Context Evidence Budget](context-evidence-budget.md).
Under `handles` the bulky row families ship as identity rows and every reduced
family is named with its total in `truth.omissions`; repeat the call with
`full` for every field of every row. Any other value returns 400
`invalid_argument` before any read runs.

Both repository story and service story also include a bounded
`deployed_infrastructure` summary (`total_items`, counts by kind, up to 10 sample
handles per kind across live `CloudResource`, `TerraformStateResource`, and
`DNSRecord` hops, `drilldown_path`, and `drilldown_tool`) plus a
`deployed_infrastructure` narrative section pointing callers to
`GET /api/v0/repositories/{repo_id}/deployed-infrastructure` /
`trace_repo_to_infrastructure`. Under `evidence_detail=handles`, the bounded
`deployed_infrastructure` handles remain preserved without firing a redundant
truncation error.

Service story also carries a `live_kubernetes` section when the service's
repository has live Kubernetes objects bound to it: up to 25 objects found
through the graph GitOps binding and filtered by the caller's grant, the same
block `trace_repo_to_infrastructure` returns. The section is left out when
nothing is bound. When the live read fails, the story still answers and the
section reports `status: read_failed` with no objects.

The dossiers keep only a 50-row `api_surface` preview; page the full ordered set through the endpoint route above (`limit` default 50 max 100, `offset` default 0, `next_offset` absent when complete) and the MCP `list_service_api_endpoints` tool. Downstream lists render to the read bound; page the keyset-ordered set past the dossier read bound through the downstream-consumers route (`limit` default 50 max 100, `after_repository`+`after_repo_id` cursor, absent `next_cursor` ends the walk; the walk itself is a bounded scan and the list reports `lower_bound` true only when a bound fired) and the MCP `list_service_downstream_consumers` tool. See [Context Evidence Budget](context-evidence-budget.md).

The story's `result_limits` carries three downstream numbers and a bound flag.
`downstream_entries` is the sum of the `dependents` and `consumer_repositories`
list lengths (a repository present in both counts twice); `downstream_count` is
its deprecated alias, kept for one minor version; `downstream_repository_count`
counts distinct repositories across the two lists (a repository present in both
counts once). `lower_bound` is always present and true whenever the dependents
or consumer_repositories read hit its bound; in that case more repositories may
exist past `downstream_read_limit`, the text summary renders the distinct count
with a `+` suffix (for example `consumers 7+`), and `support_overview` (shipped
on both the story and the context routes) names the paged
`list_service_downstream_consumers` tool, which returns the keyset-ordered set
past the dossier read bound (itself a bounded scan; the list reports
`lower_bound` true only when a bound fired).
`upstream_dependencies` rows, by contrast, are one row per upstream edge:
incoming deployment-artifact edges, repository dependency rows, and provisioning
source chains, sorted by relationship type then source.

A name that matches several workloads returns HTTP 409 with `error.code=ambiguous`, `data=null`, and
candidates that each carry a `next_selector` (the `service_id` to pass next). It never picks the first match; `repo` separates only services in different repositories. A candidate marked `legacy_id: true` is a leftover name-only workload from the identity change; see [Service story ambiguity](selector-and-read-failures.md#service-story-ambiguity-8797).

Service and repository story `documentation_overview` may include
`target_documentation` when the documentation read model has admissible
external documentation tied to the selected story target. The nested object
uses the same bounded readback vocabulary as documentation target routes:
`findings`, `finding_count`, `related_facts`, `related_fact_count`,
`coverage`, `missing_evidence`, `limit`, and `source`. Service story reads the
selected service target, including canonical `service_id` selectors forwarded
by MCP. Repository story reads repository-target documentation. Generic text
mentions are not enough for admission; the documentation fact or finding must
carry target references such as `candidate_refs`, `evidence_refs`, or
`linked_entities`. When target-related facts exist but no admissible finding is
linked to the target, the story preserves explicit `missing_evidence` instead
of silently presenting an empty documentation summary. When external
documentation source facts exist but none carry structured target refs, stories
and `GET /api/v0/documentation/findings` keep `findings`, `finding_count`,
`related_facts`, and `related_fact_count` at zero and report
`target_link_not_modeled` with aggregate `coverage.source_only_count` and
`coverage.source_only_fact_kinds`; `GET /api/v0/documentation/facts` remains
target-scoped and does not return source-only Confluence rows for the target.

"No structured target refs" means none of `candidate_refs`, `evidence_refs`, or
`linked_entities` is a non-empty array on the fact; a missing key or a JSON
`null` counts as no refs. Before #7126 the count treated an absent key as
unknown and excluded the fact, so it was nonzero only for facts that carried all
three keys empty. No documentation collector writes those keys on source,
document, section, or link facts, so the count was always zero and stories
reported `documentation_target_facts_absent` where external documentation
existed. This is a user-visible correction: stories now report the real
`coverage.source_only_count` and `target_link_not_modeled` for those facts.
The count is an exact statement-snapshot aggregate over facts in the active
generation of each scope (superseded generations, tombstoned facts, and other
fact kinds never count). Migration 122 adds a partial index over exactly that predicate so the count is index-only.

Proof commands for this change are in (#7126).

```bash
cd go && go test ./internal/query -run 'Test(DocumentationHandlerExplainsSourceOnlyDocumentationFacts|ContentReaderDocumentationFindingsReportsSourceOnlyDocumentationFacts|BuildStoryTargetDocumentationExplainsSourceOnlyDocumentationFacts|BuildDocumentationSourceOnlySQLStaysAggregateOnly|GetServiceStorySurfacesTargetLinkedExternalDocumentation|GetRepositoryStorySurfacesTargetLinkedExternalDocumentation|GetServiceStoryPreservesMissingExternalDocumentationCorrelation|DocumentationPayloadDoesNotMatchGenericMentionWithoutTargetRef)' -count=1
cd go && go test ./internal/mcp -run 'TestDispatchToolServiceStoryPreserves(SourceOnlyDocumentationReadback|MissingDocumentationReadback|TargetDocumentationReadback)' -count=1
```

Service and repository story `support_overview` may include `target_support`
when a Jira work-item link, a Jira record or transition of a linked issue, or a
PagerDuty service fact carries a durable link to the selected repository, or to the selected service through its repository. The nested
object contains bounded `evidence`, `evidence_count`, `work_item_count`,
`incident_routing_count`, `ambiguous_evidence`, `ambiguous_count`, `coverage`,
`missing_evidence`, `limit`, and `source`. Global collector rows are not target
truth by themselves: title text, service names, summaries, and generic mentions never attach support evidence.

Three durable links reach a target. A `work_item.external_link` fact carries
`linked_repository_id`, which the Jira collector sets only for a confidently typed
GitHub pull-request or GitLab merge-request link; it is the canonical repository
id the git ingester stores, matched by plain equality. A PagerDuty applied
service (`incident_routing.applied_pagerduty_resource`, class `service`) or
observed service (`incident_routing.observed_pagerduty_service`) fact carries no
repository, so it links through `reducer_incident_repository_correlation` for its
provider service id: an `exact` or `derived`, non-provenance-only PagerDuty
decision on an active generation whose `repository_id` is the target (#7463). A
`work_item.record` or `work_item.transition` carries no repository either, so it
links through the `work_item.external_link` of the same Jira issue: same
`scope_id` and active generation, a non-blank `provider_work_item_id` on both
sides, and a link whose `linked_repository_id` is the target (#7464). The key is
the issue id, never `work_item_key`; an issue linked to two repositories counts in both stories.

- **Repository story:** the active, non-tombstoned `work_item.external_link`
  facts whose `linked_repository_id` equals the repository id, plus the correlated
  PagerDuty service facts above, are the evidence. A Jira link carries `link_basis:
  "linked_repository"`; a Jira record or transition `"issue_linked_repository"` and
  `linked_via_fact_id` (the lowest-id link that qualified); a PagerDuty row
  `"incident_repository_correlation"`. Links and routing rank first, then records,
  then transitions, each newest first, so transitions never crowd out their link.
- **Service story:** the same links are reached through the service's
  repository, but only when the graph shows that repository defining exactly the
  selected workload (one bounded `Repository-[:DEFINES]->Workload` read per
  story). Each evidence row then carries `link_basis:
  "repository_sole_workload"`. When the repository defines several workloads
  including the selected one, a link to the repository cannot be attributed to
  one service, so the rows go to `ambiguous_evidence` with `link_basis:
  "repository_multiple_workloads"`, `evidence_count` stays zero, and
  `missing_evidence` reports `support_correlation_ambiguous`.
  `coverage.repository_workload_count` (service stories only) reports how many
  workloads the graph read found, bounded at three. An unavailable graph, a
  failed graph read, an identity-only service context, a repository that defines
  no workload, or one that defines only a different workload all fail closed:
  no evidence and no ambiguity, and the story reports the zero-row reasons below.
- **Not linked:** the `work_item.*_metadata` and `metadata_warning` kinds,
  `incident_routing.coverage_warning` (no anchor), an applied PagerDuty resource of
  any class but `service`, and a record or transition whose issue has no live link
  in its own scope and generation carry no target key: never evidence, always source-only.

If no target support facts are present, the story reports
`support_target_facts_absent`. If active Jira or PagerDuty source facts exist but
none carries a durable link to any target, the story keeps `evidence_count`,
`work_item_count`, and `incident_routing_count` at zero and reports
`support_source_only_not_target_linked` with aggregate
`coverage.source_only_count`, `coverage.work_item_source_only_count`, and
`coverage.incident_routing_source_only_count`. A support fact is source-only
unless it is a `work_item.external_link` carrying a non-empty
`linked_repository_id`, a record or transition whose issue has such a link in the
same scope and active generation, or a PagerDuty service fact whose provider
service id has an admissible correlation to some repository; a row linked to a different
repository is neither evidence for this target nor source-only.

The support source-only count is a two-valued predicate, like the documentation
count above (#6807). It tests the durable link (#7138); before that the row read
needed `candidate_refs`, `evidence_refs`, or `linked_entities` keys no support
writer emits, so `target_support` was empty on real data.

The service story's `support_target_evidence` stage event and the repository
story's `target_support` stage event log `target_support_incident_routing_count`,
`target_support_ambiguous_count` and `target_support_missing_reason`, so an operator can see why
a story shows no support; the service event also logs `repository_workload_count`,
`repository_defines_target`, and `repository_defines_error` when the graph read
failed.

Proof commands for this change are in (#7126).

```bash
cd go && go test ./internal/query -run 'Test(GetServiceStorySurfacesTargetLinkedSupportEvidence|GetServiceStoryPreservesMissingSupportCorrelation|GetRepositoryStorySurfacesTargetLinkedSupportEvidence|BuildStoryTargetSupport|BuildServiceStoryTargetSupportSQL|BuildRepositoryStoryTargetSupportSQL|ContentReaderServiceStoryTargetSupportReportsSourceOnlySupportFacts)' -count=1
cd go && go test ./internal/mcp -run 'TestDispatchTool(ServiceStoryPreservesTargetSupportReadback|RepoStoryPreservesTargetSupportReadback)' -count=1
```

Repository story uses the same repository deployment-evidence read path as
repository context and service story. When repository-scoped deployment evidence
exists, repository story may populate deployment overview evidence counts,
tool families, environments, relationship types, and delivery paths even when a
materialized workload node is not available. In that case
`deployment_surface_unknown` must not be emitted, but `workload_surface_unknown`
can remain until workload materialization catches up.

Repository and service story responses also include `ci_cd_evidence` when a
repository scope is known. This block mirrors
`GET /api/v0/ci-cd/run-correlations` by keeping static workflow files,
provider run rows, and run-to-artifact/image bridges separate. Service stories
reuse the same block in the `code_to_runtime_trace` `ci_cd` segment, so missing
provider runs, ambiguous artifacts, and digest/image evidence use the same
reason classes across the CI/CD endpoint, repository story, service story, and
MCP transport.

```bash
go test ./internal/query -run 'Test(GetRepositoryStoryUsesReadModelDeploymentEvidence|BuildRepositoryStoryResponseSummarizesRepositoryOnlyDeploymentEvidence|BuildRepositoryStoryResponseDoesNotMarkDeploymentUnknownWhenWorkloadHasDeliveryEvidence)' -count=1 -timeout=60s
```

The broader read-path proof ran:

```bash
go test ./internal/query -run 'Test(GetRepository(Context|Story).*Deployment|QueryRepoDeploymentEvidence|QueryServiceDeploymentEvidence|BuildRepositoryStoryResponse.*Deployment|BuildServiceStoryResponse.*Deployment|GetServiceStory.*|GetWorkloadStory.*|BuildWorkloadStory.*)' -count=1 -timeout=120s
go test ./cmd/eshu-local-api ./internal/query ./internal/mcp -count=1 -timeout=180s
```

The proof backend is the query package in-memory `ContentStore`/`GraphQuery`
harness, exercising the same
NornicDB-compatible `GraphQuery` boundary and the content read model before
graph fallback. No reducer queue, graph write, or worker row is involved; the
terminal row count is one deployment evidence artifact read for the repository.

`support_overview.spec_count` uses the same bounded API-surface evidence as
`api_surface.spec_count`. When graph-backed API evidence has spec paths but no
precomputed scalar count, story synthesis derives the count from those paths
instead of reporting zero in support overview or in the human narrative string.

```bash
cd go && go test ./internal/query -run 'Test(GetServiceStoryReadbackAlignsSupportOverviewSpecCountWithAPISurface|ServiceStorySupportOverviewUsesAPISurfaceSpecPathCount|BuildServiceStoryResponseNormalizesAPISurfaceOnce)' -count=1 -race
cd go && go test ./internal/query ./internal/mcp -count=1
cd go && go test ./internal/mcp -run TestDispatchToolServiceStoryPreservesSpecCountConsistency -count=1
```

Service story `code_to_runtime_trace.image_package` attaches supply-chain
evidence only when a target deployment image reference resolves to an exact
container image identity and an admissible SBOM attachment. Ambiguous tags,
stale identity rows, missing image identities, and unattached SBOM rows stay
fail-closed as `missing_evidence` reasons so aggregate supply-chain evidence is
not promoted into a target service story by accident. When one target image has
valid identity and SBOM evidence but another target image is missing evidence,
the valid evidence remains in the trace and the missing reason stays explicit.
Identity and SBOM read-model pages probe one row past the public cap and treat
over-limit pages as ambiguous rather than admitting a partial page.
Deployment config evidence such as Helm values may supply a candidate image
reference through a generic matched value. The story accepts tagged or digested
container image refs, and it can also carry registry-qualified image repository
values from Helm config as candidates. Config paths, local build contexts, and
repository aliases remain non-image evidence. Candidate image references can
move the missing hop from `deployment_image_reference_missing` to a specific
candidate missing reason, but repository-only candidates do not create tag,
digest, SBOM, or vulnerability impact truth by themselves.

`image_package.missing_evidence_details[]` gives operators the bounded reason
for each candidate without inventing image identity. Repository-only values use
`deployment_image_reference_repo_only` and ask for a tag or digest. Tagged or
digested candidates whose normalized OCI repository id is absent from configured
OCI registry scope/work-item evidence use `oci_registry_target_outside_scope`
and name the `candidate_repository_id` to configure. Configured but failed
collector targets use `oci_registry_target_unreadable` with the bounded
`failure_class`; pending or claimed targets use
`oci_registry_target_collection_pending`; targets that scanned but still lack a
canonical identity use `container_image_identity_scanned_missing`. SBOM gaps
remain separate attachment reasons such as `sbom_attachment_missing`.

```bash
cd go && go test ./internal/query -run 'TestServiceStorySupplyChainEvidence(AttachesExactImageAndSBOM|ReportsRepoOnlyHelmValuesImageRef|ExplainsRepoOnlyImageCandidate|ExplainsOCIRegistryTargetOutsideScope|BoundsImageRefLookups)|TestExplainContainerImageCandidateQueryUsesBoundedOCIScopeReadModel|TestContainerImageIdentityQueryUsesActiveFactReadModel' -count=1
cd go && go test ./internal/mcp -run TestDispatchToolServiceStoryPreservesSupplyChainTrace -count=1
cd .. && scripts/test-verify-remote-e2e-target-story.sh
```

Service story derives `support_overview.spec_count` from the same bounded
`api_surface` aggregate and `spec_paths` evidence used by
`api_surface.spec_count`, so API and MCP readbacks do not report different
OpenAPI spec counts in the same service dossier.

```bash
cd go && go test ./internal/query -run 'TestServiceStoryDossierUsesAggregateAPICountsAndSpecPaths|TestGetServiceStorySpecCountsAgreeAcrossAPISurfaceAndSupportOverview' -count=1
cd go && go test ./internal/mcp -run TestDispatchToolServiceStorySpecCountsMatchQueryReadback -count=1
```

## Story read cost (#7126)

Moved. See [Story read cost](story-read-cost.md#story-read-cost-7126) for the
bounded-read contracts, budgets, and measurements.

## Investigation packets

The service-investigation route accepts optional
`environment`, `intent`, and `question`.

It returns an investigation packet rather than a polished story: repositories
considered, repositories with evidence, evidence families found, coverage
summary, findings, and recommended next calls. Use it when the caller should
not need to know which deployment, GitOps, Terraform, workflow, support, or
documentation repositories to inspect first.
