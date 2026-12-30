// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated test coverage for the supply chain domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_advisory_group_projection_test.go (issue #13610). ---

// advisoryGroupSample is one collected data point reduced to the label set
// and value the operator reads: the instrument name, its attributes, and the
// summed value (counter value, or histogram sum).
type advisoryGroupSample struct {
	name  string
	attrs attribute.Set
	value float64
}

func collectAdvisoryGroupSamples(t *testing.T, reader *sdkmetric.ManualReader) []advisoryGroupSample {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var out []advisoryGroupSample
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range data.DataPoints {
					out = append(out, advisoryGroupSample{m.Name, p.Attributes, float64(p.Value)})
				}
			case metricdata.Histogram[float64]:
				for _, p := range data.DataPoints {
					out = append(out, advisoryGroupSample{m.Name, p.Attributes, p.Sum})
				}
			}
		}
	}
	return out
}

func advisoryGroupSampleValue(samples []advisoryGroupSample, name string, want ...attribute.KeyValue) (float64, bool) {
	wantSet := attribute.NewSet(want...)
	for _, s := range samples {
		if s.name == name && s.attrs.Equals(&wantSet) {
			return s.value, true
		}
	}
	return 0, false
}

// TestRecordAdvisoryGroupWatermarkMarkerLoss pins the #11089 counter: each
// closed reason lands as its own sample labelled with the domain, the prior
// failure class, and that reason, and repeated verdicts accumulate.
func TestRecordAdvisoryGroupWatermarkMarkerLoss(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	const name = "eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total"

	inst.RecordAdvisoryGroupWatermarkMarkerLoss(ctx, "advisory_group_projection", "wait_not_ready", AdvisoryGroupWatermarkMarkerLossMissing)
	inst.RecordAdvisoryGroupWatermarkMarkerLoss(ctx, "advisory_group_projection", "wait_not_ready", AdvisoryGroupWatermarkMarkerLossMissing)
	inst.RecordAdvisoryGroupWatermarkMarkerLoss(ctx, "advisory_group_projection", "wait_not_ready", AdvisoryGroupWatermarkMarkerLossUnparsable)
	inst.RecordAdvisoryGroupWatermarkMarkerLoss(ctx, "advisory_group_projection", "wait_stale", AdvisoryGroupWatermarkMarkerLossFutureDated)

	samples := collectAdvisoryGroupSamples(t, reader)
	for _, tc := range []struct {
		class, reason string
		want          float64
	}{
		{"wait_not_ready", AdvisoryGroupWatermarkMarkerLossMissing, 2},
		{"wait_not_ready", AdvisoryGroupWatermarkMarkerLossUnparsable, 1},
		{"wait_stale", AdvisoryGroupWatermarkMarkerLossFutureDated, 1},
	} {
		got, ok := advisoryGroupSampleValue(samples, name,
			AttrDomain("advisory_group_projection"), AttrFailureClass(tc.class), AttrReason(tc.reason))
		if !ok || got != tc.want {
			t.Fatalf("%s{class=%s,reason=%s} = %v (found=%v), want %v", name, tc.class, tc.reason, got, ok, tc.want)
		}
	}
	if _, ok := advisoryGroupSampleValue(samples, name,
		AttrDomain("advisory_group_projection"), AttrFailureClass("wait_stale"), AttrReason(AdvisoryGroupWatermarkMarkerLossMissing)); ok {
		t.Fatal("a class/reason pair that never fired must not appear")
	}
}

// TestAdvisoryGroupRecordHelpersTolerateMissingInstruments pins the sibling
// contract: a nil receiver or an Instruments with no counters registered
// records nothing and never panics.
func TestAdvisoryGroupRecordHelpersTolerateMissingInstruments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, inst := range map[string]*Instruments{"nil": nil, "unregistered": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst.RecordAdvisoryGroupWatermarkMarkerLoss(ctx, "d", "c", AdvisoryGroupWatermarkMarkerLossMissing)
			inst.RecordAdvisoryGroupWatermarkSweepHold(ctx, "d", AdvisoryGroupWatermarkSweepHoldActive)
			inst.RecordAdvisoryGroupReconciled(ctx, "d", AdvisoryGroupProjectionOutcomeProjected, 1, 1, 1)
			inst.RecordAdvisoryGroupMemberUnionOversized(ctx, "d")
			inst.RecordAdvisoryGroupEnqueueFailure(ctx, "d")
			inst.RecordAdvisoryGroupReconcileDuration(ctx, "d", 1)
			inst.RecordAdvisoryGroupLag(ctx, "d", 1)
			inst.RecordAdvisoryGroupWatermarkWait(ctx, "d", "c", "1", "nvd", 1, 1, 1, 1)
		})
	}
}

