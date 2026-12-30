// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated test coverage for the ingestion domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_collector_cursor_test.go (issue #13610). ---

type collectorCursorDecisionKey struct {
	collectorKind string
	outcome       string
}

func newCollectorCursorInstruments(t *testing.T) (*Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("collector-cursor"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func readCollectorCursorDecisions(t *testing.T, reader *sdkmetric.ManualReader) map[collectorCursorDecisionKey]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[collectorCursorDecisionKey]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_collector_cursor_decisions_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("data type = %T, want Int64 sum", m.Data)
			}
			for _, point := range sum.DataPoints {
				key := collectorCursorDecisionKey{}
				for _, kv := range point.Attributes.ToSlice() {
					switch string(kv.Key) {
					case MetricDimensionCollectorKind:
						key.collectorKind = kv.Value.AsString()
					case MetricDimensionOutcome:
						key.outcome = kv.Value.AsString()
					default:
						t.Fatalf("unexpected label %q on collector cursor decisions counter", kv.Key)
					}
				}
				out[key] += point.Value
			}
		}
	}
	return out
}

func TestCollectorCursorOutcomeIsClosed(t *testing.T) {
	t.Parallel()

	outcomes := CollectorCursorOutcomes()
	want := []string{
		CollectorCursorOutcomeInjected,
		CollectorCursorOutcomeMiss,
		CollectorCursorOutcomeAdvanced,
		CollectorCursorOutcomeUnchangedShortCircuit,
		CollectorCursorOutcomeHeld,
		CollectorCursorOutcomeCASConflict,
		CollectorCursorOutcomeInvalidCursor,
		CollectorCursorOutcomeOther,
	}
	if len(outcomes) != len(want) {
		t.Fatalf("len(CollectorCursorOutcomes()) = %d, want %d", len(outcomes), len(want))
	}
	for i := range want {
		if outcomes[i] != want[i] {
			t.Fatalf("CollectorCursorOutcomes()[%d] = %q, want %q", i, outcomes[i], want[i])
		}
		if got := CollectorCursorOutcome(outcomes[i]); got != outcomes[i] {
			t.Fatalf("CollectorCursorOutcome(%q) = %q, want unchanged", outcomes[i], got)
		}
	}
	for _, unknown := range []string{"", "INJECTED", "scope-1", "W/\"etag\""} {
		if got := CollectorCursorOutcome(unknown); got != CollectorCursorOutcomeOther {
			t.Fatalf("CollectorCursorOutcome(%q) = %q, want %q", unknown, got, CollectorCursorOutcomeOther)
		}
	}
	outcomes[0] = "mutated"
	if CollectorCursorOutcomes()[0] == "mutated" {
		t.Fatal("CollectorCursorOutcomes returned backing array, want a copy")
	}
}

func TestCollectorCursorKindMatchesAllScopeKinds(t *testing.T) {
	t.Parallel()

	for _, kind := range scope.AllCollectorKinds() {
		if got := CollectorCursorKind(string(kind)); got != string(kind) {
			t.Fatalf("CollectorCursorKind(%q) = %q, want %q", kind, got, kind)
		}
	}
	for _, unknown := range []string{"", "repo", "hosted_vendor", "scope://arbitrary", "instance-1"} {
		if got := CollectorCursorKind(unknown); got != GenerationCollectorKindOther {
			t.Fatalf("CollectorCursorKind(%q) = %q, want %q", unknown, got, GenerationCollectorKindOther)
		}
	}
}

func TestRecordCollectorCursorDecisionEmitsClosedLabels(t *testing.T) {
	t.Parallel()

	inst, reader := newCollectorCursorInstruments(t)
	ctx := context.Background()

	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorTerraformState), CollectorCursorOutcomeInjected)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorTerraformState), CollectorCursorOutcomeUnchangedShortCircuit)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeMiss)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeAdvanced)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeHeld)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeCASConflict)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeInvalidCursor)

	got := readCollectorCursorDecisions(t, reader)
	want := map[collectorCursorDecisionKey]int64{
		{"terraform_state", CollectorCursorOutcomeInjected}:              1,
		{"terraform_state", CollectorCursorOutcomeUnchangedShortCircuit}: 1,
		{"jira", CollectorCursorOutcomeMiss}:                             1,
		{"jira", CollectorCursorOutcomeAdvanced}:                         1,
		{"jira", CollectorCursorOutcomeHeld}:                             1,
		{"jira", CollectorCursorOutcomeCASConflict}:                      1,
		{"jira", CollectorCursorOutcomeInvalidCursor}:                    1,
	}
	if len(got) != len(want) {
		t.Fatalf("series = %v, want %v", got, want)
	}
	for key, wantVal := range want {
		if got[key] != wantVal {
			t.Fatalf("%+v = %d, want %d (all: %v)", key, got[key], wantVal, got)
		}
	}
}

