// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// taBudgetExhaustedEnvelope builds a TA warning whose provider error code is
// ClaimBudgetExhausted, classed network_timeout by the collector.
func taBudgetExhaustedEnvelope(factID string) facts.Envelope {
	env := warningEnvelope(factID, "trustedadvisor", "loader_failed", "network_timeout")
	env.Payload["attributes"] = map[string]any{
		"effect": "loader-failed", "error_code": "ClaimBudgetExhausted",
	}
	return env
}

// requireTAKept fails unless the pass left Trusted Advisor checks and
// resources untouched: no graph retract and no store replacement.
func requireTAKept(t *testing.T, run warningRun, checks *stubTAChecksStore, resources *stubTAResourcesStore) {
	t.Helper()
	if len(run.writer.taRetracts) != 0 || len(checks.writes) != 0 || len(resources.writes) != 0 {
		t.Fatalf("TA touched: retracts=%v checkWrites=%d resourceWrites=%d, want kept",
			run.writer.taRetracts, len(checks.writes), len(resources.writes))
	}
}

// requireTARetracted fails unless the pass retracted Trusted Advisor checks
// and replaced both TA stores with one complete empty generation.
func requireTARetracted(t *testing.T, run warningRun, checks *stubTAChecksStore, resources *stubTAResourcesStore) {
	t.Helper()
	if len(run.writer.taRetracts) != 1 || len(run.writer.taRetracts[0]) != 0 {
		t.Fatalf("TA retracts = %v, want one retract with no active UIDs", run.writer.taRetracts)
	}
	if len(checks.writes) != 1 || !checks.writes[0].Complete || len(checks.writes[0].Rows) != 0 {
		t.Fatalf("TA check writes = %+v, want one complete empty write", checks.writes)
	}
	if len(resources.writes) != 1 || !resources.writes[0].Complete || len(resources.writes[0].Rows) != 0 {
		t.Fatalf("TA resource writes = %+v, want one complete empty write", resources.writes)
	}
}

// TestTransientTAWarningCoverage proves the #12523 OPTION_A ruling: a
// transient Trusted Advisor warning (throttled or network_timeout, including
// ClaimBudgetExhausted) is not retraction coverage, while every other TA
// warning class retracts prior TA checks and resources.
func TestTransientTAWarningCoverage(t *testing.T) {
	t.Parallel()

	org := func() facts.Envelope { return warningResourceEnvelope("org-1", "aws_organizations_account") }

	t.Run("unsliced throttled only keeps TA", func(t *testing.T) {
		t.Parallel()
		run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
			org(), warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled"),
		})
		requireTAKept(t, run, checks, resources)
		requireNoRetraction(t, run)
	})
	t.Run("unsliced network_timeout claim budget only keeps TA", func(t *testing.T) {
		t.Parallel()
		run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
			org(), taBudgetExhaustedEnvelope("w-ta"),
		})
		requireTAKept(t, run, checks, resources)
		requireNoRetraction(t, run)
	})
	t.Run("unsliced transient only is an empty generation for findings", func(t *testing.T) {
		t.Parallel()
		// No other evidence: like main before #12523, the pass is the empty
		// generation and retracts listed finding sources, but never TA.
		run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
			warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled"),
		})
		requireTAKept(t, run, checks, resources)
		if got, _ := run.retractedSources(); !slices.Equal(got, []string{"guardduty", "securityhub"}) {
			t.Fatalf("retracted sources = %v, want the empty-generation set from main", got)
		}
	})
	t.Run("unsliced not_found subscription warning retracts TA", func(t *testing.T) {
		t.Parallel()
		run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
			warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found"),
		})
		requireTARetracted(t, run, checks, resources)
	})
	t.Run("unsliced access denied retracts TA", func(t *testing.T) {
		t.Parallel()
		run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
			warningEnvelope("w-ta", "trustedadvisor", "permission_denied", "access_denied"),
		})
		requireTARetracted(t, run, checks, resources)
	})
	for _, order := range []string{"transient first", "covering first"} {
		t.Run("mixed "+order+" retracts TA", func(t *testing.T) {
			t.Parallel()
			transient := warningEnvelope("w-ta-t", "trustedadvisor", "loader_failed", "network_timeout")
			covering := warningEnvelope("w-ta-c", "trustedadvisor", "service_skipped", "not_found")
			envelopes := []facts.Envelope{transient, covering}
			if order == "covering first" {
				envelopes = []facts.Envelope{covering, transient}
			}
			run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, envelopes)
			requireTARetracted(t, run, checks, resources)
		})
	}
	t.Run("trustedadvisor slice transient only keeps TA", func(t *testing.T) {
		t.Parallel()
		const sliced = warningScopeID + ":trustedadvisor"
		run, checks, resources := reduceTAWarningGeneration(t, sliced, scopedEnvelopes(sliced, []facts.Envelope{
			warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled"),
		}))
		requireTAKept(t, run, checks, resources)
	})
	t.Run("trustedadvisor slice truly empty retracts TA", func(t *testing.T) {
		t.Parallel()
		const sliced = warningScopeID + ":trustedadvisor"
		run, checks, resources := reduceTAWarningGeneration(t, sliced, nil)
		requireTARetracted(t, run, checks, resources)
	})
	t.Run("trustedadvisor slice covering warning retracts TA", func(t *testing.T) {
		t.Parallel()
		const sliced = warningScopeID + ":trustedadvisor"
		run, checks, resources := reduceTAWarningGeneration(t, sliced, scopedEnvelopes(sliced, []facts.Envelope{
			warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found"),
		}))
		requireTARetracted(t, run, checks, resources)
	})
	t.Run("trustedadvisor slice TA facts win over transient warning", func(t *testing.T) {
		t.Parallel()
		const sliced = warningScopeID + ":trustedadvisor"
		run, checks, resources := reduceTAWarningGeneration(t, sliced, scopedEnvelopes(sliced, []facts.Envelope{
			taCheckEnvelope("ta-1", "dedup-kept"),
			warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled"),
		}))
		wantUID := ComputeTrustedAdvisorCheckUID(sliced, "aws", "dedup-kept")
		if len(run.writer.taRetracts) != 1 || len(run.writer.taRetracts[0]) != 1 || run.writer.taRetracts[0][0] != wantUID {
			t.Fatalf("TA retracts = %v, want one retract keeping %q", run.writer.taRetracts, wantUID)
		}
		if len(checks.writes) != 1 || len(checks.writes[0].Rows) != 1 {
			t.Fatalf("TA check writes = %+v, want one write with the present row", checks.writes)
		}
		if len(resources.writes) != 1 || len(resources.writes[0].Rows) != 0 || !resources.writes[0].Complete {
			t.Fatalf("TA resource writes = %+v, want one complete empty write", resources.writes)
		}
	})
}

