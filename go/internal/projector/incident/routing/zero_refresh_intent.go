// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package routing

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// incidentRoutingZeroRefreshCollectors is the closed set of collector kinds
// that own pagerduty_entities_current or incidents_current rows (#12436):
// the PagerDuty collector observes routing and incidents, and the
// terraform_state collector emits incident_routing.applied_pagerduty_resource.
// Git-declared routing evidence rides content_entities metadata rather than
// read-model rows, so git is not listed.
// TestIncidentRoutingZeroRefreshCollectorsClosedSet pins this list.
var incidentRoutingZeroRefreshCollectors = []scope.CollectorKind{
	scope.CollectorPagerDuty,
	scope.CollectorTerraformState,
}

// BuildIncidentRoutingZeroRefreshReducerIntent enqueues one zero-refresh
// intent on the incident_routing_materialization lane (#12436) when a
// complete, non-first generation of an eligible collector carries none of
// the incident-routing candidate kinds BuildReducerIntent triggers on.
//
// The intent reuses the fact-triggered intent's Domain and EntityKey with an
// empty FactID, so both share one reducer work_item_id; the caller emits it
// only when BuildReducerIntent returned false. The reducer handler probes
// pagerduty_entities_current and incidents_current under the scope's
// conflict lease and runs the normal complete-generation path, which
// retracts the read models and graph evidence, only when prior rows exist.
func BuildIncidentRoutingZeroRefreshReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if !projectorintent.ZeroRefreshEligible(scopeValue, generation, lookup, incidentRoutingZeroRefreshCollectors...) {
		return projectorintent.ReducerIntent{}, false
	}
	if _, ok := lookup.FirstAcrossKinds(func(facts.Envelope) bool { return true }, incidentRoutingCandidateKinds()...); ok {
		return projectorintent.ReducerIntent{}, false
	}
	sourceSystem := strings.TrimSpace(scopeValue.SourceSystem)
	if sourceSystem == "" {
		sourceSystem = string(scopeValue.CollectorKind)
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       reducer.DomainIncidentRoutingMaterialization,
		EntityKey:    "incident_routing_materialization:" + scopeValue.ScopeID,
		Reason:       "complete generation carried no incident-routing facts (zero-refresh)",
		FactID:       "",
		SourceSystem: sourceSystem,
		Payload:      map[string]any{reducercontract.PayloadKeyZeroRefresh: true},
	}, true
}