func TestRecordCollectorCursorDecisionLabelSetIsBounded(t *testing.T) {
	t.Parallel()

	inst, reader := newCollectorCursorInstruments(t)
	ctx := context.Background()
	for i := range 500 {
		inst.RecordCollectorCursorDecision(
			ctx,
			fmt.Sprintf("scope-id-%d", i),
			fmt.Sprintf("W/\"etag-%d\"", i),
		)
	}

	got := readCollectorCursorDecisions(t, reader)
	wantKey := collectorCursorDecisionKey{
		collectorKind: GenerationCollectorKindOther,
		outcome:       CollectorCursorOutcomeOther,
	}
	if len(got) != 1 || got[wantKey] != 500 {
		t.Fatalf("hostile inputs produced %v, want single folded series {%+v: 500}", got, wantKey)
	}
}

func TestRecordCollectorCursorDecisionNilSafe(t *testing.T) {
	t.Parallel()

	var nilInst *Instruments
	nilInst.RecordCollectorCursorDecision(context.Background(), "jira", CollectorCursorOutcomeInjected)
	(&Instruments{}).RecordCollectorCursorDecision(context.Background(), "jira", CollectorCursorOutcomeInjected)
}

// --- Consolidated from instruments_collector_instance_projection_test.go (issue #13610). ---

// projectionRepairPoints collects one #11715 metric as outcome -> value. A gauge
// is keyed by the empty string.
func projectionRepairPoints(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := make(map[string]int64)
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != name {
				continue
			}
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, point := range data.DataPoints {
					value, _ := point.Attributes.Value(AttrOutcome("").Key)
					points[value.AsString()] += point.Value
				}
			case metricdata.Gauge[int64]:
				for _, point := range data.DataPoints {
					if point.Attributes.Len() != 0 {
						t.Fatalf("%s carries attributes %v, want none", name, point.Attributes)
					}
					points[""] = point.Value
				}
			default:
				t.Fatalf("%s data = %T, want an int64 sum or gauge", name, m.Data)
			}
		}
	}
	return points
}

// TestCollectorInstanceProjectionRepairRecordsPassRowsAndBacklog pins the
// #11715 repair signals: one pass counter by closed outcome, one row counter
// split into repaired, raced, and suppressed, and a gauge of enabled live rows
// still not current.
func TestCollectorInstanceProjectionRepairRecordsPassRowsAndBacklog(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	ctx := context.Background()
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 3, 1, 2, 1, 4)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 0, 0, 0, 0, 0)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairError, 2, 0, 0, 7, 5)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairCanceled, 1, 0, 1, 9, 6)

	passes := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_repair_passes_total")
	if passes["success"] != 2 || passes["error"] != 1 || passes["canceled"] != 1 || len(passes) != 3 {
		t.Fatalf("passes = %v, want success=2 error=1 canceled=1", passes)
	}
	rows := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_repair_rows_total")
	if rows["repaired"] != 6 || rows["raced"] != 1 || rows["suppressed"] != 3 || len(rows) != 3 {
		t.Fatalf("rows = %v, want repaired=6 raced=1 suppressed=3 and no other outcome", rows)
	}
	// The gauge holds the last successful pass's value; an error or canceled
	// pass does not overwrite it, because it did not measure the backlog.
	backlog := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_not_current_rows")
	if got, ok := backlog[""]; !ok || got != 0 {
		t.Fatalf("not current gauge = %v, want 0 from the last successful pass", backlog)
	}
	acked := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_acked_disabled_not_current_rows")
	if got, ok := acked[""]; !ok || got != 0 || len(acked) != 1 {
		t.Fatalf("acked disabled not current gauge = %v, want one unlabeled 0 from the last successful pass", acked)
	}
}

