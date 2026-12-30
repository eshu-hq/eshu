// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/handle"
)

// stubWorkloadSiblingLookup returns one canned sibling for every name.
type stubWorkloadSiblingLookup struct {
	sibling workload.WorkloadSibling
}

func (s stubWorkloadSiblingLookup) ListWorkloadSiblings(
	_ context.Context,
	_ []string,
) ([]workload.WorkloadSibling, error) {
	return []workload.WorkloadSibling{s.sibling}, nil
}

// TestHandleLadderRegistrationCarriesSiblingLookup guards the wiring, not
// the logic.
//
// The handle ladder is only worth anything if the four provider-asserted
// consumers actually carry the sibling-lookup seam. A ladder that is correct
// in isolation and unwired in DefaultHandlers ships inert: every unit test
// passes, production falls back to legacy pass-through rows, and only a
// two-tenant collision (or nobody) notices. This test fails if the seam is
// dropped from any registration. Mirrors
// TestDeploymentMappingRegistrationCarriesScopeRepos.
func TestHandleLadderRegistrationCarriesSiblingLookup(t *testing.T) {
	t.Parallel()

	sibling := workload.WorkloadSibling{ID: "workload:repository:r_a:checkout", Name: "checkout", RepoID: "repository:r_a"}
	repos := &stubScopeReposReader{repos: []string{"repository:r_a"}}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                          &stubFactLoader{},
		WorkloadCloudRelationshipEdgeWriter: &recordingWorkloadCloudRelationshipWriter{},
		DocumentationEdgeWriter:             &fakeEdgeWriter{},
		ServiceCatalogCorrelationWriter:     &recordingServiceCatalogCorrelationWriter{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:             &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer: fixedSupplyChainImpactFencingTokenIssuer{token: 1},
		},
		ScopeRepos:            repos,
		WorkloadSiblingLookup: stubWorkloadSiblingLookup{sibling: sibling},
	})

	ctx := context.Background()
	assertSibling := func(t *testing.T, domain reducercontract.Domain, lookup handle.Lookup) {
		t.Helper()
		if lookup == nil {
			t.Fatalf("%s handler WorkloadLookup is nil: the handle ladder would ship inert on legacy pass-through", domain)
		}
		candidates, err := lookup.ListWorkloadHandleCandidates(ctx, []string{"checkout"})
		if err != nil {
			t.Fatalf("%s ListWorkloadHandleCandidates() error = %v", domain, err)
		}
		if len(candidates) != 1 || candidates[0].ID != sibling.ID {
			t.Fatalf("%s candidates = %+v, want the wired sibling %q: the registration wrapped a different seam", domain, candidates, sibling.ID)
		}
	}

	found := map[reducercontract.Domain]bool{}
	for _, definition := range definitions {
		switch definition.Domain {
		case reducercontract.DomainWorkloadCloudRelationshipMaterialization:
			handler, ok := definition.Handler.(workload.WorkloadCloudRelationshipMaterializationHandler)
			if !ok {
				t.Fatalf("handler for %s = %T, want workload.WorkloadCloudRelationshipMaterializationHandler", definition.Domain, definition.Handler)
			}
			if handler.ScopeRepos != handle.ScopeRepos(repos) {
				t.Fatal("cloud handler ScopeRepos is not the reader passed to DefaultHandlers")
			}
			if handler.WorkloadLookup == nil {
				t.Fatal("cloud handler WorkloadLookup is nil: the handle ladder would ship inert on legacy pass-through")
			}
			siblings, err := handler.WorkloadLookup.ListWorkloadSiblings(ctx, []string{"checkout"})
			if err != nil {
				t.Fatalf("cloud ListWorkloadSiblings() error = %v", err)
			}
			if len(siblings) != 1 || siblings[0].ID != sibling.ID {
				t.Fatalf("cloud siblings = %+v, want the wired sibling", siblings)
			}
			found[definition.Domain] = true
		case reducercontract.DomainDocumentationMaterialization:
			handler, ok := definition.Handler.(dependency.DocumentationEdgeMaterializationHandler)
			if !ok {
				t.Fatalf("handler for %s = %T, want codedep.DocumentationEdgeMaterializationHandler", definition.Domain, definition.Handler)
			}
			if handler.ScopeRepos != handle.ScopeRepos(repos) {
				t.Fatal("documentation handler ScopeRepos is not the reader passed to DefaultHandlers")
			}
			if handler.WorkloadLookup == nil {
				t.Fatal("documentation handler WorkloadLookup is nil: the handle ladder would ship inert on legacy pass-through")
			}
			siblings, err := handler.WorkloadLookup.ListWorkloadSiblings(ctx, []string{"checkout"})
			if err != nil {
				t.Fatalf("documentation ListWorkloadSiblings() error = %v", err)
			}
			if len(siblings) != 1 || siblings[0].ID != sibling.ID {
				t.Fatalf("documentation siblings = %+v, want the wired sibling", siblings)
			}
			found[definition.Domain] = true
		case reducercontract.DomainServiceCatalogCorrelation:
			handler, ok := definition.Handler.(service.ServiceCatalogCorrelationHandler)
			if !ok {
				t.Fatalf("handler for %s = %T, want ServiceCatalogCorrelationHandler", definition.Domain, definition.Handler)
			}
			if handler.ScopeRepos != handle.ScopeRepos(repos) {
				t.Fatal("service-catalog handler ScopeRepos is not the reader passed to DefaultHandlers")
			}
			assertSibling(t, definition.Domain, handler.WorkloadLookup)
			found[definition.Domain] = true
		case reducercontract.DomainSupplyChainImpact:
			handler, ok := definition.Handler.(supplychaincore.SupplyChainImpactHandler)
			if !ok {
				t.Fatalf("handler for %s = %T, want supplychaincore.SupplyChainImpactHandler", definition.Domain, definition.Handler)
			}
			if handler.ScopeRepos != handle.ScopeRepos(repos) {
				t.Fatal("supply-chain handler ScopeRepos is not the reader passed to DefaultHandlers")
			}
			assertSibling(t, definition.Domain, handler.WorkloadLookup)
			found[definition.Domain] = true
		}
	}
	for _, domain := range []reducercontract.Domain{
		reducercontract.DomainWorkloadCloudRelationshipMaterialization,
		reducercontract.DomainDocumentationMaterialization,
		reducercontract.DomainServiceCatalogCorrelation,
		reducercontract.DomainSupplyChainImpact,
	} {
		if !found[domain] {
			t.Fatalf("no %s registration found", domain)
		}
	}
}

