// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/materialization"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/inheritance"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/sql/relationship"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

func TestSQLRelationshipHandlerUsesKindFilteredFactLoader(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: []facts.Envelope{
			{
				FactKind: "content_entity",
				Payload: map[string]any{
					"repo_id":     "repo-1",
					"entity_id":   "content-entity:table-1",
					"entity_type": "SqlTable",
					"entity_name": "public.users",
				},
			},
		},
		all: []facts.Envelope{
			{FactKind: "file"},
		},
	}
	writer := &recordingSQLRelationshipIntentWriter{}
	handler := relationship.SQLRelationshipMaterializationHandler{
		FactLoader:   loader,
		IntentWriter: writer,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sql-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		Domain:       DomainSQLRelationshipMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := len(loader.kindCalls), 3; got != want {
		t.Fatalf("ListFactsByKind() calls = %d, want %d", got, want)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository"; got != want {
		t.Fatalf("ListFactsByKind() first kinds = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.kindCalls[1], ","), "content_entity"; got != want {
		t.Fatalf("ListFactsByKind() second kinds = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.kindCalls[2], ","), "file"; got != want {
		t.Fatalf("ListFactsByKind() third kinds = %q, want %q", got, want)
	}
}

func TestSemanticEntityMaterializationHandlerUsesKindFilteredFactLoader(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: []facts.Envelope{
			{
				ScopeID:  "scope-1",
				FactKind: "repository",
				Payload: map[string]any{
					"repo_id":       "repo-1",
					"source_run_id": "source-run-1",
				},
			},
			{
				FactKind: "content_entity",
				Payload: map[string]any{
					"repo_id":       "repo-1",
					"entity_id":     "entity-1",
					"entity_type":   "Module",
					"entity_name":   "main",
					"language":      "go",
					"relative_path": "main.go",
				},
				SourceRef: facts.Ref{SourceURI: "file:///repo/main.go"},
			},
		},
		all: []facts.Envelope{
			{FactKind: "file"},
		},
	}
	writer := &recordingSemanticEntityWriter{result: semantic.EntityWriteResult{CanonicalWrites: 1}}
	publisher := &recordingSemanticEntityPhasePublisher{}
	handler := semantic.Handler{
		FactLoader:           loader,
		Writer:               writer,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
		PhasePublisher:       publisher,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-semantic-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		Domain:       DomainSemanticEntityMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository,content_entity"; got != want {
		t.Fatalf("ListFactsByKind() kinds = %q, want %q", got, want)
	}
	if got, want := len(writer.writes), 1; got != want {
		t.Fatalf("semantic writes = %d, want %d", got, want)
	}
	if got, want := len(publisher.calls), 1; got != want {
		t.Fatalf("phase publish calls = %d, want %d", got, want)
	}
}

func TestCorrelatedWorkloadProjectionInputLoaderUsesKindFilteredFactLoader(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: []facts.Envelope{
			{
				FactKind:  "repository",
				SourceRef: facts.Ref{SourceSystem: "git"},
				Payload: map[string]any{
					"graph_id": "repo-1",
					"name":     "payments",
				},
			},
			{
				FactKind:  "file",
				SourceRef: facts.Ref{SourceSystem: "git"},
				Payload: map[string]any{
					"repo_id":       "repo-1",
					"relative_path": "deploy/payment.yaml",
					"parsed_file_data": map[string]any{
						"k8s_resources": []any{
							map[string]any{"kind": "Deployment", "namespace": "prod"},
						},
					},
				},
			},
		},
		all: []facts.Envelope{
			{FactKind: "content_entity"},
		},
	}
	inputLoader := correlation.CorrelatedWorkloadProjectionInputLoader{FactLoader: loader}

	candidates, _, err := inputLoader.LoadWorkloadProjectionInputs(context.Background(), reducercontract.Intent{
		IntentID:     "intent-workload-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		SourceSystem: "git",
		Domain:       DomainWorkloadMaterialization,
		EntityKeys:   []string{"repo-1"},
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository,file"; got != want {
		t.Fatalf("ListFactsByKind() kinds = %q, want %q", got, want)
	}
	if got, want := len(candidates), 1; got != want {
		t.Fatalf("candidates = %d, want %d", got, want)
	}
}

func TestPlatformMaterializationHandlerUsesKindFilteredFactLoaderForInfrastructure(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: []facts.Envelope{
			{
				ScopeID:  "scope-1",
				FactKind: "repository",
				Payload: map[string]any{
					"repo_id": "repo-1",
					"name":    "infra",
				},
			},
			{
				ScopeID:  "scope-1",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id": "repo-1",
					"parsed_file_data": map[string]any{
						"terraform_resources": []any{
							map[string]any{
								"resource_type": "aws_eks_cluster",
								"resource_name": "main",
							},
						},
					},
				},
			},
		},
		all: []facts.Envelope{
			{FactKind: "content_entity"},
		},
	}
	handler := cloud.PlatformInfraMaterializationHandler{
		FactLoader:                 loader,
		InfrastructureMaterializer: cloud.NewInfrastructurePlatformMaterializer(&recordingCypherExecutor{}),
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-platform-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		Domain:       DomainPlatformInfraMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository,file,parsed_file_data"; got != want {
		t.Fatalf("ListFactsByKind() kinds = %q, want %q", got, want)
	}
}

