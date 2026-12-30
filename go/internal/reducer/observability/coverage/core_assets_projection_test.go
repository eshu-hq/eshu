// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage/assets"
)

type recordingAssetsProjector struct {
	reqs   []obsassets.Request
	result obsassets.Result
	err    error
}

func (r *recordingAssetsProjector) Project(_ context.Context, req obsassets.Request) (obsassets.Result, error) {
	r.reqs = append(r.reqs, req)
	return r.result, r.err
}

type noopCoverageWriter struct{}

func (noopCoverageWriter) WriteObservabilityCoverageCorrelations(_ context.Context, _ ObservabilityCoverageCorrelationWrite) (ObservabilityCoverageCorrelationWriteResult, error) {
	return ObservabilityCoverageCorrelationWriteResult{}, nil
}

type staticObsFactLoader struct {
	facts []facts.Envelope
}

func (l staticObsFactLoader) ListFacts(_ context.Context, _ string, _ string) ([]facts.Envelope, error) {
	return l.facts, nil
}

func TestObservabilityCoverageCorrelationHandlerInvokesAssetsProjector(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:        "f-cp-1",
		FactKind:      facts.ObservabilityContactPointFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"source_instance_id": "graf-prod",
			"contact_point_uid":  "cp-1",
			"name":               "pagerduty-primary",
		},
	}
	proj := &recordingAssetsProjector{result: obsassets.Result{Built: 1}}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:      staticObsFactLoader{facts: []facts.Envelope{env}},
		Writer:          noopCoverageWriter{},
		AssetsProjector: proj,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-1",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      "obs:graf-prod",
		GenerationID: "gen-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(proj.reqs) != 1 {
		t.Fatalf("AssetsProjector calls = %d, want 1", len(proj.reqs))
	}
	if proj.reqs[0].ScopeID != "obs:graf-prod" || proj.reqs[0].GenerationID != "gen-1" || !proj.reqs[0].ReconcileComplete {
		t.Fatalf("unexpected request = %+v", proj.reqs[0])
	}
	if len(proj.reqs[0].Envelopes) != 1 || proj.reqs[0].Envelopes[0].FactID != "f-cp-1" {
		t.Fatalf("envelopes = %+v, want [f-cp-1]", proj.reqs[0].Envelopes)
	}
}

// TestObservabilityCoverageCorrelationHandlerDeltaGenerationNotComplete
// proves a git delta generation (repository fact flagged delta_generation,
// carrying only changed files' declared observability facts) projects with
// ReconcileComplete=false so assets from unchanged files are never pruned.
func TestObservabilityCoverageCorrelationHandlerDeltaGenerationNotComplete(t *testing.T) {
	t.Parallel()

	repo := facts.Envelope{
		FactID:        "f-repo-1",
		FactKind:      load.FactKindRepository,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"repo_id":          "repo-1",
			"delta_generation": true,
		},
	}
	dash := facts.Envelope{
		FactID:        "f-dash-1",
		FactKind:      facts.ObservabilityDeclaredDashboardFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"source_instance_id": "repo-1:dashboards/checkout.json",
			"dashboard_uid":      "checkout",
		},
	}
	proj := &recordingAssetsProjector{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:      staticObsFactLoader{facts: []facts.Envelope{repo, dash}},
		Writer:          noopCoverageWriter{},
		AssetsProjector: proj,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-delta",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      "repo:repo-1",
		GenerationID: "gen-delta",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(proj.reqs) != 1 {
		t.Fatalf("AssetsProjector calls = %d, want 1", len(proj.reqs))
	}
	if proj.reqs[0].ReconcileComplete {
		t.Fatal("ReconcileComplete = true on a delta generation, want false")
	}
}

func TestObservabilityCoverageCorrelationHandlerPropagatesAssetsProjectorError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("postgres write failed")
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:      staticObsFactLoader{},
		Writer:          noopCoverageWriter{},
		AssetsProjector: &recordingAssetsProjector{err: wantErr},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-2",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      "obs:graf-prod",
		GenerationID: "gen-2",
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, wantErr)
	}
}

// ProbeScope satisfies ObservabilityAssetsProjector; it reports prior rows
// on the active generation so a zero-refresh intent takes the prune path in
// these tests.
func (r *recordingAssetsProjector) ProbeScope(context.Context, string, string) (obsassets.ScopeProbe, error) {
	return obsassets.ScopeProbe{HasRows: true}, nil
}
