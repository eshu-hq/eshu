# Hosted Ops Alert Pack

Use the hosted ops alert pack when operating a Kubernetes-hosted Eshu deployment
after remote Compose and Helm rollout proof have passed. It keeps dashboard
health, queue convergence, dependency readiness, and answer completeness visible
without exposing source-specific data.

## Assets

| Asset | Purpose |
| --- | --- |
| `grafana/dashboards/eshu-hosted-operations.json` in the eshu-deploy checkout | Grafana dashboard for hosted API, MCP, ingester, resolution engine, workflow coordinator, and collector operations. |
| `observability/hosted-operations-alerts.yaml` in the eshu-deploy checkout | Standalone Prometheus rules for environments that load rule files directly. |
| `observability/hosted-operations-prometheus-rule.yaml` in the eshu-deploy checkout | Prometheus Operator `PrometheusRule` wrapper carrying the same alert intent. |
| `$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-ops-alert-pack.sh` | Static verifier for dashboard JSON, alert names, runbook annotations, bounded labels, and Helm ServiceMonitor render shape. |
| `$ESHU_DEPLOY_CHECKOUT/scripts/test-verify-hosted-ops-alert-pack.sh` | Mutation harness that proves the verifier fails closed on missing panels, missing alerts, and missing runbook annotations. |

## Dashboard Contract

The dashboard must show these bounded signals:

- hosted runtime health by `service_name` and health state;
- queue pending, retrying, failed, dead-letter, and oldest outstanding age;
- API HTTP 5xx rate and MCP tool error rate;
- Postgres query, graph query, and canonical write p99 latency;
- workflow coordinator overdue claims and oldest pending claim age;
- generation pending and failed counts for completeness drift;
- schema bootstrap Job failures;
- a debug posture panel that reminds operators to prove pprof, logs, and
  bounded readback before changing rollout or worker settings.

Panels must use bounded labels such as `service_name`, `service_namespace`,
`state`, and `collector_kind`. Do not add repository, path, source payload,
token, account, or work-item labels to dashboard queries.

## Alert Contract

The alert pack covers:

- missing hosted runtime metrics;
- dead-lettered queue work;
- sustained queue age;
- API/MCP readback completeness drift;
- stalled collector claims;
- Postgres, graph, and canonical write latency;
- degraded or stalled runtime dependency health;
- schema bootstrap failure;
- MCP tool error rate;
- status summary freshness (see below);
- source backpressure consult latency (see below).

Every alert must include `severity`, `component`, `runbook_section`, and a
`runbook` annotation that points at a concrete diagnostic check. Alert text must
not tell operators to restart broadly. It should identify the owning runtime,
status surface, metric family, or rollout proof to inspect next.

## Status Summary Alerts