func TestCodeCallMaterializationHandlerUsesKindFilteredFactLoader(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: []facts.Envelope{
			{
				FactKind: "repository",
				Payload: map[string]any{
					"repo_id":       "repo-1",
					"source_run_id": "source-run-1",
				},
			},
			{
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-1",
					"relative_path": "caller.go",
					"parsed_file_data": map[string]any{
						"path": "caller.go",
						"functions": []any{
							map[string]any{
								"name":        "caller",
								"line_number": 10,
								"uid":         "entity:caller",
							},
						},
					},
				},
			},
		},
		all: []facts.Envelope{
			{FactKind: "content_entity"},
		},
	}
	writer := &recordingCodeCallIntentWriter{}
	handler := materialization.Handler{
		FactLoader:   loader,
		IntentWriter: writer,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-code-call-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		Domain:       DomainCodeCallMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository,file"; got != want {
		t.Fatalf("ListFactsByKind() kinds = %q, want %q", got, want)
	}
	if got, want := len(writer.rows), 1; got != want {
		t.Fatalf("intent rows = %d, want %d", got, want)
	}
}

func TestLoadFactsForKindsMarksUnexpectedEOFRetryable(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKindErr: fmt.Errorf("list facts by kind: %w", io.ErrUnexpectedEOF),
	}

	_, err := load.LoadFactsForKinds(
		context.Background(),
		loader,
		"scope-1",
		"generation-1",
		[]string{load.FactKindRepository, load.FactKindFile},
	)
	if err == nil {
		t.Fatal("factload.LoadFactsForKinds() error = nil, want unexpected EOF")
	}
	if !IsRetryable(err) {
		t.Fatalf("factload.LoadFactsForKinds() retryable = false, want true for %v", err)
	}
}

func TestDeployableUnitCorrelationHandlerUsesKindFilteredFactLoader(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: deployableUnitCorrelationEnvelopes(
			"repo-1",
			"payments",
			[]map[string]any{
				{
					"repo_id":       "repo-1",
					"relative_path": "deploy/payment.yaml",
					"parsed_file_data": map[string]any{
						"k8s_resources": []any{
							map[string]any{"kind": "Deployment", "namespace": "prod"},
						},
					},
				},
			},
		),
		all: []facts.Envelope{
			{FactKind: "content_entity"},
		},
	}
	handler := correlation.DeployableUnitCorrelationHandler{FactLoader: loader}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-deployable-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		SourceSystem: "git",
		Domain:       DomainDeployableUnitCorrelation,
		EntityKeys:   []string{"repo-1"},
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository,file"; got != want {
		t.Fatalf("ListFactsByKind() kinds = %q, want %q", got, want)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("result.Status = %q, want %q", result.Status, ResultStatusSucceeded)
	}
}

func TestInheritanceMaterializationHandlerUsesKindFilteredFactLoader(t *testing.T) {
	t.Parallel()

	loader := &recordingKindFactLoader{
		byKind: inheritanceEntityFacts(),
		all: []facts.Envelope{
			{FactKind: "file"},
		},
	}
	writer := &recordingInheritanceIntentWriter{}
	handler := inheritance.MaterializationHandler{
		FactLoader:   loader,
		IntentWriter: writer,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-inheritance-kind-filter",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		Domain:       DomainInheritanceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.listFactsCalls != 0 {
		t.Fatalf("ListFacts() calls = %d, want 0", loader.listFactsCalls)
	}
	if got, want := len(loader.kindCalls), 2; got != want {
		t.Fatalf("ListFactsByKind() calls = %d, want %d", got, want)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), "repository"; got != want {
		t.Fatalf("ListFactsByKind() first kinds = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.kindCalls[1], ","), "content_entity"; got != want {
		t.Fatalf("ListFactsByKind() second kinds = %q, want %q", got, want)
	}
	if got, want := len(writer.edgeRows()), 1; got != want {
		t.Fatalf("inheritance per-edge intents = %d, want %d", got, want)
	}
}

type recordingKindFactLoader struct {
	all            []facts.Envelope
	byKind         []facts.Envelope
	byKindErr      error
	listFactsCalls int
	kindCalls      [][]string
}

func (l *recordingKindFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	l.listFactsCalls++
	return append([]facts.Envelope(nil), l.all...), nil
}

func (l *recordingKindFactLoader) ListFactsByKind(
	_ context.Context,
	_ string,
	_ string,
	factKinds []string,
) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, append([]string(nil), factKinds...))
	if l.byKindErr != nil {
		return nil, l.byKindErr
	}
	return append([]facts.Envelope(nil), l.byKind...), nil
}
