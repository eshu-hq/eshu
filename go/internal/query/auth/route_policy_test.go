// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
)

// request builds the minimal request the route ledgers classify: method plus
// path, the only two fields every Group C predicate reads.
func request(method, path string) *http.Request {
	return httptest.NewRequest(method, path, nil)
}

// TestDrainedGroupCLedgers pins the row-2 leaf-2b (#9669) move: the Group C
// auth ledgers live here now, with the same entries and decisions the root
// package (and the MCP exhaustiveness gate) relied on.
func TestDrainedGroupCLedgers(t *testing.T) {
	t.Run("shared key only ledger", func(t *testing.T) {
		for _, surface := range []string{
			"POST /api/v0/code/cypher",
			"POST /api/v0/code/visualize",
			"POST /api/v0/supply-chain/impact/suppressions",
		} {
			if _, ok := SharedKeyOnlyRoutes[surface]; !ok {
				t.Errorf("SharedKeyOnlyRoutes is missing %q", surface)
			}
			if !IsSharedKeyOnlyRoute(request("POST", pathOf(surface))) {
				t.Errorf("IsSharedKeyOnlyRoute(%q) = false, want true", surface)
			}
		}
		if IsSharedKeyOnlyRoute(request("GET", "/api/v0/repositories")) {
			t.Error("IsSharedKeyOnlyRoute(GET /api/v0/repositories) = true, want false")
		}
	})
	t.Run("pending row filtering ledger stays closed", func(t *testing.T) {
		if len(PendingRowFilteringRoutes) != 0 {
			t.Errorf("len(PendingRowFilteringRoutes) = %d, want 0 (every Group B route promoted; the ledger stays as the closed gate, not an empty accident)", len(PendingRowFilteringRoutes))
		}
		if IsPendingRowFilteringRoute(request("GET", "/api/v0/repositories")) {
			t.Error("IsPendingRowFilteringRoute(GET /api/v0/repositories) = true, want false")
		}
	})
	t.Run("allowlist decision", func(t *testing.T) {
		allowlisted := [][2]string{
			{"GET", "/api/v0/repositories"},
			{"GET", "/api/v0/repositories/repo-1/deployed-infrastructure"},
			{"GET", "/api/v0/repositories/repo-1/working-context"},
			{"GET", "/api/v0/cloud/resources"},
			{"GET", "/api/v0/cloud/resources/summary"},
			{"GET", "/api/v0/cloud/resources/sg-1/relationships"},
			{"GET", "/api/v0/cloud/resources/arn%3Aaws%3Aiam%3A%3A123456789012%3Arole%2Fapp/relationships"},
			{"GET", "/api/v0/security/toxic-combinations"},
			{"GET", "/api/v0/security/findings"},
			{"GET", "/api/v0/security/findings/summary"},
			{"GET", "/api/v0/security/findings/coverage"},
			{"GET", "/api/v0/security/cve/CVE-2024-3094/correlation"},
			{"GET", "/api/v0/security/posture"},
			{"GET", "/api/v0/security/remediation/top-actions"},
			{"GET", "/api/v0/security/remediation/resources"},
			{"GET", "/api/v0/security/network/security-groups"},
			{"GET", "/api/v0/cloud/security-groups/rules"},
			{"GET", "/api/v0/security/edge/cloudflare"},
			{"GET", "/api/v0/security/cloudtrail/activity"},
			{"POST", "/api/v0/impact/host-blast-radius"},
			{"POST", "/api/v0/ask"},
			{"GET", "/sse"},
			{"POST", "/mcp/message"},
		}
		for _, probe := range allowlisted {
			if !ScopedHTTPRouteSupportsTenantFilter(request(probe[0], probe[1])) {
				t.Errorf("ScopedHTTPRouteSupportsTenantFilter(%s %s) = false, want true", probe[0], probe[1])
			}
		}
		if ScopedHTTPRouteSupportsTenantFilter(request("POST", "/api/v0/cloud/resources/summary")) {
			t.Error("ScopedHTTPRouteSupportsTenantFilter(POST /api/v0/cloud/resources/summary) = true, want false")
		}
		if ScopedHTTPRouteSupportsTenantFilter(request("POST", "/api/v0/cloud/resources/sg-1/relationships")) {
			t.Error("ScopedHTTPRouteSupportsTenantFilter(POST /api/v0/cloud/resources/sg-1/relationships) = true, want false")
		}
		if ScopedHTTPRouteSupportsTenantFilter(request("POST", "/api/v0/repositories/repo-1/deployed-infrastructure")) {
			t.Error("ScopedHTTPRouteSupportsTenantFilter(POST /api/v0/repositories/repo-1/deployed-infrastructure) = true, want false")
		}
		if ScopedHTTPRouteSupportsTenantFilter(request("POST", "/api/v0/code/cypher")) {
			t.Error("ScopedHTTPRouteSupportsTenantFilter(POST /api/v0/code/cypher) = true, want false")
		}
	})
	t.Run("surfaces agree with ledgers", func(t *testing.T) {
		mcpSurfaces := SharedKeyOnlyRouteSurfaces()
		sort.Strings(mcpSurfaces)
		want := []string{"POST /api/v0/code/cypher", "POST /api/v0/code/visualize"}
		sort.Strings(want)
		if len(mcpSurfaces) != len(want) {
			t.Fatalf("SharedKeyOnlyRouteSurfaces() = %v, want %v", mcpSurfaces, want)
		}
		for i := range want {
			if mcpSurfaces[i] != want[i] {
				t.Fatalf("SharedKeyOnlyRouteSurfaces() = %v, want %v", mcpSurfaces, want)
			}
		}
		if len(PendingRowFilteringRouteSurfaces()) != 0 {
			t.Errorf("PendingRowFilteringRouteSurfaces() = %v, want empty", PendingRowFilteringRouteSurfaces())
		}
	})
	t.Run("route policy stays fail closed", func(t *testing.T) {
		var closed BrowserSessionRoutePolicy
		if closed.AllowTenantBoundAllScopes {
			t.Fatal("zero BrowserSessionRoutePolicy admits, want fail-closed")
		}
		tenantBound := AuthContext{Mode: AuthModeBrowserSession, TenantID: "tenant_a", WorkspaceID: "workspace_a", AllScopes: true}
		if got := BrowserSessionRouteDenialReason(request("POST", "/api/v0/code/cypher"), tenantBound, BrowserSessionRoutePolicy{AllowTenantBoundAllScopes: true}); got == "" {
			t.Error("shared-key-only route admitted for a tenant-bound all-scope session, want a denial reason")
		}
		grantBound := request("GET", "/api/v0/repositories")
		if got := BrowserSessionRouteDenialReason(grantBound, tenantBound, BrowserSessionRoutePolicy{}); got == "" {
			t.Error("grant-bound route admitted under the zero policy, want a denial reason")
		}
		restricted := AuthContext{Mode: AuthModeBrowserSession, TenantID: "tenant_a", WorkspaceID: "workspace_a"}
		if got := BrowserSessionRouteDenialReason(grantBound, restricted, BrowserSessionRoutePolicy{}); got != "" {
			t.Errorf("restricted session denied grant-bound route with %q, want admission", got)
		}
	})
	t.Run("denial signal install mark read", func(t *testing.T) {
		ctx, denied := WithScopedRouteDenialSignal(context.Background())
		if denied() {
			t.Fatal("fresh signal reads denied, want false")
		}
		MarkScopedRouteDenied(ctx)
		if !denied() {
			t.Fatal("marked signal reads admitted, want true")
		}
		MarkScopedRouteDenied(context.Background())
	})
}

