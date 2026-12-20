// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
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

type shardedScopeMetricFakeTx struct {
	pairs  [][2]string
	rows   map[string]int64
	idents int64
}

func (tx *shardedScopeMetricFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch query {
	case insertWinnersKeyedScopePairIdentsShardSQL:
		return phaseFakeResult{rows: tx.rows[args[0].(string)]}, nil
	case deleteWinnersKeyedDeferredScopeRowsSQL:
		return phaseFakeResult{rows: int64(len(args[0].([]string)))}, nil
	default:
		return phaseFakeResult{}, nil
	}
}

func (tx *shardedScopeMetricFakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case selectWinnersKeyedScopePairsSQL:
		return &scopePairRows{pairs: tx.pairs, at: -1}, nil
	case countWinnersKeyedIdentsSQL:
		return &singleInt64Rows{val: tx.idents}, nil
	default:
		return nil, errors.New("unscripted query: " + query)
	}
}

func (*shardedScopeMetricFakeTx) Commit() error   { return nil }
func (*shardedScopeMetricFakeTx) Rollback() error { return nil }

type singleInt64Rows struct {
	val  int64
	done bool
}

func (r *singleInt64Rows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *singleInt64Rows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.val
	return nil
}

func (*singleInt64Rows) Err() error   { return nil }
func (*singleInt64Rows) Close() error { return nil }

// TestSupplyChainImpactWinnersRunKeyedShardScopeMetricsConservationAndPerShardDeferrals
// proves #11964: under K=16, scope_pairs_total samples shard 0 only (1x
// conservation), scope_rows_expanded_total sums every shard, and
// shard_scope_pairs_deferred_total records deferrals across ALL shards 0..K-1
// so off-shard-0 deferrals are never silent.
func TestSupplyChainImpactWinnersRunKeyedShardScopeMetricsConservationAndPerShardDeferrals(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(ctx) })
	inst, err := telemetry.NewInstruments(mp.Meter("sharded-scope-deferral-unit"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	store := SupplyChainImpactWinnersStore{
		Instruments:       inst,
		MaxIdentifiers:    1,
		ChunkMaxScopeRows: 5,
	}
	bounds := store.chunkBounds()
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

	// 1) Shard 0 expands 2 pairs (1 with rows, 1 empty) and defers 0.
	tx0 := &shardedScopeMetricFakeTx{
		pairs:  [][2]string{{"s1", "g1"}, {"s2", "g2"}},
		rows:   map[string]int64{"s1": 3, "s2": 0},
		idents: 2,
	}
	var res0 supplychaincore.SupplyChainImpactWinnersResweep
	if capped, err := store.runKeyedShard(ctx, tx0, bounds, now, 0, SupplyChainImpactWinnersShardCount, &res0); err != nil || capped == "" {
		t.Fatalf("shard 0 no-defer runKeyedShard = (%q, %v), want a sweep reason", capped, err)
	}

	// 2) Off-shard-0 (shard 7) hits the budget on s1 and defers s2 and s3 (2 deferred).
	tx7 := &shardedScopeMetricFakeTx{
		pairs:  [][2]string{{"s1", "g1"}, {"s2", "g2"}, {"s3", "g3"}},
		rows:   map[string]int64{"s1": 10, "s2": 4, "s3": 2},
		idents: 2,
	}
	var res7 supplychaincore.SupplyChainImpactWinnersResweep
	if capped, err := store.runKeyedShard(ctx, tx7, bounds, now, 7, SupplyChainImpactWinnersShardCount, &res7); err != nil || capped == "" {
		t.Fatalf("shard 7 defer runKeyedShard = (%q, %v), want a sweep reason", capped, err)
	}
	if res7.ScopePairsDeferred != 2 {
		t.Fatalf("shard 7 ScopePairsDeferred = %d, want 2", res7.ScopePairsDeferred)
	}

	// 3) Shard 0 hits the budget on s1 and defers s2 (1 deferred).
	tx0Defer := &shardedScopeMetricFakeTx{
		pairs:  [][2]string{{"s1", "g1"}, {"s2", "g2"}},
		rows:   map[string]int64{"s1": 6, "s2": 1},
		idents: 2,
	}
	var res0Defer supplychaincore.SupplyChainImpactWinnersResweep
	if capped, err := store.runKeyedShard(ctx, tx0Defer, bounds, now, 0, SupplyChainImpactWinnersShardCount, &res0Defer); err != nil || capped == "" {
		t.Fatalf("shard 0 defer runKeyedShard = (%q, %v), want a sweep reason", capped, err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	pairsByOutcome := map[string]int64{}
	var rowsExpanded, shardDeferred int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				switch m.Name {
				case "eshu_dp_supply_chain_impact_winners_scope_pairs_total":
					outcome, _ := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionOutcome))
					pairsByOutcome[outcome.AsString()] += dp.Value
				case "eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total":
					rowsExpanded += dp.Value
				case "eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total":
					shardDeferred += dp.Value
				}
			}
		}
	}
	// scope_pairs_total reflects shard 0 ONLY: expanded=2 (1+1), empty=1, deferred=1 (shard 7 excluded).
	if pairsByOutcome[telemetry.SupplyChainImpactWinnersScopePairExpanded] != 2 ||
		pairsByOutcome[telemetry.SupplyChainImpactWinnersScopePairEmpty] != 1 ||
		pairsByOutcome[telemetry.SupplyChainImpactWinnersScopePairDeferred] != 1 {
		t.Errorf("scope_pairs_total = %v, want expanded=2 empty=1 deferred=1 (shard-0 sampling only)", pairsByOutcome)
	}
	// scope_rows_expanded_total sums all shards: 3 + 10 + 6 = 19.
	if rowsExpanded != 19 {
		t.Errorf("scope_rows_expanded_total = %d, want 19", rowsExpanded)
	}
	// shard_scope_pairs_deferred_total sums ALL shards (0..K-1): shard7(2) + shard0(1) = 3.
	if shardDeferred != 3 {
		t.Errorf("shard_scope_pairs_deferred_total = %d, want 3 (shard 7 deferred 2 + shard 0 deferred 1)", shardDeferred)
	}
}

// TestCollapseWinnersStagingShardFactConflictTakesLeastCapturedAt pins #11149
// on the per-shard fact collapse arm so a late-committed earlier mark moves
// captured_at backwards via LEAST on conflict.
func TestCollapseWinnersStagingShardFactConflictTakesLeastCapturedAt(t *testing.T) {
	t.Parallel()

	const want = "captured_at = LEAST(supply_chain_impact_winners_dirty_log.captured_at, EXCLUDED.captured_at)"
	if !strings.Contains(collapseWinnersStagingShardFactSQL, want) {
		t.Errorf("collapseWinnersStagingShardFactSQL missing %q:\n%s", want, collapseWinnersStagingShardFactSQL)
	}
}
