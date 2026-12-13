// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGraphEntityInventoryStrictLimitOffsetAndPagination(t *testing.T) {
	t.Parallel()

	reader := &graphEntityCountReader{
		countByLabel: map[string]int{"Workload": 3},
		listRows: []map[string]any{
			{"id": "w1", "name": "svc-a", "account": "repo-1"},
			{"id": "w2", "name": "svc-b", "account": "repo-1"},
			{"id": "w3", "name": "svc-c", "account": "repo-1"},
		},
	}
	handler := &GraphEntityInventoryHandler{Neo4j: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, bad := range []string{"?limit=0", "?limit=201", "?offset=-1", "?limit=abc"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/graph/entities"+bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("graph/entities%s status = %d, want 400", bad, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/graph/entities?kind=services&limit=2&offset=0", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["truncated"] != true || payload["next_offset"] != float64(2) {
		t.Fatalf("unexpected continuation: %#v", payload)
	}
	pg, ok := payload["pagination"].(map[string]any)
	if !ok || pg["mode"] != "offset" || pg["has_more"] != true {
		t.Fatalf("unexpected pagination: %#v", payload["pagination"])
	}
}

func TestStaticCatalogAndStatusRoutesEmitPaginationMetadata(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	(&SurfaceInventoryHandler{}).Mount(mux)
	(&CollectorExtractionReadinessHandler{}).Mount(mux)
	(&FactSchemaVersionHandler{}).Mount(mux)
	(&InvestigationWorkflowHandler{}).Mount(mux)
	(&StatusHandler{}).Mount(mux)
	(&AuthProviderListHandler{}).Mount(mux)

	for _, target := range []string{
		"/api/v0/surface-inventory?limit=2&offset=0",
		"/api/v0/collector-extraction-readiness?limit=2&offset=0",
		"/api/v0/fact-schema-versions?limit=2&offset=0",
		"/api/v0/investigation-workflows?limit=2&offset=0",
		"/api/v0/status/ingesters?limit=1&offset=0",
		"/api/v0/auth/providers?limit=10&offset=0",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200: %s", target, rec.Code, rec.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s decode: %v", target, err)
		}
		pg, ok := payload["pagination"].(map[string]any)
		if !ok || pg["mode"] != "offset" {
			t.Fatalf("%s missing canonical pagination metadata: %#v", target, payload["pagination"])
		}
	}

	for _, bad := range []string{
		"/api/v0/collector-extraction-readiness?offset=-1",
		"/api/v0/fact-schema-versions?offset=-1",
		"/api/v0/status/ingesters?limit=501",
		"/api/v0/auth/providers?limit=0",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, rec.Code)
		}
	}
}