// pathOf splits a "METHOD /path" surface name back to its path half.
func pathOf(surface string) string {
	for i := len(surface) - 1; i >= 0; i-- {
		if surface[i] == ' ' {
			return surface[i+1:]
		}
	}
	return surface
}

func TestScopedCloudDNSRecordsRoute(t *testing.T) {
	t.Parallel()

	getReq := request(http.MethodGet, "/api/v0/cloud/dns-records")
	if !scopedCloudDNSRecordsRoute(getReq) {
		t.Fatal("scopedCloudDNSRecordsRoute(GET /api/v0/cloud/dns-records) = false, want true")
	}
	if !scopedCloudFamilyRoute(getReq) {
		t.Fatal("scopedCloudFamilyRoute(GET /api/v0/cloud/dns-records) = false, want true")
	}
	if !scopedHTTPRouteSupportsTenantFilter(getReq) {
		t.Fatal("scopedHTTPRouteSupportsTenantFilter(GET /api/v0/cloud/dns-records) = false, want true")
	}
	postReq := request(http.MethodPost, "/api/v0/cloud/dns-records")
	if scopedCloudDNSRecordsRoute(postReq) {
		t.Fatal("scopedCloudDNSRecordsRoute(POST /api/v0/cloud/dns-records) = true, want false")
	}
}

