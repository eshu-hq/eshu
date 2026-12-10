// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScopedObservabilityAndIncidentFleetRoutesEnforceMethodAndPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/v0/observability/dashboards", true},
		{http.MethodGet, "/api/v0/observability/rules", true},
		{http.MethodGet, "/api/v0/observability/signals", true},
		{http.MethodGet, "/api/v0/incidents", true},
		{http.MethodGet, "/api/v0/incidents/services", true},
		{http.MethodGet, "/api/v0/incidents/escalation-policies", true},
		{http.MethodGet, "/api/v0/incidents/oncall", true},
		{http.MethodPost, "/api/v0/observability/dashboards", false},
		{http.MethodPost, "/api/v0/observability/rules", false},
		{http.MethodPost, "/api/v0/observability/signals", false},
		{http.MethodGet, "/api/v0/observability/dashboards/extra", false},
		{http.MethodPost, "/api/v0/incidents", false},
		{http.MethodPost, "/api/v0/incidents/services", false},
		{http.MethodPost, "/api/v0/incidents/escalation-policies", false},
		{http.MethodPost, "/api/v0/incidents/oncall", false},
		{http.MethodGet, "/api/v0/incidents/services/extra", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		got := scopedHTTPRouteSupportsTenantFilter(req)
		if got != tc.want {
			t.Errorf("scopedHTTPRouteSupportsTenantFilter(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
