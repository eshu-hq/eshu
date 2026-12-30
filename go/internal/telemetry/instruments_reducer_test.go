// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated test coverage for the reducer domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_admin_replay_ledger_test.go (issue #13610). ---

func TestRecordAdminReplayLedgerOutcomeClosedOutcomes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordAdminReplayLedgerOutcome(ctx, AdminReplayLedgerOperationReplay, AdminReplayLedgerOutcomeClaimed)
	(&Instruments{}).RecordAdminReplayLedgerOutcome(ctx, AdminReplayLedgerOperationReplay, AdminReplayLedgerOutcomeClaimed)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	outcomes := []string{
		AdminReplayLedgerOutcomeClaimed,
		AdminReplayLedgerOutcomeExpiredReclaimed,
		AdminReplayLedgerOutcomeDuplicate,
		AdminReplayLedgerOutcomeInProgress,
		AdminReplayLedgerOutcomeKeyReuse,
	}
	for _, outcome := range outcomes {
		inst.RecordAdminReplayLedgerOutcome(ctx, AdminReplayLedgerOperationBackfill, outcome)
	}
	nilInst.RecordAdminReplayLedgerStrandedInProgress(ctx, 2)
	(&Instruments{}).RecordAdminReplayLedgerStrandedInProgress(ctx, 2)
	inst.RecordAdminReplayLedgerStrandedInProgress(ctx, 4)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, outcome := range outcomes {
		got := int64CounterValue(t, rm, "eshu_dp_admin_replay_ledger_outcomes_total", map[string]string{
			MetricDimensionOperation: AdminReplayLedgerOperationBackfill,
			MetricDimensionOutcome:   outcome,
		})
		if got != 1 {
			t.Fatalf("counter for outcome=%q = %d, want 1", outcome, got)
		}
	}
	var gaugeFound bool
	var gaugeVal int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_admin_replay_ledger_stranded_in_progress" {
				if g, ok := m.Data.(metricdata.Gauge[int64]); ok && len(g.DataPoints) > 0 {
					gaugeFound = true
					gaugeVal = g.DataPoints[0].Value
				}
			}
		}
	}
	if !gaugeFound || gaugeVal != 4 {
		t.Fatalf("stranded gauge found=%v value=%d, want true and 4", gaugeFound, gaugeVal)
	}
}

// --- Consolidated from instruments_claim_plane_test.go (issue #13610). ---