// TestShouldPersistTAChecksWithTAResourcesTransient pins that a
// trustedadvisor slice with TA resources and a transient warning persists
// checks too, matching TA facts, so resources never replace while checks skip.
func TestShouldPersistTAChecksWithTAResourcesTransient(t *testing.T) {
	t.Parallel()

	withResources := batchServiceCoverage{
		serviceSlice: "trustedadvisor", hasTransientTAWarning: true, hasTAResources: true,
	}
	if !withResources.shouldPersistTAChecks() || !withResources.shouldPersistTAResources() {
		t.Fatal("TA resources + transient warning must persist both TA checks and resources")
	}
	transientOnly := batchServiceCoverage{
		serviceSlice: "trustedadvisor", hasTransientTAWarning: true,
	}
	if transientOnly.shouldPersistTAChecks() || transientOnly.shouldPersistTAResources() {
		t.Fatal("transient-only trustedadvisor slice must persist neither TA checks nor resources")
	}
}

// captureTALogRecords returns a drain for the TA retraction and transient
// exclusion records. A test that uses it cannot run parallel.
func captureTALogRecords(t *testing.T) func() []map[string]any {
	t.Helper()
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })
	return func() []map[string]any {
		capture.mu.Lock()
		defer capture.mu.Unlock()
		var out []map[string]any
		for _, record := range capture.records {
			if record.msg == "trusted advisor checks retracted" ||
				record.msg == "transient trusted advisor warning excluded from coverage" {
				attrs := map[string]any{"_msg": record.msg}
				maps.Copy(attrs, record.attrs)
				out = append(out, attrs)
			}
		}
		capture.records = nil
		return out
	}
}

// TestTARetractionLogCoverageReason proves the TA retraction record ranks
// facts above a warning, names the smallest covering warning, and that a
// transient warning logs its exclusion. It captures the default logger, so
// it cannot run parallel.
func TestTARetractionLogCoverageReason(t *testing.T) {
	records := captureTALogRecords(t)

	reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
		warningEnvelope("w-ta-c", "trustedadvisor", "service_skipped", "not_found"),
		warningEnvelope("w-ta-t", "trustedadvisor", "loader_failed", " Throttled "),
	})
	got := records()
	if len(got) != 2 {
		t.Fatalf("records = %v, want exclusion plus retraction", got)
	}
	var retract, excluded map[string]any
	for _, record := range got {
		switch record["_msg"] {
		case "trusted advisor checks retracted":
			retract = record
		case "transient trusted advisor warning excluded from coverage":
			excluded = record
		}
	}
	if retract["coverage_reason"] != "warning" || retract["warning_kind"] != "service_skipped" ||
		retract["error_class"] != "not_found" || retract["active_checks"] != int64(0) {
		t.Fatalf("retraction record = %v, want warning/service_skipped/not_found/0", retract)
	}
	if excluded["error_class"] != "throttled" {
		t.Fatalf("exclusion record = %v, want error_class throttled", excluded)
	}

	reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
		taCheckEnvelope("ta-1", "dedup-kept"),
		warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found"),
	})
	got = records()
	if len(got) != 1 || got[0]["coverage_reason"] != "facts" || got[0]["active_checks"] != int64(1) {
		t.Fatalf("records = %v, want one facts retraction keeping one check", got)
	}
}