// TestAdvisoryGroupRecordHelpersRecordLabelledSamples drives every
// advisory-group Record helper through a real meter and asserts the label
// set and value each one writes, including the drop of negative (clock
// skew) wait and lag samples.
func TestAdvisoryGroupRecordHelpersRecordLabelledSamples(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	const domain = "advisory_group_projection"
	pre := "eshu_dp_advisory_group_projection_"

	inst.RecordAdvisoryGroupReconciled(ctx, domain, AdvisoryGroupProjectionOutcomeProjected, 3, 2, 1)
	inst.RecordAdvisoryGroupReconciled(ctx, domain, AdvisoryGroupProjectionOutcomeFailed, 0, 0, 0)
	inst.RecordAdvisoryGroupMemberUnionOversized(ctx, domain)
	inst.RecordAdvisoryGroupEnqueueFailure(ctx, "supply_chain_impact")
	inst.RecordAdvisoryGroupReconcileDuration(ctx, domain, 0.25)
	inst.RecordAdvisoryGroupLag(ctx, domain, 12)
	inst.RecordAdvisoryGroupLag(ctx, domain, -1) // clock skew: dropped
	inst.RecordAdvisoryGroupWatermarkWait(ctx, domain, "wait_not_ready", "1", "nvd", 2640, 0, 6300, 3600)
	inst.RecordAdvisoryGroupWatermarkWait(ctx, domain, "wait_stale", "2", "ghsa", -1, -1, -1, -1) // skewed signals dropped, verdict counted
	inst.RecordAdvisoryGroupWatermarkSweepHold(ctx, domain, AdvisoryGroupWatermarkSweepHoldActive)
	inst.RecordAdvisoryGroupWatermarkSweepHold(ctx, domain, AdvisoryGroupWatermarkSweepHoldActive)
	inst.RecordAdvisoryGroupWatermarkSweepHold(ctx, domain, AdvisoryGroupWatermarkSweepHoldStalled)
	inst.RecordAdvisoryGroupWatermarkSweepHold(ctx, domain, AdvisoryGroupWatermarkSweepHoldPostSweepDrain)

	samples := collectAdvisoryGroupSamples(t, reader)
	dom := AttrDomain(domain)
	for _, tc := range []struct {
		name  string
		attrs []attribute.KeyValue
		want  float64
	}{
		{pre + "groups_total", []attribute.KeyValue{dom, AttrOutcome(AdvisoryGroupProjectionOutcomeProjected)}, 1},
		{pre + "groups_total", []attribute.KeyValue{dom, AttrOutcome(AdvisoryGroupProjectionOutcomeFailed)}, 1},
		{pre + "edges_upserted_total", []attribute.KeyValue{dom}, 3},
		{pre + "edges_retracted_total", []attribute.KeyValue{dom}, 2},
		{pre + "nodes_deleted_total", []attribute.KeyValue{dom}, 1},
		{pre + "member_union_oversized_total", []attribute.KeyValue{dom}, 1},
		{pre + "enqueue_failures_total", []attribute.KeyValue{AttrDomain("supply_chain_impact")}, 1},
		{pre + "reconcile_duration_seconds", []attribute.KeyValue{dom}, 0.25},
		{pre + "lag_seconds", []attribute.KeyValue{dom}, 12},
		{pre + "first_claim_lag_seconds", []attribute.KeyValue{dom}, 2640},
		{pre + "post_claim_deferral_seconds", []attribute.KeyValue{dom}, 0},
		{pre + "watermark_age_seconds", []attribute.KeyValue{dom}, 6300},
		{pre + "watermark_gap_seconds", []attribute.KeyValue{dom}, 3600},
		{pre + "watermark_waits_total", []attribute.KeyValue{dom, AttrFailureClass("wait_not_ready"), AttrAttempt("1"), AttrOrigin("nvd")}, 1},
		{pre + "watermark_waits_total", []attribute.KeyValue{dom, AttrFailureClass("wait_stale"), AttrAttempt("2"), AttrOrigin("ghsa")}, 1},
		{pre + "watermark_sweep_holds_total", []attribute.KeyValue{dom, AttrHoldState(AdvisoryGroupWatermarkSweepHoldActive)}, 2},
		{pre + "watermark_sweep_holds_total", []attribute.KeyValue{dom, AttrHoldState(AdvisoryGroupWatermarkSweepHoldStalled)}, 1},
		{pre + "watermark_sweep_holds_total", []attribute.KeyValue{dom, AttrHoldState(AdvisoryGroupWatermarkSweepHoldPostSweepDrain)}, 1},
	} {
		got, ok := advisoryGroupSampleValue(samples, tc.name, tc.attrs...)
		if !ok || got != tc.want {
			t.Errorf("%s%v = %v (found=%v), want %v", tc.name, tc.attrs, got, ok, tc.want)
		}
	}
}

// --- Consolidated from instruments_source_state_test.go (issue #13610). ---

// TestVulnerabilitySourceStateInstrumentNamesMatchContract pins the literal
// metric names (kept literal for the telemetry-coverage verifier) to the
// contract constants operators and docs use (#9420).
func TestVulnerabilitySourceStateInstrumentNamesMatchContract(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerVulnerabilitySourceStateInstruments(meter, inst); err != nil {
		t.Fatalf("registerVulnerabilitySourceStateInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.VulnerabilitySourceStateStaleWritesSkipped.Add(ctx, 1)
	inst.VulnerabilitySourceStateWriteFailures.Add(ctx, 1)
	inst.VulnerabilitySourceStateLastSuccessClamped.Add(ctx, 1)
	inst.VulnerabilitySourceStateRefusedCommits.Add(ctx, 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]bool{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			got[m.Name] = true
		}
	}
	for _, name := range []string{
		contract.MetricVulnerabilitySourceStateStaleWritesSkipped,
		contract.MetricVulnerabilitySourceStateWriteFailures,
		contract.MetricVulnerabilitySourceStateLastSuccessClamped,
		contract.MetricVulnerabilitySourceStateRefusedCommits,
	} {
		if !got[name] {
			t.Fatalf("metric %q not registered; got %v", name, got)
		}
	}
}

// --- Consolidated from instruments_supply_chain_graph_test.go (issue #13610). ---

// TestSupplyChainGraphWritesContract pins the closed outcome set of
// eshu_dp_supply_chain_graph_writes_total (#12258), that NewInstruments
// registers it, and that a record lands with its family and outcome labels.
func TestSupplyChainGraphWritesContract(t *testing.T) {
	t.Parallel()
	if got, want := []string{
		SupplyChainGraphOutcomeEdgesDesired, SupplyChainGraphOutcomeAmbiguousSkipped,
		SupplyChainGraphOutcomeUndecodableSkipped, SupplyChainGraphOutcomeUnresolvedSkipped, SupplyChainGraphOutcomeNodesCreated,
		SupplyChainGraphOutcomeNodesDeleted, SupplyChainGraphOutcomeEdgesCreated,
		SupplyChainGraphOutcomeEdgesDeleted, SupplyChainGraphOutcomeFenceRejected, SupplyChainGraphOutcomeFailed,
	}, []string{
		"edges_desired", "ambiguous_skipped", "undecodable_skipped", "unresolved_skipped",
		"nodes_created", "nodes_deleted", "edges_created", "edges_deleted", "fence_rejected", "failed",
	}; !slices.Equal(got, want) {
		t.Fatalf("outcomes = %v, want the closed set %v", got, want)
	}

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.SupplyChainGraphWrites == nil {
		t.Fatal("SupplyChainGraphWrites counter not registered")
	}
	instruments.RecordSupplyChainGraphWrites(context.Background(), "cicd_graph", SupplyChainGraphOutcomeEdgesCreated, 3)
	instruments.RecordSupplyChainGraphWrites(context.Background(), "cicd_graph", SupplyChainGraphOutcomeEdgesDeleted, 0)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_graph_writes_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				family, _ := point.Attributes.Value(MetricDimensionOwnershipFamily)
				outcome, _ := point.Attributes.Value(MetricDimensionOutcome)
				if family.AsString() != "cicd_graph" || outcome.AsString() != SupplyChainGraphOutcomeEdgesCreated {
					t.Fatalf("unexpected point labels family=%q outcome=%q", family.AsString(), outcome.AsString())
				}
				total += point.Value
			}
		}
	}
	if total != 3 {
		t.Fatalf("recorded total = %d, want 3 (a zero count must not record)", total)
	}
}

