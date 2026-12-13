// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// TestDeriveAuthPostureRequireSSOHidesLocalLogin proves the require_sso=true
// case from issue #5165's acceptance criteria: an org with a provider
// configured AND require_sso on gets LocalLoginOffered=false while its
// provider list is unaffected. This is the same signal the console picker
// uses to hide the local form (LoginPage.tsx's showLocalForm).
func TestDeriveAuthPostureRequireSSOHidesLocalLogin(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant_a": {
				{ProviderConfigID: "okta-oidc", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
			},
		},
	}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: true}}

	posture, err := DeriveAuthPosture(context.Background(), providers, policy, "tenant_a")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v", err)
	}
	if posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = true, want false under require_sso")
	}
	if len(posture.Providers) != 1 || posture.Providers[0].ProviderConfigID != "okta-oidc" {
		t.Errorf("Providers = %#v, want the single configured okta-oidc provider", posture.Providers)
	}
	if !posture.SelfServiceTokensOffered {
		t.Error("SelfServiceTokensOffered = false, want true (no sign-in-policy gate exists for self-service tokens today)")
	}
}

// TestDeriveAuthPostureNoRequireSSOOffersLocalLogin proves the "Okta but no
// require_sso" acceptance criterion: the provider button AND the local form
// are both offered.
func TestDeriveAuthPostureNoRequireSSOOffersLocalLogin(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant_a": {
				{ProviderConfigID: "okta-oidc", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc"},
			},
		},
	}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: false}}

	posture, err := DeriveAuthPosture(context.Background(), providers, policy, "tenant_a")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v", err)
	}
	if !posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = false, want true when require_sso is off")
	}
	if len(posture.Providers) != 1 {
		t.Errorf("Providers = %#v, want 1 configured provider", posture.Providers)
	}
}

// TestDeriveAuthPostureZeroProvidersOffersLocalLoginOnly proves the "org with
// nothing configured" acceptance criterion: empty provider list, local login
// still offered.
func TestDeriveAuthPostureZeroProvidersOffersLocalLoginOnly(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{}}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: false}}

	posture, err := DeriveAuthPosture(context.Background(), providers, policy, "tenant_a")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v", err)
	}
	if posture.Providers == nil || len(posture.Providers) != 0 {
		t.Fatalf("Providers = %#v, want empty non-nil slice", posture.Providers)
	}
	if !posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = false, want true when nothing is configured")
	}
}

// TestDeriveAuthPostureEmptyTenantIDFailsSafe proves that an unresolvable
// tenant never triggers a global cross-tenant scan and returns the safe
// zero-configuration default (matching AuthProviderListHandler's existing
// empty-tenant_id behavior), without ever calling either store.
func TestDeriveAuthPostureEmptyTenantIDFailsSafe(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant_a": {{ProviderConfigID: "okta-oidc", DisplayLabel: "x", ProviderKind: "oidc"}},
		},
	}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: true}}

	posture, err := DeriveAuthPosture(context.Background(), providers, policy, "")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v", err)
	}
	if len(posture.Providers) != 0 {
		t.Errorf("Providers = %#v, want empty for unresolvable tenant", posture.Providers)
	}
	if !posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = false, want true (safe default) for unresolvable tenant")
	}
	if providers.lastTenantID != "" {
		t.Errorf("provider store was called with tenantID=%q; empty tenant_id must never reach either store", providers.lastTenantID)
	}
	if len(policy.tenantIDs) != 0 {
		t.Errorf("policy store was called %d times; empty tenant_id must never reach either store", len(policy.tenantIDs))
	}
}

