// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestNonFindingWarningIsSkippedBeforeDecode proves a warning that names no
// finding service is never strictly decoded, matching the projector, which never
// schedules a pass for one. Neither an unsupported schema major nor a malformed
// payload on such a warning may fail the work item or count as input_invalid,
// and the pass's retraction is the same as without it.
func TestNonFindingWarningIsSkippedBeforeDecode(t *testing.T) {
	t.Parallel()

	futureS3 := warningEnvelope("w-s3-v2", "s3", "loader_failed", "access_denied")
	futureS3.SchemaVersion = "2.0.0"
	futureEC2 := warningEnvelope("w-ec2-v2", "ec2", "service_skipped", "not_found")
	futureEC2.SchemaVersion = "2.0.0"
	malformedS3 := warningEnvelope("w-s3-bad", "s3", "loader_failed", "access_denied")
	delete(malformedS3.Payload, "region")
	unnamed := warningEnvelope("w-unnamed-bad", "", "loader_failed", "access_denied")
	delete(unnamed.Payload, "service_kind")
	delete(unnamed.Payload, "region")

	for _, tt := range []struct {
		name     string
		warnings []facts.Envelope
	}{
		{name: "unsupported schema major", warnings: []facts.Envelope{futureS3, futureEC2}},
		{name: "missing required field", warnings: []facts.Envelope{malformedS3, unnamed}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			envelopes := append([]facts.Envelope{warningFindingEnvelope("sh-1", "securityhub")}, tt.warnings...)

			run := reduceWarningGeneration(t, envelopes, []string{"guardduty", "securityhub"})

			got, active := run.retractedSources()
			if !slices.Equal(got, []string{"guardduty", "securityhub"}) {
				t.Fatalf("retracted sources = %v, want [guardduty securityhub]", got)
			}
			if active["guardduty"] != 0 || active["securityhub"] != 1 {
				t.Fatalf("active UIDs = %v, want guardduty 0 and securityhub 1", active)
			}
			if count := run.result.SubSignals["input_invalid_facts"]; count != 0 {
				t.Fatalf("input_invalid_facts = %v, want 0", count)
			}
		})
	}
}
