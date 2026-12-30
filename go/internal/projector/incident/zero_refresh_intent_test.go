// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func routingZeroRefreshScope(kind scope.CollectorKind) scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:                  testScopeID,
		SourceSystem:             string(kind),
		CollectorKind:            kind,
		PreviousGenerationExists: true,
	}
}

func routingZeroRefreshGeneration() scope.ScopeGeneration {
	return scope.ScopeGeneration{GenerationID: testGenerationID, ScopeID: testScopeID}
}

// TestBuildIncidentRoutingZeroRefreshReducerIntentEmitted is U7's positive
// case: complete, non-first pagerduty and terraform_state generations with
// no routing or incident facts enqueue exactly one zero-refresh intent.
func TestBuildIncidentRoutingZeroRefreshReducerIntentEmitted(t *testing.T) {
	t.Parallel()

	for _, kind := range []scope.CollectorKind{scope.CollectorPagerDuty, scope.CollectorTerraformState} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			other := facts.Envelope{FactID: "tf-1", FactKind: "terraform_state_resource"}
			got, ok := buildIncidentRoutingZeroRefreshReducerIntent(routingZeroRefreshScope(kind), routingZeroRefreshGeneration(), projectorintent.NewFactLookup([]facts.Envelope{other}))
			if !ok {
				t.Fatal("ok = false, want true")
			}
			want := projectorintent.ReducerIntent{
				ScopeID:      testScopeID,
				GenerationID: testGenerationID,
				Domain:       reducer.DomainIncidentRoutingMaterialization,
				EntityKey:    "incident_routing_materialization:" + testScopeID,
				Reason:       "complete generation carried no incident-routing facts (zero-refresh)",
				FactID:       "",
				SourceSystem: string(kind),
				Payload:      map[string]any{reducercontract.PayloadKeyZeroRefresh: true},
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("intent = %#v\nwant %#v", got, want)
			}
		})
	}
}

// TestBuildIncidentRoutingZeroRefreshReducerIntentSuppressed is U7's
// negative matrix: delta, first generation, any candidate fact, and
// ineligible collectors (git included) emit nothing.
func TestBuildIncidentRoutingZeroRefreshReducerIntentSuppressed(t *testing.T) {
	t.Parallel()

	firstScope := routingZeroRefreshScope(scope.CollectorPagerDuty)
	firstScope.PreviousGenerationExists = false
	deltaGeneration := routingZeroRefreshGeneration()
	deltaGeneration.IsDelta = true
	deltaRepo := facts.Envelope{FactID: "repo-1", FactKind: "repository", Payload: map[string]any{"delta_generation": true, "path": "/r"}}

	cases := []struct {
		name       string
		scope      scope.IngestionScope
		generation scope.ScopeGeneration
		facts      []facts.Envelope
	}{
		{name: "generation flagged delta", scope: routingZeroRefreshScope(scope.CollectorPagerDuty), generation: deltaGeneration},
		{name: "repository delta_generation", scope: routingZeroRefreshScope(scope.CollectorTerraformState), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{deltaRepo}},
		{name: "first generation", scope: firstScope, generation: routingZeroRefreshGeneration()},
		{name: "incident.record present", scope: routingZeroRefreshScope(scope.CollectorPagerDuty), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("i-1", factsincident.IncidentRecordFactKind, "pagerduty", "pagerduty")}},
		{name: "incident.alert present", scope: routingZeroRefreshScope(scope.CollectorPagerDuty), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("a-1", factsincident.IncidentAlertFactKind, "pagerduty", "pagerduty")}},
		{name: "applied pagerduty resource present", scope: routingZeroRefreshScope(scope.CollectorTerraformState), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("r-1", factsincident.IncidentRoutingAppliedPagerDutyResourceFactKind, "terraform_state", "terraform_state")}},
		{name: "change.record only (pagerduty)", scope: routingZeroRefreshScope(scope.CollectorPagerDuty), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("c-1", factsincident.ChangeRecordFactKind, "pagerduty", "pagerduty")}},
		{name: "incident.lifecycle_event only (pagerduty)", scope: routingZeroRefreshScope(scope.CollectorPagerDuty), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("l-1", factsincident.IncidentLifecycleEventFactKind, "pagerduty", "pagerduty")}},
		{name: "change.record only (terraform_state)", scope: routingZeroRefreshScope(scope.CollectorTerraformState), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("c-2", factsincident.ChangeRecordFactKind, "terraform_state", "terraform_state")}},
		{name: "coverage warning present", scope: routingZeroRefreshScope(scope.CollectorPagerDuty), generation: routingZeroRefreshGeneration(), facts: []facts.Envelope{incidentEnvelope("w-1", factsincident.IncidentRoutingCoverageWarningFactKind, "pagerduty", "pagerduty")}},
		{name: "git collector", scope: routingZeroRefreshScope(scope.CollectorGit), generation: routingZeroRefreshGeneration()},
		{name: "aws collector", scope: routingZeroRefreshScope(scope.CollectorAWS), generation: routingZeroRefreshGeneration()},
		{name: "grafana collector", scope: routingZeroRefreshScope(scope.CollectorGrafana), generation: routingZeroRefreshGeneration()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, ok := buildIncidentRoutingZeroRefreshReducerIntent(tc.scope, tc.generation, projectorintent.NewFactLookup(tc.facts)); ok {
				t.Fatalf("unexpected zero-refresh intent: %#v", got)
			}
		})
	}
}

