// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

type recordingWriter struct {
	writes []pgpd.GenerationWrite
}

func (w *recordingWriter) ReplaceScopeGeneration(_ context.Context, write pgpd.GenerationWrite) (pgpd.WriteResult, error) {
	w.writes = append(w.writes, write)
	return pgpd.WriteResult{
		EntitiesUpserted:  int64(len(write.Entities)),
		IncidentsUpserted: int64(len(write.Incidents)),
		PruneStatus:       pgpd.PruneStatusApplied,
	}, nil
}

func TestProjectorProjectsAllPagerDutyKindsAndCorrelatesAlerts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "pagerduty:acct:prod",
		GenerationID:      "gen-1",
		ReconcileComplete: true,
		Envelopes: []facts.Envelope{
			{
				FactID: "f-svc", FactKind: factsincident.IncidentRoutingObservedPagerDutyServiceFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "source_class": "observed", "source_kind": "pagerduty_api",
					"outcome": "observed", "resource_class": "service", "provider_object_id": "PSVC1",
					"scope_id": "pagerduty:acct:prod", "declared_match_state": "matched",
					"redaction_state": "redacted", "service_id": "PSVC1",
					"name": "Checkout API", "escalation_policy_id": "PEP1",
					"team_ids": []any{"PTEAM1"}, "team_names": []any{"Payments"},
				},
			},
			{
				FactID: "f-int", FactKind: factsincident.IncidentRoutingObservedPagerDutyIntegrationFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "source_class": "observed", "source_kind": "pagerduty_api",
					"outcome": "observed", "resource_class": "service_integration", "provider_object_id": "PINT1",
					"scope_id": "pagerduty:acct:prod", "declared_match_state": "matched",
					"redaction_state": "redacted", "integration_id": "PINT1",
					"service_reference": "PSVC1", "name": "Grafana", "vendor_name": "Grafana",
				},
			},
			{
				FactID: "f-ep", FactKind: factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "policy_id": "PEP1", "name": "Payments Primary",
				},
			},
			{
				FactID: "f-sched", FactKind: factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "schedule_id": "PSCH1", "name": "Payments On-Call", "time_zone": "UTC",
				},
			},
			{
				FactID: "f-dep", FactKind: factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "dependency_id": "PDEP1",
					"dependent_service_id": "PBIZ1", "supporting_service_id": "PSVC1",
					"dependency_type": "business_service_dependency",
				},
			},
			{
				FactID: "f-inc", FactKind: factsincident.IncidentRecordFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "provider_incident_id": "PINC1",
					"title": "Checkout 5xx", "status": "triggered", "urgency": "high",
					"service_id": "PSVC1", "service_name": "Checkout API",
				},
			},
			{
				FactID: "f-alert", FactKind: factsincident.IncidentAlertFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "alert_id": "PALERT1", "incident_id": "PINC1",
					"status": "triggered", "severity": "critical", "summary": "5xx > 5%", "rule_name": "CheckoutHigh5xx",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if !res.Complete || len(res.Quarantined) != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(writer.writes))
	}
	// 5 entities + 1 materialized team entity = 6
	if len(writer.writes[0].Entities) != 6 {
		t.Fatalf("entities = %d, want 6", len(writer.writes[0].Entities))
	}
	if len(writer.writes[0].Incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(writer.writes[0].Incidents))
	}
	inc := writer.writes[0].Incidents[0]
	if inc.AlertCount != 1 || len(inc.TriggeringAlerts) != 1 || inc.TriggeredByRule != "CheckoutHigh5xx" {
		t.Fatalf("incident = %+v", inc)
	}
}

