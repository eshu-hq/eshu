// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestLegacyInspectorSourceLogsItsCoverageReason proves a graph source listed
// under the legacy "inspector" token logs the evidence that covered it, and for
// a warning, which warning. Fact, control-plane, and warning coverage are
// stored under inspector2, so the reason lookup must map the legacy token the
// same way, or the record says absent.
func TestLegacyInspectorSourceLogsItsCoverageReason(t *testing.T) {
	records := captureRetractionRecords(t)

	for _, tt := range []struct {
		name      string
		envelopes []facts.Envelope
		want      string
		wantKind  string
		wantClass string
	}{
		{
			name:      "inspector warning",
			envelopes: []facts.Envelope{warningEnvelope("w-insp", "inspector", "loader_failed", "access_denied")},
			want:      coverageReasonWarning,
			wantKind:  "loader_failed",
			wantClass: "access_denied",
		},
		{
			name:      "inspector2 control-plane resource",
			envelopes: []facts.Envelope{warningResourceEnvelope("insp-acct", "aws_inspector2_account")},
			want:      coverageReasonControlPlane,
		},
		{
			name:      "inspector2 finding fact",
			envelopes: []facts.Envelope{warningFindingEnvelope("f-insp2", "inspector2")},
			want:      coverageReasonFacts,
		},
		{
			name:      "legacy inspector finding fact",
			envelopes: []facts.Envelope{warningFindingEnvelope("f-insp", "inspector")},
			want:      coverageReasonFacts,
		},
	} {
		reduceWarningGeneration(t, tt.envelopes, []string{"inspector"})
		got := records()["inspector"]
		if got == nil {
			t.Fatalf("%s: no retraction record for inspector", tt.name)
		}
		if reason := got["coverage_reason"]; reason != tt.want {
			t.Fatalf("%s: inspector coverage_reason = %v, want %q", tt.name, reason, tt.want)
		}
		if tt.wantKind == "" {
			continue
		}
		if kind := got["warning_kind"]; kind != tt.wantKind {
			t.Fatalf("%s: inspector warning_kind = %v, want %q", tt.name, kind, tt.wantKind)
		}
		if class := got["error_class"]; class != tt.wantClass {
			t.Fatalf("%s: inspector error_class = %v, want %q", tt.name, class, tt.wantClass)
		}
	}
}

// TestOtherServiceWarningOnSliceIsSkippedBeforeDecode proves that on a
// service-sliced scope a warning for another finding service is not this pass's
// input: the projector never schedules on it, so neither an unsupported schema
// major nor a malformed payload on it may fail the work item or count as
// input_invalid.
func TestOtherServiceWarningOnSliceIsSkippedBeforeDecode(t *testing.T) {
	t.Parallel()

	future := warningEnvelope("w-sh-v2", "securityhub", "loader_failed", "access_denied")
	future.SchemaVersion = "2.0.0"
	malformed := warningEnvelope("w-sh-bad", "securityhub", "loader_failed", "access_denied")
	delete(malformed.Payload, "region")

	for _, tt := range []struct {
		name    string
		warning facts.Envelope
	}{
		{name: "unsupported schema major", warning: future},
		{name: "missing required field", warning: malformed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			slicedScope := warningScopeID + ":guardduty"
			envelopes := []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), tt.warning}
			for i := range envelopes {
				envelopes[i].ScopeID = slicedScope
			}
			handler, _ := newWarningHandler(envelopes, []string{"guardduty"})

			result, err := handler.Handle(context.Background(), warningIntent(slicedScope))
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if count := result.SubSignals["input_invalid_facts"]; count != 0 {
				t.Fatalf("input_invalid_facts = %v, want 0", count)
			}
		})
	}
}
