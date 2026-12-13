// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func listProvidersFor(t *testing.T, handler *AuthProviderListHandler, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	target := "/api/v0/auth/providers"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// TestAuthProvidersHandlerOmittedTenantUsesDefaultTenant proves discovery with
// no tenant_id lists the default tenant's providers (#12774), so a
// single-tenant console needs no tenant hint, while an explicit tenant_id still
// scopes to that tenant.
func TestAuthProvidersHandlerOmittedTenantUsesDefaultTenant(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{
		"default":  {{ProviderConfigID: "pc_default", DisplayLabel: "Example Okta", ProviderKind: "oidc", IconHint: "okta"}},
		"tenant-a": {{ProviderConfigID: "pc_a", DisplayLabel: "Single sign-on (SAML)", ProviderKind: "saml", IconHint: "saml"}},
	}}
	handler := &AuthProviderListHandler{Store: store}

	for _, rawQuery := range []string{"", "tenant_id=", "tenant_id=%20%20"} {
		rec := listProvidersFor(t, handler, rawQuery)
		if rec.Code != http.StatusOK {
			t.Fatalf("query %q status = %d: %s", rawQuery, rec.Code, rec.Body.String())
		}
		if store.lastTenantID != "default" {
			t.Fatalf("query %q: store tenant = %q, want default", rawQuery, store.lastTenantID)
		}
		if body := rec.Body.String(); !strings.Contains(body, "pc_default") || strings.Contains(body, "pc_a") {
			t.Fatalf("query %q: body = %s, want only the default tenant's provider", rawQuery, body)
		}
	}

	rec := listProvidersFor(t, handler, "tenant_id=tenant-a")
	if store.lastTenantID != "tenant-a" || !strings.Contains(rec.Body.String(), "pc_a") || strings.Contains(rec.Body.String(), "pc_default") {
		t.Fatalf("explicit tenant: store tenant = %q body = %s, want tenant-a only", store.lastTenantID, rec.Body.String())
	}
}

// TestAuthProvidersHandlerConfiguredDefaultTenant proves the handler's
// DefaultTenantID field replaces the built-in "default".
func TestAuthProvidersHandlerConfiguredDefaultTenant(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{
		"acme": {{ProviderConfigID: "pc_acme", DisplayLabel: "GitHub", ProviderKind: "github", IconHint: "github"}},
	}}
	handler := &AuthProviderListHandler{Store: store, DefaultTenantID: "  acme "}
	rec := listProvidersFor(t, handler, "")
	if store.lastTenantID != "acme" || !strings.Contains(rec.Body.String(), "pc_acme") {
		t.Fatalf("store tenant = %q body = %s, want the configured default tenant acme", store.lastTenantID, rec.Body.String())
	}
}

// TestAuthProvidersHandlerNilStoreStillReturnsZeroConfigurationDefault pins the
// safe default for an unwired store: no error and an empty providers array.
func TestAuthProvidersHandlerNilStoreStillReturnsZeroConfigurationDefault(t *testing.T) {
	t.Parallel()
	rec := listProvidersFor(t, &AuthProviderListHandler{}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"providers":[]`) {
		t.Fatalf("status = %d body = %s, want 200 with an empty providers array", rec.Code, rec.Body.String())
	}
}