// TestIncidentRoutingZeroRefreshCollectorsClosedSet pins the eligible
// collector allowlist (#12436): the PagerDuty collector observes routing
// and incidents, and the terraform_state collector emits
// incident_routing.applied_pagerduty_resource
// (the satellite Terraform-state parser PagerDuty applied path).
func TestIncidentRoutingZeroRefreshCollectorsClosedSet(t *testing.T) {
	t.Parallel()
	want := []scope.CollectorKind{scope.CollectorPagerDuty, scope.CollectorTerraformState}
	if !reflect.DeepEqual(incidentRoutingZeroRefreshCollectors, want) {
		t.Fatalf("incidentRoutingZeroRefreshCollectors = %v, want %v", incidentRoutingZeroRefreshCollectors, want)
	}
}

// TestIncidentRoutingCandidateKindsCoverReadModelBindings proves every kind
// the PagerDuty read models project is a candidate kind, so a generation
// carrying any read-model input never takes the zero-refresh path.
func TestIncidentRoutingCandidateKindsCoverReadModelBindings(t *testing.T) {
	t.Parallel()
	candidates := incidentRoutingCandidateKinds()
	bindings := slices.Concat(incidentreadmodel.IncidentRoutingReadModelBinding.Kinds, incidentreadmodel.IncidentContextReadModelBinding.Kinds)
	for _, kind := range bindings {
		if !slices.Contains(candidates, kind) {
			t.Fatalf("read-model kind %q is not an incident-routing candidate kind", kind)
		}
	}
}

// TestIncidentRoutingZeroRefreshBlockersCoverPagerDutyProducer proves every
// fact kind the PagerDuty collector produces blocks the zero-refresh intent,
// so a partial PagerDuty generation that emitted only read-only kinds
// (change.record, incident.lifecycle_event) never prunes the read models.
func TestIncidentRoutingZeroRefreshBlockersCoverPagerDutyProducer(t *testing.T) {
	t.Parallel()
	blockers := incidentRoutingZeroRefreshBlockerKinds()
	var producerKinds []string
	for _, producer := range factsincident.IncidentContextFamilyDeclaration.Producers {
		producerKinds = append(producerKinds, producer.Kinds...)
	}
	if len(producerKinds) == 0 {
		t.Fatal("incident_context family declares no producer kinds")
	}
	for _, kind := range slices.Concat(producerKinds, factsincident.IncidentContextFactKinds(), incidentRoutingCandidateKinds()) {
		if !slices.Contains(blockers, kind) {
			t.Fatalf("zero-refresh blocker set misses %q", kind)
		}
	}
}

// TestBuildIncidentRoutingZeroRefreshSourceSystemFallback proves a blank
// SourceSystem falls back to CollectorKind while an explicit SourceSystem is
// trimmed and preserved.
func TestBuildIncidentRoutingZeroRefreshSourceSystemFallback(t *testing.T) {
	t.Parallel()

	blank := routingZeroRefreshScope(scope.CollectorPagerDuty)
	blank.SourceSystem = "   "
	gotBlank, ok := buildIncidentRoutingZeroRefreshReducerIntent(blank, routingZeroRefreshGeneration(), projectorintent.NewFactLookup(nil))
	if !ok || gotBlank.SourceSystem != string(scope.CollectorPagerDuty) {
		t.Fatalf("blank SourceSystem intent = (%+v, %v), want SourceSystem=%q", gotBlank, ok, scope.CollectorPagerDuty)
	}

	custom := routingZeroRefreshScope(scope.CollectorPagerDuty)
	custom.SourceSystem = "  custom-pd  "
	gotCustom, ok := buildIncidentRoutingZeroRefreshReducerIntent(custom, routingZeroRefreshGeneration(), projectorintent.NewFactLookup(nil))
	if !ok || gotCustom.SourceSystem != "custom-pd" {
		t.Fatalf("custom SourceSystem intent = (%+v, %v), want SourceSystem=%q", gotCustom, ok, "custom-pd")
	}
}
