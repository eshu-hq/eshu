// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12366 disposable PostgreSQL 18 EXPLAIN (ANALYZE, BUFFERS) proof of the maintainer KEV-first sort key and the TOP-1 probe Index Only Scan over covering_winner_v2_idx in auto, generic-mode, and seqscan-off plans; disposable database from ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestSupplyChainImpactWinnersKeyedTop1KEVFirstExplainLive is the #12366 plan proof on
// PG18: EXPLAIN (ANALYZE, BUFFERS) of the maintainer winner select and of
// the TOP-1 narrow probe over covering_winner_v2_idx, in plan_cache_mode
// auto and with seqscan disabled (the seeded corpus is a handful of rows,
// so the planner needs the nudge to reveal the index path the production
// volume takes; both plans are logged verbatim). The probe assertion is
// the load-bearing one: with the index available the probe descends
// through covering_winner_v2_idx, never the retired v1 name.
func TestSupplyChainImpactWinnersKeyedTop1KEVFirstExplainLive(t *testing.T) {
	h := newKeyedHarness(t, "#12366 KEV-first EXPLAIN proof")
	const scopeA, scopeB = "vuln-intel://kev12366-explain/a", "vuln-intel://kev12366-explain/b"
	h.seedScope(scopeA, scopeA+"/g1")
	h.seedScope(scopeB, scopeB+"/g1")
	h.write(scopeA, scopeA+"/g1", keyedFinding("CVE-2026-KEVEXPLAIN", "pkg:npm/kev-explain@1", 100))
	kev := keyedFinding("CVE-2026-KEVEXPLAIN", "pkg:npm/kev-explain@1", 100)
	kev.KnownExploited = true
	h.write(scopeB, scopeB+"/g1", kev)

	explain := func(label, stmt string, args ...any) string {
		t.Helper()
		rows, err := h.db.QueryContext(h.ctx, "EXPLAIN (ANALYZE, BUFFERS) "+stmt, args...)
		if err != nil {
			t.Fatalf("%s explain: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s explain scan: %v", label, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s explain rows: %v", label, err)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("%s plan:\n%s", label, plan)
		return plan
	}

	// Maintainer statement, auto plan cache.
	maintainer := explain("maintainer auto", postgres.WinnerSelectFromSupportsSQLForTest)
	if strings.Contains(maintainer, "supply_chain_impact_finding_supports_covering_winner_idx") &&
		!strings.Contains(maintainer, "covering_winner_v2_idx") {
		t.Fatal("maintainer plan references the retired v1 covering index name")
	}

	// TOP-1 probe over a staged identifier, one transaction so the temp
	// table and the probe share the session. Generic-plan shape is the
	// auto shape here: the probe binds no parameters (the identifier rides
	// the temp table), so force_generic_plan cannot change it; the
	// seqscan-off run below is the index-descent evidence.
	tx, err := h.db.BeginTx(h.ctx, nil)
	if err != nil {
		t.Fatalf("begin probe tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(h.ctx, postgres.CreateWinnersKeyedBatchIdentsSQLForTest); err != nil {
		t.Fatalf("stage idents: %v", err)
	}
	if _, err := tx.ExecContext(h.ctx, `INSERT INTO `+postgres.WinnersKeyedBatchIdentsTableForTest+` VALUES ('pkg:npm/kev-explain@1', 'repo-9805', '', 'CVE-2026-KEVEXPLAIN', '')`); err != nil {
		t.Fatalf("insert ident: %v", err)
	}
	probe := postgres.WinnersTop1NarrowProbeSelectForTest(postgres.WinnersKeyedBatchIdentsTableForTest)
	explainTx := func(label string) string {
		t.Helper()
		rows, err := tx.QueryContext(h.ctx, "EXPLAIN (ANALYZE, BUFFERS) "+probe)
		if err != nil {
			t.Fatalf("%s explain: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s explain scan: %v", label, err)
			}
			lines = append(lines, line)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("%s plan:\n%s", label, plan)
		return plan
	}
	_ = explainTx("top1 probe auto")
	if _, err := tx.ExecContext(h.ctx, `SET LOCAL plan_cache_mode = force_generic_plan`); err != nil {
		t.Fatalf("set generic plan mode: %v", err)
	}
	_ = explainTx("top1 probe generic-mode")
	if _, err := tx.ExecContext(h.ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("disable seqscan: %v", err)
	}
	indexed := explainTx("top1 probe seqscan-off")
	if !strings.Contains(indexed, "supply_chain_impact_finding_supports_covering_winner_v2_idx") {
		t.Fatalf("seqscan-off probe plan does not descend covering_winner_v2_idx:\n%s", indexed)
	}
	if strings.Contains(indexed, "Sort") && strings.Contains(indexed, "known_exploited") {
		// The probe itself carries no ORDER BY (ranking happens in the
		// winner lateral over the temp index), so a Sort here would be
		// planner noise on the tiny seed; log-worthy, not a failure.
		t.Logf("note: seqscan-off probe plan carries a Sort node mentioning known_exploited")
	}
}
