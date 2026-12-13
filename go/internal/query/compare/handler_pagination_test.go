// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compare

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompareEnvironmentsOffsetPaginationAndValidation(t *testing.T) {
	t.Parallel()

	var capturedOffsets []int
	handler := &Handler{
		Neo4j: fakeCompareGraphReader{
			runSingle: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
				switch {
				case strings.Contains(cypher, "MATCH (w:Workload)"):
					return map[string]any{
						"id": "workload:app", "name": "app", "kind": "service", "repo_id": "repo-app",
					}, nil
				case strings.Contains(cypher, "MATCH (i:WorkloadInstance)"):
					env, _ := params["environment"].(string)
					return map[string]any{
						"id": "inst:" + env, "name": "app-" + env, "kind": "service", "environment": env, "workload_id": "workload:app",
					}, nil
				default:
					return nil, nil
				}
			},
			run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "SKIP $offset") {
					if off, ok := params["offset"].(int); ok {
						capturedOffsets = append(capturedOffsets, off)
					}
					return []map[string]any{
						{"id": "res-1", "name": "db-1", "kind": "rds", "provider": "aws", "confidence": 0.9},
						{"id": "res-2", "name": "db-2", "kind": "rds", "provider": "aws", "confidence": 0.8},
					}, nil
				}
				return nil, nil
			},
		},
	}

	mux := http.NewServeMux()
	handler.Mount(mux)

	badReq := httptest.NewRequest(http.MethodPost, "/api/v0/compare/environments", bytes.NewBufferString(`{"workload_id":"workload:app","left":"qa","right":"prod","offset":-1}`))
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("negative offset status = %d, want 400", badRec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v0/compare/environments", bytes.NewBufferString(`{"workload_id":"workload:app","left":"qa","right":"prod","limit":1,"offset":2}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(capturedOffsets) != 2 || capturedOffsets[0] != 2 || capturedOffsets[1] != 2 {
		t.Fatalf("capturedOffsets = %v, want [2 2]", capturedOffsets)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["offset"] != float64(2) || payload["truncated"] != true || payload["next_offset"] != float64(3) {
		t.Fatalf("unexpected compare pagination fields: offset=%v truncated=%v next_offset=%v", payload["offset"], payload["truncated"], payload["next_offset"])
	}
	pg, ok := payload["pagination"].(map[string]any)
	if !ok || pg["mode"] != "offset" || pg["has_more"] != true {
		t.Fatalf("unexpected compare pagination metadata: %#v", payload["pagination"])
	}
}