// TestCollectorInstanceProjectionAckedDisabledNotCurrentGauge pins the #11755
// gauge of disabled or deactivated rows the satellite acknowledgements reader
// still refuses: it follows the not-current gauge's rule, recorded on a
// successful pass only, unlabeled, holding the last measured value across
// failed and canceled passes, and absent until a pass succeeds.
func TestCollectorInstanceProjectionAckedDisabledNotCurrentGauge(t *testing.T) {
	t.Parallel()

	const name = "eshu_dp_collector_instance_projection_acked_disabled_not_current_rows"
	instruments, reader := testBaselineInstruments(t)
	ctx := context.Background()
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairError, 0, 0, 0, 0, 8)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairCanceled, 0, 0, 0, 0, 8)
	if points := projectionRepairPoints(t, reader, name); len(points) != 0 {
		t.Fatalf("gauge = %v after only failed and canceled passes, want no measurement", points)
	}
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 2, 0, 1, 0, 3)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairError, 0, 0, 0, 0, 9)
	if points := projectionRepairPoints(t, reader, name); len(points) != 1 || points[""] != 3 {
		t.Fatalf("gauge = %v, want the last successful pass's 3", points)
	}
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 0, 0, 0, 0, -2)
	if points := projectionRepairPoints(t, reader, name); len(points) != 1 || points[""] != 0 {
		t.Fatalf("gauge = %v, want a negative count clamped to 0", points)
	}
}

func TestCollectorInstanceProjectionRepairOutcomesAreClosed(t *testing.T) {
	t.Parallel()

	want := []string{"success", "error", "canceled"}
	got := CollectorInstanceProjectionRepairOutcomes()
	if !slices.Equal(got, want) {
		t.Fatalf("CollectorInstanceProjectionRepairOutcomes() = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if CollectorInstanceProjectionRepairOutcomes()[0] != "success" {
		t.Fatal("CollectorInstanceProjectionRepairOutcomes() returned the backing array")
	}
}

// TestCollectorInstanceProjectionRepairIsNilSafe: telemetry never fails a tick.
func TestCollectorInstanceProjectionRepairIsNilSafe(t *testing.T) {
	t.Parallel()

	var nilInstruments *Instruments
	nilInstruments.RecordCollectorInstanceProjectionRepair(context.Background(), CollectorInstanceProjectionRepairSuccess, 1, 1, 1, 1, 1)
	(&Instruments{}).RecordCollectorInstanceProjectionRepair(context.Background(), CollectorInstanceProjectionRepairSuccess, 1, 1, 1, 1, 1)
}

// --- Consolidated from instruments_discovery_failures_test.go (issue #13610). ---

// TestDiscoveryFailureInstrumentsDescribeTheirLabels pins #8084: both
// discovery failure instruments are registered with a description that names
// the operation label. The description is what a metrics backend shows an
// operator; the docs rows carry the list and mint values and the mint-only
// reset.
func TestDiscoveryFailureInstrumentsDescribeTheirLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("discovery-failures-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	attrs := metric.WithAttributes(AttrCollectorKind("git"), AttrOperation("mint"))
	inst.CollectorDiscoverySkippedCycles.Add(ctx, 1, attrs)
	inst.CollectorDiscoveryConsecutiveFailures.Record(ctx, 1, attrs)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	descriptions := map[string]string{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			descriptions[m.Name] = m.Description
		}
	}
	for name, want := range map[string]string{
		"eshu_dp_collector_discovery_skipped_cycles_total": "Total collector discovery cycles skipped after a retryable source failure instead of exiting the process, by collector_kind, operation and bounded failure_class",
		"eshu_dp_collector_discovery_consecutive_failures": "Consecutive collector discovery cycles that ended in a retryable failure, by collector_kind and operation; 0 after a successful selection",
	} {
		description, ok := descriptions[name]
		if !ok {
			t.Fatalf("metric %s not registered", name)
		}
		if description != want {
			t.Fatalf("%s description = %q, want %q", name, description, want)
		}
	}
}

// --- Consolidated from instruments_ingestion_claim_fence_test.go (issue #13610). ---

// TestIngestionClaimFenceSpanRegistered pins the claim-plane commit fence
// span name (#9376 D9) in the frozen span registry.
func TestIngestionClaimFenceSpanRegistered(t *testing.T) {
	t.Parallel()

	if SpanIngestionCommitClaimFence != "ingestion.commit.claim_fence" {
		t.Fatalf("SpanIngestionCommitClaimFence = %q", SpanIngestionCommitClaimFence)
	}
	if !slices.Contains(SpanNames(), SpanIngestionCommitClaimFence) {
		t.Fatalf("SpanNames() missing %q", SpanIngestionCommitClaimFence)
	}
}

