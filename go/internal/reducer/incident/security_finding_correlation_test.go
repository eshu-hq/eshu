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
	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incident/finding"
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
	if ev.IncidentUID != pagerdutyNodeUID(topologyLabelIncident, "pagerduty", "P1") || ev.AlertKey == "" || ev.Summary == "" || ev.CreatedAt.IsZero() {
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
	p1, ok := byUID[pagerdutyNodeUID(topologyLabelIncident, "pagerduty", "P1")]
	if !ok {
		t.Fatalf("missing P1 in %+v", got)
	}
	if !p1.CreatedAt.Equal(earlyObserved) || p1.AlertKey != "k-p1" {
		t.Fatalf("P1 = %+v, want ObservedAt fallback and k-p1", p1)
	}
	p2, ok := byUID[pagerdutyNodeUID(topologyLabelIncident, "pagerduty", "P2")]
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

// TestIncidentFindingEvidenceMutationGuards pins the remaining branch
// boundaries in incidentFindingEvidence: zero ObservedAt never overwrites an
// earlier non-zero fallback (and stays zero when alone), non-PagerDuty and
// invalid incident.alert facts never leak into an incident's proofs or time,
// and blank/unparseable alert CreatedAt never overwrites a valid alert time
// regardless of ordering.
func TestIncidentFindingEvidenceMutationGuards(t *testing.T) {
	t.Parallel()
	obsEarly := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	obsLate := time.Date(2026, 12, 8, 15, 30, 0, 0, time.UTC)
	alertValid := time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC)
	opsgenieEarlier := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)

	raw := []facts.Envelope{
		// P1: late ObservedAt, then earlier ObservedAt, then zero ObservedAt
		// (must keep obsEarly, never overwrite with zero).
		{
			FactID: "r-p1-late", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			ObservedAt: obsLate,
			Payload:    map[string]any{"provider": "pagerduty", "provider_incident_id": "P1", "title": "P1"},
		},
		{
			FactID: "r-p1-early", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			ObservedAt: obsEarly,
			Payload:    map[string]any{"provider": "pagerduty", "provider_incident_id": "P1", "title": "P1"},
		},
		{
			FactID: "r-p1-zero", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			Payload: map[string]any{"provider": "pagerduty", "provider_incident_id": "P1", "title": "P1"},
		},
		// Valid non-PagerDuty alert targeting P1 must not leak key/summary/time.
		{
			FactID: "a-p1-opsgenie", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "opsgenie", "alert_id": "OG-A1", "incident_id": "P1",
				"alert_key": "opsgenie-key", "summary": "opsgenie-summary",
				"created_at": opsgenieEarlier.Format(time.RFC3339),
			},
		},
		// Invalid PagerDuty alert payload (missing required alert_id) must be skipped.
		{
			FactID: "a-p1-invalid", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "incident_id": "P1",
				"alert_key": "invalid-key", "summary": "invalid-summary",
			},
		},
		// P0: single record with zero ObservedAt and no alerts -> CreatedAt stays zero.
		{
			FactID: "r-p0-zero", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			Payload: map[string]any{"provider": "pagerduty", "provider_incident_id": "P0", "title": "P0"},
		},
		// P2: invalid alert time before valid alert time, then invalid alert time after valid.
		{
			FactID: "r-p2", FactKind: factKindIncidentRecord, SchemaVersion: "1.0.0",
			ObservedAt: obsEarly,
			Payload:    map[string]any{"provider": "pagerduty", "provider_incident_id": "P2", "title": "P2"},
		},
		{
			FactID: "a-p2-bad-before", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A2-1", "incident_id": "P2",
				"created_at": "not-a-timestamp",
			},
		},
		{
			FactID: "a-p2-good", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A2-2", "incident_id": "P2",
				"created_at": alertValid.Format(time.RFC3339),
			},
		},
		{
			FactID: "a-p2-bad-after", FactKind: factKindIncidentAlert, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": "A2-3", "incident_id": "P2",
			},
		},
	}

	got := incidentFindingEvidence("pd:scope", "gen-1", raw)
	byUID := map[string]bridge.IncidentEvidence{}
	for _, ev := range got {
		byUID[ev.IncidentUID] = ev
	}
	if p0 := byUID[pagerdutyNodeUID(topologyLabelIncident, "pagerduty", "P0")]; !p0.CreatedAt.IsZero() {
		t.Fatalf("P0 CreatedAt = %v, want zero when ObservedAt and alerts are absent", p0.CreatedAt)
	}
	p1 := byUID[pagerdutyNodeUID(topologyLabelIncident, "pagerduty", "P1")]
	if !p1.CreatedAt.Equal(obsEarly) || p1.AlertKey != "" || p1.Summary != "" {
		t.Fatalf("P1 = %+v, want CreatedAt=%v and no leaked non-PagerDuty/invalid alert fields", p1, obsEarly)
	}
	p2 := byUID[pagerdutyNodeUID(topologyLabelIncident, "pagerduty", "P2")]
	if !p2.CreatedAt.Equal(alertValid) {
		t.Fatalf("P2 CreatedAt = %v, want valid alert time %v preserved across bad alert times", p2.CreatedAt, alertValid)
	}
}
