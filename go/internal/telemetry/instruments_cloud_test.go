// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated test coverage for the cloud domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_aws_carry_forward_test.go (issue #13610). ---

// TestAWSCarryForwardAgeHistogramIsRegisteredWithTheContractBuckets is proof
// P8: the #12471 carry-age histogram is registered under its contract name,
// carries the 1h..30d second buckets, and keeps failure_class and outcome as
// its only labels.
func TestAWSCarryForwardAgeHistogramIsRegisteredWithTheContractBuckets(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("aws-carry-age"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.AWSCarryForwardAge == nil {
		t.Fatal("AWSCarryForwardAge was not registered")
	}
	ctx := context.Background()
	inst.AWSCarryForwardAge.Record(ctx, 90000, metric.WithAttributes(AttrFailureClass("throttled"), AttrOutcome("expired")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var found *metricdata.Histogram[float64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != contract.MetricAWSCarryForwardAge {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("%s data = %T, want a float64 histogram", m.Name, m.Data)
			}
			if m.Unit != "s" {
				t.Fatalf("%s unit = %q, want s", m.Name, m.Unit)
			}
			found = &hist
		}
	}
	if found == nil || len(found.DataPoints) != 1 {
		t.Fatalf("age histogram = %+v, want one data point", found)
	}
	wantBuckets := []float64{3600, 10800, 21600, 43200, 86400, 172800, 259200, 604800, 1209600, 2592000}
	if got := found.DataPoints[0].Bounds; !slices.Equal(got, wantBuckets) {
		t.Fatalf("bucket bounds = %v, want 1h,3h,6h,12h,24h,48h,72h,7d,14d,30d in seconds %v", got, wantBuckets)
	}
	if !slices.Equal(AWSCarryForwardAgeBuckets, wantBuckets) {
		t.Fatalf("AWSCarryForwardAgeBuckets = %v, want %v", AWSCarryForwardAgeBuckets, wantBuckets)
	}
	if got := found.DataPoints[0].Attributes.Len(); got != 2 {
		t.Fatalf("age labels = %v, want failure_class and outcome only", found.DataPoints[0].Attributes.ToSlice())
	}
}

// --- Consolidated from instruments_cicd_webhook_test.go (issue #13610). ---

func TestCICDWebhookSignalsAreRegistered(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := NewInstruments(provider.Meter("cicd-webhook-contract"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	instruments.CICDRunWebhookLag.Record(t.Context(), 2.5)
	instruments.CICDRunWebhookHandoffs.Add(t.Context(), 1)
	instruments.CICDRunPollFallback.Add(t.Context(), 1)

	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &metrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	want := map[string]bool{
		"eshu_dp_ci_cd_run_webhook_lag_seconds":    false,
		"eshu_dp_ci_cd_run_webhook_handoffs_total": false,
		"eshu_dp_ci_cd_run_poll_fallback_total":    false,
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
}

// --- Consolidated from instruments_cloud_security_finding_test.go (issue #13610). ---

// TestCloudSecurityFindingSliceSkippedWarningsRegistered proves NewInstruments
// registers eshu_dp_cloud_security_finding_slice_skipped_warnings_total (#12538)
// as an int64 counter that exports one point per service label.
func TestCloudSecurityFindingSliceSkippedWarningsRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.CloudSecurityFindingSliceSkippedWarnings == nil {
		t.Fatal("CloudSecurityFindingSliceSkippedWarnings counter not registered")
	}
	ctx := context.Background()
	instruments.CloudSecurityFindingSliceSkippedWarnings.Add(ctx, 2,
		metric.WithAttributes(attribute.String(MetricDimensionService, "inspector2")))
	instruments.CloudSecurityFindingSliceSkippedWarnings.Add(ctx, 1,
		metric.WithAttributes(attribute.String(MetricDimensionService, "securityhub")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cloud_security_finding_slice_skipped_warnings_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("%s data = %T (monotonic %v), want a monotonic int64 sum", m.Name, m.Data, ok && sum.IsMonotonic)
			}
			for _, point := range sum.DataPoints {
				service, _ := point.Attributes.Value(attribute.Key(MetricDimensionService))
				got[service.AsString()] += point.Value
			}
		}
	}
	if got["inspector2"] != 2 || got["securityhub"] != 1 || len(got) != 2 {
		t.Fatalf("points by service = %v, want map[inspector2:2 securityhub:1]", got)
	}
}

// TestTransientTAWarningsExcludedRegistered proves NewInstruments registers
// eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total
// (#12523) as an int64 counter that exports one point per service and
// error_class pair.
func TestTransientTAWarningsExcludedRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.CloudSecurityFindingTransientTAWarningsExcluded == nil {
		t.Fatal("CloudSecurityFindingTransientTAWarningsExcluded counter not registered")
	}
	ctx := context.Background()
	instruments.CloudSecurityFindingTransientTAWarningsExcluded.Add(ctx, 1,
		metric.WithAttributes(AttrService("trustedadvisor"), AttrErrorClass("throttled")))
	instruments.CloudSecurityFindingTransientTAWarningsExcluded.Add(ctx, 2,
		metric.WithAttributes(AttrService("trustedadvisor"), AttrErrorClass("network_timeout")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("%s data = %T (monotonic %v), want a monotonic int64 sum", m.Name, m.Data, ok && sum.IsMonotonic)
			}
			for _, point := range sum.DataPoints {
				service, _ := point.Attributes.Value(attribute.Key(MetricDimensionService))
				class, _ := point.Attributes.Value(attribute.Key(MetricDimensionErrorClass))
				got[service.AsString()+"/"+class.AsString()] += point.Value
			}
		}
	}
	want := map[string]int64{"trustedadvisor/throttled": 1, "trustedadvisor/network_timeout": 2}
	if len(got) != len(want) {
		t.Fatalf("points = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("points = %v, want %v", got, want)
		}
	}
}

// --- Consolidated from instruments_crossplane_package_test.go (issue #13610). ---

// TestCrossplanePackageResolutionCounterIsRegisteredAndLabeledByOutcome pins
// the eshu_dp_crossplane_package_resolution_total registration (issue #12641):
// the counter exists under its documented name and keeps one series per
// outcome, so an operator can tell unresolved packages from ambiguous ones.
func TestCrossplanePackageResolutionCounterIsRegisteredAndLabeledByOutcome(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.CrossplanePackageResolution == nil {
		t.Fatal("CrossplanePackageResolution counter was not registered")
	}

	ctx := context.Background()
	inst.CrossplanePackageResolution.Add(ctx, 3, metric.WithAttributes(AttrOutcome("linked")))
	inst.CrossplanePackageResolution.Add(ctx, 2, metric.WithAttributes(AttrOutcome("unresolved")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	const name = "eshu_dp_crossplane_package_resolution_total"
	for outcome, want := range map[string]int64{"linked": 3, "unresolved": 2} {
		got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionOutcome: outcome})
		if got != want {
			t.Errorf("%s{outcome=%q} = %d, want %d", name, outcome, got, want)
		}
	}
}

// --- Consolidated from instruments_secretsiam_outcomes_test.go (issue #13610). ---

// TestSecretsIAMAWSIdentityOutcomesRegistered proves the direct AWS
// identity outcome counter is wired into NewInstruments and emits only the
// bounded outcome label, so the secrets/IAM trust-chain handler's direct
// (no-Vault) IRSA signal cannot silently go missing or widen cardinality.
func TestSecretsIAMAWSIdentityOutcomesRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("secretsiam-outcomes"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SecretsIAMAWSIdentityOutcomes == nil {
		t.Fatal("SecretsIAMAWSIdentityOutcomes is nil after NewInstruments")
	}

	ctx := context.Background()
	inst.SecretsIAMAWSIdentityOutcomes.Add(ctx, 2, metric.WithAttributes(AttrOutcome("direct_exact")))
	inst.SecretsIAMAWSIdentityOutcomes.Add(ctx, 1, metric.WithAttributes(AttrOutcome("missing_iam_principal")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_secrets_iam_aws_identity_outcomes_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, point := range sum.DataPoints {
				for _, kv := range point.Attributes.ToSlice() {
					if string(kv.Key) != MetricDimensionOutcome {
						t.Fatalf("unexpected label %q on secrets/IAM AWS identity outcomes counter", kv.Key)
					}
					got[kv.Value.AsString()] += point.Value
				}
			}
		}
	}
	want := map[string]int64{"direct_exact": 2, "missing_iam_principal": 1}
	if len(got) != len(want) {
		t.Fatalf("outcomes = %v, want %v", got, want)
	}
	for outcome, wantValue := range want {
		if got[outcome] != wantValue {
			t.Fatalf("outcome %q = %d, want %d (all %v)", outcome, got[outcome], wantValue, got)
		}
	}
}

// --- Consolidated from instruments_security_alert_query_test.go (issue #13610). ---

// TestSecurityAlertEmptyAnswersCounterRecordsUnknownMembership proves the
// empty-answer counter carries the host_scope_membership_unknown reason:
// the registered instrument description names the token operators read,
// and an Add through the registered counter with that reason lands in the
// export. No test compares the description against the classifier's closed
// reason set; the pinned-set and OpenAPI enum tests keep the classifier set
// and the published enum in lockstep.
func TestSecurityAlertEmptyAnswersCounterRecordsUnknownMembership(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	const metricName = "eshu_dp_query_security_alert_empty_answers_total"

	ctx := context.Background()
	inst.QuerySecurityAlertEmptyAnswers.Add(ctx, 1, metric.WithAttributes(
		AttrCoverageState("not_configured"),
		AttrReason("host_scope_membership_unknown"),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	description := ""
	found := false
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == metricName {
				description = m.Description
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("metric %s not exported", metricName)
	}
	// The description is the reason vocabulary operators read: it must
	// name the satellite-membership reason.
	if !strings.Contains(description, "host_scope_membership_unknown") {
		t.Fatalf("metric %s description %q does not name host_scope_membership_unknown", metricName, description)
	}
	want := map[string]string{
		MetricDimensionCoverageState: "not_configured",
		MetricDimensionReason:        "host_scope_membership_unknown",
	}
	if got := searchIndexCounterValue(t, rm, metricName, want); got != 1 {
		t.Fatalf("empty answers counter = %d, want 1", got)
	}
}

// --- Consolidated from instruments_terraform_backend_canonical_test.go (issue #13610). ---

// TestTerraformBackendCanonicalReadDurationIsRegistered pins the #8875
// observational sensor: the canonical terraform-backends reader (and its
// filtered sibling sharing the migration-273 hot arm) must record every call
// through a dedicated duration histogram, labeled by read, caller (#10102),
// and outcome. The 15.3 s production baseline must
// land in a finite bucket at or below 300 s, not in +Inf, so a regression
// from seconds to tens of seconds stays visible week-over-week.
func TestTerraformBackendCanonicalReadDurationIsRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("terraform-backend-canonical-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.TerraformBackendCanonicalReadDuration.Record(ctx, 15.3)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var point *metricdata.HistogramDataPoint[float64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_terraform_backend_canonical_read_duration_seconds" {
				continue
			}
			data, ok := m.Data.(metricdata.Histogram[float64])
			if !ok || len(data.DataPoints) != 1 {
				t.Fatalf("%s data = %T, want one histogram point", m.Name, m.Data)
			}
			point = &data.DataPoints[0]
		}
	}
	if point == nil {
		t.Fatal("eshu_dp_terraform_backend_canonical_read_duration_seconds was not exported")
	}
	documented := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	if !slices.Equal(point.Bounds, documented) {
		t.Fatalf("bounds = %v, want the postgres-query-seconds set %v", point.Bounds, documented)
	}
	for i, upper := range point.Bounds {
		if 15.3 <= upper {
			if point.BucketCounts[i] != 1 {
				t.Fatalf("bucket <= %v count = %d, want the 15.3 s read there", upper, point.BucketCounts[i])
			}
			return
		}
	}
	t.Fatalf("15.3 s fell in +Inf; bounds = %v", point.Bounds)
}

// --- Consolidated from instruments_terraform_remote_state_test.go (issue #13610). ---

// TestTerraformRemoteStateResolutionCounterIsLabeledByDirectionAndOutcome
// pins eshu_dp_terraform_remote_state_resolution_total (issue #12701): one
// series per (direction, outcome), so an operator can tell reader-side
// (forward) from owner-side (reverse) resolution and linked from ambiguous.
func TestTerraformRemoteStateResolutionCounterIsLabeledByDirectionAndOutcome(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.TerraformRemoteStateResolution == nil {
		t.Fatal("TerraformRemoteStateResolution counter was not registered")
	}

	ctx := context.Background()
	inst.TerraformRemoteStateResolution.Add(ctx, 3, metric.WithAttributes(AttrDirection("forward"), AttrOutcome("linked")))
	inst.TerraformRemoteStateResolution.Add(ctx, 2, metric.WithAttributes(AttrDirection("reverse"), AttrOutcome("ambiguous")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	const name = "eshu_dp_terraform_remote_state_resolution_total"
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionDirection: "forward", MetricDimensionOutcome: "linked"}); got != 3 {
		t.Errorf("%s{forward,linked} = %d, want 3", name, got)
	}
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionDirection: "reverse", MetricDimensionOutcome: "ambiguous"}); got != 2 {
		t.Errorf("%s{reverse,ambiguous} = %d, want 2", name, got)
	}
}