// TestIngestionClaimFenceInstrumentsExportBoundedLabels records through the
// registered instruments and reads them back: the rejection counter carries
// only reason, the re-pin counter only outcome, the slack histogram no label
// and seconds as its unit. No claim, generation, or scope id is a label.
func TestIngestionClaimFenceInstrumentsExportBoundedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("claim-fence-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.IngestionClaimFenceRejections.Add(ctx, 1, metric.WithAttributes(attribute.String(MetricDimensionReason, "fence_token")))
	inst.IngestionCommitRepins.Add(ctx, 1, metric.WithAttributes(attribute.String(MetricDimensionOutcome, "ok")))
	inst.IngestionCommitPinSlack.Record(ctx, 42.5)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	found := map[string]metricdata.Metrics{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			found[m.Name] = m
		}
	}
	for name, wantKeys := range map[string][]string{
		"eshu_dp_ingestion_claim_fence_rejections_total": {"reason"},
		"eshu_dp_ingestion_commit_repins_total":          {"outcome"},
	} {
		m, ok := found[name]
		if !ok {
			t.Fatalf("metric %s not exported", name)
		}
		sum, ok := m.Data.(metricdata.Sum[int64])
		if !ok || !sum.IsMonotonic || len(sum.DataPoints) != 1 {
			t.Fatalf("%s data = %#v, want one monotonic int64 sum point", name, m.Data)
		}
		var keys []string
		for _, kv := range sum.DataPoints[0].Attributes.ToSlice() {
			keys = append(keys, string(kv.Key))
		}
		sort.Strings(keys)
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("%s label keys = %v, want %v", name, keys, wantKeys)
		}
	}
	slack, ok := found["eshu_dp_ingestion_commit_pin_slack_seconds"]
	if !ok {
		t.Fatal("eshu_dp_ingestion_commit_pin_slack_seconds not exported")
	}
	if slack.Unit != "s" {
		t.Fatalf("slack unit = %q, want s", slack.Unit)
	}
	hist, ok := slack.Data.(metricdata.Histogram[float64])
	if !ok || len(hist.DataPoints) != 1 || hist.DataPoints[0].Attributes.Len() != 0 {
		t.Fatalf("slack data = %#v, want one unlabeled float64 histogram point", slack.Data)
	}
}

// --- Consolidated from instruments_media_transcript_test.go (issue #13610). ---