// TestHandleLadderRegistrationKeepsLegacyPassThroughWithoutLookup pins the
// nil default: without a sibling lookup every consumer keeps legacy rows,
// so a binary without a graph read path behaves exactly as before.
func TestHandleLadderRegistrationKeepsLegacyPassThroughWithoutLookup(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                          &stubFactLoader{},
		WorkloadCloudRelationshipEdgeWriter: &recordingWorkloadCloudRelationshipWriter{},
		DocumentationEdgeWriter:             &fakeEdgeWriter{},
		ServiceCatalogCorrelationWriter:     &recordingServiceCatalogCorrelationWriter{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:             &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer: fixedSupplyChainImpactFencingTokenIssuer{token: 1},
		},
		ScopeRepos: &stubScopeReposReader{},
	})

	for _, definition := range definitions {
		switch definition.Domain {
		case reducercontract.DomainWorkloadCloudRelationshipMaterialization:
			handler := definition.Handler.(workload.WorkloadCloudRelationshipMaterializationHandler)
			if handler.WorkloadLookup != nil {
				t.Fatal("cloud handler WorkloadLookup non-nil without the dep: legacy pass-through would silently become miss-everything")
			}
		case reducercontract.DomainDocumentationMaterialization:
			handler := definition.Handler.(dependency.DocumentationEdgeMaterializationHandler)
			if handler.WorkloadLookup != nil {
				t.Fatal("documentation handler WorkloadLookup non-nil without the dep")
			}
		case reducercontract.DomainServiceCatalogCorrelation:
			handler := definition.Handler.(service.ServiceCatalogCorrelationHandler)
			if handler.WorkloadLookup != nil {
				t.Fatal("service-catalog handler WorkloadLookup non-nil without the dep")
			}
		case reducercontract.DomainSupplyChainImpact:
			handler := definition.Handler.(supplychaincore.SupplyChainImpactHandler)
			if handler.WorkloadLookup != nil {
				t.Fatal("supply-chain handler WorkloadLookup non-nil without the dep")
			}
		}
	}
}
