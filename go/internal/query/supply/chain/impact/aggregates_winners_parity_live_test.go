// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10880 slice 2b disposable PostgreSQL 18 proof that the winners-sourced aggregate read (count, priority/severity buckets, grouped inventory) returns byte-identical envelopes to the legacy fact read across the grouped-inventory seed: unfiltered, precise profile, priority floor, suppressed inclusion with live and expired operator suppressions, all five inventory dimensions, and scoped-token repository and scope grants (which are served from the per-support table with it filled by the backfill, and return the same envelopes on this single-support seed); reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestAggregatesWinnersParityLive proves the #10880 slice-2b reader
// switch: for every filter below the winners aggregate read returns
// exactly the envelopes the legacy fact read returns, even though it never
// scans reducer_supply_chain_impact_finding facts. Scoped-grant filters
// stay on the legacy CTE by construction (mirroring the list read), so
// those cases prove the fallback, not the winners pick.
func TestAggregatesWinnersParityLive(t *testing.T) {
	// CI tunes ephemeral Postgres with ALTER SYSTEM SET synchronous_commit = off
	// (.github/workflows/live-postgres-readiness.yml). Request
	// synchronous_commit=on on this proof's connections so WAL for seeded
	// winners rows is flushed before VACUUM ANALYZE sets the visibility map
	// required by the covering-index Index Only Scan proof below (#12601).
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		withSynchronousCommitOn(t, os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN")),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedGroupedInventoryLive(t, ctx, database)
	seedMixedCaseEcosystemFindings(t, ctx, database)
	// #12366: the score-tied KEV-mixed key makes the aggregate severity
	// buckets distinguish the pick (KEV/low beats non-KEV/critical), so
	// legacy-vs-winners parity below fails if either side keeps the old
	// order.
	seedKEVMixedTieKey(t, ctx, database)
	// The winners build reads the supports table, so fill it with the real
	// backfill before the rebuild; granted calls read it too.
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	fixedNow := time.Now().UTC()
	legacy := NewPostgresAggregateStore(database)
	legacy.Now = func() time.Time { return fixedNow }
	winners := NewPostgresAggregateStoreWithReadModel(database, true)
	winners.Now = func() time.Time { return fixedNow }

	filters := map[string]AggregateFilter{
		"unscoped_default":            {},
		"unscoped_include_suppressed": {IncludeSuppressed: true},
		"unfiltered":                  {Status: "affected_exact"},
		"precise":                     {Status: "affected_exact", DetectionProfile: ProfilePrecise},
		"include_suppressed":          {Status: "affected_exact", IncludeSuppressed: true},
		"suppression_state":           {Status: "affected_exact", SuppressionState: "expired", IncludeSuppressed: true},
		"min_priority":                {MinPriorityScore: 60},
		"scoped_repositories":         {Status: "affected_exact", AllowedRepositoryIDs: []string{"repository:r1", "repository:r5"}},
		"scoped_scopes":               {Status: "affected_exact", AllowedScopeIDs: []string{"git-repository-scope:repository:r2"}},
	}
	dimensions := []InventoryDimension{
		InventoryByStatus,
		InventoryByPriorityBucket,
		InventoryBySeverity,
		InventoryByRepository,
		InventoryByEcosystem,
	}
	for name, filter := range filters {
		t.Run("count/"+name, func(t *testing.T) {
			want, err := legacy.CountSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				t.Fatalf("legacy count: %v", err)
			}
			got, err := winners.CountSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				t.Fatalf("winners count: %v", err)
			}
			assertAggregateFreshnessParity(t, name, winners.readFromWinnersFor(filter), want.Freshness, got.Freshness)
			assertAggregateCountParity(t, name, want, got)
		})
		for _, dimension := range dimensions {
			t.Run("inventory/"+name+"/"+string(dimension), func(t *testing.T) {
				want, err := legacy.SupplyChainImpactInventory(ctx, filter, dimension, 50, 0)
				if err != nil {
					t.Fatalf("legacy inventory: %v", err)
				}
				got, err := winners.SupplyChainImpactInventory(ctx, filter, dimension, 50, 0)
				if err != nil {
					t.Fatalf("winners inventory: %v", err)
				}
				wantJSON, _ := json.Marshal(want.Rows)
				gotJSON, _ := json.Marshal(got.Rows)
				if string(wantJSON) != string(gotJSON) {
					t.Fatalf("winners inventory differs from legacy inventory\nlegacy:  %s\nwinners: %s", wantJSON, gotJSON)
				}
				assertAggregateFreshnessParity(t, name, winners.readFromWinnersFor(filter), want.Freshness, got.Freshness)
			})
		}
	}

	t.Run("unscoped_covering_index_plan_and_parity", func(t *testing.T) {
		verifyUnscopedWinnersCoveringIndexLive(t, ctx, database, fixedNow)
	})
}

