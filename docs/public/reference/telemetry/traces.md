# Telemetry Traces

Traces answer one question: where did time go for this request, scope, queue
item, collector claim, or graph write?

Start with metrics to find the changed service or phase, then open traces to
see the storage call, reducer domain, collector step, or graph write that spent
the time.

## Current Contract

The frozen span registry is in `go/internal/telemetry/contract.go`,
companion `contract_*.go` files, and `go/internal/telemetry/registry.go`.
Some graph and content read wrappers also emit literal dependency span names
such as `neo4j.query`, `neo4j.query.single`, and `postgres.query`.

Use `telemetry.SpanNames()` when you need the registered set. Check call sites
when a query handler uses a span constant that has not yet been added to the
registry.

| Family | Current spans |
| --- | --- |
| Collection and projection | `collector.observe`, `collector.stream`, `scope.assign`, `fact.emit`, `projector.run`, `reducer_intent.enqueue`, `canonical.projection`, `canonical.write`, `canonical.retract` |
| Config-artifact read model | `config_artifacts.derive` (#8155): one span per per-repository derive, a child of the caller's span. Registered by PR3b-2c-1, emitted by PR3b-2c-2 (the Write derive, trigger write only). |
| Reducer and materialization | `reducer.run`, `reducer.batch_claim`, `reducer.changed_since_link`, `reducer.status_summary.pass`, `generation_retention.relationship_sweep`, `generation_retention.container_image_support_sweep` (#12152, with `generation_retention.container_image_support_batch` per-batch events), `supply_chain_impact.winners_resweep` (see [Supply-Chain Impact Winners Resweep](supply-chain-impact-winners.md)), `reducer.eshu_search_index_write`, `reducer.drift_evidence_load`, `reducer.aws_runtime_drift_evidence_load`, `reducer.cross_repo_resolution`, `reducer.sql_relationship_materialization`, `reducer.inheritance_materialization`, `reducer.s3_external_principal_grant_materialization`, `iac_reachability.materialize`, `shared_acceptance.lookup`, `shared_acceptance.upsert` |
| MCP router | `mcp.router.find` and `mcp.router.call` (#8757): one span per `find_tool` or `call_tool` request; a routed tool's dispatch runs inside `mcp.router.call`. See [MCP Router Telemetry](mcp-router.md). |
| Query handlers | `query.*` spans for relationship evidence, documentation, IaC, code investigation, entity map, package registry, CI/CD, image identity, SBOM, declared runtime versions (`query.runtime_declarations`), deployment configuration inventory (`query.deployment_config`), supply-chain reads, and the query read-cache middleware (`query.read_cache`, #12490, carrying `eshu.read_cache.family` and `eshu.read_cache.outcome`) |
| Source collectors and webhooks | `tfstate.*`, `webhook.handle`, `webhook.store`, `oci_registry.*`, `vulnerability_intelligence.*`, `security_alert.*`, `ci_cd_run.*`, `pagerduty.*`, `jira.*`, `package_registry.*`, `scanner_worker.*`, and `aws.*` |
| Storage dependencies | `postgres.exec`, `postgres.query`, `neo4j.execute`; read wrappers can also emit `neo4j.query` and `neo4j.query.single` |
| AWS carry-forward | `collector.aws_carry_forward` (#12471): one span per AWS component-extension claim that has a transiently failed service or a cut Inspector2 posture read (#12540), covering the predecessor reads and the rebinding of matched rows into the new generation. Attributes are `scope_id`, `generation_id`, `slice_count` (slices plus cuts), `posture_cut_count`, and `carried_fact_count`; a failed read sets error status. The in-transaction source check runs later, inside the ingestion commit. |
| Image OCR | `ocr.extract` (#9728): one image extraction through preflight, the engine, and redaction, with `status`, `ocr.region_count`, `ocr.redacted_region_count`, and `ocr.source_bytes`. Its child `ocr.recognize` covers one sandboxed tesseract subprocess, with `outcome`, `ocr.format`, `ocr.pixels`, `ocr.process_started`, `ocr.peak_rss_bytes`, `ocr.stdout_bytes`, `ocr.stderr_bytes`, and `ocr.region_count`. Neither span carries OCR text. |
| Owned-package planner read | `owned_package_targets.read` (#9422): one span per hash-slot read, with a `postgres.query` child. Attributes and the `owned_package_targets.window` event carry `total_targets`, `slot_count`, `slot`, `slot_size`, `rows_read`, `selected`, and `truncated`; the event adds the per-ecosystem selected counts. See [Derived Target Rotation](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/run-an-extracted-collector.md#derived-target-rotation). |
| Stored advisory package names | `stored_advisory_names.read` (#9777): one span per read that returns the `(ecosystem, package_name, package_id)` rows Eshu stores for a list of OSV advisory ids from active generations, with a `postgres.query` child per chunk of 500 ids. Attributes carry counts only: `stored_advisory_names.ids_requested`, `.chunks`, `.ids_resolved`, and `.packages`. A failed chunk marks the span as an error and returns no partial result. |
| Owned-package name resolver | `owned_package_targets.resolve` (#9777): one span per resolve call that maps OSV package names onto the owned dependency inventory, with a `postgres.query` child per statement. Attributes carry counts only: `owned_package_resolver.lookups`, `.ecosystems`, `.folded_names`, `.statements`, `.rows_read`, `.targets`, and `.partial` (bare swift names, which have no repository to compare, so their match may be incomplete). Package names never appear on the span or on an error it records. |

Legacy names such as `eshu.http.*`, `eshu.mcp.*`, `eshu.query.*`,
`eshu.index.*`, `eshu.fact_*`, `eshu.resolution.*`, `eshu.graph.*`, and
`eshu.content.*` are not part of the current Go trace contract.

The instrumentation scope name for all data-plane binaries is
`eshu/go/data-plane` (`telemetry.DefaultSignalName` in
`go/internal/telemetry/contract.go`).  The API binary previously reported
`eshu-api` as its scope name; operators with saved Tempo/Honeycomb trace
queries filtering by scope `eshu-api` should update the filter to
`eshu/go/data-plane`.

## How To Read The Tree

| Area | What to inspect |
| --- | --- |
| Collector | `collector.observe`, `collector.stream`, `scope.assign`, and `fact.emit` with child Postgres spans. |
| Projector | `projector.run`, `reducer_intent.enqueue`, `canonical.projection`, and `canonical.write`. |
| Reducer | `reducer.run`, domain-specific reducer spans, `reducer.eshu_search_index_write` for persisted search-index maintenance, shared acceptance spans, and nested `canonical.write`. |
| Read path | Query-specific spans with child `postgres.query`, `neo4j.query`, or `neo4j.query.single`; semantic search also has persisted-index and vector-ready child spans. |
| Webhook | `webhook.handle`, `webhook.store`, and child `postgres.exec` spans. The listener and, since #9815, the intake host emit them (`webhook.store` on all five intake routes); provider signature checks and payload normalization run in the satellite, which emits logs only. Both spans carry only `provider`, `event_kind`, `decision`, `outcome`, `reason`, and `status`; a failed write sets status Error with a fixed description and no raw error. |
| AWS collector | `aws.collector.claim.process`, `aws.credentials.assume_role`, `aws.service.scan`, and `aws.service.pagination.page`. |
| Terraform-state collector | `tfstate.collector.claim.process`, `tfstate.discovery.resolve`, `tfstate.source.open`, `tfstate.parser.stream`, and `tfstate.fact.emit_batch`. |
| Vulnerability intelligence collector | `vulnerability_intelligence.observe` and `vulnerability_intelligence.fetch`. |
| Security alert collector | `security_alert.observe` and `security_alert.fetch`. `observe` carries `eshu.security_alert.target_scope`; after a truncated org read it also carries the fan-out counts `eshu.security_alert.org_fanout.repositories`, `.requested`, `.incomplete`, `.rate_limited`, and `.stopped`, plus the cursor positions `.start_offset` and `.next_offset` and the lap flag `.lapped` (#8946), and each per-repository fan-out read gets its own `fetch` span. An `org` target claim also carries `eshu.security_alert.org_read_truncated` (whether the org stream stopped at `max_pages`), which is the flag stored in the org read state (#8943), and the shard counts `eshu.security_alert.shard.count` and `.shard.repositories` plus the flag `eshu.security_alert.retirement` (#9019). |
| CI/CD run collector | `ci_cd_run.observe` and `ci_cd_run.fetch`. |
| PagerDuty collector | `pagerduty.observe` and `pagerduty.fetch`. |
| Jira collector | `jira.observe` and `jira.fetch`; fetch spans carry bounded page, emitted-fact, rejected-link, unsupported-provider, and Retry-After counters. |
| Scanner worker | `scanner_worker.claim.process`, `scanner_worker.analyze`, and `scanner_worker.fact.emit_batch`. |

For a slow status read, inspect `postgres.status_snapshot`: `phase` names where
a failed read stopped, and `jit=off` confirms the transaction ran with
PostgreSQL JIT disabled (#7009). Its children time each status statement.
When the `active_work_summary` sample of
`eshu_dp_status_snapshot_read_duration_seconds` is slow, the same span's
`status.active_work.summary_mode` attribute (`grouped` or `detail`) says which
branch the summary gate took, and `status.active_work.summary_estimate` is the
`pg_stats` live-share estimate it compared with the 0.45 threshold. A `grouped`
mode with a high true live share means the table statistics lag the table
(#7009).
With the stored-summary reader on, `status.active_work.source` (`model`, `live`,
`live_fallback`, or, on the runtime `/metrics` scrape, `last_row` or `zero`), `status.active_work.as_of_age_seconds`, and on a fallback
`status.active_work.fallback_reason` say which path answered the active-work
part of the read (`status.terraform_state.*` does the same for the
Terraform-state section and `status.coordinator.*` for the coordinator section); `status.active_work.as_of_age_signed_seconds` is the row's age
before the clamp at zero, negative when the reader's clock runs behind the
writer's.

The reducer's status summary writer pass span `reducer.status_summary.pass`
carries the first model's `eshu.status_summary.model_key`, `outcome`, `as_of`,
`pass_ms` and `row_count`, and one `status_summary.model` event per model
(`model_key`, `outcome`, `as_of`, `pass_ms`, `compute_ms`, `row_count`), so a
slow `terraform_state` transaction can be told from the active-work one. The span
is an Error with one exception event per failed model when any model failed.

The supply-chain impact winners maintainer span `supply_chain_impact.winners_resweep`
records one `supply_chain_impact.winners_tick_phase` event per executed phase
of every keyed tick — both single-flight (`K=1`) and sharded (`K=16`, which
also sets `shard_id` and `shard_count` on the span) (#9975). Each event carries
only closed, low-cardinality attributes: `phase` (`claim`, `collapse`,
`consume`, `build_idents`, `build_active_facts`, `apply`, `sweep_start`,
`stamp`, or `commit`), `duration_seconds` (`float64`), `outcome` (`ok` or
`error`), and `error_class` (`deadlock`, `serialization_failure`, or
`statement_timeout`) when a failed phase matches a classified database error.
Canonical keys, scopes, repositories, and CVEs never appear on these events.
See [Supply-Chain Impact Winners Resweep](supply-chain-impact-winners.md).

For a slow repository-context read, inspect the child `postgres.query` span with
`db.operation=repository_context_counts`. It covers the scope, platform, and
dependency count reads. This span reads several tables and has no
`db.sql.table` attribute. Repository and scope identifiers stay out of span
attributes.

Story and entity reads still load workload names. Their workload-name SQL uses
`db.operation=repository_workload_names` and `db.sql.table=fact_records`.
Stores that implement only the legacy summary port may still load workload
names. Their tracing depends on the store.

For a parallel code-topic read, `query.code_topic_partition` children identify
each bounded PostgreSQL probe. See [Code-topic probe traces](code-topic-probes.md)
for the parent, duration, and privacy contract.

### Failed and canceled query reads (#7626)

Query routes that end a failed read through `tracing.WriteServerFailure` or
`tracing.ServerFailureEnvelope` mark the request span in one of two ways. A
server fault sets the span status to Error with the route's fixed message as
the description (for example `content file read failed` or `repository
selector lookup failed`) and records the error as an `exception` event, which
holds the backend detail that the response body leaves out. A client that
canceled its request leaves the span status Unset and adds an
`eshu.request.client_canceled` event with no attributes, and the response
status is `499`. The `otelhttp` server span treats `499` as a client error, so
it is not counted as a server fault, and `http.response.status_code=499` shows
up on the HTTP server metrics. A read counts as canceled only when the error
is `context.Canceled` and the request's own context was canceled; a cancel
from inside the server still reads as a fault. The routes covered are the
selector lookups that answer through `selector.WriteLookupFailure`, the content
read and search routes, the repository list, catalog, language, and
`/api/v0/repositories/{repo_id}/*` routes (#7674), the service context,
investigation, and story routes, the `POST /api/v0/impact/*` routes, the IaC,
AWS runtime drift, and replatforming routes, the supply-chain query routes
and vulnerability suppression mutation, the package-registry and
secrets/IAM routes, and the CI/CD, codeowners, dependency, freshness,
incident, Kubernetes, metrics, observability coverage, service catalog,
Terraform drift, and work-item routes, the `POST /api/v0/code/*` routes
including `POST /api/v0/code/language-query`, the entity and workload routes,
the `/api/v0/admin/*` routes, the capability catalog, the identity admin,
provider-config, and local identity routes in
[Identity Route Failures](../http-api/identity-failures.md), the status,
evidence, and investigation packet routes in
[Status And Evidence Route Failures](../http-api/status-evidence-failures.md),
the auth and session routes in
[Auth and session route failures](../http-api/auth-session-failures.md),
the infra and inventory routes in
[Infra And Inventory Route Failures](../http-api/infra-and-inventory-failures.md),
the environment comparison and semantic search routes in
[Compare And Semantic Search Failures](../http-api/compare-and-semantic-search-failures.md),
and the semantic evidence and documentation routes in
[Semantic Evidence And Documentation Route Failures](../http-api/semantic-and-documentation-failures.md)
(#7674). The code-flow routes
answered a cancel with `408` before. On the code and entity routes and the
impact code-evidence reads, a `503` that reports a configuration or readiness
state marks the span the same way a fault does. On the status, evidence,
investigation packet, identity admin, provider-config, local identity, auth,
session, infra, inventory, semantic search, and documentation finding count and
inventory routes a configuration `503` is a plain write and does not mark the
span. The query guard tests catch a direct `500` write that skips the helper
behind this `499` when they can resolve the writer; the
[client-cancel rules](../http-api/selector-and-read-failures.md#client-cancels)
list what they cannot see (#7674).

Two operator effects follow. Eshu's own `eshu_dp_api_request_errors_total`
counts only `5xx`, so a canceled read on these routes leaves that counter and
shows up in `eshu_dp_api_request_duration_seconds` with `status_class="4xx"`;
an error-rate alert built on the counter sees fewer errors than before for the
same client behavior. And a proxy or load balancer that drops the upstream
connection on its own timeout cancels the request context, so a slow read cut
off by the proxy now reads as `499` with no span Error. Watch the `4xx` share
and `499` counts on these routes when a proxy timeout is suspected. On the `otelhttp`
server span, the Error description is replaced by the empty one `otelhttp`
sets for a 5xx. The Error status and the `exception` event remain.

Keep high-cardinality or sensitive values out of span attributes. Raw bucket
names, object keys, local paths, delivery IDs, commit SHAs, full state
locators, package versions, and cloud resource identifiers belong in controlled
evidence or safe hashed identifiers, not dashboard labels.

## Semantic Search

`query.semantic_search` is the request span. Persisted BM25 retrieval emits
`query.semantic_search.persisted_index` beneath it; event timestamps mark
`stats_complete`, `query_returned`, `first_row`, and `rows_complete` (with
bounded `candidate_count`). A failure emits `stage_error` with a fixed stage:
`stats`, `query`, `scan`, `decode`, or `iterate`. This span includes cursor drain
and document decoding. The raw SQL adapter does not emit a per-statement
`postgres.query` child for BM25, so inspect PostgreSQL separately for its plan.

When a vector-ready reader is configured, semantic and hybrid modes emit
`query.semantic_search.vector_ready` around the freshness probe, with
`search.vector_ready.outcome` set to `missing`, `present`, `not_signaled`, or `error`.
A configured reader returning no signal uses `not_signaled`, matching the fresh
no-op truth envelope. Keyword mode skips that probe. These child spans do not record query text,
repository or scope IDs, document IDs, user IDs, or vector identity.

### In-request hybrid re-rank (#7746)

`find_code`, `search_entity_content`, and `search_file_content` emit
`query.hybrid_rerank` as a child of the request span when the in-request hybrid
re-rank runs. The span covers row projection, the request-local index build,
and ranking. It carries `search.rerank.tool` (`find_code`,
`search_entity_content`, or `search_file_content`), `search.rerank.rows` (the
page row count, at most 200), and `search.rerank.applied` (`true` when the page
was reordered, `false` when it kept the lexical order). It is not emitted when
the ranker is disabled, the request has no single repository scope, or the page
has fewer than two rows. It records no query text, repository ID, or row
identity. A `hybrid` `rank_cursor` walk page (#7746) scores its whole 200-row
window, so there `search.rerank.rows` is the window size, and the request span
carries `search.rank_cursor.outcome`, `.reason`, `.position`, `.lane`, and
`.order` ([Relevance Walk Telemetry](rank-cursor.md)).

## Useful Attributes

The most useful attributes on current Go spans are:

- `scope_id`
- `scope_kind`
- `source_system`
- `generation_id`
- `collector_kind`
- `analyzer`
- `target_kind`
- `domain`
- `partition_key`
- `db.system`
- `db.operation`
- `eshu.store`

Webhook traces also use bounded attributes such as `provider`, `event_kind`,
`decision`, `status`, `outcome`, and `reason`.

Graph-read `neo4j.query` spans use `eshu.graph_read.outcome` (`success`, `slow`,
`recovered`, `deadline`, `caller_deadline`, `unavailable`, `canceled`, or
`error`), `eshu.graph_read.attempts` (1-2),
`eshu.graph_read.configured_deadline_ms`, and `eshu.graph_read.query_name` (a
bounded, low-cardinality caller-supplied route/handler identifier, defaulting
to `unnamed`). `caller_deadline` preserves the enclosing request's attribution
instead of counting it as a graph-policy deadline -- except for a shared
per-label-loop budget (e.g. `GET /api/v0/entities/{entity_id}/context`,
`POST /api/v0/infra/relationships`), which the reader classifies as `deadline`
because it IS the graph-read policy's own budget, just derived once in the
handler instead of once per read. `POST /api/v0/infra/relationships`'s own
request span also carries `eshu.entity_anchor_labels_tried`, and the infra
search, relationships, count and inventory spans carry
`eshu.infra_scope_dialect` plus, on the Neo4j scoped loop,
`eshu.entity_anchor_probes` and `eshu.entity_anchor_scoped_reads`. The infra
search span also carries `eshu.infra_search_path` (`fulltext` or `legacy`) and,
on the legacy path, `eshu.infra_search_fallback_reason` with the same values as
the `reason` label of `eshu_dp_infra_search_path_total` (#7245). These spans
deliberately omit Cypher text and raw driver errors. See
[Graph-read safety](graph-read-safety.md) for the matching API, MCP, metric,
and warning contract.

`GET /api/v0/entities/{entity_id}/context`'s request span carries
`eshu.entity_context.statements_tried`, the number of graph statements sent
before the request resolved or ended (0 when no graph reader is configured),
and, only when the request reached the answer decision (a graph row, a
content answer, or a true-miss 404), `eshu.entity_context.resolved_by`:
`anchor`, `fallback`, `content`, or `none`. It is the same closed set as `eshu_dp_entity_context_resolution_total`.
On Neo4j the request sends one statement, the schema-closed anchor (#7212), so
`statements_tried` is 0 or 1 and `resolved_by` is never `fallback`.
A request that ends in an error carries `statements_tried` and no
`resolved_by`. A request rejected before the graph read (400 for a missing
entity id, 404 for an empty scoped grant) carries neither attribute and is not
counted.

`POST /api/v0/code/language-query`'s request span (`query.language_query`)
carries, when a non-empty graph page reached content-metadata enrichment (even
if no row received metadata), `eshu.language_query.metadata_path` (`anchored` or `page_read`),
`eshu.language_query.metadata_rows_enriched` and
`eshu.language_query.metadata_rows_missing` (#7247). They are the same closed
path set and the same counts as `eshu_dp_language_query_metadata_rows_total`.
An `anchored` request issues one `postgres.query` span with
`db.operation=list_entity_metadata_by_ids` and no
`search_entities_by_language_and_type` span for the enrichment.

`POST /api/v0/iac/dead`'s request span (`query.dead_iac`) carries
`eshu.query.dead_iac.rejected_bound` when a request is refused at one of its
bounds (#12048, #12052): `request_body` (body over 1 MiB), `repo_scope` (more
than 10 repository selectors, with the count in
`eshu.query.dead_iac.repo_scope_count`), `file_limit` (a repository in scope
has more than 10,000 indexed files; the error is also recorded on the span), or
`content_budget` (the content fallback passed 128 MiB; the error is also
recorded on the span). A request that reached the content fallback carries
`eshu.query.dead_iac.content_bytes`, the IaC file content bytes it loaded (0
when rejected at `file_limit`). A request served from materialized reachability
rows carries neither.

Jira fetch traces use bounded integer attributes such as `jira.search_pages`,
`jira.changelog_pages`, `jira.remote_link_pages`, `jira.metadata_pages`,
`jira.issues_emitted`, `jira.changelog_events_emitted`,
`jira.remote_links_emitted`, `jira.remote_links_rejected`,
`jira.unsupported_provider_links`, `jira.metadata_objects_scanned`,
`jira.metadata_objects_emitted`, `jira.unsupported_metadata`,
`jira.permission_hidden_metadata`, `jira.stale_metadata`,
`jira.metadata_redactions`, `jira.partial_failures`, `jira.rate_limits`,
`jira.retry_after_seconds`, and `jira.stale_windows`. They must not carry site
IDs, issue keys, user identifiers, summaries, metadata names, custom-field IDs,
or URLs.

## Recipes

| Symptom | Start with | Then inspect |
| --- | --- | --- |
| Scope is slow to collect | `eshu_dp_collector_observe_duration_seconds` | `collector.observe`, `scope.assign`, `fact.emit`, child Postgres spans |
| Projector backlog is old | `eshu_dp_queue_depth`, `eshu_dp_queue_oldest_age_seconds` | `projector.run`, fact-load `postgres.query`, `canonical.write`, `neo4j.execute` |
| Reducer relationship work is slow | `eshu_dp_reducer_run_duration_seconds` and reducer queue age | `reducer.run`, relationship materialization spans, `canonical.write` |
| Winners keyed tick is slow | `eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds` | `supply_chain_impact.winners_resweep` and its `supply_chain_impact.winners_tick_phase` events (`phase`, `duration_seconds`, `outcome`, `error_class`) |
| Graph writes are slow | `eshu_dp_canonical_write_duration_seconds` | `canonical.write` and nested `neo4j.execute` |
| Read path is slow | API/MCP request latency or query handler span | `postgres.query`, `neo4j.query`, `neo4j.query.single`, caller shaping code |
| Code or content search is slow | API/MCP request latency and the query handler span | `query.hybrid_rerank` duration, `search.rerank.rows`, and `search.rerank.applied`; on a `rank_cursor` walk, `search.rank_cursor.outcome` |
| Semantic search is slow | API/MCP request latency and `query.semantic_search` | `query.semantic_search.persisted_index` stage events; `query.semantic_search.vector_ready` outcome for vector-backed modes; separate PostgreSQL plan inspection for BM25 |
| Webhook intake is rejected or slow | `eshu_dp_webhook_requests_total` and webhook duration metrics | `webhook.handle`, provider verification, normalization, `webhook.store`. On the intake host only `webhook.handle` and `webhook.store` exist (read `outcome` and `reason`); provider verification and normalization are in the satellite logs |

## Non-Claims

- There is no current universal `eshu.query.*` span family.
- Replay, admin, and recovery flows do not have a dedicated trace namespace
  unless code has added a specific span. A refinalize sets
  `eshu.recovery.delta_active_scopes` (the count of scopes re-projected through
  a delta generation, #7797) on the caller's request span.
- A trace ID follows one trace tree. Use `scope_id`, `generation_id`,
  `work_item_id`, `domain`, and `partition_key` to connect async work across
  services.