// TestDeriveAuthPosturePolicyReadErrorFailsOpenLocalLoginOffered proves the
// fail-open behavior this derivation intentionally mirrors from
// SignInPolicyReadHandler.handlePublicGet: a transient policy-store outage
// must never hide the local login form (this field is a UX hint, never the
// real enforcement boundary — requireSSODecision in
// local/sign_in_policy_gate.go is unaffected by it).
func TestDeriveAuthPosturePolicyReadErrorFailsOpenLocalLoginOffered(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"tenant_a": {{ProviderConfigID: "okta-oidc", DisplayLabel: "x", ProviderKind: "oidc"}},
		},
	}
	policy := &fakeSignInPolicyReadStore{err: errors.New("policy store unavailable")}

	posture, err := DeriveAuthPosture(context.Background(), providers, policy, "tenant_a")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v, want nil (policy read failure fails open)", err)
	}
	if !posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = false, want true on policy-store error (fail open)")
	}
	if len(posture.Providers) != 1 {
		t.Errorf("Providers = %#v, want the provider list unaffected by the policy error", posture.Providers)
	}
}

// TestDeriveAuthPostureNilPolicyStoreDefaultsLocalLoginOffered proves a nil
// SignInPolicyReadStore (matching AuthProviderListHandler's existing nil-safe
// convention for a test/dev environment without the sign-in policy wired)
// defaults to local login offered rather than panicking.
func TestDeriveAuthPostureNilPolicyStoreDefaultsLocalLoginOffered(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{byTenant: map[string][]AuthProviderItem{"tenant_a": {}}}

	posture, err := DeriveAuthPosture(context.Background(), providers, nil, "tenant_a")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v", err)
	}
	if !posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = false, want true when no policy store is wired")
	}
}

// TestDeriveAuthPostureProviderListErrorPropagates proves a provider-store
// failure is NOT swallowed (unlike the policy-read fail-open path): the
// provider list is the primary discovery signal, so a failure there must
// surface as a 500 from the handler rather than silently rendering an empty
// login picker, matching AuthProviderListHandler's pre-existing error
// handling for ListLoginProviders.
func TestDeriveAuthPostureProviderListErrorPropagates(t *testing.T) {
	t.Parallel()

	providers := &fakeAuthProviderStore{err: errors.New("provider store unavailable")}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{}}

	_, err := DeriveAuthPosture(context.Background(), providers, policy, "tenant_a")
	if err == nil {
		t.Fatal("DeriveAuthPosture() error = nil, want the provider-store error to propagate")
	}
}

// TestDeriveAuthPostureNilProviderStoreDefaultsSafe proves a nil
// AuthProviderStore (matching AuthProviderListHandler's h.Store nil-safe
// convention) returns the safe empty-posture default instead of panicking.
func TestDeriveAuthPostureNilProviderStoreDefaultsSafe(t *testing.T) {
	t.Parallel()

	posture, err := DeriveAuthPosture(context.Background(), nil, nil, "tenant_a")
	if err != nil {
		t.Fatalf("DeriveAuthPosture() error = %v", err)
	}
	if len(posture.Providers) != 0 {
		t.Errorf("Providers = %#v, want empty", posture.Providers)
	}
	if !posture.LocalLoginOffered {
		t.Error("LocalLoginOffered = false, want true (safe default)")
	}
}

