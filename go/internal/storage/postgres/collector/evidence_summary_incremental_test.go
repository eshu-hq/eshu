// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestRefreshChangedCollectorEvidenceRequiresDB(t *testing.T) {
	t.Parallel()

	var store CollectorEvidenceSummaryStore
	if err := store.RefreshChangedCollectorEvidence(context.Background(), time.Now(), time.Now()); err == nil {
		t.Fatal("RefreshChangedCollectorEvidence() with nil DB error = nil, want non-nil")
	}
}

func TestRefreshChangedCollectorEvidenceExecutesOneStatement(t *testing.T) {
	t.Parallel()

	exec := &recordingCollectorEvidenceExecer{}
	store := NewCollectorEvidenceSummaryStore(exec)
	at := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	since := at.Add(-3 * time.Minute)
	if err := store.RefreshChangedCollectorEvidence(context.Background(), at, since); err != nil {
		t.Fatalf("RefreshChangedCollectorEvidence() error = %v", err)
	}
	if len(exec.queries) != 1 || exec.queries[0] != refreshChangedCollectorEvidenceSummarySQL {
		t.Fatalf("refresh executed %d statements, want exactly the one atomic refresh", len(exec.queries))
	}
	if len(exec.args[0]) != 2 || exec.args[0][0] != at || exec.args[0][1] != since {
		t.Fatalf("refresh args = %#v, want [materialized_at, since]", exec.args[0])
	}
}

func TestRefreshChangedCollectorEvidenceWrapsExecError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	store := NewCollectorEvidenceSummaryStore(&recordingCollectorEvidenceExecer{err: boom})
	if err := store.RefreshChangedCollectorEvidence(context.Background(), time.Now(), time.Now()); !errors.Is(err, boom) {
		t.Fatalf("RefreshChangedCollectorEvidence() error = %v, want wrapped boom", err)
	}
}

// TestRefreshChangedCollectorEvidenceSQLScopesFactScanToDirtyScopes guards the
// #12925 incremental shape: the per-scope fact_records aggregate runs only for
// dirty_scopes, the dirty-scope selection itself reads no fact_records, and
// the recompute body is the same text the full resweep runs.
func TestRefreshChangedCollectorEvidenceSQLScopesFactScanToDirtyScopes(t *testing.T) {
	t.Parallel()

	q := refreshChangedCollectorEvidenceSummarySQL
	for _, want := range []string{
		"dirty_scopes AS MATERIALIZED (",
		"generation.activated_at",
		"FROM collector_evidence_summary AS existing_row",
		"GREATEST(scope.observed_at, scope.ingested_at, COALESCE(scope.activated_at, scope.observed_at)) >= $2",
		"FROM workflow_work_items AS dirty_workflow_item",
		"dirty_workflow_item.updated_at >= $2",
		"FROM fact_work_items AS dirty_work_item",
		"dirty_work_item.updated_at >= $2",
		"FROM dirty_scopes AS scope",
		collectorEvidenceRecomputeCTEs,
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("incremental refresh SQL missing %q:\n%s", want, q)
		}
	}
	if got := strings.Count(q, "FROM fact_records"); got != 1 {
		t.Fatalf("incremental refresh scans fact_records %d times, want exactly 1 (the dirty-scope aggregate)", got)
	}
	dirty := q[strings.Index(q, "dirty_scopes AS MATERIALIZED ("):strings.Index(q, "scoped_instances AS (")]
	if strings.Contains(dirty, "fact_records") {
		t.Fatalf("dirty-scope selection must not read fact_records:\n%s", dirty)
	}
	if !strings.Contains(rebuildCollectorEvidenceSummarySQL, collectorEvidenceRecomputeCTEs) {
		t.Fatal("full resweep and incremental refresh must share collectorEvidenceRecomputeCTEs")
	}
}

// TestRefreshChangedCollectorEvidenceSQLDeletesOnlyInactiveOrDirtyRows guards
// the data-loss boundary: the incremental computed set holds only dirty
// scopes, so a delete-not-in-computed must be limited to dirty scopes, and the
// separate prune of rows whose scope generation is no longer active must test
// active_scopes, never computed.
func TestRefreshChangedCollectorEvidenceSQLDeletesOnlyInactiveOrDirtyRows(t *testing.T) {
	t.Parallel()

	q := refreshChangedCollectorEvidenceSummarySQL
	for _, want := range []string{
		"inactive_deleted AS (",
		"FROM active_scopes AS active",
		"WHERE active.scope_id = summary.scope_id",
		"AND active.generation_id = summary.generation_id",
		"USING dirty_scopes AS dirty",
		"WHERE summary.scope_id = dirty.scope_id",
		"AND summary.generation_id = dirty.generation_id",
		"SELECT 1 FROM computed AS c",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("incremental refresh SQL missing delete marker %q:\n%s", want, q)
		}
	}
	if strings.Count(q, "DELETE FROM collector_evidence_summary") != 2 {
		t.Fatalf("incremental refresh must carry exactly two deletes (inactive prune + dirty delete-stale):\n%s", q)
	}
}

