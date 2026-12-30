// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func zeroRefreshScope(kind scope.CollectorKind) scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:                  "repo:observability-demo",
		SourceSystem:             string(kind),
		CollectorKind:            kind,
		PreviousGenerationExists: true,
	}
}

func zeroRefreshGeneration() scope.ScopeGeneration {
	return scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:observability-demo"}
}

func buildZeroRefresh(scopeValue scope.IngestionScope, generation scope.ScopeGeneration, envelopes []facts.Envelope) (projectorintent.ReducerIntent, bool) {
	return buildObservabilityAssetsZeroRefreshReducerIntent(scopeValue, generation, projectorintent.NewFactLookup(envelopes))
}

// TestBuildObservabilityAssetsZeroRefreshReducerIntentEmitted is U1: a
// complete, non-first git generation with no observability facts enqueues
// exactly one zero-refresh intent on the correlation lane.
func TestBuildObservabilityAssetsZeroRefreshReducerIntentEmitted(t *testing.T) {
	t.Parallel()

	fileFact := facts.Envelope{FactID: "file-1", FactKind: "file", Payload: map[string]any{"relative_path": "README.md"}}
	repoFact := facts.Envelope{FactID: "repo-1", FactKind: "repository", Payload: map[string]any{"path": "/r"}}
	got, ok := buildZeroRefresh(zeroRefreshScope(scope.CollectorGit), zeroRefreshGeneration(), []facts.Envelope{repoFact, fileFact})
	if !ok {
		t.Fatal("BuildObservabilityAssetsZeroRefreshReducerIntent() ok = false, want true")
	}
	want := projectorintent.ReducerIntent{
		ScopeID:      "repo:observability-demo",
		GenerationID: "gen-2",
		Domain:       reducer.DomainObservabilityCoverageCorrelation,
		EntityKey:    "observability_coverage_correlation:repo:observability-demo",
		Reason:       "complete generation carried no observability facts (zero-refresh)",
		FactID:       "",
		SourceSystem: "git",
		Payload:      map[string]any{reducercontract.PayloadKeyZeroRefresh: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("intent = %#v\nwant %#v", got, want)
	}
}

// TestBuildObservabilityAssetsZeroRefreshReducerIntentSourceSystemFallback
// proves a blank scope source system falls back to the collector kind.
func TestBuildObservabilityAssetsZeroRefreshReducerIntentSourceSystemFallback(t *testing.T) {
	t.Parallel()
	s := zeroRefreshScope(scope.CollectorGrafana)
	s.SourceSystem = "  "
	got, ok := buildZeroRefresh(s, zeroRefreshGeneration(), nil)
	if !ok || got.SourceSystem != "grafana" {
		t.Fatalf("intent = %#v, ok = %v; want SourceSystem grafana", got, ok)
	}
}

// TestBuildObservabilityAssetsZeroRefreshReducerIntentSuppressed covers
// U2-U6: delta (either signal), first generation, a source-instance-only
// generation (the #12235 ruling), any lane fact, and ineligible collectors
// emit nothing.
func TestBuildObservabilityAssetsZeroRefreshReducerIntentSuppressed(t *testing.T) {
	t.Parallel()

	deltaRepo := facts.Envelope{FactID: "repo-1", FactKind: "repository", Payload: map[string]any{"delta_generation": true, "path": "/r"}}
	firstScope := zeroRefreshScope(scope.CollectorGit)
	firstScope.PreviousGenerationExists = false
	deltaGeneration := zeroRefreshGeneration()
	deltaGeneration.IsDelta = true

	cases := []struct {
		name       string
		scope      scope.IngestionScope
		generation scope.ScopeGeneration
		facts      []facts.Envelope
	}{
		{name: "U2 generation flagged delta", scope: zeroRefreshScope(scope.CollectorGit), generation: deltaGeneration},
		{name: "U2 repository delta_generation", scope: zeroRefreshScope(scope.CollectorGit), generation: zeroRefreshGeneration(), facts: []facts.Envelope{deltaRepo}},
		{name: "U3 first generation", scope: firstScope, generation: zeroRefreshGeneration()},
		{name: "U4 source_instance only (#12235)", scope: zeroRefreshScope(scope.CollectorGrafana), generation: zeroRefreshGeneration(), facts: []facts.Envelope{observabilitySourceFactEnvelope("si-1", facts.ObservabilitySourceInstanceFactKind)}},
		{name: "U5 declared dashboard present", scope: zeroRefreshScope(scope.CollectorGit), generation: zeroRefreshGeneration(), facts: []facts.Envelope{observabilitySourceFactEnvelope("d-1", facts.ObservabilityDeclaredDashboardFactKind)}},
		{name: "U5 coverage warning present", scope: zeroRefreshScope(scope.CollectorLoki), generation: zeroRefreshGeneration(), facts: []facts.Envelope{observabilitySourceFactEnvelope("w-1", facts.ObservabilityCoverageWarningFactKind)}},
		{name: "U6 aws collector", scope: zeroRefreshScope(scope.CollectorAWS), generation: zeroRefreshGeneration()},
		{name: "U6 kubernetes_live collector", scope: zeroRefreshScope(scope.CollectorKubernetesLive), generation: zeroRefreshGeneration()},
		{name: "U6 pagerduty collector", scope: zeroRefreshScope(scope.CollectorPagerDuty), generation: zeroRefreshGeneration()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, ok := buildZeroRefresh(tc.scope, tc.generation, tc.facts); ok {
				t.Fatalf("unexpected zero-refresh intent: %#v", got)
			}
		})
	}
}

