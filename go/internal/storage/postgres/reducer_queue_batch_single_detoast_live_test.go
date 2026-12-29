// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason claim single-detoast differential and EXPLAIN proof (#11941 Pivot 1d: active_reducer_work and live_fence_keys materialize (work_item_id || '') and (COALESCE(conflict_key, scope_id) || '') AS ckey once per row while keeping scope_id plain and omitted from base so downstream Sort/WindowAgg/Incremental Sort comparisons in reps_ranked, reps, and source_heads stop re-fetching pg_toast on every comparison without spilling past default work_mem; the shipped claim hands out identical ordered ids as the derived pre-detoast claim under both plan cache modes on a verified out-of-line TOAST fixture of 600 active rows with >2,500-byte ids, reads significantly fewer shared buffers, and incurs zero temp-disk spills), gated by the ESHU_REDUCER_FAIRNESS_PROOF_DSN env Skip; Postgres only; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// singleDetoastForms pairs each shipped single-detoast projection (#11941
// Pivot 1d) with the plain projection it replaced, plus how many times the
// detoasted form occurs in each composed statement (both active_reducer_work
// and live_fence_keys project work_item_id and ckey; scope_id stays plain and
// is omitted from base so downstream tuplestores stay within work_mem). The
// counts make the derived "before" query below a verified transformation of
// the shipped query rather than a hand-copied frozen statement that can drift
// false-green.
var singleDetoastForms = []struct {
	after  string
	before string
	count  int
}{
	{"(work_item_id || '') AS work_item_id", "work_item_id", 2},
	{"(COALESCE(conflict_key, scope_id) || '') AS ckey", "COALESCE(conflict_key, scope_id) AS ckey", 2},
}

// derivePreSingleDetoastQuery derives the pre-Pivot-1d statement from the
// shipped one by undoing exactly the single-detoast projections. It fails
// unless every detoasted form occurs the expected number of times, no
// detoasted form survives the rewrite, and the statement still carries the
// downstream sort/window CTEs the differential exercises, so a future edit
// that moves or duplicates a projection breaks this guard instead of
// silently comparing the shipped query against itself.
func derivePreSingleDetoastQuery(t *testing.T, shipped string) string {
	t.Helper()
	derived := shipped
	for _, form := range singleDetoastForms {
		if got := strings.Count(derived, form.after); got != form.count {
			t.Fatalf("shipped query carries %q %d times, want %d; cannot derive the pre-detoast query",
				form.after, got, form.count)
		}
		derived = strings.ReplaceAll(derived, form.after, form.before)
	}
	for _, form := range singleDetoastForms {
		if strings.Contains(derived, form.after) {
			t.Fatalf("derived pre-detoast query still carries %q", form.after)
		}
	}
	if derived == shipped {
		t.Fatal("derived pre-detoast query is byte-identical to the shipped query")
	}
	for _, marker := range []string{
		"active_reducer_work AS MATERIALIZED (",
		"live_fence_keys AS MATERIALIZED (",
		"reps_ranked AS MATERIALIZED (",
		"source_heads AS MATERIALIZED (",
	} {
		if !strings.Contains(derived, marker) {
			t.Fatalf("derived pre-detoast query lost %q", marker)
		}
	}
	active := cteBody(derived, "active_reducer_work AS MATERIALIZED (", "stale_gate_rows AS MATERIALIZED")
	for _, want := range []string{
		"\n        work_item_id,\n",
		"\n        scope_id,\n",
		"COALESCE(conflict_key, scope_id) AS ckey",
	} {
		if !strings.Contains(active, want) {
			t.Fatalf("derived active_reducer_work missing plain projection %q:\n%s", want, active)
		}
	}
	return derived
}

