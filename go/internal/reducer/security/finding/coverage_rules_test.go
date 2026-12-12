// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"strings"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestShouldPersistPosturesEachSignalAloneSuffices pins that any one inspector2
// signal persists the posture store: posture facts, an inspector2 control-plane
// resource, an inspector2 service slice, or an inspector2 warning. A rule that
// required two of them would drop a posture store the collector did answer. A
// multi-service pass that retracts inspector2 as absent persists it too.
func TestShouldPersistPosturesEachSignalAloneSuffices(t *testing.T) {
	t.Parallel()

	inspectorControlPlane := controlPlaneExtraction{
		observedControlServices: map[string]struct{}{"inspector2": {}},
	}
	inspectorWarning := map[string]coverageWarning{
		"inspector2": {warningKind: "loader_failed", errorClass: "throttled"},
	}
	cases := []struct {
		name           string
		scopeID        string
		postures       []decodedPosture
		controlPlane   controlPlaneExtraction
		warnings       map[string]coverageWarning
		hasQuarantined bool
		attempts       serviceAttemptCoverage
		want           bool
	}{
		{name: "no signal, another service's slice", scopeID: warningScopeID + ":guardduty", want: false},
		{name: "no signal, inspector2 absent", scopeID: warningScopeID, want: true},
		{name: "quarantined only, unsliced", scopeID: warningScopeID, hasQuarantined: true, want: false},
		{name: "quarantined only, inspector2 slice", scopeID: warningScopeID + ":inspector2", hasQuarantined: true, want: false},
		{name: "posture facts only", scopeID: warningScopeID, postures: []decodedPosture{{}}, want: true},
		{name: "control plane only", scopeID: warningScopeID, controlPlane: inspectorControlPlane, want: true},
		{name: "inspector2 slice only", scopeID: warningScopeID + ":inspector2", want: true},
		{name: "warning only", scopeID: warningScopeID, warnings: inspectorWarning, want: true},
		{name: "succeeded attempt only", scopeID: warningScopeID, attempts: serviceAttemptCoverage{succeeded: map[string]struct{}{"inspector2": {}}}, want: true},
		{name: "failed attempt only on inspector2 slice", scopeID: warningScopeID + ":inspector2", attempts: serviceAttemptCoverage{nonSucceeded: map[string]struct{}{"inspector2": {}}}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			coverage := computeBatchServiceCoverage(
				tc.scopeID, nil, tc.postures, nil, nil, tc.controlPlane, tc.warnings, nil, false, false, false, tc.hasQuarantined, tc.attempts,
			)
			if got := coverage.shouldPersistPostures(); got != tc.want {
				t.Fatalf("shouldPersistPostures() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestCoverageWarningKeepsSmallestErrorClassForSameKind pins the tie-break when
// two warnings for one service share a warning_kind: the lexically smallest
// error_class wins in either fact order.
func TestCoverageWarningKeepsSmallestErrorClassForSameKind(t *testing.T) {
	t.Parallel()

	throttled := warningEnvelope("w-gd-throttled", "guardduty", "loader_failed", "throttled")
	denied := warningEnvelope("w-gd-denied", "guardduty", "loader_failed", "access_denied")
	for _, order := range [][]facts.Envelope{{throttled, denied}, {denied, throttled}} {
		covered, _, _, _, quarantined, err := decodeCoverageWarnings(warningScopeID, order)
		if err != nil {
			t.Fatalf("decodeCoverageWarnings() error = %v", err)
		}
		if len(quarantined) != 0 {
			t.Fatalf("quarantined = %v, want none", quarantined)
		}
		want := coverageWarning{warningKind: "loader_failed", errorClass: "access_denied"}
		if got := covered["guardduty"]; got != want {
			t.Fatalf("order %s,%s: covered[guardduty] = %+v, want %+v",
				order[0].FactID, order[1].FactID, got, want)
		}
	}
}

// TestQuarantinedOnlyGenerationDoesNotPersistFindings pins the guard that
// makes findingStoreComplete unreachable on a quarantined-only generation:
// shouldPersistFindings is false, so no finding store write can run.
func TestQuarantinedOnlyGenerationDoesNotPersistFindings(t *testing.T) {
	t.Parallel()
	for _, scopeID := range []string{warningScopeID, warningScopeID + ":core", warningScopeID + ":inspector2"} {
		coverage := computeBatchServiceCoverage(scopeID, nil, nil, nil, nil,
			controlPlaneExtraction{}, nil, nil, false, false, false, true, serviceAttemptCoverage{})
		if coverage.shouldPersistFindings() {
			t.Fatalf("%s: shouldPersistFindings() = true, want false for quarantined-only generation", scopeID)
		}
	}
}

// TestOrganizationsControlPlaneWithoutRowStillPersistsAccountMetadata proves
// an aws_organizations_account resource that yields no metadata row (its only
// account id source is a redacted resource_id) still replaces the account
// metadata store: the organizations loader ran and answered empty. Either
// signal alone must suffice (hasAccountMeta || organizations observed).
func TestOrganizationsControlPlaneWithoutRowStillPersistsAccountMetadata(t *testing.T) {
	t.Parallel()
	org := warningResourceEnvelope("org-redacted", "aws_organizations_account")
	org.Payload["resource_id"] = redactedMarkerPrefix + strings.Repeat("a", 64)
	run, err := runAllStoresPass(t, context.Background(), warningScopeID,
		[]facts.Envelope{org}, []string{"guardduty"}, nil)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(run.accounts.writes) != 1 || !run.accounts.writes[0].Complete || len(run.accounts.writes[0].Rows) != 0 {
		t.Fatalf("account writes = %+v, want one complete empty replace", run.accounts.writes)
	}
}

// TestForeignControlPlaneAWSResourceIsQuarantined proves a decodable
// control-plane aws_resource whose account_id is not the scope's account is
// quarantined as input_invalid: it covers no service, retracts nothing on its
// own, and writes no foreign account metadata beside a valid finding.
func TestForeignControlPlaneAWSResourceIsQuarantined(t *testing.T) {
	t.Parallel()
	foreign := func(factID, resourceType string) facts.Envelope {
		env := warningResourceEnvelope(factID, resourceType)
		env.Payload["account_id"] = otherAccountID
		return env
	}
	run, err := runAllStoresPass(t, context.Background(), warningScopeID, []facts.Envelope{
		foreign("insp-foreign", "aws_inspector2_account"),
		foreign("org-foreign", "aws_organizations_account"),
	}, []string{"guardduty", "inspector2"}, nil)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := run.result.SubSignals["input_invalid_facts"]; got != 2 {
		t.Fatalf("input_invalid_facts = %v, want 2", got)
	}
	requireZeroRetractionsAndWrites(t, run)

	beside, err := runAllStoresPass(t, context.Background(), warningScopeID, []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		foreign("org-foreign", "aws_organizations_account"),
	}, []string{"guardduty"}, nil)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(beside.accounts.writes) != 0 {
		t.Fatalf("account writes = %+v, want none for a foreign organizations resource", beside.accounts.writes)
	}

	// Non-control-plane aws_resource types are not this pass's input, so a
	// foreign-account s3 bucket stays ignored instead of quarantining.
	nonControl, err := runAllStoresPass(t, context.Background(), warningScopeID, []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		foreign("s3-foreign", "aws_s3_bucket"),
	}, []string{"guardduty"}, nil)
	if err != nil {
		t.Fatalf("Handle(non-control-plane foreign) error = %v", err)
	}
	if got := nonControl.result.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("input_invalid_facts for foreign aws_s3_bucket = %v, want 0", got)
	}

	// Non-AWS scopes have no scope account to compare against, so a valid
	// control-plane aws_resource is accepted without account-mismatch quarantine.
	nonAWSScope, err := runAllStoresPass(t, context.Background(), "component:aws-cloud-primary", []facts.Envelope{
		warningResourceEnvelope("org-non-aws-scope", "aws_organizations_account"),
	}, nil, nil)
	if err != nil {
		t.Fatalf("Handle(non-aws scope) error = %v", err)
	}
	if got := nonAWSScope.result.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("input_invalid_facts on non-AWS scope = %v, want 0", got)
	}
	if len(nonAWSScope.accounts.writes) != 1 {
		t.Fatalf("account writes on non-AWS scope = %+v, want 1", nonAWSScope.accounts.writes)
	}
}

// TestTombstonedServiceAttemptIsSkippedAndDoesNotRetract proves a tombstoned
// succeeded aws_service_attempt is ignored by decodeServiceAttempts and does
// not retract prior findings when paired with non-finding evidence.
func TestTombstonedServiceAttemptIsSkippedAndDoesNotRetract(t *testing.T) {
	t.Parallel()

	tombstone := serviceAttemptEnvelope("att-gd-tombstone", "guardduty", awsv1.AttemptOutcomeSucceeded)
	tombstone.IsTombstone = true

	attempts, quarantined, err := decodeServiceAttempts(warningScopeID, []facts.Envelope{tombstone})
	if err != nil {
		t.Fatalf("decodeServiceAttempts() error = %v", err)
	}
	if len(quarantined) != 0 || len(attempts.succeeded) != 0 || len(attempts.nonSucceeded) != 0 {
		t.Fatalf("tombstoned attempt decoded as attempts=%+v quarantined=%v, want all empty", attempts, quarantined)
	}

	handler, run := newWarningHandler([]facts.Envelope{
		tombstone,
		warningResourceEnvelope("org-1", "aws_organizations_account"),
	}, []string{"guardduty"})
	if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	requireNoRetraction(t, run)
}

// TestSucceededServiceAttemptBesideQuarantinedFactStillRetracts proves a
// succeeded finding-service attempt counts as decoded evidence even when a
// malformed fact in the same generation is quarantined, so GuardDuty still
// retracts cleanly.
func TestSucceededServiceAttemptBesideQuarantinedFactStillRetracts(t *testing.T) {
	t.Parallel()

	coverage := computeBatchServiceCoverage(
		warningScopeID, nil, nil, nil, nil, controlPlaneExtraction{}, nil, nil, false, false, false, true,
		serviceAttemptCoverage{succeeded: map[string]struct{}{"guardduty": {}}},
	)
	if !coverage.hasDecodedEvidence || !coverage.shouldRetractFindings() {
		t.Fatalf("hasDecodedEvidence=%v shouldRetractFindings=%v, want both true",
			coverage.hasDecodedEvidence, coverage.shouldRetractFindings())
	}

	for _, scopeID := range []string{warningScopeID, warningScopeID + ":guardduty"} {
		t.Run(scopeID, func(t *testing.T) {
			t.Parallel()
			envelopes := scopedEnvelopes(scopeID, []facts.Envelope{
				serviceAttemptEnvelope("att-gd-ok", "guardduty", awsv1.AttemptOutcomeSucceeded),
				without(warningResourceEnvelope("bad-res", "aws_s3_bucket"), "resource_id"),
			})
			handler, run := newWarningHandler(envelopes, []string{"guardduty"})
			res, err := handler.Handle(context.Background(), warningIntent(scopeID))
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := res.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("input_invalid_facts = %v, want 1", got)
			}
			retracted, active := run.retractedSources()
			if !slices.Equal(retracted, []string{"guardduty"}) || active["guardduty"] != 0 {
				t.Fatalf("retracted=%v active=%v, want [guardduty] with active=0", retracted, active)
			}
			if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete || len(run.findings.writes[0].Rows) != 0 {
				t.Fatalf("finding store writes = %+v, want one Complete empty write", run.findings.writes)
			}
		})
	}
}
