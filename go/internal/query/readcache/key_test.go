// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestClassifyRouteAllowlist(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	okHandler := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	routes := []string{
		"GET /api/v0/security/findings",
		"GET /api/v0/security/cve/{cve_id}/correlation",
		"GET /api/v0/cloud/resources",
		"GET /api/v0/cloud/resources/summary",
		"GET /api/v0/supply-chain/impact/findings",
		"POST /api/v0/supply-chain/impact/suppressions",
		"GET /api/v0/status/pipeline",
		"GET /api/v0/status/collector-readiness",
		"GET /api/v0/collectors",
		"GET /api/v0/ingesters",
		"GET /api/v0/ingesters/{ingester}",
		"GET /api/v0/index-status",
		"GET /api/v0/collector-readiness",
		"GET /api/v0/repositories",
		"GET /api/v0/auth/profile",
		"GET /health",
	}
	for _, pattern := range routes {
		mux.HandleFunc(pattern, okHandler)
	}

	eligible := []struct {
		target string
		want   Family
	}{
		{"/api/v0/security/findings", FamilySecurity},
		{"/api/v0/security/cve/CVE-2026-0001/correlation", FamilySecurity},
		{"/api/v0/cloud/resources", FamilyCloudResources},
		{"/api/v0/cloud/resources/summary", FamilyCloudResources},
		{"/api/v0/supply-chain/impact/findings", FamilySupplyChain},
		{"/api/v0/status/pipeline", FamilyStatus},
		{"/api/v0/status/collector-readiness", FamilyStatus},
		{"/api/v0/collectors", FamilyStatus},
		{"/api/v0/ingesters", FamilyStatus},
		{"/api/v0/ingesters/repository", FamilyStatus},
		{"/api/v0/index-status", FamilyStatus},
		{"/api/v0/collector-readiness", FamilyStatus},
	}
	for _, tc := range eligible {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		fam, pat, ok := ClassifyRoute(mux, req)
		if !ok || fam != tc.want || pat == "" {
			t.Errorf("ClassifyRoute(%s) = (%q, %q, %v), want (%q, non-empty, true)", tc.target, fam, pat, ok, tc.want)
		}
	}

	ineligible := []struct {
		name   string
		method string
		target string
		accept string
	}{
		{"unregistered_security", http.MethodGet, "/api/v0/security/nonexistent", ""},
		{"post_suppression", http.MethodPost, "/api/v0/supply-chain/impact/suppressions", ""},
		{"head_security", http.MethodHead, "/api/v0/security/findings", ""},
		{"sse_accept", http.MethodGet, "/api/v0/status/pipeline", "text/event-stream"},
		{"non_allowlisted_repos", http.MethodGet, "/api/v0/repositories", ""},
		{"non_allowlisted_profile", http.MethodGet, "/api/v0/auth/profile", ""},
		{"health", http.MethodGet, "/health", ""},
	}
	for _, tc := range ineligible {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.target, nil)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
			if fam, pat, ok := ClassifyRoute(mux, req); ok {
				t.Fatalf("ClassifyRoute(%s %s) = (%q, %q, true), want false", tc.method, tc.target, fam, pat)
			}
		})
	}

	postReq := httptest.NewRequest(http.MethodPost, "/api/v0/supply-chain/impact/suppressions", nil)
	if !isSupplyChainSuppressionMutation(mux, postReq) {
		t.Fatal("isSupplyChainSuppressionMutation(POST /api/v0/supply-chain/impact/suppressions) = false, want true")
	}
	getReq := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/suppressions", nil)
	if isSupplyChainSuppressionMutation(mux, getReq) {
		t.Fatal("isSupplyChainSuppressionMutation(GET) = true, want false")
	}
}

