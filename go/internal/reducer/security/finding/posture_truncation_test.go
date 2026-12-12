// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// postureCutWarning is the inspector2 warning of a posture read cut at the
// claim deadline (eshu-hq/eshu#12540).
func postureCutWarning(factID string) facts.Envelope {
	envelope := warningEnvelope(factID, "inspector2", "loader_failed", "network_timeout")
	envelope.Payload["attributes"] = map[string]any{
		"effect": cloud.AWSWarningEffectPostureTruncated, "stream": "coverage",
	}
	return envelope
}

// postureScanStatus is the scan_status a collector reports for a row: TRUNCATED
// on a cut read, ACTIVE otherwise.
func postureScanStatus(truncated bool) string {
	if truncated {
		return "TRUNCATED"
	}
	return "ACTIVE"
}

func postureFactEnvelope(factID, resourceID string, truncated bool) facts.Envelope {
	return facts.Envelope{
		FactID: factID, FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0",
		ScopeID: warningScopeID, GenerationID: warningGenID,
		Payload: map[string]any{
			"provider": "aws", "source_service": "inspector2", "account_id": "123456789012",
			"region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": resourceID,
			"scan_status": postureScanStatus(truncated), "truncated": truncated,
			"critical_count": int64(1), "high_count": int64(0), "medium_count": int64(0),
			"low_count": int64(0), "informational_count": int64(0), "total_findings_count": int64(1),
			"public_exploit_count": int64(0), "critical_with_exploit_and_fix_count": int64(0),
			"fix_os_update": int64(0), "fix_kernel_reboot": int64(0), "fix_app_dep": int64(0), "no_fix_yet": int64(1),
		},
	}
}

// findingOutcome is everything a pass decides about findings.
type findingOutcome struct {
	retracted []string
	active    map[string]int
	reasons   map[string]string
	writes    []int
	complete  []bool
}

// runFindingOutcome reduces one generation on scopeID and collects the
// finding retraction decisions. The envelopes are stamped with scopeID, which
// the stub loader filters on. It captures the default logger, so its callers
// must not run in parallel.
func runFindingOutcome(t *testing.T, scopeID string, envelopes []facts.Envelope) (findingOutcome, warningRun) {
	t.Helper()
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })
	scoped := slices.Clone(envelopes)
	for i := range scoped {
		scoped[i].ScopeID = scopeID
	}
	handler, run := newWarningHandler(scoped, []string{"guardduty", "inspector2", "securityhub"})
	result, err := handler.Handle(context.Background(), warningIntent(scopeID))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	run.result = result
	outcome := findingOutcome{reasons: map[string]string{}}
	outcome.retracted, outcome.active = run.retractedSources()
	capture.mu.Lock()
	defer capture.mu.Unlock()
	for _, record := range capture.records {
		if record.msg == "cloud security finding source retracted" {
			service, _ := record.attrs["source_service"].(string)
			outcome.reasons[service], _ = record.attrs["coverage_reason"].(string)
		}
	}
	for _, write := range run.findings.writes {
		outcome.writes = append(outcome.writes, len(write.Rows))
		outcome.complete = append(outcome.complete, write.Complete)
	}
	return outcome, run
}