// TestClaimBatchSingleDetoastShape pins #11941 Pivot 1d: active_reducer_work
// and live_fence_keys detoast work_item_id and ckey exactly once per row,
// while scope_id stays plain in active_reducer_work and is omitted from
// base's projection so downstream tuplestores do not copy a dead long
// scope_id and spill past work_mem. NULL safety rests on the schema:
// work_item_id is the primary key and scope_id is NOT NULL in
// the v1 baseline (001_baseline.sql), so COALESCE(conflict_key, scope_id) is never NULL
// and the empty-string concatenation is value-identical while forcing one
// inline detoast into the materialized tuplestore instead of a pg_toast
// re-fetch per sort comparison downstream.
func TestClaimBatchSingleDetoastShape(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"claim":  claimReducerWorkBatchQuery,
		"funnel": reducerClaimBatchFunnelQuery,
	} {
		for _, form := range singleDetoastForms {
			if got := strings.Count(query, form.after); got != form.count {
				t.Fatalf("%s carries %q %d times, want %d", name, form.after, got, form.count)
			}
		}
		active := cteBody(query, "active_reducer_work AS MATERIALIZED (", "stale_gate_rows AS MATERIALIZED")
		if active == "" {
			t.Fatalf("%s: could not slice active_reducer_work", name)
		}
		for _, want := range []string{
			"(work_item_id || '') AS work_item_id",
			"\n        scope_id,\n",
			"(COALESCE(conflict_key, scope_id) || '') AS ckey",
		} {
			if !strings.Contains(active, want) {
				t.Fatalf("%s active_reducer_work missing expected projection %q:\n%s", name, want, active)
			}
		}
		for _, forbidden := range []string{
			"\n        work_item_id,\n",
			"(scope_id || '') AS scope_id",
			"\n        COALESCE(conflict_key, scope_id) AS ckey,",
		} {
			if strings.Contains(active, forbidden) {
				t.Fatalf("%s active_reducer_work carries forbidden projection %q:\n%s", name, forbidden, active)
			}
		}
		base := cteBody(query, "base AS MATERIALIZED (", "reps_ranked AS MATERIALIZED (")
		if base == "" {
			t.Fatalf("%s: could not slice base", name)
		}
		if strings.Contains(base, "\n        w.scope_id,\n") {
			t.Fatalf("%s base must not project unused w.scope_id downstream:\n%s", name, base)
		}
		fence := cteBody(query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
		if fence == "" {
			t.Fatalf("%s: could not slice live_fence_keys", name)
		}
		for _, want := range []string{
			"(work_item_id || '') AS work_item_id",
			"(COALESCE(conflict_key, scope_id) || '') AS ckey",
		} {
			if !strings.Contains(fence, want) {
				t.Fatalf("%s live_fence_keys missing single-detoast %q:\n%s", name, want, fence)
			}
		}
		if strings.Contains(fence, "\n        COALESCE(conflict_key, scope_id) AS ckey,") {
			t.Fatalf("%s live_fence_keys still projects a plain ckey:\n%s", name, fence)
		}
	}
}

// TestClaimBatchSingleDetoastDeriveGuard is the hermetic half of the live
// differential's derivation contract: the "before" statement used live is a
// verified rewrite of the shipped statement (exact occurrence counts, no
// detoast form left, downstream CTE markers intact), never a hand copy.
func TestClaimBatchSingleDetoastDeriveGuard(t *testing.T) {
	t.Parallel()

	derived := derivePreSingleDetoastQuery(t, claimReducerWorkBatchQuery)
	// The rewrite only shrinks the detoast projections: every other byte,
	// including the lock arms and the claimed UPDATE, is the shipped text.
	wantShrink := 0
	for _, form := range singleDetoastForms {
		wantShrink += (len(form.after) - len(form.before)) * form.count
	}
	if got := len(claimReducerWorkBatchQuery) - len(derived); got != wantShrink {
		t.Fatalf("derived query shrank by %d bytes, want exactly %d (only the detoast projections)", got, wantShrink)
	}
}