// verifyUnscopedWinnersCoveringIndexLive proves #12415 on live Postgres 18:
// with a realistic multi-page heap (inline ~1.5 KB JSONB payload per winner row),
// derived-scope rows, and active/expired suppressions,
// AggregateWinnersUnscopedCombinedCountQuery uses an Index Only Scan on
// supply_chain_impact_winners_rollup_cover_idx and returns bit-for-bit
// identical counts and buckets to AggregateWinnersCombinedCountQuery.
func verifyUnscopedWinnersCoveringIndexLive(t *testing.T, ctx context.Context, database *sql.DB, readAt time.Time) {
	t.Helper()

	// Seed 2,000 winner rows with inline JSONB payloads (plus derived-scope,
	// active-suppressed, and expired-suppressed rows) so the heap spans many
	// pages while the covering index stays compact.
	//
	// Commit synchronously: CI runs ephemeral Postgres with
	// ALTER SYSTEM SET synchronous_commit = off (.github/workflows/live-postgres-readiness.yml).
	// Under async commit, VACUUM ANALYZE runs before the commit WAL record is
	// flushed, so Postgres cannot set hint bits or mark heap pages all-visible
	// (relallvisible stays at 0/1 while relpages is ~502), causing the planner
	// to pick a Seq Scan instead of Index Only Scan with Heap Fetches: 0
	// (#12601; toggling synchronous_commit flips the exact CI Seq Scan plan off
	// and on with the pinned Postgres 18.6 image). Setting synchronous_commit = on
	// on the proof DSN and seed commit flushes the WAL before VACUUM ANALYZE
	// without touching any planner GUC.
	seedTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin covering-index winners seed tx: %v", err)
	}
	defer func() { _ = seedTx.Rollback() }()
	if _, err := seedTx.ExecContext(ctx, `SET LOCAL synchronous_commit = on`); err != nil {
		t.Fatalf("set local synchronous_commit on covering-index seed: %v", err)
	}
	if _, err := seedTx.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
    canonical_key, winner_fact_id, winner_scope_id, finding_id,
    priority_score, source_count, impact_status, ecosystem, severity_bucket,
    repository_id, cve_id, advisory_id, package_id, subject_digest, image_ref,
    priority_bucket, detection_profile, observed_version, match_reason,
    suppression_state, suppression_expires_at, materialized_at,
    payload, source_confidence
)
SELECT
    'cover-key:' || g,
    'cover-fact:' || g,
    CASE WHEN g % 50 = 0 THEN 'image://derived/cover:' || g ELSE 'git-repository-scope:repository:cover-' || (g % 20) END,
    'cover-finding:' || g,
    50 + (g % 50),
    1,
    CASE g % 4
        WHEN 0 THEN 'affected_exact'
        WHEN 1 THEN 'affected_derived'
        WHEN 2 THEN 'possibly_affected'
        ELSE 'not_affected_known_fixed'
    END,
    'npm',
    CASE g % 5
        WHEN 0 THEN 'critical'
        WHEN 1 THEN 'high'
        WHEN 2 THEN 'medium'
        WHEN 3 THEN 'low'
        ELSE 'none'
    END,
    'repository:cover-' || (g % 20),
    'CVE-2026-' || lpad(g::text, 5, '0'),
    'GHSA-cover-' || g,
    'pkg:npm/cover-' || (g % 40) || '@1.0.0',
    '',
    '',
    CASE g % 4
        WHEN 0 THEN 'p0'
        WHEN 1 THEN 'p1'
        WHEN 2 THEN 'p2'
        ELSE 'p3'
    END,
    'precise',
    '1.0.0',
    'npm_semver_affected_range',
    CASE
        WHEN g % 37 = 0 THEN 'accepted_risk'
        WHEN g % 41 = 0 THEN 'ignored'
        ELSE 'active'
    END,
    CASE
        WHEN g % 37 = 0 THEN $1::timestamptz + interval '1 day'
        WHEN g % 41 = 0 THEN $1::timestamptz - interval '1 day'
        ELSE NULL
    END,
    $1::timestamptz,
    jsonb_build_object(
        'evidence', (SELECT jsonb_agg(md5(g::text || ':' || k::text)) FROM generate_series(1, 40) AS k),
        'seq', g
    ),
    'observed'