// TestGraphBridgeWritesContract pins that NewInstruments registers the
// #12263 graph bridge counter and that a record lands with its family and
// outcome labels.
func TestGraphBridgeWritesContract(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.GraphBridgeWrites == nil {
		t.Fatal("GraphBridgeWrites counter not registered")
	}
	if got, want := []string{GraphBridgeOutcomeExact, GraphBridgeOutcomeDerived, GraphBridgeOutcomeUnlinked}, []string{"exact", "derived", "unlinked"}; !slices.Equal(got, want) {
		t.Fatalf("bridge outcomes = %v, want %v", got, want)
	}
	instruments.RecordGraphBridgeWrites(context.Background(), "work_item_graph", SupplyChainGraphOutcomeAmbiguousSkipped, 2)
	instruments.RecordGraphBridgeWrites(context.Background(), "work_item_graph", SupplyChainGraphOutcomeFailed, 0)
	instruments.RecordGraphBridgeWrites(context.Background(), "incident_security_finding", GraphBridgeOutcomeExact, 3)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	gotByKey := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_graph_bridge_writes_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				family, _ := point.Attributes.Value(MetricDimensionOwnershipFamily)
				outcome, _ := point.Attributes.Value(MetricDimensionOutcome)
				gotByKey[family.AsString()+"|"+outcome.AsString()] += point.Value
			}
		}
	}
	if gotByKey["work_item_graph|"+SupplyChainGraphOutcomeAmbiguousSkipped] != 2 ||
		gotByKey["incident_security_finding|"+GraphBridgeOutcomeExact] != 3 ||
		len(gotByKey) != 2 {
		t.Fatalf("recorded bridge counts = %v, want only work_item_graph=2 and incident_security_finding/exact=3", gotByKey)
	}
}

// --- Consolidated from instruments_supply_chain_impact_asset_dirty_triggers_test.go (issue #13610). ---

func TestSupplyChainImpactAssetDirtyTriggerInstruments(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")

	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	ctx := context.Background()
	inst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeInserted, 2)
	inst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced, 5)
	inst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted, 1)
	inst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued, 3)
	inst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost, 2)
	inst.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, 42)
	inst.RecordSupplyChainImpactCatalogIndexSyncDuration(ctx, SupplyChainImpactCatalogIndexTargetVulnCatalog, 15*time.Millisecond)
	inst.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, SupplyChainImpactCatalogIndexTargetAssetKeys, SupplyChainImpactCatalogIndexSyncOutcomeWritten, 12)
	inst.RecordSupplyChainImpactAssetInvalidationTargets(ctx, SupplyChainImpactAssetInvalidationSourcePackageIndex, 4)
	inst.RecordSupplyChainImpactEvaluationMode(ctx, SupplyChainImpactEvalModeAssetOwned)
	inst.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, true)

	// Nil receiver must be a safe no-op.
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeInserted, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, 1)
	nilInst.RecordSupplyChainImpactCatalogIndexSyncDuration(ctx, SupplyChainImpactCatalogIndexTargetVulnCatalog, time.Second)
	nilInst.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, SupplyChainImpactCatalogIndexTargetVulnCatalog, SupplyChainImpactCatalogIndexSyncOutcomeWritten, 1)
	nilInst.RecordSupplyChainImpactAssetInvalidationTargets(ctx, SupplyChainImpactAssetInvalidationSourceTotal, 1)
	nilInst.RecordSupplyChainImpactEvaluationMode(ctx, SupplyChainImpactEvalModeLegacy)
	nilInst.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, false)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	found := map[string]bool{}
	completedOutcomes := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			found[m.Name] = true
			if m.Name == "eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total" {
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
					for _, dp := range sum.DataPoints {
						if v, ok := dp.Attributes.Value("outcome"); ok {
							completedOutcomes[v.AsString()] = dp.Value
						}
					}
				}
			}
		}
	}
	for _, want := range []string{
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth",
		"eshu_dp_supply_chain_impact_catalog_index_sync_duration_seconds",
		"eshu_dp_supply_chain_impact_catalog_index_sync_rows_total",
		"eshu_dp_supply_chain_impact_asset_invalidation_targets_total",
		"eshu_dp_supply_chain_impact_evaluation_mode_total",
		"eshu_dp_supply_chain_impact_asset_index_backfill_complete",
	} {
		if !found[want] {
			t.Errorf("metric %q not collected; got %v", want, found)
		}
	}
	for outcome, want := range map[string]int64{
		SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted: 1,
		SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued:  3,
		SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost: 2,
	} {
		if completedOutcomes[outcome] != want {
			t.Errorf("completed_total{outcome=%q} = %d, want %d", outcome, completedOutcomes[outcome], want)
		}
	}
}