// TestCollectorEvidenceWatermarkWrites pins which reconcile advances which
// watermark: both advance materialized_at monotonically, and only the full
// resweep advances the full watermark.
func TestCollectorEvidenceWatermarkWrites(t *testing.T) {
	t.Parallel()

	for name, q := range map[string]string{
		"full":        rebuildCollectorEvidenceSummarySQL,
		"incremental": refreshChangedCollectorEvidenceSummarySQL,
	} {
		if !strings.Contains(q, collectorEvidenceMaterializedWatermarkCTE) {
			t.Fatalf("%s reconcile must advance materialized_at:\n%s", name, q)
		}
	}
	for _, want := range []string{
		"INSERT INTO collector_evidence_summary_full_materialization (singleton, full_materialized_at)",
		"full_materialized_at = GREATEST(collector_evidence_summary_full_materialization.full_materialized_at, EXCLUDED.full_materialized_at)",
	} {
		if !strings.Contains(rebuildCollectorEvidenceSummarySQL, want) {
			t.Fatalf("full resweep SQL missing %q", want)
		}
	}
	if strings.Contains(refreshChangedCollectorEvidenceSummarySQL, "collector_evidence_summary_full_materialization") {
		t.Fatal("incremental refresh must never advance the full watermark")
	}
}

func TestLastFullCollectorEvidenceMaterializedAtRequiresDB(t *testing.T) {
	t.Parallel()

	var store CollectorEvidenceSummaryStore
	if _, ok, err := store.LastFullCollectorEvidenceMaterializedAt(context.Background()); err == nil || ok {
		t.Fatalf("LastFullCollectorEvidenceMaterializedAt() with nil DB = (ok=%v, err=%v), want (false, non-nil)", ok, err)
	}
}

type stubFullWatermarkRows struct {
	hasRow  bool
	read    bool
	value   sql.NullTime
	scanErr error
	rowsErr error
}

func (r *stubFullWatermarkRows) Next() bool {
	if r.hasRow && !r.read {
		r.read = true
		return true
	}
	return false
}

func (r *stubFullWatermarkRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*sql.NullTime) = r.value
	return nil
}

func (r *stubFullWatermarkRows) Err() error   { return r.rowsErr }
func (r *stubFullWatermarkRows) Close() error { return nil }

type stubFullWatermarkDB struct {
	rows     db.Rows
	queryErr error
}

func (d stubFullWatermarkDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return result{}, nil
}

func (d stubFullWatermarkDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	return d.rows, nil
}

func TestLastFullCollectorEvidenceMaterializedAtOutcomes(t *testing.T) {
	t.Parallel()

	queryBoom := errors.New("query failed")
	scanBoom := errors.New("scan failed")
	rowsBoom := errors.New("rows failed")
	nonUTC := time.Date(2026, 12, 16, 7, 30, 0, 0, time.FixedZone("EST", -5*3600))

	if _, ok, err := NewCollectorEvidenceSummaryStore(stubFullWatermarkDB{queryErr: queryBoom}).LastFullCollectorEvidenceMaterializedAt(context.Background()); !errors.Is(err, queryBoom) || ok {
		t.Fatalf("query error = (ok=%v, err=%v), want (false, wrapped queryBoom)", ok, err)
	}
	if _, ok, err := NewCollectorEvidenceSummaryStore(stubFullWatermarkDB{rows: &stubFullWatermarkRows{hasRow: true, scanErr: scanBoom}}).LastFullCollectorEvidenceMaterializedAt(context.Background()); !errors.Is(err, scanBoom) || ok {
		t.Fatalf("scan error = (ok=%v, err=%v), want (false, wrapped scanBoom)", ok, err)
	}
	if _, ok, err := NewCollectorEvidenceSummaryStore(stubFullWatermarkDB{rows: &stubFullWatermarkRows{hasRow: true, value: sql.NullTime{Time: nonUTC, Valid: true}, rowsErr: rowsBoom}}).LastFullCollectorEvidenceMaterializedAt(context.Background()); !errors.Is(err, rowsBoom) || ok {
		t.Fatalf("rows error = (ok=%v, err=%v), want (false, wrapped rowsBoom)", ok, err)
	}
	if got, ok, err := NewCollectorEvidenceSummaryStore(stubFullWatermarkDB{rows: &stubFullWatermarkRows{hasRow: false}}).LastFullCollectorEvidenceMaterializedAt(context.Background()); err != nil || ok || !got.IsZero() {
		t.Fatalf("empty rows = (%v, %v, %v), want (zero, false, nil)", got, ok, err)
	}
	if got, ok, err := NewCollectorEvidenceSummaryStore(stubFullWatermarkDB{rows: &stubFullWatermarkRows{hasRow: true, value: sql.NullTime{Valid: false}}}).LastFullCollectorEvidenceMaterializedAt(context.Background()); err != nil || ok || !got.IsZero() {
		t.Fatalf("null row = (%v, %v, %v), want (zero, false, nil)", got, ok, err)
	}
	got, ok, err := NewCollectorEvidenceSummaryStore(stubFullWatermarkDB{rows: &stubFullWatermarkRows{hasRow: true, value: sql.NullTime{Time: nonUTC, Valid: true}}}).LastFullCollectorEvidenceMaterializedAt(context.Background())
	if err != nil || !ok || !got.Equal(nonUTC) || got.Location() != time.UTC {
		t.Fatalf("valid row = (%v loc=%v, %v, %v), want (%v UTC, true, nil)", got, got.Location(), ok, err, nonUTC.UTC())
	}
}

func TestLastFullCollectorEvidenceMaterializedAtSQLReadsSingleton(t *testing.T) {
	t.Parallel()

	q := lastFullCollectorEvidenceMaterializedAtSQL
	if !strings.Contains(q, "FROM collector_evidence_summary_full_materialization WHERE singleton = 1") {
		t.Fatalf("full watermark SQL must read the singleton row:\n%s", q)
	}
	if strings.Contains(q, "fact_records") {
		t.Fatalf("full watermark read must not scan fact_records:\n%s", q)
	}
}
