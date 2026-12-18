# reverse (`go/internal/query/impact/reverse`)

Shared reverse-provenance and DNS resolution helpers backing both `investigate_resource` (`POST /api/v0/impact/resource-investigation`) and `trace_resource_to_code` (`POST /api/v0/impact/trace-resource-to-code`).

## Responsibilities
- Resolve `trace_resource_to_code` start anchors (`ResolveTraceStartAnchor`) via bounded, indexed candidate lookup (`TraceAnchorResolveTimeout`), filtering scoped repository grants (including `ContainerImage` `BUILT_FROM`/`RUNS_IMAGE` ownership) before ambiguity detection so multiple visible matches fail closed with `409 Conflict` (`WriteTraceAmbiguousStartError`) and unmatched selectors return empty without traversal (#12461).
- Normalize FQDNs (`NormalizeDNSName`) and resolve `:DNSRecord` targets via indexed seeks on `uid`, `normalized_record_name`, and `record_name`.
- Traverse `(:DNSRecord)-[:ROUTES_TO|IN_ZONE]->(:CloudResource)` to hydrate `dns_metadata` and `dns_targets`, honoring scoped-token grants.
- Synthesize structured `provisioning_repo` (`APPLIED_AS` <- `MATCHES_STATE` / `TRACKS_STATE` / `owning_repo_id`), `build_repo` (`RUNS_IMAGE` -> `BUILT_FROM`), and `consuming_workloads` (`USES` <- `WorkloadInstance`) blocks, failing closed on ambiguity (`status: "ambiguous"`) and redacting cross-tenant repositories and workloads.
- `ApplyDerivedBuildRepos` (#12978) fills an `unresolved` `build_repo` from
  derived `DERIVED_OWNED_BY {match_basis: workflow_lambda_deploy_target}` rows
  with `status: "derived"`, `confidence: "derived"`, `resolution_path:
  "workflow_lambda_deploy_target"`, and workflow `evidence_refs`; more than one
  granted repository is `status: "ambiguous", confidence: "derived"` without a
  top-level `repo_id`. Exact or ambiguous container provenance is never
  replaced.
- Bound every DNS target and reverse provenance list at `ProvenanceFetchCeiling` (200) rows. A paged caller can serve rows only below that offset, so it must withhold any continuation that starts at or past it.
- `LoadCloudEvidence` / `LoadCloudConsumers` / `LoadDerivedBuilds` (#12978, `cloud_consumers.go`) read the verified incoming cloud consumers (`CloudConsumerRelTypes` allowlist) and derived workflow deploy-target build repositories for one `CloudResource` anchor rendered by the caller. A scoped caller's grant binds on `consumer.repo_id` / `repo.id` in `WHERE` before `LIMIT $limit` (grant arrays via `GraphParams`), with the Go grant check kept as defense in depth.