// TestClaimPlaneInstrumentsRegisterAndEmit pins the #8875 claim-plane client
// and claim-store selection instruments plus the #10532 unclaimed-retirement
// counter: NewInstruments registers all four, the duration histogram carries
// second-scale boundaries ending at the 10 s client timeout, and the labels
// use only the existing operation, outcome, backend_kind, collector_kind,
// and collector_instance_id dimensions — never a scope id.
func TestClaimPlaneInstrumentsRegisterAndEmit(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.WorkflowClaimPlaneRequests == nil ||
		instruments.WorkflowClaimPlaneRequestDuration == nil ||
		instruments.WorkflowControlStoreSelections == nil ||
		instruments.WorkflowUnclaimedRetired == nil {
		t.Fatal("claim-plane instruments not registered")
	}
	ctx := context.Background()
	requestAttrs := metric.WithAttributes(AttrOperation("HeartbeatClaim"), AttrOutcome("ok"))
	instruments.WorkflowClaimPlaneRequests.Add(ctx, 1, requestAttrs)
	instruments.WorkflowClaimPlaneRequestDuration.Record(ctx, 0.02, requestAttrs)
	instruments.WorkflowControlStoreSelections.Add(ctx, 1, metric.WithAttributes(AttrBackendKind("claim_plane")))
	instruments.WorkflowUnclaimedRetired.Add(ctx, 2, metric.WithAttributes(
		AttrCollectorKind("sbom_attestation"), AttrCollectorInstanceID("sbom-gone")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	seen := map[string]metricdata.Aggregation{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			seen[m.Name] = m.Data
		}
	}
	for _, name := range []string{
		"eshu_dp_workflow_claim_plane_requests_total",
		"eshu_dp_workflow_claim_plane_request_duration_seconds",
		"eshu_dp_workflow_control_store_selections_total",
		"eshu_dp_workflow_unclaimed_retired_total",
	} {
		if _, ok := seen[name]; !ok {
			t.Fatalf("metric %s not emitted; saw %v", name, claimPlaneMetricNames(seen))
		}
	}
	retired, ok := seen["eshu_dp_workflow_unclaimed_retired_total"].(metricdata.Sum[int64])
	if !ok || len(retired.DataPoints) != 1 || retired.DataPoints[0].Value != 2 {
		t.Fatalf("unclaimed retired sum = %#v, want one data point with value 2", seen["eshu_dp_workflow_unclaimed_retired_total"])
	}
	for _, attr := range retired.DataPoints[0].Attributes.ToSlice() {
		if string(attr.Key) == "scope_id" {
			t.Fatalf("unclaimed retired labels carry scope_id %q: scope ids must never be metric labels", attr.Value.AsString())
		}
	}
	histogram, ok := seen["eshu_dp_workflow_claim_plane_request_duration_seconds"].(metricdata.Histogram[float64])
	if !ok || len(histogram.DataPoints) != 1 {
		t.Fatalf("duration histogram data = %#v, want one float64 data point", seen["eshu_dp_workflow_claim_plane_request_duration_seconds"])
	}
	bounds := histogram.DataPoints[0].Bounds
	if len(bounds) == 0 || bounds[0] > 0.005 || bounds[len(bounds)-1] != 10 {
		t.Fatalf("duration bounds = %v, want second-scale bounds from <=5ms to the 10s client timeout", bounds)
	}
}

func claimPlaneMetricNames(m map[string]metricdata.Aggregation) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// --- Consolidated from instruments_deferred_backfill_block_test.go (issue #13610). ---

// TestDeferredBackfillBlockContract pins the closed block value set the
// eshu_dp_deferred_backfill_block_duration_seconds label may carry (#8082), the
// single block dimension key, and that NewInstruments registers the histogram.
func TestDeferredBackfillBlockContract(t *testing.T) {
	t.Parallel()

	got := []string{
		DeferredBackfillBlockCatalogLoad,
		DeferredBackfillBlockParamsBuild,
		DeferredBackfillBlockPartitionList,
		DeferredBackfillBlockMemoGate,
		DeferredBackfillBlockFactLoad,
		DeferredBackfillBlockDiscover,
		DeferredBackfillBlockWriteBatches,
		DeferredBackfillBlockFanIn,
		DeferredBackfillBlockReopen,
	}
	want := []string{
		"catalog_load", "params_build", "partition_list", "memo_gate",
		"fact_load", "discover", "write_batches", "fanin", "reopen",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("deferred backfill block values = %v, want the closed set %v", got, want)
	}
	logNames := []string{
		DeferredBackfillBlockLogCompleted,
		DeferredBackfillBlockLogFailed,
		DeferredBackfillBlockLogDegraded,
	}
	wantLogNames := []string{
		"deferred_backfill_block_completed",
		"deferred_backfill_block_failed",
		"deferred_backfill_block_degraded",
	}
	if !slices.Equal(logNames, wantLogNames) {
		t.Fatalf("deferred backfill block log line names = %v, want the closed set %v", logNames, wantLogNames)
	}
	if MetricDimensionBlock != "block" {
		t.Fatalf("MetricDimensionBlock = %q, want %q", MetricDimensionBlock, "block")
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionBlock) {
		t.Fatalf("MetricDimensionKeys() missing %q", MetricDimensionBlock)
	}

	provider := sdkmetric.NewMeterProvider()
	instruments, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.DeferredBackfillBlockDuration == nil {
		t.Fatal("DeferredBackfillBlockDuration histogram not registered")
	}
}

// TestDeferredBackfillTargetedInboundDescriptions pins that the targeted
// inbound rows and bytes counters register and document the per-partition
// inbound byte budget contract (#12941).
func TestDeferredBackfillTargetedInboundDescriptions(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-targeted-inbound"),
	)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	instruments.DeferredBackfillTargetedInboundRows.Add(context.Background(), 1)
	instruments.DeferredBackfillTargetedInboundBytes.Add(context.Background(), 64)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	descs := make(map[string]string, 2)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			descs[m.Name] = m.Description
		}
	}
	for _, name := range []string{
		"eshu_dp_deferred_backfill_targeted_inbound_rows_total",
		"eshu_dp_deferred_backfill_targeted_inbound_bytes_total",
	} {
		desc, ok := descs[name]
		if !ok {
			t.Fatalf("metric %s missing from collected output", name)
		}
		if !strings.Contains(desc, "each partition") {
			t.Fatalf("metric %s description = %q, want per-partition budget contract", name, desc)
		}
	}
}

