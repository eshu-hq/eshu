// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// requeueCoverageObserver is a QueueObserver that also reports requeue reason
// depths so RegisterObservableGauges wires the requeue gauges.
type requeueCoverageObserver struct{}

func (requeueCoverageObserver) QueueDepths(context.Context) (map[string]map[string]int64, error) {
	return map[string]map[string]int64{"reducer": {"pending": 3}}, nil
}

func (requeueCoverageObserver) QueueOldestAge(context.Context) (map[string]float64, error) {
	return map[string]float64{"reducer": 42}, nil
}

func (requeueCoverageObserver) RequeueReasonDepths(context.Context) (map[string]map[string]map[string]int64, error) {
	return map[string]map[string]map[string]int64{
		"reducer": {"pending": {"legacy_unclassified": 2}},
	}, nil
}

func (requeueCoverageObserver) RequeueReasonOldestAge(context.Context) (map[string]float64, error) {
	return map[string]float64{"legacy_unclassified": 7}, nil
}

// TestRecordFamilyHelpersRecordThroughRealMeter exercises the Record* helpers
// and observable-gauge registration whose incidental coverage came from the
// contract and logging statements that moved to the SDK in eshu-sdk#143 AC3.
// Every call goes through a real SDK meter; the collected metrics prove the
// helpers recorded instead of no-oping.
func TestRecordFamilyHelpersRecordThroughRealMeter(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")
	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if err := RegisterObservableGauges(inst, meter, requeueCoverageObserver{}, nil); err != nil {
		t.Fatalf("RegisterObservableGauges() error = %v, want nil", err)
	}
	if inst.RequeueReasonDepth == nil || inst.RequeueReasonOldestAge == nil {
		t.Fatal("requeue reason gauges not registered for a RequeueReasonObserver")
	}

	ctx := context.Background()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	inst.RecordTerraformStateCloudEdgeOutcome(ctx, "materialized", 2)
	inst.RecordKubernetesLiveObjectRows(ctx, "projected", 3)
	inst.RecordSupplyChainReadModelRows(ctx, "winners", "projected", 1)
	inst.RecordCurrentStateReadModelRows(ctx, "winners", "projected", 1)
	inst.RecordObservabilityAssetRows(ctx, "projected", 1)
	inst.RecordPagerDutyEntityRows(ctx, "projected", 1)
	inst.RecordIncidentsCurrentRows(ctx, "projected", 1)
	inst.RecordDNSRecordMaterializationRecordOutcome(ctx, "cloudflare", "materialized", 1)
	inst.RecordDNSRecordMaterializationEdgeOutcome(ctx, "cloudflare", "materialized", 1)
	inst.RecordCloudflareMatchedOrigin(ctx, "cloudflare", "exact", 1)
	inst.RecordCloudflareUnresolvedOriginTarget(ctx, "no_origin", 1)
	inst.RecordCloudflareOriginBypassFinding(ctx, "found", "direct_ip", 1)
	inst.RecordGHSAWindowAdvance(ctx, "reviewed", GHSAWindowOutcomeAdvanced)
	RecordReducerRequeue(ctx, inst, RequeueReason("legacy_unclassified"), 2)

	inst.RecordEcosystemDependencyGraph(ctx, EcosystemDependencyGraphScopePlatform, EcosystemDependencyGraphOutcomeOK, time.Millisecond)
	inst.RecordEcosystemDependencyGraph(ctx, "bogus-scope", "bogus-outcome", time.Millisecond)

	inst.RecordSupplyChainImpactSupportsRows(ctx, "upsert", "writer", 2)
	inst.RecordSupplyChainImpactSupportsRead(ctx, "reader", "ok")
	inst.RecordSupplyChainImpactSupportsDrainRawRows(ctx, "reader", 5)
	inst.RecordSupplyChainImpactSupportsDrainDuration(ctx, "reader", time.Millisecond)
	inst.RecordSupplyChainImpactStaleCopyRepairs(ctx, SupplyChainImpactStaleCopyTransitionRetractedToActive, 1)

	inst.RecordSupplyChainImpactWinnersWatermark(now)
	end := inst.BeginSupplyChainImpactWinnersResweep(SupplyChainImpactWinnersPathFull)
	end()
	inst.RecordSupplyChainImpactWinnersCommit(SupplyChainImpactWinnersPathFull, now)
	inst.RecordSupplyChainImpactWinnersContract(1, 1)
	inst.RecordSupplyChainImpactWinnersFullResweep(ctx, "seed")
	inst.RecordSupplyChainImpactWinnersStandDown(ctx)
	inst.RecordSupplyChainImpactWinnersDirtyLog(4, time.Second)
	inst.RecordSupplyChainImpactWinnersTickPhase(ctx, "capture", time.Millisecond)
	inst.RecordSupplyChainImpactWinnersCapture(ctx, "writer", 2)
	inst.RecordSupplyChainImpactWinnersStaging(3, time.Second, true)
	inst.RecordSupplyChainImpactWinnersStagingCollapsed(ctx, 2)
	inst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, 1)
	inst.RecordSupplyChainImpactWinnersSettleSkipped(ctx, SupplyChainImpactWinnersSettleSkipNotInChunk, 1)
	inst.RecordSupplyChainImpactWinnersSettleSkipped(ctx, "unknown_reason", 1)

	inst.RecordSupplyChainImpactWinnersFullSweepSkipped(ctx, SupplyChainImpactWinnersFullSweepSkipNoRunningSweep)
	inst.RecordSupplyChainImpactWinnersFullSweepAbort(ctx, "cause")
	inst.RecordSupplyChainImpactWinnersFullSweepHalving(ctx, "cause")
	inst.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, true, 2, 10)
	inst.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, false, 2, 10)
	inst.RecordSupplyChainImpactWinnersFullSweepBatch(ctx, time.Millisecond)
	inst.RecordSupplyChainImpactWinnersFullSweepLockWait(ctx, time.Millisecond, true)
	inst.RecordSupplyChainImpactWinnersFullSweepLockWait(ctx, time.Millisecond, false)
	inst.RecordSupplyChainImpactWinnersFullSweepStart(ctx, true)
	inst.RecordSupplyChainImpactWinnersFullSweepFinish(ctx)

	var nilInst *Instruments
	nilInst.RecordTerraformStateCloudEdgeOutcome(ctx, "materialized", 1)
	nilInst.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, true, 1, 1)
	RecordReducerRequeue(ctx, nil, RequeueReason("legacy_unclassified"), 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	metrics := 0
	for _, scope := range rm.ScopeMetrics {
		metrics += len(scope.Metrics)
	}
	if metrics < 20 {
		t.Fatalf("collected %d metrics, want the record helpers and gauges to produce at least 20", metrics)
	}
}

