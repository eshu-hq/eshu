// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestClaimBatchFunnelReconcilesLive is the #10565 box-6 / #12919 live proof:
// ReducerQueue.SampleClaimBatchFunnel runs the read-only funnel census in one
// statement out-of-band from ClaimBatch, so candidates == representatives +
// sum(stage_drops) reconciles exactly within a single snapshot. Every expected
// value below is derived by hand from the gate-precompute seed (not from the
// implementation), at clockB (now+4h). Since #12918 the NornicDB
// projector-drain and semantic-cap gates are gone, so no representative is
// fenced by them:
//
//   - base rows: 22 (every seed row except the two projector-stage rows).
//     gate-blocked fails readiness (no committed phase) -> not_ready=1.
//   - reps_ranked: 21 readiness-ok rows; gate-older-pending loses its key
//     to the expired holder (claimed ranks first) -> not_representative=1.
//   - pre-fence representatives: 22-1-1 = 20. No live leases at clockB,
//     so the live-lease fence takes nothing -> representatives=20,
//     live_lease_fence=0.
//
// After the read-only snapshot, ClaimBatch(ctx, 1000) still admits all 20
// representatives (confirming SampleClaimBatchFunnel takes no locks and
// mutates nothing) without emitting additional funnel telemetry, and a second
// SampleClaimBatchFunnel while those 20 leases are live reconciles the
// live-lease-fenced residual (candidates=2, representatives=0, not_ready=1,
// live_lease_fence=1).
func TestClaimBatchFunnelReconcilesLive(t *testing.T) {
	// wantRepresentatives is the hand-derived pre-fence set above.
	wantRepresentatives := []string{
		"gate-ready",
		"gate-sem-00", "gate-sem-01", "gate-sem-02", "gate-sem-03",
		"gate-sem-tie-a", "gate-sem-tie-b", "gate-sem-live-00", "gate-sem-live-01",
		"gate-proj-fenced-00", "gate-proj-fenced-01",
		"gate-holder",
		"gate-lease-edge",
		"gate-plain-00", "gate-plain-01", "gate-plain-02", "gate-plain-03",
		"gate-visible-late",
		"gate-search-00", "gate-search-01",
	}

	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the batch-claim funnel proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC)
	seedGatePrecomputeFixture(t, ctx, db, now)

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("batch-claim-funnel-live-proof"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	clock := now.Add(4 * time.Hour)
	queue := ReducerQueue{
		database:               SQLDB{DB: db},
		LeaseOwner:             "batch-claim-funnel-live-proof",
		LeaseDuration:          time.Hour,
		Now:                    func() time.Time { return clock },
		Instruments:            instruments,
		FunnelTelemetryEnabled: true,
	}

	// 1. Pre-claim read-only async snapshot reconciles in a single statement.
	sample, err := queue.SampleClaimBatchFunnel(ctx)
	if err != nil {
		t.Fatalf("SampleClaimBatchFunnel (pre-claim): %v", err)
	}
	wantSample := ClaimBatchFunnelSample{
		Candidates:        22,
		NotReady:          1,
		NotRepresentative: 1,
		ProjectorDrain:    0,
		SemanticCap:       0,
		LiveLeaseFence:    0,
		Representatives:   20,
	}
	if sample != wantSample {
		t.Fatalf("pre-claim sample = %+v, want %+v", sample, wantSample)
	}
	stageDrops := sample.NotReady + sample.NotRepresentative + sample.ProjectorDrain + sample.SemanticCap + sample.LiveLeaseFence
	if sample.Representatives+stageDrops != sample.Candidates {
		t.Fatalf("pre-claim sample does not reconcile: representatives %d + stageDrops %d != candidates %d",
			sample.Representatives, stageDrops, sample.Candidates)
	}

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	candidates, candCount, ok := funnelHistogramSumAndCount(collected, "reducer_batch_claim_candidates")
	if !ok || candidates != 22 || candCount != 1 {
		t.Fatalf("candidates histogram = (sum=%d count=%d ok=%v), want (22, 1, true)", candidates, candCount, ok)
	}
	representatives, repCount, ok := funnelHistogramSumAndCount(collected, "reducer_batch_claim_representatives")
	if !ok || representatives != 20 || repCount != 1 {
		t.Fatalf("representatives histogram = (sum=%d count=%d ok=%v), want (20, 1, true)", representatives, repCount, ok)
	}
	wantDrops := map[string]int64{
		telemetry.BatchClaimDropNotReady:          1,
		telemetry.BatchClaimDropNotRepresentative: 1,
	}
	drops := collectLiveFunnelDrops(t, collected)
	assertLiveFunnelDrops(t, drops, wantDrops, candidates, representatives)

	// 2. ClaimBatch admits all 20 representatives and emits zero funnel telemetry.
	intents, err := queue.ClaimBatch(ctx, 1000)
	if err != nil {
		t.Fatalf("ClaimBatch: %v", err)
	}
	if len(intents) != len(wantRepresentatives) {
		t.Fatalf("ClaimBatch admitted %d intents, want %d", len(intents), len(wantRepresentatives))
	}
	admitted := map[string]bool{}
	for _, intent := range intents {
		admitted[intent.IntentID] = true
	}
	for _, id := range wantRepresentatives {
		if !admitted[id] {
			t.Errorf("ClaimBatch did not admit representative %s", id)
		}
	}
	if admitted["gate-older-pending"] {
		t.Error("ClaimBatch admitted gate-older-pending, the shadowed sibling of the holder-key")
	}
	var afterClaim metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &afterClaim); err != nil {
		t.Fatalf("Collect after ClaimBatch: %v", err)
	}
	if sum, count, ok := funnelHistogramSumAndCount(afterClaim, "reducer_batch_claim_candidates"); !ok || sum != 22 || count != 1 {
		t.Fatalf("ClaimBatch emitted funnel telemetry: candidates=(sum=%d count=%d ok=%v), want unchanged (22, 1, true)", sum, count, ok)
	}
	if sum, count, ok := funnelHistogramSumAndCount(afterClaim, "reducer_batch_claim_representatives"); !ok || sum != 20 || count != 1 {
		t.Fatalf("ClaimBatch emitted funnel telemetry: representatives=(sum=%d count=%d ok=%v), want unchanged (20, 1, true)", sum, count, ok)
	}

	// 3. Second snapshot while the 20 leases are live proves live_lease_fence=1.
	postSample, err := queue.SampleClaimBatchFunnel(ctx)
	if err != nil {
		t.Fatalf("SampleClaimBatchFunnel (post-claim): %v", err)
	}
	wantPost := ClaimBatchFunnelSample{
		Candidates:        2,
		NotReady:          1,
		NotRepresentative: 0,
		ProjectorDrain:    0,
		SemanticCap:       0,
		LiveLeaseFence:    1,
		Representatives:   0,
	}
	if postSample != wantPost {
		t.Fatalf("post-claim sample = %+v, want %+v", postSample, wantPost)
	}
	t.Logf("funnel reconciles live: pre=%+v post=%+v admitted=%d", sample, postSample, len(intents))
}

