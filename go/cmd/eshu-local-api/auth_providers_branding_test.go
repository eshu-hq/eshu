// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestListLoginProvidersAppliesOperatorBranding proves the pre-auth list
// surfaces the operator's display_label and brand_preset (#12774) for DB-backed
// providers, and falls back to the generic protocol label and icon when a row
// has no branding or carries a value that fails today's validation rules.
func TestListLoginProvidersAppliesOperatorBranding(t *testing.T) {
	t.Parallel()

	fakeDB := &authProvidersFakeDB{
		dbRows: []pgstatus.LoginProviderItem{
			{ProviderConfigID: "pc_okta", ProviderKind: "external_oidc", DisplayLabel: "Example Okta", BrandPreset: "okta"},
			{ProviderConfigID: "pc_plain", ProviderKind: "external_oidc"},
			{ProviderConfigID: "pc_saml_okta", ProviderKind: "external_saml", BrandPreset: "okta"},
			{ProviderConfigID: "pc_gh", ProviderKind: "external_github", DisplayLabel: "Example Git", BrandPreset: "github"},
			// Hand-edited rows: an unsafe label and a preset that does not fit
			// the kind must never reach the anonymous login page.
			{ProviderConfigID: "pc_unsafe", ProviderKind: "external_oidc", DisplayLabel: "<img src=x onerror=alert(1)>", BrandPreset: "github"},
		},
	}
	store := &authProviderListStore{
		identity:             pgstatus.NewIdentitySubjectStore(fakeDB),
		samlRuntimeEnabled:   true,
		githubRuntimeEnabled: true,
	}

	items, err := store.ListLoginProviders(context.Background(), "default")
	if err != nil {
		t.Fatalf("ListLoginProviders() error = %v", err)
	}
	want := map[string]query.AuthProviderItem{
		"pc_okta":      {ProviderConfigID: "pc_okta", DisplayLabel: "Example Okta", ProviderKind: "oidc", IconHint: "okta"},
		"pc_plain":     {ProviderConfigID: "pc_plain", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc", IconHint: "oidc"},
		"pc_saml_okta": {ProviderConfigID: "pc_saml_okta", DisplayLabel: "Single sign-on (SAML)", ProviderKind: "saml", IconHint: "okta"},
		"pc_gh":        {ProviderConfigID: "pc_gh", DisplayLabel: "Example Git", ProviderKind: "github", IconHint: "github"},
		"pc_unsafe":    {ProviderConfigID: "pc_unsafe", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc", IconHint: "oidc"},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items, want %d: %+v", len(items), len(want), items)
	}
	for _, item := range items {
		if got, ok := want[item.ProviderConfigID]; !ok || got != item {
			t.Errorf("item %q = %+v, want %+v", item.ProviderConfigID, item, got)
		}
	}

	// The pre-auth body carries only the five AuthProviderItem fields.
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"onerror", "<img", "tenant", "issuer", "client_id", "metadata", "secret"} {
		if strings.Contains(string(raw), banned) {
			t.Errorf("pre-auth provider JSON contains %q: %s", banned, raw)
		}
	}
}