func TestBuildCacheKeyAuthAndQueryIsolation(t *testing.T) {
	t.Parallel()

	const pattern = "GET /api/v0/security/findings"
	reqWith := func(target string, accept string, authCtx *auth.AuthContext) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		if authCtx != nil {
			r = r.WithContext(auth.ContextWithAuthContext(r.Context(), *authCtx))
		}
		return r
	}

	baseAuth := auth.AuthContext{
		Mode:                         auth.AuthModeScoped,
		TenantID:                     "tenant-a",
		WorkspaceID:                  "ws-1",
		SubjectClass:                 "user",
		PolicyRevisionHash:           "rev-1",
		AllScopes:                    false,
		AllowedScopeIDs:              []string{"scope-b", "scope-a"},
		AllowedRepositoryIDs:         []string{"repo-2", "repo-1"},
		PermissionCatalogEnforced:    true,
		AllowedPermissionFeatures:    []string{"security", "status"},
		AllowedPermissionDataClasses: []string{"findings", "metadata"},
	}
	baseKey := BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", &baseAuth), pattern)

	// Canonical equivalence: reordered query params, reordered/duplicated grants,
	// and whitespace-padded strings must produce the identical key.
	reorderedAuth := auth.AuthContext{
		Mode:                         auth.AuthModeScoped,
		TenantID:                     " tenant-a ",
		WorkspaceID:                  "ws-1",
		SubjectClass:                 "user",
		PolicyRevisionHash:           "rev-1",
		AllScopes:                    false,
		AllowedScopeIDs:              []string{"scope-a", "scope-b", "scope-a", " "},
		AllowedRepositoryIDs:         []string{"repo-1", "repo-2", "repo-1"},
		PermissionCatalogEnforced:    true,
		AllowedPermissionFeatures:    []string{"status", "security"},
		AllowedPermissionDataClasses: []string{"metadata", "findings"},
	}
	sameKey := BuildCacheKey(reqWith("/api/v0/security/findings?a=1&b=2&a=3", "", &reorderedAuth), pattern)
	if baseKey != sameKey {
		t.Fatal("canonicalized equivalent requests produced different cache keys")
	}
	// Per-key value order is semantically significant (r.URL.Query().Get returns first value).
	reorderedValsKey := BuildCacheKey(reqWith("/api/v0/security/findings?a=3&b=2&a=1", "", &baseAuth), pattern)
	if baseKey == reorderedValsKey {
		t.Fatal("reordered multi-value query params collided; first value matters for Query().Get")
	}

	// Every single isolation dimension must produce a distinct cache key.
	distinct := map[string]CacheKey{
		"unauthenticated": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", nil), pattern),
		"diff_mode": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.Mode = auth.AuthModeBrowserSession
			return &a
		}()), pattern),
		"diff_tenant": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.TenantID = "tenant-b"
			return &a
		}()), pattern),
		"diff_workspace": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.WorkspaceID = "ws-2"
			return &a
		}()), pattern),
		"diff_subject_class": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.SubjectClass = "service"
			return &a
		}()), pattern),
		"diff_policy_rev": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.PolicyRevisionHash = "rev-2"
			return &a
		}()), pattern),
		"diff_all_scopes": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.AllScopes = true
			return &a
		}()), pattern),
		"diff_allowed_scopes": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.AllowedScopeIDs = []string{"scope-a"}
			return &a
		}()), pattern),
		"diff_allowed_repos": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.AllowedRepositoryIDs = []string{"repo-1"}
			return &a
		}()), pattern),
		"diff_perm_enforced": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.PermissionCatalogEnforced = false
			return &a
		}()), pattern),
		"diff_perm_features": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.AllowedPermissionFeatures = []string{"security"}
			return &a
		}()), pattern),
		"diff_perm_data_classes": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", func() *auth.AuthContext {
			a := baseAuth
			a.AllowedPermissionDataClasses = []string{"findings"}
			return &a
		}()), pattern),
		"diff_query_value": BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=4", "", &baseAuth), pattern),
		"diff_envelope":    BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", querycontract.EnvelopeMIMEType, &baseAuth), pattern),
		"diff_pattern":     BuildCacheKey(reqWith("/api/v0/security/findings?b=2&a=1&a=3", "", &baseAuth), "GET /api/v0/security/other"),
		"diff_path":        BuildCacheKey(reqWith("/api/v0/security/findings/extra?b=2&a=1&a=3", "", &baseAuth), pattern),
	}

	for name, k := range distinct {
		if k == baseKey {
			t.Errorf("case %s collided with baseKey", name)
		}
	}

	// Length-prefix collision resistance: ("ab", "c") != ("a", "bc").
	k1 := BuildCacheKey(reqWith("/api/v0/security/findings", "", &auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "ab", WorkspaceID: "c",
	}), pattern)
	k2 := BuildCacheKey(reqWith("/api/v0/security/findings", "", &auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "a", WorkspaceID: "bc",
	}), pattern)
	if k1 == k2 {
		t.Fatal("length-prefix collision between TenantID+WorkspaceID boundaries")
	}

	// Scoped AllScopes still distinguishes AllowedScopeIDs when Mode != AuthModeShared.
	scopedAll1 := BuildCacheKey(reqWith("/api/v0/security/findings", "", &auth.AuthContext{
		Mode: auth.AuthModeScoped, AllScopes: true, AllowedScopeIDs: []string{"s1"},
	}), pattern)
	scopedAll2 := BuildCacheKey(reqWith("/api/v0/security/findings", "", &auth.AuthContext{
		Mode: auth.AuthModeScoped, AllScopes: true, AllowedScopeIDs: []string{"s2"},
	}), pattern)
	if scopedAll1 == scopedAll2 {
		t.Fatal("scoped AllScopes keys failed to distinguish AllowedScopeIDs")
	}
}
