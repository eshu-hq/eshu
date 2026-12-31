// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const shardedWinnersCompareCols = `canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score,
	source_count, impact_status, ecosystem, severity_bucket, repository_id,
	cve_id, advisory_id, package_id, subject_digest, image_ref, priority_bucket,
	detection_profile, observed_version, match_reason, suppression_state, suppression_expires_at,
	service_ids, workload_ids, environments, payload, source_confidence, owner_scope_id`

// drainAllShards drives all 16 shards concurrently until dirty_staging and
// dirty_log are completely empty.
func drainAllShards(t *testing.T, h *keyedHarness, store supplywinners.SupplyChainImpactWinnersStore) {
	t.Helper()
	store = store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount)
	deadline := time.Now().Add(90 * time.Second)
	for {
		var wg sync.WaitGroup
		errCh := make(chan error, supplywinners.SupplyChainImpactWinnersShardCount)
		for s := 0; s < supplywinners.SupplyChainImpactWinnersShardCount; s++ {
			wg.Add(1)
			go func(shardID int) {
				defer wg.Done()
				if _, err := store.ResweepWinnersKeyedShard(h.ctx, shardID, supplywinners.SupplyChainImpactWinnersShardCount); err != nil {
					errCh <- fmt.Errorf("shard %d: %w", shardID, err)
				}
			}(s)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("sharded drain failed: %v", err)
		}
		if h.pendingDepth() == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sharded drain did not reach zero backlog: dirty=%d staging=%d", h.dirtyDepth(), h.stagingDepth())
		}
	}
}

// assertExceptAllZeroVsRecompute snapshots supply_chain_impact_canonical_winners,
// runs a fresh K=1 full recompute, and asserts EXCEPT ALL = 0/0 in both directions.
func assertExceptAllZeroVsRecompute(t *testing.T, ctx context.Context, db *sql.DB, store supplywinners.SupplyChainImpactWinnersStore, label string) {
	t.Helper()
	winnersLiveExec(t, ctx, db, `DROP TABLE IF EXISTS sharded_winners_snap`)
	winnersLiveExec(t, ctx, db, `CREATE TABLE sharded_winners_snap AS SELECT `+shardedWinnersCompareCols+` FROM supply_chain_impact_canonical_winners`)
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `DROP TABLE IF EXISTS sharded_winners_snap`) })

	winnersLiveExec(t, ctx, db, `DELETE FROM supply_chain_impact_canonical_winners`)
	if got, err := store.WithShardCount(1).ResweepWinners(ctx); err != nil || got.Skipped {
		t.Fatalf("%s: fresh K=1 recompute = %+v, %v", label, got, err)
	}

	var leftOnly, rightOnly int
	if err := db.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM (SELECT `+shardedWinnersCompareCols+` FROM sharded_winners_snap EXCEPT ALL SELECT `+shardedWinnersCompareCols+` FROM supply_chain_impact_canonical_winners) a),
       (SELECT count(*) FROM (SELECT `+shardedWinnersCompareCols+` FROM supply_chain_impact_canonical_winners EXCEPT ALL SELECT `+shardedWinnersCompareCols+` FROM sharded_winners_snap) b)`).Scan(&leftOnly, &rightOnly); err != nil {
		t.Fatalf("%s: EXCEPT ALL query: %v", label, err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("%s: EXCEPT ALL mismatch = %d/%d, want 0/0", label, leftOnly, rightOnly)
	}
	t.Logf("%s: EXCEPT ALL = %d/%d (verified)", label, leftOnly, rightOnly)
}

func seedWinnersBurstCorpus(t *testing.T, h *keyedHarness, scopes, perScope int) int {
	t.Helper()
	// Seed a baseline set of winners first so the burst exercises realistic
	// incremental upsert + unchanged + multi-scope candidate ranking under the
	// keyed path.
	total := 0
	for s := 0; s < scopes; s++ {
		scope := fmt.Sprintf("vuln-intel://11940-burst/s%02d", s)
		gen := scope + "/g1"
		h.seedScope(scope, gen)
		findings := make([]supplychaincore.SupplyChainImpactFinding, 0, perScope)
		for i := 0; i < perScope; i++ {
			id := s*perScope + i
			pkg := fmt.Sprintf("pkg:npm/burst-%04d", id/5)
			repo := fmt.Sprintf("repo-%02d", id%20)
			f := keyedFinding(fmt.Sprintf("CVE-2026-%06d", id), pkg, (id*13)%97+1)
			f.RepositoryID = repo
			findings = append(findings, f)
		}
		h.write(scope, gen, findings...)
		total += len(findings)
	}
	return total
}

