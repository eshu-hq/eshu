// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

type recordingCICDGraphProjector struct {
	inputs []graphmodel.CICDInput
	err    error
}

func (p *recordingCICDGraphProjector) ProjectCICD(_ context.Context, in graphmodel.CICDInput) (graphmodel.WriteStats, error) {
	p.inputs = append(p.inputs, in)
	return graphmodel.WriteStats{}, p.err
}

// TestCICDRunCorrelationHandlerProjectsGraph proves the handler hands its
// generation's facts to the graph projector and fails the intent when the
// graph write fails.
func TestCICDRunCorrelationHandlerProjectsGraph(t *testing.T) {
	t.Parallel()

	run := ciRunFact("run-1", "github_actions", "repo-api", "abc123")
	projector := &recordingCICDGraphProjector{}
	handler := CICDRunCorrelationHandler{
		FactLoader:     &stubCICDRunCorrelationFactLoader{scopeFacts: []facts.Envelope{run}},
		Writer:         &recordingCICDRunCorrelationWriter{},
		GraphProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), cicdReadModelIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(projector.inputs) != 1 {
		t.Fatalf("graph projector calls = %d, want 1", len(projector.inputs))
	}
	in := projector.inputs[0]
	if in.ScopeID != cicdReadModelIntent().ScopeID || in.GenerationID != "gen-1" || len(in.Envelopes) != 1 {
		t.Fatalf("graph input = %+v", in)
	}

	sentinel := errors.New("neo4j down")
	failing := handler
	failing.GraphProjector = &recordingCICDGraphProjector{err: sentinel}
	if _, err := failing.Handle(context.Background(), cicdReadModelIntent()); !errors.Is(err, sentinel) {
		t.Fatalf("Handle error = %v, want the graph error wrapped", err)
	}
}

func TestCICDGraphRunImagesKeepOnlyExactContainerImageDecisions(t *testing.T) {
	t.Parallel()

	got := cicdGraphRunImages([]CICDRunCorrelationDecision{
		{Provider: "github_actions", RunID: "1", RunAttempt: "2", ArtifactDigest: "sha256:a", Outcome: CICDRunCorrelationExact, CanonicalTarget: "container_image"},
		{Provider: "github_actions", RunID: "1", ArtifactDigest: "sha256:b", Outcome: CICDRunCorrelationDerived, CanonicalTarget: "container_image"},
		{Provider: "github_actions", RunID: "1", ArtifactDigest: "sha256:c", Outcome: CICDRunCorrelationExact, CanonicalTarget: ""},
		{Provider: "github_actions", RunID: "1", Outcome: CICDRunCorrelationExact, CanonicalTarget: "container_image"},
	})
	want := []graphmodel.RunImage{{Provider: "github_actions", RunID: "1", RunAttempt: "2", Digest: "sha256:a"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("run images = %+v, want %+v", got, want)
	}
}
