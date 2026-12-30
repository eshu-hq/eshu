// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

type stubProjectedWorkloadLoader struct {
	candidateFacts []facts.Envelope
	candidateErr   error
	overlayFacts   map[string][]facts.Envelope
	overlayErr     error
	candidateCalls int
	overlayCalls   int
	fullListCalls  int
}

func (l *stubProjectedWorkloadLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	l.fullListCalls++
	return nil, errors.New("full ListFacts must not be called when projected loader is implemented")
}

func (l *stubProjectedWorkloadLoader) ListScopeWorkloadCandidateFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	l.candidateCalls++
	if l.candidateErr != nil {
		return nil, l.candidateErr
	}
	return l.candidateFacts, nil
}

func (l *stubProjectedWorkloadLoader) ListScopeOverlayEnvironmentFileFacts(_ context.Context, scopeID, _ string) ([]facts.Envelope, error) {
	l.overlayCalls++
	if l.overlayErr != nil {
		return nil, l.overlayErr
	}
	return l.overlayFacts[scopeID], nil
}

type stubFallbackWorkloadLoader struct {
	factsByScope map[string][]facts.Envelope
	calls        int
}

func (l *stubFallbackWorkloadLoader) ListFacts(_ context.Context, scopeID, _ string) ([]facts.Envelope, error) {
	l.calls++
	return l.factsByScope[scopeID], nil
}

type stubDeploymentRepoScopeResolver struct {
	identities map[string]workload.RepoScopeIdentity
}

func (r stubDeploymentRepoScopeResolver) ResolveRepoActiveGenerations(_ context.Context, _ []string) (map[string]workload.RepoScopeIdentity, error) {
	return r.identities, nil
}

type stubWorkloadResolvedLoader struct {
	resolved []relationships.ResolvedRelationship
}

func (r stubWorkloadResolvedLoader) GetResolvedRelationships(_ context.Context, _ string) ([]relationships.ResolvedRelationship, error) {
	return r.resolved, nil
}

func TestCorrelatedWorkloadProjectionInputLoaderUsesProjectedLoaders(t *testing.T) {
	t.Parallel()

	factLoader := &stubProjectedWorkloadLoader{
		candidateFacts: []facts.Envelope{
			{
				FactKind: factload.FactKindRepository,
				Payload:  map[string]any{"graph_id": "repo-app", "name": "billing-api"},
			},
			{
				FactKind: factload.FactKindFile,
				Payload: map[string]any{
					"repo_id":       "repo-app",
					"relative_path": "deploy/app.yaml",
					"language":      "yaml",
					"parsed_file_data": map[string]any{
						"k8s_resources": []any{map[string]any{"kind": "Deployment", "namespace": "billing"}},
					},
				},
			},
		},
		overlayFacts: map[string][]facts.Envelope{
			"scope-deploy": {
				{
					FactKind: factload.FactKindFile,
					Payload: map[string]any{
						"repo_id":       "repo-deploy",
						"relative_path": "apps/billing/application.yaml",
						"parsed_file_data": map[string]any{
							"argocd_applications": []any{map[string]any{"dest_namespace": "prod"}},
						},
					},
				},
			},
		},
	}

	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader: factLoader,
		ResolvedLoader: stubWorkloadResolvedLoader{
			resolved: []relationships.ResolvedRelationship{
				{
					SourceRepoID:     "repo-deploy",
					TargetRepoID:     "repo-app",
					RelationshipType: relationships.RelDeploysFrom,
					Details:          map[string]any{"evidence_kinds": []any{string(relationships.EvidenceKindArgoCDAppSource)}},
				},
			},
		},
		ScopeResolver: stubDeploymentRepoScopeResolver{
			identities: map[string]workload.RepoScopeIdentity{
				"repo-deploy": {ScopeID: "scope-deploy", GenerationID: "gen-deploy"},
			},
		},
	}

	inputs, err := loader.LoadWorkloadProjectionScopeInputs(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-app",
		GenerationID: "gen-app",
		SourceSystem: "git",
		Domain:       reducercontract.DomainWorkloadMaterialization,
	})
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionScopeInputs: %v", err)
	}
	if factLoader.candidateCalls != 1 || factLoader.overlayCalls != 1 || factLoader.fullListCalls != 0 {
		t.Fatalf("calls = (candidate=%d, overlay=%d, full=%d), want (1, 1, 0)",
			factLoader.candidateCalls, factLoader.overlayCalls, factLoader.fullListCalls)
	}
	if len(inputs.Candidates) != 1 || inputs.Candidates[0].RepoID != "repo-app" {
		t.Fatalf("candidates = %+v, want 1 candidate for repo-app", inputs.Candidates)
	}
	if !reflect.DeepEqual(inputs.DeploymentEnvironments["repo-deploy"], []string{"prod"}) {
		t.Fatalf("deploymentEnvironments[repo-deploy] = %v, want [prod]", inputs.DeploymentEnvironments["repo-deploy"])
	}
}