// TestClosedVocabularyHelpersPinTheirSets pins the closed-set helpers whose
// coverage also came from the moved contract statements.
func TestClosedVocabularyHelpersPinTheirSets(t *testing.T) {
	t.Parallel()

	if got := NormalizePreparseIdentityDropReason(PreparseDropFileReadFailed); got != PreparseDropFileReadFailed {
		t.Fatalf("NormalizePreparseIdentityDropReason(known) = %q, want it unchanged", got)
	}
	if got := NormalizePreparseIdentityDropReason("not_a_reason"); got != PreparseDropOther {
		t.Fatalf("NormalizePreparseIdentityDropReason(unknown) = %q, want %q", got, PreparseDropOther)
	}
	if reasons := PreparseIdentityDropReasons(); len(reasons) != 10 {
		t.Fatalf("PreparseIdentityDropReasons() = %d reasons, want 10", len(reasons))
	}
	if len(NVDBaselineOutcomes()) == 0 {
		t.Fatal("NVDBaselineOutcomes() is empty")
	}
	if len(NVDBaselineSeedRotationDirectionSet()) == 0 {
		t.Fatal("NVDBaselineSeedRotationDirectionSet() is empty")
	}
	if got := AttrTransition(SupplyChainImpactStaleCopyTransitionRetractedToActive); string(got.Key) != MetricDimensionTransition {
		t.Fatalf("AttrTransition key = %q, want %q", got.Key, MetricDimensionTransition)
	}
	if got := AttrFanOutReadSite(FanOutReadSiteRepository); string(got.Key) != MetricDimensionSite {
		t.Fatalf("AttrFanOutReadSite key = %q, want %q", got.Key, MetricDimensionSite)
	}
	if got := AttrFanOutReadKind(FanOutReadKindInFlightEarly); string(got.Key) != MetricDimensionKind {
		t.Fatalf("AttrFanOutReadKind key = %q, want %q", got.Key, MetricDimensionKind)
	}
}