// funnelHistogramSumAndCount reads one batch-claim funnel histogram's sum and sample count.
func funnelHistogramSumAndCount(collected metricdata.ResourceMetrics, suffix string) (int64, uint64, bool) {
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			histogram, ok := metric.Data.(metricdata.Histogram[int64])
			if !ok || !strings.HasSuffix(metric.Name, suffix) {
				continue
			}
			if len(histogram.DataPoints) != 1 {
				return 0, 0, false
			}
			return int64(histogram.DataPoints[0].Sum), histogram.DataPoints[0].Count, true
		}
	}
	return 0, 0, false
}

func collectLiveFunnelDrops(t *testing.T, collected metricdata.ResourceMetrics) map[string]int64 {
	t.Helper()
	drops := map[string]int64{}
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok || !strings.HasSuffix(metric.Name, "reducer_batch_claim_drops_total") {
				continue
			}
			for _, point := range sum.DataPoints {
				value, ok := point.Attributes.Value("reason")
				if !ok {
					t.Fatalf("drops point without a reason attribute: %+v", point.Attributes)
				}
				drops[value.AsString()] = int64(point.Value)
			}
		}
	}
	return drops
}

func assertLiveFunnelDrops(t *testing.T, drops, wantDrops map[string]int64, candidates, representatives int64) {
	t.Helper()
	if len(drops) != len(wantDrops) {
		t.Fatalf("drop reasons = %v, want exactly %v", drops, wantDrops)
	}
	var accounted int64
	for reason, want := range wantDrops {
		got, ok := drops[reason]
		if !ok {
			t.Fatalf("drop reason %q missing from %v", reason, drops)
		}
		if got != want {
			t.Fatalf("drop reason %q = %d, want %d", reason, got, want)
		}
		accounted += got
	}
	if representatives+accounted != candidates {
		t.Fatalf("funnel does not reconcile: representatives %d + drops %v = %d, want candidates %d",
			representatives, drops, representatives+accounted, candidates)
	}
}
