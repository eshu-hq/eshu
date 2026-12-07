// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestRetirementPlanAndCensusCoverTerraformCatalog(t *testing.T) {
	t.Parallel()

	entry, ok := RetirementDomainPlanFor(reducercontract.DomainTerraformCatalogProjection)
	if !ok {
		t.Fatalf("RetirementDomainPlanFor missing %q", reducercontract.DomainTerraformCatalogProjection)
	}
	if entry.Class != RetireDomainNotRepositoryScoped {
		t.Fatalf("retirement class = %q, want %q", entry.Class, RetireDomainNotRepositoryScoped)
	}
	for _, table := range []string{"terraform_provider_declarations", "terraform_module_declarations"} {
		if _, ok := RetireTableDispositionFor(table); !ok {
			t.Fatalf("RetireTableDispositionFor missing %q", table)
		}
	}
}
