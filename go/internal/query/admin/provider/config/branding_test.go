// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// Branding proofs for #12774: display_label and brand_preset are validated at
// the admin write boundary, forwarded to the store, and echoed on reads.

func postProviderConfig(t *testing.T, store *fakeAdminProviderConfigMutationStore, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := newProviderConfigMutationMux(store, nil, &testutil.FakeGovernanceAuditAppender{})
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), providerConfigAdminAuth()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func brandedOIDCBody(extra string) string {
	return `{"provider_kind":"oidc","issuer":"https://idp.example.test","client_id":"client-1","client_secret":"s3cr3t-value"` + extra + `}`
}

func okStore() *fakeAdminProviderConfigMutationStore {
	return &fakeAdminProviderConfigMutationStore{result: WriteResult{
		ProviderConfigID: "pc_1", RevisionID: "rev_1", Status: "draft", Found: true, Changed: true,
	}}
}

func TestCreateForwardsBranding(t *testing.T) {
	t.Parallel()
	store := okStore()
	rec := postProviderConfig(t, store, "/api/v0/auth/admin/provider-configs",
		brandedOIDCBody(`,"display_label":"  Acme Okta ","brand_preset":"Okta"`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.gotCreate.DisplayLabel != "Acme Okta" || store.gotCreate.BrandPreset != "okta" {
		t.Fatalf("store got %q/%q, want normalized Acme Okta/okta", store.gotCreate.DisplayLabel, store.gotCreate.BrandPreset)
	}
}

func TestCreateWithoutBrandingLeavesItEmpty(t *testing.T) {
	t.Parallel()
	store := okStore()
	rec := postProviderConfig(t, store, "/api/v0/auth/admin/provider-configs", brandedOIDCBody(""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.gotCreate.DisplayLabel != "" || store.gotCreate.BrandPreset != "" {
		t.Fatalf("store got %q/%q, want empty", store.gotCreate.DisplayLabel, store.gotCreate.BrandPreset)
	}
}

func TestCreateRejectsInvalidBranding(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"html label":            `,"display_label":"<b>Okta</b>"`,
		"newline label":         `,"display_label":"Okta\nSSO"`,
		"long label":            `,"display_label":"` + strings.Repeat("a", 65) + `"`,
		"unknown preset":        `,"brand_preset":"azure"`,
		"preset wrong for kind": `,"brand_preset":"github"`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := okStore()
			rec := postProviderConfig(t, store, "/api/v0/auth/admin/provider-configs", brandedOIDCBody(extra))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if store.gotCreate.ProviderKind != "" {
				t.Fatal("store was called for an invalid branding request")
			}
			if strings.Contains(rec.Body.String(), "<b>") {
				t.Fatalf("400 body echoes operator input: %s", rec.Body.String())
			}
		})
	}
}

func TestGitHubCreateAcceptsGitHubPresetOnly(t *testing.T) {
	t.Parallel()
	body := func(preset string) string {
		return `{"provider_kind":"github","client_id":"gh","client_secret":"x","allowed_orgs":["example-org"],"brand_preset":"` + preset + `"}`
	}
	if rec := postProviderConfig(t, okStore(), "/api/v0/auth/admin/provider-configs", body("github")); rec.Code != http.StatusOK {
		t.Fatalf("github preset status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := postProviderConfig(t, okStore(), "/api/v0/auth/admin/provider-configs", body("okta")); rec.Code != http.StatusBadRequest {
		t.Fatalf("okta preset on github status = %d, want 400", rec.Code)
	}
}

// TestUpdateBrandingKeepSetClear pins the update contract: an omitted field is
// not forwarded (store keeps the stored value), a value is normalized and
// forwarded, and an explicit empty string is forwarded as a clear.
func TestUpdateBrandingKeepSetClear(t *testing.T) {
	t.Parallel()
	const path = "/api/v0/auth/admin/provider-configs/pc_1"

	store := okStore()
	if rec := postProviderConfig(t, store, path, brandedOIDCBody("")); rec.Code != http.StatusOK {
		t.Fatalf("omitted status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.gotUpdate.DisplayLabel != nil || store.gotUpdate.BrandPreset != nil {
		t.Fatalf("omitted branding forwarded as %v/%v, want nil/nil", store.gotUpdate.DisplayLabel, store.gotUpdate.BrandPreset)
	}

	store = okStore()
	if rec := postProviderConfig(t, store, path, brandedOIDCBody(`,"display_label":"Corp SSO","brand_preset":"okta"`)); rec.Code != http.StatusOK {
		t.Fatalf("set status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.gotUpdate.DisplayLabel == nil || *store.gotUpdate.DisplayLabel != "Corp SSO" ||
		store.gotUpdate.BrandPreset == nil || *store.gotUpdate.BrandPreset != "okta" {
		t.Fatalf("set branding forwarded as %v/%v", store.gotUpdate.DisplayLabel, store.gotUpdate.BrandPreset)
	}

	store = okStore()
	if rec := postProviderConfig(t, store, path, brandedOIDCBody(`,"display_label":"","brand_preset":""`)); rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.gotUpdate.DisplayLabel == nil || *store.gotUpdate.DisplayLabel != "" ||
		store.gotUpdate.BrandPreset == nil || *store.gotUpdate.BrandPreset != "" {
		t.Fatalf("clear branding forwarded as %v/%v, want pointers to empty", store.gotUpdate.DisplayLabel, store.gotUpdate.BrandPreset)
	}
}

func TestDetailJSONCarriesBranding(t *testing.T) {
	t.Parallel()
	got := providerConfigDetailJSON(Detail{ProviderConfigID: "pc_1", ProviderKind: "external_oidc", DisplayLabel: "Acme Okta", BrandPreset: "okta"})
	if got["display_label"] != "Acme Okta" || got["brand_preset"] != "okta" {
		t.Fatalf("detail JSON = %v, want display_label/brand_preset", got)
	}
	bare := providerConfigDetailJSON(Detail{ProviderConfigID: "pc_2", ProviderKind: "external_oidc"})
	if _, ok := bare["display_label"]; ok {
		t.Fatal("unset display_label must be omitted from the detail JSON")
	}
	if _, ok := bare["brand_preset"]; ok {
		t.Fatal("unset brand_preset must be omitted from the detail JSON")
	}
}