// seedSingleDetoastFixture plants 600 active reducer rows whose
// work_item_id and scope_id are >2,500-byte incompressible md5-chain texts
// that PostgreSQL stores out of line, 20 rows per long scope so ckey
// partitions are wide enough to drive the reps_ranked/reps/source_heads
// sorts. Scopes 1..5 carry an explicit non-NULL >2,500-byte conflict_key
// while scopes 6..30 leave conflict_key NULL (falling back to scope_id),
// exercising both COALESCE arms on out-of-line TOAST values. The newest row
// of each scope (i > 570, one per conflict key as the live-lease unique index
// requires) is a claimed hold: scopes 1..2 carry live holds (claim_until >
// now, testing not_live_fenced = false exclusion on TOASTed keys) and scopes
// 3..30 carry expired holds (claim_until < now, testing reclaimable holds).
// The fixture fails unless pg_column_toast_chunk_id proves work_item_id and
// scope_id are stored out of line on at least 500 rows (and conflict_key on
// the explicit-key subset): a merely long-but-inline fixture would prove
// nothing about the re-fetch storm. Lengths sit just over 2,500 bytes and
// the domains stay outside fact_work_items_cross_scope_source_v5_idx
// (domain, scope_id, generation_id, status, work_item_id): incompressible
// values much longer than this exceed the 2,704-byte btree row limit on
// composite indexes that pair two long columns, before TOAST behavior is
// even reached.
func seedSingleDetoastFixture(t *testing.T, ctx context.Context, db *sql.DB) time.Time {
	t.Helper()
	t0 := time.Date(2026, time.December, 20, 0, 0, 0, 0, time.UTC)
	mustExecGateArgs(t, ctx, db, `INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT s.sid, 'cloud', 'aws', s.sid, NULL, 'aws', s.sid, $1, $1, 'active', 'gen-sd-' || i, '{}'::jsonb
FROM generate_series(1, 30) AS i
CROSS JOIN LATERAL (
    SELECT 'scope-sd-' || i || '-' ||
           (SELECT string_agg(md5((1000 + i)::text || ':' || j::text), '')
            FROM generate_series(1, 78) AS j) AS sid
) AS s`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
SELECT active_generation_id, scope_id, 'snapshot', 'fair', $1, $1, 'active', $1, NULL, '{}'::jsonb
FROM ingestion_scopes WHERE scope_id LIKE 'scope-sd-%'`, t0)
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at, claim_until, lease_owner)
SELECT w.wid, sc.scope_id, sc.active_generation_id, 'reducer',
       CASE WHEN i % 2 = 0 THEN 'deployment_mapping' ELSE 'workload_materialization' END,
       'scope',
       CASE WHEN (1 + ((i - 1) % 30)) <= 5 THEN replace(sc.scope_id, 'scope-sd-', 'ckey-sd-') END,
       CASE WHEN i > 570 THEN 'claimed' ELSE 'pending' END, 0,
       jsonb_build_object('entity_key', 'sd-' || i, 'reason', 'single-detoast', 'source_system', 'aws'),
       $1::timestamptz + make_interval(secs => i), $1::timestamptz + make_interval(secs => i),
       CASE
           WHEN i > 570 AND (1 + ((i - 1) % 30)) <= 2 THEN $1::timestamptz + interval '3 hours'
           WHEN i > 570 THEN $1::timestamptz + interval '1 hour'
       END,
       CASE WHEN i > 570 THEN 'sd-holder' END
FROM generate_series(1, 600) AS i
JOIN ingestion_scopes AS sc ON sc.active_generation_id = 'gen-sd-' || (1 + ((i - 1) % 30))
CROSS JOIN LATERAL (
    SELECT 'wi-sd-' || i || '-' ||
           (SELECT string_agg(md5((5000 + i)::text || ':' || j::text), '')
            FROM generate_series(1, 78) AS j) AS wid
) AS w`, t0)
	mustExecGateArgs(t, ctx, db, `VACUUM ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE ingestion_scopes`)
	mustExecGateArgs(t, ctx, db, `ANALYZE scope_generations`)

	var total, workToast, scopeToast, ckeyToast, minWorkLen, minScopeLen int64
	if err := db.QueryRowContext(ctx, `SELECT count(*),
    count(*) FILTER (WHERE pg_column_toast_chunk_id(work_item_id) IS NOT NULL),
    count(*) FILTER (WHERE pg_column_toast_chunk_id(scope_id) IS NOT NULL),
    count(*) FILTER (WHERE pg_column_toast_chunk_id(conflict_key) IS NOT NULL),
    min(length(work_item_id)), min(length(scope_id))
FROM fact_work_items WHERE stage = 'reducer' AND work_item_id LIKE 'wi-sd-%'`).Scan(
		&total, &workToast, &scopeToast, &ckeyToast, &minWorkLen, &minScopeLen); err != nil {
		t.Fatalf("verify TOAST fixture: %v", err)
	}
	if total < 500 || workToast < 500 || scopeToast < 500 || ckeyToast < 80 {
		t.Fatalf("fixture is not out-of-line TOASTed: rows=%d work_item_id_toasted=%d scope_id_toasted=%d conflict_key_toasted=%d, want >= 500/500/80",
			total, workToast, scopeToast, ckeyToast)
	}
	if minWorkLen <= 2500 || minScopeLen <= 2500 {
		t.Fatalf("fixture ids too short: min work_item_id=%d min scope_id=%d, want > 2500", minWorkLen, minScopeLen)
	}
	t.Logf("single-detoast fixture: rows=%d work_item_id_toasted=%d scope_id_toasted=%d conflict_key_toasted=%d min_work_len=%d min_scope_len=%d",
		total, workToast, scopeToast, ckeyToast, minWorkLen, minScopeLen)
	return t0.Add(2 * time.Hour)
}

