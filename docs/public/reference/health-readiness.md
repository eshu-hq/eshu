# Health, Readiness, and Runtime Admin API

Long-running Go runtimes (API, MCP server, ingester, reducer, claim-driven collectors; not one-shot `bootstrap-index`) mount a shared service-local HTTP admin surface (`go/internal/runtime/{admin,status_server,http_server,recovery_handler}.go`, OpenAPI contract `docs/openapi/runtime-admin-v1.yaml`). This is separate from the public `/api/v0/*` query and `/api/v0/admin/*` routes.

## Liveness (`/healthz`) and Readiness (`/readyz`)

| Endpoint | Probe kind | Question | Dependency-aware |
| --- | --- | --- | --- |
| `GET`/`HEAD /healthz` | Liveness | Is the process alive and serving HTTP? | No (never checks Postgres or graph, avoiding restart storms during DB blips). |
| `GET`/`HEAD /readyz` | Readiness | Can it serve dependent traffic? | Yes (`200 OK` if all probes pass; `503` with deterministic cause list if any fails). |

API and MCP register three concurrent bounded probes on `/readyz`:
- **`status_schema` (3s):** Verifies latest compiled Postgres migration receipt (path + checksum) and core status columns without scanning queue tables.
- **`postgres` (2s):** Bounded `PingContext` (distinguishes DB outage or pool exhaustion from schema faults).
- **`graph` (2s):** Bounded Bolt `VerifyConnectivity` covering Neo4j and NornicDB (omitted when graph is disabled in local lightweight profile).

Response text: `service=<service> probe=<healthz|readyz> status=ok` (or `503` with `status=error error=graph: ...; postgres: ...`). Debounce belongs in Kubernetes `readinessProbe` (Helm sets `periodSeconds: 15`, `failureThreshold: 3`, `successThreshold: 1`, `timeoutSeconds: 5`, `initialDelaySeconds: 10`), not inside `/readyz`.

## Mounted Runtime Admin Endpoints

Unsupported methods return `405 Method Not Allowed` with an `Allow` header:
- Always mounted: `GET`/`HEAD /healthz`, `GET`/`HEAD /readyz`.
- Optional handlers: `GET`/`HEAD /admin/status`, `GET`/`HEAD /metrics`, `POST /admin/replay`, `POST /admin/refinalize`, `POST /admin/replay-collector-generations` (via `WithRecoveryHandler`), and reducer-only `POST /admin/retire-legacy-workloads`.

## Runtime `/admin/status` and `/metrics`

`/admin/status` selects format via `format=text`, `format=json`, or `Accept: application/json` (`HEAD` follows the same rules with no body). Failures return `500` with fixed bodies (`load status report failed`, `render status report failed`, `load runtime metrics failed`) without leaking SQL/DSN details, or `499` on client cancellation. The composite `/metrics` handler folds status failures into `eshu_runtime_status_snapshot_available 0` and still returns `200`.

`StatusReport` (`go/internal/status.RenderJSON`) surfaces bounded operational sections:
- **Core & queue:** `version`, `as_of`, `health`, `flow`, `queue`, `latest_failure`, `retry_policies`, `stages`, `domains`, `queue_blockages`, `scopes`, `generations`, `scope_activity`, `generation_history`, `generation_transitions`, `repository_selection`, `active_work_source`, `domain_backlogs_truncated`/`limit`.
- **Collectors & coordinator:** `coordinator` (including bounded `collector_backpressure` without URLs/locators/payloads), `coordinator_source`, `collector_runtimes` (`coordinator_managed`, `direct_mode`, `disabled`, `unregistered`, `profile_gated`), `collector_promotion_proofs`, `registry_collectors`, `aws_cloud_scans` (`truncated`/`limit`), `aws_freshness`, `terraform_state` (`last_serials`, bounded `recent_warnings` with `source_handle`/`safe_locator_hash`, `warning_summary`), `terraform_state_source`, `collector_generation_dead_letters` (pre-projector commit failures, no payloads/creds).
- **Infra inventory:** `infra_inventory` (`state`: `not_installed`, `fenced`, or `ready`; `marker_present`, `dirty_repos`, `oldest_dirty_age[_seconds]`, `reads_served_from_graph_because`).
- **Vulnerability sources:** `vulnerability_sources` (durable OSV/NVD/KEV/EPSS target state; 14-day freshness window; disabled instances omitted). Health ranks `degraded` > `stale` > `partial` > `observed`; an acknowledged terminal failure precedes staleness in promotion proofs (`partial`) while health keeps the higher severity.
- **Supply-chain stuck partials:** `supply_chain_stuck_partials` (`scope_id`, `causes`: `active_expansion_rounds`/`evidence_budget`/`manifest_refused`, `partial_since`). Stays degraded after >= 24h until a full complete pass clears it (`health.reasons` caps at 10 scopes + `and N more`).
- **Semantic & narration:** `semantic_extraction` (`state=unavailable`, `reason=provider_not_configured` when unconfigured — informational only, never marks health unhealthy; redacted `provider_profiles[]` when `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON` is set) and `answer_narration`. See [Search and Retrieval Contract](search-retrieval-contract.md).
- **Public `/api/v0/index-status` caps:** `collector_instances`, `collector_backpressure`, `source_pacing`, and `terraform_state.recent_warnings` cap at 200 rows with `*_truncated` flags; unmapped `collector_families` cap at 64.

