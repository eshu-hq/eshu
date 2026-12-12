// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// multiServiceScope is a component-extension activation whose slice is an
// operator label for a shard that collects several finding services.
const multiServiceScope = warningScopeID + ":core"

// scopedEnvelopes returns a copy of envelopes moved to scopeID, so the fake
// loader serves them to a sliced scope without mutating shared test slices.
func scopedEnvelopes(scopeID string, envelopes []facts.Envelope) []facts.Envelope {
	out := slices.Clone(envelopes)
	for i := range out {
		out[i].ScopeID = scopeID
	}
	return out
}

// guardDutyWithDeniedSiblings is the shape seen in QA: a guardduty finding and
// detector next to inspector2 and securityhub loader_failed warnings.
func guardDutyWithDeniedSiblings() []facts.Envelope {
	return []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		warningResourceEnvelope("det-1", "aws_guardduty_detector"),
		warningEnvelope("w-insp", "inspector2", "loader_failed", "access_denied"),
		warningEnvelope("w-sh", "securityhub", "loader_failed", "access_denied"),
	}
}

// TestMultiServiceSliceRetractsLikeUnslicedScope proves a slice that names no
// single finding service retracts and persists the way an unsliced scope does,
// while a dedicated slice keeps to its own service. The graph already lists all
// three finding services in every case. It captures the default logger, so it
// cannot run parallel.
func TestMultiServiceSliceRetractsLikeUnslicedScope(t *testing.T) {
	records := captureRetractionRecords(t)
	listed := []string{"guardduty", "inspector2", "securityhub"}

	for _, tt := range []struct {
		name                string
		scopeID             string
		envelopes           []facts.Envelope
		wantActive          map[string]int
		wantReasons         map[string]string
		wantPostureRetracts int
		wantNoFindingWrite  bool
	}{
		{
			name:                "denied siblings beside a live guardduty finding",
			scopeID:             multiServiceScope,
			envelopes:           guardDutyWithDeniedSiblings(),
			wantActive:          map[string]int{"guardduty": 1, "inspector2": 0, "securityhub": 0},
			wantReasons:         map[string]string{"guardduty": "facts", "inspector2": "warning", "securityhub": "warning"},
			wantPostureRetracts: 1,
		},
		{
			name:    "warnings only",
			scopeID: multiServiceScope,
			envelopes: []facts.Envelope{
				warningEnvelope("w-insp", "inspector2", "loader_failed", "access_denied"),
				warningEnvelope("w-sh", "securityhub", "loader_failed", "access_denied"),
			},
			wantActive:          map[string]int{"guardduty": 0, "inspector2": 0, "securityhub": 0},
			wantReasons:         map[string]string{"guardduty": "absent", "inspector2": "warning", "securityhub": "warning"},
			wantPostureRetracts: 1,
		},
		{
			name:        "services the generation does not name are absent",
			scopeID:     multiServiceScope,
			envelopes:   []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")},
			wantActive:  map[string]int{"guardduty": 1, "inspector2": 0, "securityhub": 0},
			wantReasons: map[string]string{"guardduty": "facts", "inspector2": "absent", "securityhub": "absent"},
			// inspector2 is absent, so its postures go with its findings.
			wantPostureRetracts: 1,
		},
		{
			name:        "dedicated guardduty slice keeps to its own service",
			scopeID:     warningScopeID + ":guardduty",
			envelopes:   guardDutyWithDeniedSiblings(),
			wantActive:  map[string]int{"guardduty": 1},
			wantReasons: map[string]string{"guardduty": "facts"},
		},
		{
			// An empty generation (for example one whose only finding fact was
			// quarantined) on a multi-service shard retracts every listed
			// service, as an unsliced scope does.
			name:                "empty multi-service generation retracts every listed service",
			scopeID:             multiServiceScope,
			wantActive:          map[string]int{"guardduty": 0, "inspector2": 0, "securityhub": 0},
			wantReasons:         map[string]string{"guardduty": "empty_generation", "inspector2": "empty_generation", "securityhub": "empty_generation"},
			wantPostureRetracts: 1,
		},
		{
			name:               "empty dedicated non-finding slice retracts nothing",
			scopeID:            warningScopeID + ":trustedadvisor",
			wantActive:         map[string]int{},
			wantReasons:        map[string]string{},
			wantNoFindingWrite: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			handler, run := newWarningHandler(scopedEnvelopes(tt.scopeID, tt.envelopes), listed)
			if _, err := handler.Handle(context.Background(), warningIntent(tt.scopeID)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}

			got, active := run.retractedSources()
			slices.Sort(got)
			if want := slices.Sorted(maps.Keys(tt.wantActive)); !slices.Equal(got, want) {
				t.Fatalf("retracted sources = %v, want %v", got, want)
			}
			if !maps.Equal(active, tt.wantActive) {
				t.Fatalf("active findings per source = %v, want %v", active, tt.wantActive)
			}
			reasons := make(map[string]string)
			for service, record := range records() {
				reasons[service], _ = record["coverage_reason"].(string)
			}
			if !maps.Equal(reasons, tt.wantReasons) {
				t.Fatalf("coverage_reason per source = %v, want %v", reasons, tt.wantReasons)
			}
			if tt.wantNoFindingWrite {
				if len(run.findings.writes) != 0 {
					t.Fatalf("finding store writes = %+v, want none", run.findings.writes)
				}
			} else if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete {
				t.Fatalf("finding store writes = %+v, want one complete write", run.findings.writes)
			}
			if got := len(run.writer.postureRetracts); got != tt.wantPostureRetracts {
				t.Fatalf("posture retracts = %d, want %d", got, tt.wantPostureRetracts)
			}
		})
	}
}

