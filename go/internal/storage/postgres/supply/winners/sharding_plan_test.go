// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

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
	store := NewSupplyChainImpactWinnersStore(pgshared.SQLDB{DB: rawDB}).WithShardCount(shardCount)
	bounds := ChunkBounds(store)
	tx, err := pgshared.SQLDB{DB: rawDB}.Begin(ctx)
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
	plans.DirtyLogAdmit, err = runExplainAnalyzeBuffersForTest(ctx, tx, admitWinnersKeyedWindowShardSQL, shardID, bounds.DirtyRows)
	if err != nil {
		return plans, fmt.Errorf("explain dirty_log admit: %w", err)
	}
	for _, stmt := range []string{indexWinnersKeyedConsumedSeqSQL, analyzeWinnersKeyedConsumedSQL} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return plans, fmt.Errorf("prepare consumed index: %w", err)
		}
	}
	if _, err := buildWinnersKeyedIdentsPhaseShard(ctx, tx, shardID, bounds.ScopeRows); err != nil {
		return plans, fmt.Errorf("build shard idents: %w", err)
	}
	var res supplychaincore.SupplyChainImpactWinnersResweep
	chunk, err := RunKeyedActiveFactsPhase(store, ctx, tx, bounds, &res)
	if err != nil {
		return plans, fmt.Errorf("build active facts: %w", err)
	}
	applySQL := applyWinnersKeyedShardSQL
	if chunk.KeyPresenceProbe {
		applySQL = applyWinnersKeyedTop1ShardSQL
	}
	plans.CanonicalApply, err = runExplainAnalyzeBuffersForTest(ctx, tx, applySQL, time.Now().UTC(), shardID, shardCount)
	if err != nil {
		return plans, fmt.Errorf("explain canonical apply: %w", err)
	}
	return plans, nil
}
