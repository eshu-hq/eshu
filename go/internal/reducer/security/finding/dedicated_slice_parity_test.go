// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// survivingPriorSources runs one pass on scopeID and applies the graph retracts
// and the finding store write to the same prior state: one finding per source
// service in priors, under an identity this generation does not re-emit. It
// returns the source services whose prior finding each store still holds.
func survivingPriorSources(
	t *testing.T,
	scopeID string,
	envelopes []facts.Envelope,
	priors []string,
) (graph, postgres []string) {
	t.Helper()
	handler, run := newWarningHandler(scopedEnvelopes(scopeID, envelopes), priors)
	if _, err := handler.Handle(context.Background(), warningIntent(scopeID)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	graphKept := make(map[string]struct{}, len(priors))
	pgKept := make(map[string]struct{}, len(priors))
	for _, svc := range priors {
		graphKept[svc] = struct{}{}
		pgKept[svc] = struct{}{}
	}
	retracted, _ := run.retractedSources()
	for _, svc := range retracted {
		delete(graphKept, svc)
	}
	for _, write := range run.findings.writes {
		if !write.Complete {
			continue
		}
		for _, svc := range priors {
			// The store's contract: nil prunes the whole scope.
			if write.PruneSourceServices == nil || slices.Contains(write.PruneSourceServices, svc) {
				delete(pgKept, svc)
			}
		}
	}
	return slices.Sorted(maps.Keys(graphKept)), slices.Sorted(maps.Keys(pgKept))
}

// TestGraphAndFindingStoreAgreeOnEveryScope proves a pass removes the same
// prior findings from the graph and from Postgres (eshu-hq/eshu#12543),
// whatever service the scope's slice is named after and whatever other
// services the generation also carries.
func TestGraphAndFindingStoreAgreeOnEveryScope(t *testing.T) {
	t.Parallel()

	allServices := []string{"guardduty", "inspector2", "securityhub"}
	deniedInspector := warningEnvelope("w-insp", "inspector2", "loader_failed", "access_denied")

	for _, tt := range []struct {
		name      string
		scopeID   string
		envelopes []facts.Envelope
		priors    []string
		wantKept  []string
	}{
		{
			name:      "guardduty slice with a denied inspector2",
			scopeID:   warningScopeID + ":guardduty",
			envelopes: []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), deniedInspector},
			priors:    allServices,
			wantKept:  []string{"inspector2", "securityhub"},
		},
		{
			name:    "guardduty slice with inspector2 findings",
			scopeID: warningScopeID + ":guardduty",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("gd-1", "guardduty"),
				warningFindingEnvelope("i2-1", "inspector2"),
			},
			priors:   allServices,
			wantKept: []string{"securityhub"},
		},
		{
			name:     "empty guardduty slice",
			scopeID:  warningScopeID + ":guardduty",
			priors:   allServices,
			wantKept: []string{"inspector2", "securityhub"},
		},
		{
			name:      "inspector2 slice takes the legacy inspector rows",
			scopeID:   warningScopeID + ":inspector2",
			envelopes: []facts.Envelope{deniedInspector},
			priors:    []string{"guardduty", "inspector", "inspector2"},
			wantKept:  []string{"guardduty"},
		},
		{
			name:      "trustedadvisor slice with inspector2 findings",
			scopeID:   warningScopeID + ":trustedadvisor",
			envelopes: []facts.Envelope{warningFindingEnvelope("i2-1", "inspector2")},
			priors:    allServices,
			wantKept:  []string{"guardduty", "securityhub"},
		},
		{
			name:      "multi-service slice",
			scopeID:   multiServiceScope,
			envelopes: []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), deniedInspector},
			priors:    allServices,
			wantKept:  nil,
		},
		{
			name:      "unsliced scope",
			scopeID:   warningScopeID,
			envelopes: []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), deniedInspector},
			priors:    allServices,
			wantKept:  nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			graph, postgres := survivingPriorSources(t, tt.scopeID, tt.envelopes, tt.priors)
			if !slices.Equal(graph, postgres) {
				t.Fatalf("graph keeps %v, postgres keeps %v; want the same services", graph, postgres)
			}
			if !slices.Equal(graph, tt.wantKept) {
				t.Fatalf("kept prior sources = %v, want %v", graph, tt.wantKept)
			}
		})
	}
}
