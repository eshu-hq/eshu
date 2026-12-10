// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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

type stubNilDBOwnershipGraph struct{}

func (stubNilDBOwnershipGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if strings.Contains(cypher, "AS matched_selector") {
		return []map[string]any{
			{
				"matched_selector": "arn:aws:ecr:us-east-1:123456789012:repository/orders",
				"node_label":       "CloudResource",
				"uid":              "cr:orders",
				"resource_type":    "aws_ecr_repository",
				"name":             "orders",
				"arn":              "arn:aws:ecr:us-east-1:123456789012:repository/orders",
				"owning_repo_id":   "repository:r_orders",
			},
		}, nil
	}
	if strings.Contains(cypher, "DECLARES_CODEOWNER") {
		return []map[string]any{
			{
				"repository_id": "repository:r_orders",
				"repo_slug":     "acme/orders",
				"pattern":       "*",
				"source_path":   "CODEOWNERS",
				"order_index":   0,
				"owner_ref":     "@acme/orders",
			},
		}, nil
	}
	return nil, nil
}

func (stubNilDBOwnershipGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestBuildCoreRouterOwnershipResolveWorksWithNilDB(t *testing.T) {
	t.Parallel()

	router, err := BuildCoreRouter(CoreServeDeps{
		Graph:   stubNilDBOwnershipGraph{},
		Profile: ProfileLocalAuthoritative,
	})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	if router.Ownership == nil {
		t.Fatal("router.Ownership = nil, want mounted handler")
	}
	if router.Ownership.Correlations != nil {
		t.Fatalf("router.Ownership.Correlations = %#v, want nil when DB is nil", router.Ownership.Correlations)
	}

	mux := http.NewServeMux()
	router.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/ownership/resolve",
		bytes.NewBufferString(`{"resources":["arn:aws:ecr:us-east-1:123456789012:repository/orders"]}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/v0/ownership/resolve with nil DB: status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"repository:r_orders"`) || !strings.Contains(w.Body.String(), `"@acme/orders"`) {
		t.Fatalf("unexpected response body: %s", w.Body.String())
	}
}