// TestDeferredBackfillPartitionsParkedContract pins that NewInstruments
// registers eshu_dp_deferred_backfill_partitions_parked_total, that
// eshu_dp_deferred_backfill_targeted_duration_seconds and
// eshu_dp_activation_obligation_failures_total document
// fact_load_budget_exceeded, and that
// eshu_dp_deferred_backfill_targeted_outcomes_total does not claim it
// (targeted_outcomes_total counts owed partitions only; #11536).
func TestDeferredBackfillPartitionsParkedContract(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-deferred-park"),
	)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.DeferredBackfillPartitionsParked == nil {
		t.Fatal("DeferredBackfillPartitionsParked counter not registered")
	}
	instruments.DeferredBackfillPartitionsParked.Add(context.Background(), 1)
	instruments.DeferredBackfillTargetedDuration.Record(context.Background(), 0.1)
	instruments.DeferredBackfillTargetedOutcomes.Add(context.Background(), 1)
	instruments.ActivationObligationFailures.Add(context.Background(), 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	descs := make(map[string]string, 4)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			descs[m.Name] = m.Description
		}
	}
	for _, want := range []struct {
		name, substr string
	}{
		{"eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"},
		{"eshu_dp_deferred_backfill_targeted_duration_seconds", "fact_load_budget_exceeded"},
		{"eshu_dp_activation_obligation_failures_total", "fact_load_budget_exceeded"},
	} {
		desc, ok := descs[want.name]
		if !ok {
			t.Fatalf("metric %s missing from collected output", want.name)
		}
		if !strings.Contains(desc, want.substr) {
			t.Fatalf("metric %s description = %q, want %q", want.name, desc, want.substr)
		}
	}
	outcomesDesc, ok := descs["eshu_dp_deferred_backfill_targeted_outcomes_total"]
	if !ok {
		t.Fatal("metric eshu_dp_deferred_backfill_targeted_outcomes_total missing from collected output")
	}
	if strings.Contains(outcomesDesc, "fact_load_budget_exceeded") {
		t.Fatalf("metric eshu_dp_deferred_backfill_targeted_outcomes_total description = %q, must not claim pass-level fact_load_budget_exceeded", outcomesDesc)
	}
}

// --- Consolidated from instruments_maintgate_test.go (issue #13610). ---

func TestMaintenanceGatePauseContract(t *testing.T) {
	t.Parallel()
	if MetricDimensionLoop != "loop" {
		t.Fatalf("MetricDimensionLoop = %q, want loop", MetricDimensionLoop)
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionLoop) {
		t.Fatalf("MetricDimensionKeys() missing %q", MetricDimensionLoop)
	}
	reasons := []string{MaintenanceGatePauseConcurrencyLimit, MaintenanceGatePauseIndexBuild, MaintenanceGatePauseReplayLag, MaintenanceGatePauseProbeError}
	if want := []string{"concurrency_limit", "index_build", "replay_lag", "probe_error"}; !slices.Equal(reasons, want) {
		t.Fatalf("reasons = %v, want %v", reasons, want)
	}
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	if inst.ReducerMaintenanceGatePauses == nil {
		t.Fatal("ReducerMaintenanceGatePauses not registered")
	}
	inst.RecordMaintenanceGatePause(context.Background(), "search_document_sweeper", MaintenanceGatePauseProbeError)
	inst.RecordMaintenanceGatePause(context.Background(), "search_document_sweeper", "bogus")
	var nilInst *Instruments
	nilInst.RecordMaintenanceGatePause(context.Background(), "x", MaintenanceGatePauseProbeError)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var found int64 = -1
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_reducer_maintenance_gate_pauses_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) != 1 {
				t.Fatalf("points = %d, want 1 (bogus reason dropped)", len(sum.DataPoints))
			}
			found = sum.DataPoints[0].Value
			loop, _ := sum.DataPoints[0].Attributes.Value(MetricDimensionLoop)
			reason, _ := sum.DataPoints[0].Attributes.Value(MetricDimensionReason)
			if loop.AsString() != "search_document_sweeper" || reason.AsString() != "probe_error" {
				t.Fatalf("attrs loop=%q reason=%q", loop.AsString(), reason.AsString())
			}
		}
	}
	if found != 1 {
		t.Fatalf("counter = %d, want 1", found)
	}
}

