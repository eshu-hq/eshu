// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	incidentfacts "github.com/eshu-hq/eshu/go/internal/facts/incident"
	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
)

// recordingFindingCorrelation captures the evidence the hook built.
type recordingFindingCorrelation struct {
	calls    int
	evidence []bridge.IncidentEvidence
	err      error
}

// ReconcileIncidents records the call.
func (r *recordingFindingCorrelation) ReconcileIncidents(_ context.Context, _, _ string, incidents []bridge.IncidentEvidence) error {
	r.calls++
	r.evidence = incidents
	return r.err
}

// findingAlertRecord is one GuardDuty alert under incident P1.
func findingAlertRecord() facts.Envelope {
	return facts.Envelope{
		FactID: "f-alert-1", FactKind: incidentfacts.IncidentAlertFactKind, SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"provider": "pagerduty", "alert_id": "A1", "incident_id": "P1",
			"alert_key":  "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc",
			"summary":    "Trojan:EC2/DNSDataExfiltration",
			"created_at": "2026-12-08T16:05:00Z",
		},
	}
}

// TestIncidentRoutingHandlerReconcilesFindingCorrelation proves the hook
// runs after commit with evidence joined from the record and its alerts,
// keyed by the topology Incident uid.
func TestIncidentRoutingHandlerReconcilesFindingCorrelation(t *testing.T) {
	t.Parallel()
	rec := &recordingFindingCorrelation{}
	handler := IncidentRoutingMaterializationHandler{
		Loader:             staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{trackingRecord(), findingAlertRecord()}}},
		Writer:             noopIncidentRoutingWriter{},
		FindingCorrelation: rec,
	}
	if _, err := handler.Handle(context.Background(), trackingIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if rec.calls != 1 || len(rec.evidence) != 1 {
		t.Fatalf("correlation calls = %d evidence = %v, want one incident", rec.calls, rec.evidence)
	}
	ev := rec.evidence[0]
	if ev.IncidentUID != pagerdutyNodeUID(topologyLabelIncident, "P1") || ev.AlertKey == "" || ev.Summary == "" || ev.CreatedAt.IsZero() {
		t.Fatalf("evidence = %+v, want topology uid with alert proof and time", ev)
	}
}

// TestIncidentRoutingHandlerFailsWhenFindingCorrelationFails proves the
// hook error fails the intent so the queue retries.
func TestIncidentRoutingHandlerFailsWhenFindingCorrelationFails(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("bridge unavailable")
	handler := IncidentRoutingMaterializationHandler{
		Loader:             staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{trackingRecord()}}},
		Writer:             noopIncidentRoutingWriter{},
		FindingCorrelation: &recordingFindingCorrelation{err: sentinel},
	}
	if _, err := handler.Handle(context.Background(), trackingIntent()); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the wrapped correlation error", err)
	}
}
