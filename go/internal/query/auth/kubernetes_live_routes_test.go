// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScopedKubernetesLiveRoutesEnforceMethodAndPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/v0/kubernetes/resources", true},
		{http.MethodGet, "/api/v0/kubernetes/resources/summary", true},
		{http.MethodGet, "/api/v0/kubernetes/topology/obj-1", true},
		{http.MethodGet, "/api/v0/kubernetes/topology/apps%2Fv1%2Fweb", true},
		{http.MethodGet, "/api/v0/kubernetes/topology/", false},
		{http.MethodGet, "/api/v0/kubernetes/topology/obj-1/extra", false},
		{http.MethodPost, "/api/v0/kubernetes/resources", false},
		{http.MethodPost, "/api/v0/kubernetes/topology/obj-1", false},
		{http.MethodGet, "/api/v0/kubernetes/resources/other", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		got := scopedKubernetesLiveResourcesRoute(req) || scopedKubernetesTopologyRoute(req)
		if got != tc.want {
			t.Errorf("scoped kubernetes live route (%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