func TestMaintenanceGatePauseLoopAllowlist(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	valid := []string{"package_manifest_backfill", "argocd_manifest_scope_index", "relationship_maintenance_backstop", "search_document_sweeper", "config_state_drift_catchup_sweeper", "secret_lines_repair", "cloud_resource_origin_backfill", "changed_since_link", "infra_inventory_reconcile", "config_artifact_walker", "graph_orphan_sweep", "code_value_flow_stale_cleanup", "search_vector_build", "collector_evidence_summary", "content_search_index_finalize", "iac_reachability"}
	for _, loop := range valid {
		inst.RecordMaintenanceGatePause(context.Background(), loop, MaintenanceGatePauseReplayLag)
	}
	for _, loop := range []string{"", "bogus", "search_document_sweeper ", "SEARCH_DOCUMENT_SWEEPER", "loop_index"} {
		inst.RecordMaintenanceGatePause(context.Background(), loop, MaintenanceGatePauseReplayLag)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_reducer_maintenance_gate_pauses_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				loop, _ := dp.Attributes.Value(MetricDimensionLoop)
				got[loop.AsString()] = dp.Value
			}
		}
	}
	if len(got) != len(valid) {
		t.Fatalf("recorded loops = %v, want exactly %v", got, valid)
	}
	for _, loop := range valid {
		if got[loop] != 1 {
			t.Fatalf("loop %q = %d, want 1 (all: %v)", loop, got[loop], got)
		}
	}
}

// --- Consolidated from instruments_reducer_admission_depth_test.go (issue #13610). ---

// TestReducerAdmissionDepthContract pins the closed signal and outcome value
// sets of eshu_dp_reducer_admission_depth_reads_total (#11233) and that
// NewInstruments registers all three shared-depth instruments.
func TestReducerAdmissionDepthContract(t *testing.T) {
	t.Parallel()

	if got, want := []string{ReducerAdmissionDepthSignalQueue, ReducerAdmissionDepthSignalGraphWriteTimeout},
		[]string{"queue_depth", "graph_write_timeout_depth"}; !slices.Equal(got, want) {
		t.Fatalf("depth signals = %v, want the closed set %v", got, want)
	}
	if got, want := []string{
		ReducerAdmissionDepthReadRead, ReducerAdmissionDepthReadShared, ReducerAdmissionDepthReadHeld,
		ReducerAdmissionDepthReadError, ReducerAdmissionDepthReadCancelled,
	}, []string{"read", "shared", "held", "error", "cancelled"}; !slices.Equal(got, want) {
		t.Fatalf("depth read outcomes = %v, want the closed set %v", got, want)
	}

	instruments, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.ReducerAdmissionDepthReads == nil {
		t.Fatal("ReducerAdmissionDepthReads counter not registered")
	}
	if instruments.ReducerAdmissionDepthAge == nil {
		t.Fatal("ReducerAdmissionDepthAge histogram not registered")
	}
	if instruments.ReducerAdmissionReadBackoff == nil {
		t.Fatal("ReducerAdmissionReadBackoff gauge not registered")
	}
}

// --- Consolidated from instruments_reducer_batch_claim_funnel_test.go (issue #13610). ---

// TestBatchClaimFunnelInstrumentsRegistered pins the #10565 box-6 funnel
// registration: candidates in, representatives after the fence, and drops
// by closed reason.
func TestBatchClaimFunnelInstrumentsRegistered(t *testing.T) {
	t.Parallel()

	inst, err := NewInstruments(noop.NewMeterProvider().Meter("batch-claim-funnel-test"))
	require.NoError(t, err)
	assert.NotNil(t, inst.BatchClaimCandidates, "BatchClaimCandidates histogram should be registered")
	assert.NotNil(t, inst.BatchClaimRepresentatives, "BatchClaimRepresentatives histogram should be registered")
	assert.NotNil(t, inst.BatchClaimDrops, "BatchClaimDrops counter should be registered")
}

// TestBatchClaimDropReasonsClosed pins the closed drop-reason set the funnel
// counter labels. The storage funnel emits not_ready, not_representative,
// and live_lease_fence from its live stages; projector_drain, semantic_cap,
// over_limit, and lock_lost stay in the closed vocabulary but are not
// emitted. Adding an emitted reason here without a funnel stage (or vice
// versa) must fail loudly.
func TestBatchClaimDropReasonsClosed(t *testing.T) {
	t.Parallel()

	want := []string{
		"not_ready",
		"not_representative",
		"projector_drain",
		"semantic_cap",
		"live_lease_fence",
		"over_limit",
		"lock_lost",
	}
	if got := BatchClaimDropReasons(); !slices.Equal(got, want) {
		t.Fatalf("BatchClaimDropReasons() = %v, want %v", got, want)
	}
}

