// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package routing

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildReducerIntent enqueues one reducer intent when a scope generation
// carries PagerDuty incident-routing evidence: an incident.record fact or a
// registered incident-routing source fact. The intent is anchored to the
// earliest such fact in original input order across every candidate kind, so
// the reducer claim stays stable across reprojections. The projector never
// compares declared, applied, or live routing evidence and never decodes the
// payload; the reducer owns IncidentRoutingEvidence materialization.
func BuildReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(func(facts.Envelope) bool { return true }, incidentRoutingCandidateKinds()...)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainIncidentRoutingMaterialization,
		EntityKey:    "incident_routing_materialization:" + scopeID,
		Reason:       "pagerduty incident-routing evidence observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// incidentRoutingCandidateKinds is the trigger set shared by BuildReducerIntent
// and the zero-refresh builder: incident.record, incident.alert, and every
// registered incident-routing source fact kind.
func incidentRoutingCandidateKinds() []string {
	return append(
		[]string{factsincident.IncidentRecordFactKind, factsincident.IncidentAlertFactKind},
		factsincident.IncidentRoutingFactKinds()...,
	)
}
