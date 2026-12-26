# Vulnerability Intelligence and Go Reachability Operations

This runbook covers three vulnerability-pipeline operator procedures: one-shot **Go reachability planning**, triaging **vulnerability sources held stale** by the destructive-successor guard, and governing the **NVD 2.0 JSON feed transport** and historical baseline loader.

## Go Reachability One-Shot Operator Plan

`eshu-workflow-coordinator plan-go-reachability-scope` plans one repository out of rotation through `reachability.Plan` and open-target admission (`go-modules-operator-<request-id>`, `trigger_kind="operator_recovery"`). Steady-state rotation remains default.

- **When not to fire:** Never fire if an open `workflow_work_items` row exists for `go-reachability://<source_key>`, never fire to test the tool, never fire in prod without prior non-prod proof, and never re-fire with a new `--request-id` to retry `auth_denied`, OOM, or partial-generation failures.
- **Required flags:** `--instance-id` (enabled, claims-enabled, `derive_from_go_modules` on), `--repository-id` (`source_key`, e.g., `repository:r_efdfb126`), `--request-id` (idempotency token, non-timestamp-only; same ID is an exact no-op), `--requested-by`, `--reason` (audit log only). Optional `--dry-run` checks eligibility and fence with zero writes (does not consult open-target admission).
- **Outcomes & exit codes:** `planned` (`0`), `already_open` (`0` — also returned when a tenant boundary denies the scope, so check grants first), `dry_run` (`0`), `not_eligible` (`1`: `repository_not_found`, `no_active_generation`, `no_go_module_or_evidence`, `unsupported_remote`, `missing_commit`), invocation/store failure (`2`).
- **Sequence & slot-day behavior:** (1) Dry-run first and save JSON, (2) run an in-cluster Job at the pinned coordinator digest/role, (3) verify audit log `workflow coordinator planned go reachability scope for operator request` + `EXPLAIN (ANALYZE, BUFFERS)` of the single-repo read, (4) verify `workflow_work_items` and terminal evidence. On slot day: open runs skip (`target_already_planned`), completed runs re-scan under the scheduled key (capture operator evidence promptly while `v0.1.0` partial-generation TrustedDeletion applies), failed runs admit normally.

## Vulnerability Source Held Stale (Destructive-Successor Guard)

Fires when `eshu_dp_ingestion_successor_held_stale_scopes > 0` for `collector_kind="vulnerability_intelligence"`: 3+ consecutive collections were refused by the destructive-successor guard, leaving the active generation aging.

- **Whole-fetch attestation (`TrustedDeletion`):** Set only when every request succeeded without truncation (OSV: no page token; NVD: all pages to `totalResults`; KEV: version + declared count; EPSS: OK, total == rows, offset 0; empty/null/error never whole). Proven-whole fetches pass any shrink; unproven shrinks that empty a scope or drop below half of prior facts are refused and retried.
- **Multi-replica gauge caveats:** Gauge is process-local (`max` is lower bound, `sum` is upper bound; restarts clear it; cross-replica holds can leave a phantom hold on replica A). Always trust the `stage=successor_held_stale` commit log for the exact scope set.
- **Triage:**
  1. Find scope, refused generation, and `consecutive_refusals` in `stage=successor_held_stale` logs, plus rule (`empty` or `collector_ratio`) on `successor_guard` (`eshu_dp_ingestion_successor_guard_decisions_total{outcome="refused"}`, `eshu_runtime_refresh_skipped_by_reason_total{reason="destructive_successor_refused"}`).
  2. Query `vulnerability_source_states` (`freshness_state`, `terminal_status`, `last_error_class`, `result_count`, `warning_count`, `last_attempt_at`, `last_success_at`). Refused host commits stamp `partial` + `destructive_successor_refused` while preserving `last_success_at` (`eshu_dp_vulnerability_source_state_refused_commits_total`).
  3. Non-zero `warning_count` points to snapshot `warning_code` (`osv_next_page_token`, `osv_result_count_mismatch`, `osv_blank_vulnerability_id`, `osv_response_invalid`, `kev_count_mismatch`, `kev_response_invalid`, `epss_total_mismatch`, `epss_response_invalid`). Zero `warning_count` means either cache replay (`offline` / `UseCachedOnFetchError`, which never attests) or an older collector lacking attestation.
