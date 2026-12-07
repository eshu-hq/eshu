// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// TerraformStateHandleBinding declares this package's verified reducer
// consumption of terraform_state kinds (#12225). Build-time metadata only.
var TerraformStateHandleBinding = contract.Bind(contract.Binding{
	ID:         "catalog/handle",
	FamilyID:   "terraform_state",
	ReducerDir: "go/internal/reducer/terraform/catalog",
	Symbol:     "Handle",
	Kinds:      []string{"terraform_state_provider_binding", "terraform_state_snapshot"},
})