## Runtime-Local Recovery and Retirement Routes

Recovery routes are unauthenticated (protected by keeping the admin port internal) and reject unknown JSON fields or trailing data with `400`:

- **`POST /admin/replay`:** Replays failed projector/reducer work (`stage`, `scope_ids`, `failure_class`, `limit`), returning `replayed`, `work_item_ids`, and `skipped_superseded_generation` (superseded generations are never replayed). Preserves `attempt_count`, sets `replay_attempt_baseline`, and resets `admission_wait_attempts` ([Admin Replay Retry Allowance](http-api/status-admin.md#admin-replay-retry-allowance)).
- **`POST /admin/refinalize`:** Re-enqueues named `scope_ids` (no all-scopes mode by design — use authenticated `POST /api/v0/admin/recover-generations` with `all_scopes` for DR rebuilds; see [Graph Rebuild From Facts](../operate/graph-rebuild-from-facts.md)). Clears dedup state for the refinalized generations (`reducer_work_deleted`, `shared_intents_reopened`, `readiness_phases_cleared`, `generations_retired`, `shared_projection_acceptance_cleared`) while leaving claimed/running/dead-letter/failed rows untouched. Reports `skipped_scopes`, `delta_active_scopes` (`reindex_requested` writes a per-repo reindex watermark for git default-branch scopes; `reindex_unsupported` for ref/other scopes), and `reindex_requests_written`.
- **`POST /admin/replay-collector-generations`:** Records bounded replay requests for collector commit failures (`collector_kind`, optional `scope_ids`, `failure_class`, `limit`).
- **`POST /admin/retire-legacy-workloads` (reducer only):** Lists or irreversibly deletes legacy name-only `workload:<name>` nodes (`{"dry_run": true|false, "limit": 1..100, "ids": [...], "reason": "..."}`; `reason` required on execute; Neo4j only, `501` otherwise; run execute in a quiet window against one reducer pod — see [Legacy Workload Retirement Runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/legacy-workload-retirement-runbook.md)).

## Public Admin Read Routes (Dead Letters & Input-Invalid Quarantine)

The public query API exposes bounded read surfaces with scoped-token enforcement (no raw failure messages or fact payloads):

- **Dead-letter query:** `POST /api/v0/admin/dead-letters/query` (MCP: `list_dead_letter_work_items`). Requires `limit` (`1..500`) and `timeout_ms` (`1..30000`); optional `failure_class`, `domain`, `scope_id`, `collector_kind`, `updated_after`, `updated_before`. Ordered by `updated_at DESC, work_item_id ASC` with `truncated`.
- **Input-invalid fact quarantine:** `POST /api/v0/admin/input-invalid-facts/query` (MCP: `list_reducer_input_invalid_facts`). Requires `scope_id`, `generation_id`, `limit` (`1..500`), `timeout_ms` (`1..30000`); optional `domain`, `fact_kind`. Ordered by `decided_at DESC, fact_id ASC, missing_field ASC`. Backed by best-effort idempotent rows in `reducer_input_invalid_facts` (`eshu_dp_reducer_input_invalid_facts_total`, `eshu_dp_reducer_input_invalid_fact_write_errors_total`).

## Related Docs

- [Telemetry Metrics](telemetry/metrics.md)
- [HTTP API Status and Admin](http-api/status-admin.md)
- [Graph Rebuild From Facts](../operate/graph-rebuild-from-facts.md)
