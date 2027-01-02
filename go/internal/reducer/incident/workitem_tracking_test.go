// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	incidentfacts "github.com/eshu-hq/eshu/go/internal/facts/incident"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
)

type recordingWorkItemTracking struct {
	calls []string
	facts int
	err   error
}

func (r *recordingWorkItemTracking) ReconcileIncidentTracking(_ context.Context, scopeID, generationID string, records []facts.Envelope) error {
	r.calls = append(r.calls, scopeID+"/"+generationID)
	r.facts = len(records)
	return r.err
}

func trackingIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "int-track", Domain: reducercontract.DomainIncidentRoutingMaterialization,
		ScopeID: "pd:acme", GenerationID: "gen-1",
	}
}

func trackingRecord() facts.Envelope {
	return facts.Envelope{
		FactID: "f-inc-1", FactKind: incidentfacts.IncidentRecordFactKind, SchemaVersion: "1.0.0",
		Payload: map[string]any{"provider": "pagerduty", "provider_incident_id": "P1", "source_url": "https://acme.pagerduty.com/incidents/P1"},
	}
}

func TestIncidentRoutingHandlerReconcilesWorkItemTrackingAfterCommit(t *testing.T) {
	t.Parallel()
	tracking := &recordingWorkItemTracking{}
	handler := IncidentRoutingMaterializationHandler{
		Loader:           staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{trackingRecord()}}},
		Writer:           noopIncidentRoutingWriter{},
		WorkItemTracking: tracking,
	}
	if _, err := handler.Handle(context.Background(), trackingIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(tracking.calls) != 1 || tracking.calls[0] != "pd:acme/gen-1" || tracking.facts != 1 {
		t.Fatalf("tracking calls = %v facts = %d, want one call with the generation's facts", tracking.calls, tracking.facts)
	}
}

func TestIncidentRoutingHandlerFailsWhenWorkItemTrackingFails(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("neo4j unavailable")
	handler := IncidentRoutingMaterializationHandler{
		Loader:           staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{trackingRecord()}}},
		Writer:           noopIncidentRoutingWriter{},
		WorkItemTracking: &recordingWorkItemTracking{err: sentinel},
	}
	if _, err := handler.Handle(context.Background(), trackingIntent()); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the wrapped tracking error so the queue retries", err)
	}
}

// TestWorkItemIncidentUIDMatchesTheTopologyWriter pins the TRACKED_BY bridge
// to the Incident uid the PagerDuty topology writer MERGEs.
func TestWorkItemIncidentUIDMatchesTheTopologyWriter(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"P1", " PABC123 ", "Q0X"} {
		if got, want := graphmodel.IncidentUID(id), pagerdutyNodeUID(topologyLabelIncident, "pagerduty", id); got != want {
			t.Fatalf("IncidentUID(%q) = %s, want the topology uid %s", id, got, want)
		}
		if got, want := pagerdutyNodeUID(topologyLabelIncident, "", id), pagerdutyNodeUID(topologyLabelIncident, "pagerduty", id); got != want {
			t.Fatalf("blank provider uid = %s, want pagerduty default %s", got, want)
		}
	}
}
