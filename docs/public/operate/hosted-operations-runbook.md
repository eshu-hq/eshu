# Hosted Operations, Onboarding, and Alert Pack Runbook

Use this runbook to take hosted Eshu from remote Compose proof through Kubernetes/EKS rollout, onboard project teams safely, and operate steady-state alerts. Preserve this proof order:

```text
remote Compose render/proof -> API and MCP proof -> Helm render -> Kubernetes
rollout -> GitOps or EKS promotion -> team onboarding -> steady-state operations
```

Never promote a deployment on green pods alone; require process health, dependency readiness, queue/completeness evidence, and a bounded API or MCP readback.

## Minimum Hosted Rollout Checklist

1. **Prove Compose shape and live governance:** Render and run remote Compose proof from a private operator environment (`docker compose --env-file "${ESHU_DEPLOY_CHECKOUT}/.env.remote-e2e.example" -f "${ESHU_DEPLOY_CHECKOUT}/compose/docker-compose.remote-e2e.yaml" config`, `scripts/tests/test-remote-e2e-hosted-compose-render.sh`, `scripts/verify/hosted-governance-remote-compose-proof.sh --runtime`). Record only aggregate evidence (commit, profiles, health, workflow terminal states, queue counts/dead letters, fact counts, backend/schema state).
2. **Prove API and MCP usability:** Verify `/healthz`, `/readyz`, `/admin/status` (no unexpected retries/failures/dead letters), `/api/v0/index-status`, and one bounded MCP read against the MCP endpoint (not the API endpoint; see [Connect MCP](../mcp/index.md)):
   ```bash
   curl -fsS "$ESHU_SERVICE_URL/healthz"
   curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" "$ESHU_SERVICE_URL/readyz"
   curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" "$ESHU_SERVICE_URL/admin/status"
   curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" "$ESHU_SERVICE_URL/api/v0/index-status"
   ```
3. **Render Helm before cluster changes:** Run `helm template eshu "$ESHU_DEPLOY_CHECKOUT/helm/eshu" --namespace eshu -f values.eshu.yaml` and `"$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-helm-rollout-proof.sh" --out-dir .proof/helm-install --namespace eshu --release eshu --values values.eshu.yaml`.
4. **Install/upgrade Kubernetes and verify rollout:** Run `helm upgrade --install eshu "$ESHU_DEPLOY_CHECKOUT/helm/eshu" --namespace eshu -f values.eshu.yaml`, confirm rollouts (`deployment/eshu-api`, `deployment/eshu-mcp-server`, `statefulset/eshu`, `deployment/eshu-resolution-engine`), and repeat the API/MCP completeness proof before onboarding teams.
5. **Promote GitOps deliberately:** Review rendered Argo CD overlays, ensure Postgres and Neo4j come up before Eshu workloads, and keep secrets in the platform secret manager.

## Team Onboarding (`eshu hosted-onboard`)

`eshu hosted-onboard` replaces hand-editing Helm `repoSync` rules by validating a narrow repository scope, running staged `hosted-setup` checks (`/healthz`, `/readyz`, index readiness, MCP tools, bounded query), and emitting a share-safe redacted artifact (exits non-zero unless the bounded first-answer query succeeds):

```bash
export ESHU_SERVICE_URL=https://eshu.example.com
export ESHU_API_KEY=...   # read from env, never printed into the artifact

eshu hosted-onboard --team payments \
  --repo acme/payments-api --repo acme/payments-worker \
  --platform claude --out onboarding-payments.md
# Or narrow prefix: --repo-pattern '^acme/payments-'  (JSON: --format json)
# Broad globs ('acme/*', '*', '.*', or empty rules) fail closed unless --confirm-broad is passed.
```

