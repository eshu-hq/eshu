// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestScopedEcosystemDependencyGraphRouteEnforcesMethodAndPath pins the
// scoped-token allowlist entry for the ecosystem dependency graph: only the
// exact GET route is grant-bound admissible, and the cloud family
// dispatcher must admit it.
func TestScopedEcosystemDependencyGraphRouteEnforcesMethodAndPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/v0/ecosystem/dependency-graph", true},
		{http.MethodPost, "/api/v0/ecosystem/dependency-graph", false},
		{http.MethodGet, "/api/v0/ecosystem/overview", false},
		{http.MethodGet, "/api/v0/ecosystem/dependency-graph/extra", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := scopedEcosystemDependencyGraphRoute(req); got != tc.want {
			t.Errorf("scopedEcosystemDependencyGraphRoute(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/ecosystem/dependency-graph", nil)
	if !scopedCloudFamilyRoute(req) {
		t.Fatal("scopedCloudFamilyRoute must admit the ecosystem dependency graph route")
	}
}
