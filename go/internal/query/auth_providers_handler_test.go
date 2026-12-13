// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// fakeAuthProviderStore implements AuthProviderStore for unit tests.
// It records the tenantID supplied on each call so tests can assert isolation.
type fakeAuthProviderStore struct {
	// items is keyed by tenantID; callers that pass an unregistered tenantID
	// receive an empty list (simulating no providers for that tenant).
	byTenant map[string][]AuthProviderItem
	err      error
	// lastTenantID records the most recent tenantID passed to ListLoginProviders.
	lastTenantID string
}

func (f *fakeAuthProviderStore) ListLoginProviders(_ context.Context, tenantID string) ([]AuthProviderItem, error) {
	f.lastTenantID = tenantID
	if f.err != nil {
		return nil, f.err
	}
	if f.byTenant == nil {
		return nil, nil
	}
	return f.byTenant[tenantID], nil
}

func TestAuthProvidersHandlerReturnsConfiguredProviders(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant-a": {
				{ProviderConfigID: "okta-oidc", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
				{ProviderConfigID: "okta-saml", DisplayLabel: "Single sign-on (SAML)", ProviderKind: "saml"},
			},
		},
	}
	handler := &AuthProviderListHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Providers) != 2 {
		t.Fatalf("providers count = %d, want 2", len(resp.Providers))
	}

	// Assert first provider fields.
	p0 := resp.Providers[0]
	if p0["provider_config_id"] != "okta-oidc" {
		t.Errorf("providers[0].provider_config_id = %q, want %q", p0["provider_config_id"], "okta-oidc")
	}
	if p0["display_label"] != "Single sign-on (OIDC)" {
		t.Errorf("providers[0].display_label = %q, want generic OIDC label", p0["display_label"])
	}
	if p0["provider_kind"] != "oidc" {
		t.Errorf("providers[0].provider_kind = %q, want %q", p0["provider_kind"], "oidc")
	}
	// Assert the store received the correct tenantID.
	if store.lastTenantID != "tenant-a" {
		t.Errorf("store received tenantID = %q, want %q", store.lastTenantID, "tenant-a")
	}
	// Assert NO private IdP fields in the JSON body.
	raw := rec.Body.String()
	for _, forbidden := range []string{
		"issuer", "metadata_url", "entity_id", "client_id",
		"credential", "domain", "org", "group",
		"provider_key_hash", "issuer_hash",
	} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("response body MUST NOT contain %q (private IdP field): %s", forbidden, raw)
		}
	}

	// Assert Cache-Control header is set.
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Errorf("Cache-Control = %q, want %q", cc, "public, max-age=60")
	}
}

func TestAuthProvidersHandlerReturnsEmptyListWhenNoneConfigured(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{}}
	handler := &AuthProviderListHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Providers == nil || len(resp.Providers) != 0 {
		t.Fatalf("providers = %#v, want empty non-null array", resp.Providers)
	}
}

// TestAuthProvidersHandlerCrossTenantIsolation proves that a request for
// tenant-b never receives providers registered under tenant-a.
func TestAuthProvidersHandlerCrossTenantIsolation(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant-a": {
				{ProviderConfigID: "oidc-tenant-a", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
			},
			// tenant-b has no providers registered.
		},
	}
	handler := &AuthProviderListHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Request for tenant-b must return an empty list, not tenant-a's providers.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-b", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var resp struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Providers) != 0 {
		t.Errorf("cross-tenant isolation FAILED: tenant-b received %d providers (want 0): %s",
			len(resp.Providers), rec.Body.String())
	}
	// Assert the body does NOT contain tenant-a's provider_config_id.
	if strings.Contains(rec.Body.String(), "oidc-tenant-a") {
		t.Errorf("cross-tenant isolation FAILED: tenant-b response contains tenant-a provider id: %s",
			rec.Body.String())
	}
	// Assert the store was called with tenant-b, not tenant-a.
	if store.lastTenantID != "tenant-b" {
		t.Errorf("store received tenantID = %q, want %q", store.lastTenantID, "tenant-b")
	}
}

