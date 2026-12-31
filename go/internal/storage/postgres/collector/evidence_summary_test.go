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

type recordingCollectorEvidenceExecer struct {
	queries []string
	args    [][]any
	err     error
}

func (e *recordingCollectorEvidenceExecer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	e.queries = append(e.queries, query)
	e.args = append(e.args, args)
	if e.err != nil {
		return nil, e.err
	}
	return result{}, nil
}

// QueryContext satisfies the Queryer half of ExecQueryer. The resweep tests never
// read the watermark, so a nil Rows is sufficient (and never iterated).
func (e *recordingCollectorEvidenceExecer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	e.queries = append(e.queries, query)
	return nil, nil
}

func TestRebuildAllCollectorEvidenceRequiresDB(t *testing.T) {
	t.Parallel()

	var store CollectorEvidenceSummaryStore
	if err := store.RebuildAllCollectorEvidence(context.Background(), time.Now()); err == nil {
		t.Fatal("RebuildAllCollectorEvidence() with nil DB error = nil, want non-nil")
	}
}

func TestRebuildAllCollectorEvidenceExecutesAtomicResweep(t *testing.T) {
	t.Parallel()

	exec := &recordingCollectorEvidenceExecer{}
	store := NewCollectorEvidenceSummaryStore(exec)
	at := time.Date(2026, 6, 21, 9, 0, 0, 0, time.UTC)
	if err := store.RebuildAllCollectorEvidence(context.Background(), at); err != nil {
		t.Fatalf("RebuildAllCollectorEvidence() error = %v, want nil", err)
	}
	if len(exec.queries) != 1 {
		t.Fatalf("resweep executed %d statements, want exactly 1 (atomic)", len(exec.queries))
	}
	if len(exec.args[0]) != 1 || exec.args[0][0] != at {
		t.Fatalf("resweep args = %#v, want [%v] (materialized_at watermark)", exec.args[0], at)
	}
}

func TestRebuildAllCollectorEvidenceWrapsExecError(t *testing.T) {
	t.Parallel()

	exec := &recordingCollectorEvidenceExecer{err: errors.New("boom")}
	store := NewCollectorEvidenceSummaryStore(exec)
	if err := store.RebuildAllCollectorEvidence(context.Background(), time.Now()); err == nil {
		t.Fatal("RebuildAllCollectorEvidence() error = nil, want wrapped exec error")
	}
}

// TestRebuildCollectorEvidenceSQLIsAtomicUpsertDeleteStale guards the resweep
// shape: one statement that recomputes the active per-scope aggregate, upserts
// every active summary row, and deletes summary rows no longer in the active set
// (covers superseded generations, tombstones, and FK-cascade pruned scopes). The
// per-scope LATERAL aggregate must be byte-equivalent to the pre-#3466 readiness
// aggregate so observation_count stays exact.
func TestLastCollectorEvidenceMaterializedAtRequiresDB(t *testing.T) {
	t.Parallel()

	var store CollectorEvidenceSummaryStore
	if _, _, err := store.LastCollectorEvidenceMaterializedAt(context.Background()); err == nil {
		t.Fatal("LastCollectorEvidenceMaterializedAt() with nil DB error = nil, want non-nil")
	}
}

// TestLastCollectorEvidenceMaterializedAtSQLReadsSummaryNotFacts guards the
// #3471 last-materialized watermark and its singleton materialization table:
// it must read collector_evidence_summary_materialization first via COALESCE
// with a fallback to MAX(materialized_at) over collector_evidence_summary, and
// never scan fact_records.
func TestLastCollectorEvidenceMaterializedAtSQLReadsSummaryNotFacts(t *testing.T) {
	t.Parallel()

	q := lastCollectorEvidenceMaterializedAtSQL
	for _, want := range []string{
		"SELECT COALESCE(",
		"FROM collector_evidence_summary_materialization WHERE singleton = 1",
		"MAX(materialized_at)",
		"collector_evidence_summary",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("watermark SQL missing %q:\n%s", want, q)
		}
	}
	if strings.Contains(q, "fact_records") {
		t.Fatalf("watermark read must not scan fact_records: %s", q)
	}
}

