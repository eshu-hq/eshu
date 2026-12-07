# reverse (`go/internal/query/impact/reverse`)

Shared reverse-provenance and DNS resolution helpers backing both `investigate_resource` (`POST /api/v0/impact/resource-investigation`) and `trace_resource_to_code` (`POST /api/v0/impact/trace-resource-to-code`).

## Responsibilities
- Normalize FQDNs (`NormalizeDNSName`) and resolve `:DNSRecord` targets via indexed seeks on `id`, `uid`, `normalized_record_name`, and `record_name`.
- Traverse `(:DNSRecord)-[:ROUTES_TO|IN_ZONE]->(:CloudResource)` to hydrate `dns_metadata` and `dns_targets`, honoring scoped-token grants.
- Synthesize structured `provisioning_repo` (`APPLIED_AS` <- `MATCHES_STATE` / `TRACKS_STATE` / `owning_repo_id`), `build_repo` (`RUNS_IMAGE` -> `BUILT_FROM`), and `consuming_workloads` (`USES` <- `WorkloadInstance`) blocks, failing closed on ambiguity (`status: "ambiguous"`) and redacting cross-tenant repositories and workloads.
