// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// captureRetractionRecords captures the process default logger and returns a
// function that drains the retraction records logged since the last call, keyed
// by source service. A test that uses it cannot run parallel.
func captureRetractionRecords(t *testing.T) func() map[string]map[string]any {
	t.Helper()
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })

	return func() map[string]map[string]any {
		capture.mu.Lock()
		defer capture.mu.Unlock()
		out := make(map[string]map[string]any)
		for _, record := range capture.records {
			if record.msg != "cloud security finding source retracted" {
				continue
			}
			service, _ := record.attrs["source_service"].(string)
			out[service] = record.attrs
		}
		capture.records = nil
		return out
	}
}

// TestRetractedSourceServicesLogCoverageReason proves every retracted source
// service logs one record naming why it was covered.
func TestRetractedSourceServicesLogCoverageReason(t *testing.T) {
	records := captureRetractionRecords(t)

	reduceWarningGeneration(t, []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		warningResourceEnvelope("hub-1", "aws_securityhub_hub"),
		warningEnvelope("w-insp-c", "inspector2", "service_skipped", "not_found"),
		warningEnvelope("w-insp-a", "inspector2", "loader_failed", "throttled"),
		warningEnvelope("w-insp-b", "inspector2", "permission_denied", "access_denied"),
	}, []string{"guardduty", "inspector2", "securityhub"})

	got := records()
	if len(got) != 3 {
		t.Fatalf("retraction records = %v, want one per retracted service", got)
	}
	for service, want := range map[string]string{
		"guardduty": "facts", "securityhub": "control_plane", "inspector2": "warning",
	} {
		record := got[service]
		if record["coverage_reason"] != want {
			t.Fatalf("%s coverage_reason = %v, want %q (record %v)", service, record["coverage_reason"], want, record)
		}
		if record["scope_id"] != warningScopeID || record["generation_id"] != warningGenID {
			t.Fatalf("%s record = %v, want scope and generation", service, record)
		}
		if _, ok := record["warning_kind"]; ok != (want == "warning") {
			t.Fatalf("%s warning_kind present = %v, want %v", service, ok, want == "warning")
		}
	}
	// Several warnings for one service log the lexically smallest (kind,
	// class), so the record never depends on fact order.
	if got["inspector2"]["warning_kind"] != "loader_failed" || got["inspector2"]["error_class"] != "throttled" {
		t.Fatalf("inspector2 record = %v, want loader_failed/throttled", got["inspector2"])
	}

	sliced := warningScopeID + ":guardduty"
	handler, _ := newWarningHandler(nil, []string{"guardduty"})
	if _, err := handler.Handle(context.Background(), warningIntent(sliced)); err != nil {
		t.Fatalf("Handle() sliced error = %v", err)
	}
	if reason := records()["guardduty"]["coverage_reason"]; reason != "slice" {
		t.Fatalf("sliced coverage_reason = %v, want slice", reason)
	}

	reduceWarningGeneration(t, nil, []string{"guardduty"})
	if reason := records()["guardduty"]["coverage_reason"]; reason != "empty_generation" {
		t.Fatalf("empty generation coverage_reason = %v, want empty_generation", reason)
	}

	// A covering warning is evidence, so a generation holding only that warning
	// is not empty: a listed service nothing names retracts as absent.
	reduceWarningGeneration(t, []facts.Envelope{
		warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
	}, []string{"guardduty", "securityhub"})
	got = records()
	for service, want := range map[string]string{"guardduty": "warning", "securityhub": "absent"} {
		if reason := got[service]["coverage_reason"]; reason != want {
			t.Fatalf("warning-only generation %s coverage_reason = %v, want %q", service, reason, want)
		}
	}

	// When several kinds of evidence name one service, the strongest gives the
	// reason: facts, then a control-plane resource, then a warning. Only a
	// warning record carries warning detail.
	for _, tt := range []struct {
		name      string
		envelopes []facts.Envelope
		want      string
	}{
		{
			name: "facts outrank a warning",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("gd-2", "guardduty"),
				warningEnvelope("w-gd-facts", "guardduty", "loader_failed", "throttled"),
			},
			want: "facts",
		},
		{
			name: "facts outrank a control-plane resource",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("gd-3", "guardduty"),
				warningResourceEnvelope("det-1", "aws_guardduty_detector"),
			},
			want: "facts",
		},
		{
			name: "a control-plane resource outranks a warning",
			envelopes: []facts.Envelope{
				warningResourceEnvelope("det-2", "aws_guardduty_detector"),
				warningEnvelope("w-gd-detector", "guardduty", "loader_failed", "throttled"),
			},
			want: "control_plane",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reduceWarningGeneration(t, tt.envelopes, []string{"guardduty"})
			record := records()["guardduty"]
			if record["coverage_reason"] != tt.want {
				t.Fatalf("coverage_reason = %v, want %q (record %v)", record["coverage_reason"], tt.want, record)
			}
			if _, ok := record["warning_kind"]; ok {
				t.Fatalf("record = %v, want no warning detail", record)
			}
		})
	}
}

// TestWarningObservedServicesOnSpan proves the reducer span names the services
// a warning covered, and carries no such attribute when none did.
func TestWarningObservedServicesOnSpan(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		envelopes []facts.Envelope
		want      []string
	}{
		{
			name: "warnings",
			envelopes: []facts.Envelope{
				warningEnvelope("w-sh", "securityhub", "service_skipped", "not_found"),
				warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
				warningEnvelope("w-s3", "s3", "loader_failed", "access_denied"),
			},
			want: []string{"guardduty", "securityhub"},
		},
		{
			name:      "no warnings",
			envelopes: []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			handler, _ := newWarningHandler(tt.envelopes, nil)
			handler.Tracer = provider.Tracer("test")
			if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(spans))
			}
			var got []string
			for _, attr := range spans[0].Attributes() {
				if string(attr.Key) == "warning_observed_services" {
					got = attr.Value.AsStringSlice()
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("warning_observed_services = %v, want %v", got, tt.want)
			}
		})
	}
}