func TestRebuildCollectorEvidenceSQLIsAtomicUpsertDeleteStale(t *testing.T) {
	t.Parallel()

	query := rebuildCollectorEvidenceSummarySQL
	for _, want := range []string{
		"active_scopes AS (",
		"collector_kind IN (",
		"'git'",
		"'ci_cd_run'",
		"JOIN LATERAL (",
		"FROM fact_records AS fact",
		"AND fact.generation_id = scope.generation_id",
		"AND fact.is_tombstone = FALSE",
		`WHEN fact.fact_kind LIKE 'reducer\_%' THEN 'reducer_facts'`,
		"COALESCE(NULLIF(BTRIM(fact.source_system), ''), '') AS source_system",
		"COUNT(*) AS observation_count",
		"MAX(fact.observed_at) AS last_observed_at",
		"MAX(fact.ingested_at) AS last_ingested_at",
		"GROUP BY evidence_source, source_system",
		"changed AS (",
		"LEFT JOIN collector_evidence_summary AS existing",
		"WHERE existing.scope_id IS NULL",
		"INSERT INTO collector_evidence_summary",
		"FROM changed",
		"ON CONFLICT (scope_id, generation_id, evidence_source, source_system) DO UPDATE SET",
		"materialized_at = EXCLUDED.materialized_at",
		"WHERE collector_evidence_summary.collector_kind IS DISTINCT FROM EXCLUDED.collector_kind",
		"OR collector_evidence_summary.collector_instance_id IS DISTINCT FROM EXCLUDED.collector_instance_id",
		"OR collector_evidence_summary.observation_count IS DISTINCT FROM EXCLUDED.observation_count",
		"OR collector_evidence_summary.last_observed_at IS DISTINCT FROM EXCLUDED.last_observed_at",
		"OR collector_evidence_summary.last_ingested_at IS DISTINCT FROM EXCLUDED.last_ingested_at",
		"watermark_upserted AS (",
		"INSERT INTO collector_evidence_summary_materialization (singleton, materialized_at)",
		"ON CONFLICT (singleton) DO UPDATE SET",
		"DELETE FROM collector_evidence_summary",
		"WHERE NOT EXISTS (",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("resweep SQL missing %q:\n%s", want, query)
		}
	}
	// The resweep stamps the watermark from the bound parameter, never wall clock.
	if !strings.Contains(query, "$1") {
		t.Fatalf("resweep SQL must bind materialized_at as $1:\n%s", query)
	}
	// Private fact payload columns must never reach the summary.
	for _, forbidden := range []string{"fact.payload", "source_uri", "source_record_id"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("resweep SQL uses private field %q:\n%s", forbidden, query)
		}
	}
}

// TestRebuildCollectorEvidenceSQLMaintainsCollectorInstance guards the #10601
// leg1 summary read (reopened): the resweep computes the per-scope
// collector-instance identity (the DISTINCT ON semantics the snapshot read
// used to evaluate per request: newest non-blank instance by updated_at DESC,
// work_item_id ASC) and stores it on summary.collector_instance_id, so the
// snapshot read needs no workflow_work_items probe. The instance is a
// non-key attribute of the existing grain: an instance change on an unchanged
// scope upserts in place, and the delete-stale key is unchanged.
func TestRebuildCollectorEvidenceSQLMaintainsCollectorInstance(t *testing.T) {
	t.Parallel()

	query := rebuildCollectorEvidenceSummarySQL
	for _, want := range []string{
		"LEFT JOIN LATERAL (",
		"FROM workflow_work_items AS workflow_item",
		"AND NULLIF(BTRIM(workflow_item.collector_instance_id), '') IS NOT NULL",
		"ORDER BY workflow_item.updated_at DESC, workflow_item.work_item_id ASC",
		"LIMIT 1",
		"COALESCE(NULLIF(BTRIM(instance.collector_instance_id), ''), NULLIF(scope.scope_instance_id, ''), '') AS collector_instance_id",
		"collector_instance_id",
		"ON CONFLICT (scope_id, generation_id, evidence_source, source_system) DO UPDATE SET",
		"collector_instance_id = EXCLUDED.collector_instance_id",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("resweep SQL missing collector-instance marker %q:\n%s", want, query)
		}
	}
}

func TestActiveCollectorScopesCTEIncludesExtensionAndCloudFamilies(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		"'cloudflare'",
		"'kubernetes_live'",
		"'oci_registry'",
		"'security_alert'",
	} {
		if !strings.Contains(activeCollectorScopesCTE, kind) {
			t.Fatalf("activeCollectorScopesCTE missing collector kind %s:\n%s", kind, activeCollectorScopesCTE)
		}
	}
	for _, col := range []string{
		"scope.source_system",
		"scope.payload ->> 'instance_id'",
		"generation.observed_at",
		"generation.ingested_at",
		"generation.payload ->> 'stream_dropped'",
	} {
		if !strings.Contains(activeCollectorScopesCTE, col) {
			t.Fatalf("activeCollectorScopesCTE missing clean-scan metadata column %q:\n%s", col, activeCollectorScopesCTE)
		}
	}
}

func TestRebuildCollectorEvidenceSQLIncludesCleanScanFallbackWithoutExtraFactScan(t *testing.T) {
	t.Parallel()

	query := rebuildCollectorEvidenceSummarySQL
	for _, want := range []string{
		"scoped_instances AS (",
		"fact_computed AS (",
		"UNION ALL",
		"'clean_scan' AS evidence_source",
		"COALESCE(NULLIF(BTRIM(scope.source_system), ''), '') AS source_system",
		"0::bigint AS observation_count",
		"scope.observed_at AS last_observed_at",
		"scope.ingested_at AS last_ingested_at",
		"WHERE NOT scope.stream_dropped",
		"SELECT 1 FROM fact_computed AS fc",
		"WHERE fc.scope_id = scope.scope_id",
		"AND fc.generation_id = scope.generation_id",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("resweep SQL missing clean-scan fallback marker %q:\n%s", want, query)
		}
	}
	if got := strings.Count(query, "FROM fact_records"); got != 1 {
		t.Fatalf("resweep SQL scans fact_records %d times, want exactly 1:\n%s", got, query)
	}
	if got := strings.Count(query, "FROM workflow_work_items AS workflow_item"); got != 1 {
		t.Fatalf("resweep SQL probes workflow_work_items %d times, want exactly 1 (deduplicated in scoped_instances):\n%s", got, query)
	}
}
