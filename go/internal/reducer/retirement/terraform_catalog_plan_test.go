// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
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
	if strings.Contains(entry.Reason, "via scope_generations") {
		t.Fatalf("retirement plan reason still cites scope_generations cascade: %q", entry.Reason)
	}
	for _, table := range []string{"terraform_provider_declarations", "terraform_module_declarations"} {
		disp, ok := RetireTableDispositionFor(table)
		if !ok {
			t.Fatalf("RetireTableDispositionFor missing %q", table)
		}
		if disp.Disposition != "3" || len(disp.RemoveSteps) != 1 || disp.RemoveSteps[0] != "3" {
			t.Fatalf("%s disposition = %q steps=%v, want 3 / [3]", table, disp.Disposition, disp.RemoveSteps)
		}
		if !strings.Contains(disp.Reason, "ingestion_scopes(scope_id) ON DELETE CASCADE") {
			t.Fatalf("%s reason %q missing ingestion_scopes cascade contract", table, disp.Reason)
		}
		if strings.Contains(disp.Reason, "scope_generations(generation_id) ON DELETE CASCADE") {
			t.Fatalf("%s reason %q still cites scope_generations ON DELETE CASCADE", table, disp.Reason)
		}
	}
}

func TestRetirementPlanCoversCloudSecurityFindingMaterialization(t *testing.T) {
	t.Parallel()

	entry, ok := RetirementDomainPlanFor(reducercontract.DomainCloudSecurityFindingMaterialization)
	if !ok {
		t.Fatalf("RetirementDomainPlanFor missing %q", reducercontract.DomainCloudSecurityFindingMaterialization)
	}
	if entry.Class != RetireDomainNotRepositoryScoped {
		t.Fatalf("retirement class = %q, want %q", entry.Class, RetireDomainNotRepositoryScoped)
	}
	if !strings.Contains(entry.Reason, "CloudSecurityFinding") {
		t.Fatalf("retirement plan reason %q missing CloudSecurityFinding", entry.Reason)
	}
}