// --- Consolidated from instruments_supply_chain_impact_pass_outcome_test.go (issue #13610). ---

// TestSupplyChainImpactPassOutcomeLabelSetsAreClosed pins the #10972 label
// value sets: each is a small closed enum, with no duplicate and no empty
// member, so the counter's series count is bounded by their product.
func TestSupplyChainImpactPassOutcomeLabelSetsAreClosed(t *testing.T) {
	t.Parallel()

	causes := SupplyChainImpactRependCauses()
	wantCauses := []string{"first", "retry", "drain", "fanout_rerun", "other_repend", "unknown"}
	if !slices.Equal(causes, wantCauses) {
		t.Fatalf("SupplyChainImpactRependCauses() = %v, want %v", causes, wantCauses)
	}
	changes := SupplyChainImpactPassChanges()
	if want := []string{"changed", "unchanged"}; !slices.Equal(changes, want) {
		t.Fatalf("SupplyChainImpactPassChanges() = %v, want %v", changes, want)
	}
	classes := SupplyChainImpactChangeClasses()
	if want := []string{"none", "unknown"}; !slices.Equal(classes, want) {
		t.Fatalf("SupplyChainImpactChangeClasses() = %v, want %v", classes, want)
	}
	reasons := SupplyChainImpactPassReasons()
	wantReasons := []string{"scoped", "no_stamp", "sentinel", "no_seed", "out_of_stamp", "engaged_protection"}
	if !slices.Equal(reasons, wantReasons) {
		t.Fatalf("SupplyChainImpactPassReasons() = %v, want %v", reasons, wantReasons)
	}
	for name, set := range map[string][]string{"cause": causes, "changed": changes, "class": classes, "reason": reasons} {
		seen := map[string]struct{}{}
		for _, value := range set {
			if value == "" {
				t.Fatalf("%s set has an empty member", name)
			}
			if _, dup := seen[value]; dup {
				t.Fatalf("%s set repeats %q", name, value)
			}
			seen[value] = struct{}{}
		}
	}
}

