// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScopedCloudResourceTypesRouteEnforcesMethodAndPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/v0/cloud/resource-types", true},
		{http.MethodPost, "/api/v0/cloud/resource-types", false},
		{http.MethodGet, "/api/v0/cloud/resource-types/extra", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := scopedCloudResourceTypesRoute(req); got != tc.want {
			t.Errorf("scopedCloudResourceTypesRoute(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
		if tc.want && !scopedCloudFamilyRoute(req) {
			t.Errorf("scopedCloudFamilyRoute(%s %s) = false, want true", tc.method, tc.path)
		}
	}
}
