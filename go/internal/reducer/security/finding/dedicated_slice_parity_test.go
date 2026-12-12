// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// knownSetGraphWriter lists scope sources the way the production cypher writer
// does without a read probe: from the shared secfinding.KnownFindingSourceServices
// closed set. The cypher package imports storage/cypher -> reducer -> this
// package, so both sides share the canonical list through internal/security/finding.
type knownSetGraphWriter struct{ *extendedRecordingGraphWriter }

func (knownSetGraphWriter) ListScopeSourceServices(
	context.Context,
	[]string,
	[]string,
) ([]string, error) {
	return secfinding.KnownFindingSourceServices(), nil
}

// writerShape is one way a GraphWriter can answer which sources a scope holds.
type writerShape struct {
	name string
	wrap func(*extendedRecordingGraphWriter) GraphWriter
	// lists is false for a writer that cannot name the graph's prior sources.
	lists bool
}

var writerShapes = []writerShape{
	{
		name:  "lists the graph",
		wrap:  func(w *extendedRecordingGraphWriter) GraphWriter { return w },
		lists: true,
	},
	{
		name:  "lists the known set",
		wrap:  func(w *extendedRecordingGraphWriter) GraphWriter { return knownSetGraphWriter{w} },
		lists: true,
	},
	{
		name: "no lister",
		wrap: func(w *extendedRecordingGraphWriter) GraphWriter { return &w.recordingGraphWriter },
	},
}

// survivingPriorSources runs one pass on scopeID and applies the graph retracts
// and the finding store write to the same prior state: one finding per source
// service in priors, under an identity this generation does not re-emit. It
// returns the source services whose prior finding each store still holds.
func survivingPriorSources(
	t *testing.T,
	shape writerShape,
	scopeID string,
	envelopes []facts.Envelope,
	priors []string,
	firstGeneration bool,
) (graph, postgres []string) {
	t.Helper()
	handler, run := newWarningHandler(scopedEnvelopes(scopeID, envelopes), priors)
	handler.GraphWriter = shape.wrap(run.writer)
	if firstGeneration {
		handler.PriorGenerationCheck = func(context.Context, string, string) (bool, error) { return false, nil }
	}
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
// whatever service the scope's slice is named after, whatever other services
// the generation also carries, and however the writer lists prior sources.
func TestGraphAndFindingStoreAgreeOnEveryScope(t *testing.T) {
	t.Parallel()

	allServices := []string{"guardduty", "inspector2", "securityhub"}
	withLegacy := []string{"guardduty", "inspector", "inspector2", "securityhub"}
	deniedInspector := warningEnvelope("w-insp", "inspector2", "loader_failed", "access_denied")

	for _, tt := range []struct {
		name      string
		scopeID   string
		envelopes []facts.Envelope
		priors    []string
		wantKept  []string
		// firstGeneration marks a pass that skips graph retraction.
		firstGeneration bool
		// needsListing marks a multi-service scope, where only a writer that
		// lists prior sources can retract what the generation does not name.
		// The production writer always lists.
		needsListing bool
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
			name:         "multi-service slice",
			scopeID:      multiServiceScope,
			envelopes:    []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), deniedInspector},
			priors:       withLegacy,
			needsListing: true,
		},
		{
			name:         "unsliced scope",
			scopeID:      warningScopeID,
			envelopes:    []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty"), deniedInspector},
			priors:       withLegacy,
			needsListing: true,
		},
		{
			name:            "first generation of a guardduty slice removes nothing",
			scopeID:         warningScopeID + ":guardduty",
			envelopes:       []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")},
			priors:          allServices,
			wantKept:        allServices,
			firstGeneration: true,
		},
		{
			name:            "first generation of an unsliced scope removes nothing",
			scopeID:         warningScopeID,
			envelopes:       []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")},
			priors:          allServices,
			wantKept:        allServices,
			firstGeneration: true,
		},
	} {
		for _, shape := range writerShapes {
			if tt.needsListing && !shape.lists {
				continue
			}
			t.Run(tt.name+"/"+shape.name, func(t *testing.T) {
				t.Parallel()
				graph, postgres := survivingPriorSources(t, shape, tt.scopeID, tt.envelopes, tt.priors, tt.firstGeneration)
				if !slices.Equal(graph, postgres) {
					t.Fatalf("graph keeps %v, postgres keeps %v; want the same services", graph, postgres)
				}
				if !slices.Equal(graph, tt.wantKept) {
					t.Fatalf("kept prior sources = %v, want %v", graph, tt.wantKept)
				}
			})
		}
	}
}

