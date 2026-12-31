# Correlation Admission Decisions and Stuck Reducer Queue Runbook

Use this page for two reducer-operations tasks: auditing **why correlation edges were admitted or stayed provenance-only** (`GET /api/v0/evidence/admission-decisions` / `list_admission_decisions`), and diagnosing a **stuck reducer queue** from read-only Postgres evidence.

## Correlation Admission Decisions

An admission decision **explains** a candidate; a canonical graph edge **is** product truth. Reading decisions is read-only and never creates graph edges. A canonical edge exists only when `state == "admitted"`, `canonical_write.eligible == true`, and `canonical_write.written == true` (any non-admitted decision with `canonical_write.written == true` is a bug caught by the golden audit).

### Reading Decisions

- **Surfaces:** HTTP `GET /api/v0/evidence/admission-decisions`, MCP `list_admission_decisions` (requires `local_authoritative` or higher; returns `501` on read-only profiles).
- **Required filters:** `domain`, `scope_id`, `generation_id`. Optional: `state`, `anchor_kind`, `anchor_id`, `limit` (`50` default, max `200`, `truncated`), `include_evidence=true`. Follow `recommended_next_calls` rather than whole-graph queries.
- **States (`state`, preserving domain-specific `domain_state`):** `admitted` (edge written iff eligible & written), `rejected`, `ambiguous`, `stale`, `missing_evidence`, `permission_hidden`, `unsupported`, `unsafe` (none of the non-admitted states ever write a canonical edge).
- **Redaction & permissions:** No raw payloads or secrets; evidence uses redaction-safe `source_handles` with `redaction_state` (`safe`, `redacted`, `permission_hidden`, `unsafe`) and freshness fields (`freshness_state`, `freshness_observed_at`, `freshness_cause`, `generation_id`). Scoped tokens with empty/out-of-grant selectors receive a bounded empty page without reading the store.
- **4-layer verification ladder:** Prove (1) reducer fact intent & idempotency, (2) direct graph truth, (3) API/MCP parity, and (4) golden audit (`scripts/verify/correlation-admission-audit.sh`, `go/tools/internal/admissionaudit`, `tests/fixtures/product_truth/expected/correlation_admission_golden.json`).

## Stuck Reducer Queue Runbook

When reducer queue depth stops falling, do not tune first. Run these read-only queries on the read replica with `SET statement_timeout = '30s';`:

```sql
-- 1. Depth by status
SELECT status, count(*) FROM fact_work_items GROUP BY 1 ORDER BY 1;

-- 2. Retrying breakdown by failure class
SELECT failure_class, count(*) FROM fact_work_items
WHERE status = 'retrying' GROUP BY 1 ORDER BY 2 DESC LIMIT 10;

-- 3. Poison vs. pacing (high attempts on same error = poison; low attempts on *_not_ready = dead precondition)
SELECT max(attempt_count), percentile_cont(0.5) WITHIN GROUP (ORDER BY attempt_count),
       count(*) FILTER (WHERE attempt_count > 50)
FROM fact_work_items WHERE status IN ('retrying', 'pending');

-- 4. Live churn vs. parked
SELECT min(last_attempt_at), max(last_attempt_at),
       min(next_attempt_at), max(next_attempt_at), min(created_at)
FROM fact_work_items WHERE status = 'retrying';

-- 5. Pending age and fan-out reopens (ReopenSucceeded / ReopenHolderDetailed reset attempt_count=0)
SELECT domain, count(*) AS pending_n,
       count(*) FILTER (WHERE reopened_at IS NOT NULL) AS reopened_n,
       count(*) FILTER (WHERE last_attempt_at IS NOT NULL) AS had_prior_attempt,
       min(created_at) AS oldest_created, max(reopened_at) AS newest_reopen
FROM fact_work_items WHERE status = 'pending' GROUP BY 1 ORDER BY 2 DESC LIMIT 10;

-- 6. Requeue reason breakdown
SELECT COALESCE(last_requeue_reason, 'legacy_unclassified') AS reason, status, count(*)
FROM fact_work_items WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY 1, 2 ORDER BY 1, 2;

-- 7. Winners dirty-staging, re-mark multiplicity (avg_ver >= 3 = re-mark amplification), and watermark lag
SELECT count(*) AS dirty_staging_rows FROM supply_chain_impact_winners_dirty_staging;
SELECT kind, source, count(*) AS queued_keys, round(avg(dirty_version)::numeric, 1) AS avg_ver,
       max(dirty_version) AS max_ver
FROM supply_chain_impact_winners_dirty_log GROUP BY 1, 2 ORDER BY 3 DESC;
SELECT materialized_at, now() - materialized_at AS lag
FROM supply_chain_impact_winners_materialization WHERE singleton = 1;
```

### Interpreting Queue Shapes and Known Producers

| Shape | Meaning and next step |
| --- | --- |
| `claimed` + `running` ~ 0, large `pending` | Workers not claiming — check pod restarts and claim/lease path. |
| Large `retrying`, low attempts, `*_not_ready` | Missing/stalled precondition — check the waited-on producer below. |
| Large `retrying`, climbing attempts on timeout | Read path dying at scale (`SQLSTATE 57014`) — fix query/routing cost, not timeout. |
| Dominating `last_requeue_reason` | `retry_backoff` -> poison/hot handler error; `readiness_wait` -> dead precondition; `waiting_wake` -> check `eshu_dp_reducer_waiting_wake_total{site,outcome}`; `cross_scope_replay`/`fanout_holder` -> producer ACK debt; `maintenance_reopen`/`admin_*` -> unexpected reopen loop; `legacy_unclassified` -> missing stamp writer. |

Known producers:
- `advisory_group_winners_watermark_not_ready`: check `supply_chain_impact_winners_materialization.materialized_at` twice minutes apart (stalled or trailing wall pace = maintainer starvation).
- `workload_materialization_resolution_not_ready`: join to `relationship_generations` (`deployment_mapping` producer).
- `supply_chain_impact_fanout_failed`: inspect `failure_details` for `57014` statement timeout on holder fan-out reads.

### Hard Rules and Safe Remediation

- Never delete stuck rows; park to `dead_letter` only after proving the precondition is permanently unsatisfiable (producer dead, key superseded, generation retired) and reviewing the exact predicate.
- Never raise statement timeouts/retry budgets or cut workers/batch size to mask a cost defect.
- Prove query fixes with before/after `EXPLAIN (ANALYZE, BUFFERS)` at representative mass, maintainer fixes with watermark pace gaining on wall time, and retry fixes with the failing class trending to zero and zero new dead letters. Replay dead letters only after the path fix lands.

## Related Docs

- [Evidence and Supply-Chain Routes](../reference/http-api/evidence-and-supply-chain.md#admission-decisions)
- [Freshness and Convergence](freshness-convergence.md)
- [MCP Tool Contract Matrix](../reference/mcp-tool-contract-matrix.md)
