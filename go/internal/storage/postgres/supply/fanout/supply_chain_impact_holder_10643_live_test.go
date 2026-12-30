// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10643 disposable PostgreSQL 18 proof for HolderMassProbeQuery/HolderRoutingMassQuery short-circuit (One-Time Filter + 0/0 EXCEPT ALL) and WITH RECURSIVE loose index scan on migrations 380/381 (0/0 EXCEPT ALL); isolated schemas; under 1 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN ESHU_POSTGRES_TEST_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// legacyHolderMassQueryTemplate freezes the pre-#10643 Fix A mass query
// (adv ON TRUE with no short-circuit, m3 ON predicate outside LATERAL) so
// TestSupplyChainImpactSupportsHolderMassShortCircuitLive proves 0/0 EXCEPT ALL exactness.
const legacyHolderMassQueryTemplate = `
SELECT ids.id AS lookup_id, LEAST(COALESCE(cve.mass, 0) + COALESCE(adv.mass, 0) + COALESCE(m3.mass, 0), %d) AS mass
FROM UNNEST($1::text[]) AS ids(id)
LEFT JOIN LATERAL (
    SELECT CASE WHEN COUNT(*) > %d THEN %d ELSE COUNT(*) END AS mass
    FROM (
        SELECT 1
        FROM supply_chain_impact_finding_supports AS support
        WHERE support.cve_id <> ''
          AND support.cve_id = ids.id
        LIMIT %d
    ) AS limited
) AS cve ON TRUE
LEFT JOIN LATERAL (
    SELECT CASE WHEN COUNT(*) > %d THEN %d ELSE COUNT(*) END AS mass
    FROM (
        SELECT 1
        FROM supply_chain_impact_finding_supports AS support
        WHERE support.advisory_id <> ''
          AND support.advisory_id = ids.id
        LIMIT %d
    ) AS limited
) AS adv ON TRUE
LEFT JOIN LATERAL (
    SELECT CASE WHEN COUNT(*) > %d THEN %d ELSE COUNT(*) END AS mass
    FROM (
        SELECT 1
        FROM supply_chain_impact_finding_supports AS support
        WHERE support.payload #> '{provenance,advisory_group_members}' ? ids.id
        LIMIT %d
    ) AS limited
) AS m3 ON (COALESCE(cve.mass, 0) + COALESCE(adv.mass, 0)) < %d
`

func buildLegacyHolderMassQuery(saturation, fillRows, memberFillRows int) string {
	return fmt.Sprintf(legacyHolderMassQueryTemplate,
		saturation,
		fillRows, saturation, fillRows+1,
		fillRows, saturation, fillRows+1,
		memberFillRows, saturation, memberFillRows+1,
		saturation)
}

// legacySupportsHoldersQuery freezes the pre-#10643 Fix B full-scan supports
// holder query so TestSupplyChainImpactSupportsHolderLooseIndexScanLive proves 0/0 EXCEPT ALL exactness.
const legacySupportsHoldersQuery = `
WITH candidates AS MATERIALIZED (
    SELECT support.scope_id, support.generation_id
    FROM supply_chain_impact_finding_supports AS support
    WHERE support.cve_id <> ''
      AND support.cve_id = ANY($1::text[])
    UNION
    SELECT support.scope_id, support.generation_id
    FROM supply_chain_impact_finding_supports AS support
    WHERE support.advisory_id <> ''
      AND support.advisory_id = ANY($1::text[])
    UNION
    SELECT support.scope_id, support.generation_id
    FROM supply_chain_impact_finding_supports AS support
    WHERE support.payload #> '{provenance,advisory_group_members}' ?| $1::text[]
)
SELECT DISTINCT candidates.scope_id
FROM candidates
JOIN ingestion_scopes AS scope
  ON scope.scope_id = candidates.scope_id
 AND scope.active_generation_id = candidates.generation_id
WHERE candidates.scope_id <> $2
ORDER BY candidates.scope_id
`