FROM generate_series(1, 2000) AS g
ON CONFLICT (canonical_key) DO NOTHING;
`, readAt); err != nil {
		t.Fatalf("seed covering-index winners corpus: %v", err)
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("commit covering-index winners seed: %v", err)
	}
	if _, err := database.ExecContext(ctx, `VACUUM ANALYZE supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("vacuum analyze winners: %v", err)
	}
	// Verify the single VACUUM ANALYZE marked every heap page all-visible so a
	// future visibility regression reports its precondition directly rather than
	// surfacing later as a misleading Seq Scan plan mismatch.
	var heapPages, allVisible int
	if err := database.QueryRowContext(ctx,
		`SELECT relpages, relallvisible FROM pg_class
			  WHERE relname = 'supply_chain_impact_canonical_winners'
			    AND relkind IN ('r', 'p')
			    AND relnamespace = 'public'::regnamespace`).
		Scan(&heapPages, &allVisible); err != nil {
		t.Fatalf("read winners visibility stats: %v", err)
	}
	if heapPages == 0 || allVisible < heapPages {
		t.Fatalf("winners visibility map incomplete after VACUUM ANALYZE: relallvisible=%d relpages=%d", allVisible, heapPages)
	}

	runCombined := func(includeSuppressed bool) AggregateCount {
		t.Helper()
		args := []any{
			"", "", "", "", "", "", "", "", "", "", "", "", "", 0, "", includeSuppressed, "",
			[]string{},
			[]string{},
			readAt,
		}
		args = append(args, supplyChainImpactCallerAuthorizationArgs(ctx)...)
		args = append(args, "", "")
		var total, affected, exact, derived, possible, notAff, repos, pkgs sql.NullInt64
		var prio, sev []byte
		if err := database.QueryRowContext(ctx, AggregateWinnersCombinedCountQuery, args...).Scan(
			&total, &affected, &exact, &derived, &possible, &notAff,
			&prio, &sev, &repos, &pkgs,
		); err != nil {
			t.Fatalf("AggregateWinnersCombinedCountQuery(includeSuppressed=%v): %v", includeSuppressed, err)
		}
		out := AggregateCount{
			TotalFindings:        int(total.Int64),
			AffectedFindings:     int(affected.Int64),
			AffectedExact:        int(exact.Int64),
			AffectedDerived:      int(derived.Int64),
			PossiblyAffected:     int(possible.Int64),
			NotAffected:          int(notAff.Int64),
			AffectedRepositories: int(repos.Int64),
			AffectedPackages:     int(pkgs.Int64),
			ByPriorityBucket:     map[string]int{},
			BySeverity:           map[string]int{},
		}
		if err := decodeAggregateBucketJSON(prio, out.ByPriorityBucket); err != nil {
			t.Fatalf("decode priority: %v", err)
		}
		if err := decodeAggregateBucketJSON(sev, out.BySeverity); err != nil {
			t.Fatalf("decode severity: %v", err)
		}
		return out
	}

	store := NewPostgresAggregateStoreWithReadModel(database, true)
	store.Now = func() time.Time { return readAt }
	for _, includeSuppressed := range []bool{false, true} {
		want := runCombined(includeSuppressed)
		got, err := store.CountSupplyChainImpactFindings(ctx, AggregateFilter{IncludeSuppressed: includeSuppressed})
		if err != nil {
			t.Fatalf("CountSupplyChainImpactFindings(includeSuppressed=%v): %v", includeSuppressed, err)
		}
		assertAggregateCountParity(t, fmt.Sprintf("unscoped_include_suppressed_%v", includeSuppressed), want, got)

		beforeArgs := []any{
			"", "", "", "", "", "", "", "", "", "", "", "", "", 0, "", includeSuppressed, "",
			[]string{},
			[]string{},
			readAt,
		}
		beforeArgs = append(beforeArgs, supplyChainImpactCallerAuthorizationArgs(ctx)...)
		beforeArgs = append(beforeArgs, "", "")
		beforePlan := explainWinnersFullHeapBaseline(t, ctx, database, AggregateWinnersCombinedCountQuery, beforeArgs...)
		afterPlan := explainWinnersPlanLines(t, ctx, database, AggregateWinnersUnscopedCombinedCountQuery, includeSuppressed, readAt)

		beforeMs, beforeBufs := parseWinnersExplainMetrics(t, beforePlan)
		afterMs, afterBufs := parseWinnersExplainMetrics(t, afterPlan)
		t.Logf(
			"unscoped winners A/B (includeSuppressed=%v): before(full-heap)=%.3fms/%d bufs, after(covering-index)=%.3fms/%d bufs\n%s",
			includeSuppressed, beforeMs, beforeBufs, afterMs, afterBufs, afterPlan,
		)
		if !strings.Contains(afterPlan, "Index Only Scan") || !strings.Contains(afterPlan, "supply_chain_impact_winners_rollup_cover_idx") {
			t.Fatalf("expected Index Only Scan on supply_chain_impact_winners_rollup_cover_idx, got:\n%s", afterPlan)
		}
		if !strings.Contains(afterPlan, "Heap Fetches: 0") {
			t.Fatalf("expected Heap Fetches: 0 on covering Index Only Scan, got:\n%s", afterPlan)
		}
		if afterMs > 250.0 {
			t.Fatalf("unscoped winners covering-index execution %.3fms exceeded 250ms budget", afterMs)
		}
		if afterBufs >= 250 || afterBufs*2 >= beforeBufs {
			t.Fatalf("unscoped winners covering-index buffers=%d (before=%d) failed <250 and >2x reduction budget", afterBufs, beforeBufs)
		}
	}
}

