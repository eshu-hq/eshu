// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// TestMountServesRepositoryWorkingContext proves Handler.Mount wires the
// working-context route to the parent's graph reader and profile: the route
// answers 200 with the anchor repository the parent's reader returned, inside
// the byte budget the working package reports.
func TestMountServesRepositoryWorkingContext(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Neo4j: graph.FakeRepoGraphReader{
			RunSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
				return map[string]any{"id": "repo-payments", "name": "payments"}, nil
			},
			RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				return nil, nil
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/working-context", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data := querycontract.MapValue(env, "data")
	if got := querycontract.StringVal(querycontract.MapValue(data, "repo"), "name"); got != "payments" {
		t.Fatalf("data.repo.name = %q, want payments", got)
	}
	if got := querycontract.IntVal(querycontract.MapValue(data, "budget"), "max_bytes"); got != 10240 {
		t.Fatalf("data.budget.max_bytes = %d, want 10240", got)
	}
}

// TestMountWorkingContextHonorsLightweightProfile proves the mounted route
// inherits the parent's profile: the lightweight profile answers 501 before
// any graph read.
func TestMountWorkingContextHonorsLightweightProfile(t *testing.T) {
	t.Parallel()

	reads := 0
	handler := &Handler{
		Neo4j: graph.FakeRepoGraphReader{
			RunSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
				reads++
				return nil, nil
			},
		},
		Profile: querycontract.ProfileLocalLightweight,
	}

	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/working-context", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body = %s", w.Code, w.Body.String())
	}
	if reads != 0 {
		t.Fatalf("graph reads = %d, want 0 under the lightweight profile", reads)
	}
}