- **Artifact contents:** Redacted API and MCP (`<base>/mcp/message`) URLs, token **source name** (`ESHU_API_KEY` — never the value), narrow/broad/confirmed scope classification, index/queue state (`ready`, `building`, `stale`, `empty`), observed repositories, catalog-backed starter playbooks (`service_story_citation@1.0.0`, `repository_code_topic_investigation@1.0.0`, `documentation_truth_citation@1.0.0`), and next steps for any failing stage.
- **Authorization boundary:** A single shared bearer token is **not** tenant isolation (every holder reads every indexed repo). Mount `ESHU_SCOPED_TOKENS_FILE` (token hashes mapped to tenant/workspace/repo/source grants; fails closed if malformed) for per-team isolation. Always declare the active auth posture in onboarding artifacts ([Hosted Governance Posture](hosted-governance.md), [User Management Runbook](first-run-setup-and-sso.md#current-boundary-and-public-safe-rules)).

## Steady-State Checklist and Incident Signal Order

Daily / post-upgrade checks: runtime `/healthz`, `/readyz`, `/admin/status`, `/metrics`; `/api/v0/index-status` completeness; queue depth/oldest age/retries/dead letters; Neo4j reachability and schema state; Postgres backups, restore proof (`scripts/verify/hosted-backup-restore-proof.sh`), and connection budgets; narrow repo sync rules; governance posture; MCP client end-to-end check; dashboards filtered by `service_name` and `service_namespace`.

Incident triage order (never restart broadly, widen scope, lower workers, or switch graph backends before classifying failure):
1. Process health & dependency readiness (`/healthz`, `/readyz`)
2. `/admin/status` on the owning runtime
3. Queue depth, oldest age, retries, failures, dead letters
4. `/api/v0/index-status`, repo coverage, or MCP readback
5. Metrics (`service_name`/`service_namespace`) to locate service, phase, and backlog
6. Structured logs (`scope_id`, `generation_id`, `work_item_id`, `domain`, `failure_class`)
7. Traces or private `pprof` only once service and stage are pinned

Upgrade/rollback note: rollback is not a database restore; if only the graph volume is lost, recreate the graph volume, reapply schema, and rebuild from Postgres facts ([Rebuild the Graph from Facts](graph-rebuild-from-facts.md)).

## Hosted Ops Alert Pack

Assets in `$ESHU_DEPLOY_CHECKOUT`: `grafana/dashboards/eshu-hosted-operations.json`, `observability/hosted-operations-alerts.yaml`, `observability/hosted-operations-prometheus-rule.yaml`, and `scripts/{test-,}verify-hosted-ops-alert-pack.sh`. Every alert requires `severity`, `component`, `runbook_section`, and concrete `runbook` annotations using low-cardinality labels (`service_name`, `service_namespace`, `state`, `collector_kind`; never repos, paths, accounts, tokens, or work items).

### Key Hosted Alerts

| Alert | Severity | Condition and operator action |
| --- | --- | --- |
| `EshuHostedMetricsMissing`, queue dead letters/age, completeness drift, stalled claims, DB/graph/write latency, dependency health, schema bootstrap failure, MCP error rate | warning / critical | Follow incident signal order: restore telemetry first, then dependency/schema health, queue/claims, readback completeness, then pprof/traces. |
| `EshuHostedStatusSummaryStale` | warning | `eshu_runtime_status_summary_stale == 1` for 5m (active only when `ESHU_STATUS_SUMMARY_READ_ENABLED=true`). Check reducer status-summary writer. |
| `EshuHostedStatusSnapshotUnavailable` | critical | `eshu_runtime_status_snapshot_available == 0` for 5m (status snapshot failed or exceeded 2s scrape timeout; stale alert unreadable while active). |
| `EshuAWSDriftConsecutiveCorrectingAudits` | critical | `eshu_dp_aws_drift_incremental_audits_total{outcome="correcting"}` increases in two consecutive 25h windows (~50h post-deploy minimum; magnitude in `..._corrections_total`). Inspect the delta filter/diff path, not the audit itself. |
| `EshuHostedSourceConsultLatencyHigh` | warning | 5m p95 of `eshu_dp_reducer_admission_source_consult_duration_seconds_bucket` > `0.1` s (100 ms) for 10m by `service_name`, `source_system`, `collector_kind`, `le` (inert while `ESHU_SOURCE_BACKPRESSURE_*` is unset). Verify `fact_work_items_reducer_claimable_source_idx`, `ESHU_SOURCE_BACKPRESSURE_SIGNAL_CACHE_TTL`, and `eshu_dp_queue_source_depth`. |
| Reopen breaker chronic parking *(recipe, not yet shipped in alert files)* | warning | `min_over_time((sum by (domain) (increase(eshu_dp_maintenance_reopen_parked_by_breaker_total[1h])) > bool 0)[3h:1h]) == 1` (`K=3`, `W=1h`). Inspect `deferred_backfill_catalog_fingerprint` churn, `deferred_backfill_completed_degraded`, and `eshu_dp_maintenance_reopen_owed_*` gauges; do not widen the breaker bound. |

Verify alert/dashboard changes with `"$ESHU_DEPLOY_CHECKOUT/scripts/test-verify-hosted-ops-alert-pack.sh"`, `"$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-ops-alert-pack.sh"`, and `helm lint "$ESHU_DEPLOY_CHECKOUT/helm/eshu"`.

## Public Artifact Rules

Never include raw tokens, provider keys, cloud credentials, private keys, signed URLs, private hostnames/domains/paths, raw prompts/provider payloads, or private env files in public docs, issues, PRs, onboarding artifacts, logs, metrics, or status payloads.

## Related Docs

- [Service Runtimes](../deployment/service-runtimes.md)
- [Health Checks and Telemetry](health-checks.md)
- [Hosted Governance Posture](hosted-governance.md)
- [Tuning and Sizing Playbook](health-checks.md#default-footprint-and-sizing)
- [Helm Quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md)
- [Upgrade and Rollback](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/upgrades-rollbacks.md)