- **Action (no operator bypass flag):** Keep the hold if upstream truncates; disable cache replay or fix fetch errors if replaying cache; upgrade the collector if it lacks `trusted_deletion` attestation. A whole fetch clears the hold automatically.

## NVD 2.0 Feed Transport and Historical Baseline Controls

The NVD 2.0 JSON feed is a secondary transport gated by top-level `nvd_feed_transport` (default `off`; unknown values fail closed to `off`; never auto-flips). Once caught up, windows automatically resume the primary API walk. Check NIST's feed retirement status before enabling.

### 3 AM Signals (`transport` = `api` | `feed` | `unknown`)

- `eshu_dp_vulnerability_nvd_window_claims_total{transport,outcome}` (satellite stamps `nvd_window_transport`; pre-satellite host failures and overflowed >256 pending stash entries are uncounted), `..._window_cursor_advance_total{transport,outcome=advanced|held}`, `..._window_claim_duration_seconds`, `..._cursor_lag_seconds{source,transport}`, `..._feed_age_seconds{source}`.
- Guard/fallback counters: `..._feed_guard_trips_total{failure_class=nvd_feed_year_stale|nvd_feed_group_oversize|nvd_feed_probe_failed|other}`, `..._feed_deadline_short_total` (<150s remaining -> API), `..._feed_sha256_mismatch_total` (retryable), `..._feed_meta_unavailable_total` (sustained rate -> feed gone).

### Trip Lines and Closing the Trip Latch

Page and flip `nvd_feed_transport` off when either trips (NVD-proxy dirty rows = post-enable dirty-log rows with `CVE-` `advisory_id`):
- `> 15,000` NVD-proxy dirty rows/hour in two consecutive hourly samples, OR
- Oldest dirty-log row `> 96 h` (compared against your pre-enable baseline).

Re-enable only after oldest dirty-log age stays `< 48 h` for **six consecutive quiet hourly samples**, then close the durable latch with an admin token via `POST /api/v0/admin/nvd-baseline-trip/close` (`{"baseline_run_id", "reason", "actor"}`): `200` (`closed` or `nothing_to_close`), `422` (`refused` — fewer than 6 quiet samples; `eshu_dp_nvd_baseline_trip_transitions_total{transition="close_refused"}`), `409` (CAS conflict — retry), `400`/`403`.

### Pausing and Resuming the Historical Baseline Loader

Backed by `vulnerability_nvd_baseline_controls` (migration 551); holds strictly at the stored checkpoint (`reason="baseline_paused"`):

```bash
eshu admin nvd-baseline pause  --run-id <baseline-run-id> --reason "keyed winners latency elevated" --actor <operator-id>
eshu admin nvd-baseline status --run-id <baseline-run-id>
eshu admin nvd-baseline resume --run-id <baseline-run-id> --reason "keyed winners latency recovered" --actor <operator-id>
```

HTTP equivalents: `POST /api/v0/admin/nvd-baseline/{pause,resume}` and `GET /api/v0/admin/nvd-baseline/status?baseline_run_id=<id>`. Metrics: `eshu_dp_nvd_baseline_paused`, `eshu_dp_nvd_baseline_plan_holds_total{reason="baseline_paused"}`, `eshu_dp_nvd_baseline_control_transitions_total{action="paused"|"resumed"}`.

## Related Pages

- [Service Runtimes](../deployment/service-runtimes.md)
- [Standalone Vulnerability Scanner Boundary](../reference/standalone-vulnerability-scanner-boundary.md)
- Standalone [`eshu-workflow`](https://github.com/eshu-hq/eshu-workflow) repository
