// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// LoadActiveSupplyChainImpactRepositoryFacts handles this operation in the evidence package.
func (h EvidenceLoader) LoadActiveSupplyChainImpactRepositoryFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	loader, ok := h.FactLoader.(correlation.ActiveRepositoryFactLoader)
	if !ok || correlation.HasPackageSourceRepositoryFact(envelopes) {
		return nil, nil
	}
	if _, ok := h.FactLoader.(correlation.ManifestDependencyRefusingLoader); !ok {
		return nil, nil
	}
	filter := SupplyChainImpactManifestDependencyFilter(envelopes)
	if len(filter.Ecosystems) == 0 || len(filter.PackageNames) == 0 {
		return nil, nil
	}
	repositories, err := loader.ListActiveRepositoryFacts(telemetry.ContextWithRepositoryCatalogDomain(ctx, string(reducercontract.DomainSupplyChainImpact)))
	if err != nil {
		return nil, factload.ClassifyFactLoadError(err)
	}
	return repositories, nil
}
