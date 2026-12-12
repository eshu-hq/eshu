// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// taCheckEnvelope builds one Trusted Advisor check fact for the warning scope.
func taCheckEnvelope(factID, dedupKey string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.TrustedAdvisorCheckFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload: map[string]any{
			"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
			"check_id": "chk-s3-pub", "dedup_key": dedupKey,
			"name": "S3 Bucket Permissions", "status": "WARNING", "source": "ta_check",
			"error_count": int64(1), "warning_count": int64(2), "ok_count": int64(5), "suppressed_count": int64(0),
		},
	}
}

// reduceTAWarningGeneration runs one pass wired with Trusted Advisor stores.
// Prior graph finding sources are populated so requireNoRetraction genuinely
// exercises graph-side finding retraction, not an empty prior set.
func reduceTAWarningGeneration(t *testing.T, scopeID string, envelopes []facts.Envelope) (warningRun, *stubTAChecksStore, *stubTAResourcesStore) {
	t.Helper()
	handler, run := newWarningHandler(envelopes, []string{"guardduty", "securityhub"})
	checks := &stubTAChecksStore{}
	resources := &stubTAResourcesStore{}
	handler.TrustedAdvisorChecksStore = checks
	handler.TrustedAdvisorResourcesStore = resources
	result, err := handler.Handle(context.Background(), warningIntent(scopeID))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	run.result = result
	return run, checks, resources
}

// TestTrustedAdvisorWarningOnlyGenerationRetractsChecks proves a covering
// trustedadvisor aws_warning counts as Trusted Advisor coverage on an
// unsliced scope (eshu-hq/eshu#12523): the graph retract runs with no active
// checks and both Trusted Advisor stores get one complete, empty write. The
// TA warning itself is not finding evidence, so no finding source retracts.
// A transient TA warning counts for nothing; see
// TestTransientTAWarningCoverage.
func TestTrustedAdvisorWarningOnlyGenerationRetractsChecks(t *testing.T) {
	t.Parallel()

	run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
		warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found"),
	})

	if len(run.writer.taRetracts) != 1 || len(run.writer.taRetracts[0]) != 0 {
		t.Fatalf("TA retracts = %v, want one retract with no active UIDs", run.writer.taRetracts)
	}
	if len(checks.writes) != 1 || !checks.writes[0].Complete || len(checks.writes[0].Rows) != 0 {
		t.Fatalf("TA check writes = %+v, want one complete empty write", checks.writes)
	}
	if len(resources.writes) != 1 || !resources.writes[0].Complete || len(resources.writes[0].Rows) != 0 {
		t.Fatalf("TA resource writes = %+v, want one complete empty write", resources.writes)
	}
	requireNoRetraction(t, run)
	if len(run.writer.postureRetracts) != 0 || len(run.postures.writes) != 0 {
		t.Fatalf("TA warning must not touch postures: retracts=%v writes=%d",
			run.writer.postureRetracts, len(run.postures.writes))
	}
}

// TestTrustedAdvisorWarningWithChecksKeepsPresentChecks proves rows present
// in the generation win over a transient TA warning: the committed checks
// stay active and only the absent prior ones retract, even though the
// transient warning alone would not be coverage.
func TestTrustedAdvisorWarningWithChecksKeepsPresentChecks(t *testing.T) {
	t.Parallel()

	run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
		taCheckEnvelope("ta-1", "dedup-kept"),
		warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled"),
	})

	wantUID := ComputeTrustedAdvisorCheckUID(warningScopeID, "aws", "dedup-kept")
	if len(run.writer.taRetracts) != 1 || len(run.writer.taRetracts[0]) != 1 || run.writer.taRetracts[0][0] != wantUID {
		t.Fatalf("TA retracts = %v, want one retract keeping %q", run.writer.taRetracts, wantUID)
	}
	if len(checks.writes) != 1 || len(checks.writes[0].Rows) != 1 {
		t.Fatalf("TA check writes = %+v, want one write with the present row", checks.writes)
	}
	if len(resources.writes) != 1 || len(resources.writes[0].Rows) != 0 {
		t.Fatalf("TA resource writes = %+v, want one empty write with the checks", resources.writes)
	}
}