Two alerts watch the status read path (#7009). They use only metrics the code
defines, and `$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-ops-alert-pack.sh` fails if a metric they
name is not defined as a quoted name in `go/`.

| Alert | Fires when | Severity |
| --- | --- | --- |
| `EshuHostedStatusSummaryStale` | `eshu_runtime_status_summary_stale` is `1` for 5 minutes: the scrape could not serve a fresh stored row for a `model_key` (`active_work_summary` or `coordinator_snapshot`). The runtime compares the row age with its own `ESHU_STATUS_SUMMARY_STALE_AFTER`, so the rule holds no copy of the bound. A stopped or failing writer shows here as a row that keeps aging. | warning |
| `EshuHostedStatusSnapshotUnavailable` | `eshu_runtime_status_snapshot_available` is `0` for 5 minutes. Status-derived gauges are omitted, so the queue and completeness alerts above cannot fire. | critical |

`EshuHostedStatusSummaryStale` is inert until `ESHU_STATUS_SUMMARY_READ_ENABLED`
is on, because the stale gauge is rendered only then. A writer that is disabled
while the reader is on also shows as stale. There is no separate writer alert:
`eshu_dp_status_summary_writer_up` is set to `0` only when the writer loop
returns, which happens when the reducer is shutting down, and the series then
disappears with the process.

`EshuHostedStatusSnapshotUnavailable` is active on default deployments. It fires
whenever the status snapshot read fails or exceeds the scrape's 2 second status
read timeout, which includes the live active-work statement when the reader flag
is off. If it fires, treat the stale alert as unreadable: a failed snapshot also
drops the stale gauge.

## Drift Audit Correctness Alerts

One alert watches the incremental drift audit denominator (#11032, Part of
#10860). It uses only metrics the reducer registers, and the deploy-side
verifier fails if a metric it names is not defined as a quoted name in `go/`.

| Alert | Fires when | Severity |
| --- | --- | --- |
| `EshuAWSDriftConsecutiveCorrectingAudits` | `eshu_dp_aws_drift_incremental_audits_total{outcome="correcting"}` increases in both the last 25h window and the preceding 25h window: two consecutive daily `aws_cloud_runtime_drift` audits each found keys the delta run would have missed. The 25h windows are the 24h audit interval plus stagger slack; the rule holds no copy of the interval. The alert needs ~50h of post-deploy history before it can first fire. Two different scopes each correcting once in adjacent windows also fires: that is the intended domain-level unit (systematic delta blindness), not a per-scope claim. | critical |

Signal: the `correcting` outcome of `eshu_dp_aws_drift_incremental_audits_total`
(the denominator; `clean` means the replay agreed, `failed` means the
reconstruction errored). Magnitude comes from
`eshu_dp_aws_drift_incremental_audit_corrections_total`. Threshold: correcting
audits on two consecutive daily audits. Destination: this hosted ops alert pack
(`observability/hosted-operations-alerts.yaml` plus the PrometheusRule wrapper
in the eshu-deploy checkout), routed by Alertmanager `severity: critical`
paging; no issue is filed anywhere. When it fires, inspect the delta
filter/diff path the audit replays (the config-anchor moves the audit exists
to correct), not the audit itself; never restart broadly to clear it.

## Reopen Breaker Chronic Parking Alerts

The periodic maintenance reopen has a storm bound (#10880, #11728). Each pass
reopens at most what keeps reopen work in flight at half the domain's pool.
Wanted rows past that budget are deferred: their partitions are written to the
durable owed set (`deferred_maintenance_reopen_owed`) in the same transaction,
and the pass increments
`eshu_dp_maintenance_reopen_parked_by_breaker_total{domain}` by the number
deferred. Later passes replay owed partitions first, oldest first. One deferring
pass is a bounded delay. A pass that defers every time is different. The wave
drops nothing, but owed replays can wait without bound (#11594). The periodic
pass records its owed rows before the backfill fan-in publishes any memo, so a
failure between the memo and the reopen commit leaves the replay owed rather
than lost (#11728). The partition-scoped (targeted) pass and
`eshu-bootstrap-index` are not covered: a failed reopen after their memo
publication can still lose that replay. A single-pass alert cannot tell a bounded delay from a
chronic one, so alert on consecutive windows that each saw deferral. `eshu_dp_maintenance_reopen_owed_partitions{domain}` and
`eshu_dp_maintenance_reopen_owed_oldest_age_seconds{domain}` show whether the
owed set is draining.

Tune two named parameters:

| Parameter | Meaning | Example |
| --- | --- | --- |
| `K` | Consecutive windows that must each show parking before the alert fires. | `3` |
| `W` | Window length. It must be longer than the gap between two maintenance passes in your deployment, or a window can hold no pass and the alert never fires. | `1h` |

Recommended rule (substitute `K*W` for the subquery range). The inner `bool`
comparison matters: a plain `> 0` filter drops the windows without parking, and
`min_over_time` would then fire on one window.

```promql
min_over_time(
  (sum by (domain) (increase(eshu_dp_maintenance_reopen_parked_by_breaker_total[1h])) > bool 0)[3h:1h]
) == 1
```

With `K=3` and `W=1h` this reads: parking in each of the last three hourly
windows, per `domain` (`deployment_mapping` or `code_import_repo_edge`).
Give the rule a `for:` of at most `W` and a `warning` severity. Treat it as a
ticket, not a page: nothing is lost while it fires, and the signal says the
reopen path is delayed, not broken.

Status: this is a recipe. It is not a shipped alert, and neither this repo nor
the eshu-deploy checkout carries it today. No `promtool` run, rule-file test, or
verifier entry covers it, so the expression has not been exercised against a
live Prometheus. The rule files and their verifier live only in eshu-deploy, so
shipping it is owed there (#11594), with a test that pins the
`> bool 0` and `min_over_time` shape. Until then, if permanent catalog churn
leaves the breaker parking every pass, nobody is watching the reopen drought.

Behavior to expect:

- A quiet fleet runs no passes, so the counter stays flat and the alert clears.
  It does not mean the catalog is healthy.
- A series that did not exist before its first park has no point for the
  earlier windows, and the inner `> bool 0` drops absent series. The subquery
  can then hold only the windows after the first park, so the rule can fire
  after fewer than `K` windows. A restart that resets the counter can also
  undercount its first window. Treat a first firing right after a restart or
  first deploy as unconfirmed until the next window.
- Magnitude comes from the `parked=` field of the
  `maintenance_reopen_circuit_breaker_open` log line, not from the counter
  alone. The same line carries `admitted=`, `budget=`, `inflight=`, and
  `owed_total=`.

When it fires, do not widen the breaker bound. Compare the
`deferred_backfill_catalog_fingerprint` lines across passes to see which input
(repositories, anchor terms, remote URLs) keeps moving, and check for
`deferred_backfill_completed_degraded` lines that show the phase-two budget
timing out. The runtime-side reasoning is in the
[backfill package README](https://github.com/eshu-hq/eshu/blob/main/go/internal/storage/postgres/backfill/README.md#reopen-storm-loop-bounded-wave-and-owed-set).

## Source Consult Cost

One alert watches the per-source reducer backpressure consult path (#10882,
#11512, #13183). It reads
`eshu_dp_reducer_admission_source_consult_duration_seconds`, which registers an
explicit `0.1` s bucket boundary so the `p95-100ms` threshold evaluates directly
on that edge (see
[Claim-Pacing Signals](../reference/telemetry/claim-pacing.md)).

| Alert | Fires when | Severity |
| --- | --- | --- |
| `EshuHostedSourceConsultLatencyHigh` | The 5-minute p95 of `eshu_dp_reducer_admission_source_consult_duration_seconds_bucket` stays above `0.1` s (100 ms) for 10 minutes, grouped by `service_name`, `source_system`, `collector_kind`, and `le`. | warning |

Shipped rule (`observability/hosted-operations-alerts.yaml` and
`observability/hosted-operations-prometheus-rule.yaml` in the eshu-deploy
checkout, `runbook_section: source-consult-cost`):

```promql
histogram_quantile(
  0.95,
  sum by (service_name, source_system, collector_kind, le) (
    rate(eshu_dp_reducer_admission_source_consult_duration_seconds_bucket[5m])
  )
) > 0.1
```

Each series carries `outcome` (`ok` or `error`) plus either `source_system`
(per-source consult on ingester admission, projector pre-write, or git
selection) or `collector_kind` (family consult at a coordinator claim grant).
Grouping by `service_name`, `source_system`, `collector_kind`, and `le` keeps
one slow source or collector family from hiding behind fast consults on another.

| Scope (#13183) | Status |
| --- | --- |
| Alert rule and verifier | Shipped in the eshu-deploy checkout (`observability/hosted-operations-alerts.yaml`, `observability/hosted-operations-prometheus-rule.yaml`, `$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-ops-alert-pack.sh`, and `go/internal/runtime/hosted_ops_source_consult_alert_test.go`). |
| `ESHU_SOURCE_BACKPRESSURE_*` thresholds and armed soak | Ops-gated and unset across deployments until fresh real-queue consult measurements, an enablement approval, and an armed soak complete. While unset, disabled consult legs emit no samples and the alert stays inert. |

When it fires after source backpressure is armed, inspect
`eshu_dp_reducer_admission_source_consult_duration_seconds` by `service_name`,
`outcome`, and `source_system` or `collector_kind`, alongside
`eshu_dp_reducer_admission_source_consult_failures_total` and
`eshu_dp_queue_source_depth`. Confirm Postgres uses
`fact_work_items_reducer_claimable_source_idx`, check
`ESHU_SOURCE_BACKPRESSURE_SIGNAL_CACHE_TTL`, and inspect visible retrying or
parked rows per source before tuning thresholds. Never restart workloads
broadly to clear it.

## Health Versus Completeness

Process health is not answer readiness. `/healthz`, `/readyz`, and Kubernetes
rollout state prove that a runtime is alive and its declared dependencies are
reachable. Completeness requires queue state, `/admin/status`,
`/api/v0/index-status`, and a bounded API or MCP read that proves indexed state
is current enough for the intended question.

Use alerts in this order during incidents:

1. Restore telemetry if `EshuHostedMetricsMissing` fires.
2. Check runtime dependency health and schema bootstrap state.
3. Check queue dead letters, oldest age, retries, and overdue claims.
4. Compare API/MCP readback and index completeness.
5. Use pprof or traces only after the owning runtime and stage are known.

## Verification

Run the focused gate before publishing alert or dashboard changes:

```bash
"$ESHU_DEPLOY_CHECKOUT/scripts/test-verify-hosted-ops-alert-pack.sh"
"$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-ops-alert-pack.sh"
helm lint "$ESHU_DEPLOY_CHECKOUT/helm/eshu"
```

Deploy assets live in the eshu-deploy checkout (`$ESHU_DEPLOY_CHECKOUT`).

Docs or navigation edits also require:

```bash
uv run --with mkdocs --with mkdocs-material --with pymdown-extensions \
  mkdocs build --strict --clean --config-file docs/mkdocs.yml
git diff --check
```
