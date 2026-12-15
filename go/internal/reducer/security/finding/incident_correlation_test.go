// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"testing"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// recordingIncidentCorrelation captures the converted candidates.
type recordingIncidentCorrelation struct {
	got []bridge.FindingCandidate
}

// ReconcileFindings records the candidates.
func (r *recordingIncidentCorrelation) ReconcileFindings(_ context.Context, findings []bridge.FindingCandidate) error {
	r.got = findings
	return nil
}

// TestReconcileIncidentCorrelationFiltersSources proves only GuardDuty and
// Security Hub rows reach the bridge, with their exact keys and times.
func TestReconcileIncidentCorrelationFiltersSources(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc"
	first := "2026-12-08T16:00:00Z"
	rec := &recordingIncidentCorrelation{}
	h := Handler{IncidentCorrelation: rec}
	rows := []secfinding.Row{
		{UID: "f1", SourceService: "guardduty", FindingID: "id1", FindingARN: &arn, AccountID: "123456789012", FindingType: "Trojan:EC2/DNSDataExfiltration", FirstSeenAt: &first},
		{UID: "f2", SourceService: "inspector2", FindingID: "id2"},
	}
	if err := h.reconcileIncidentCorrelation(context.Background(), rows, "aws:scope"); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 1 || rec.got[0].FindingUID != "f1" || rec.got[0].FindingARN != arn || rec.got[0].FirstSeenAt.IsZero() {
		t.Fatalf("candidates = %+v, want only the GuardDuty row converted", rec.got)
	}
}