// withSynchronousCommitOn returns dsn with synchronous_commit=on set as a
// session startup parameter (or "" when dsn is blank so callers skip as
// usual). OpenDisposableBootstrapDatabase clones RuntimeParams onto the
// disposable database pool, so every connection opened for this proof flushes
// commit WAL even when the server runs with CI's synchronous_commit = off.
//
// The URL-versus-keyword dispatch matches pgconn.ParseConfig, which checks the
// same two lowercase scheme prefixes, so a DSN pgx rejects is still rejected
// here. In keyword/value form an existing synchronous_commit setting needs no
// removal: pgconn's keyword parser stores settings in a map, so the appended
// setting is the one that takes effect.
func withSynchronousCommitOn(t *testing.T, dsn string) string {
	t.Helper()
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			t.Fatalf("parse proof DSN URL: %v", err)
		}
		query := parsed.Query()
		query.Set("synchronous_commit", "on")
		parsed.RawQuery = query.Encode()
		return parsed.String()
	}
	return trimmed + " synchronous_commit=on"
}

func explainWinnersFullHeapBaseline(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only tx for full-heap baseline: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		"SET LOCAL enable_indexonlyscan = off",
		"SET LOCAL enable_indexscan = off",
		"SET LOCAL enable_bitmapscan = off",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN full-heap baseline: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func explainWinnersPlanLines(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN winners rollup: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func parseWinnersExplainMetrics(t *testing.T, plan string) (execMs float64, totalBufs int) {
	t.Helper()
	var foundExec, foundBuf bool
	for _, line := range strings.Split(plan, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Execution Time:") {
			if _, err := fmt.Sscanf(trimmed, "Execution Time: %f ms", &execMs); err == nil {
				foundExec = true
			}
		}
		if !foundBuf && strings.HasPrefix(trimmed, "Buffers: shared") {
			for _, field := range strings.Fields(trimmed) {
				var v int
				if _, err := fmt.Sscanf(field, "hit=%d", &v); err == nil {
					totalBufs += v
					foundBuf = true
				}
				if _, err := fmt.Sscanf(field, "read=%d", &v); err == nil {
					totalBufs += v
					foundBuf = true
				}
			}
		}
	}
	if !foundExec || !foundBuf {
		t.Fatalf("could not parse Execution Time / root Buffers from plan:\n%s", plan)
	}
	return execMs, totalBufs
}

// assertAggregateCountParity pins the byte-identical totals contract minus
// freshness (the one field that legitimately differs: the live read is
// always current, the winners read carries its watermark), then pins the
// freshness split itself.
func assertAggregateCountParity(t *testing.T, name string, want, got AggregateCount) {
	t.Helper()
	want.Freshness = AggregateFreshness{}
	got.Freshness = AggregateFreshness{}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("winners count differs from legacy count\nlegacy:  %s\nwinners: %s", wantJSON, gotJSON)
	}
}

