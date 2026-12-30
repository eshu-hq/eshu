// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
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

// incidentRoutingZeroRefreshBlockerKinds is every fact kind whose presence
// suppresses the zero-refresh intent: the incident-routing candidate kinds
// BuildReducerIntent triggers on plus every incident-context kind the
// PagerDuty collector produces, including the read-only change.record and
// incident.lifecycle_event. A generation carrying any of them is not an
// empty observation, so a partial PagerDuty generation that emitted only
// read-only kinds never prunes pagerduty_entities_current or
// incidents_current. TestIncidentRoutingZeroRefreshBlockersCoverPagerDutyProducer
// pins the coverage against the family's producer declaration.
func incidentRoutingZeroRefreshBlockerKinds() []string {
	kinds := slices.Concat(incidentRoutingCandidateKinds(), factsincident.IncidentContextFactKinds())
	slices.Sort(kinds)
	return slices.Compact(kinds)
}

// buildIncidentRoutingZeroRefreshReducerIntent enqueues one zero-refresh
// intent on the incident_routing_materialization lane (#12436) when a
// complete, non-first generation of an eligible collector carries none of
// the zero-refresh blocker kinds: the incident-routing candidate kinds
// BuildReducerIntent triggers on plus every PagerDuty incident-context kind.
//
// The intent reuses the fact-triggered intent's Domain and EntityKey with an
// empty FactID, so both share one reducer work_item_id; BuildReducerIntent
// calls this helper only when no candidate fact triggered. The reducer handler
// probes pagerduty_entities_current and incidents_current under the scope's
// conflict lease and, only when prior rows exist (or on retry) and the
// generation is still active, prunes the read models under the active-generation
// fence first and then retracts the graph evidence.
func buildIncidentRoutingZeroRefreshReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if !projectorintent.ZeroRefreshEligible(scopeValue, generation, lookup, incidentRoutingZeroRefreshCollectors...) {
		return projectorintent.ReducerIntent{}, false
	}
	if _, ok := lookup.FirstAcrossKinds(func(facts.Envelope) bool { return true }, incidentRoutingZeroRefreshBlockerKinds()...); ok {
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