// TestSupplyChainImpactPassOutcomeInstrumentExportsBoundedLabels records
// through the registered instrument and reads it back: one monotonic int64
// sum whose only label keys are domain, mode, pass_reason, repend_cause,
// changed and change_class. No scope, generation, intent or CVE id is a label.
func TestSupplyChainImpactPassOutcomeInstrumentExportsBoundedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("pass-outcome-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SupplyChainImpactPassOutcomeTotal == nil {
		t.Fatal("SupplyChainImpactPassOutcomeTotal is not registered")
	}
	ctx := context.Background()
	inst.SupplyChainImpactPassOutcomeTotal.Add(ctx, 1, metric.WithAttributes(
		AttrDomain("supply_chain_impact"),
		AttrSupplyChainImpactPassMode("full"),
		AttrSupplyChainImpactPassReason(SupplyChainImpactPassReasonNoSeed),
		AttrSupplyChainImpactRependCause(SupplyChainImpactRependCauseFanOutRerun),
		AttrSupplyChainImpactPassChanged(SupplyChainImpactPassUnchanged),
		AttrSupplyChainImpactChangeClass(SupplyChainImpactChangeClassNone),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var found *metricdata.Metrics
	for _, scope := range rm.ScopeMetrics {
		for i := range scope.Metrics {
			if scope.Metrics[i].Name == "eshu_dp_supply_chain_impact_pass_outcome_total" {
				found = &scope.Metrics[i]
			}
		}
	}
	if found == nil {
		t.Fatal("eshu_dp_supply_chain_impact_pass_outcome_total not exported")
	}
	sum, ok := found.Data.(metricdata.Sum[int64])
	if !ok || !sum.IsMonotonic || len(sum.DataPoints) != 1 {
		t.Fatalf("data = %#v, want one monotonic int64 sum point", found.Data)
	}
	var keys []string
	for _, kv := range sum.DataPoints[0].Attributes.ToSlice() {
		keys = append(keys, string(kv.Key))
	}
	sort.Strings(keys)
	want := []string{"change_class", "changed", "domain", "mode", "pass_reason", "repend_cause"}
	if !slices.Equal(keys, want) {
		t.Fatalf("label keys = %v, want %v", keys, want)
	}
}

// TestSupplyChainImpactFanOutSiteDurationIsBounded pins the #10972 fan-out
// site histogram: a closed site set, seconds buckets, and only the domain and
// fanout_site label keys, so no scope, holder or CVE id reaches a label.
func TestSupplyChainImpactFanOutSiteDurationIsBounded(t *testing.T) {
	t.Parallel()

	if want := []string{"in_flight_early", "inflight_read", "holder_reads", "holder_prefilter", "reopen_loop", "state_update"}; !slices.Equal(SupplyChainImpactFanOutSites(), want) {
		t.Fatalf("SupplyChainImpactFanOutSites() = %v, want %v", SupplyChainImpactFanOutSites(), want)
	}
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("fanout-site-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SupplyChainImpactFanOutSiteDuration == nil {
		t.Fatal("SupplyChainImpactFanOutSiteDuration is not registered")
	}
	ctx := context.Background()
	inst.SupplyChainImpactFanOutSiteDuration.Record(ctx, 0.25, metric.WithAttributes(
		AttrDomain("supply_chain_impact"),
		AttrSupplyChainImpactFanOutSite(SupplyChainImpactFanOutSiteInFlightRead),
	))
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var found *metricdata.Metrics
	for _, scope := range rm.ScopeMetrics {
		for i := range scope.Metrics {
			if scope.Metrics[i].Name == "eshu_dp_supply_chain_impact_fanout_site_duration_seconds" {
				found = &scope.Metrics[i]
			}
		}
	}
	if found == nil {
		t.Fatal("eshu_dp_supply_chain_impact_fanout_site_duration_seconds not exported")
	}
	hist, ok := found.Data.(metricdata.Histogram[float64])
	if !ok || len(hist.DataPoints) != 1 {
		t.Fatalf("data = %#v, want one float64 histogram point", found.Data)
	}
	var keys []string
	for _, kv := range hist.DataPoints[0].Attributes.ToSlice() {
		keys = append(keys, string(kv.Key))
	}
	sort.Strings(keys)
	if want := []string{"domain", "fanout_site"}; !slices.Equal(keys, want) {
		t.Fatalf("label keys = %v, want %v", keys, want)
	}
	if len(hist.DataPoints[0].Bounds) < 8 {
		t.Fatalf("bounds = %v, want explicit second-scale buckets", hist.DataPoints[0].Bounds)
	}
}

// --- Consolidated from instruments_supply_chain_impact_statements_test.go (issue #13610). ---

// TestWriteTxStatementTimingsRecordWithClosedLabels proves the #11430
// per-statement histogram: one observation per entry under exactly the
// statement and outcome labels, the closed 14-statement set with the exact
// spellings, buckets from sub-millisecond grants to the 300 s ceiling, and a
// safe no-op on a nil receiver, an empty Instruments, or an Instruments that
// did not register the instrument.
func TestWriteTxStatementTimingsRecordWithClosedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register supports: %v", err)
	}
	if err := registerSupplyChainImpactWriteTxStatementInstruments(meter, inst); err != nil {
		t.Fatalf("register statements: %v", err)
	}
	if inst.SupplyChainImpactWriteTxStatementDuration == nil {
		t.Fatal("SupplyChainImpactWriteTxStatementDuration is not registered")
	}

	ctx := context.Background()
	committed := make([]SupplyChainImpactWriteTxStatementTiming, 0, len(SupplyChainImpactWriteTxStatementLabels()))
	for _, statement := range SupplyChainImpactWriteTxStatementLabels() {
		committed = append(committed, SupplyChainImpactWriteTxStatementTiming{Statement: statement, Seconds: 0.012})
	}
	inst.RecordSupplyChainImpactWriteTxStatements(ctx, "committed", committed)
	inst.RecordSupplyChainImpactWriteTxStatements(ctx, "rolled_back", []SupplyChainImpactWriteTxStatementTiming{
		{Statement: SupplyChainImpactWriteTxStatementConflictLock, Seconds: 0.001},
		{Statement: SupplyChainImpactWriteTxStatementCommit, Seconds: 0},
	})
	inst.RecordSupplyChainImpactWriteTxStatements(ctx, "committed", nil)

	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactWriteTxStatements(ctx, "committed", committed)
	(&Instruments{}).RecordSupplyChainImpactWriteTxStatements(ctx, "committed", committed)
	(&Instruments{SupplyChainImpactWriteTxDuration: inst.SupplyChainImpactWriteTxDuration}).
		RecordSupplyChainImpactWriteTxStatements(ctx, "committed", committed)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	byStatement := map[string]map[string]uint64{}
	var buckets []float64
	found := false
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if point.Attributes.Len() != 2 {
					t.Fatalf("statement point has %d attributes, want exactly statement and outcome", point.Attributes.Len())
				}
				statement, ok := point.Attributes.Value(MetricDimensionStatement)
				if !ok {
					t.Fatalf("statement point lacks the %q label", MetricDimensionStatement)
				}
				outcome, ok := point.Attributes.Value(MetricDimensionOutcome)
				if !ok {
					t.Fatalf("statement point lacks the %q label", MetricDimensionOutcome)
				}
				if byStatement[statement.AsString()] == nil {
					byStatement[statement.AsString()] = map[string]uint64{}
				}
				byStatement[statement.AsString()][outcome.AsString()] += point.Count
				buckets = point.Bounds
			}
		}
	}
	if !found {
		t.Fatal("statement histogram has no points")
	}
	if got := len(byStatement); got != len(SupplyChainImpactWriteTxStatementLabels()) {
		t.Fatalf("statement series = %d, want %d (%v)", got, len(SupplyChainImpactWriteTxStatementLabels()), byStatement)
	}
	for _, statement := range SupplyChainImpactWriteTxStatementLabels() {
		byOutcome, ok := byStatement[statement]
		if !ok {
			t.Fatalf("no series for %q", statement)
		}
		if byOutcome["committed"] != 1 {
			t.Fatalf("statement %q committed count = %v, want 1", statement, byOutcome)
		}
	}
	if byStatement[SupplyChainImpactWriteTxStatementConflictLock]["rolled_back"] != 1 ||
		byStatement[SupplyChainImpactWriteTxStatementCommit]["rolled_back"] != 1 {
		t.Fatalf("rolled_back series = %v, want one rolled_back observation for conflict_lock and commit", byStatement)
	}
	if len(buckets) == 0 || buckets[0] > 0.001 {
		t.Fatalf("statement buckets %v do not reach sub-millisecond grants", buckets)
	}
	if buckets[len(buckets)-1] < 300 {
		t.Fatalf("statement buckets %v do not reach the 300 s ceiling", buckets)
	}
	if !slices.Equal(SupplyChainImpactWriteTxStatementLabels(), []string{
		"conflict_lock", "suppression_diff", "affected_product_diff", "admission", "stored_read",
		"fact_insert", "supports_upsert", "winners_capture", "retract",
		"supports_delete", "recovery_read", "pass_state", "go_evidence_close",
		"commit",
	}) {
		t.Fatalf("statement labels = %q, want the closed 14-statement set", SupplyChainImpactWriteTxStatementLabels())
	}
	if MetricDimensionStatement != "statement" {
		t.Fatalf("MetricDimensionStatement = %q, want %q", MetricDimensionStatement, "statement")
	}
	if AttrStatement("commit").Value.AsString() != "commit" || string(AttrStatement("commit").Key) != MetricDimensionStatement {
		t.Fatal("AttrStatement does not carry the statement dimension")
	}

	// The nil and unregistered calls above must record nothing: the only
	// points are the registered committed and rolled-back ones.
	var total uint64
	for _, byOutcome := range byStatement {
		for _, count := range byOutcome {
			total += count
		}
	}
	if total != uint64(len(SupplyChainImpactWriteTxStatementLabels())+2) {
		t.Fatalf("statement observations = %d, want %d (nil and unregistered calls record nothing)", total, len(SupplyChainImpactWriteTxStatementLabels())+2)
	}
}

