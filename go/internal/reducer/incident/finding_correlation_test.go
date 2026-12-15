// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"testing"
	"time"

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

// TestIncidentFindingEvidenceRules covers provider gating, tombstone skipping,
// alert-only dropping, multi-alert joinProof, earliest-alert timestamp
// precedence over earlier env.ObservedAt, ObservedAt fallback, and sorting.
func TestIncidentFindingEvidenceRules(t *testing.T) {
	t.Parallel()
	earlyObserved := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	alertEarly := time.Date(2026, 12, 8, 16, 1, 0, 0, time.UTC)
	alertLate := time.Date(2026, 12, 8, 16, 9, 0, 0, time.UTC)

	raw := []facts.Envelope{
		// P2 record with earlier ObservedAt than its alerts: alert time MUST win.
		{
			FactID: "rec-p2", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			ObservedAt: earlyObserved,
			Payload: map[string]any{
				"provider": "PagerDuty", "provider_incident_id": "P2", "title": "P2 title",
			},
		},
		// Two alerts for P2: late alert first, earlier alert second; plus blank fields.
		{
			FactID: "a-p2-late", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A2", "incident_id": "P2",
				"alert_key": "k-late", "summary": "s-late", "created_at": alertLate.Format(time.RFC3339),
			},
		},
		{
			FactID: "a-p2-early", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A1", "incident_id": "P2",
				"alert_key": "k-early", "summary": "  ", "created_at": alertEarly.Format(time.RFC3339),
			},
		},
		// P1 record with no alerts -> falls back to env.ObservedAt, sorts before P2.
		{
			FactID: "rec-p1", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			ObservedAt: earlyObserved,
			Payload: map[string]any{
				"provider": "pagerduty", "provider_incident_id": "P1", "title": "P1 title",
			},
		},
		// Alert with no created_at on P1 -> still falls back to ObservedAt.
		{
			FactID: "a-p1-notime", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A3", "incident_id": "P1",
				"alert_key": "k-p1",
			},
		},
		// Tombstone record must be skipped.
		{
			FactID: "rec-tomb", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			IsTombstone: true,
			Payload: map[string]any{
				"provider": "pagerduty", "provider_incident_id": "PTOMB", "title": "gone",
			},
		},
		// Non-PagerDuty provider must be skipped.
		{
			FactID: "rec-opsgenie", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "opsgenie", "provider_incident_id": "OG1", "title": "other provider",
			},
		},
		// Alert-only (no incident.record) must be dropped.
		{
			FactID: "a-orphan", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A9", "incident_id": "PORPHAN",
				"alert_key": "orphan-key",
			},
		},
	}

	got := incidentFindingEvidence("pd:scope", "gen-1", raw)
	if len(got) != 2 {
		t.Fatalf("evidence = %+v, want 2 PagerDuty records (P1, P2)", got)
	}
	if got[0].IncidentUID >= got[1].IncidentUID {
		t.Fatalf("evidence not sorted by IncidentUID: %s >= %s", got[0].IncidentUID, got[1].IncidentUID)
	}
	byUID := map[string]bridge.IncidentEvidence{}
	for _, ev := range got {
		byUID[ev.IncidentUID] = ev
	}
	p1, ok := byUID[pagerdutyNodeUID(topologyLabelIncident, "P1")]
	if !ok {
		t.Fatalf("missing P1 in %+v", got)
	}
	if !p1.CreatedAt.Equal(earlyObserved) || p1.AlertKey != "k-p1" {
		t.Fatalf("P1 = %+v, want ObservedAt fallback and k-p1", p1)
	}
	p2, ok := byUID[pagerdutyNodeUID(topologyLabelIncident, "P2")]
	if !ok {
		t.Fatalf("missing P2 in %+v", got)
	}
	if !p2.CreatedAt.Equal(alertEarly) {
		t.Fatalf("P2 CreatedAt = %v, want earliest alert time %v (not earlier ObservedAt %v)", p2.CreatedAt, alertEarly, earlyObserved)
	}
	if p2.AlertKey != "k-late\nk-early" || p2.Summary != "s-late" {
		t.Fatalf("P2 joined proofs = key:%q summary:%q, want joined non-blank alerts", p2.AlertKey, p2.Summary)
	}
	if !parseIncidentTime("not-a-time").IsZero() {
		t.Fatal("parseIncidentTime must return zero for invalid timestamps")
	}
}