// assertAggregateFreshnessParity pins the freshness split. The legacy
// live-facts read reports fresh with no watermark timestamp. A
// winners-eligible filter served from the model reports fresh with the
// maintainer watermark the count and inventory envelopes disclose, while a
// legacy-routed filter (scoped-token grants, existence filters) reports
// fresh with no watermark on both sides.
func assertAggregateFreshnessParity(t *testing.T, name string, winnersEligible bool, want, got AggregateFreshness) {
	t.Helper()
	if want.State != packet.FreshnessLabelFresh || want.LatestObservedAt != "" {
		t.Fatalf("legacy freshness for %s = %+v, want fresh with no watermark", name, want)
	}
	if !winnersEligible {
		if got.State != packet.FreshnessLabelFresh || got.LatestObservedAt != "" {
			t.Fatalf("legacy-routed freshness for %s = %+v, want fresh with no watermark", name, got)
		}
		return
	}
	if got.State != packet.FreshnessLabelFresh || got.LatestObservedAt == "" {
		t.Fatalf("winners freshness for %s = %+v, want fresh with the maintainer watermark", name, got)
	}
	if _, err := time.Parse(time.RFC3339Nano, got.LatestObservedAt); err != nil {
		t.Fatalf("winners observed_at for %s = %q, want RFC3339Nano: %v", name, got.LatestObservedAt, err)
	}
}

// seedMixedCaseEcosystemFindings adds findings whose payload ecosystem is
// stored in mixed case, as an older writer or a non-reducer producer could
// leave it. The legacy canonical CTE lowers the ecosystem before grouping, so
// the winners read must fold "NPM", "npm", "PyPI", and "Go" into the same
// lowercase buckets; without this seed both sides only ever answer "unknown".
func seedMixedCaseEcosystemFindings(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	for _, finding := range []struct{ id, repo, ecosystem string }{
		{"e1", "r1", "NPM"},
		{"e2", "r2", "npm"},
		{"e3", "r3", "PyPI"},
		{"e4", "r4", "Go"},
	} {
		payload := groupedLiveFindingPayload(finding.id, finding.repo, 40, 4.0)
		payload["ecosystem"] = finding.ecosystem
		groupedLiveFact(t, ctx, database, "finding:"+finding.id, "git-repository-scope:repository:"+finding.repo, "gen:"+finding.repo, FindingFactKind, payload)
	}
}
