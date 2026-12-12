// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const postureWinnersTable = "supply_chain_impact_canonical_winners"

// seedPostureImpactWinners inserts the 2,000-row winners corpus and its
// materialization marker in one transaction that commits synchronously.
// Some CI Postgres services run with ALTER SYSTEM SET synchronous_commit =
// off (live-postgres-readiness.yml, reducer-contention-gate.yml), and under
// async commit the seed's commit record may not be flushed when VACUUM runs,
// so hint bits and the visibility map lag (#12601, #12607). The synchronous
// commit removes that cause; WaitAllVisible covers a held snapshot. The
// scheduled-bulk job where #12618 failed leaves synchronous_commit on, so
// neither is proven to be that failure's cause.
func seedPostureImpactWinners(t *testing.T, ctx context.Context, db *sql.DB, readAt time.Time) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin winners seed tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL synchronous_commit = on`); err != nil {
		t.Fatalf("set local synchronous_commit on winners seed: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
    canonical_key, winner_fact_id, winner_scope_id, finding_id,
    priority_score, source_count, impact_status, ecosystem, severity_bucket,
    repository_id, cve_id, advisory_id, package_id, subject_digest, image_ref,
    priority_bucket, detection_profile, observed_version, match_reason,
    suppression_state, suppression_expires_at,
    service_ids, workload_ids, environments, materialized_at, payload, source_confidence
)
SELECT
    'posture-cover-' || g, 'fact-cover-' || g,
    CASE WHEN g % 40 = 0 THEN 'image://derived/scope-' || g ELSE 'git-repository-scope:repository:repo-' || (g % 25) END,
    'finding-cover-' || g, 50.0, 1,
    CASE WHEN g % 3 = 0 THEN 'affected_exact' WHEN g % 3 = 1 THEN 'possibly_affected' ELSE 'not_affected_known_fixed' END,
    'npm',
    CASE WHEN g % 4 = 0 THEN 'critical' WHEN g % 4 = 1 THEN 'high' WHEN g % 4 = 2 THEN 'medium' ELSE 'low' END,
    'repository:repo-' || (g % 25),
    'CVE-2026-' || lpad((g % 100)::text, 4, '0'),
    'GHSA-' || lpad((g % 100)::text, 4, '0'),
    'npm://registry.npmjs.org/pkg-' || (g % 40),
    '', '',
    CASE WHEN g % 3 = 0 THEN 'immediate' WHEN g % 3 = 1 THEN 'urgent' ELSE 'monitor' END,
    'comprehensive', '1.0.0', 'npm_semver_affected_range',
    CASE WHEN g % 25 = 0 THEN 'dismissed' WHEN g % 31 = 0 THEN 'accepted_risk' ELSE '' END,
    CASE WHEN g % 31 = 0 THEN $1::timestamptz - interval '1 hour' ELSE NULL END,
    '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, $1::timestamptz,
    jsonb_build_object('evidence', (SELECT jsonb_agg(encode(sha256(convert_to(g::text || ':' || k::text, 'UTF8')), 'hex')) FROM generate_series(1, 20) AS k), 'seq', g),
    'observed'
FROM generate_series(1, 2000) AS g`, readAt); err != nil {
		t.Fatalf("seed winners corpus: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at)
VALUES (1, 0, 1, $1)
ON CONFLICT (singleton, shard_id) DO UPDATE SET shard_count = 1, materialized_at = EXCLUDED.materialized_at`, readAt); err != nil {
		t.Fatalf("seed winners materialization marker: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit winners seed: %v", err)
	}
}

// assertPostureImpactWinnersCoveringIndex runs the count parity check and the
// plan, time, and buffer assertions. A failing plan, time, or buffer assertion
// first logs the winners visibility coverage and possible horizon holders, so
// an unset visibility map is told apart from a real index regression.
func assertPostureImpactWinnersCoveringIndex(t *testing.T, ctx context.Context, db *sql.DB, readAt time.Time) {
	t.Helper()
	store := impact.NewPostgresAggregateStoreWithReadModel(db, true)
	store.Now = func() time.Time { return readAt }
	got, err := store.CountSupplyChainImpactFindings(ctx, impact.AggregateFilter{})
	if err != nil {
		t.Fatalf("CountSupplyChainImpactFindings(unscoped): %v", err)
	}
	if got.TotalFindings != 1950 || got.AffectedRepositories != 25 || got.AffectedPackages != 39 {
		t.Fatalf("unscoped winners count = %+v, want 1950 non-derived findings across 25 repos and 39 pkgs", got)
	}

	beforeArgs := []any{
		"", "", "", "", "", "", "", "", "", "", "", "", "", 0, "", false, "",
		[]string{},
		[]string{},
		readAt,
		false, "", "", "", "",
		[]string{},
		"", "",
	}
	beforePlan := explainPostureFullHeapBaseline(t, ctx, db, impact.AggregateWinnersCombinedCountQuery, beforeArgs...)
	afterPlan := explainPosturePlan(t, ctx, db, impact.AggregateWinnersUnscopedCombinedCountQuery, false, readAt)
	beforeMs, beforeBufs := parseExplainMetrics(t, beforePlan)
	afterMs, afterBufs := parseExplainMetrics(t, afterPlan)
	t.Logf("impact_winners 2,000-row A/B: before(full-heap)=%.3fms/%d bufs, after(covering-index)=%.3fms/%d bufs\n%s", beforeMs, beforeBufs, afterMs, afterBufs, afterPlan)
	assertFatalf := func(format string, args ...any) {
		t.Helper()
		t.Logf("visibility at assertion failure:\n%s", postgresproof.VisibilityDiagnostics(ctx, t, db, postureWinnersTable))
		t.Fatalf(format, args...)
	}
	if !strings.Contains(afterPlan, "Index Only Scan") || !strings.Contains(afterPlan, "supply_chain_impact_winners_rollup_cover_idx") {
		assertFatalf("expected Index Only Scan on supply_chain_impact_winners_rollup_cover_idx, got:\n%s", afterPlan)
	}
	if !strings.Contains(afterPlan, "Heap Fetches: 0") {
		assertFatalf("expected Heap Fetches: 0, got:\n%s", afterPlan)
	}
	if afterMs > postureAggregateScaleBudgetMs {
		assertFatalf("unscoped winners covering-index execution %.3fms exceeded %.0fms budget", afterMs, postureAggregateScaleBudgetMs)
	}
	if afterBufs >= 250 || afterBufs*2 >= beforeBufs {
		assertFatalf("unscoped winners buffers=%d (before=%d) failed <250 and >2x reduction budget", afterBufs, beforeBufs)
	}
}