// TestBatchClaimDropsDescriptionNamesEmittedReasons pins the operator-facing
// description of eshu_dp_reducer_batch_claim_drops_total: it must present
// projector_drain and semantic_cap as retained-but-not-emitted, matching
// the funnel's three live stages, so dashboards never advertise drops the
// sampler cannot produce.
func TestBatchClaimDropsDescriptionNamesEmittedReasons(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("batch-claim-funnel-description-test"))
	require.NoError(t, err)

	ctx := context.Background()
	inst.BatchClaimDrops.Add(ctx, 1, metric.WithAttributes(AttrReason(BatchClaimDropNotReady)))

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(ctx, &rm))
	description := ""
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_reducer_batch_claim_drops_total" {
				description = m.Description
			}
		}
	}
	require.NotEmpty(t, description, "batch claim drops metric not exported")
	want := "(not_ready, not_representative, live_lease_fence; " +
		"projector_drain, semantic_cap, over_limit, and lock_lost retained in closed set but not emitted)"
	if !strings.Contains(description, want) {
		t.Fatalf("batch claim drops description %q does not contain %q", description, want)
	}
}

// --- Consolidated from instruments_reducer_batch_occupancy_test.go (issue #13610). ---

type fakeBatchWorkerOccupancyObserver struct {
	snapshot []BatchWorkerOccupancy
	err      error
}

func (f *fakeBatchWorkerOccupancyObserver) BatchWorkerOccupancy(context.Context) ([]BatchWorkerOccupancy, error) {
	return f.snapshot, f.err
}

// TestRegisterReducerBatchWorkerOccupancyGauge_NilInputs rejects nil
// instruments and nil meters, and registers nothing for a nil observer, so
// lanes without a batch pool keep today's instruments byte-identical.
func TestRegisterReducerBatchWorkerOccupancyGauge_NilInputs(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}

	if err := RegisterReducerBatchWorkerOccupancyGauge(nil, meter, &fakeBatchWorkerOccupancyObserver{}); err == nil {
		t.Fatal("expected error for nil instruments")
	}
	if err := RegisterReducerBatchWorkerOccupancyGauge(inst, nil, &fakeBatchWorkerOccupancyObserver{}); err == nil {
		t.Fatal("expected error for nil meter")
	}
	if err := RegisterReducerBatchWorkerOccupancyGauge(inst, meter, nil); err != nil {
		t.Fatalf("nil observer error = %v, want nil", err)
	}
	if inst.ReducerBatchWorkerExecutionAge != nil {
		t.Fatal("nil observer registered a gauge, want no registration")
	}
}

// TestRegisterReducerBatchWorkerOccupancyGauge_ObservesBusyWorkers is the
// #10480 metric gate: a busy worker observes its execution age with the
// closed queue, worker, and domain labels, and an idle worker observes
// nothing (absent series means idle), so no unbounded intent id ever
// becomes a label.
func TestRegisterReducerBatchWorkerOccupancyGauge_ObservesBusyWorkers(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}

	observer := &fakeBatchWorkerOccupancyObserver{snapshot: []BatchWorkerOccupancy{
		{Worker: 0, Busy: false},
		{Worker: 3, Busy: true, Domain: "code_call_materialization", IntentID: "intent-stuck", ExecutionAgeSeconds: 3723.5},
	}}
	if err := RegisterReducerBatchWorkerOccupancyGauge(inst, provider.Meter("test"), observer); err != nil {
		t.Fatalf("RegisterReducerBatchWorkerOccupancyGauge() error = %v", err)
	}
	if inst.ReducerBatchWorkerExecutionAge == nil {
		t.Fatal("ReducerBatchWorkerExecutionAge gauge was not registered")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var points []metricdata.DataPoint[float64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_reducer_batch_worker_execution_age_seconds" {
				continue
			}
			data, ok := m.Data.(metricdata.Gauge[float64])
			if !ok {
				t.Fatalf("occupancy data = %T, want Gauge[float64]", m.Data)
			}
			points = append(points, data.DataPoints...)
		}
	}
	if len(points) != 1 {
		t.Fatalf("occupancy points = %d, want 1 (busy worker only; idle is absent)", len(points))
	}
	point := points[0]
	if point.Value != 3723.5 {
		t.Fatalf("occupancy age = %v, want 3723.5", point.Value)
	}
	wantAttrs := map[string]string{"queue": "reducer", "worker": "3", "domain": "code_call_materialization"}
	for key, want := range wantAttrs {
		value, ok := point.Attributes.Value(attribute.Key(key))
		if !ok || value.AsString() != want {
			t.Fatalf("occupancy attrs missing %s=%s: %+v", key, want, point.Attributes)
		}
	}
	if len(point.Attributes.ToSlice()) != len(wantAttrs) {
		t.Fatalf("occupancy attrs = %+v, want exactly %v (closed label set)", point.Attributes, wantAttrs)
	}
}

