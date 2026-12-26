# Telemetry Traces

Traces answer one question: where did time go for this request, scope, queue item, collector claim, or graph write? Start with metrics to find the changed service or phase, then open traces to locate the storage call, reducer domain, collector step, or graph write.

## Current Contract

The frozen span registry lives in `go/internal/telemetry/contract.go`, companion `contract_*.go` files, and `go/internal/telemetry/registry.go` (`telemetry.SpanNames()`). Graph/content wrappers also emit literal dependency spans (`neo4j.query`, `neo4j.query.single`, `postgres.query`). Legacy names (`eshu.http.*`, `eshu.mcp.*`, `eshu.query.*`, `eshu.index.*`, `eshu.fact_*`, `eshu.resolution.*`, `eshu.graph.*`, `eshu.content.*`) are retired. All data-plane binaries use instrumentation scope `eshu/go/data-plane` (`telemetry.DefaultSignalName`; update saved queries still filtering on `eshu-api`).

| Family | Current spans |
| --- | --- |
| Collection and projection | `collector.observe`, `collector.stream`, `scope.assign`, `fact.emit`, `projector.run`, `reducer_intent.enqueue`, `canonical.projection`, `canonical.write`, `canonical.retract` |
| Config-artifact read model | `config_artifacts.derive` (per-repository Write derive, child of caller span) |
| Reducer and materialization | `reducer.run`, `reducer.batch_claim`, `reducer.changed_since_link`, `reducer.status_summary.pass`, `generation_retention.relationship_sweep`, `generation_retention.container_image_support_sweep` (with `generation_retention.container_image_support_batch` events), `supply_chain_impact.winners_resweep` ([Supply-Chain Impact Winners Resweep](supply-chain-impact-supports.md#supply-chain-impact-winners-resweep)), `reducer.eshu_search_index_write`, `reducer.drift_evidence_load`, `reducer.aws_runtime_drift_evidence_load`, `reducer.cross_repo_resolution`, `reducer.sql_relationship_materialization`, `reducer.inheritance_materialization`, `reducer.s3_external_principal_grant_materialization`, `iac_reachability.materialize`, `shared_acceptance.lookup`, `shared_acceptance.upsert` |
| MCP router | `mcp.router.find`, `mcp.router.call` ([MCP Router](query-and-mcp-signals.md#mcp-router)) |
| Query handlers | `query.*` spans across relationship evidence, documentation, IaC, code investigation, entity map, package registry, CI/CD, image identity, SBOM, `query.runtime_declarations`, `query.deployment_config`, supply chain, and `query.read_cache` (`eshu.read_cache.family`, `eshu.read_cache.outcome`) |
| Source collectors and webhooks | `tfstate.*`, `webhook.handle`, `webhook.store`, `oci_registry.*`, `vulnerability_intelligence.*`, `security_alert.*`, `ci_cd_run.*`, `pagerduty.*`, `jira.*`, `package_registry.*`, `scanner_worker.*`, `aws.*` |
| Storage dependencies | `postgres.exec`, `postgres.query`, `neo4j.execute`, `neo4j.query`, `neo4j.query.single` |
| AWS carry-forward | `collector.aws_carry_forward` (`scope_id`, `generation_id`, `slice_count`, `posture_cut_count`, `carried_fact_count`; covers predecessor reads and rebinding for transiently failed services or cut Inspector2 posture reads) |
| Image OCR | `ocr.extract` (`status`, `ocr.region_count`, `ocr.redacted_region_count`, `ocr.source_bytes`) and child `ocr.recognize` (`outcome`, `ocr.format`, `ocr.pixels`, `ocr.process_started`, `ocr.peak_rss_bytes`, `ocr.stdout_bytes`, `ocr.stderr_bytes`, `ocr.region_count`; zero OCR text) |
| Owned-package planner & resolvers | `owned_package_targets.read` + `owned_package_targets.window` event (`total_targets`, `slot_count`, `slot`, `slot_size`, `rows_read`, `selected`, `truncated`, per-ecosystem counts; see [Derived Target Rotation](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/run-an-extracted-collector.md#derived-target-rotation)); `stored_advisory_names.read` (500-ID chunks: `stored_advisory_names.ids_requested`, `.chunks`, `.ids_resolved`, `.packages`); `owned_package_targets.resolve` (`owned_package_resolver.lookups`, `.ecosystems`, `.folded_names`, `.statements`, `.rows_read`, `.targets`, `.partial`; counts only) |

## How To Read The Tree

| Area | What to inspect |
| --- | --- |
| Collector | `collector.observe`, `collector.stream`, `scope.assign`, `fact.emit`, child Postgres spans |
| Projector | `projector.run`, `reducer_intent.enqueue`, `canonical.projection`, `canonical.write` |
| Reducer | `reducer.run`, domain spans, `reducer.eshu_search_index_write`, shared acceptance spans, nested `canonical.write` |
| Read path | Query spans with child `postgres.query`, `neo4j.query`, `neo4j.query.single`; semantic search adds `persisted_index` and `vector_ready` |
| Webhook | `webhook.handle`, `webhook.store` (listener and intake host on all five intake routes; attributes `provider`, `event_kind`, `decision`, `outcome`, `reason`, `status`), child `postgres.exec` |
| AWS & Terraform-state | `aws.collector.claim.process`, `aws.credentials.assume_role`, `aws.service.scan`, `aws.service.pagination.page`; `tfstate.collector.claim.process`, `tfstate.discovery.resolve`, `tfstate.source.open`, `tfstate.parser.stream`, `tfstate.fact.emit_batch` |
| Vulnerability, security alert, CI/CD, PagerDuty, Jira, scanner worker | `vulnerability_intelligence.observe`/`.fetch`; `security_alert.observe`/`.fetch` (`eshu.security_alert.target_scope`, `org_read_truncated`, `org_fanout.*`, `shard.*`, `retirement`); `ci_cd_run.observe`/`.fetch`; `pagerduty.observe`/`.fetch`; `jira.observe`/`.fetch`; `scanner_worker.claim.process`, `.analyze`, `.fact.emit_batch` |

- **Status snapshot & summary writer:** `postgres.status_snapshot` carries `phase`, `jit=off`, `status.active_work.summary_mode` (`grouped`|`detail`), `status.active_work.summary_estimate` (compared against 0.45), and with stored summaries enabled `status.<model>.source` (`model`, `live`, `live_fallback`, or scrape `last_row`/`zero`), `.as_of_age_seconds`, `.as_of_age_signed_seconds`, and `.fallback_reason` (for `active_work`, `terraform_state`, `coordinator`). `reducer.status_summary.pass` records `eshu.status_summary.model_key`, `outcome`, `as_of`, `pass_ms`, `row_count` plus per-model `status_summary.model` events (`compute_ms`).
- **Winners tick phases:** `supply_chain_impact.winners_resweep` (`K=1` and sharded `K=16` with `shard_id`, `shard_count`) adds per-phase `supply_chain_impact.winners_tick_phase` events (`phase`: `claim`, `collapse`, `consume`, `build_idents`, `build_active_facts`, `apply`, `sweep_start`, `stamp`, `commit`; `duration_seconds`; `outcome`=`ok`|`error`; `error_class`=`deadlock`|`serialization_failure`|`statement_timeout`).
- **Repository context & workloads:** `postgres.query` with `db.operation=repository_context_counts` (multi-table, no `db.sql.table`) and `db.operation=repository_workload_names` (`db.sql.table=fact_records`).
- **Parallel code-topic probes:** `query.code_topic_partition` children under `postgres.query`; see [Code-Topic Probes](#code-topic-probes).

### Failed and canceled query reads

Query routes ending through `tracing.WriteServerFailure` or `tracing.ServerFailureEnvelope` (covering selector lookups, content read/search, repository/service/impact/IaC/drift/replatforming, supply-chain, package-registry, secrets/IAM, CI/CD, codeowners, dependency, freshness, incident, Kubernetes, metrics, observability, service-catalog, work-item, `/api/v0/code/*`, entity/workload, `/api/v0/admin/*`, capability catalog, and routes in [Identity Route Failures](../http-api/dashboard-sessions.md#identity-route-failures), [Status And Evidence Route Failures](../http-api/selector-and-read-failures.md#status-and-evidence-route-failures), [Auth and session route failures](../http-api/dashboard-sessions.md#auth-and-session-route-failures), [Infra And Inventory Route Failures](../http-api/selector-and-read-failures.md#infra-and-inventory-route-failures), [Compare And Semantic Search Failures](../http-api/selector-and-read-failures.md#compare-and-semantic-search-failures), and [Semantic Evidence And Documentation Route Failures](../http-api/selector-and-read-failures.md#semantic-evidence-and-documentation-route-failures)) mark spans two ways:

- **Server fault:** sets span status Error with the route's fixed message and records an `exception` event holding backend detail omitted from the response body (on `otelhttp`, Error status and `exception` remain while the description is cleared for 5xx). Configuration `503` marks Error on code/entity/impact code-evidence reads, but is a plain write on status/evidence/identity/auth/infra/semantic-search/documentation routes.
- **Client cancel:** when the error is `context.Canceled` and the request context itself was canceled, leaves span status Unset, adds `eshu.request.client_canceled` (no attributes), and answers `499` (tracked as a `4xx` client cancellation rather than a `5xx` server error on `eshu-api`'s `eshu_api_requests_total` and `eshu_api_request_duration_seconds`, which replaced the retired in-tree `eshu_dp_api_request_*` metrics; see [client-cancel rules](../http-api/selector-and-read-failures.md#client-cancels)). Watch `4xx`/`499` rates when suspecting upstream proxy timeouts.

Keep high-cardinality or sensitive values (bucket names, object keys, paths, delivery IDs, commit SHAs, locators, package versions, raw cloud IDs) out of span attributes.

## Semantic Search And Hybrid Re-Rank

- **`query.semantic_search`:** persisted BM25 emits child `query.semantic_search.persisted_index` (events `stats_complete`, `query_returned`, `first_row`, `rows_complete` with `candidate_count`; `stage_error` with `stats`, `query`, `scan`, `decode`, or `iterate`; no per-statement `postgres.query` child). Semantic/hybrid modes with a vector reader emit `query.semantic_search.vector_ready` (`search.vector_ready.outcome`: `missing`, `present`, `not_signaled`, `error`; keyword skips it).
- **`query.hybrid_rerank`:** emitted by `find_code`, `search_entity_content`, and `search_file_content` when in-request hybrid re-rank runs (`search.rerank.tool`, `search.rerank.rows` <=200, `search.rerank.applied`; omitted when ranker disabled, not single-repo, or <2 rows). On `rank_cursor` walks, the request span also carries `search.rank_cursor.outcome`, `.reason`, `.position`, `.lane`, and `.order` ([Relevance Walk And Rank Cursor](query-and-mcp-signals.md#relevance-walk-and-rank-cursor)).

## Code-Topic Probes

The unscoped 16-term `investigate_code_topic` read can split its PostgreSQL candidate probe across four sessions sharing one snapshot, starting a `query.code_topic_partition` child span per executed partition under `postgres.query` (no term, SQL text, parameter, repo ID, host, DSN, credential, or raw error is recorded; overhead screened at ~8–9 µs / +0.072 ms local median):

| Attribute | Meaning |
| --- | --- |
| `code_topic.attempt`, `code_topic.partition` | Retry ordinal `0`–`1` (member-loss retry can produce up to 8 children) and partition ordinal `0`–`3`. |
| `code_topic.partition_rows`, `code_topic.partition_outcome` | Scanned probe rows and closed outcome (`ok`, `error`, `canceled`, `deadline`; cursor-close failure marks `error`). |
| `code_topic.scoped_one_term`, `code_topic.terms_materialized` | Set on single-statement paths: whether single-repo/one-term/no-language-filter (`true`/`false`), and whether the statement hid the term in a `MATERIALIZED` CTE (requires a 3-char ASCII alphanumeric run for trigram filtering). |
| `code_topic.execution_mode`, `code_topic.denial_reason` | `parallel_shared_snapshot`, `single_statement`, or `denied` (`snapshot_export_unqualified` -> permanent `503` + Error span; check `eshu_dp_postgres_reader_snapshot_export_qualified` and `postgres.reader.snapshot_export_denied`; see [PostgreSQL read routing](../postgres-operations.md#postgresql-read-routing)). |
| `code_topic.probe_duration_ms`, `code_topic.assembly_duration_ms` | Parent-span probe wait (slowest concurrent child on parallel path; round trip on single statement) and page-assembly / row-scan time. |
| `code_topic.entity_probe_rows`, `code_topic.file_probe_rows`, `code_topic.pool_truncated`, `code_topic.deadline_truncated` | Single-statement entity vs file row split, per-term pool cap flag, and single-statement bounded partial timeout flag (parallel path stays error-only). |

## Useful Attributes, Recipes, And Non-Claims

- **Core attributes:** `scope_id`, `scope_kind`, `source_system`, `generation_id`, `collector_kind`, `analyzer`, `target_kind`, `domain`, `partition_key`, `db.system`, `db.operation`, `eshu.store`, plus webhook attributes (`provider`, `event_kind`, `decision`, `status`, `outcome`, `reason`).
- **Graph & query attributes:** `neo4j.query` carries `eshu.graph_read.outcome` (`success`, `slow`, `recovered`, `deadline`, `caller_deadline`, `unavailable`, `canceled`, `error`), `eshu.graph_read.attempts`, `eshu.graph_read.configured_deadline_ms`, `eshu.graph_read.query_name` (default `unnamed`). Infra spans add `eshu.entity_anchor_labels_tried`, `eshu.infra_scope_dialect`, `eshu.entity_anchor_probes`, `eshu.entity_anchor_scoped_reads`, `eshu.infra_search_path` (`fulltext`|`legacy`), `eshu.infra_search_fallback_reason` (matching `eshu_dp_infra_search_path_total`). Entity context adds `eshu.entity_context.statements_tried` (0–1 on Neo4j) and `eshu.entity_context.resolved_by` (`anchor`, `fallback`, `content`, `none`, matching `eshu_dp_entity_context_resolution_total`). `query.language_query` adds `eshu.language_query.metadata_path` (`anchored` via `list_entity_metadata_by_ids` vs `page_read`), `.metadata_rows_enriched`, `.metadata_rows_missing` (matching `eshu_dp_language_query_metadata_rows_total`). `query.dead_iac` adds `eshu.query.dead_iac.rejected_bound` (`request_body` >1 MiB, `repo_scope` >10 with `.repo_scope_count`, `file_limit` >10,000, `content_budget` >128 MiB) and `.content_bytes`. Jira fetch spans add bounded counters (`jira.search_pages`, `jira.changelog_pages`, `jira.remote_link_pages`, `jira.metadata_pages`, `jira.issues_emitted`, `jira.changelog_events_emitted`, `jira.remote_links_emitted`, `jira.remote_links_rejected`, `jira.unsupported_provider_links`, `jira.metadata_objects_scanned`, `jira.metadata_objects_emitted`, `jira.unsupported_metadata`, `jira.permission_hidden_metadata`, `jira.stale_metadata`, `jira.metadata_redactions`, `jira.partial_failures`, `jira.rate_limits`, `jira.retry_after_seconds`, `jira.stale_windows`). Refinalize sets `eshu.recovery.delta_active_scopes`.

| Symptom | Start with | Then inspect |
| --- | --- | --- |
| Scope slow to collect | `eshu_dp_collector_observe_duration_seconds` | `collector.observe`, `scope.assign`, `fact.emit`, child Postgres spans |
| Projector backlog old | `eshu_dp_queue_depth`, `eshu_dp_queue_oldest_age_seconds` | `projector.run`, `postgres.query`, `canonical.write`, `neo4j.execute` |
| Reducer relationship work slow | `eshu_dp_reducer_run_duration_seconds`, reducer queue age | `reducer.run`, materialization spans, `canonical.write` |
| Winners keyed tick slow | `eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds` | `supply_chain_impact.winners_resweep` + `winners_tick_phase` events |
| Graph writes slow | `eshu_dp_canonical_write_duration_seconds` | `canonical.write`, nested `neo4j.execute` |
| Read or search slow | API/MCP request latency, query span | `postgres.query`, `neo4j.query`, `query.hybrid_rerank`, `query.semantic_search.persisted_index`/`.vector_ready` |
| Webhook intake rejected/slow | `eshu_dp_webhook_requests_total`, duration metrics | `webhook.handle`, `webhook.store` (intake host logs normalization in satellite) |

Non-claims: there is no universal `eshu.query.*` or admin/recovery span family, and a `trace_id` stays within one trace tree — use `scope_id`, `generation_id`, `work_item_id`, `domain`, and `partition_key` to correlate async hops ([Cross-Service Correlation](index.md#cross-service-correlation)).
