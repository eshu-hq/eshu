// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBuildCoreRouterMountsObservabilityAssetsAndIncidentFleetFailClosedWhenNilDB(t *testing.T) {
	t.Parallel()

	router, err := BuildCoreRouter(CoreServeDeps{Profile: ProfileLocalAuthoritative})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	if router.ObservabilityAssets == nil {
		t.Fatal("router.ObservabilityAssets = nil, want mounted handler")
	}
	if router.Incident == nil || router.Incident.Fleet == nil {
		t.Fatal("router.Incident.Fleet = nil, want mounted fleet handler")
	}

	mux := http.NewServeMux()
	router.Mount(mux)

	for _, path := range []string{
		"/api/v0/observability/dashboards",
		"/api/v0/observability/rules",
		"/api/v0/observability/signals",
		"/api/v0/incidents",
		"/api/v0/incidents/services",
		"/api/v0/incidents/escalation-policies",
		"/api/v0/incidents/oncall",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s with nil DB: status = %d, want 503; body = %s", path, w.Code, w.Body.String())
		}
	}
}
