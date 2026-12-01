// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestSupplyChainImpactWinnersShardIDDeterministicAndBounded(t *testing.T) {
	t.Parallel()

	cases := [][5]string{
		{"", "", "", "", ""},
		{"pkg:npm/a|b:c", `repo"\x`, "sha256:émoji🚀", "CVE-2026-0001", "GHSA-1234"},
		{"a|b", "c", "", "", ""},
		{"a", "b|c", "", "", ""},
		{"a:b", "c", "d", "e", "f"},
		{"a", "b:c", "d", "e", "f"},
		{strings.Repeat("long-pkg-", 500), strings.Repeat("repo-", 200), strings.Repeat("d", 128), "CVE-2026-99999", "GHSA-xxxx-yyyy-zzzz"},
	}
	for _, tc := range cases {
		s1 := SupplyChainImpactWinnersShardID(tc[0], tc[1], tc[2], tc[3], tc[4])
		s2 := SupplyChainImpactWinnersShardID(tc[0], tc[1], tc[2], tc[3], tc[4])
		if s1 != s2 {
			t.Fatalf("non-deterministic shard for %q: %d vs %d", tc, s1, s2)
		}
		if s1 < 0 || s1 >= SupplyChainImpactWinnersShardCount {
			t.Fatalf("shard %d out of range [0,%d) for %q", s1, SupplyChainImpactWinnersShardCount, tc)
		}
	}
	// Pin two known vectors verified directly against PostgreSQL 18.7 sha256().
	if got := SupplyChainImpactWinnersShardID("", "", "", "", ""); got != 5 {
		t.Fatalf("empty 5-tuple shard = %d, want 5", got)
	}
	if got := SupplyChainImpactWinnersShardID("pkg:npm/a|b:c", `repo"\x`, "sha256:émoji🚀", "CVE-2026-0001", "GHSA-1234"); got != 4 {
		t.Fatalf("unicode/delimiter 5-tuple shard = %d, want 4", got)
	}

	// Verify balanced distribution across 16,000 synthetic identifiers.
	var counts [SupplyChainImpactWinnersShardCount]int
	for i := 1; i <= 16000; i++ {
		shard := SupplyChainImpactWinnersShardID(
			fmt.Sprintf("pkg:npm/pkg-%d", i),
			fmt.Sprintf("repo-%d", i%100),
			fmt.Sprintf("sha256:%d", i),
			fmt.Sprintf("CVE-2026-%d", i),
			fmt.Sprintf("CVE-2026-%d", i),
		)
		counts[shard]++
	}
	for shard, c := range counts {
		if c < 800 || c > 1200 {
			t.Errorf("shard %d received %d/16000 keys; expected uniform distribution near 1000", shard, c)
		}
	}
}

// WinnersShardExplainPlans holds live EXPLAIN (ANALYZE, BUFFERS) output for the
// three core per-shard hot-path statements on a rolled-back transaction.
type WinnersShardExplainPlans struct {
	StagingCollapse string
	DirtyLogAdmit   string
	CanonicalApply  string
}

func runExplainAnalyzeBuffersForTest(ctx context.Context, q db.Queryer, query string, args ...any) (string, error) {
	rows, err := q.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), rows.Err()
}

// ExplainWinnersShardPipelineForTest executes EXPLAIN (ANALYZE, BUFFERS) on
// per-shard staging collapse, per-shard dirty_log drain, and per-shard
// canonical winners upsert/delete inside one rolled-back transaction so caller
// state is untouched.
func ExplainWinnersShardPipelineForTest(ctx context.Context, rawDB *sql.DB, shardID, shardCount int) (WinnersShardExplainPlans, error) {
	store := NewSupplyChainImpactWinnersStore(SQLDB{DB: rawDB}).WithShardCount(shardCount)
	bounds := store.chunkBounds()
	tx, err := SQLDB{DB: rawDB}.Begin(ctx)
	if err != nil {
		return WinnersShardExplainPlans{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var staged, lo, bound int64
	if err := scanWinnersStagingRow(ctx, tx, selectWinnersStagingShardFactBoundSQL, "staging bound", []any{shardID, defaultWinnersStagingCollapseMaxRows}, &staged, &lo, &bound); err != nil {
		return WinnersShardExplainPlans{}, err
	}
	if staged == 0 {
		return WinnersShardExplainPlans{}, fmt.Errorf("shard %d has no staged fact rows to explain", shardID)
	}
	var plans WinnersShardExplainPlans
	plans.StagingCollapse, err = runExplainAnalyzeBuffersForTest(ctx, tx, collapseWinnersStagingShardFactSQL, shardID, lo, bound)
	if err != nil {
		return plans, fmt.Errorf("explain staging collapse: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ANALYZE supply_chain_impact_winners_dirty_log`); err != nil {
		return plans, fmt.Errorf("analyze dirty_log before admit explain: %w", err)
	}
	if _, err := tx.ExecContext(ctx, createWinnersKeyedConsumedSQL); err != nil {
		return plans, fmt.Errorf("create consumed: %w", err)
	}
	plans.DirtyLogAdmit, err = runExplainAnalyzeBuffersForTest(ctx, tx, admitWinnersKeyedWindowShardSQL, shardID, bounds.dirtyRows)
	if err != nil {
		return plans, fmt.Errorf("explain dirty_log admit: %w", err)
	}
	for _, stmt := range []string{indexWinnersKeyedConsumedSeqSQL, analyzeWinnersKeyedConsumedSQL} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return plans, fmt.Errorf("prepare consumed index: %w", err)
		}
	}
	if _, err := buildWinnersKeyedIdentsPhaseShard(ctx, tx, shardID, bounds.scopeRows); err != nil {
		return plans, fmt.Errorf("build shard idents: %w", err)
	}
	var res supplychaincore.SupplyChainImpactWinnersResweep
	chunk, err := store.runKeyedActiveFactsPhase(ctx, tx, bounds, &res)
	if err != nil {
		return plans, fmt.Errorf("build active facts: %w", err)
	}
	applySQL := applyWinnersKeyedShardSQL
	if chunk.keyPresenceProbe {
		applySQL = applyWinnersKeyedTop1ShardSQL
	}
	plans.CanonicalApply, err = runExplainAnalyzeBuffersForTest(ctx, tx, applySQL, time.Now().UTC(), shardID, shardCount)
	if err != nil {
		return plans, fmt.Errorf("explain canonical apply: %w", err)
	}
	return plans, nil
}
