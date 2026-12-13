// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"
)

func newBrandingStore(t *testing.T) (*IdentitySubjectStore, *providerConfigFakeDB) {
	t.Helper()
	fake := newProviderConfigFakeDB()
	store := NewIdentitySubjectStore(fake)
	store.SetProviderSecretKeyring(testKeyring(t))
	return store, fake
}

func createBrandedOIDC(t *testing.T, store *IdentitySubjectStore, label, preset string) {
	t.Helper()
	if _, err := store.CreateProviderConfig(context.Background(), ProviderConfigCreate{
		ProviderConfigID:  "pc_brand",
		TenantID:          "default",
		ProviderKind:      "external_oidc",
		ProviderKeyHash:   "hash_brand",
		RevisionID:        "rev_1",
		ConfigurationHash: "cfg_hash",
		PlaintextSecret:   `{"client_secret":"s"}`,
		DisplayLabel:      label,
		BrandPreset:       preset,
		Now:               time.Now(),
	}); err != nil {
		t.Fatalf("CreateProviderConfig() error = %v", err)
	}
}

// TestProviderConfigBrandingRoundTripsThroughCreateAndReads proves the label
// and preset written at create time come back on both the single-row and the
// list read paths.
func TestProviderConfigBrandingRoundTripsThroughCreateAndReads(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "Acme Okta", "okta")

	detail, found, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
	if err != nil || !found {
		t.Fatalf("GetProviderConfigDetail() = %+v, %v, %v", detail, found, err)
	}
	if detail.DisplayLabel != "Acme Okta" || detail.BrandPreset != "okta" {
		t.Fatalf("detail branding = %q/%q, want Acme Okta/okta", detail.DisplayLabel, detail.BrandPreset)
	}
	items, err := store.ListProviderConfigs(context.Background(), "default")
	if err != nil || len(items) != 1 {
		t.Fatalf("ListProviderConfigs() = %+v, %v", items, err)
	}
	if items[0].DisplayLabel != "Acme Okta" || items[0].BrandPreset != "okta" {
		t.Fatalf("list branding = %q/%q, want Acme Okta/okta", items[0].DisplayLabel, items[0].BrandPreset)
	}
}

// TestProviderConfigWithoutBrandingReadsEmpty proves a row created without
// branding reads back with empty (NULL) label and preset.
func TestProviderConfigWithoutBrandingReadsEmpty(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "", "")

	detail, _, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
	if err != nil {
		t.Fatalf("GetProviderConfigDetail() error = %v", err)
	}
	if detail.DisplayLabel != "" || detail.BrandPreset != "" {
		t.Fatalf("detail branding = %q/%q, want empty", detail.DisplayLabel, detail.BrandPreset)
	}
}

func updateBranding(t *testing.T, store *IdentitySubjectStore, label, preset *string) {
	t.Helper()
	if _, err := store.UpdateProviderConfig(context.Background(), ProviderConfigUpdate{
		ProviderConfigID:  "pc_brand",
		TenantID:          "default",
		ProviderKind:      "external_oidc",
		RevisionID:        "rev_2",
		ConfigurationHash: "cfg_hash_2",
		PlaintextSecret:   `{"client_secret":"s2"}`,
		DisplayLabel:      label,
		BrandPreset:       preset,
		Now:               time.Now(),
	}); err != nil {
		t.Fatalf("UpdateProviderConfig() error = %v", err)
	}
}

// TestUpdateProviderConfigBrandingKeepSetAndClear proves the three update
// outcomes: omitted (nil) keeps the stored value, a value replaces it, and an
// explicit empty string clears it. Each field is independent.
func TestUpdateProviderConfigBrandingKeepSetAndClear(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "Acme Okta", "okta")

	read := func() (string, string) {
		detail, _, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
		if err != nil {
			t.Fatalf("GetProviderConfigDetail() error = %v", err)
		}
		return detail.DisplayLabel, detail.BrandPreset
	}

	updateBranding(t, store, nil, nil)
	if l, p := read(); l != "Acme Okta" || p != "okta" {
		t.Fatalf("after nil/nil update branding = %q/%q, want unchanged", l, p)
	}

	// Revision ids are unique per write; reuse the fake by bumping the id.
	update := func(rev string, label, preset *string) {
		if _, err := store.UpdateProviderConfig(context.Background(), ProviderConfigUpdate{
			ProviderConfigID: "pc_brand", TenantID: "default", ProviderKind: "external_oidc",
			RevisionID: rev, ConfigurationHash: "h", PlaintextSecret: `{"client_secret":"s"}`,
			DisplayLabel: label, BrandPreset: preset, Now: time.Now(),
		}); err != nil {
			t.Fatalf("UpdateProviderConfig() error = %v", err)
		}
	}
	update("rev_3", strPtr("Corp SSO"), nil)
	if l, p := read(); l != "Corp SSO" || p != "okta" {
		t.Fatalf("after label-only update branding = %q/%q, want Corp SSO/okta", l, p)
	}
	update("rev_4", nil, strPtr("oidc"))
	if l, p := read(); l != "Corp SSO" || p != "oidc" {
		t.Fatalf("after preset-only update branding = %q/%q, want Corp SSO/oidc", l, p)
	}
	update("rev_5", strPtr(""), strPtr(""))
	if l, p := read(); l != "" || p != "" {
		t.Fatalf("after clear update branding = %q/%q, want empty", l, p)
	}
}

// TestBrandingColumnsAreSelectedOnlyForPublicSafeReads pins the SQL shape: the
// pre-auth login list selects the two branding columns and nothing that
// identifies the IdP.
func TestBrandingColumnsAreSelectedOnlyForPublicSafeReads(t *testing.T) {
	t.Parallel()
	for _, col := range []string{"display_label", "brand_preset"} {
		if !strings.Contains(listActiveLoginProvidersQuery, col) {
			t.Errorf("listActiveLoginProvidersQuery does not select %s", col)
		}
	}
	for _, banned := range []string{"issuer_hash", "metadata_url_hash", "entity_id_hash", "client_id_hash", "credential_handle", "sealed_secret"} {
		if strings.Contains(listActiveLoginProvidersQuery, banned) {
			t.Errorf("listActiveLoginProvidersQuery selects %s", banned)
		}
	}
}
