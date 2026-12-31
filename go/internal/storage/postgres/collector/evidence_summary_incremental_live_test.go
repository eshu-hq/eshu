// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12925 disposable PostgreSQL 18 differential proof that the incremental collector evidence refresh matches the full resweep over new scopes, a superseding active generation, reducer facts behind fact_work_items, collector instance changes behind workflow_work_items, clean_scan to source_facts, a deactivated scope, a generation activated_at bump with a tombstone, and quiet scopes whose rows keep their xmin; a fact change with no work-item or generation signal is missed by the incremental refresh and reconciled by the next full resweep, which advances both watermarks; isolated schema per test
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// incrementalLiveDSN returns the live DSN or skips the test.
func incrementalLiveDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12925 incremental collector evidence proof")
	}
	return dsn
}

// summaryQueryer is the read surface shared by *sql.Conn and *sql.Tx.
type summaryQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// snapshotCollectorEvidenceSummary returns every summary row's semantic
// columns (materialized_at excluded) keyed and sorted for comparison.
func snapshotCollectorEvidenceSummary(ctx context.Context, t *testing.T, q summaryQueryer) []string {
	t.Helper()
	rows, err := q.QueryContext(ctx, `SELECT scope_id, generation_id, collector_kind, evidence_source,
  source_system, collector_instance_id, observation_count, last_observed_at, last_ingested_at
FROM collector_evidence_summary
ORDER BY scope_id, generation_id, evidence_source, source_system`)
	if err != nil {
		t.Fatalf("snapshot summary: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var scope, gen, kind, source, system, inst string
		var count int64
		var observed, ingested time.Time
		if err := rows.Scan(&scope, &gen, &kind, &source, &system, &inst, &count, &observed, &ingested); err != nil {
			t.Fatalf("scan summary: %v", err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%s|%s", scope, gen, kind, source, system, inst,
			count, observed.UTC().Format(time.RFC3339), ingested.UTC().Format(time.RFC3339)))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate summary: %v", err)
	}
	return out
}

// fullResweepOracle runs the shipped full resweep inside a transaction,
// snapshots the result, and rolls back, so the oracle never changes state.
func fullResweepOracle(ctx context.Context, t *testing.T, conn *sql.Conn, stamp time.Time) []string {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin oracle tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, rebuildCollectorEvidenceSummarySQL, stamp); err != nil {
		t.Fatalf("oracle full resweep: %v", err)
	}
	return snapshotCollectorEvidenceSummary(ctx, t, tx)
}

func withoutScope(rows []string, scope string) []string {
	return slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return strings.HasPrefix(r, scope+"|") })
}

func onlyScope(rows []string, scope string) []string {
	return slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return !strings.HasPrefix(r, scope+"|") })
}

func summaryXmins(ctx context.Context, t *testing.T, conn *sql.Conn, scope string) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, `SELECT xmin::text FROM collector_evidence_summary
WHERE scope_id = $1 ORDER BY evidence_source, source_system`, scope)
	if err != nil {
		t.Fatalf("read xmin: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			t.Fatalf("scan xmin: %v", err)
		}
		out = append(out, x)
	}
	return out
}

func readWatermarks(ctx context.Context, t *testing.T, conn *sql.Conn) (time.Time, time.Time) {
	t.Helper()
	var mat, full time.Time
	if err := conn.QueryRowContext(ctx, `SELECT
  (SELECT materialized_at FROM collector_evidence_summary_materialization WHERE singleton = 1),
  (SELECT full_materialized_at FROM collector_evidence_summary_full_materialization WHERE singleton = 1)`).Scan(&mat, &full); err != nil {
		t.Fatalf("read watermarks: %v", err)
	}
	return mat.UTC(), full.UTC()
}

// incrementalFixture seeds scopes and changes them after an initial full
// resweep. at offsets are relative to statusSemanticsAsOf.
type incrementalFixture struct {
	ctx  context.Context
	t    *testing.T
	conn *sql.Conn
}

func (f incrementalFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.conn.ExecContext(f.ctx, query, args...); err != nil {
		f.t.Fatalf("seed: %v\n%s", err, query)
	}
}

func incAt(offset time.Duration) time.Time { return statusSemanticsAsOf.Add(offset) }

func (f incrementalFixture) scope(id, kind, gen string, ts time.Duration) {
	f.t.Helper()
	f.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, $2, $1, $3, $3, 'active', NULL, '{}'::jsonb)`, id, kind, incAt(ts))
	f.generation(gen, id, ts)
	f.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, id, gen)
}

func (f incrementalFixture) generation(gen, scope string, ts time.Duration) {
	f.t.Helper()
	f.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at,
  ingested_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3, 'active', '{}'::jsonb)`, gen, scope, incAt(ts))
}