// TestObservabilityAssetsZeroRefreshCollectorsClosedSet pins the closed
// eligible-collector allowlist (#12436). It mirrors the producers of
// observability.* facts: the in-tree git collector's declared-config
// extractor (go/internal/collector/repo/git/observability) and the
// read-only Grafana, Prometheus/Mimir, Tempo, and Loki collectors whose
// kinds go/internal/scope/collector_kind.go registers. A collector that
// starts emitting observability.* facts must be added here and in
// observabilityAssetsZeroRefreshCollectors together; one that is not in this
// set never gets a zero-refresh intent, so its stale rows stay until its next
// non-empty generation.
func TestObservabilityAssetsZeroRefreshCollectorsClosedSet(t *testing.T) {
	t.Parallel()

	want := []scope.CollectorKind{
		scope.CollectorGit,
		scope.CollectorGrafana,
		scope.CollectorPrometheusMimir,
		scope.CollectorTempo,
		scope.CollectorLoki,
	}
	if !reflect.DeepEqual(observabilityAssetsZeroRefreshCollectors, want) {
		t.Fatalf("observabilityAssetsZeroRefreshCollectors = %v, want %v", observabilityAssetsZeroRefreshCollectors, want)
	}
	all := scope.AllCollectorKinds()
	for _, kind := range want {
		if !slices.Contains(all, kind) {
			t.Fatalf("collector %q is not registered in scope.AllCollectorKinds()", kind)
		}
	}
}

// TestObservabilityLaneFactKindsIncludeSourceInstance pins the #12235
// arbiter ruling: the zero-lane-facts set is every
// facts.ObservabilitySchemaVersion kind, source_instance included, so a
// generation that only reports its source instance never zero-refreshes.
func TestObservabilityLaneFactKindsIncludeSourceInstance(t *testing.T) {
	t.Parallel()
	if !observabilityLaneFactKind(facts.ObservabilitySourceInstanceFactKind) {
		t.Fatal("observabilityLaneFactKind(source_instance) = false, want true")
	}
	if observabilityLaneFactKind("repository") {
		t.Fatal("observabilityLaneFactKind(repository) = true, want false")
	}
}
