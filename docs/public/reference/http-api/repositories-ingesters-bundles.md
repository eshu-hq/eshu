# HTTP Repository, Image, Ingester, And Bundle Routes

Use these routes for repository catalog navigation, repository coverage and
freshness, declared manifest dependencies, workload selection, context/story
evidence budgets, container image inventory, ingester status, and package
bundle search. OpenAPI remains canonical for complete schemas.

## Repository Routes

| Route | Purpose |
| --- | --- |
| `GET /api/v0/catalog` | Offset-paginated repositories, workloads, and services catalog (see [Catalog and workload selection](#catalog-and-workload-selection)). |
| `GET /api/v0/repositories` | Paged indexed repository list (`limit`, `offset`, `name`, `org`, `include_stubs`, `projection`). |
| `GET /api/v0/repositories/by-language` | Repositories matching a language (`limit >= 1`, `400` for `limit=0`; `GET /api/v0/repositories/by-language/count` returns counts and `last_indexed_at` only). Language aliases: `typescript`/`ts` -> `typescript,tsx`; `javascript`/`js` -> `javascript,jsx`; `terraform` -> `terraform,hcl,tfvars`. |
| `GET /api/v0/repositories/language-inventory` | Aggregate repository and file counts per indexed language bucket (`limit`, `offset`). |
| `GET /api/v0/repositories/{repo_id}/context` | Canonical repository context (`evidence_detail`: `full` HTTP default, `handles` MCP default; `400 invalid_argument` otherwise). |
| `GET /api/v0/repositories/{repo_id}/story` | Narrative repository story with `coverage_summary` and `deployed_infrastructure`. |
| `GET /api/v0/repositories/{repo_id}/stats` | Bounded content-store file/entity/language/type counts (2s route budget). |
| `GET /api/v0/repositories/{repo_id}/tree` | Keyset-paged directory layout (`limit` default `200`, max `1000`, `path`, `recursive`, `language`, `ref`, `cursor`; 50,000-file subtree cap; `409` on unindexed `ref`). |
| `GET /api/v0/repositories/{repo_id}/content` | Indexed single file bytes (`path` required; `encoding=utf-8` or `base64`; `size`, `truncated`, `ref`, `language`; `409` on unindexed `ref`; `404` missing path/repo; redacted). |
| `GET /api/v0/repositories/{repo_id}/branches` | Combined keyset-paged branches and tags (`limit` `1..500`, default `100`, v2 opaque `cursor`, `400 invalid cursor` on malformed/v1/cross-repo; peeled `head_sha` for annotated tags; legacy fallback omits names). |
| `GET /api/v0/repositories/{repo_id}/coverage` | Durable repository coverage rows. |
| `GET /api/v0/repositories/{repo_id}/deployed-infrastructure` | Repository-to-infrastructure trace plus up to 25 grant-filtered `live_kubernetes` objects (`status`: `attached`, `no_binding`, `not_granted`, `unavailable`, `read_failed`; `live_kubernetes_read_failed` in `partial_reasons`). |
| `GET /api/v0/repositories/{repo_id}/freshness` | Commit receipt and build completeness (`expected_commit` optional). |
| `GET /api/v0/repositories/{repo_id}/working-context` | Bounded working context always `<10,240` bytes (`?environment=`), exact `reverse_dependents_count`, `risk_tier` (`low`/`medium`/`high`/`critical`), and `budget` block. |

- **Selectors and scoped tokens:** `{repo_id}` accepts canonical ID, name, slug,
  or indexed path. Single-repository `{repo_id}` reads and `GET /api/v0/repositories`
  support scoped tokens (out-of-grant `{repo_id}` returns `404`). `by-language`
  and `language-inventory` remain outside the scoped-token allowlist. Treat
  `id` as canonical identity, `repo_slug`/`remote_url` as remote identity, and
  `local_path` as server-local metadata (use `repo_access` for client checkouts).
- **List filters and fields (`GET /api/v0/repositories`):** optional `name`
  (case-insensitive substring, <=200 chars, `400` over), `org` (owner prefix on
  `repo_slug` or `remote_url`, <=200 chars, `400` on invalid delimiters),
  `include_stubs` (default `false`; invalid bool = `400`), `projection` (`full`
  default or `compact` returning `id`, `name`, `repo_slug`, `index_state` only;
  `limit=500` fits byte budget in `compact`; invalid = `400`). Full rows add:
  - `group_key`, `group_source` (`dependency_cluster` for cohesive `<=12`-repo
    `DEPENDS_ON` connected components using hub name, `repository_dependency_flag`,
    `repo_slug_namespace`, `remote_url_owner`, or `missing_evidence`),
    `group_truth`, `group_kind`, `group_reason`. The `DEPENDS_ON` edge pre-pass
    uses a 50,000-edge cap (`50001` sentinel) and degrades with
    `dependency_marker_evidence_incomplete` in `partial_reasons` (never sets
    `truncated`).
  - `role` (`service`, `iac`, `library`, `repository`), `workload_count`,
    `platforms`, `infra_families` (degrades with
    `repository_role_summary_incomplete`).
  - `index_state` (`indexed`, `stub`, `retiring`, `retired`) and `retirement`
    metadata; plus always-present `selection` block (`state`, `reason`,
    `state_since`, `last_listed_at`, `evaluated_at`, `live_selector_count`, plus
    `classification`/`successor_slug`/`successor_selected` when `reason=not_listed`).
- **Context and story bounds/degradation:** graph-read failures map to `503` /
  `504`. Story narrative rows cap at 500 (`story_rows_truncated`); semantic/file
  reads cap at 5,000 (`repository_semantic_read_truncated_at_5000` /
  `repository_context_file_read_truncated_at_5000` / `repository_context_file_read_degraded`).
  Failed content-file summary on context falls back to graph counts with
  `repository_context_content_coverage_degraded` (`499` on client cancel).
  Auxiliary graph panels degrade with `partial_reasons` / `limitations`:
  `infrastructure_read_degraded`, `infrastructure_truncated` (5,000-row cap),
  `entry_points_read_degraded`, `relationships_read_degraded`,
  `relationship_overview_read_degraded`,
  `deployable_unit_relationships_read_degraded`, `consumers_read_degraded`,
  `api_surface_read_degraded`, `languages_read_degraded`,
  `runtime_declarations_read_degraded`, `runtime_declarations_truncated`,
  `manifest_dependencies_read_degraded`, `manifest_dependencies_truncated`,
  `source_tool_breakdown_read_degraded`, `deployment_artifacts_read_degraded`,
  `deployment_artifacts_candidates_budget_reached`, and
  `deployment_artifacts_related_file_list_truncated_at_5000`.
- **Freshness (`.../freshness`):** returns `verdict` (`current`, `building`,
  `behind`, `unobserved`, `not_selected`, `unknown`), `observed_commit`,
  `generation`, `stages`, `outstanding_by_stage`, `shared_enrichment`,
  `unobserved_push`, and `selection`. `expected_commit` mismatch forces `behind`.
  `not_selected` outranks all but `unknown` once every live selector (younger
  than `ESHU_REPO_SELECTION_LIVENESS_WINDOW`) confirms non-selection for two
  cycles spanning 5 minutes with no newer generation.

## Repository stats and story coverage

`GET /api/v0/repositories/{repo_id}/stats` and `.../story` share the bounded
content-store coverage read model (`source_backend=content_store`,
`query_shape=content_store_repository_coverage`, `whole_graph_traversal=false`).
Stats resolves `{repo_id}`, verifies `Repository{id}` in the graph when present,
and reads counts within a 2s route budget (`504` on selector/identity timeout).
If content coverage is unavailable or times out, stats returns `file_count: null`,
`entity_count: null`, `query_shape=repository_identity_only`,
`source_backend=unavailable`, and `coverage.missing_evidence` (for example
`content_store_coverage_timeout` or `content_store_coverage_error`).
`coverage.last_error` / `coverage_summary.last_error` use the closed fixed set:
`content store coverage exceeded 2s route timeout`,
`content store coverage read failed`, `content store not configured`, or
`content store coverage unavailable`. A reader fence on coverage answers
retryable `503` with `Retry-After` (beating the 2s route timeout); a client
cancel answers `499`. Both stats and `GET /api/v0/repositories` carry
`result_limits` and `partial_reasons` (`repository_inventory_truncated`,
`repository_group_evidence_missing`, `dependency_marker_evidence_incomplete`).

## Container image, ingester, and bundle routes

### Container image inventory and tag history

- **`GET /api/v0/images`:** lists `(:ContainerImage)` nodes ordered by
  `digest, uid`. Optional exact filters: `digest`, `repository_id` (OCI repo
  identity `oci-registry://host/path`), `tag`; `limit` `1..200` (default `50`),
  `offset` (`next_cursor.offset`). Projects `id`, `digest`, `repository_id`,
  `registry`, `repository`, `name`, `tag`, `media_type`, `artifact_type`,
  `config_digest`, `size_bytes`, `source_system` (no workload edges; use
  `/api/v0/supply-chain/container-images/identities` for source bridges).
  Telemetry: `query.container_image_list`,
  `eshu_dp_query_image_list_duration_seconds`,
  `eshu_dp_query_image_list_errors_total`.
- **`GET /api/v0/images/tag-history`:** bounded per-tag digest mutation history
  for `image_ref`. For scoped tokens (`grant_filtered: true`), keeps rows whose
  `resolved_digest` links via `BUILT_FROM` to a granted repository
  (`previous_digest` omitted unless also granted; `mutated` preserved), refilling
  in 200-row chunks up to an 800-row scan cap (may return `count: 0`,
  `truncated: true`). `next_cursor` is AEAD-sealed with `ESHU_AUTH_SECRET_ENC_KEY`
  or `ESHU_AUTH_SECRET_ENC_KEY_FILE` and bound to `(image_ref, grants,
  first_observed_at, uid)`; tampered/foreign/grant-changed cursors return `400`,
  missing DEK omits `next_cursor` and rejects `cursor` with `503 capability_degraded`.
  Scoped callers passing nonzero `offset` receive `400`.

### Ingester status routes

Canonical `GET /api/v0/status/ingesters` and
`GET /api/v0/status/ingesters/{ingester}` (legacy aliases `GET /api/v0/ingesters`
and `GET /api/v0/ingesters/{ingester}`; MCP `list_ingesters` /
`get_ingester_status`; default `repository` at
`GET /api/v0/status/ingesters/repository`) read status snapshots without Terraform-state evidence
and return identity, status, active run ID, attempt/success/retry times,
progress counts, failure counts, and last error. There is no per-ingester POST
scan route; use `POST /api/v0/admin/reindex`.

### Bundle Search

`POST /api/v0/code/bundles` searches pre-indexed `:Package` registry catalog
identities (no file upload or `.eshu` archive import). Requires non-whitespace
`query` or `ecosystem` (`400` otherwise); optional `unique_only`, `limit`
(default `50`, max `200`). Ordered by `ecosystem, name, package_id`; returns
`package_id`, `name`, `ecosystem`, `registry`, `namespace`, `purl`,
`version_count`, `truncated`. Scoped tokens see `visibility=public` packages
only (empty grant = empty `200` without graph read); all-scope callers follow
`ESHU_GOVERNANCE_MODE` rules in
[HTTP API](../http-api.md#all-scope-credentials-on-grant-filtered-routes).

## Declared manifest dependencies

`GET /api/v0/repository/manifest-dependencies` lists declared manifest
dependencies from active git content-entity facts (same delta-overlay snapshot
as reducer pair-probe; backs the bounded `manifest_dependencies` section on
repository context). Required `repository_id`; optional `limit` (`1..200`,
default `50`), `include_dev_dependencies` (default `false`), and paired keyset
cursor `after_observed_at` + `after_fact_id` (ordered by `(observed_at, fact_id)`).
Rows carry `package_name`, `declared_range`, `manifest_file`, `ecosystem`,
`package_manager`, `section`, `scope` (`runtime`, `dev`, `test`), `fact_id`.
Unknown scope returns empty with `scope_found: false` (`unavailable`); out-of-grant
or grantless callers receive an empty page without a store read; a refused delta
base answers `503`.

## Catalog and workload selection

- **`GET /api/v0/catalog`:** offset-paginated `repositories`, `workloads`, and
  `services` (`limit` default `2000`, max `5000`; `offset` default `0`, max
  `10000`; per-workload `environments` capped at 50 with `environments_truncated`).
  `truncated` signals any paged collection; `workloads_truncated` narrows to
  workloads/services. Degraded `DEPENDS_ON` marker reads (50,000-edge cap) set
  `limitations: ["dependency_marker_evidence_incomplete"]` without setting
  `truncated`. Scoped callers see granted rows only and `same_name_siblings`
  counts only granted `SAME_NAME` siblings.
- **`POST /api/v0/entities/resolve`:** graph-authoritative exact workload name
  resolution (`type=workload`, optional `repo_id`, `limit`), checking `repo_id`
  and `Repository-[:DEFINES]->Workload` under caller grants before `limit`
  (returns `entities`, `count`, `limit`, `truncated`; `matches` removed). Do not
  auto-select when `truncated=true`.
- **`GET /api/v0/services/{service_name}/context`:** tries exact workload name
  (bounded 51-row granted candidate read; returns lowest ID on ties, or `409`
  asking for a workload ID when >50 granted workloads share the name), then
  exact workload ID, then repository read model.

## Context evidence budget

Response shaping applied after reads on
`GET /api/v0/workloads/{workload_id}/context`,
`GET /api/v0/services/{service_name}/context`,
`GET /api/v0/repositories/{repo_id}/context`, service/repository stories, and
`POST /api/v0/impact/trace-deployment-chain` to stay within MCP byte budgets:

- **50-row caps:** `api_surface.endpoints`, `deployment_evidence` lists
  (`artifacts`, `delivery_paths`, `delivery_workflows`, `shared_config_paths`,
  with pre-cut counts in `deployment_evidence.raw_limits`), `infrastructure`
  (read stops at 5,000 -> `infrastructure_truncated`, shipped list caps at 50 ->
  `infrastructure_rows_truncated`), `entrypoint_candidates`, `network_paths`,
  `api_surface` string lists (`hostnames`, `docs_routes`, `spec_paths`,
  `spec_versions`, `api_versions` -> `api_surface.lists_truncated`), and
  `documentation_overview.api_spec_paths`. Each cut adds its `<family>_truncated`
  reason to `partial_reasons` and sets `result_limits.truncated`.
- **Downstream read bound and drill-down paging:** `downstream_read_limit`
  (default `25`, max `100`, `400` on invalid) controls `dependents`,
  `consumer_repositories`, and `provisioning_source_chains` reads (reported in
  `result_limits.downstream_read_limit` / `downstream_render_limit` and
  `coverage_summary.reason`). Page full ordered endpoints via
  `GET /api/v0/services/{service_name}/api-surface/endpoints` (MCP
  `list_service_api_endpoints`; `limit` default `50`, max `100`, `offset`,
  ordered by `path, endpoint_id`, exact `endpoint_count`, empty = `200`,
  ambiguous = `409`) and full downstream consumers via
  `GET /api/v0/services/{service_name}/downstream-consumers` (MCP
  `list_service_downstream_consumers`; `limit` default `50`, max `100`, paired
  `after_repository`/`after_repo_id` cursor, `400` on missing half,
  `lower_bound: true`, empty = `200`).
- **`evidence_detail` (`full` HTTP default, `handles` MCP default; `400 invalid_argument` otherwise):**
  - On workload/service context and story, `handles` projects
    `deployment_evidence.artifacts` to `{id, relationship_type, resolved_id}`
    and `api_surface.endpoints` to `{id, path, methods}`, drops
    `evidence_index` and uncapped content-built lists (`deployment_artifacts`,
    `shared_config_paths`, `delivery_paths`, `delivery_family_paths`,
    `delivery_family_story`, `delivery_workflows`, `topology_story`,
    `relationship_overview`), sets `evidence_detail_drilldown`, and records each
    reduced family's pre-cap count in `truth.omissions` (`handles` or `omitted`).
  - On `GET /api/v0/repositories/{repo_id}/context`, `handles` projects
    `relationships`, `relationship_overview.relationships`, `consumers`,
    `api_surface.endpoints`, `deployment_evidence.artifacts`,
    `deployment_artifacts`, `infrastructure_overview.deployment_artifacts`,
    `entry_points`, and `infrastructure` to identity rows, drops repeated
    partitions/`evidence_index`, and runs after grant filtering.
- **Omission total accuracy and MCP fallback:** only
  `code_to_runtime_trace.service_identity.evidence` (count `1`) and graph-backed
  `api_surface.endpoints` (`api_surface.truth_basis == "graph"`) are proven
  exact totals; all other `truth.omissions` totals may be lower bounds when
  deployment-artifact bounds (`artifacts_truncated`, `candidates_budget_reached`,
  `*_file_list_truncated_at_5000`), downstream bounds (`dependents_truncated`,
  `consumer_repositories_truncated`, `provisioning_source_chains_truncated`),
  unflagged 50-row reads (`cloud_resources`, runtime instances, 50-file
  framework routes), `uncorrelated_cloud_resources_truncated`, or
  `image_refs_truncated` fire. Under MCP `dual` shape, oversized `handles`
  dossiers fall back to a single resource copy
  (`eshu_dp_mcp_response_resource_fallback_total`), or return
  `mcp_response_over_budget` above the 64 KiB default (narrow with `fields`).