func TestAuthProvidersHandlerGuardsAndOffsetValidation(t *testing.T) {
	t.Parallel()

	type pageResp struct {
		Providers                []AuthProviderItem `json:"providers"`
		LocalLoginOffered        bool               `json:"local_login_offered"`
		SelfServiceTokensOffered bool               `json:"self_service_tokens_offered"`
		Count                    int                `json:"count"`
		Limit                    int                `json:"limit"`
		Offset                   int                `json:"offset"`
		Truncated                bool               `json:"truncated"`
		NextOffset               *int               `json:"next_offset"`
	}

	// Nil receiver must short-circuit without dereferencing h.Store.
	var nilHandler *AuthProviderListHandler
	nilRec := httptest.NewRecorder()
	nilHandler.handleList(nilRec, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a&limit=7&offset=3", nil))
	if nilRec.Code != http.StatusOK {
		t.Fatalf("nil handler status = %d, want 200", nilRec.Code)
	}

	// Omitted tenant_id on a PagedAuthProviderStore reads the default tenant
	// (#12774), never the empty-string key or another tenant's providers.
	pagedStore := &pagedFakeAuthProviderStore{
		byTenant: map[string][]AuthProviderItem{
			"":         {{ProviderConfigID: "leaked", ProviderKind: "oidc"}},
			"tenant-a": makeAuthProviderFixtures(12),
		},
	}
	policy := &fakeSignInPolicyReadStore{policy: SignInPolicy{RequireSSO: true}}
	handler := &AuthProviderListHandler{Store: pagedStore, Policy: policy}
	mux := http.NewServeMux()
	handler.Mount(mux)

	emptyRec := httptest.NewRecorder()
	mux.ServeHTTP(emptyRec, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?limit=7&offset=3", nil))
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("omitted tenant_id status = %d, want 200", emptyRec.Code)
	}
	var emptyResp pageResp
	if err := json.Unmarshal(emptyRec.Body.Bytes(), &emptyResp); err != nil {
		t.Fatalf("decode omitted tenant_id response: %v", err)
	}
	if len(emptyResp.Providers) != 0 || !emptyResp.SelfServiceTokensOffered {
		t.Fatalf("omitted tenant_id posture = %+v, want no providers from other tenants and self_service_tokens_offered=true", emptyResp)
	}
	if strings.Contains(emptyRec.Body.String(), "leaked") {
		t.Fatalf("omitted tenant_id leaked the empty-key tenant's providers: %s", emptyRec.Body.String())
	}
	if len(policy.tenantIDs) != 1 || policy.tenantIDs[0] != DefaultAuthTenantID {
		t.Fatalf("omitted tenant_id policy tenants = %v, want exactly [%s]", policy.tenantIDs, DefaultAuthTenantID)
	}

	// Valid paged read must expose self_service_tokens_offered=true and exact next_offset=offset+count.
	pagedRec := httptest.NewRecorder()
	mux.ServeHTTP(pagedRec, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a&limit=7&offset=3", nil))
	if pagedRec.Code != http.StatusOK {
		t.Fatalf("paged read status = %d, want 200", pagedRec.Code)
	}
	var pagedResp pageResp
	if err := json.Unmarshal(pagedRec.Body.Bytes(), &pagedResp); err != nil {
		t.Fatalf("decode paged response: %v", err)
	}
	if !pagedResp.SelfServiceTokensOffered || pagedResp.LocalLoginOffered {
		t.Fatalf("paged flags: self_service_tokens_offered=%v local_login_offered=%v, want true/false", pagedResp.SelfServiceTokensOffered, pagedResp.LocalLoginOffered)
	}
	if pagedResp.Count != 7 || !pagedResp.Truncated || pagedResp.NextOffset == nil || *pagedResp.NextOffset != 10 {
		t.Fatalf("paged continuation = %+v, want count=7 truncated=true next_offset=10", pagedResp)
	}

	// Offset validation: non-integer, negative, and >MaxOffset must fail with 400; 0 and MaxOffset succeed.
	for _, tc := range []struct {
		rawOffset  string
		wantStatus int
	}{
		{rawOffset: "not-an-int", wantStatus: http.StatusBadRequest},
		{rawOffset: "-1", wantStatus: http.StatusBadRequest},
		{rawOffset: "0", wantStatus: http.StatusOK},
		{rawOffset: fmt.Sprintf("%d", authProvidersMaxOffset), wantStatus: http.StatusOK},
		{rawOffset: fmt.Sprintf("%d", authProvidersMaxOffset+1), wantStatus: http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/auth/providers?tenant_id=tenant-a&offset="+tc.rawOffset, nil))
		if rec.Code != tc.wantStatus {
			t.Fatalf("offset=%q status = %d, want %d: %s", tc.rawOffset, rec.Code, tc.wantStatus, rec.Body.String())
		}
	}
}

func TestAuthPosturePageJSONPaginationBoundaries(t *testing.T) {
	t.Parallel()

	twelve := AuthPosture{
		Providers:                makeAuthProviderFixtures(12),
		LocalLoginOffered:        true,
		SelfServiceTokensOffered: true,
	}
	large := AuthPosture{
		Providers:                makeAuthProviderFixtures(authProvidersMaxOffset + 5),
		LocalLoginOffered:        false,
		SelfServiceTokensOffered: true,
	}

	for _, tc := range []struct {
		name          string
		posture       AuthPosture
		limit         int
		offset        int
		wantCount     int
		wantTruncated bool
		wantNext      *int
	}{
		{
			name:          "mid_page_truncated_advances_by_offset_plus_page_len",
			posture:       twelve,
			limit:         7,
			offset:        3,
			wantCount:     7,
			wantTruncated: true,
			wantNext:      intPtrForAuthPostureTest(10),
		},
		{
			name:          "exact_end_of_slice_not_truncated",
			posture:       AuthPosture{Providers: makeAuthProviderFixtures(10), LocalLoginOffered: true, SelfServiceTokensOffered: true},
			limit:         7,
			offset:        3,
			wantCount:     7,
			wantTruncated: false,
			wantNext:      nil,
		},
		{
			name:          "zero_limit_with_remaining_rows_withholds_next_offset",
			posture:       twelve,
			limit:         0,
			offset:        3,
			wantCount:     0,
			wantTruncated: true,
			wantNext:      nil,
		},
		{
			name:          "next_offset_exactly_at_max_offset_is_emitted",
			posture:       large,
			limit:         3,
			offset:        authProvidersMaxOffset - 3,
			wantCount:     3,
			wantTruncated: true,
			wantNext:      intPtrForAuthPostureTest(authProvidersMaxOffset),
		},
		{
			name:          "next_offset_past_max_offset_is_withheld",
			posture:       large,
			limit:         3,
			offset:        authProvidersMaxOffset - 2,
			wantCount:     3,
			wantTruncated: true,
			wantNext:      nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := authPosturePageJSON(tc.posture, tc.limit, tc.offset)
			if got["count"] != tc.wantCount {
				t.Fatalf("count = %#v, want %d", got["count"], tc.wantCount)
			}
			if got["truncated"] != tc.wantTruncated {
				t.Fatalf("truncated = %#v, want %v", got["truncated"], tc.wantTruncated)
			}
			nextOffset := got["next_offset"].(*int)
			pageMeta, ok := got["pagination"].(pagination.Metadata)
			if !ok {
				t.Fatalf("pagination = %T, want pagination.Metadata", got["pagination"])
			}
			if tc.wantNext == nil {
				if nextOffset != nil {
					t.Fatalf("next_offset = %d, want nil", *nextOffset)
				}
				if pageMeta.NextArgs != nil {
					t.Fatalf("pagination.NextArgs = %#v, want nil", pageMeta.NextArgs)
				}
				return
			}
			if nextOffset == nil || *nextOffset != *tc.wantNext {
				t.Fatalf("next_offset = %v, want %d", nextOffset, *tc.wantNext)
			}
			if pageMeta.NextArgs == nil || pageMeta.NextArgs["offset"] != *tc.wantNext {
				t.Fatalf("pagination.NextArgs = %#v, want offset=%d", pageMeta.NextArgs, *tc.wantNext)
			}
		})
	}
}

func makeAuthProviderFixtures(n int) []AuthProviderItem {
	out := make([]AuthProviderItem, n)
	for i := range out {
		out[i] = AuthProviderItem{
			ProviderConfigID: fmt.Sprintf("oidc-%05d", i),
			DisplayLabel:     "Single sign-on (OIDC)",
			ProviderKind:     "oidc",
			IconHint:         "oidc",
		}
	}
	return out
}

func intPtrForAuthPostureTest(v int) *int {
	return &v
}