func drainK1UntilEmpty(t *testing.T, h *keyedHarness) (time.Duration, int) {
	t.Helper()
	store := h.store.WithShardCount(1)
	start := time.Now()
	ticks := 0
	for h.pendingDepth() > 0 {
		res, err := store.ResweepWinnersKeyed(h.ctx)
		if err != nil {
			t.Fatalf("K=1 keyed tick %d: %v", ticks, err)
		}
		if res.Skipped {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		ticks++
	}
	return time.Since(start), ticks
}

func drainK16UntilEmpty(t *testing.T, h *keyedHarness) (time.Duration, int) {
	t.Helper()
	store := h.store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount)
	start := time.Now()
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		ticks  int
		firstE error
	)
	for s := 0; s < supplywinners.SupplyChainImpactWinnersShardCount; s++ {
		wg.Add(1)
		go func(shardID int) {
			defer wg.Done()
			localTicks := 0
			for {
				res, err := store.ResweepWinnersKeyedShard(h.ctx, shardID, supplywinners.SupplyChainImpactWinnersShardCount)
				if err != nil {
					mu.Lock()
					if firstE == nil {
						firstE = fmt.Errorf("shard %d: %w", shardID, err)
					}
					mu.Unlock()
					return
				}
				if !res.Skipped {
					localTicks++
				}
				// Stop once this shard has no staged or logged rows remaining.
				rem := h.count(`SELECT (SELECT count(*) FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND shard_id = $1) + (SELECT count(*) FROM supply_chain_impact_winners_dirty_log WHERE shard_id = $1)`, shardID)
				if rem == 0 {
					break
				}
			}
			mu.Lock()
			ticks += localTicks
			mu.Unlock()
		}(s)
	}
	wg.Wait()
	if firstE != nil {
		t.Fatalf("K=16 sharded drain failed: %v", firstE)
	}
	return time.Since(start), ticks
}

// TestSupplyChainImpactWinnersResweepShardedBurstAndExplainLive proves live
// PostgreSQL 18 query plans (EXPLAIN ANALYZE BUFFERS) for per-shard staging
// collapse, dirty_log drain, and canonical winners apply, and benchmarks K=1 vs
// K=16 wall-clock drain on an identical burst (1,400 identifiers in default CI
// smoke mode; 14,000 identifiers when ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SCALE_PROOF=1x).
func TestSupplyChainImpactWinnersResweepShardedBurstAndExplainLive(t *testing.T) {
	knob := strings.TrimSpace(winnersScaleKnob(winnersScaleEnv))
	scopes, perScope := 14, 100 // 1,400 distinct 5-tuple identifiers for fast CI gate
	if knob == "1x" || knob == "14k" {
		scopes, perScope = 14, 1000 // 14,000 distinct 5-tuple identifiers (#11940 proof)
	}

	h1 := newKeyedHarness(t, "#11940 burst K=1 baseline")
	h16 := newKeyedHarness(t, "#11940 burst K=16 sharded")
	h16.db.SetMaxOpenConns(32)
	h16.db.SetMaxIdleConns(24)

	total1 := seedWinnersBurstCorpus(t, h1, scopes, perScope)
	total16 := seedWinnersBurstCorpus(t, h16, scopes, perScope)
	if total1 != total16 {
		t.Fatalf("corpus mismatch: K=1=%d K=16=%d", total1, total16)
	}
	// Analyze tables after bulk seed so planner statistics reflect the burst.
	for _, h := range []*keyedHarness{h1, h16} {
		h.exec(`ANALYZE supply_chain_impact_winners_dirty_staging`)
		h.exec(`ANALYZE supply_chain_impact_finding_supports`)
		h.exec(`ANALYZE fact_records`)
	}

	// Capture live EXPLAIN (ANALYZE, BUFFERS) on shard 0 inside a rolled-back
	// transaction so the timed K=16 drain sees the exact untouched burst.
	plans, err := supplywinners.ExplainWinnersShardPipelineForTest(h16.ctx, h16.db, 0, supplywinners.SupplyChainImpactWinnersShardCount)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS) shard 0 pipeline: %v", err)
	}
	t.Logf("=== EXPLAIN (ANALYZE, BUFFERS) per-shard staging collapse (shard 0, %d total idents) ===\n%s", total16, plans.StagingCollapse)
	t.Logf("=== EXPLAIN (ANALYZE, BUFFERS) per-shard dirty_log admit (shard 0) ===\n%s", plans.DirtyLogAdmit)
	t.Logf("=== EXPLAIN (ANALYZE, BUFFERS) per-shard canonical winners apply (shard 0) ===\n%s", plans.CanonicalApply)

	durK1, ticksK1 := drainK1UntilEmpty(t, h1)
	durK16, ticksK16 := drainK16UntilEmpty(t, h16)

	if h1.pendingDepth() != 0 || h16.pendingDepth() != 0 {
		t.Fatalf("residual backlog after drain: K=1=%d K=16=%d", h1.pendingDepth(), h16.pendingDepth())
	}
	if durK16 >= 60*time.Second {
		t.Fatalf("K=16 drain of %d identifiers took %s, want < 60s", total16, durK16)
	}

	rateK1 := float64(total1) / durK1.Seconds()
	rateK16 := float64(total16) / durK16.Seconds()
	speedup := durK1.Seconds() / durK16.Seconds()
	t.Logf("BURST BENCHMARK (%d identifiers): K=1 %.3fs (%.1f idents/s, %d ticks) vs K=16 %.3fs (%.1f idents/s, %d ticks) | speedup=%.2fx",
		total16, durK1.Seconds(), rateK1, ticksK1, durK16.Seconds(), rateK16, ticksK16, speedup)

	// Verify exact EXCEPT ALL = 0/0 parity on both K=1 and K=16 tables.
	rowsK1 := h1.count(`SELECT count(*) FROM supply_chain_impact_canonical_winners`)
	rowsK16 := h16.count(`SELECT count(*) FROM supply_chain_impact_canonical_winners`)
	if rowsK1 != total1 || rowsK16 != total16 {
		t.Fatalf("canonical winners row count mismatch: K=1=%d K=16=%d want=%d", rowsK1, rowsK16, total16)
	}
	assertExceptAllZeroVsRecompute(t, h1.ctx, h1.db, h1.store, "burst K=1 vs recompute")
	assertExceptAllZeroVsRecompute(t, h16.ctx, h16.db, h16.store, "burst K=16 vs recompute")
}