// TestTransientTAWarningSpanAndMetrics proves a covering TA warning names
// trustedadvisor on the span while a transient-only one does not, and the
// transient exclusion counter counts by service and error class.
func TestTransientTAWarningSpanAndMetrics(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name       string
		envelopes  []facts.Envelope
		wantSpan   []string
		wantPoints map[string]int64
	}{
		{
			name: "covering",
			envelopes: []facts.Envelope{
				warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found"),
			},
			wantSpan: []string{"trustedadvisor"},
		},
		{
			name: "transient only",
			envelopes: []facts.Envelope{
				warningResourceEnvelope("org-1", "aws_organizations_account"),
				warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled"),
				taBudgetExhaustedEnvelope("w-ta-budget"),
			},
			wantPoints: map[string]int64{"trustedadvisor/throttled": 1, "trustedadvisor/network_timeout": 1},
		},
		{
			name: "transient padded mixed case canonicalizes",
			envelopes: []facts.Envelope{
				warningResourceEnvelope("org-1", "aws_organizations_account"),
				warningEnvelope("w-ta", "trustedadvisor", "loader_failed", " Throttled "),
			},
			wantPoints: map[string]int64{"trustedadvisor/throttled": 1},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			reader := sdkmetric.NewManualReader()
			instruments, err := telemetry.NewInstruments(
				sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"),
			)
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			handler, _ := newWarningHandler(tt.envelopes, []string{"guardduty", "securityhub"})
			handler.Tracer = provider.Tracer("test")
			handler.Instruments = instruments
			handler.TrustedAdvisorChecksStore = &stubTAChecksStore{}
			handler.TrustedAdvisorResourcesStore = &stubTAResourcesStore{}
			if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(spans))
			}
			var gotSpan []string
			for _, attr := range spans[0].Attributes() {
				if string(attr.Key) == "warning_observed_services" {
					gotSpan = attr.Value.AsStringSlice()
				}
			}
			if !slices.Equal(gotSpan, tt.wantSpan) {
				t.Fatalf("warning_observed_services = %v, want %v", gotSpan, tt.wantSpan)
			}
			if points := transientTAExclusionsByClass(t, reader); !maps.Equal(points, tt.wantPoints) {
				t.Fatalf("transient TA exclusion points = %v, want %v", points, tt.wantPoints)
			}
		})
	}
}

// transientTAExclusionsByClass sums the transient TA exclusion counter per
// service/error_class pair.
func transientTAExclusionsByClass(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want an int64 sum", m.Name, m.Data)
			}
			for _, point := range sum.DataPoints {
				service, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionService))
				class, _ := point.Attributes.Value(attribute.Key("error_class"))
				out[service.AsString()+"/"+class.AsString()] += point.Value
			}
		}
	}
	return out
}

// TestTASliceSkippedWarningsCountTrustedAdvisor proves the slice-skipped
// counter names trustedadvisor when a guardduty slice keeps a TA warning out.
func TestTASliceSkippedWarningsCountTrustedAdvisor(t *testing.T) {
	t.Parallel()

	const sliced = warningScopeID + ":guardduty"
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"),
	)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	handler, _ := newWarningHandler(scopedEnvelopes(sliced, []facts.Envelope{
		warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found"),
	}), []string{"guardduty"})
	handler.Instruments = instruments
	if _, err := handler.Handle(context.Background(), warningIntent(sliced)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if skipped := skippedWarningsByService(t, reader); skipped["trustedadvisor"] != 1 || len(skipped) != 1 {
		t.Fatalf("skipped warnings by service = %v, want map[trustedadvisor:1]", skipped)
	}
}

// TestTransientTAGoldenWarningsAreNotCoverage decodes the awscarry collector
// goldens with service_kind rewritten to trustedadvisor and proves neither
// the throttled nor the ClaimBudgetExhausted warning covers Trusted Advisor.
func TestTransientTAGoldenWarningsAreNotCoverage(t *testing.T) {
	t.Parallel()

	for _, file := range []string{
		"aws_warning_loader_failed_throttled.json",
		"aws_warning_loader_failed_budget_exhausted.json",
	} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			warning := goldenTAWarningEnvelope(t, file)
			run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
				warningResourceEnvelope("org-1", "aws_organizations_account"), warning,
			})
			requireTAKept(t, run, checks, resources)
			requireNoRetraction(t, run)
		})
	}
}

// goldenTAWarningEnvelope loads one awscarry golden and returns its expected
// aws_warning payload as a trustedadvisor envelope for the warning scope.
func goldenTAWarningEnvelope(t *testing.T, file string) facts.Envelope {
	t.Helper()
	raw, err := os.ReadFile("../../../collector/extensionhost/awscarry/testdata/" + file)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", file, err)
	}
	var golden struct {
		Expected struct {
			Payload map[string]any `json:"payload"`
		} `json:"expected"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("Unmarshal(%q) error = %v", file, err)
	}
	golden.Expected.Payload["service_kind"] = "trustedadvisor"
	return facts.Envelope{
		FactID:        "w-golden-" + file,
		FactKind:      cloud.AWSWarningFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload:       golden.Expected.Payload,
	}
}
