# Telemetry Overview

Eshu telemetry answers operator questions quickly:

- Is a runtime healthy or only alive?
- Is work stuck, retrying, dead-lettered, or simply not needed?
- Which stage owns the cost: collection, parsing, fact commit, projection, reducer materialization, graph write, or read query?
- Can an engineer verify a runtime change with metrics, traces, and logs?

The code source of truth is `go/internal/telemetry` (`instruments.go`, `contract.go` plus `contract_*.go`, `logging.go`, and `go/internal/telemetry/README.md`). Public docs explain how to use that contract without duplicating the code.

## Start Here

Use this route map instead of reading every telemetry page front to back.

| Question | Start with |
| --- | --- |
| Which runtime is unhealthy or behind? | [Runtime Signals](#runtime-signals) |
| Which metric names should I graph? | [Metrics](metrics.md) |
| Which headline panels should I import into Grafana? | `eshu-operator-overview.json` under `docs/dashboards/` |
| Which collector or ingestion counter changed? | [Ingestion And Collector Metrics](metrics-ingestion-collectors.md) (CI/CD, media transcript, generation outcomes, security-alert org fan-out, owned-target slot progress) |
| Which reducer, graph, storage, or correlation metric changed? | [Reducer And Storage Metrics](metrics-reducer-storage.md) (shared-write operations, deferred backfill timing, service-catalog runtime retrigger) |
| How do claim queues, quotas, identity cache, and manifest backfills behave? | [Claim And Queue Signals](claim-and-queue-signals.md) |
| How do retention sweeps, secret lines, and content-file upserts behave? | [Generation Retention And Search Index](generation-retention-search-index.md) |
| How do graph reads, snapshots, divergence, and wait gates behave? | [Graph Read Safety](graph-read-safety.md) |
| How do content search, relevance walks, and MCP budgets/tools behave? | [Query And MCP Signals](query-and-mcp-signals.md) |
| How do supply-chain impact supports, active evidence, and winners behave? | [Supply-Chain Impact Supports, Active Evidence, And Winners](supply-chain-impact-supports.md) |
| Where did time go for one request, scope, or graph write? | [Traces](traces.md) and per-request `Server-Timing` in [Request Timing](../http-api/code.md#request-timing) |
| What exact error, repo, work item, or retry happened? | [Logs](logs.md) |
| How do I stitch async service work together? | [Cross-Service Correlation](#cross-service-correlation) |
| How do I debug large ingestion and memory pressure? | [Streaming And Memory](#streaming-and-memory) |

## Signal Order And Health Versus Completeness

1. Start with runtime health and queue age.
2. Use metrics to find the service, phase, and backlog that changed.
3. Use logs to identify the affected scope, generation, work item, domain, or failure class.
4. Use traces to explain latency inside that operation; [PostgreSQL reader metrics](metrics.md#postgresql-reader-access) separate checkpoint, pool pressure, replay lag, and business SQL, while [code-topic probe spans](traces.md#code-topic-probes) identify the slow partition.
5. Use `/admin/status` to confirm live queue, generation, and failure state before restarting services or forcing a broader re-index.

Metrics stay bounded and dashboard-safe. Repository paths, file paths, state locators, page IDs, package names, delivery IDs, commit SHAs, and work-item IDs belong in logs or trace attributes, not metric labels. Cloud and infrastructure resource identifiers that can contain sensitive names use safe log fields (`resource.fingerprint`, `resource.identity_kind`, `resource.type`) instead of raw values.

Do not treat a green pod as proof that the graph is complete. Long-running runtimes (API, MCP server, ingester, projector, reducer, webhook listener, workflow coordinator, and hosted collectors) expose a shared operator surface:

| Signal | What it proves | What it does not prove |
| --- | --- | --- |
| `/healthz` | The process is alive. | Work is current. |
| `/readyz` | The runtime has enough dependencies to serve. | Queues are empty. |
| `/metrics` | Prometheus can scrape runtime status metrics and OTEL data-plane series; `eshu_runtime_status_snapshot_available=0` means the status snapshot failed while OTEL metrics remain available; with `ESHU_STATUS_SUMMARY_READ_ENABLED=true`, `eshu_runtime_status_summary_stale=1` means the scrape served a stale or empty active-work summary rather than the live statement. | The graph is correct. |
| `/admin/status` | Runtime backlog, generation, failure, and domain status; `eshu_dp_status_snapshot_read_duration_seconds` (`read`, `outcome`) times each read, and `eshu_dp_status_summary_read_total` (`source`, `reason`) shows whether active-work counts came from the stored summary or live SQL ([Reducer And Storage Metrics](metrics-reducer-storage.md#status-summary-reader)). | The underlying source did not change after the last collection. |
| Query/API result | Current read-path answer. | The whole pipeline is healthy. |

If `/metrics` returns a bare `500` while `/healthz` and `/readyz` stay `200`, the OTEL side failed to gather (for example a series colliding with resource labels `service_name` or `service_namespace`, which Eshu drops before export). For any other failing series the scrape returns `200` with healthy series, logs `telemetry.metrics.gather_failed` (rate-limited to one identical line per five minutes per process), and increments `eshu_dp_metrics_gather_errors_total`. A scrape that gathers no series at all still returns `500`.

During provenance-edge identity upgrades, pair `eshu_runtime_provenance_edge_identity_upgrade_applied` with `eshu_runtime_provenance_edge_identity_upgrade_required`. An applied value of `1` with a non-zero required count after reducer ACKs means the provenance-edge identity fence in the v1.0 baseline schema (the squashed migration baseline) is fencing an older reducer binary; roll the reducer forward rather than disabling database triggers.

## Runtime Signals

Pipeline flow: `source event or scheduled scan -> collector/runtime claim -> fact commit -> projector queue -> reducer/shared projection queue -> graph/content write -> API, MCP, or admin read`. Locate the blocked step before restarting services, forcing replay, or broadening a re-index.

### First Checks By Runtime

| Runtime | Check first |
| --- | --- |
| API | Request logs, query spans, `/admin/status`, and storage spans before assuming the read handler is stale. |
| MCP Server | Tool logs and query spans. Keep list-style calls bounded with limit, timeout, ordering, and truncation. |
| Ingester | `collector.observe`, `fact.emit`, `projector.run`, fact counters, and queue age. |
| Projector | `projector.run`, `canonical.projection`, `canonical.write`, projector stage duration, and queue age. |
| Webhook Listener and Intake Host | `eshu_dp_webhook_requests_total`, `eshu_dp_webhook_trigger_decisions_total`, webhook duration metrics, `webhook.handle`, and `webhook.store`. The intake host also emits `eshu_dp_aws_freshness_events_total` and `eshu_dp_gcp_freshness_events_total` actions `intake_stored`, `intake_coalesced`, and `intake_failed`. |
| Workflow Coordinator | `eshu_runtime_coordinator_*` status gauges plus `eshu_dp_workflow_coordinator_*` reconcile and reap metrics. |
| Extension Host | `eshu_dp_component_extension_*` (results, status records, reported facts/warnings, source latency, retry-after), `eshu_dp_extension_execution_aborts_total`, `eshu_dp_extensionhost_collector_telemetry_drops_total`, `eshu_dp_reducer_extension_*` (reducer plugin runs, grant decisions, intents, duration), `eshu_dp_extensionhost_reducer_telemetry_drops_total`, `eshu_dp_component_producer_grant_decisions_total`, `eshu_dp_workflow_claim_*`, `extensionhost.run_claim` spans, in-band replayed `sdk.Result.Telemetry` metrics, and satellite spans exported directly via each satellite's own OTLP provider parented by propagated W3C `TRACEPARENT`/`TRACESTATE` environment variables. |
| AWS, Azure, And GCP Cloud Collectors | Extension-host `eshu_dp_component_extension_*` and replayed `sdk.Result.Telemetry`, host-side `eshu_dp_aws_carry_forward_*`, `eshu_dp_aws_freshness_events_total`, and `eshu_dp_gcp_freshness_events_total`; see each cloud satellite telemetry reference below. |
| Document Import And Media Import Collectors | Extension-host `eshu_dp_component_extension_*` and replayed `sdk.Result.Telemetry` (in-tree Tesseract OCR and whisper.cpp emitters were retired on extraction to `eshu-collector-document-import` and `eshu-collector-media-import`). |
| Vault Live Collector | Extension-host `eshu_dp_component_extension_*`, `eshu_dp_workflow_claim_*`, and replayed `sdk.Result.Telemetry`; see `eshu-collector-vault-live` telemetry reference below. |
| Extracted Satellites (Package Registry, SBOM, Confluence, Observability, Alerts, CI/CD, Ticketing) | Extension-host `eshu_dp_component_extension_*`, `eshu_dp_workflow_claim_*`, replayed `sdk.Result.Telemetry`, and host-side state/webhook/cursor metrics ([Ingestion And Collector Metrics](metrics-ingestion-collectors.md#component-extension-host-and-satellite-telemetry)); legacy in-tree per-fetch emitters were retired on extraction. |
| Semantic Extraction | `semantic_extraction.queue.*` spans, semantic queue depth/age gauges, semantic queue event counters, budget token/cost counters, and redacted `/api/v0/status/semantic-extraction` queue/budget/audit readbacks. |
| Resolution Engine | Reducer queue wait, run duration, shared projection wait, shared processing, graph/storage spans, and `/admin/status` conflict-domain state. |

### Freshness, Progress, And Worker Tuning

Start with `eshu_runtime_health_state`, `eshu_runtime_queue_outstanding`, `eshu_runtime_queue_oldest_outstanding_age_seconds`, `eshu_runtime_provenance_edge_identity_upgrade_applied`, `eshu_runtime_provenance_edge_identity_upgrade_required`, `eshu_runtime_stage_items`, `eshu_runtime_domain_oldest_age_seconds`, `eshu_runtime_collector_generation_dead_letter`, `eshu_runtime_collector_generation_replay_requested`, `eshu_runtime_collector_generation_replay_attempts`, `eshu_runtime_collector_generation_dead_letter_oldest_age_seconds`, `eshu_dp_queue_depth`, and `eshu_dp_queue_oldest_age_seconds`.

Oldest-age signals (`eshu_runtime_queue_oldest_outstanding_age_seconds`, `eshu_runtime_domain_oldest_age_seconds`, `eshu_dp_queue_oldest_age_seconds`, and matching admin status fields) measure from `COALESCE(reopened_at, created_at)`. Every transition that makes a finished item outstanding again stamps `reopened_at` (reducer item reopened from `succeeded`, activation wake of dead-lettered consumers, dead-letter or failed replay, poison sweep, and projector re-drives including reconcile re-projection, generation-liveness re-drive, zombie heal, and refinalize). Claimed or running items whose lease expired keep their earlier age so stalls stay visible. Reopened shared-projection intents also age from `shared_projection_intents.reopened_at` (migration 245).

Watch incremental refresh via `eshu_runtime_scope_changed`, `eshu_runtime_scope_unchanged`, `eshu_runtime_refresh_skipped_total`, and `eshu_runtime_refresh_skipped_by_reason_total{reason}` (where `reconcile_reprojected` means the reconcile sweep re-projected an unchanged repository without storing a duplicate generation).

Do not tune worker counts from one metric. Compare queue depth and oldest age, claim duration, handler or stage duration, graph and Postgres storage spans, retry/dead-letter/failure-class logs, and `/admin/status` conflict-domain or key state. High queue age with low handler time points to claim, routing, conflict-domain, or scheduling pressure; high handler time points to source reads, fact loading, storage, graph writes, or query shape. For collector generation dead-letter gauges (commit failures before normal projector work items existed), fix the commit failure first, then replay via `/admin/replay-collector-generations` with collector kind, optional scope filter, optional failure class, and bounded limit.

## Cross-Service Correlation

Most work moves asynchronously through Postgres facts, queues, shared projection intents, and status rows, so each service can start its own trace root; shared correlation keys connect traces, logs, metrics, and `/admin/status`.

### Service Names

Go entrypoints call `telemetry.NewBootstrap(...)` with `service.namespace=eshu` and these `service.name` values. Extracted runtimes and collectors document their own satellite signals in their repository's `docs/reference/telemetry.md`:

| Runtime | `service.name` | Telemetry reference |
| --- | --- | --- |
| API | `eshu-api` | [eshu-api](https://github.com/eshu-hq/eshu-api/blob/main/docs/reference/telemetry.md) |
| MCP Server | `mcp-server` | [eshu-mcp](https://github.com/eshu-hq/eshu-mcp/blob/main/docs/reference/telemetry.md) |
| Ingester | `ingester` | Core (`eshu`) |
| Projector | `projector` | Core (`eshu`) |
| Reducer | `reducer` | Core (`eshu`) |
| Bootstrap Index | `bootstrap-index` | Core (`eshu`) |
| Bootstrap Data Plane | `eshu-bootstrap-data-plane` | Core (`eshu`) |
| Webhook intake (ingester-hosted) | `ingester` (webhook intake routes) | Core (`eshu`) and [eshu-webhook](https://github.com/eshu-hq/eshu-webhook/blob/main/docs/reference/telemetry.md) |
| Workflow Coordinator | `workflow-coordinator` | [eshu-workflow](https://github.com/eshu-hq/eshu-workflow/blob/main/docs/reference/telemetry.md) |
| Extension Host | `collector-component-extension` (`extension-host`) | Core host + [eshu-extension-host](https://github.com/eshu-hq/eshu-extension-host/blob/main/docs/reference/telemetry.md) |
| AWS Cloud Collector | `collector-aws-cloud` | [eshu-collector-aws-cloud](https://github.com/eshu-hq/eshu-collector-aws-cloud/blob/main/docs/reference/telemetry.md) |
| Azure Cloud Collector | `collector-azure-cloud` | [eshu-collector-azure-cloud](https://github.com/eshu-hq/eshu-collector-azure-cloud/blob/main/docs/reference/telemetry.md) |
| CI/CD Run Collector | `collector-cicd-run` | [eshu-collector-cicd-run](https://github.com/eshu-hq/eshu-collector-cicd-run/blob/main/docs/reference/telemetry.md) |
| Cloudflare Collector | `collector-cloudflare` | [eshu-collector-cloudflare](https://github.com/eshu-hq/eshu-collector-cloudflare/blob/main/docs/reference/telemetry.md) |
| Confluence Collector | `collector-confluence` | [eshu-collector-confluence](https://github.com/eshu-hq/eshu-collector-confluence/blob/main/docs/reference/telemetry.md) |
| Document Import Collector | `collector-document-import` | [eshu-collector-document-import](https://github.com/eshu-hq/eshu-collector-document-import/blob/main/docs/reference/telemetry.md) |
| GCP Cloud Collector | `collector-gcp-cloud` | [eshu-collector-gcp-cloud](https://github.com/eshu-hq/eshu-collector-gcp-cloud/blob/main/docs/reference/telemetry.md) |
| Git Collector | `collector-git` | [eshu-collector-git](https://github.com/eshu-hq/eshu-collector-git/blob/main/docs/reference/telemetry.md) |
| Grafana Collector | `collector-grafana` | [eshu-collector-grafana](https://github.com/eshu-hq/eshu-collector-grafana/blob/main/docs/reference/telemetry.md) |
| Jira Collector | `collector-jira` | [eshu-collector-jira](https://github.com/eshu-hq/eshu-collector-jira/blob/main/docs/reference/telemetry.md) |
| Kubernetes Live Collector | `collector-kubernetes-live` | [eshu-collector-kubernetes-live](https://github.com/eshu-hq/eshu-collector-kubernetes-live/blob/main/docs/reference/telemetry.md) |
| Loki Collector | `collector-loki` | [eshu-collector-loki](https://github.com/eshu-hq/eshu-collector-loki/blob/main/docs/reference/telemetry.md) |
| Media Import Collector | `collector-media-import` | [eshu-collector-media-import](https://github.com/eshu-hq/eshu-collector-media-import/blob/main/docs/reference/telemetry.md) |
| OCI Registry Collector | `collector-oci-registry` | [eshu-collector-oci-registry](https://github.com/eshu-hq/eshu-collector-oci-registry/blob/main/docs/reference/telemetry.md) |
| Package Registry Collector | `collector-package-registry` | [eshu-collector-package-registry](https://github.com/eshu-hq/eshu-collector-package-registry/blob/main/docs/reference/telemetry.md) |
| PagerDuty Collector | `collector-pagerduty` | [eshu-collector-pagerduty](https://github.com/eshu-hq/eshu-collector-pagerduty/blob/main/docs/reference/telemetry.md) |
| Prometheus/Mimir Collector | `collector-prometheus-mimir` | [eshu-collector-prometheus-mimir](https://github.com/eshu-hq/eshu-collector-prometheus-mimir/blob/main/docs/reference/telemetry.md) |
| SBOM Attestation Collector | `collector-sbom-attestation` | [eshu-collector-sbom-attestation](https://github.com/eshu-hq/eshu-collector-sbom-attestation/blob/main/docs/reference/telemetry.md) |
| Security Alerts Collector | `collector-security-alerts` | [eshu-collector-security-alerts](https://github.com/eshu-hq/eshu-collector-security-alerts/blob/main/docs/reference/telemetry.md) |
| Tempo Collector | `collector-tempo` | [eshu-collector-tempo](https://github.com/eshu-hq/eshu-collector-tempo/blob/main/docs/reference/telemetry.md) |
| Terraform-State Collector | `collector-terraform-state` | [eshu-collector-terraform-state](https://github.com/eshu-hq/eshu-collector-terraform-state/blob/main/docs/reference/telemetry.md) |
| Vault Live Collector | `collector-vault-live` | [eshu-collector-vault-live](https://github.com/eshu-hq/eshu-collector-vault-live/blob/main/docs/reference/telemetry.md) |
| Vulnerability Intelligence Collector | `collector-vulnerability-intelligence` | [eshu-collector-vulnerability-intelligence](https://github.com/eshu-hq/eshu-collector-vulnerability-intelligence/blob/main/docs/reference/telemetry.md) |

### Correlation Keys And Playbooks

The frozen log-key registry is `telemetry.LogKeys()` in `go/internal/telemetry/registry.go`.

| Key | Use |
| --- | --- |
| `scope_id` | Follow one repository or external source scope. |
| `generation_id` | Connect one collection generation to downstream projection and reduction. |
| `source_run_id` | Group scopes from one collector run where the source emits it. |
| `work_item_id` | Follow one queued item when status or failure logs expose it. |
| `request_id` | Connect API or MCP request logs with trace context where emitted. |
| `pipeline_phase` | Filter logs by `discovery`, `parsing`, `emission`, `projection`, `reduction`, `shared`, `query`, or `serve`. |
| `domain` | Filter reducer work by materialization domain. |
| `partition_key` | Narrow reducer or shared-projection work to one conflict partition. |
| `group_call_id` with `attempt` | Correlate opt-in files-phase statement attempts to one ingester managed transaction call (numeric, process-local; combine with service instance and time). |

- **Repository or source scope:** capture `scope_id` and `generation_id` from `/admin/status`, queue metrics, or collector logs; filter logs by `service_name`; open matching `trace_id` values and compare `collector.observe`, `collector.stream`, `fact.emit`, `projector.run`, `reducer.run`, `canonical.write`, and read-path spans.
- **Queue or reducer work:** capture `domain`, `partition_key`, and `work_item_id`; filter logs by `pipeline_phase=reduction` or `pipeline_phase=shared`; check `failure_class` before retrying; compare claim, fact load, handler, graph write, retry, and ack spans.
- **API or MCP read:** capture `request_id` and requested scope/entity; inspect query-handler spans and child storage spans (`postgres.query`, `neo4j.query`, `neo4j.query.single`, `neo4j.execute`); verify `/admin/status` before blaming the read handler.
- **Pitfalls:** a `trace_id` does not automatically follow async queue hops; child storage spans may omit parent scope keys; always filter by `service_name`; never move high-cardinality log fields or raw cloud identifiers into metric labels.

## Streaming And Memory

Use these signals when ingestion is slow, outlier repositories skew fact volume, or a runtime approaches its memory limit:

- **`eshu_dp_facts_committed_total`:** facts persisted to Postgres, recorded in `collector.Service` (`commitWithTelemetry`) and `bootstrap-index` (`commitCollectedGeneration`) only after a nil commit that was not refused. Compare against `eshu_dp_repo_snapshot_duration_seconds` and `eshu_dp_postgres_query_duration_seconds` to separate producer, commit path, and Postgres bottlenecks. (The retired `eshu_dp_fact_batches_committed_total` counter was never emitted and has been removed.)
- **`eshu_dp_generation_fact_count`:** fact-count distribution per scope generation to detect outlier repositories, duplicate/dropped emission, and worker/memory sizing shifts.
- **`eshu_dp_gomemlimit_bytes`:** Go runtime's effective memory limit read at each scrape across every runtime (`telemetry.NewProviders`), covering both `GOMEMLIMIT` and container cgroup limits. Pair with Go runtime and process series (`go_memstats_heap_alloc_bytes`, `go_memstats_heap_inuse_bytes`, `go_memstats_heap_released_bytes`, `go_memstats_sys_bytes`, `go_gc_duration_seconds`, and `process_resident_memory_bytes` on Linux) and container RSS. If `0`, no memory limit was detected; if RSS approaches `GOMEMLIMIT`, reduce concurrency or raise memory; if RSS far exceeds `GOMEMLIMIT`, investigate non-heap memory (stacks, mmap, native allocations).

### Repository Catalog Loads

Reducer domains reading `ListActiveRepositoryFacts` emit two histograms labeled by closed `domain` (the five consumer domains, or `unknown`):

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_repository_catalog_load_rows` | histogram | Rows returned by one catalog load. |
| `eshu_dp_repository_catalog_load_payload_bytes` | histogram | Raw payload bytes scanned before JSON decode. |

The catalog projection omits `imports_map`, `git_refs`, `delta_relative_paths`, and `delta_deleted_relative_paths` for object payloads (scalar or JSON-null payloads pass through unchanged), keeping per-repository payloads to a few hundred bytes; tens of KB per row indicates a projection regression. Multiply per-load bytes by load rate and worker count to estimate catalog allocation rate.

Decision checklist: if OOMing, check `eshu_dp_gomemlimit_bytes` vs container RSS; if ingestion is slow, check `eshu_dp_facts_committed_total` rate and `eshu_dp_generation_fact_count` outliers before collector/parser spans; if facts are missing, compare `eshu_dp_generation_fact_count` with source size, parser skips, and commit dedupe. Never raise timeouts or worker counts before classifying the root cause.

## API, Collector, And Reducer Signal Highlights

### API, MCP, Search, And SAML

- **HTTP read plane (`eshu-api`):** HTTP request counts and latency moved to the standalone `eshu-api` service (`eshu_api_requests_total` and `eshu_api_request_duration_seconds`; the earlier in-tree `eshu_dp_api_request_*` metrics were retired). Specialized in-tree read telemetry lives in [Query And MCP Signals](query-and-mcp-signals.md).
- **Cloud resource paging & relationship admission:** `eshu_dp_cloud_resource_list_duration_seconds`, `eshu_dp_cloud_resource_list_scanned_rows`, `eshu_dp_cloud_resource_list_page_size`, `eshu_dp_cloud_resource_list_truncations_total`, and `eshu_dp_cloud_resource_list_errors_total` (no resource/account/region/tenant labels). Relationship catalog admission uses a four-permit limiter exposing `eshu_dp_relationship_breakdown_permit_wait_seconds`, `eshu_dp_relationship_breakdown_queued`, and `eshu_dp_relationship_breakdown_in_flight` (high wait at 4 in-flight indicates local admission backpressure).
- **Key route spans:** `query.incident_context` (with `query.incident_context.stage` events), `supply_chain.cloud_runtime_probe`, `supply_chain.kubernetes_runtime_probe`, `query.semantic_evidence`, `query.language_query`, `query.call_graph.metrics` (`scan_overflow=true` at the 50,001-edge guard), and `query.graph_entity_inventory`.
- **Search hybrid degradation:** `eshu_dp_search_hybrid_degraded_total` (`query_type`=`hybrid`|`semantic`, `reason`=`no_embedder`|`index_unready`) increments when semantic ranking falls back to BM25 or is refused (plain `keyword` and active hybrid/semantic responses do not increment it). Request spans carry `search.retrieval_state`, `search.degraded`, `search.degraded_reason`, and `search.index_cache` (`hit`, `miss`, `coalesced`, `bypass_unready`, `retry_snapshot_changed`); persisted BM25 emits `query.semantic_search.persisted_index`, and vector modes emit `query.semantic_search.vector_ready`. Degraded search is expected without an embedder; alert on unexpected spikes after enabling one.

### SAML Verifier Panic Signal

Eshu validates SAML responses with `crewjam/saml` (v0.5.2+ fixes [GO-2026-6909](https://pkg.go.dev/vuln/GO-2026-6909); see [SAML library advisory](../../operate/first-run-setup-and-sso.md#saml-library-advisory-go-2026-6909)) and recovers any remaining panic so login fails closed with `401`.

| Metric | Type | Labels | Reading it |
| --- | --- | --- | --- |
| `eshu_dp_query_saml_verifier_panics_total` | counter | none | Panics recovered across the SAML verify path (decoding, metadata parsing, `crewjam/saml`, claim extraction). Expected value is 0. |

On a panic: the browser receives `401`, governance audit records `identity_authentication` with `assertion_invalid`, the AuthnRequest is spent, and the API logs error `saml verifier: recovered panic while verifying a SAML response; login denied` with `provider_config_id`, `panic`, and `stack`. Alert on `increase(eshu_dp_query_saml_verifier_panics_total[15m]) > 0`, inspect `stack` and `provider_config_id`, ask the IdP admin about incomplete assertions (missing `Subject`, `SubjectConfirmationData`, or `Conditions`), and report upstream.

### Collector, Parse, And Ingestion Chokepoints

- Every `ClaimedService.processClaimed` collector records `eshu_dp_workflow_claim_run_duration_seconds` (`collector_kind`, `source_system`, `outcome`: `success`, `refused`, `unchanged`, `released`, `fail_retryable`, `fail_terminal`), `eshu_dp_workflow_claim_facts_emitted_total`, and `eshu_dp_workflow_fair_claims_total` (`claim_priority` 0–4); see [Claim And Queue Signals](claim-and-queue-signals.md).
- Per-file parse/pre-scan cost: `eshu_dp_file_parse_duration_seconds` and `eshu_dp_file_prescan_duration_seconds` (`language`), paired with `language_parse_summary` and `language_prescan_summary` logs; NVD fetch duration carries `page_count` (0–100); see [Ingestion And Collector Metrics](metrics-ingestion-collectors.md).
- Content substring index finalization: cold bootstrap records `content_substring_index_state` (`not_built`, `building`, `ready`, `failed`), logs `failure_class=content_substring_index_build_failure`, and times `eshu_dp_bootstrap_pipeline_phase_seconds{bootstrap_phase="content_index_finalization"}`. In steady state, `eshu-reducer` runs `content_search_index_finalize`, emitting `eshu_dp_content_search_index_finalize_runs_total{outcome}`, `eshu_dp_content_search_index_finalize_duration_seconds{outcome}`, `eshu_dp_content_search_index_finalize_last_success_unixtime`, span `content_search_index.finalize`, and `content_search_index_finalize.*` logs. Secret-line side-table signals live in [Secret Lines](generation-retention-search-index.md#secret-lines).

### Reducer, Projection, Liveness, And Graph Integrity

- **Worker pool, acceptance, and liveness:** `eshu_dp_worker_pool_active{pool="reducer"}` (compare with `ESHU_REDUCER_WORKERS` and `eshu_dp_queue_depth`), `eshu_dp_shared_acceptance_rows` (`pg_class.reltuples`), `eshu_dp_active_generations{age_bucket}` (`fresh`, `aging`, `draining`, `stuck`; pair `stuck` with `eshu_dp_generation_liveness_recovered_total`, `eshu_dp_generation_liveness_superseded_total`, `eshu_dp_generation_liveness_failures_total`), poison dead-letter gauges (`eshu_dp_poison_dead_letter_scopes`, `eshu_dp_poison_dead_letter_items`, `eshu_dp_poison_dead_letter_oldest_age_seconds`, plus optional auto-retry `eshu_dp_poison_liveness_recovered_total`, `eshu_dp_poison_liveness_failures_total`), and `eshu_dp_cross_repo_activation_fenced_total{scope_id}` (paired with `cross-repo activation fenced` warn log).
- **Shared projection and graph writes:** `eshu_dp_shared_projection_partition_processing_seconds` (`domain`, `partition_id`), `eshu_dp_shared_projection_intents_completed_total` (`domain`), `eshu_dp_shared_projection_lease_quarantines_total` (`domain`, `reason`=`cycle_deadline`|`heartbeat_lost`|`cycle_error`), `eshu_dp_shared_edge_unroutable_rows_total` (`domain`, `reason`=`partial_batch`|`whole_batch`, paired with `shared edge rows unroutable` warn log and `shared_projection_unroutable_intents`), `eshu_dp_shared_edge_runs_on_retract_omissions_total` (`domain`, `reason`=`source_capability`), and `eshu_dp_rationale_retract_probe_outcomes_total` (`outcome`=`skipped`|`deleted`|`unsupported`|`probe_error`, `scope`=`whole_scope`|`delta_by_file_path`; alert on sustained `unsupported` or `probe_error`).
- **Graph-write permit pools and lock-only gates:** canonical (`ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT`) and semantic (`ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT`) pools fall back to an outer `aggregate` gate (`ESHU_GRAPH_WRITE_MAX_IN_FLIGHT`); both `eshu_dp_graph_write_backpressure_engaged_total` and `eshu_dp_graph_write_backpressure_wait_seconds` carry `gate` (`canonical`, `semantic`, `aggregate`, `unknown`) and `operation`. Lock-only gate contention uses `eshu_dp_lock_only_gate_locked_rows_total` and `eshu_dp_lock_only_gate_lock_wait_seconds` (`family`: `ec2_internet_exposure`, `cloudflare_node_properties`, `generic_node_property`, `indirect_exposure`).
- **Deferred backfill:** `eshu_dp_deferred_backfill_partition_load_duration_seconds`, `eshu_dp_deferred_backfill_partition_load_fact_count`, `eshu_dp_deferred_backfill_partitions_skipped_total`, `eshu_dp_deferred_backfill_partitions_loaded_total` (`reason`), and `eshu_dp_deferred_backfill_partitions_parked_total` (`reason=fact_load_budget_exceeded` when a partition breaches byte budget or 120s statement timeout, paired with `partition_load_parked`, `deferred_backfill_partition_parked`, `deferred_backfill_completed_parked`, capped `partition_load_completed`, and uncapped `deferred_backfill_fact_load_task_completed`); see [Deferred Backfill Block Timing](metrics-reducer-storage.md#deferred-backfill-block-timing).
- **Graph integrity, quarantine, and identity:** `eshu_dp_graph_orphan_nodes{node_label}` (background snapshot capped by `ESHU_GRAPH_ORPHAN_SWEEP_COUNT_LIMIT`, including `Module` anchored by `(name, language)`; see [Graph Gauge Snapshots](graph-read-safety.md#graph-gauge-snapshots) and [Id-Anchor Census](graph-read-safety.md#id-anchor-census)); `eshu_dp_edges_by_source_tool{source_tool}` (unknown coerces to `"unknown"`) and `eshu_dp_files_by_language{language}` via `ProvenanceCountStore`; decode quarantine `eshu_dp_reducer_input_invalid_facts_total{domain,fact_kind}` and `eshu_dp_projector_input_invalid_facts_total{stage,fact_kind}` (paired with `input_invalid fact quarantined` error logs with `fact_id`, `missing_field`); `eshu_dp_cross_scope_ownership_contended_rows_total{family}`; `eshu_dp_container_image_identity_retirements_total{outcome}` (`retirement_attempted`, `legacy_deleted`, `held_config_blob_unavailable`, `held_tag_list_truncated`, `held_missing_manifest_digest`; plus `container_image_identity_cutovers` and `container_image_identity_scope_state`); and `eshu_dp_aws_cloud_image_edges_total{resolution_mode}` (materialized `CloudResource -> ContainerImage` edges; tag-only ECS relationships remain in PostgreSQL).

## Local Collection And Change Gate

- Docker Compose exposes `/metrics` directly (add the telemetry Compose overlay for local OTEL Collector and Jaeger); Kubernetes uses Helm service ports and optional `ServiceMonitor` resources. `bootstrap-index` is a one-shot run, not a steady-state `ServiceMonitor` target.
- `OTEL_EXPORTER_OTLP_ENDPOINT` enables OTLP gRPC trace and metric export; when empty, the Go data plane uses noop OTLP exporters while keeping Prometheus `/metrics` active.
- For the machine-enforced stage-to-signal mapping, see the internal Telemetry Coverage Contract and the generated `specs/telemetry-registry.v1.json` metric inventory (regenerated and drift-checked via `ci-gates telemetry-registry`). Record runtime PR performance/no-regression and observability evidence in the PR description, and update both `go/internal/telemetry` and the owning telemetry reference page when changing signals.