// TestPostureTruncatedWarningNeverChangesFindingRetraction compares every
// shape of generation with and without the posture-truncated warning. The
// warning says only that the posture read was cut, so the finding retraction,
// its coverage reasons, and the finding store write must be identical.
func TestPostureTruncatedWarningNeverChangesFindingRetraction(t *testing.T) {
	account := warningResourceEnvelope("insp-account", "aws_inspector2_account")
	cases := []struct {
		name      string
		scopeID   string
		envelopes []facts.Envelope
	}{
		{"inspector2 findings present", warningScopeID, []facts.Envelope{
			warningFindingEnvelope("insp-1", "inspector2"), account,
		}},
		{"zero inspector2 findings", warningScopeID, []facts.Envelope{account}},
		{"other service findings only", warningScopeID, []facts.Envelope{
			warningFindingEnvelope("gd-1", "guardduty"),
		}},
		{"no finding evidence at all", warningScopeID, []facts.Envelope{
			warningResourceEnvelope("org-1", "aws_organizations_account"),
		}},
		{"inspector2 slice", warningScopeID + ":inspector2", []facts.Envelope{account}},
		{"warning alone", warningScopeID, nil},
		{"warning alone, inspector2 slice", warningScopeID + ":inspector2", nil},
		{"multi-service core slice", warningScopeID + ":core", []facts.Envelope{account}},
		{"warning alone, multi-service core slice", warningScopeID + ":core", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			without, _ := runFindingOutcome(t, tc.scopeID, tc.envelopes)
			with, _ := runFindingOutcome(t, tc.scopeID, append(slices.Clone(tc.envelopes), postureCutWarning("w-cut")))
			if !reflect.DeepEqual(with, without) {
				t.Fatalf("with the posture warning = %+v, without = %+v; want identical finding retraction", with, without)
			}
		})
	}
}

// TestPostureTruncatedWarningAloneStillPrunesPostures proves a generation
// holding only the cut warning replaces the posture set, on a dedicated
// inspector2 slice and a multi-service slice too,
// so rows the carry let expire are pruned and retracted. Its finding retraction
// is the empty generation's, as TestPostureTruncatedWarningNeverChangesFindingRetraction
// proves.
func TestPostureTruncatedWarningAloneStillPrunesPostures(t *testing.T) {
	for _, tc := range []struct{ name, scopeID string }{
		{"unsliced", warningScopeID},
		{"inspector2 slice", warningScopeID + ":inspector2"},
		{"multi-service core slice", warningScopeID + ":core"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, run := runFindingOutcome(t, tc.scopeID, []facts.Envelope{postureCutWarning("w-cut")})
			if len(run.postures.writes) != 1 || !run.postures.writes[0].Complete || len(run.postures.writes[0].Rows) != 0 {
				t.Fatalf("posture writes = %+v, want one complete, empty replace", run.postures.writes)
			}
			if len(run.writer.postureRetracts) != 1 || len(run.writer.postureRetracts[0]) != 0 {
				t.Fatalf("posture retracts = %v, want one retract with no active UIDs", run.writer.postureRetracts)
			}
		})
	}
}