// TestAuthProvidersHandlerEmptyTenantIDUsesDefaultTenant proves that omitting
// tenant_id scopes the read to the default tenant only (#12774): another
// tenant's providers are never listed and there is no global scan. This
// replaced the earlier contract where an omitted tenant_id skipped the store.
func TestAuthProvidersHandlerEmptyTenantIDUsesDefaultTenant(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant-a": {
				{ProviderConfigID: "oidc-tenant-a", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
			},
		},
	}
	handler := &AuthProviderListHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var resp struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Providers) != 0 {
		t.Errorf("expected empty list for a default tenant with no providers, got %d providers: %s",
			len(resp.Providers), rec.Body.String())
	}
	// The store is asked about the default tenant, never another tenant and
	// never an empty tenant (which would be a global scan).
	if store.lastTenantID != DefaultAuthTenantID {
		t.Errorf("store tenantID = %q, want %q when tenant_id was omitted", store.lastTenantID, DefaultAuthTenantID)
	}
}

func TestAuthProvidersRouteIsPublic(t *testing.T) {
	t.Parallel()

	// Mount a stub handler on the route and wrap it in AuthMiddleware (no token
	// supplied). A public route must respond 200, not 401.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/auth/providers", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	authenticated := AuthMiddleware("shared-token", mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers", nil)
	rec := httptest.NewRecorder()
	authenticated.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v0/auth/providers status = %d, want %d (must be public)", rec.Code, http.StatusOK)
	}
}

// TestAuthProvidersHandlerPostureRequireSSOHidesLocalLogin proves issue
// #5165's acceptance criterion at the HTTP layer: an org with Okta
// configured AND require_sso on returns local_login_offered=false alongside
// the provider list, in the SAME GET /api/v0/auth/providers response — no
// second request to the sign-in-policy endpoint is required.
func TestAuthProvidersHandlerPostureRequireSSOHidesLocalLogin(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant-a": {
				{ProviderConfigID: "okta-oidc", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc", IconHint: "oidc"},
			},
		},
	}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: true}}
	handler := &AuthProviderListHandler{Store: store, Policy: policy}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	var resp struct {
		Providers                []map[string]any `json:"providers"`
		LocalLoginOffered        bool             `json:"local_login_offered"`
		SelfServiceTokensOffered bool             `json:"self_service_tokens_offered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Providers) != 1 {
		t.Fatalf("providers = %#v, want 1", resp.Providers)
	}
	if resp.Providers[0]["icon_hint"] != "oidc" {
		t.Errorf("providers[0].icon_hint = %q, want %q", resp.Providers[0]["icon_hint"], "oidc")
	}
	if resp.LocalLoginOffered {
		t.Error("local_login_offered = true, want false under require_sso")
	}
	if !resp.SelfServiceTokensOffered {
		t.Error("self_service_tokens_offered = false, want true")
	}
}

// TestAuthProvidersHandlerPostureNoRequireSSOOffersLocalLogin proves the
// "Okta but no require_sso" acceptance criterion: both the provider AND
// local_login_offered=true are present together.
func TestAuthProvidersHandlerPostureNoRequireSSOOffersLocalLogin(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant-a": {
				{ProviderConfigID: "okta-oidc", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
			},
		},
	}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: false}}
	handler := &AuthProviderListHandler{Store: store, Policy: policy}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	var resp struct {
		Providers         []map[string]any `json:"providers"`
		LocalLoginOffered bool             `json:"local_login_offered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Providers) != 1 {
		t.Fatalf("providers = %#v, want 1", resp.Providers)
	}
	if !resp.LocalLoginOffered {
		t.Error("local_login_offered = false, want true when require_sso is off")
	}
}

// TestAuthProvidersHandlerPostureZeroProvidersIsLocalOnly proves the "org
// with nothing configured" acceptance criterion at the HTTP layer: empty
// providers array, local_login_offered=true, matching "today's local-only
// page, unchanged".
func TestAuthProvidersHandlerPostureZeroProvidersIsLocalOnly(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{}}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: false}}
	handler := &AuthProviderListHandler{Store: store, Policy: policy}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	var resp struct {
		Providers                []map[string]any `json:"providers"`
		LocalLoginOffered        bool             `json:"local_login_offered"`
		SelfServiceTokensOffered bool             `json:"self_service_tokens_offered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Providers) != 0 {
		t.Fatalf("providers = %#v, want empty", resp.Providers)
	}
	if !resp.LocalLoginOffered || !resp.SelfServiceTokensOffered {
		t.Errorf("local_login_offered=%v self_service_tokens_offered=%v, want both true", resp.LocalLoginOffered, resp.SelfServiceTokensOffered)
	}
}

// TestAuthProvidersHandlerNilPolicyDefaultsLocalLoginOffered proves the
// nil-safe convention documented on AuthProviderListHandler.Policy: an unwired
// policy store (e.g. a test/dev environment) never breaks the response,
// defaulting local_login_offered to true.
func TestAuthProvidersHandlerNilPolicyDefaultsLocalLoginOffered(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{"tenant-a": {}}}
	handler := &AuthProviderListHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	var resp struct {
		LocalLoginOffered bool `json:"local_login_offered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.LocalLoginOffered {
		t.Error("local_login_offered = false, want true when Policy is nil")
	}
}

