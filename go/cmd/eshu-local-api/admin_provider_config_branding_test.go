// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestToAdminDetailCarriesBranding proves the admin read adapter forwards the
// stored login-button branding (#12774) from the store row to the admin view.
func TestToAdminDetailCarriesBranding(t *testing.T) {
	t.Parallel()

	adapter := &providerConfigReadAdapter{}
	detail := adapter.toAdminDetail(context.Background(), pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_branded",
		ProviderKind:     "external_oidc",
		Status:           "active",
		DisplayLabel:     "Example Okta",
		BrandPreset:      "okta",
	})
	if detail.DisplayLabel != "Example Okta" || detail.BrandPreset != "okta" {
		t.Fatalf("admin detail branding = %q/%q, want Example Okta/okta", detail.DisplayLabel, detail.BrandPreset)
	}
}
