// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
)

// The holder and manifest reads live in the evidence leaf; the store
// methods below delegate to them over the store's handles so the
// queue-side fan-out port keeps one concrete implementation.

// FindPackageHolderCandidates implements the package-holder arm of
// contractsupply.SupplyChainImpactFanOut via the evidence leaf.
func (s SupplyChainImpactFanOutStore) FindPackageHolderCandidates(
	ctx context.Context,
	ownScopeID string,
	query contractsupply.PackageHolderQuery,
) ([]contractsupply.PackageHolderCandidate, error) {
	return evidence.FindPackageHolderCandidates(ctx, s.Handles(), ownScopeID, query)
}

// FindSBOMProductHolderCandidates implements
// contractsupply.SBOMProductHolderReader via the evidence leaf.
func (s SupplyChainImpactFanOutStore) FindSBOMProductHolderCandidates(
	ctx context.Context,
	ownScopeID string,
	productKeys []string,
) ([]contractsupply.SBOMProductHolderCandidate, error) {
	return evidence.FindSBOMProductHolderCandidates(ctx, s.Handles(), ownScopeID, productKeys)
}

var _ contractsupply.SBOMProductHolderReader = SupplyChainImpactFanOutStore{}

// FindRepositoryFindingHolders implements the repository-holder arm of
// contractsupply.SupplyChainImpactFanOut via the evidence leaf.
func (s SupplyChainImpactFanOutStore) FindRepositoryFindingHolders(
	ctx context.Context,
	ownScopeID string,
	repositoryIDs []string,
) ([]string, error) {
	return evidence.FindRepositoryFindingHolders(ctx, s, ownScopeID, repositoryIDs)
}

// FindInFlightNonMarkerScopes implements the marker-free in-flight read of
// contractsupply.SupplyChainImpactFanOut via the evidence leaf.
func (s SupplyChainImpactFanOutStore) FindInFlightNonMarkerScopes(
	ctx context.Context,
	ownScopeID string,
) ([]string, error) {
	return evidence.FindInFlightNonMarkerScopes(ctx, s, ownScopeID)
}

// ReadManifestDependencyGeneration reads a marker pass's generation via the
// evidence leaf.
func (s SupplyChainImpactFanOutStore) ReadManifestDependencyGeneration(
	ctx context.Context,
	scopeID string,
	generationID string,
) (facts.ManifestDependencyGeneration, error) {
	return evidence.ReadManifestDependencyGeneration(ctx, s.Handles(), scopeID, generationID)
}

// RecordManifestTriggerCompleted stamps the calling marker pass's completion
// via the evidence leaf.
func (s SupplyChainImpactFanOutStore) RecordManifestTriggerCompleted(
	ctx context.Context,
	intent reducercontract.Intent,
	baselineGenerationID string,
) error {
	return evidence.RecordManifestTriggerCompleted(ctx, s.Handles(), intent, baselineGenerationID)
}