// TestRelationshipGenerationRetractionsCounterIsLabeledByKind pins
// eshu_dp_relationship_generation_retractions_total (issue #12724): one
// series per kind, so an operator can tell deleted evidence from pruned
// resolutions and reopened retract intents.
func TestRelationshipGenerationRetractionsCounterIsLabeledByKind(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.RelationshipGenerationRetractions == nil {
		t.Fatal("RelationshipGenerationRetractions counter was not registered")
	}
	ctx := context.Background()
	inst.RelationshipGenerationRetractions.Add(ctx, 4, metric.WithAttributes(AttrKind("remote_state_evidence_deleted")))
	inst.RelationshipGenerationRetractions.Add(ctx, 1, metric.WithAttributes(AttrKind("retract_reopened")))
	inst.RelationshipGenerationRetractions.Add(ctx, 3, metric.WithAttributes(AttrKind("terraform_module_source_evidence_deleted")))
	inst.RelationshipGenerationRetractions.Add(ctx, 2, metric.WithAttributes(AttrKind("orphaned_superseded_cross_repo_retracted")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	const name = "eshu_dp_relationship_generation_retractions_total"
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionKind: "remote_state_evidence_deleted"}); got != 4 {
		t.Errorf("%s{remote_state_evidence_deleted} = %d, want 4", name, got)
	}
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionKind: "retract_reopened"}); got != 1 {
		t.Errorf("%s{retract_reopened} = %d, want 1", name, got)
	}
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionKind: "terraform_module_source_evidence_deleted"}); got != 3 {
		t.Errorf("%s{terraform_module_source_evidence_deleted} = %d, want 3", name, got)
	}
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionKind: "orphaned_superseded_cross_repo_retracted"}); got != 2 {
		t.Errorf("%s{orphaned_superseded_cross_repo_retracted} = %d, want 2", name, got)
	}
}

// --- Consolidated from instruments_terraform_tracks_state_test.go (issue #13610). ---

func TestCanonicalTerraformTracksStateSkippedInstrumentRegistered(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })

	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.CanonicalTerraformTracksStateSkipped == nil {
		t.Fatal("CanonicalTerraformTracksStateSkipped is nil")
	}

	reasons := []string{
		"resolver_not_wired",
		"blank_backend_uid",
		"no_owner",
		"ambiguous_owner",
		"blank_backend_identity",
		"transient_failure",
		"unresolved_ownership",
	}
	for _, reason := range reasons {
		inst.CanonicalTerraformTracksStateSkipped.Add(ctx, 1, metric.WithAttributes(AttrReason(reason)))
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, reason := range reasons {
		got := int64CounterValue(t, rm, "eshu_dp_canonical_terraform_tracks_state_skipped_total", map[string]string{
			MetricDimensionReason: reason,
		})
		if got != 1 {
			t.Fatalf("counter for reason=%q = %d, want 1", reason, got)
		}
	}
}