// --- Consolidated from instruments_reducer_handler_timeout_test.go (issue #13610). ---

type fakeHandlerTimeoutBounds struct {
	bounds map[string]float64
	err    error
}

func (f *fakeHandlerTimeoutBounds) HandlerTimeoutBounds(context.Context) (map[string]float64, error) {
	return f.bounds, f.err
}

// TestRegisterReducerHandlerTimeoutGauge_NilInputs rejects nil instruments
// and nil meters, and registers nothing for a nil bounds source, so lanes
// without a configured reducer service keep today's instruments
// byte-identical.
func TestRegisterReducerHandlerTimeoutGauge_NilInputs(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}

	if err := RegisterReducerHandlerTimeoutGauge(nil, meter, &fakeHandlerTimeoutBounds{}); err == nil {
		t.Fatal("expected error for nil instruments")
	}
	if err := RegisterReducerHandlerTimeoutGauge(inst, nil, &fakeHandlerTimeoutBounds{}); err == nil {
		t.Fatal("expected error for nil meter")
	}
	if err := RegisterReducerHandlerTimeoutGauge(inst, meter, nil); err != nil {
		t.Fatalf("nil bounds error = %v, want nil", err)
	}
	if inst.ReducerHandlerTimeoutSeconds != nil {
		t.Fatal("nil bounds registered a gauge, want no registration")
	}
}

// TestRegisterReducerHandlerTimeoutGauge_ExportsBoundsPerDomain is the #10866
// metric gate: the gauge observes one point per known domain with the bound
// in seconds (0 = unbounded) and the closed domain label only, so the hosted
// alert can compare live execution age against the bound that applies to it.
func TestRegisterReducerHandlerTimeoutGauge_ExportsBoundsPerDomain(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}

	bounds := &fakeHandlerTimeoutBounds{bounds: map[string]float64{
		"security_alert_reconciliation": 1800,
		"supply_chain_impact":           0,
	}}
	if err := RegisterReducerHandlerTimeoutGauge(inst, provider.Meter("test"), bounds); err != nil {
		t.Fatalf("RegisterReducerHandlerTimeoutGauge() error = %v, want nil", err)
	}
	if inst.ReducerHandlerTimeoutSeconds == nil {
		t.Fatal("ReducerHandlerTimeoutSeconds gauge was not registered")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	points := map[string]float64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_reducer_handler_timeout_seconds" {
				continue
			}
			data, ok := m.Data.(metricdata.Gauge[float64])
			if !ok {
				t.Fatalf("timeout bounds data = %T, want Gauge[float64]", m.Data)
			}
			for _, point := range data.DataPoints {
				domain, ok := point.Attributes.Value(attribute.Key("domain"))
				if !ok {
					t.Fatalf("timeout bound point missing domain label: %+v", point.Attributes)
				}
				if len(point.Attributes.ToSlice()) != 1 {
					t.Fatalf("timeout bound attrs = %+v, want exactly {domain} (closed label set)", point.Attributes)
				}
				points[domain.AsString()] = point.Value
			}
		}
	}
	if len(points) != 2 {
		t.Fatalf("timeout bound points = %d, want 2 (one per configured domain)", len(points))
	}
	if got := points["security_alert_reconciliation"]; got != 1800 {
		t.Fatalf("security_alert_reconciliation bound = %v, want 1800", got)
	}
	if got := points["supply_chain_impact"]; got != 0 {
		t.Fatalf("supply_chain_impact bound = %v, want 0 (unbounded)", got)
	}
}