// --- Consolidated from instruments_supply_chain_impact_supports_test.go (issue #13610). ---

// TestRecordSupplyChainImpactFactWriteRejected proves the rejected-write
// counter counts one per call with no label (no scope, generation or fact id
// can reach it) and is safe on a nil receiver and on a bare Instruments.
func TestRecordSupplyChainImpactFactWriteRejected(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactFactWriteRejected(ctx)
	inst.RecordSupplyChainImpactFactWriteRejected(ctx)

	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactFactWriteRejected(ctx)
	(&Instruments{}).RecordSupplyChainImpactFactWriteRejected(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	var attributes int
	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_fact_write_rejected_total" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
				attributes += point.Attributes.Len()
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_supply_chain_impact_fact_write_rejected_total is not registered")
	}
	if total != 2 || attributes != 0 {
		t.Fatalf("rejected counter = %d with %d attributes, want 2 with none", total, attributes)
	}
}

// TestRecordSupplyChainImpactStoredKeyMissing proves the stored-key-missing
// counter adds the rows it is given with no label, ignores zero and negative
// counts, and is safe on a nil receiver and on an unregistered Instruments.
func TestRecordSupplyChainImpactStoredKeyMissing(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, 3)
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, 2)
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, 0)
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, -4)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactStoredKeyMissing(ctx, 9)
	(&Instruments{}).RecordSupplyChainImpactStoredKeyMissing(ctx, 9)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	var attributes int
	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_stored_key_missing_total" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
				attributes += point.Attributes.Len()
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_supply_chain_impact_stored_key_missing_total is not registered")
	}
	if total != 5 || attributes != 0 {
		t.Fatalf("stored key missing counter = %d with %d attributes, want 5 with none", total, attributes)
	}
}

// TestRecordSupplyChainImpactStoredKeyFallback proves the cold pre-350 read meter
// (#11415) adds the rows it is given with no label, ignores zero and negative
// counts, and is safe on a nil receiver and on an unregistered Instruments.
func TestRecordSupplyChainImpactStoredKeyFallback(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 14000)
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 6)
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 0)
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, -4)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactStoredKeyFallback(ctx, 9)
	(&Instruments{}).RecordSupplyChainImpactStoredKeyFallback(ctx, 9)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	var attributes int
	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_stored_key_fallback_total" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
				attributes += point.Attributes.Len()
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_supply_chain_impact_stored_key_fallback_total is not registered")
	}
	if total != 14006 || attributes != 0 {
		t.Fatalf("stored key fallback counter = %d with %d attributes, want 14006 with none", total, attributes)
	}
}

// TestRecordSupplyChainImpactFactWriteStopArmed pins the armed gauge: 1 while the trigger reads
// enabled, 0 after it reads disabled, no attributes (so no scope or generation id can reach it), and
// safe on a nil receiver and an Instruments that did not register it.
func TestRecordSupplyChainImpactFactWriteStopArmed(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactFactWriteStopArmed(ctx, true)
	(&Instruments{}).RecordSupplyChainImpactFactWriteStopArmed(ctx, true)

	read := func() (value int64, attributes int) {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("collect: %v", err)
		}
		found := false
		for _, scope := range rm.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name != "eshu_dp_supply_chain_impact_fact_write_stop_armed" {
					continue
				}
				found = true
				for _, point := range m.Data.(metricdata.Gauge[int64]).DataPoints {
					value, attributes = point.Value, point.Attributes.Len()
				}
			}
		}
		if !found {
			t.Fatal("eshu_dp_supply_chain_impact_fact_write_stop_armed was not recorded")
		}
		return value, attributes
	}
	inst.RecordSupplyChainImpactFactWriteStopArmed(ctx, true)
	if value, attributes := read(); value != 1 || attributes != 0 {
		t.Fatalf("armed gauge = %d with %d attributes, want 1 with none", value, attributes)
	}
	inst.RecordSupplyChainImpactFactWriteStopArmed(ctx, false)
	if value, _ := read(); value != 0 {
		t.Fatalf("armed gauge = %d after the trigger read disabled, want 0", value)
	}
}

