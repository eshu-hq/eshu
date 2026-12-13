// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

type recordingCICDReadModelProjector struct {
	requests []supplyreadmodel.CICDRequest
	result   supplyreadmodel.Result
	err      error
}

func (p *recordingCICDReadModelProjector) ProjectCICD(_ context.Context, req supplyreadmodel.CICDRequest) (supplyreadmodel.Result, error) {
	p.requests = append(p.requests, req)
	return p.result, p.err
}

func cicdReadModelIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-cicd-read-model", ScopeID: "ci://github-actions/acme/api", GenerationID: "gen-1",
		SourceSystem: "ci_cd_run", Domain: reducercontract.DomainCICDRunCorrelation, Cause: "ci run observed",
	}
}

// TestCICDRunCorrelationHandlerProjectsReadModel proves the handler hands its
// generation's facts to the CI/CD read model projector, records a quarantine
// both sides observed once, and fails the intent when the projection fails.
func TestCICDRunCorrelationHandlerProjectsReadModel(t *testing.T) {
	t.Parallel()

	malformed := facts.Envelope{
		FactID: "malformed-deploy-event", FactKind: facts.CICDDeploymentEventFactKind,
		Payload: map[string]any{"provider": "github_actions", "deployment_id": "1", "environment": "production"},
	}
	run := ciRunFact("run-1", "github_actions", "repo-api", "abc123")
	projector := &recordingCICDReadModelProjector{result: supplyreadmodel.Result{Quarantined: []factdecode.QuarantinedFact{
		{FactID: "malformed-deploy-event", FactKind: facts.CICDDeploymentEventFactKind, Field: "sha", Classification: "input_invalid"},
	}}}
	handler := CICDRunCorrelationHandler{
		FactLoader:         &stubCICDRunCorrelationFactLoader{scopeFacts: []facts.Envelope{malformed, run}},
		Writer:             &recordingCICDRunCorrelationWriter{},
		ReadModelProjector: projector,
	}
	result, err := handler.Handle(context.Background(), cicdReadModelIntent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(projector.requests) != 1 {
		t.Fatalf("projector calls = %d, want 1", len(projector.requests))
	}
	req := projector.requests[0]
	if req.ScopeID != "ci://github-actions/acme/api" || req.GenerationID != "gen-1" || len(req.Envelopes) != 2 {
		t.Fatalf("projector request = %+v, want the intent scope generation and both loaded facts", req)
	}
	if got := result.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("input_invalid_facts = %v, want 1 (the shared quarantine recorded once)", got)
	}

	sentinelErr := errors.New("store down")
	failing := handler
	failing.ReadModelProjector = &recordingCICDReadModelProjector{err: sentinelErr}
	if _, err := failing.Handle(context.Background(), cicdReadModelIntent()); !errors.Is(err, sentinelErr) {
		t.Fatalf("Handle() error = %v, want %v wrapped", err, sentinelErr)
	}
}

// TestCICDRunCorrelationHandlerProjectsDeploymentOnlyGeneration proves a
// generation with deployment events but no runs still reaches the projector:
// cicd_deployments_current needs it. With no retained runs the delta rebuild
// yields no correlation decisions.
func TestCICDRunCorrelationHandlerProjectsDeploymentOnlyGeneration(t *testing.T) {
	t.Parallel()

	deployment := facts.Envelope{
		FactID: "deploy-1", FactKind: facts.CICDDeploymentEventFactKind,
		Payload: map[string]any{"provider": "github", "deployment_id": "1", "environment": "production", "sha": "abc123"},
	}
	projector := &recordingCICDReadModelProjector{}
	handler := CICDRunCorrelationHandler{
		FactLoader:         &crossGenerationCICDRunFactLoader{currentFacts: []facts.Envelope{deployment}},
		Writer:             &recordingCICDRunCorrelationWriter{},
		ReadModelProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), cicdReadModelIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(projector.requests) != 1 || len(projector.requests[0].Envelopes) != 1 {
		t.Fatalf("projector requests = %+v, want the deployment fact", projector.requests)
	}
}