// TestAuthProvidersHandlerAdminEnablesProviderReflectsWithoutRestart proves
// issue #5165's "admin enables a provider → login page offers it on next
// load, no restart" acceptance criterion: two requests against the SAME
// handler/store instance (as it would be in the running process — the store
// reads live DB rows on every call, there is no in-process cache), where the
// second request observes a provider added between the two calls.
func TestAuthProvidersHandlerAdminEnablesProviderReflectsWithoutRestart(t *testing.T) {
	t.Parallel()

	store := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{"tenant-a": {}}}
	handler := &AuthProviderListHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	get := func() []map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var resp struct {
			Providers []map[string]any `json:"providers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp.Providers
	}

	if got := get(); len(got) != 0 {
		t.Fatalf("providers before admin enables anything = %#v, want empty", got)
	}

	// Simulate an admin enabling a new provider in the dashboard: the store's
	// backing data changes in place, exactly as a live DB row flipping to
	// active would change what the next ListLoginProviders call returns.
	store.byTenant["tenant-a"] = []AuthProviderItem{
		{ProviderConfigID: "new-okta", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
	}

	got := get()
	if len(got) != 1 || got[0]["provider_config_id"] != "new-okta" {
		t.Fatalf("providers after admin enables new-okta = %#v, want [new-okta] with NO restart/re-mount of the handler", got)
	}
}

func TestAuthProvidersHandlerNonGETIsNotPublic(t *testing.T) {
	t.Parallel()

	// POST to /api/v0/auth/providers must NOT bypass auth (only GET is public).
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v0/auth/providers", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	authenticated := AuthMiddleware("shared-token", mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/providers", nil)
	rec := httptest.NewRecorder()
	authenticated.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/v0/auth/providers status = %d, want %d (must NOT be public)", rec.Code, http.StatusUnauthorized)
	}
}

type pagedFakeAuthProviderStore struct {
	byTenant   map[string][]AuthProviderItem
	lastLimit  int
	lastOffset int
}

func (f *pagedFakeAuthProviderStore) ListLoginProviders(_ context.Context, tenantID string) ([]AuthProviderItem, error) {
	items := f.byTenant[tenantID]
	if len(items) > 500 {
		return items[:500], nil
	}
	return items, nil
}

func (f *pagedFakeAuthProviderStore) ListLoginProvidersPage(_ context.Context, tenantID string, limit, offset int) ([]AuthProviderItem, bool, error) {
	f.lastLimit = limit
	f.lastOffset = offset
	items := f.byTenant[tenantID]
	if offset >= len(items) {
		return []AuthProviderItem{}, false, nil
	}
	end := min(offset+limit, len(items))
	return items[offset:end], len(items) > offset+limit, nil
}

func TestAuthProvidersHandlerPagedStorePaginatesPast500(t *testing.T) {
	t.Parallel()

	all := make([]AuthProviderItem, 505)
	for i := range all {
		all[i] = AuthProviderItem{
			ProviderConfigID: fmt.Sprintf("oidc-%03d", i),
			DisplayLabel:     "Single sign-on (OIDC)",
			ProviderKind:     "oidc",
			IconHint:         "oidc",
		}
	}
	store := &pagedFakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{"tenant-a": all},
	}
	handler := &AuthProviderListHandler{
		Store:  store,
		Policy: &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: true}},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Page 1: limit=500, offset=0 -> 500 rows, truncated=true, next_offset=500.
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a&limit=500&offset=0", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d, want 200: %s", rec1.Code, rec1.Body.String())
	}
	if store.lastLimit != 500 || store.lastOffset != 0 {
		t.Fatalf("page 1 store args = (limit=%d, offset=%d), want (500, 0)", store.lastLimit, store.lastOffset)
	}
	var p1 struct {
		Providers         []AuthProviderItem `json:"providers"`
		LocalLoginOffered bool               `json:"local_login_offered"`
		Count             int                `json:"count"`
		Limit             int                `json:"limit"`
		Offset            int                `json:"offset"`
		Truncated         bool               `json:"truncated"`
		NextOffset        *int               `json:"next_offset"`
		Pagination        map[string]any     `json:"pagination"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &p1); err != nil {
		t.Fatalf("decode page 1: %v", err)
	}
	if len(p1.Providers) != 500 || p1.Count != 500 || !p1.Truncated || p1.NextOffset == nil || *p1.NextOffset != 500 {
		t.Fatalf("page 1 mismatch: len=%d count=%d truncated=%v next_offset=%v", len(p1.Providers), p1.Count, p1.Truncated, p1.NextOffset)
	}
	if p1.LocalLoginOffered {
		t.Error("page 1 local_login_offered = true, want false under require_sso")
	}
	if p1.Pagination["mode"] != "offset" || p1.Pagination["has_more"] != true || p1.Pagination["total_count_accuracy"] != "lower_bound" {
		t.Fatalf("page 1 pagination = %#v, want offset lower_bound has_more=true", p1.Pagination)
	}

	// Page 2: limit=500, offset=500 -> remaining 5 rows, truncated=false, next_offset=nil.
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a&limit=500&offset=500", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d, want 200: %s", rec2.Code, rec2.Body.String())
	}
	if store.lastLimit != 500 || store.lastOffset != 500 {
		t.Fatalf("page 2 store args = (limit=%d, offset=%d), want (500, 500)", store.lastLimit, store.lastOffset)
	}
	var p2 struct {
		Providers  []AuthProviderItem `json:"providers"`
		Count      int                `json:"count"`
		Truncated  bool               `json:"truncated"`
		NextOffset *int               `json:"next_offset"`
		Pagination map[string]any     `json:"pagination"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &p2); err != nil {
		t.Fatalf("decode page 2: %v", err)
	}
	if len(p2.Providers) != 5 || p2.Count != 5 || p2.Truncated || p2.NextOffset != nil {
		t.Fatalf("page 2 mismatch: len=%d count=%d truncated=%v next_offset=%v", len(p2.Providers), p2.Count, p2.Truncated, p2.NextOffset)
	}
	if p2.Providers[0].ProviderConfigID != "oidc-500" || p2.Providers[4].ProviderConfigID != "oidc-504" {
		t.Fatalf("page 2 provider ids = [%s .. %s], want [oidc-500 .. oidc-504]", p2.Providers[0].ProviderConfigID, p2.Providers[4].ProviderConfigID)
	}
	if p2.Pagination["has_more"] != false {
		t.Fatalf("page 2 pagination = %#v, want has_more=false", p2.Pagination)
	}

	// Huge offset (int64 max) must return 400 instead of overflowing or panicking.
	recHuge := httptest.NewRecorder()
	mux.ServeHTTP(recHuge, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a&limit=100&offset=9223372036854775807", nil))
	if recHuge.Code != http.StatusBadRequest {
		t.Fatalf("huge offset status = %d, want 400: %s", recHuge.Code, recHuge.Body.String())
	}

	// Offset right at authProvidersMaxOffset with more rows must withhold next_offset/next_args while keeping truncated=true.
	capped := authPosturePagedResultJSON([]AuthProviderItem{{ProviderConfigID: "p1"}}, true, true, 100, authProvidersMaxOffset, true)
	if capped["truncated"] != true {
		t.Fatalf("capped truncated = %#v, want true", capped["truncated"])
	}
	if capped["next_offset"].(*int) != nil {
		t.Fatalf("capped next_offset = %#v, want nil", capped["next_offset"])
	}
	if pm, ok := capped["pagination"].(pagination.Metadata); !ok || !pm.HasMore || pm.NextArgs != nil {
		t.Fatalf("capped pagination = %#v, want has_more=true and next_args=nil", capped["pagination"])
	}
}
