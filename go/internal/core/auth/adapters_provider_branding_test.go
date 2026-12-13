// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"testing"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestCoreToAdminDetailCarriesBranding proves the shared core read adapter
// forwards the stored login-button branding (#12774) to the admin view.
func TestCoreToAdminDetailCarriesBranding(t *testing.T) {
	t.Parallel()

	adapter := &coreProviderConfigReadAdapter{}
	detail := adapter.toAdminDetail(context.Background(), pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_branded",
		ProviderKind:     "external_saml",
		Status:           "active",
		DisplayLabel:     "Example SSO",
		BrandPreset:      "okta",
	})
	if detail.DisplayLabel != "Example SSO" || detail.BrandPreset != "okta" {
		t.Fatalf("admin detail branding = %q/%q, want Example SSO/okta", detail.DisplayLabel, detail.BrandPreset)
	}
}