func seed10643SupportsCorpus(t *testing.T, ctx context.Context, sqldb *sql.DB) {
	t.Helper()
	for _, scope := range []string{
		"s10643:own", "s10643:h1", "s10643:h2", "s10643:h3", "s10643:h4", "s10643:h5",
	} {
		fanOutSeedScope(t, ctx, sqldb, scope, "g1")
	}
	fanOutSeedScope(t, ctx, sqldb, "s10643:sup", "g2", "g1")
	mustExec := func(label, q string, args ...any) {
		t.Helper()
		if _, err := sqldb.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}
	// Hot CVE: 3,500 rows across 5 active holders + own + superseded (saturates both probe=100 and routing=3001).
	mustExec("hot cve", `
INSERT INTO supply_chain_impact_finding_supports
  (fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id, priority_score,
   source_confidence, suppression_state, cve_id, advisory_id, payload)
SELECT 'reducer_supply_chain_impact_finding:' || encode(sha256(('hotcve:' || i)::bytea), 'hex'), 'ck:hotcve:' || i,
  (ARRAY['s10643:h1','s10643:h2','s10643:h3','s10643:h4','s10643:h5','s10643:own','s10643:sup'])[1 + (i % 7)],
  CASE WHEN i % 7 = 6 THEN 's10643:sup/g1'
       ELSE (ARRAY['s10643:h1','s10643:h2','s10643:h3','s10643:h4','s10643:h5','s10643:own','s10643:sup'])[1 + (i % 7)] || '/g1' END,
  'f:hotcve:' || i, 1, 50, 'observed', 'active', 'CVE-10643-HOT', '', '{}'::jsonb
FROM generate_series(1, 3500) i`)
	// Hot advisory: 3,200 rows across 4 active holders.
	mustExec("hot adv", `
INSERT INTO supply_chain_impact_finding_supports
  (fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id, priority_score,
   source_confidence, suppression_state, cve_id, advisory_id, payload)
SELECT 'reducer_supply_chain_impact_finding:' || encode(sha256(('hotadv:' || i)::bytea), 'hex'), 'ck:hotadv:' || i,
  (ARRAY['s10643:h1','s10643:h2','s10643:h3','s10643:h4'])[1 + (i % 4)],
  (ARRAY['s10643:h1','s10643:h2','s10643:h3','s10643:h4'])[1 + (i % 4)] || '/g1',
  'f:hotadv:' || i, 1, 50, 'observed', 'active', '', 'GHSA-10643-HOT', '{}'::jsonb
FROM generate_series(1, 3200) i`)
	// Cold CVE (40 rows) + member-only ID (150 rows) + background rows.
	mustExec("cold and member", `
INSERT INTO supply_chain_impact_finding_supports
  (fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id, priority_score,
   source_confidence, suppression_state, cve_id, advisory_id, payload)
SELECT 'reducer_supply_chain_impact_finding:' || encode(sha256(('cold:' || i)::bytea), 'hex'), 'ck:cold:' || i,
  's10643:h1', 's10643:h1/g1', 'f:cold:' || i, 1, 10, 'observed', 'active', 'CVE-10643-COLD', '', '{}'::jsonb
FROM generate_series(1, 40) i
UNION ALL
SELECT 'reducer_supply_chain_impact_finding:' || encode(sha256(('mbr:' || i)::bytea), 'hex'), 'ck:mbr:' || i,
  CASE WHEN i % 2 = 0 THEN 's10643:h2' ELSE 's10643:h5' END,
  CASE WHEN i % 2 = 0 THEN 's10643:h2/g1' ELSE 's10643:h5/g1' END,
  'f:mbr:' || i, 1, 10, 'observed', 'active', 'CVE-10643-OTHER-' || i, '',
  jsonb_build_object('cve_id', 'CVE-10643-OTHER-' || i, 'provenance', jsonb_build_object('advisory_group_members', jsonb_build_array('GHSA-10643-MBR')))
FROM generate_series(1, 150) i`)
	mustExec("vacuum analyze", `VACUUM (ANALYZE) supply_chain_impact_finding_supports`)
	mustExec("analyze scopes", `ANALYZE ingestion_scopes`)
}