// TestFirstGenerationPrunesNoReadModelStore proves a pass that skips graph
// retraction marks every write it makes to a graph-backed read model as not
// complete, so Postgres prunes nothing the graph kept (eshu-hq/eshu#12543). A
// pass with a prior generation retracts, so its writes are complete.
func TestFirstGenerationPrunesNoReadModelStore(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	envelopes := makeAllStoresReplayEnvelopes(
		warningScopeID, warningGenID, 5, observedAt, "CRITICAL", "ERROR", 2, "alias",
	)
	for _, tt := range []struct {
		name         string
		hasPrior     bool
		wantComplete bool
	}{
		{name: "first generation", hasPrior: false, wantComplete: false},
		{name: "later generation", hasPrior: true, wantComplete: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			handler, run := newWarningHandler(envelopes, nil)
			checks, resources := &stubTAChecksStore{}, &stubTAResourcesStore{}
			handler.TrustedAdvisorChecksStore = checks
			handler.TrustedAdvisorResourcesStore = resources
			handler.PriorGenerationCheck = func(context.Context, string, string) (bool, error) {
				return tt.hasPrior, nil
			}
			if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if len(run.findings.writes) != 1 || len(run.postures.writes) != 1 ||
				len(checks.writes) != 1 || len(resources.writes) != 1 {
				t.Fatalf("writes: findings=%d postures=%d checks=%d resources=%d, want 1 each",
					len(run.findings.writes), len(run.postures.writes), len(checks.writes), len(resources.writes))
			}
			got := map[string]bool{
				"findings":  run.findings.writes[0].Complete,
				"postures":  run.postures.writes[0].Complete,
				"checks":    checks.writes[0].Complete,
				"resources": resources.writes[0].Complete,
			}
			for store, complete := range got {
				if complete != tt.wantComplete {
					t.Errorf("%s write Complete = %t, want %t", store, complete, tt.wantComplete)
				}
			}
		})
	}
}

// TestFindingPruneSources proves the prune set stays safe without observed
// services: a dedicated scope gets a non-nil list, never the whole-scope nil.
func TestFindingPruneSources(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		slice string
		want  []string
	}{
		{slice: "", want: nil},
		{slice: "guardduty", want: []string{"guardduty"}},
		{slice: "inspector2", want: []string{"inspector", "inspector2"}},
		{slice: "trustedadvisor", want: []string{}},
	} {
		t.Run("slice "+tt.slice, func(t *testing.T) {
			t.Parallel()
			got := batchServiceCoverage{serviceSlice: tt.slice}.findingPruneSources()
			if (got == nil) != (tt.want == nil) || !slices.Equal(got, tt.want) {
				t.Fatalf("findingPruneSources() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// TestFindingStoreWriteLogNamesPruneSources proves an operator can read which
// source services a finding store write was limited to.
func TestFindingStoreWriteLogNamesPruneSources(t *testing.T) {
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })

	for _, tt := range []struct {
		scopeID string
		want    any
	}{
		{scopeID: warningScopeID + ":guardduty", want: []string{"guardduty"}},
		{scopeID: warningScopeID, want: "all"},
	} {
		capture.records = nil
		handler, _ := newWarningHandler(scopedEnvelopes(tt.scopeID, []facts.Envelope{
			warningFindingEnvelope("gd-1", "guardduty"),
		}), nil)
		if _, err := handler.Handle(context.Background(), warningIntent(tt.scopeID)); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		var found bool
		for _, record := range capture.records {
			if record.msg != "cloudposture store write completed" {
				continue
			}
			got, logged := record.attrs["prune_source_services"]
			if record.attrs["store"] != "finding" {
				if logged {
					t.Fatalf("store %v logs prune_source_services = %v", record.attrs["store"], got)
				}
				continue
			}
			found = true
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("scope %s: prune_source_services = %#v, want %#v", tt.scopeID, got, tt.want)
			}
		}
		if !found {
			t.Fatalf("scope %s: no finding store write record", tt.scopeID)
		}
	}
}