// TestPostureTruncatedServicesOnSpan proves the reducer span names the cut
// service apart from the warning-covered services.
func TestPostureTruncatedServicesOnSpan(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	handler, _ := newWarningHandler([]facts.Envelope{
		warningResourceEnvelope("insp-account", "aws_inspector2_account"), postureCutWarning("w-cut"),
	}, nil)
	handler.Tracer = provider.Tracer("test")
	if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	got := map[string][]string{}
	for _, attr := range spans[0].Attributes() {
		switch key := string(attr.Key); key {
		case "posture_truncated_services", "warning_observed_services":
			got[key] = attr.Value.AsStringSlice()
		}
	}
	want := map[string][]string{"posture_truncated_services": {"inspector2"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("span services = %v, want %v", got, want)
	}
}

// TestCarriedPostureRowsAreNotRetracted proves the rows a cut generation holds,
// fresh and carried, stay in both the posture store write and the graph
// retraction's active set.
func TestCarriedPostureRowsAreNotRetracted(t *testing.T) {
	_, run := runFindingOutcome(t, warningScopeID, []facts.Envelope{
		warningResourceEnvelope("insp-account", "aws_inspector2_account"),
		postureFactEnvelope("p-fresh", "i-a", true),
		postureFactEnvelope("p-carried", "i-b", false),
		postureCutWarning("w-cut"),
	})
	uidA := ComputePostureUID(warningScopeID, "aws", "inspector2", "123456789012", "us-east-1", "aws_ec2_instance", "i-a")
	uidB := ComputePostureUID(warningScopeID, "aws", "inspector2", "123456789012", "us-east-1", "aws_ec2_instance", "i-b")
	want := []string{uidA, uidB}
	slices.Sort(want)
	if len(run.writer.postureRetracts) != 1 || !reflect.DeepEqual(run.writer.postureRetracts[0], want) {
		t.Fatalf("posture retracts = %v, want active %v", run.writer.postureRetracts, want)
	}
	if len(run.postures.writes) != 1 || len(run.postures.writes[0].Rows) != 2 {
		t.Fatalf("posture writes = %+v, want both rows kept", run.postures.writes)
	}
}

// TestPostureTruncatedWarningForAnotherAccountIsQuarantined proves the cut
// warning keeps the account check every finding-service warning gets.
func TestPostureTruncatedWarningForAnotherAccountIsQuarantined(t *testing.T) {
	foreign := postureCutWarning("w-foreign")
	foreign.Payload["account_id"] = "999999999999"
	_, run := runFindingOutcome(t, warningScopeID, []facts.Envelope{
		warningResourceEnvelope("org-1", "aws_organizations_account"), foreign,
	})
	if count := run.result.SubSignals["input_invalid_facts"]; count != 1 {
		t.Fatalf("input_invalid_facts = %v, want 1", count)
	}
	if len(run.postures.writes) != 0 {
		t.Fatalf("posture writes = %+v, want none for a foreign warning", run.postures.writes)
	}
}

// TestOtherInspector2WarningsStillCoverFindings pins that only the effect
// filters: a loader-failed inspector2 warning still covers findings.
func TestOtherInspector2WarningsStillCoverFindings(t *testing.T) {
	denied := warningEnvelope("w-insp", "inspector2", "loader_failed", "access_denied")
	denied.Payload["attributes"] = map[string]any{"effect": "loader-failed"}
	outcome, _ := runFindingOutcome(t, warningScopeID, []facts.Envelope{
		warningResourceEnvelope("org-1", "aws_organizations_account"), denied,
	})
	if outcome.reasons["inspector2"] != coverageReasonWarning {
		t.Fatalf("finding outcome = %+v, want inspector2 retracted as warning-covered", outcome)
	}
}

// TestPostureTruncatedWithMalformedFindingKeepsFindingsAndReplacesPostures proves
// that a valid posture-truncated warning beside a malformed finding still
// replaces postures (per #12540) without treating findings as empty or wiping
// prior findings on either an unsliced or an inspector2 slice scope.
func TestPostureTruncatedWithMalformedFindingKeepsFindingsAndReplacesPostures(t *testing.T) {
	records := capturePostureRetractionRecords(t)

	for _, scopeID := range []string{warningScopeID, warningScopeID + ":inspector2"} {
		t.Run(scopeID, func(t *testing.T) {
			records()
			run, err := runAllStoresPass(t, context.Background(), scopeID, []facts.Envelope{
				postureCutWarning("w-cut"),
				malformedServiceFinding("inspector2"),
			}, []string{"guardduty", "inspector2"}, nil)
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := run.result.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("input_invalid_facts = %v, want 1", got)
			}
			if len(run.writer.retracts) != 0 || len(run.findings.writes) != 0 {
				t.Fatalf("findings touched: retracts=%+v writes=%+v, want none", run.writer.retracts, run.findings.writes)
			}
			if len(run.writer.postureRetracts) != 1 || len(run.postures.writes) != 1 || !run.postures.writes[0].Complete {
				t.Fatalf("posture retracts=%d writes=%+v, want 1 complete replace", len(run.writer.postureRetracts), run.postures.writes)
			}
			// On the inspector2 slice the quarantined-only finding evidence must
			// keep the slice reason from outranking the cut: dropping the
			// !quarantinedWithoutDecodedEvidence() guard would log "slice".
			logged := records()
			if len(logged) != 1 || logged[0]["coverage_reason"] != coverageReasonPostureTruncated {
				t.Fatalf("posture retraction records = %v, want one %q record", logged, coverageReasonPostureTruncated)
			}
		})
	}
}