// singleDetoastClaimIDs runs one full claim statement in a rolled-back
// transaction under the given plan cache mode and returns the claimed ids
// in hand-out order.
func singleDetoastClaimIDs(ctx context.Context, t *testing.T, db *sql.DB, query, planCacheMode string, args []any) []string {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("claim query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, fmt.Sprintf("%v", values[0]))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

// TestClaimBatchSingleDetoastMatchesPreChangeLive is the bidirectional
// EXCEPT 0/0 ordered differential for Pivot 1d: on the verified TOAST
// fixture, the shipped claim and the derived pre-detoast claim hand out
// identical ordered ids under both plan cache modes, across limits and a
// domain filter, and the funnel census still reconciles with admission.
func TestClaimBatchSingleDetoastMatchesPreChangeLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the single-detoast differential")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedSingleDetoastFixture(t, ctx, db)
	oldQuery := derivePreSingleDetoastQuery(t, claimReducerWorkBatchQuery)

	cells := []struct {
		name   string
		limit  int
		filter []string
	}{
		{"unbounded", 1000, nil},
		{"limit-1", 1, nil},
		{"limit-16", 16, nil},
		{"domain-filter", 1000, []string{"deployment_mapping"}},
	}
	var full []string
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, cell := range cells {
			args := []any{now, cell.filter, "sd-diff", now.Add(time.Minute), cell.limit}
			newIDs := singleDetoastClaimIDs(ctx, t, db, claimReducerWorkBatchQuery, mode, args)
			oldIDs := singleDetoastClaimIDs(ctx, t, db, oldQuery, mode, args)
			if !slices.Equal(newIDs, oldIDs) {
				t.Fatalf("%s/%s: hand-out diverges (want EXCEPT 0/0 and same order): only NEW = %v, only OLD = %v",
					mode, cell.name,
					staleGate11234Except(newIDs, oldIDs), staleGate11234Except(oldIDs, newIDs))
			}
			t.Logf("%s/%s: %d claimed, identical both sides", mode, cell.name, len(newIDs))
			if mode == "force_custom_plan" && cell.name == "unbounded" {
				full = newIDs
			}
		}
	}
	// 28 unfenced conflict keys (scopes 3..30; scopes 1..2 are held by live
	// leases) admit exactly one representative each; every admitted id must
	// be one of the long TOASTed ids.
	if len(full) != 28 {
		t.Fatalf("unbounded claim admitted %d rows, want 28 (one per unfenced scope conflict key)", len(full))
	}
	for _, id := range full {
		if len(id) <= 2500 {
			t.Fatalf("admitted id %q is not a long TOASTed fixture id", id)
		}
	}
	var counts [5]int64
	if err := db.QueryRowContext(ctx, reducerClaimBatchFunnelQuery, now, nil, "sd-diff", now.Add(time.Minute)).
		Scan(&counts[0], &counts[1], &counts[2], &counts[3], &counts[4]); err != nil {
		t.Fatalf("run funnel census: %v", err)
	}
	if counts[4] != int64(len(full)) {
		t.Fatalf("funnel representatives = %d, want claimed %d", counts[4], len(full))
	}
	if counts[0] != counts[4]+counts[1]+counts[2]+max(counts[3]-counts[4], 0) {
		t.Fatalf("funnel counts do not reconcile: %v", counts)
	}
}

type singleDetoastPlanStats struct {
	rootHit     int64
	factHit     int64
	factScans   int
	tempRead    int64
	tempWritten int64
	planning    float64
	execution   float64
}

type singleDetoastPlanNode struct {
	NodeType          string                  `json:"Node Type"`
	RelationName      string                  `json:"Relation Name"`
	ActualLoops       int64                   `json:"Actual Loops"`
	SharedHitBlocks   int64                   `json:"Shared Hit Blocks"`
	SharedReadBlocks  int64                   `json:"Shared Read Blocks"`
	TempReadBlocks    int64                   `json:"Temp Read Blocks"`
	TempWrittenBlocks int64                   `json:"Temp Written Blocks"`
	Plans             []singleDetoastPlanNode `json:"Plans"`
}

type singleDetoastExplainDoc struct {
	Plan          singleDetoastPlanNode `json:"Plan"`
	PlanningTime  float64               `json:"Planning Time"`
	ExecutionTime float64               `json:"Execution Time"`
}