func TestMediaTranscriptEngineSignalsAreRegistered(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := NewInstruments(provider.Meter("media-transcript-engine-contract"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	instruments.MediaTranscriptEngineRuns.Add(t.Context(), 1)
	instruments.MediaTranscriptEngineDuration.Record(t.Context(), 4.2)
	instruments.MediaTranscriptEngineSegments.Add(t.Context(), 3)

	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &metrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	want := map[string]bool{
		"eshu_dp_media_transcript_engine_runs_total":       false,
		"eshu_dp_media_transcript_engine_duration_seconds": false,
		"eshu_dp_media_transcript_engine_segments_total":   false,
	}
	for _, scope := range metrics.ScopeMetrics {
		for _, measured := range scope.Metrics {
			if _, ok := want[measured.Name]; ok {
				want[measured.Name] = true
			}
		}
	}
	for name, registered := range want {
		if !registered {
			t.Errorf("metric %q was not emitted", name)
		}
	}
	if SpanMediaTranscriptEngineRun != "media.transcript_engine.run" {
		t.Fatalf("SpanMediaTranscriptEngineRun = %q", SpanMediaTranscriptEngineRun)
	}
}

// --- Consolidated from instruments_repository_selection_test.go (issue #13610). ---

func TestRepositorySelectionInstrumentsRegisterClosedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("repository-selection-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.RepositorySelectionEvaluations.Add(ctx, 1, metric.WithAttributes(
		AttrCollectorKind("git"), AttrSelectorKind(RepositorySelectionSelectorKindGitHubOrg),
		AttrOutcome(RepositorySelectionOutcomeEvaluated),
	))
	inst.RepositorySelectionScopes.Record(ctx, 25, metric.WithAttributes(
		AttrCollectorKind("git"), AttrState(RepositorySelectionStateNotListedPending),
	))
	inst.RepositorySelectionObservationsDeleted.Add(ctx, 1203, metric.WithAttributes(AttrCollectorKind("git")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	seen := map[string]bool{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			seen[m.Name] = true
		}
	}
	for _, name := range []string{
		"eshu_dp_collector_repository_selection_evaluations_total",
		"eshu_dp_collector_repository_selection_scopes",
		"eshu_dp_collector_repository_selection_observations_deleted_total",
	} {
		if !seen[name] {
			t.Fatalf("metric %s not collected; collected %v", name, seen)
		}
	}

	outcomes := []string{
		RepositorySelectionOutcomeEvaluated,
		RepositorySelectionOutcomeListingTruncated,
		RepositorySelectionOutcomeGuardTripped,
		RepositorySelectionOutcomeStoreError,
	}
	if want := []string{"evaluated", "listing_truncated", "guard_tripped", "store_error"}; !slices.Equal(outcomes, want) {
		t.Fatalf("outcomes = %v, want %v", outcomes, want)
	}
	kinds := []string{RepositorySelectionSelectorKindGitHubOrg, RepositorySelectionSelectorKindExplicit, RepositorySelectionSelectorKindGitLabGroup}
	if want := []string{"github_org", "explicit", "gitlab_group"}; !slices.Equal(kinds, want) {
		t.Fatalf("selector kinds = %v, want %v", kinds, want)
	}
	listingOutcomes := []string{
		RepositoryListingOutcomeSuccess,
		RepositoryListingOutcomeRetried,
		RepositoryListingOutcomeRateLimited,
		RepositoryListingOutcomeHTTPError,
		RepositoryListingOutcomeTransportError,
		RepositoryListingOutcomeDecodeError,
	}
	if want := []string{"success", "retried", "rate_limited", "http_error", "transport_error", "decode_error"}; !slices.Equal(listingOutcomes, want) {
		t.Fatalf("listing outcomes = %v, want %v", listingOutcomes, want)
	}
	if got := AttrSelectorKind("explicit"); string(got.Key) != "selector_kind" {
		t.Fatalf("AttrSelectorKind key = %q, want selector_kind", got.Key)
	}
	states := []string{
		RepositorySelectionStateSelected,
		RepositorySelectionStateNotListedPending,
		RepositorySelectionStateNotListed,
		RepositorySelectionStateArchivedExcluded,
		RepositorySelectionStateRuleExcluded,
	}
	if want := []string{"selected", "not_listed_pending", "not_listed", "archived_excluded", "rule_excluded"}; !slices.Equal(states, want) {
		t.Fatalf("states = %v, want %v", states, want)
	}
}

// --- Consolidated from instruments_source_consult_test.go (issue #13610). ---

// TestSourceConsultDurationRegistersWithAlertEdgeBuckets pins the #10882
// consult-duration histogram: NewInstruments registers it, and its second-scale
// boundaries put a bucket edge exactly on the 100 ms enablement gate so the
// gate is readable from the exported buckets, and run to seconds so a stuck
// consult does not land in +Inf.
func TestSourceConsultDurationRegistersWithAlertEdgeBuckets(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.ReducerAdmissionSourceConsultDuration == nil {
		t.Fatal("ReducerAdmissionSourceConsultDuration not registered")
	}
	ctx := context.Background()
	instruments.ReducerAdmissionSourceConsultDuration.Record(ctx, 0.09, metric.WithAttributes(
		AttrSourceSystem("git"), AttrOutcome("ok")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_reducer_admission_source_consult_duration_seconds" {
				continue
			}
			histogram, ok := m.Data.(metricdata.Histogram[float64])
			if !ok || len(histogram.DataPoints) != 1 {
				t.Fatalf("histogram data = %#v, want one float64 data point", m.Data)
			}
			bounds := histogram.DataPoints[0].Bounds
			var hasAlertEdge bool
			for _, b := range bounds {
				if b == 0.1 {
					hasAlertEdge = true
				}
			}
			if !hasAlertEdge {
				t.Fatalf("bounds = %v, want a bucket edge at 0.1 (the enablement gate)", bounds)
			}
			if bounds[0] > 0.005 || bounds[len(bounds)-1] < 5 {
				t.Fatalf("bounds = %v, want from <=5ms to >=5s", bounds)
			}
			return
		}
	}
	t.Fatal("eshu_dp_reducer_admission_source_consult_duration_seconds not emitted")
}
