// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// observabilityAssetsZeroRefreshCollectors is the closed set of collector
// kinds that produce observability.* facts and so may own
// observability_assets_current rows (#12436). The git collector emits
// declared observability config; Grafana, Prometheus/Mimir, Tempo, and Loki
// emit observed metadata. AWS-native CloudWatch/X-Ray aws_resource facts feed
// the correlation trigger but not the assets read model, so the aws collector
// is not listed. TestObservabilityAssetsZeroRefreshCollectorsClosedSet pins
// this list.
var observabilityAssetsZeroRefreshCollectors = []scope.CollectorKind{
	scope.CollectorGit,
	scope.CollectorGrafana,
	scope.CollectorPrometheusMimir,
	scope.CollectorTempo,
	scope.CollectorLoki,
}

// buildObservabilityAssetsZeroRefreshReducerIntent enqueues one zero-refresh
// intent on the observability_coverage_correlation lane (#12436) when a
// complete, non-first generation of an eligible collector carries zero
// observability.* facts of any kind, observability.source_instance included.
// Counting source_instance honors the #12235 ruling: a generation that only
// reports its source instance keeps its prior rows (stale but timestamped)
// rather than pruning them.
//
// The intent reuses the fact-triggered intent's Domain and EntityKey with an
// empty FactID, so both share one reducer work_item_id;
// BuildObservabilityCoverageCorrelationReducerIntent calls this helper only
// when no fact triggered, keeping the two mutually exclusive. The reducer
// handler probes observability_assets_current under the scope's conflict lease
// and runs the fenced read-model prune and topology retract only when prior
// rows exist (or on retry) and the generation is still active.
func buildObservabilityAssetsZeroRefreshReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if !projectorintent.ZeroRefreshEligible(scopeValue, generation, lookup, observabilityAssetsZeroRefreshCollectors...) {
		return projectorintent.ReducerIntent{}, false
	}
	if _, ok := lookup.FirstMatchingKindPredicate(observabilityLaneFactKind, func(facts.Envelope) bool { return true }); ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       reducer.DomainObservabilityCoverageCorrelation,
		EntityKey:    "observability_coverage_correlation:" + scopeValue.ScopeID,
		Reason:       "complete generation carried no observability facts (zero-refresh)",
		FactID:       "",
		SourceSystem: zeroRefreshSourceSystem(scopeValue),
		Payload:      map[string]any{reducercontract.PayloadKeyZeroRefresh: true},
	}, true
}

// observabilityLaneFactKind reports whether kind is any registered
// observability.* fact kind, source_instance included.
func observabilityLaneFactKind(kind string) bool {
	_, ok := facts.ObservabilitySchemaVersion(kind)
	return ok
}

// zeroRefreshSourceSystem labels a zero-refresh intent, which has no anchor
// fact, from the scope: its source system, then its collector kind.
func zeroRefreshSourceSystem(scopeValue scope.IngestionScope) string {
	if value := strings.TrimSpace(scopeValue.SourceSystem); value != "" {
		return value
	}
	return string(scopeValue.CollectorKind)
}