func TestScopedReplatformingPostureRoutes(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"/api/v0/replatforming/posture", "/api/v0/replatforming/rogue-resources"} {
		getReq := request(http.MethodGet, path)
		if !scopedReplatformingPostureRoute(getReq) || !scopedHTTPRouteSupportsTenantFilter(getReq) {
			t.Fatalf("GET %s must be a scoped-token route", path)
		}
		if scopedReplatformingPostureRoute(request(http.MethodPost, path)) {
			t.Fatalf("POST %s must not match the posture route", path)
		}
	}
	if scopedReplatformingPostureRoute(request(http.MethodGet, "/api/v0/replatforming/postures")) {
		t.Fatal("near-miss path must not match")
	}
}

func TestScopedDeploymentConfigQueryRoute(t *testing.T) {
	t.Parallel()

	postReq := request(http.MethodPost, "/api/v0/deployment-config/query")
	if !ScopedHTTPRouteSupportsTenantFilter(postReq) {
		t.Fatal("ScopedHTTPRouteSupportsTenantFilter(POST /api/v0/deployment-config/query) = false, want true")
	}
	if IsSharedKeyOnlyRoute(postReq) {
		t.Fatal("IsSharedKeyOnlyRoute(POST /api/v0/deployment-config/query) = true, want false")
	}
	restricted := AuthContext{Mode: AuthModeBrowserSession, TenantID: "tenant_a", WorkspaceID: "workspace_a"}
	if got := BrowserSessionRouteDenialReason(postReq, restricted, BrowserSessionRoutePolicy{}); got != "" {
		t.Fatalf("BrowserSessionRouteDenialReason(POST /api/v0/deployment-config/query) = %q, want empty", got)
	}

	getReq := request(http.MethodGet, "/api/v0/deployment-config/query")
	if ScopedHTTPRouteSupportsTenantFilter(getReq) {
		t.Fatal("ScopedHTTPRouteSupportsTenantFilter(GET /api/v0/deployment-config/query) = true, want false")
	}
}

func TestScopedSecurityPostureProgressTrustedAdvisorAndSSMSummaryRoutes(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"/api/v0/security/compute-posture/summary",
		"/api/v0/security/compute-posture",
		"/api/v0/security/remediation/progress",
		"/api/v0/security/trusted-advisor/checks/summary",
		"/api/v0/security/trusted-advisor/checks",
		"/api/v0/security/trusted-advisor/resources",
		"/api/v0/cloud/ssm-host-inventory/summary",
	} {
		if !ScopedHTTPRouteSupportsTenantFilter(request(http.MethodGet, path)) {
			t.Fatalf("ScopedHTTPRouteSupportsTenantFilter(GET %s) = false, want true", path)
		}
		if ScopedHTTPRouteSupportsTenantFilter(request(http.MethodPost, path)) {
			t.Fatalf("ScopedHTTPRouteSupportsTenantFilter(POST %s) = true, want false", path)
		}
	}
}

func TestScopedAuthAdminMutationRouteIncludesSetupComplete(t *testing.T) {
	t.Parallel()

	if !ScopedAuthAdminMutationRoute(request(http.MethodPost, "/api/v0/auth/setup/complete")) {
		t.Fatal("POST /api/v0/auth/setup/complete must be classified as ScopedAuthAdminMutationRoute")
	}
	if ScopedAuthAdminMutationRoute(request(http.MethodGet, "/api/v0/auth/setup/complete")) {
		t.Fatal("GET /api/v0/auth/setup/complete must not be classified as ScopedAuthAdminMutationRoute")
	}
}