// --- Consolidated from instruments_reducer_reserved_slot_test.go (issue #13610). ---

// TestReservedSlotInstrumentsRegistered pins the #10581 reserved-slot split
// registration: one counter of batch-claim reserved search-doc slot outcomes
// by closed outcome.
func TestReservedSlotInstrumentsRegistered(t *testing.T) {
	t.Parallel()

	inst, err := NewInstruments(noop.NewMeterProvider().Meter("reserved-slot-test"))
	require.NoError(t, err)
	assert.NotNil(t, inst.ReservedSlotClaims, "ReservedSlotClaims counter should be registered")
}

// TestReservedSlotClaimOutcomesClosed pins the closed outcome set the
// reserved-slot counter labels. The storage claim path records exactly these
// outcomes; adding an outcome here without an emission site (or vice versa)
// must fail loudly.
func TestReservedSlotClaimOutcomesClosed(t *testing.T) {
	t.Parallel()

	want := []string{
		"reserved_used",
		"fallback",
	}
	if got := ReservedSlotClaimOutcomes(); !slices.Equal(got, want) {
		t.Fatalf("ReservedSlotClaimOutcomes() = %v, want %v", got, want)
	}
}

// --- Consolidated from instruments_relationship_maintenance_test.go (issue #13610). ---

func TestRelationshipMaintenanceInstruments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindObligation, RelationshipMaintenanceOutcomeSuccess, time.Second)
	nilInst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonMissingPhase, 1)
	nilInst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeSuccess, time.Second)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	inst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindObligation, RelationshipMaintenanceOutcomeSuccess, 25*time.Millisecond)
	inst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindProducerActivation, RelationshipMaintenanceOutcomeSuccess, 40*time.Millisecond)
	inst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindCompletionWake, RelationshipMaintenanceOutcomeSuccess, 10*time.Millisecond)
	inst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonMissingPhase, 2)
	inst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonMemoStale, 1)
	inst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonArgoCDStale, 0)
	inst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeSuccess, 100*time.Millisecond)
	inst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeContended, 5*time.Millisecond)
	inst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeLeaseLost, 15*time.Millisecond)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if got := int64CounterValue(t, rm, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		MetricDimensionReason: RelationshipBackstopDriftReasonMissingPhase,
	}); got != 2 {
		t.Fatalf("drift missing_phase = %d, want 2", got)
	}
	if got := int64CounterValue(t, rm, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		MetricDimensionReason: RelationshipBackstopDriftReasonMemoStale,
	}); got != 1 {
		t.Fatalf("drift memo_stale = %d, want 1", got)
	}

	triggerPoints := 0
	shardPoints := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case "eshu_dp_relationship_incremental_trigger_duration_seconds":
				for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					if v, ok := dp.Attributes.Value(attribute.Key(MetricDimensionTriggerKind)); ok && v.AsString() != "" {
						triggerPoints++
					}
				}
			case "eshu_dp_relationship_backstop_shard_duration_seconds":
				shardPoints += len(m.Data.(metricdata.Histogram[float64]).DataPoints)
			}
		}
	}
	if triggerPoints != 3 {
		t.Fatalf("trigger histogram datapoint count = %d, want 3", triggerPoints)
	}
	if shardPoints != 3 {
		t.Fatalf("shard histogram datapoint count = %d, want 3", shardPoints)
	}
}

// --- Consolidated from instruments_snapshot_gauge_wrappers_test.go (issue #13610). ---

// snapshotGaugeObserver serves the reducer snapshot observer from fixed
// values, the way cmd/reducer serves it from the Postgres gauge snapshot.
type snapshotGaugeObserver struct {
	expired    int64
	expiredAge float64
}

func (o *snapshotGaugeObserver) ReducerClaimedExpiredCounts(context.Context) (int64, float64, error) {
	return o.expired, o.expiredAge, nil
}

// int64GaugeValue collects reader and returns the single unlabeled data point
// of the named Int64 gauge, failing when the metric is absent.
func int64GaugeValue(t *testing.T, reader sdkmetric.Reader, name string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			require.True(t, ok, "%s data = %T, want Gauge[int64]", name, m.Data)
			require.Len(t, gauge.DataPoints, 1, "%s data points", name)
			assert.Zero(t, gauge.DataPoints[0].Attributes.Len(), "%s must carry no labels", name)
			return gauge.DataPoints[0].Value
		}
	}
	t.Fatalf("metric %s was not collected", name)
	return 0
}