// TestSupplyChainImpactWinnersResweepShardedScopeMetricsNoInflationLive proves F6:
// a fanned-out NVD scope activation under K=16 reports ScopeMarks=1,
// NVDScopeRowsPerHour=1 (before and after drain), and TriggerCaptured.Activation=1
// (never 16x inflated) across both sharded keyed drains and bounded full sweeps.
func TestSupplyChainImpactWinnersResweepShardedScopeMetricsNoInflationLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 F6 zero 16x scope-mark/NVD inflation")
	const nvdScope = "vuln-intel://nvd/11940-f6"
	h.seedScope(nvdScope, nvdScope+"/g1")
	h.exec(`INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ($1, $2, $3, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at, updated_at = EXCLUDED.updated_at`,
		supplyimpact.SupplyChainImpactSupportsBackfillMarker, supplyfanout.SupplyChainImpactSupportsContractVersion, keyedNow)
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = meterProvider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("sharded-scope-metrics-test"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}
	shardStore := h.store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount).WithInstruments(instruments)
	if got, err := shardStore.ResweepWinners(h.ctx); err != nil || got.Skipped {
		t.Fatalf("seed K=16 baseline = %+v, %v", got, err)
	}
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_tally`)

	// Stage exactly one NVD scope activation (NULL -> g2) so the mark fans out to 0..15.
	h.exec(`UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = $1`, nvdScope)
	h.exec(`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`, nvdScope, nvdScope+"/g1")
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_tally`)
	h.addGeneration(nvdScope, nvdScope+"/g2", "pending")
	h.write(nvdScope, nvdScope+"/g2", keyedFinding("CVE-2026-6001", "pkg:npm/f6-a", 10))
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact'`)
	h.exec(`UPDATE scope_generations SET status = 'active', activated_at = now() WHERE scope_id = $1 AND generation_id = $2`, nvdScope, nvdScope+"/g2")
	h.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, nvdScope, nvdScope+"/g2")
	// Fan out via shard 15 first (leaving shard 0's scope mark live in dirty_log).
	res15, err := shardStore.ResweepWinnersKeyedShard(h.ctx, 15, supplywinners.SupplyChainImpactWinnersShardCount)
	if err != nil || res15.Skipped {
		t.Fatalf("shard 15 tick = %+v, %v", res15, err)
	}

	stats, err := shardStore.DirtyLogStats(h.ctx)
	if err != nil {
		t.Fatalf("DirtyLogStats: %v", err)
	}
	if stats.ScopeMarks != 1 {
		t.Fatalf("DirtyLogStats.ScopeMarks = %d, want 1 (must not be 16x inflated)", stats.ScopeMarks)
	}
	sampler := vulnerabilitystore.NewNVDBaselineTripSampler(postgres.SQLDB{DB: h.db})
	beforeSample, err := sampler.SampleNVDBaselineTrip(h.ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("SampleNVDBaselineTrip before drain: %v", err)
	}
	if beforeSample.NVDScopeRowsPerHour != 1 {
		t.Fatalf("NVDScopeRowsPerHour before drain = %d, want 1", beforeSample.NVDScopeRowsPerHour)
	}

	// Drain remaining shards 0..14 and sum TriggerCaptured.Activation across all 16 shards.
	totalActivation := res15.TriggerCaptured.Activation
	for s := 0; s < 15; s++ {
		res, err := shardStore.ResweepWinnersKeyedShard(h.ctx, s, supplywinners.SupplyChainImpactWinnersShardCount)
		if err != nil || res.Skipped {
			t.Fatalf("shard %d tick = %+v, %v", s, res, err)
		}
		totalActivation += res.TriggerCaptured.Activation
	}
	if totalActivation != 1 {
		t.Fatalf("sum TriggerCaptured.Activation across 16 shards = %d, want 1", totalActivation)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(h.ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var scopePairsTotal, scopeRowsTotal, shardDeferredTotal int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				switch m.Name {
				case "eshu_dp_supply_chain_impact_winners_scope_pairs_total":
					scopePairsTotal += dp.Value
				case "eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total":
					scopeRowsTotal += dp.Value
				case "eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total":
					shardDeferredTotal += dp.Value
				}
			}
		}
	}
	if scopePairsTotal != 1 {
		t.Fatalf("scope_pairs_total across 16 shards = %d, want 1 (must not be 16x inflated)", scopePairsTotal)
	}
	if scopeRowsTotal != 1 {
		t.Fatalf("scope_rows_expanded_total across 16 shards = %d, want 1 (conserved across all shards)", scopeRowsTotal)
	}
	if shardDeferredTotal != 0 {
		t.Fatalf("shard_scope_pairs_deferred_total with no budget deferral = %d, want 0", shardDeferredTotal)
	}
	afterSample, err := sampler.SampleNVDBaselineTrip(h.ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("SampleNVDBaselineTrip after drain: %v", err)
	}
	if afterSample.NVDScopeRowsPerHour != 1 {
		t.Fatalf("NVDScopeRowsPerHour after drain = %d, want 1", afterSample.NVDScopeRowsPerHour)
	}

	// Also verify bounded full sweep draining a fanned-out 16-shard NVD scope flip (g2->g3 = 2 marks, not 32).
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_tally`)
	h.addGeneration(nvdScope, nvdScope+"/g3", "pending")
	h.activate(nvdScope, nvdScope+"/g2", nvdScope+"/g3")
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET contract_version = 0 WHERE singleton = 1`)
	fullRes, err := shardStore.ResweepWinnersUnlessCurrent(h.ctx)
	if err != nil || fullRes.Skipped {
		t.Fatalf("full sweep with fanned-out NVD scope mark = %+v, %v", fullRes, err)
	}
	if fullRes.TriggerCaptured.Activation != 2 {
		t.Fatalf("full sweep TriggerCaptured.Activation = %d, want 2 (old+new gen, not 32)", fullRes.TriggerCaptured.Activation)
	}
	fullSample, err := sampler.SampleNVDBaselineTrip(h.ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("SampleNVDBaselineTrip after full sweep: %v", err)
	}
	if fullSample.NVDScopeRowsPerHour != 2 {
		t.Fatalf("NVDScopeRowsPerHour after full sweep = %d, want 2 (not 32)", fullSample.NVDScopeRowsPerHour)
	}
	assertShardedOffShardZeroScopeDeferralLive(t, h, shardStore, reader, scopePairsTotal)
}