func TestDeployableUnitCorrelationHandlerUsesProjectedLoader(t *testing.T) {
	t.Parallel()

	factLoader := &stubProjectedWorkloadLoader{
		candidateFacts: []facts.Envelope{
			{
				FactKind: factload.FactKindRepository,
				Payload:  map[string]any{"graph_id": "repo-app", "name": "billing-api"},
			},
			{
				FactKind: factload.FactKindFile,
				Payload: map[string]any{
					"repo_id":       "repo-app",
					"relative_path": "deploy/app.yaml",
					"language":      "yaml",
					"parsed_file_data": map[string]any{
						"k8s_resources": []any{map[string]any{"kind": "Deployment", "namespace": "billing"}},
					},
				},
			},
		},
	}

	handler := DeployableUnitCorrelationHandler{
		FactLoader: factLoader,
	}
	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-duc-projected",
		ScopeID:      "scope-app",
		GenerationID: "gen-app",
		SourceSystem: "git",
		Domain:       reducercontract.DomainDeployableUnitCorrelation,
		EntityKeys:   []string{"repo:repo-app"},
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", res.Status, reducercontract.ResultStatusSucceeded)
	}
	if factLoader.candidateCalls != 1 || factLoader.fullListCalls != 0 {
		t.Fatalf("calls = (candidate=%d, full=%d), want (1, 0)", factLoader.candidateCalls, factLoader.fullListCalls)
	}
}

func TestProjectedWorkloadLoadersFallbackAndClassifyErrors(t *testing.T) {
	t.Parallel()

	fallback := &stubFallbackWorkloadLoader{
		factsByScope: map[string][]facts.Envelope{
			"scope-1": {
				{FactKind: factload.FactKindRepository, Payload: map[string]any{"graph_id": "r1", "name": "svc"}},
				{FactKind: factload.FactKindFile, Payload: map[string]any{"repo_id": "r1", "relative_path": "helm/values-prod.yaml"}},
				{FactKind: factload.FactKindContentEntity, Payload: map[string]any{"entity_type": "Function"}},
			},
		},
	}
	cands, err := workload.LoadWorkloadCandidateFacts(context.Background(), fallback, "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("fallback workload.LoadWorkloadCandidateFacts: %v", err)
	}
	if len(cands) != 3 || fallback.calls != 1 {
		t.Fatalf("fallback candidate envelopes = (%d, calls=%d), want (3, 1)", len(cands), fallback.calls)
	}
	overlays, err := workload.LoadOverlayEnvironmentFileFacts(context.Background(), fallback, "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("fallback workload.LoadOverlayEnvironmentFileFacts: %v", err)
	}
	if len(overlays) != 3 || fallback.calls != 2 {
		t.Fatalf("fallback overlay envelopes = (%d, calls=%d), want (3, 2)", len(overlays), fallback.calls)
	}

	errLoader := &stubProjectedWorkloadLoader{
		candidateErr: io.ErrUnexpectedEOF,
		overlayErr:   io.ErrUnexpectedEOF,
	}
	for _, fn := range []func() error{
		func() error {
			_, err := workload.LoadWorkloadCandidateFacts(context.Background(), errLoader, "s", "g")
			return err
		},
		func() error {
			_, err := workload.LoadOverlayEnvironmentFileFacts(context.Background(), errLoader, "s", "g")
			return err
		},
	} {
		err := fn()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want io.ErrUnexpectedEOF", err)
		}
		var classified interface {
			Retryable() bool
			FailureClass() string
		}
		if !errors.As(err, &classified) || !classified.Retryable() || classified.FailureClass() != "fact_load_transient" {
			t.Fatalf("err = %v, want retryable fact_load_transient", err)
		}
	}
}