func (f incrementalFixture) fact(id, scope, gen, kind string, ts time.Duration) {
	f.t.Helper()
	f.exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'git', $1, $5, $5, false)`, id, scope, gen, kind, incAt(ts))
}

func (f incrementalFixture) workflowItem(id, kind, scope, gen, inst string, ts time.Duration) {
	f.t.Helper()
	f.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind,
  collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id,
  generation_id, status, created_at, updated_at)
VALUES ($1, 'run-12925', $2, $3, 'git', $4, 'au', 'run-12925', $5, 'completed', $6, $6)`,
		id, kind, inst, scope, gen, incAt(ts))
}

func (f incrementalFixture) factWorkItem(id, scope, gen string, ts time.Duration) {
	f.t.Helper()
	f.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
  status, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', 'workload_identity', 'succeeded', $4, $4)`, id, scope, gen, incAt(ts))
}

// TestCollectorEvidenceIncrementalRefreshMatchesFullResweepLive is the #12925
// differential: after an initial full resweep and a set of changes, one
// incremental refresh must leave collector_evidence_summary equal to what the
// full resweep would produce for every scope whose change is visible to a
// dirty-scope signal, must not rewrite quiet rows, and must advance only the
// materialized_at watermark. The one change with no signal (inc-missed) stays
// stale until the next full resweep, which reconciles it.
func TestCollectorEvidenceIncrementalRefreshMatchesFullResweepLive(t *testing.T) {
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, incrementalLiveDSN(t))
	f := incrementalFixture{ctx: ctx, t: t, conn: conn}
	base := -3 * time.Hour
	f.exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ('run-12925', 'schedule', 'running', $1, $1)`, incAt(-4*time.Hour))
	for _, s := range []struct{ id, kind, gen string }{
		{"inc-quiet", "git", "q1"},
		{"inc-reducer", "git", "r1"},
		{"inc-instance", "git", "i1"},
		{"inc-clean", "oci_registry", "c1"},
		{"inc-super", "git", "s1"},
		{"inc-deact", "git", "d1"},
		{"inc-gen-ts", "git", "t1"},
		{"inc-missed", "git", "m1"},
	} {
		f.scope(s.id, s.kind, s.gen, base)
	}
	f.fact("f-q1-a", "inc-quiet", "q1", "file", base)
	f.fact("f-q1-b", "inc-quiet", "q1", "file", base)
	f.workflowItem("w-q1", "git", "inc-quiet", "q1", "inst-q", base)
	f.fact("f-r1-a", "inc-reducer", "r1", "file", base)
	f.fact("f-i1-a", "inc-instance", "i1", "file", base)
	f.workflowItem("w-i1-old", "git", "inc-instance", "i1", "inst-old", base)
	f.fact("f-s1-a", "inc-super", "s1", "file", base)
	f.fact("f-d1-a", "inc-deact", "d1", "file", base)
	f.fact("f-t1-a", "inc-gen-ts", "t1", "file", base)
	f.fact("f-t1-b", "inc-gen-ts", "t1", "file", base)
	f.fact("f-m1-a", "inc-missed", "m1", "file", base)

	store := NewCollectorEvidenceSummaryStore(connExecQueryer{conn: conn})
	if err := store.RebuildAllCollectorEvidence(ctx, incAt(0)); err != nil {
		t.Fatalf("initial full resweep: %v", err)
	}
	quietXmins := summaryXmins(ctx, t, conn, "inc-quiet")
	missedBefore := onlyScope(snapshotCollectorEvidenceSummary(ctx, t, conn), "inc-missed")

	changed := 30 * time.Second
	// New scope with old timestamps: dirty only because it has no summary row.
	f.scope("inc-new", "aws", "n1", -5*time.Hour)
	f.fact("f-n1-a", "inc-new", "n1", "aws_resource", -5*time.Hour)
	// Reducer fact behind a fact work item.
	f.fact("f-r1-red", "inc-reducer", "r1", "reducer_workload_identity", changed)
	f.factWorkItem("fw-r1", "inc-reducer", "r1", changed)
	// New collector instance behind a workflow work item.
	f.workflowItem("w-i1-new", "git", "inc-instance", "i1", "inst-new", changed)
	// clean_scan -> source_facts.
	f.fact("f-c1-a", "inc-clean", "c1", "file", changed)
	f.factWorkItem("fw-c1", "inc-clean", "c1", changed)
	// Superseding generation with old timestamps: dirty because the new
	// (scope, generation) has no summary row; s1 rows must be pruned.
	f.exec(`UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 's1'`)
	f.generation("s2", "inc-super", -5*time.Hour)
	f.fact("f-s2-a", "inc-super", "s2", "file", -5*time.Hour)
	f.fact("f-s2-b", "inc-super", "s2", "file", -5*time.Hour)
	f.exec(`UPDATE ingestion_scopes SET active_generation_id = 's2' WHERE scope_id = 'inc-super'`)
	// Deactivated scope: rows must be pruned with no fact read.
	f.exec(`UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = 'inc-deact'`)
	// Tombstone plus a generation activated_at bump.
	f.exec(`UPDATE fact_records SET is_tombstone = TRUE WHERE fact_id = 'f-t1-b'`)
	f.exec(`UPDATE scope_generations SET activated_at = $1 WHERE generation_id = 't1'`, incAt(changed))
	// A fact with no work-item or generation signal: the documented miss class.
	f.fact("f-m1-b", "inc-missed", "m1", "file", changed)

	oracle := fullResweepOracle(ctx, t, conn, incAt(90*time.Second))
	if err := store.RefreshChangedCollectorEvidence(ctx, incAt(time.Minute), incAt(-2*time.Minute)); err != nil {
		t.Fatalf("incremental refresh: %v", err)
	}
	got := snapshotCollectorEvidenceSummary(ctx, t, conn)

	if !slices.Equal(withoutScope(got, "inc-missed"), withoutScope(oracle, "inc-missed")) {
		t.Fatalf("incremental refresh diverges from the full resweep:\n got %v\nwant %v", got, oracle)
	}
	for _, want := range []string{
		"inc-new|n1|aws|source_facts|git||1|",
		"inc-reducer|r1|git|reducer_facts|git||1|",
		"inc-instance|i1|git|source_facts|git|inst-new|1|",
		"inc-clean|c1|oci_registry|source_facts|git||1|",
		"inc-super|s2|git|source_facts|git||2|",
		"inc-gen-ts|t1|git|source_facts|git||1|",
	} {
		if !slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, want) }) {
			t.Fatalf("incremental refresh missing %q:\n%v", want, got)
		}
	}
	for _, gone := range []string{"inc-super|s1|", "inc-deact|", "inc-clean|c1|oci_registry|clean_scan|"} {
		if slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, gone) }) {
			t.Fatalf("incremental refresh kept stale row %q:\n%v", gone, got)
		}
	}
	if gotMissed := onlyScope(got, "inc-missed"); !slices.Equal(gotMissed, missedBefore) {
		t.Fatalf("inc-missed changed with no dirty signal: got %v want %v (unchanged)", gotMissed, missedBefore)
	}
	if slices.Equal(onlyScope(oracle, "inc-missed"), missedBefore) {
		t.Fatal("fixture error: the full resweep oracle must see the inc-missed change")
	}
	if x := summaryXmins(ctx, t, conn, "inc-quiet"); !slices.Equal(x, quietXmins) {
		t.Fatalf("quiet scope rows rewritten: xmin %v -> %v", quietXmins, x)
	}
	mat, full := readWatermarks(ctx, t, conn)
	if !mat.Equal(incAt(time.Minute)) || !full.Equal(incAt(0)) {
		t.Fatalf("watermarks after incremental = (%s, %s), want materialized_at advanced only (%s, %s)", mat, full, incAt(time.Minute), incAt(0))
	}

	// Replay: a second incremental refresh over the same window is a no-op
	// for row versions.
	allXmins := summaryXmins(ctx, t, conn, "inc-reducer")
	if err := store.RefreshChangedCollectorEvidence(ctx, incAt(time.Minute), incAt(-2*time.Minute)); err != nil {
		t.Fatalf("replay incremental refresh: %v", err)
	}
	if x := summaryXmins(ctx, t, conn, "inc-reducer"); !slices.Equal(x, allXmins) {
		t.Fatalf("replayed incremental refresh rewrote converged rows: xmin %v -> %v", allXmins, x)
	}

	// The full backstop reconciles the missed change and advances both
	// watermarks.
	if err := store.RebuildAllCollectorEvidence(ctx, incAt(90*time.Second)); err != nil {
		t.Fatalf("backstop full resweep: %v", err)
	}
	if after := snapshotCollectorEvidenceSummary(ctx, t, conn); !slices.Equal(after, oracle) {
		t.Fatalf("full backstop result != oracle:\n got %v\nwant %v", after, oracle)
	}
	mat, full = readWatermarks(ctx, t, conn)
	if !mat.Equal(incAt(90*time.Second)) || !full.Equal(incAt(90*time.Second)) {
		t.Fatalf("watermarks after full = (%s, %s), want both %s", mat, full, incAt(90*time.Second))
	}
	lastFull, ok, err := store.LastFullCollectorEvidenceMaterializedAt(ctx)
	if err != nil || !ok || !lastFull.Equal(incAt(90*time.Second)) {
		t.Fatalf("LastFullCollectorEvidenceMaterializedAt = (%s, %v, %v), want (%s, true, nil)", lastFull, ok, err, incAt(90*time.Second))
	}
}

// TestLastFullCollectorEvidenceMaterializedAtEmptyLive: before any full
// resweep the full watermark reports ok=false, so the maintainer runs one.
func TestLastFullCollectorEvidenceMaterializedAtEmptyLive(t *testing.T) {
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, incrementalLiveDSN(t))
	_, ok, err := NewCollectorEvidenceSummaryStore(connExecQueryer{conn: conn}).LastFullCollectorEvidenceMaterializedAt(ctx)
	if err != nil || ok {
		t.Fatalf("LastFullCollectorEvidenceMaterializedAt on a fresh schema = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
}
