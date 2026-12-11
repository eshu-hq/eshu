// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestWarningForAnotherAccountDoesNotCover proves a warning whose account_id
// differs from the scope's account is quarantined as input_invalid, exactly as
// a finding with a mismatched account is, and covers nothing.
func TestWarningForAnotherAccountDoesNotCover(t *testing.T) {
	t.Parallel()

	foreign := warningEnvelope("w-foreign", "guardduty", "loader_failed", "access_denied")
	foreign.Payload["account_id"] = "999999999999"

	run := reduceWarningGeneration(t, []facts.Envelope{
		warningResourceEnvelope("org-1", "aws_organizations_account"), foreign,
	}, []string{"guardduty", "securityhub"})

	requireNoRetraction(t, run)
	if count := run.result.SubSignals["input_invalid_facts"]; count != 1 {
		t.Fatalf("input_invalid_facts = %v, want 1", count)
	}
}

// TestNonFindingWarningForAnotherAccountIsIgnored pairs the case above: a
// warning that names no finding service is not this reducer's input, so its
// account is not checked and it is not counted as input_invalid.
func TestNonFindingWarningForAnotherAccountIsIgnored(t *testing.T) {
	t.Parallel()

	foreign := warningEnvelope("w-s3", "s3", "loader_failed", "access_denied")
	foreign.Payload["account_id"] = "999999999999"

	run := reduceWarningGeneration(t, []facts.Envelope{
		warningResourceEnvelope("org-1", "aws_organizations_account"), foreign,
	}, []string{"guardduty", "securityhub"})

	requireNoRetraction(t, run)
	if count := run.result.SubSignals["input_invalid_facts"]; count != 0 {
		t.Fatalf("input_invalid_facts = %v, want 0", count)
	}
}

// TestFullyWarnedScopeWritesCompleteEmptyFindingStore pins the unsliced scope
// where every core finding service answered with a warning and none has a
// finding: all three retract as warning-covered with no active UIDs, and the
// finding store write is complete and empty, so Postgres agrees with the graph.
// It captures the default logger, so it cannot run parallel.
func TestFullyWarnedScopeWritesCompleteEmptyFindingStore(t *testing.T) {
	records := captureRetractionRecords(t)

	run := reduceWarningGeneration(t, []facts.Envelope{
		warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
		warningEnvelope("w-sh", "securityhub", "service_skipped", "not_found"),
		warningEnvelope("w-i2", "inspector2", "permission_denied", "access_denied"),
	}, []string{"guardduty", "inspector2", "securityhub"})

	got, active := run.retractedSources()
	if !slices.Equal(got, []string{"guardduty", "inspector2", "securityhub"}) {
		t.Fatalf("retracted sources = %v, want all three core services", got)
	}
	logged := records()
	for _, svc := range got {
		if active[svc] != 0 {
			t.Fatalf("%s kept %d active UIDs, want 0", svc, active[svc])
		}
		if reason := logged[svc]["coverage_reason"]; reason != "warning" {
			t.Fatalf("%s coverage_reason = %v, want warning", svc, reason)
		}
	}
	if len(run.findings.writes) != 1 {
		t.Fatalf("finding store writes = %d, want 1", len(run.findings.writes))
	}
	if write := run.findings.writes[0]; !write.Complete || len(write.Rows) != 0 {
		t.Fatalf("finding write = %+v, want complete and empty", write)
	}
}