// TestOtherServiceWarningsDoNotCoverTrustedAdvisor proves a finding-service
// warning does not falsely count as TA coverage, a TA warning on a scope
// dedicated to another service does not retract TA checks, and a TA warning
// for another account covers nothing.
func TestOtherServiceWarningsDoNotCoverTrustedAdvisor(t *testing.T) {
	t.Parallel()

	for _, service := range []string{"guardduty", "inspector2"} {
		t.Run(service+" warning on unsliced scope leaves TA untouched", func(t *testing.T) {
			t.Parallel()
			run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
				warningResourceEnvelope("org-1", "aws_organizations_account"),
				warningEnvelope("w-other", service, "loader_failed", "access_denied"),
			})
			if len(run.writer.taRetracts) != 0 || len(checks.writes) != 0 || len(resources.writes) != 0 {
				t.Fatalf("%s warning touched TA: retracts=%v checkWrites=%d resourceWrites=%d",
					service, run.writer.taRetracts, len(checks.writes), len(resources.writes))
			}
		})
	}

	t.Run("TA warning on guardduty slice leaves TA untouched", func(t *testing.T) {
		t.Parallel()
		const slicedScope = warningScopeID + ":guardduty"
		warning := warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found")
		warning.ScopeID = slicedScope
		run, checks, resources := reduceTAWarningGeneration(t, slicedScope, []facts.Envelope{warning})
		if len(run.writer.taRetracts) != 0 || len(checks.writes) != 0 || len(resources.writes) != 0 {
			t.Fatalf("TA warning on guardduty slice touched TA: retracts=%v checkWrites=%d resourceWrites=%d",
				run.writer.taRetracts, len(checks.writes), len(resources.writes))
		}
	})

	t.Run("covering TA warning on trustedadvisor slice retracts", func(t *testing.T) {
		t.Parallel()
		const slicedScope = warningScopeID + ":trustedadvisor"
		warning := warningEnvelope("w-ta", "trusted_advisor", "service_skipped", "not_found")
		warning.ScopeID = slicedScope
		run, checks, resources := reduceTAWarningGeneration(t, slicedScope, []facts.Envelope{warning})
		if len(run.writer.taRetracts) != 1 || len(run.writer.taRetracts[0]) != 0 {
			t.Fatalf("TA retracts = %v, want one empty retract", run.writer.taRetracts)
		}
		if len(checks.writes) != 1 || len(checks.writes[0].Rows) != 0 {
			t.Fatalf("TA check writes = %+v, want one empty write", checks.writes)
		}
		if len(resources.writes) != 1 || len(resources.writes[0].Rows) != 0 {
			t.Fatalf("TA resource writes = %+v, want one empty write", resources.writes)
		}
	})

	t.Run("covering TA warning on core shard retracts", func(t *testing.T) {
		t.Parallel()
		run, checks, resources := reduceTAWarningGeneration(t, multiServiceScope, scopedEnvelopes(multiServiceScope, []facts.Envelope{
			warningEnvelope("w-ta", "trusted_advisor", "permission_denied", "access_denied"),
		}))
		if len(run.writer.taRetracts) != 1 || len(run.writer.taRetracts[0]) != 0 {
			t.Fatalf("TA retracts = %v, want one empty retract", run.writer.taRetracts)
		}
		if len(checks.writes) != 1 || len(checks.writes[0].Rows) != 0 {
			t.Fatalf("TA check writes = %+v, want one empty write", checks.writes)
		}
		if len(resources.writes) != 1 || len(resources.writes[0].Rows) != 0 {
			t.Fatalf("TA resource writes = %+v, want one empty write", resources.writes)
		}
	})

	t.Run("TA warning for another account covers nothing", func(t *testing.T) {
		t.Parallel()
		warning := warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found")
		warning.Payload["account_id"] = "210987654321"
		run, checks, resources := reduceTAWarningGeneration(t, warningScopeID, []facts.Envelope{
			warningResourceEnvelope("org-1", "aws_organizations_account"), warning,
		})
		if len(run.writer.taRetracts) != 0 || len(checks.writes) != 0 || len(resources.writes) != 0 {
			t.Fatalf("cross-account TA warning touched TA: retracts=%v checkWrites=%d resourceWrites=%d",
				run.writer.taRetracts, len(checks.writes), len(resources.writes))
		}
		if count := run.result.SubSignals["input_invalid_facts"]; count != 1 {
			t.Fatalf("input_invalid_facts = %v, want 1", count)
		}
	})
}
