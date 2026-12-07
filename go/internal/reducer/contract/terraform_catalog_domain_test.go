// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

func TestDomainTerraformCatalogProjectionIsValid(t *testing.T) {
	t.Parallel()

	if err := DomainTerraformCatalogProjection.Validate(); err != nil {
		t.Fatalf("DomainTerraformCatalogProjection.Validate() error = %v", err)
	}
	if got := string(DomainTerraformCatalogProjection); got != "terraform_catalog_projection" {
		t.Fatalf("DomainTerraformCatalogProjection = %q, want terraform_catalog_projection", got)
	}
}