func TestSupplyChainImpactSupportsFallbackRegistrationAndRetiredFillAbsence(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 1)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	seen := map[string]bool{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			seen[m.Name] = true
		}
	}
	for _, want := range []string{
		"eshu_dp_supply_chain_impact_stored_key_fallback_total",
	} {
		if !seen[want] {
			t.Fatalf("expected metric %q to be registered", want)
		}
	}
	for _, retired := range []string{
		"eshu_dp_supply_chain_impact_stable_key_fill_steps_total",
		"eshu_dp_supply_chain_impact_key_presence_fill_steps_total",
		"eshu_dp_supply_chain_impact_owner_scope_fill_steps_total",
		// The Gen-1 supports backfill signals, retired in #12921.
		"eshu_dp_supply_chain_impact_supports_backfill_steps_total",
		"eshu_dp_supply_chain_impact_supports_backfill_step_duration_seconds",
		"eshu_dp_supply_chain_impact_supports_backfill_ready",
		"eshu_dp_supply_chain_impact_supports_dirty_scopes",
		"eshu_dp_supply_chain_impact_supports_backfill_last_success_timestamp_seconds",
		"eshu_dp_supply_chain_impact_supports_backfill_verify_slices_total",
		"eshu_dp_supply_chain_impact_supports_backfill_verify_slice_duration_seconds",
	} {
		if seen[retired] {
			t.Fatalf("retired metric %q must not be registered", retired)
		}
	}
}

// --- Consolidated from instruments_supply_chain_impact_winners_keyed_test.go (issue #13610). ---

// TestSupplyChainImpactWinnersWriteConflictContract pins the closed site set
// of eshu_dp_supply_chain_impact_winners_write_conflicts_total (#10851) and
// that NewInstruments registers the counter. The want-list is literal and
// independent of the constants: recording drives through each constant, and
// the test then asserts every want-list site produced a series and the
// accepted series count equals the want-list length, so a future site
// constant without a Record switch entry fails here instead of passing for
// the wrong reason.
func TestSupplyChainImpactWinnersWriteConflictContract(t *testing.T) {
	t.Parallel()

	gotSites := []string{
		SupplyChainImpactWinnersConflictSiteWriterCapture,
		SupplyChainImpactWinnersConflictSiteWriterCommit,
		SupplyChainImpactWinnersConflictSiteTick,
	}
	wantSites := []string{"writer_capture", "writer_commit", "tick"}
	if !slices.Equal(gotSites, wantSites) {
		t.Fatalf("write-conflict sites = %v, want the closed set %v", gotSites, wantSites)
	}
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	ctx := context.Background()
	for _, site := range gotSites {
		inst.RecordSupplyChainImpactWinnersWriteConflict(ctx, site, "deadlock")
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	accepted := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_write_conflicts_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("conflicts metric data type = %T, want Int64 sum", m.Data)
			}
			for _, dp := range sum.DataPoints {
				site, _ := dp.Attributes.Value(MetricDimensionSite)
				accepted[site.AsString()] = true
			}
		}
	}
	for _, want := range wantSites {
		if !accepted[want] {
			t.Errorf("no recorded series for site %q: a constant without a Record switch entry would pass silently", want)
		}
	}
	if len(accepted) != len(wantSites) {
		t.Errorf("accepted %d sites, want exactly %d (%v)", len(accepted), len(wantSites), wantSites)
	}
	if got, want := MetricDimensionSite, "site"; got != want {
		t.Fatalf("MetricDimensionSite = %q, want %q", got, want)
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionSite) {
		t.Fatal("site is not in the frozen MetricDimensionKeys registry")
	}
	if got, want := MetricDimensionFailureClass, "failure_class"; got != want {
		t.Fatalf("MetricDimensionFailureClass = %q, want %q", got, want)
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionFailureClass) {
		t.Fatal("failure_class is not in the frozen MetricDimensionKeys registry")
	}

	instruments, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.SupplyChainImpactWinnersWriteConflicts == nil {
		t.Fatal("SupplyChainImpactWinnersWriteConflicts counter not registered")
	}
}

