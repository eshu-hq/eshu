// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// BuildReducerIntent enqueues one reducer intent when a scope generation
// carries PagerDuty incident-routing evidence: an incident.record fact or a
// registered incident-routing source fact. The intent is anchored to the
// earliest such fact in original input order across every candidate kind, so
// the reducer claim stays stable across reprojections. When no fact triggers
// and the generation is a complete, non-first generation of an eligible
// collector with none of the zero-refresh blocker kinds, it falls back to a
// zero-refresh intent (#12436) with empty FactID so the reducer can prune
// stale pagerduty_entities_current and incidents_current rows and retract
// graph evidence. The projector never compares declared, applied, or live
// routing evidence and never decodes the payload; the reducer owns
// IncidentRoutingEvidence materialization.
func BuildIncidentRoutingReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(func(facts.Envelope) bool { return true }, incidentRoutingCandidateKinds()...)
	if !ok {
		return buildIncidentRoutingZeroRefreshReducerIntent(scopeValue, generation, lookup)
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       reducer.DomainIncidentRoutingMaterialization,
		EntityKey:    "incident_routing_materialization:" + scopeValue.ScopeID,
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