// TestSupplyChainImpactSupportsHolderMassShortCircuitLive proves #10643 Fix A on live PostgreSQL 18:
// pushing saturation checks into adv and m3 LATERAL WHERE clauses emits
// Result -> One-Time Filter, skips adv and m3 completely (0 index searches /
// never executed) on saturated IDs, and returns 0/0 EXCEPT ALL against the
// pre-Fix-A baseline query for both HolderMassProbeQuery and HolderRoutingMassQuery.
func TestSupplyChainImpactSupportsHolderMassShortCircuitLive(t *testing.T) {
	ctx, sqldb := fanOutLiveDB(t)
	seed10643SupportsCorpus(t, ctx, sqldb)

	legacyProbe := buildLegacyHolderMassQuery(
		supplychaincore.HolderMassProbeCap,
		supplychaincore.HolderMassProbeFillToCapRows,
		supplychaincore.HolderMassProbeFillToCapRows,
	)
	legacyRouting := buildLegacyHolderMassQuery(
		supplychaincore.HolderKeyRangeMassGate+1,
		supplychaincore.HolderKeyRangeMassGate+1,
		supplychaincore.HolderMassProbeFillToCapRows,
	)

	allIDs := []string{"CVE-10643-HOT", "GHSA-10643-HOT", "CVE-10643-COLD", "GHSA-10643-MBR", "CVE-10643-NONE"}
	for _, tc := range []struct {
		name    string
		shipped string
		legacy  string
	}{
		{"probe", supplyfanout.HolderMassProbeQuery, legacyProbe},
		{"routing", supplyfanout.HolderRoutingMassQuery, legacyRouting},
	} {
		tx, err := sqldb.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("%s begin: %v", tc.name, err)
		}
		if err := supplyfanout.ApplyHolderMassProbeSettings(ctx, sqlTxQueryer{tx}, 10*time.Second); err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s settings: %v", tc.name, err)
		}
		// 1. Bidirectional 0/0 EXCEPT ALL differential across all 5 IDs.
		for _, dir := range []struct {
			label, left, right string
		}{
			{"shipped EXCEPT ALL legacy", tc.shipped, tc.legacy},
			{"legacy EXCEPT ALL shipped", tc.legacy, tc.shipped},
		} {
			var diff int64
			if err := tx.QueryRowContext(ctx,
				`SELECT count(*) FROM ((`+dir.left+`) EXCEPT ALL (`+dir.right+`)) d`,
				array.StringArray(allIDs)).Scan(&diff); err != nil {
				_ = tx.Rollback()
				t.Fatalf("%s %s: %v", tc.name, dir.label, err)
			}
			if diff != 0 {
				_ = tx.Rollback()
				t.Fatalf("%s %s = %d, want 0", tc.name, dir.label, diff)
			}
		}
		// 2. EXPLAIN (ANALYZE, BUFFERS) on a saturated hot CVE: both adv and m3
		// must emit One-Time Filter and report (never executed) / Index Searches: 0.
		rows, err := tx.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+tc.shipped, array.StringArray([]string{"CVE-10643-HOT"}))
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s explain: %v", tc.name, err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				t.Fatal(err)
			}
			lines = append(lines, line)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s explain rows: %v", tc.name, err)
		}
		_ = tx.Rollback()
		plan := strings.Join(lines, "\n")
		t.Logf("%s saturated EXPLAIN:\n%s", tc.name, plan)
		if got := strings.Count(plan, "One-Time Filter:"); got < 2 {
			t.Fatalf("%s saturated plan has %d One-Time Filter nodes, want >= 2:\n%s", tc.name, got, plan)
		}
		for _, skippedIdx := range []string{holderAdvisoryScopeGenIdx, holderMembersIdx} {
			foundSkipped := false
			for _, line := range lines {
				if strings.Contains(line, skippedIdx) && strings.Contains(line, "(never executed)") {
					foundSkipped = true
				}
			}
			if !foundSkipped {
				t.Fatalf("%s saturated plan did not skip %s with (never executed):\n%s", tc.name, skippedIdx, plan)
			}
		}
	}
}

// TestSupplyChainImpactSupportsHolderLooseIndexScanLive proves #10643 Fix B on live PostgreSQL 18:
// FindSupplyChainImpactHoldersQuery uses WITH RECURSIVE loose index scans via
// Index Only Scan on supply_chain_impact_finding_supports_cve_scope_gen_idx and
// _advisory_scope_gen_idx, and returns 0/0 EXCEPT ALL against the pre-Fix-B
// full-scan supports query across hot CVE, hot advisory, foreign member,
// combined (with duplicate and blank IDs), and unknown lookup sets.
func TestSupplyChainImpactSupportsHolderLooseIndexScanLive(t *testing.T) {
	ctx, sqldb := fanOutLiveDB(t)
	seed10643SupportsCorpus(t, ctx, sqldb)

	sets := []struct {
		name string
		ids  []string
	}{
		{"hot cve", []string{"CVE-10643-HOT"}},
		{"hot advisory", []string{"GHSA-10643-HOT"}},
		{"foreign member", []string{"GHSA-10643-MBR"}},
		{"combined with dup and blank", []string{"CVE-10643-HOT", "CVE-10643-HOT", "", "GHSA-10643-HOT", "GHSA-10643-MBR", "CVE-10643-COLD"}},
		{"unknown", []string{"CVE-10643-NONE"}},
	}
	for _, s := range sets {
		for _, dir := range []struct {
			label, left, right string
		}{
			{"shipped EXCEPT ALL legacy", supplyfanout.FindSupplyChainImpactHoldersQuery, legacySupportsHoldersQuery},
			{"legacy EXCEPT ALL shipped", legacySupportsHoldersQuery, supplyfanout.FindSupplyChainImpactHoldersQuery},
		} {
			var diff int64
			if err := sqldb.QueryRowContext(ctx,
				`SELECT count(*) FROM ((`+dir.left+`) EXCEPT ALL (`+dir.right+`)) d`,
				array.StringArray(s.ids), "s10643:own").Scan(&diff); err != nil {
				t.Fatalf("%s %s: %v", s.name, dir.label, err)
			}
			if diff != 0 {
				t.Fatalf("%s %s = %d, want 0", s.name, dir.label, diff)
			}
		}
	}

	rows, err := sqldb.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+supplyfanout.FindSupplyChainImpactHoldersQuery,
		array.StringArray([]string{"CVE-10643-HOT", "GHSA-10643-HOT", "GHSA-10643-MBR"}), "s10643:own")
	if err != nil {
		t.Fatalf("explain loose index scan: %v", err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows: %v", err)
	}
	plan := strings.Join(lines, "\n")
	t.Logf("loose index scan EXPLAIN:\n%s", plan)
	if v := holderLooseIndexScanPlanViolation(plan); v != "" {
		t.Fatalf("loose index scan plan violation: %s\n%s", v, plan)
	}
}
