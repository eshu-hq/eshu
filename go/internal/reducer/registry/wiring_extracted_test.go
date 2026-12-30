// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/manifest"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
)

type stubCodeImportManifestFactLoader struct{}

func (stubCodeImportManifestFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func (stubCodeImportManifestFactLoader) ListActivePackageOwnershipFacts(context.Context) ([]facts.Envelope, error) {
	return nil, nil
}

func (stubCodeImportManifestFactLoader) ListActiveInTreeManifestOwners(context.Context) ([]manifest.OwnerDeclaration, error) {
	return nil, nil
}

type stubCodeImportIntentWriter struct{}

func (stubCodeImportIntentWriter) UpsertIntents(context.Context, []model.Row) error {
	return nil
}

func (stubCodeImportIntentWriter) ReplaceRepoDependencyGenerationIntents(
	context.Context, repo.RepoDependencyGenerationReplace,
) (repo.RepoDependencyGenerationReplaceResult, error) {
	return repo.RepoDependencyGenerationReplaceResult{}, nil
}

type stubWorkloadIdentityWriterForRegistry struct {
	result workload.WorkloadIdentityWriteResult
}

func (w *stubWorkloadIdentityWriterForRegistry) WriteWorkloadIdentity(
	_ context.Context, _ workload.WorkloadIdentityWrite,
) (workload.WorkloadIdentityWriteResult, error) {
	return w.result, nil
}

func TestNewDefaultRegistryWiresCodeImportManifestOwnerLoader(t *testing.T) {
	t.Parallel()

	reg, err := NewDefaultRegistry(DefaultHandlers{
		FactLoader:                 stubCodeImportManifestFactLoader{},
		RepoDependencyIntentWriter: stubCodeImportIntentWriter{},
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}
	def, ok := reg.Definition(reducercontract.DomainCodeImportRepoEdge)
	if !ok {
		t.Fatal("DomainCodeImportRepoEdge not registered")
	}
	wired, ok := def.Handler.(dependency.CodeImportRepoEdgeHandler)
	if !ok {
		t.Fatalf("handler type = %T, want codedep.CodeImportRepoEdgeHandler", def.Handler)
	}
	if wired.ManifestOwnerLoader == nil {
		t.Fatal("NewDefaultRegistry() left CodeImportRepoEdgeHandler.ManifestOwnerLoader nil")
	}
}

func TestNewDefaultRegistryRegistersImplementedDomainsOnly(t *testing.T) {
	t.Parallel()

	reg, err := NewDefaultRegistry(DefaultHandlers{
		WorkloadIdentityWriter: &stubWorkloadIdentityWriterForRegistry{
			result: workload.WorkloadIdentityWriteResult{
				CanonicalID:     "canonical:workload/eshu",
				CanonicalWrites: 1,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v, want nil", err)
	}
	def, ok := reg.Definition(reducercontract.DomainWorkloadIdentity)
	if !ok {
		t.Fatal("Definition(workload_identity) ok = false, want true")
	}
	res, err := def.Handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:        "intent-3",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadIdentity,
		Cause:           "shared identity follow-up required",
		EntityKeys:      []string{"workload:eshu"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle() status = %q, want succeeded", res.Status)
	}
}