// captureCompletionRecords captures the default logger and returns a function
// that drains the completion records logged since the last call. A test that
// uses it cannot run parallel.
func captureCompletionRecords(t *testing.T) func() []map[string]any {
	t.Helper()
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })

	return func() []map[string]any {
		capture.mu.Lock()
		defer capture.mu.Unlock()
		var out []map[string]any
		for _, record := range capture.records {
			if record.msg == "cloud security finding materialization completed" {
				out = append(out, record.attrs)
			}
		}
		capture.records = nil
		return out
	}
}

// skippedWarningsByService sums the slice-skipped warning counter per service.
func skippedWarningsByService(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cloud_security_finding_slice_skipped_warnings_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want an int64 sum", m.Name, m.Data)
			}
			for _, point := range sum.DataPoints {
				service, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionService))
				out[service.AsString()] += point.Value
			}
		}
	}
	return out
}

// TestSliceSignalsNameTheSliceAndCountSkippedWarnings proves the completion
// record names the raw slice and the retracted services, and the counter holds
// one point per live finding-service warning a dedicated slice left out. It
// captures the default logger, so it cannot run parallel.
func TestSliceSignalsNameTheSliceAndCountSkippedWarnings(t *testing.T) {
	completions := captureCompletionRecords(t)

	// Every warning kind the counter must tell apart: the slice's own service,
	// two other finding services (one under its legacy token, one twice), a
	// service with no findings, and a tombstone.
	mixedWarnings := func() []facts.Envelope {
		tombstoned := warningEnvelope("w-tomb", "inspector2", "loader_failed", "access_denied")
		tombstoned.IsTombstone = true
		return []facts.Envelope{
			warningFindingEnvelope("gd-1", "guardduty"),
			warningEnvelope("w-gd", "guardduty", "loader_failed", "throttled"),
			warningEnvelope("w-insp", "inspector", "loader_failed", "access_denied"),
			warningEnvelope("w-sh-1", "securityhub", "loader_failed", "access_denied"),
			warningEnvelope("w-sh-2", "securityhub", "service_skipped", "not_found"),
			warningEnvelope("w-s3", "s3", "loader_failed", "access_denied"),
			tombstoned,
		}
	}

	for _, tt := range []struct {
		name          string
		scopeID       string
		wantSlice     string
		wantRetracted []string
		wantSkipped   map[string]int64
	}{
		{
			name:          "dedicated slice skips the other services",
			scopeID:       warningScopeID + ":guardduty",
			wantSlice:     "guardduty",
			wantRetracted: []string{"guardduty"},
			wantSkipped:   map[string]int64{"inspector2": 1, "securityhub": 2},
		},
		{
			name:          "multi-service slice skips nothing",
			scopeID:       multiServiceScope,
			wantSlice:     "core",
			wantRetracted: []string{"guardduty", "inspector2", "securityhub"},
		},
		{
			name:          "unsliced scope skips nothing",
			scopeID:       warningScopeID,
			wantRetracted: []string{"guardduty", "inspector2", "securityhub"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			instruments, err := telemetry.NewInstruments(
				sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"),
			)
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			handler, _ := newWarningHandler(
				scopedEnvelopes(tt.scopeID, mixedWarnings()),
				[]string{"guardduty", "inspector2", "securityhub"},
			)
			handler.Instruments = instruments
			if _, err := handler.Handle(context.Background(), warningIntent(tt.scopeID)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}

			got := completions()
			if len(got) != 1 {
				t.Fatalf("completion records = %v, want one", got)
			}
			if slice, ok := got[0]["service_slice"].(string); !ok || slice != tt.wantSlice {
				t.Fatalf("service_slice = %#v, want %q", got[0]["service_slice"], tt.wantSlice)
			}
			retracted, ok := got[0]["retracted_source_services"].([]string)
			if !ok || !slices.Equal(retracted, tt.wantRetracted) {
				t.Fatalf("retracted_source_services = %#v, want %v", got[0]["retracted_source_services"], tt.wantRetracted)
			}
			if skipped := skippedWarningsByService(t, reader); !maps.Equal(skipped, tt.wantSkipped) {
				t.Fatalf("skipped warnings by service = %v, want %v", skipped, tt.wantSkipped)
			}
		})
	}
}