// TestRegisterReducerClaimedExpiredObservableGauges proves the snapshot-served
// registration entry point (#10865) reports its count and refuses nil inputs.
func TestRegisterReducerClaimedExpiredObservableGauges(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")

	require.Error(t, RegisterReducerClaimedExpiredObservableGauges(nil, meter, &snapshotGaugeObserver{}))

	unwired := &Instruments{}
	require.NoError(t, RegisterReducerClaimedExpiredObservableGauges(unwired, meter, nil))
	assert.Nil(t, unwired.ReducerClaimedExpired)

	inst := &Instruments{}
	obs := &snapshotGaugeObserver{expired: 7, expiredAge: 90}
	require.NoError(t, RegisterReducerClaimedExpiredObservableGauges(inst, meter, obs))
	assert.EqualValues(t, 7, int64GaugeValue(t, reader, "eshu_dp_reducer_claimed_expired"))
}

// TestAttemptBucketForCountFoldsToClosedBuckets pins the closed attempt
// buckets: non-positive and first attempts share the first bucket so a
// hand-built intent cannot mint a new label value.
func TestAttemptBucketForCountFoldsToClosedBuckets(t *testing.T) {
	t.Parallel()

	cases := []struct {
		attempt int
		want    string
	}{
		{-3, AttemptBucketFirst},
		{0, AttemptBucketFirst},
		{1, AttemptBucketFirst},
		{2, AttemptBucketSecond},
		{3, AttemptBucketLater},
		{1000, AttemptBucketLater},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, AttemptBucketForCount(tc.attempt), "attempt %d", tc.attempt)
	}
}

// TestClosedDimensionAttributeHelpersUseContractKeys proves each attribute
// helper writes the value under its documented metric dimension key.
func TestClosedDimensionAttributeHelpersUseContractKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		got  attribute.KeyValue
		key  string
		val  string
	}{
		{"attempt", AttrAttempt(AttemptBucketSecond), MetricDimensionAttempt, AttemptBucketSecond},
		{"scope_class", AttrScopeClass("single"), MetricDimensionScopeClass, "single"},
		{"pattern_class", AttrPatternClass("trigram"), MetricDimensionPatternClass, "trigram"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.key, string(tc.got.Key), tc.name)
		assert.Equal(t, tc.val, tc.got.Value.AsString(), tc.name)
	}
}

// TestRepositoryCatalogDomainRoundTrip proves the catalog-domain context
// value survives the round trip and reads empty when never set.
func TestRepositoryCatalogDomainRoundTrip(t *testing.T) {
	t.Parallel()

	assert.Empty(t, RepositoryCatalogDomain(context.Background()))
	ctx := ContextWithRepositoryCatalogDomain(context.Background(), "code_import_repo_edge")
	assert.Equal(t, "code_import_repo_edge", RepositoryCatalogDomain(ctx))
}

// --- Consolidated from instruments_workload_candidate_probe_test.go (issue #13610). ---

// TestWorkloadCandidateProbeContract pins the closed outcome and cause value
// sets of eshu_dp_reducer_workload_candidate_probe_total (#9986) and that
// NewInstruments registers the counter.
func TestWorkloadCandidateProbeContract(t *testing.T) {
	t.Parallel()

	if got, want := []string{
		WorkloadCandidateProbeOutcomeMayHold,
		WorkloadCandidateProbeOutcomeNoCandidates,
		WorkloadCandidateProbeOutcomeError,
	}, []string{"may_hold", "no_candidates", "error"}; !slices.Equal(got, want) {
		t.Fatalf("probe outcomes = %v, want the closed set %v", got, want)
	}
	if got, want := []string{
		WorkloadCandidateProbeCauseNone,
		WorkloadCandidateProbeCauseCanceled,
		WorkloadCandidateProbeCauseDeadline,
		WorkloadCandidateProbeCauseSQLInvalid,
		WorkloadCandidateProbeCauseConnection,
		WorkloadCandidateProbeCauseResource,
		WorkloadCandidateProbeCauseOther,
	}, []string{"none", "canceled", "deadline", "sql_invalid", "connection", "resource", "other"}; !slices.Equal(got, want) {
		t.Fatalf("probe causes = %v, want the closed set %v", got, want)
	}

	instruments, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.ReducerWorkloadCandidateProbe == nil {
		t.Fatal("ReducerWorkloadCandidateProbe counter not registered")
	}
}
