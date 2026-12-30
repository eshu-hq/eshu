// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// TestSupplyChainImpactCVEListFullShardWriterLive drives the real Postgres writer at
// full-shard volume for eshu-hq/eshu#10354 (Phase 5 5.2, criterion 1
// writer layer): 334 cve_list CVEs (334 supports, 0 finding facts) through
// WriteSupplyChainImpactFindings on a disposable database. It records
// wall-clock and row counts, proves idempotent replay (stable row count,
// empty change set), exercises the retraction statement with a dropped-CVE
// rescan, and EXPLAINs the shipped versioned-upsert statement with
// arguments read back from the writer's own rows (derived, never
// hand-copied). The retraction statement text is unexported, so its plan
// is covered by execution (non-zero retracted count) rather than EXPLAIN;
// the evidence note records that boundary explicitly.
func TestSupplyChainImpactCVEListFullShardWriterLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	fanOutSeedScope(t, ctx, db, "cve-shard", "g2", "g1")
	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB: supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
	}

	cves := make([]string, 0, 334)
	for i := 0; i < 334; i++ {
		cves = append(cves, fmt.Sprintf("CVE-2024-%04d", 1000+i))
	}
	findings := make([]supplychaincore.SupplyChainImpactFinding, 0, len(cves))
	for _, cve := range cves {
		findings = append(findings, fanOutLiveFinding(cve))
	}

	start := time.Now()
	result, err := writer.WriteSupplyChainImpactFindings(ctx, supplychaincore.SupplyChainImpactWrite{
		IntentID: "intent-cve-shard-g1", ScopeID: "cve-shard", GenerationID: fanOutGen("cve-shard", "g1"),
		SourceSystem: "synthetic", Cause: "5.2 full-shard proof", Findings: findings, FencingToken: 1,
	})
	writeElapsed := time.Since(start)
	if err != nil {
		t.Fatalf("full-shard write: %v", err)
	}
	if len(result.ChangedCVEIDs) != len(cves) {
		t.Fatalf("first pass changed %d CVEs, want all %d", len(result.ChangedCVEIDs), len(cves))
	}
	if result.FactsWritten == 0 {
		t.Fatal("first pass FactsWritten = 0, want the written row count")
	}
	t.Logf("5.2 full-shard write: %d findings, %d supports written in %v", len(findings), result.FactsWritten, writeElapsed)

	// Since #10880 PR-C2 the writer stores findings only in the supports table
	// and writes no finding fact row, so the stored row count is the supports
	// count and FactsWritten counts supports.
	supportsCount := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id = 'cve-shard' AND generation_id = $1`, fanOutGen("cve-shard", "g1")).Scan(&n); err != nil {
			t.Fatalf("count stored supports: %v", err)
		}
		return n
	}
	stored := supportsCount()
	if stored != result.FactsWritten {
		t.Fatalf("stored supports = %d, writer reported FactsWritten = %d", stored, result.FactsWritten)
	}
	var factRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE scope_id = 'cve-shard' AND generation_id = $1`, fanOutGen("cve-shard", "g1")).Scan(&factRows); err != nil {
		t.Fatalf("count finding fact rows: %v", err)
	}
	if factRows != 0 {
		t.Fatalf("finding fact rows = %d, want 0: the writer stores supports only", factRows)
	}

	// Identical replay: empty change set, stable row count (idempotent).
	replay, err := writer.WriteSupplyChainImpactFindings(ctx, supplychaincore.SupplyChainImpactWrite{
		IntentID: "intent-cve-shard-g1-replay", ScopeID: "cve-shard", GenerationID: fanOutGen("cve-shard", "g1"),
		SourceSystem: "synthetic", Cause: "5.2 idempotency replay", Findings: findings, FencingToken: 2,
	})
	if err != nil {
		t.Fatalf("replay write: %v", err)
	}
	if len(replay.ChangedCVEIDs) != 0 {
		t.Fatalf("replay changed = %v, want none", replay.ChangedCVEIDs)
	}
	if storedAfter := supportsCount(); storedAfter != stored {
		t.Fatalf("rows after replay = %d, want stable %d", storedAfter, stored)
	}

	// Same-generation rewrite that drops 34 CVEs exercises the retraction
	// statement for real: retraction deletes the supports of the same
	// (scope, generation) this pass no longer derives.
	kept := findings[:300]
	rescan, err := writer.WriteSupplyChainImpactFindings(ctx, supplychaincore.SupplyChainImpactWrite{
		IntentID: "intent-cve-shard-g1-rewrite", ScopeID: "cve-shard", GenerationID: fanOutGen("cve-shard", "g1"),
		SourceSystem: "synthetic", Cause: "5.2 retraction proof", Findings: kept, FencingToken: 3,
	})
	if err != nil {
		t.Fatalf("rescan write: %v", err)
	}
	if rescan.FactsRetracted == 0 {
		t.Fatal("rescan FactsRetracted = 0, want the dropped-CVE supports")
	}
	t.Logf("5.2 rescan: retracted %d rows for 34 dropped CVEs", rescan.FactsRetracted)

	if got := supportsCount(); got != len(kept) {
		t.Fatalf("supports after the dropped-CVE rescan = %d, want the %d kept", got, len(kept))
	}

	// EXPLAIN the shipped supports upsert (the statement the writer runs since
	// #10880 PR-C2) with arguments read back from the writer's own rows:
	// derived evidence, no hand copy. The pass is an identical rewrite, so the
	// write-on-change guard leaves every row alone.
	var factIDs, scopeIDs, genIDs, confidences, keys, payloads []string
	rows, err := db.QueryContext(ctx, `SELECT fact_id, scope_id, generation_id, source_confidence, COALESCE(stable_fact_key, ''), payload::text FROM supply_chain_impact_finding_supports WHERE scope_id = 'cve-shard' AND generation_id = $1 ORDER BY fact_id`, fanOutGen("cve-shard", "g1"))
	if err != nil {
		t.Fatalf("read back written rows: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var factID, scopeID, genID, confidence, key, payload string
		if err := rows.Scan(&factID, &scopeID, &genID, &confidence, &key, &payload); err != nil {
			t.Fatalf("scan written row: %v", err)
		}
		factIDs, scopeIDs, genIDs = append(factIDs, factID), append(scopeIDs, scopeID), append(genIDs, genID)
		confidences, keys, payloads = append(confidences, confidence), append(keys, key), append(payloads, payload)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(factIDs) == 0 {
		t.Fatal("no written rows to derive upsert arguments from")
	}
	args := []any{factIDs, scopeIDs, genIDs, confidences, keys, payloads}
	planRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+supplyfanout.UpsertSupplyChainImpactSupportRowsSQL, args...)
	if err != nil {
		t.Fatalf("explain upsert: %v", err)
	}
	defer planRows.Close()
	var plan []string
	for planRows.Next() {
		var line string
		if err := planRows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, line)
	}
	if err := planRows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	if len(plan) == 0 {
		t.Fatal("empty upsert plan")
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "supply_chain_impact_finding_supports") {
		t.Fatalf("upsert plan names no supports access:\n%s", joined)
	}
	for _, line := range plan {
		t.Logf("5.2 upsert plan: %s", line)
	}

	var pgVersion string
	if err := db.QueryRowContext(ctx, `SELECT version()`).Scan(&pgVersion); err != nil {
		t.Fatalf("pg version: %v", err)
	}
	t.Logf("5.2 writer proof backend: %s", pgVersion)
}
