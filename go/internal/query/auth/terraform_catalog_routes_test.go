// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScopedTerraformCatalogRoutesEnforceMethodAndPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/v0/terraform/providers", true},
		{http.MethodGet, "/api/v0/terraform/modules", true},
		{http.MethodPost, "/api/v0/terraform/providers", false},
		{http.MethodGet, "/api/v0/terraform/other", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := scopedTerraformCatalogRoute(req); got != tc.want {
			t.Errorf("scopedTerraformCatalogRoute(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
