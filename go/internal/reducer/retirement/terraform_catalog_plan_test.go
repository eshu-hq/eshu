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
		disp, ok := RetireTableDispositionFor(table)
		if !ok {
			t.Fatalf("RetireTableDispositionFor missing %q", table)
		}
		if disp.Disposition != "2d" || len(disp.RemoveSteps) != 1 || disp.RemoveSteps[0] != "2d" {
			t.Fatalf("%s disposition = %q steps=%v, want 2d / [2d]", table, disp.Disposition, disp.RemoveSteps)
		}
	}
}