// assertShardedOffShardZeroScopeDeferralLive proves #11964 live: when shard 0
// has zero supports rows for two fanned-out scope pairs while a non-zero shard
// exceeds ChunkMaxScopeRows and defers the second pair, scope_pairs_total keeps
// 1x shard-0 sampling (outcome="deferred" stays 0) while
// shard_scope_pairs_deferred_total records the off-shard-0 deferral.
func assertShardedOffShardZeroScopeDeferralLive(
	t *testing.T,
	h *keyedHarness,
	shardStore supplywinners.SupplyChainImpactWinnersStore,
	reader *sdkmetric.ManualReader,
	priorScopePairs int64,
) {
	t.Helper()
	var targetShard int
	var pkg1, pkg2 string
	for i := 0; i < 256; i++ {
		p := fmt.Sprintf("pkg:npm/f6-defer-%d", i)
		s := int(supplywinners.SupplyChainImpactWinnersShardID(p, "repo-9805", "", "CVE-2026-6101", ""))
		if s == 0 {
			continue
		}
		if pkg1 == "" {
			targetShard, pkg1 = s, p
		} else if s == targetShard {
			pkg2 = p
			break
		}
	}
	if targetShard == 0 || pkg2 == "" {
		t.Fatalf("could not find two packages mapping to the same off-shard-0 shard")
	}

	const scopeA = "vuln-intel://nvd/11964-a"
	const scopeB = "vuln-intel://nvd/11964-b"
	for _, sc := range []struct {
		scope string
		pkg   string
	}{{scopeA, pkg1}, {scopeB, pkg2}} {
		h.seedScope(sc.scope, sc.scope+"/g1")
		h.exec(`UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = $1`, sc.scope)
		h.exec(`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`, sc.scope, sc.scope+"/g1")
		h.addGeneration(sc.scope, sc.scope+"/g2", "pending")
		h.write(sc.scope, sc.scope+"/g2", keyedFinding("CVE-2026-6101", sc.pkg, 10))
	}
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	for _, scope := range []string{scopeA, scopeB} {
		h.exec(`UPDATE scope_generations SET status = 'active', activated_at = now() WHERE scope_id = $1 AND generation_id = $2`, scope, scope+"/g2")
		h.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, scope+"/g2")
	}

	budgetStore := shardStore
	budgetStore.ChunkMaxScopeRows = 1
	res0, err := budgetStore.ResweepWinnersKeyedShard(h.ctx, 0, supplywinners.SupplyChainImpactWinnersShardCount)
	if err != nil || res0.Skipped {
		t.Fatalf("shard 0 budgeted tick = %+v, %v", res0, err)
	}
	if res0.ScopePairsDeferred != 0 {
		t.Fatalf("shard 0 ScopePairsDeferred = %d, want 0 (0 supports rows on shard 0)", res0.ScopePairsDeferred)
	}
	resTarget, err := budgetStore.ResweepWinnersKeyedShard(h.ctx, targetShard, supplywinners.SupplyChainImpactWinnersShardCount)
	if err != nil || resTarget.Skipped {
		t.Fatalf("shard %d budgeted tick = %+v, %v", targetShard, resTarget, err)
	}
	if resTarget.ScopePairsDeferred != 1 {
		t.Fatalf("shard %d ScopePairsDeferred = %d, want 1", targetShard, resTarget.ScopePairsDeferred)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(h.ctx, &rm); err != nil {
		t.Fatalf("collect metrics after off-shard-0 deferral: %v", err)
	}
	var totalPairs, deferredPairs, shardDeferred int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				switch m.Name {
				case "eshu_dp_supply_chain_impact_winners_scope_pairs_total":
					totalPairs += dp.Value
					if outcome, ok := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionOutcome)); ok &&
						outcome.AsString() == telemetry.SupplyChainImpactWinnersScopePairDeferred {
						deferredPairs += dp.Value
					}
				case "eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total":
					shardDeferred += dp.Value
				}
			}
		}
	}
	if gotDelta := totalPairs - priorScopePairs; gotDelta != 2 {
		t.Fatalf("scope_pairs_total delta = %d, want 2 (shard 0 only; off-shard-0 must not inflate)", gotDelta)
	}
	if deferredPairs != 0 {
		t.Fatalf("scope_pairs_total{outcome=deferred} = %d, want 0 (shard 0 did not defer)", deferredPairs)
	}
	if shardDeferred != 1 {
		t.Fatalf("shard_scope_pairs_deferred_total = %d, want 1 (off-shard-0 deferral must be visible)", shardDeferred)
	}
	drainAllShards(t, h, shardStore)
}
