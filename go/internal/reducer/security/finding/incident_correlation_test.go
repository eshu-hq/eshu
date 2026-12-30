// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incident/finding"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// recordingIncidentCorrelation captures the converted candidates and call order.
type recordingIncidentCorrelation struct {
	calls int
	got   []bridge.FindingCandidate
	err   error
	log   *[]string
}

func (r *recordingIncidentCorrelation) ReconcileFindings(_ context.Context, findings []bridge.FindingCandidate) error {
	r.calls++
	r.got = findings
	if r.log != nil {
		*r.log = append(*r.log, "reconcile_incident_correlation")
	}
	return r.err
}

type orderRecordingGraphWriter struct {
	log *[]string
}

func (w orderRecordingGraphWriter) WriteCloudSecurityFindings(_ context.Context, _ []secfinding.Row, _, _ string) error {
	*w.log = append(*w.log, "write_findings")
	return nil
}

func (w orderRecordingGraphWriter) RetractSourceRecords(_ context.Context, _ []string, _ []string, _, _ string, _ []string) error {
	*w.log = append(*w.log, "retract_findings")
	return nil
}

// TestReconcileIncidentCorrelationFiltersSourcesAndPropagatesErrors proves
// both GuardDuty and Security Hub rows reach the bridge, inspector2 is skipped,
// empty batches short-circuit, nil correlation is a no-op, and errors wrap.
func TestReconcileIncidentCorrelationFiltersSourcesAndPropagatesErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gdARN := "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc"
	shARN := "arn:aws:securityhub:us-east-1:123456789012:subscription/cis/v/1.4.0/1.1/finding/xyz"
	first := "2026-12-08T16:00:00Z"
	badTime := "not-a-timestamp"

	// Nil hook is a no-op.
	if err := (Handler{}).reconcileIncidentCorrelation(ctx, []secfinding.Row{{UID: "f1", SourceService: "guardduty"}}, "aws:scope"); err != nil {
		t.Fatalf("nil hook error = %v", err)
	}

	// Empty eligible batch short-circuits without invoking ReconcileFindings.
	recEmpty := &recordingIncidentCorrelation{}
	if err := (Handler{IncidentCorrelation: recEmpty}).reconcileIncidentCorrelation(ctx, []secfinding.Row{
		{UID: "f2", SourceService: "inspector2", FindingID: "id2"},
	}, "aws:scope"); err != nil {
		t.Fatalf("empty eligible batch error = %v", err)
	}
	if recEmpty.calls != 0 {
		t.Fatalf("empty eligible batch invoked ReconcileFindings %d times, want 0", recEmpty.calls)
	}

	// GuardDuty and Security Hub both convert; Inspector2 is skipped.
	rec := &recordingIncidentCorrelation{}
	h := Handler{IncidentCorrelation: rec}
	rows := []secfinding.Row{
		{UID: "f1", SourceService: "guardduty", FindingID: "id1", FindingARN: &gdARN, AccountID: "123456789012", FindingType: "Trojan:EC2/DNSDataExfiltration", FirstSeenAt: &first, LastSeenAt: &badTime},
		{UID: "f2", SourceService: "inspector2", FindingID: "id2"},
		{UID: "f3", SourceService: "securityhub", FindingID: "id3", FindingARN: &shARN, AccountID: "123456789012", FindingType: "Software and Configuration Checks", LastSeenAt: &first},
	}
	if err := h.reconcileIncidentCorrelation(ctx, rows, "aws:scope"); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 2 || rec.got[0].FindingUID != "f1" || rec.got[1].FindingUID != "f3" ||
		rec.got[0].FindingARN != gdARN || rec.got[1].FindingARN != shARN ||
		rec.got[0].FirstSeenAt.IsZero() || !rec.got[0].LastSeenAt.IsZero() ||
		!rec.got[1].FirstSeenAt.IsZero() || rec.got[1].LastSeenAt.IsZero() {
		t.Fatalf("candidates = %+v, want GuardDuty + Security Hub rows converted", rec.got)
	}

	// ReconcileFindings error propagates wrapped.
	boom := errors.New("bridge down")
	hErr := Handler{IncidentCorrelation: &recordingIncidentCorrelation{err: boom}}
	if err := hErr.reconcileIncidentCorrelation(ctx, rows, "aws:scope"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped %v", err, boom)
	}
}

// TestFindingMaterializationRunsIncidentCorrelationAfterRetract proves
// reconcileIncidentCorrelation runs AFTER retractStaleGraphRecords so stale
// findings retracted in the same generation cannot cause false ambiguity.
func TestFindingMaterializationRunsIncidentCorrelationAfterRetract(t *testing.T) {
	t.Parallel()
	var events []string
	env := facts.Envelope{
		FactID:        "gd-1",
		ScopeID:       "aws:123456789012:us-east-1",
		GenerationID:  "gen-2",
		FactKind:      cloud.SecurityFindingFactKind,
		SchemaVersion: "1.0.0",
		Payload:       baseFindingPayload("0123456789abcdef0123456789abcdef", "dk-1", "guardduty", "HIGH", "ACTIVE", nil),
	}
	h := Handler{
		FactLoader:          stubFactLoader{envelopes: []facts.Envelope{env}},
		GraphWriter:         orderRecordingGraphWriter{log: &events},
		IncidentCorrelation: &recordingIncidentCorrelation{log: &events},
	}
	intent := reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "aws:123456789012:us-east-1",
		GenerationID: "gen-2",
		Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
	}
	if _, err := h.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	want := []string{"write_findings", "retract_findings", "reconcile_incident_correlation"}
	if !slices.Equal(events, want) {
		t.Fatalf("event order = %v, want %v", events, want)
	}
}