// TestSupplyChainImpactWinnersWriteConflictScrapeNames pins the Prometheus
// series names operators query (#10851): the exporter must not rewrite the
// counter name, and both label dimensions must survive the scrape.
func TestSupplyChainImpactWinnersWriteConflictScrapeNames(t *testing.T) {
	providers := newTestProviders(t)
	instruments, err := NewInstruments(providers.MeterProvider.Meter("eshu/winners-write-conflict-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	ctx := context.Background()
	instruments.RecordSupplyChainImpactWinnersWriteConflict(ctx,
		SupplyChainImpactWinnersConflictSiteTick, "deadlock")
	instruments.RecordSupplyChainImpactWinnersWriteConflict(ctx,
		SupplyChainImpactWinnersConflictSiteWriterCommit, "serialization_failure")
	// Every closed-set site records with a valid class: a future site
	// constant that the switch does not accept would silently drop here.
	instruments.RecordSupplyChainImpactWinnersWriteConflict(ctx,
		SupplyChainImpactWinnersConflictSiteWriterCapture, "deadlock")
	// An empty class records nothing: a non-conflict error leaves the
	// counter flat.
	instruments.RecordSupplyChainImpactWinnersWriteConflict(ctx,
		SupplyChainImpactWinnersConflictSiteWriterCapture, "")
	// An unknown site records nothing: a typo'd caller must not open a
	// new series.
	instruments.RecordSupplyChainImpactWinnersWriteConflict(ctx,
		"writer_captrue", "deadlock")

	code, body := scrapeMetrics(providers.PrometheusHandler)
	if code != http.StatusOK {
		t.Fatalf("scrape status = %d, want 200: %s", code, body)
	}
	for _, want := range []string{
		`eshu_dp_supply_chain_impact_winners_write_conflicts_total{`,
		`site="tick"`,
		`site="writer_commit"`,
		`site="writer_capture"`,
		`failure_class="deadlock"`,
		`failure_class="serialization_failure"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape lacks %q", want)
		}
	}
	if strings.Contains(body, `site="writer_captrue"`) {
		t.Error("scrape contains a writer_captrue point, but an unknown site must add nothing")
	}
	if strings.Contains(body, `failure_class=""`) {
		t.Error("scrape contains an empty failure_class point, but the empty-class record must add nothing")
	}
}

// TestSupplyChainImpactWinnersTickPhaseEventContract pins the closed span event
// name and outcome values for keyed winners tick phase span events (#9975).
func TestSupplyChainImpactWinnersTickPhaseEventContract(t *testing.T) {
	t.Parallel()

	if got, want := SupplyChainImpactWinnersTickPhaseEvent, "supply_chain_impact.winners_tick_phase"; got != want {
		t.Errorf("SupplyChainImpactWinnersTickPhaseEvent = %q, want %q", got, want)
	}
	gotOutcomes := []string{
		SupplyChainImpactWinnersTickPhaseOutcomeOK,
		SupplyChainImpactWinnersTickPhaseOutcomeError,
	}
	wantOutcomes := []string{"ok", "error"}
	if !slices.Equal(gotOutcomes, wantOutcomes) {
		t.Errorf("tick phase span-event outcomes = %v, want %v", gotOutcomes, wantOutcomes)
	}
	if got, want := MetricDimensionPhase, "phase"; got != want {
		t.Errorf("MetricDimensionPhase = %q, want %q", got, want)
	}
	if got, want := MetricDimensionOutcome, "outcome"; got != want {
		t.Errorf("MetricDimensionOutcome = %q, want %q", got, want)
	}
}

// --- Consolidated from instruments_supply_chain_impact_winners_scope_budget_test.go (issue #13610). ---

// TestSupplyChainImpactWinnersScopeBudgetSignals pins the #11836 and #11964
// signals: NewInstruments registers them, pairs count by the closed outcome
// set, per-shard deferrals carry no attributes, zero or negative counts record
// nothing, the gauge reports the last sample, and a nil receiver is safe.
func TestSupplyChainImpactWinnersScopeBudgetSignals(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 2, 1, 9, 12)
	inst.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 0, 0, 0, 0)
	inst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, 4)
	inst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, 0)
	inst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, -3)
	inst.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(30)
	inst.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(21)
	inst.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 1, 1, 1, 1)
	nilInst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, 5)
	nilInst.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(1)
	nilInst.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	pairs := map[string]int64{}
	var rows, prefolds, shardDeferred int64
	var shardDeferredAttrs int
	var marks []float64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case "eshu_dp_supply_chain_impact_winners_scope_pairs_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					outcome, _ := dp.Attributes.Value(attribute.Key(MetricDimensionOutcome))
					pairs[outcome.AsString()] += dp.Value
				}
			case "eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					shardDeferred += dp.Value
					shardDeferredAttrs += dp.Attributes.Len()
				}
			case "eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					rows += dp.Value
				}
			case "eshu_dp_supply_chain_impact_winners_full_sweep_prefold_steps_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					prefolds += dp.Value
				}
			case "eshu_dp_supply_chain_impact_winners_dirty_log_scope_marks":
				for _, dp := range m.Data.(metricdata.Gauge[float64]).DataPoints {
					marks = append(marks, dp.Value)
				}
			}
		}
	}
	if len(pairs) != 3 || pairs[SupplyChainImpactWinnersScopePairExpanded] != 2 ||
		pairs[SupplyChainImpactWinnersScopePairEmpty] != 1 || pairs[SupplyChainImpactWinnersScopePairDeferred] != 9 {
		t.Errorf("scope pairs by outcome = %v, want expanded 2, empty 1, deferred 9", pairs)
	}
	if shardDeferred != 4 || shardDeferredAttrs != 0 {
		t.Errorf("shard scope pairs deferred = %d (attrs=%d), want 4 (attrs=0)", shardDeferred, shardDeferredAttrs)
	}
	if rows != 12 {
		t.Errorf("scope rows expanded = %d, want 12", rows)
	}
	if prefolds != 1 {
		t.Errorf("prefold steps = %d, want 1", prefolds)
	}
	if len(marks) != 1 || marks[0] != 21 {
		t.Errorf("scope marks gauge = %v, want the last sample [21]", marks)
	}
}

// TestSupplyChainImpactWinnersScannedVolumeEscapeSignal pins the #11442
// scanned-volume escape counter: NewInstruments registers it, recording adds
// one with zero attributes (the hot identifier never becomes a label), and a
// nil receiver is safe.
func TestSupplyChainImpactWinnersScannedVolumeEscapeSignal(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SupplyChainImpactWinnersScannedVolumeEscapes == nil {
		t.Fatal("NewInstruments() left SupplyChainImpactWinnersScannedVolumeEscapes nil")
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var escapes int64
	var attrs, points int
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				points++
				escapes += dp.Value
				attrs += dp.Attributes.Len()
			}
		}
	}
	if points != 1 || escapes != 1 || attrs != 0 {
		t.Fatalf("scanned_volume_escapes_total = (points=%d, value=%d, attrs=%d), want (1, 1, 0)", points, escapes, attrs)
	}
}

// --- Consolidated from instruments_supply_chain_impact_winners_scope_remainder_test.go (issue #13610). ---

// TestSupplyChainImpactWinnersScopeRemainderConvertedCounter pins the #11145
// operator signal: NewInstruments registers
// eshu_dp_supply_chain_impact_winners_scope_remainder_converted_rows_total,
// a positive count adds to it, and a zero or negative count records nothing.
func TestSupplyChainImpactWinnersScopeRemainderConvertedCounter(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, 5)
	inst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, 0)
	inst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, -3)
	inst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, 2)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_scope_remainder_converted_rows_total" {
				continue
			}
			found = true
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("converted metric data type = %T, want Int64 sum", m.Data)
			}
			for _, dp := range sum.DataPoints {
				if dp.Attributes.Len() != 0 {
					t.Errorf("converted counter carries attributes %v, want none", dp.Attributes)
				}
				total += dp.Value
			}
		}
	}
	if !found {
		t.Fatal("scope-remainder converted counter is not registered")
	}
	if total != 7 {
		t.Fatalf("converted rows total = %d, want 7 (5 + 2; zero and negative counts record nothing)", total)
	}
}