// TestProjectorAlertTombstoneRemovesAlertFromBundle proves an
// incident.alert tombstone removes that alert from the incident's
// triggering_alerts in the same generation, in either envelope order, so an
// explicit delete never leaves a stale alert behind until the next
// generation happens to overwrite the incident row.
func TestProjectorAlertTombstoneRemovesAlertFromBundle(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	record := facts.Envelope{
		FactID: "f-inc", FactKind: factsincident.IncidentRecordFactKind,
		SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
		Payload: map[string]any{
			"provider": "pagerduty", "provider_incident_id": "PINC1",
			"title": "Checkout 5xx", "status": "triggered", "urgency": "high",
			"service_id": "PSVC1", "service_name": "Checkout API",
		},
	}
	alert := func(id, alertID string, tombstone bool) facts.Envelope {
		return facts.Envelope{
			FactID: id, FactKind: factsincident.IncidentAlertFactKind,
			SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
			IsTombstone: tombstone,
			Payload: map[string]any{
				"provider": "pagerduty", "alert_id": alertID, "incident_id": "PINC1",
				"status": "triggered", "severity": "critical", "summary": "5xx > 5%", "rule_name": "CheckoutHigh5xx",
			},
		}
	}

	cases := map[string][]facts.Envelope{
		"tombstone after live alerts": {
			record, alert("f-a1", "PALERT1", false), alert("f-a2", "PALERT2", false), alert("f-a1t", "PALERT1", true),
		},
		"tombstone before live alerts": {
			record, alert("f-a1t", "PALERT1", true), alert("f-a1", "PALERT1", false), alert("f-a2", "PALERT2", false),
		},
	}
	for name, envelopes := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			writer := &recordingWriter{}
			projector := NewProjector(writer, nil)
			_, err := projector.Project(context.Background(), Request{
				ScopeID: "pagerduty:acct:prod", GenerationID: "gen-1",
				ReconcileComplete: true, Envelopes: envelopes,
			})
			if err != nil {
				t.Fatalf("Project() error = %v", err)
			}
			if len(writer.writes) != 1 || len(writer.writes[0].Incidents) != 1 {
				t.Fatalf("writes = %+v, want one write with one incident", writer.writes)
			}
			inc := writer.writes[0].Incidents[0]
			if len(inc.TriggeringAlerts) != 1 || inc.TriggeringAlerts[0].AlertID != "PALERT2" {
				t.Fatalf("triggering_alerts = %+v, want only PALERT2 after PALERT1 tombstone", inc.TriggeringAlerts)
			}
			if inc.AlertCount != 1 {
				t.Fatalf("alert_count = %d, want 1", inc.AlertCount)
			}
		})
	}
}

// TestProjectorQuarantinesBlankIdentityFacts proves facts whose required
// identity is present but whitespace-only are quarantined per-fact instead of
// reaching the current-state store, which rejects a blank entity/incident key
// for the whole batch and would abort the generation for every valid fact.
func TestProjectorQuarantinesBlankIdentityFacts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "pagerduty:acct:prod",
		GenerationID:      "gen-blank",
		ReconcileComplete: true,
		Envelopes: []facts.Envelope{
			{
				FactID: "f-blank-svc", FactKind: factsincident.IncidentRoutingObservedPagerDutyServiceFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "source_class": "observed", "source_kind": "pagerduty_api",
					"outcome": "observed", "resource_class": "service", "provider_object_id": " ",
					"scope_id": "pagerduty:acct:prod", "declared_match_state": "matched",
					"redaction_state": "redacted", "service_id": " ",
				},
			},
			{
				FactID: "f-blank-inc", FactKind: factsincident.IncidentRecordFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "provider_incident_id": "  ", "title": "ghost",
				},
			},
			{
				FactID: "f-good-inc", FactKind: factsincident.IncidentRecordFactKind,
				SchemaVersion: "1.0.0", FencingToken: 5, ObservedAt: now,
				Payload: map[string]any{
					"provider": "pagerduty", "provider_incident_id": "PINC9", "title": "real",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	got := map[string]string{}
	for _, q := range res.Quarantined {
		got[q.FactID] = q.Field
	}
	if got["f-blank-svc"] != "service_id" || got["f-blank-inc"] != "provider_incident_id" || len(got) != 2 {
		t.Fatalf("quarantined = %+v, want f-blank-svc/service_id and f-blank-inc/provider_incident_id", res.Quarantined)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(writer.writes))
	}
	if len(writer.writes[0].Entities) != 0 {
		t.Fatalf("entities = %+v, want none", writer.writes[0].Entities)
	}
	if len(writer.writes[0].Incidents) != 1 || writer.writes[0].Incidents[0].IncidentID != "PINC9" {
		t.Fatalf("incidents = %+v, want only PINC9", writer.writes[0].Incidents)
	}
	if res.Complete {
		t.Fatal("Complete = true, want false when facts were quarantined")
	}
}

// ProbeScope satisfies the Writer probe; these tests never call it.
func (*recordingWriter) ProbeScope(context.Context, string, string) (ScopeProbe, error) {
	return ScopeProbe{}, nil
}