func (n *singleDetoastPlanNode) walkFactScans(stats *singleDetoastPlanStats) {
	if n.RelationName == "fact_work_items" && n.ActualLoops > 0 && strings.Contains(n.NodeType, "Scan") {
		stats.factScans++
		stats.factHit += n.SharedHitBlocks + n.SharedReadBlocks
	}
	for i := range n.Plans {
		n.Plans[i].walkFactScans(stats)
	}
}

func singleDetoastExplain(ctx context.Context, t *testing.T, db *sql.DB, query, planCacheMode string, args []any) singleDetoastPlanStats {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	var docs []singleDetoastExplainDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain json: err=%v docs=%d", err, len(docs))
	}
	stats := singleDetoastPlanStats{
		rootHit:     docs[0].Plan.SharedHitBlocks + docs[0].Plan.SharedReadBlocks,
		tempRead:    docs[0].Plan.TempReadBlocks,
		tempWritten: docs[0].Plan.TempWrittenBlocks,
		planning:    docs[0].PlanningTime,
		execution:   docs[0].ExecutionTime,
	}
	docs[0].Plan.walkFactScans(&stats)
	return stats
}

// TestClaimBatchSingleDetoastExplainLive measures the derived pre-detoast
// claim against the shipped claim on the verified TOAST fixture under both
// plan cache modes at default work_mem (4MB). It requires at least a 20%
// root shared-buffer reduction (the pg_toast re-fetch storm removed by
// single-detoasting work_item_id and ckey), zero temp-disk spills (pinning
// that scope_id stays plain and omitted from base so materialized
// tuplestores and sorts fit in work_mem), and no wall-time regression beyond
// a coarse 1.25x runner-jitter margin.
func TestClaimBatchSingleDetoastExplainLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the single-detoast EXPLAIN proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := seedSingleDetoastFixture(t, ctx, db)
	oldQuery := derivePreSingleDetoastQuery(t, claimReducerWorkBatchQuery)
	args := []any{now, nil, "sd-explain", now.Add(time.Minute), 16}

	median := func(query, mode string) (singleDetoastPlanStats, float64) {
		// Compact fact_work_items before each side so rolled-back UPDATE
		// tuple versions from BEFORE never inflate AFTER's buffer counts.
		mustExecGateArgs(t, ctx, db, `VACUUM FULL ANALYZE fact_work_items`)
		singleDetoastExplain(ctx, t, db, query, mode, args)
		var last singleDetoastPlanStats
		execs := make([]float64, 0, 5)
		for range 5 {
			last = singleDetoastExplain(ctx, t, db, query, mode, args)
			execs = append(execs, last.execution)
		}
		slices.Sort(execs)
		return last, execs[len(execs)/2]
	}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		before, beforeMs := median(oldQuery, mode)
		after, afterMs := median(claimReducerWorkBatchQuery, mode)
		t.Logf("%s BEFORE root_shared_hit=%d fact_shared_hit=%d fact_scans=%d temp_read=%d temp_written=%d planning_ms=%.3f execution_ms=%.3f",
			mode, before.rootHit, before.factHit, before.factScans, before.tempRead, before.tempWritten, before.planning, beforeMs)
		t.Logf("%s AFTER  root_shared_hit=%d fact_shared_hit=%d fact_scans=%d temp_read=%d temp_written=%d planning_ms=%.3f execution_ms=%.3f",
			mode, after.rootHit, after.factHit, after.factScans, after.tempRead, after.tempWritten, after.planning, afterMs)
		// Significant reduction: at least 20% fewer root shared buffers.
		// The live measurement for this change was -79%; the local
		// 600-row fixture is smaller, so the gate stays at a level it clears
		// with wide margin instead of pinning the production ratio.
		if after.rootHit*5 > before.rootHit*4 {
			t.Errorf("%s: root shared hits after = %d, want at least 20%% fewer than before = %d",
				mode, after.rootHit, before.rootHit)
		}
		if after.tempWritten > 0 || after.tempRead > 0 {
			t.Errorf("%s: temp disk spill detected after single-detoast: temp_read=%d temp_written=%d, want 0/0",
				mode, after.tempRead, after.tempWritten)
		}
		if afterMs > beforeMs*1.25 {
			t.Errorf("%s: median execution after = %.3f ms exceeds 1.25x before = %.3f ms",
				mode, afterMs, beforeMs)
		}
	}
}
