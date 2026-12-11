// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// failingGraphWriter fails the one graph operation named by failOn with err and
// accepts every other call.
type failingGraphWriter struct {
	failOn string
	err    error
}

func (w failingGraphWriter) errFor(operation string) error {
	if operation == w.failOn {
		return w.err
	}
	return nil
}

func (w failingGraphWriter) WriteCloudSecurityFindings(context.Context, []secfinding.Row, string, string) error {
	return w.errFor("write findings")
}

func (w failingGraphWriter) RetractSourceRecords(context.Context, []string, []string, string, string, []string) error {
	return w.errFor("retract findings")
}

func (w failingGraphWriter) ListScopeSourceServices(context.Context, []string, []string) ([]string, error) {
	return []string{"guardduty"}, w.errFor("list finding sources")
}

func (w failingGraphWriter) WriteVulnerabilityPostures(context.Context, []secfinding.PostureRow, string, string) error {
	return w.errFor("write postures")
}

func (w failingGraphWriter) RetractVulnerabilityPostures(context.Context, []string, string, []string) error {
	return w.errFor("retract postures")
}

func (w failingGraphWriter) WriteTrustedAdvisorChecks(context.Context, []secfinding.TrustedAdvisorCheckRow, string, string) error {
	return w.errFor("write trusted advisor checks")
}

func (w failingGraphWriter) RetractTrustedAdvisorChecks(context.Context, []string, string, []string) error {
	return w.errFor("retract trusted advisor checks")
}

func (w failingGraphWriter) WriteGuardDutyDetectorArchivedSummaries(context.Context, []secfinding.DetectorArchivedSummary) error {
	return w.errFor("write detector summaries")
}

// everyGraphSurfaceEnvelopes is one generation that reaches each graph write and
// retract: a finding, a vulnerability posture, a Trusted Advisor check, and a
// GuardDuty detector with an archived count.
func everyGraphSurfaceEnvelopes() []facts.Envelope {
	detector := warningResourceEnvelope("det-1", "aws_guardduty_detector")
	detector.Payload["attributes"] = map[string]any{"status": "ENABLED", "archived_finding_count": int64(9)}

	posture := warningResourceEnvelope("p-1", "aws_ec2_instance")
	posture.FactKind = cloud.ResourceVulnerabilityPostureFactKind
	posture.Payload = map[string]any{
		"provider": "aws", "source_service": "inspector2", "account_id": "123456789012",
		"region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-1",
		"scan_status":    "ACTIVE",
		"critical_count": int64(1), "high_count": int64(0), "medium_count": int64(0),
		"low_count": int64(0), "informational_count": int64(0), "total_findings_count": int64(1),
		"public_exploit_count": int64(0), "critical_with_exploit_and_fix_count": int64(0),
		"fix_os_update": int64(0), "fix_kernel_reboot": int64(0), "fix_app_dep": int64(0), "no_fix_yet": int64(0),
	}

	check := warningResourceEnvelope("ta-1", "aws_trusted_advisor_check")
	check.FactKind = cloud.TrustedAdvisorCheckFactKind
	check.Payload = map[string]any{
		"provider": "aws", "account_id": "123456789012", "check_id": "c-1",
		"dedup_key": "dk-1", "name": "Open Access", "status": "WARNING", "source": "ta_check",
		"error_count": int64(0), "warning_count": int64(1), "ok_count": int64(0), "suppressed_count": int64(0),
	}

	return []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), posture, check, detector}
}

// TestGraphFailuresStayWrapped proves every graph write, listing, and retract
// failure reaches the caller with its cause intact, so retry and dead-letter
// classification can still see it.
func TestGraphFailuresStayWrapped(t *testing.T) {
	t.Parallel()

	errGraph := errors.New("graph unavailable")
	for _, operation := range []string{
		"write findings",
		"write postures",
		"write trusted advisor checks",
		"write detector summaries",
		"list finding sources",
		"retract findings",
		"retract postures",
		"retract trusted advisor checks",
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()

			handler, _ := newWarningHandler(everyGraphSurfaceEnvelopes(), nil)
			handler.GraphWriter = failingGraphWriter{failOn: operation, err: errGraph}
			_, err := handler.Handle(context.Background(), warningIntent(warningScopeID))
			if !errors.Is(err, errGraph) {
				t.Fatalf("Handle() error = %v, want it to wrap %v", err, errGraph)
			}
		})
	}
}

// TestOptionalGraphWritesSkipEmptyInput proves a generation with no postures,
// Trusted Advisor checks, or detector counts makes none of those graph writes.
func TestOptionalGraphWritesSkipEmptyInput(t *testing.T) {
	t.Parallel()

	run := reduceWarningGeneration(t, []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")}, nil)
	if got := len(run.writer.writes); got != 1 {
		t.Fatalf("finding writes = %d, want 1", got)
	}
	if got := len(run.writer.postureWrites); got != 0 {
		t.Fatalf("posture writes = %d, want 0", got)
	}
	if got := len(run.writer.taWrites); got != 0 {
		t.Fatalf("trusted advisor check writes = %d, want 0", got)
	}
	if got := len(run.writer.detectorSummaries); got != 0 {
		t.Fatalf("detector summary writes = %d, want 0", got)
	}
}
