// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Relationships direction validation proof. It lives in the relationships
// leaf's external test package: it drives the root CodeHandler with no
// content store at all. Split from
// code_relationships_content_fallback_test.go at the lane-A move (#6060); the
// SQL-backed fallback proofs live in package query under the same basename.

func TestHandleRelationshipsRejectsInvalidDirection(t *testing.T) {
	t.Parallel()

	handler := &codequery.CodeHandler{}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/relationships",
		bytes.NewBufferString(`{"entity_id":"function-1","direction":"sideways"}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestHandleRelationshipsPaginationAndBounds(t *testing.T) {
	t.Parallel()

	var capturedCypher string
	var capturedParams map[string]any
	handler := &codequery.CodeHandler{
		Neo4j: fakeGraphReader{
			runSingle: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
				capturedCypher = cypher
				capturedParams = params
				return map[string]any{
					"id": "fn-1", "name": "alpha", "labels": []any{"Function"},
					"repo_id": "repo-1", "repo_name": "svc",
					"outgoing": []any{
						map[string]any{"direction": "outgoing", "type": "IMPORTS", "target_id": "mod:z", "target_name": "z"},
						map[string]any{"direction": "outgoing", "type": "CALLS", "target_id": "fn:b", "target_name": "b"},
						map[string]any{"direction": "outgoing", "type": "CALLS", "target_id": "fn:a", "target_name": "a"},
					},
					"incoming": []any{
						map[string]any{"direction": "incoming", "type": "CALLS", "source_id": "fn:caller", "source_name": "caller"},
					},
				}, nil
			},
			run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				capturedCypher = cypher
				capturedParams = params
				return []map[string]any{
					{"target_id": "fn:2", "target_name": "two", "depth": int64(1)},
					{"target_id": "fn:3", "target_name": "three", "depth": int64(2)},
					{"target_id": "fn:4", "target_name": "four", "depth": int64(2)},
				}, nil
			},
		},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/code/relationships", strings.NewReader(`{"entity_id":"fn-1","limit":2,"offset":3}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("direct status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		"WITH rel\n\t\t\tORDER BY",
		"coalesce(rel.call_kind, ''), coalesce(rel.reason, ''), coalesce(rel.confidence, 0)",
		"SKIP $offset",
		"LIMIT $edge_limit",
	} {
		if !strings.Contains(capturedCypher, want) {
			t.Fatalf("direct cypher missing %q:\n%s", want, capturedCypher)
		}
	}
	if capturedParams["offset"] != 3 || capturedParams["edge_limit"] != 3 {
		t.Fatalf("direct params offset/edge_limit = %v/%v, want 3/3", capturedParams["offset"], capturedParams["edge_limit"])
	}
	var directResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &directResp); err != nil {
		t.Fatalf("unmarshal direct: %v", err)
	}
	outgoing, _ := directResp["outgoing"].([]any)
	if len(outgoing) != 2 {
		t.Fatalf("direct len(outgoing) = %d, want 2", len(outgoing))
	}
	if got := outgoing[0].(map[string]any)["target_id"]; got != "fn:a" {
		t.Fatalf("direct outgoing[0].target_id = %v, want fn:a", got)
	}
	for k, want := range map[string]any{
		"limit": float64(2), "offset": float64(3), "truncated": true,
		"outgoing_truncated": true, "incoming_truncated": false, "next_offset": float64(5),
	} {
		if got := directResp[k]; got != want {
			t.Fatalf("direct[%q] = %#v, want %#v", k, got, want)
		}
	}
	if page, _ := directResp["pagination"].(map[string]any); page["mode"] != "offset" || page["has_more"] != true {
		t.Fatalf("direct pagination = %#v", page)
	}

	transRec := httptest.NewRecorder()
	mux.ServeHTTP(transRec, httptest.NewRequest(http.MethodPost, "/api/v0/code/relationships", strings.NewReader(`{"entity_id":"fn-1","relationship_type":"CALLS","direction":"outgoing","transitive":true,"limit":2,"offset":1}`)))
	if transRec.Code != http.StatusOK {
		t.Fatalf("transitive status = %d, want 200; body=%s", transRec.Code, transRec.Body.String())
	}
	for _, want := range []string{"SKIP $offset", "LIMIT $limit"} {
		if !strings.Contains(capturedCypher, want) {
			t.Fatalf("transitive cypher missing %q:\n%s", want, capturedCypher)
		}
	}
	if capturedParams["offset"] != 1 || capturedParams["limit"] != 3 {
		t.Fatalf("transitive params offset/limit = %v/%v, want 1/3", capturedParams["offset"], capturedParams["limit"])
	}
	var transResp map[string]any
	if err := json.Unmarshal(transRec.Body.Bytes(), &transResp); err != nil {
		t.Fatalf("unmarshal transitive: %v", err)
	}
	if transResp["truncated"] != true || transResp["outgoing_truncated"] != true || transResp["next_offset"] != float64(3) {
		t.Fatalf("transitive pagination fields = %#v", transResp)
	}

	for _, bad := range []string{`{"entity_id":"fn-1","offset":-1}`, `{"entity_id":"fn-1","offset":10001}`} {
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/api/v0/code/relationships", strings.NewReader(bad)))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, badRec.Code)
		}
	}
}

func TestHandleRelationshipsSortsMultiEdgesDeterministically(t *testing.T) {
	t.Parallel()

	handler := &codequery.CodeHandler{
		Neo4j: fakeGraphReader{
			runSingle: func(context.Context, string, map[string]any) (map[string]any, error) {
				return map[string]any{
					"id": "fn-1", "name": "alpha", "labels": []any{"Function"},
					"repo_id": "repo-1", "repo_name": "svc",
					"outgoing": []any{
						map[string]any{"direction": "outgoing", "type": "CALLS", "target_id": "fn:a", "target_name": "a", "call_kind": "method", "reason": "r2", "confidence": 0.9},
						map[string]any{"direction": "outgoing", "type": "CALLS", "target_id": "fn:a", "target_name": "a", "call_kind": "direct", "reason": "r2", "confidence": 0.8},
						map[string]any{"direction": "outgoing", "type": "CALLS", "target_id": "fn:a", "target_name": "a", "call_kind": "direct", "reason": "r1", "confidence": 0.95},
						map[string]any{"direction": "outgoing", "type": "CALLS", "target_id": "fn:a", "target_name": "a", "call_kind": "direct", "reason": "r1", "confidence": 0.5},
					},
					"incoming": []any{},
				}, nil
			},
		},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/code/relationships", strings.NewReader(`{"entity_id":"fn-1","limit":10}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	outgoing := resp["outgoing"].([]any)
	want := []struct {
		callKind, reason string
		confidence       float64
	}{
		{"direct", "r1", 0.5},
		{"direct", "r1", 0.95},
		{"direct", "r2", 0.8},
		{"method", "r2", 0.9},
	}
	for i, w := range want {
		row := outgoing[i].(map[string]any)
		if row["call_kind"] != w.callKind || row["reason"] != w.reason || row["confidence"] != w.confidence {
			t.Fatalf("outgoing[%d] = %#v, want call_kind=%s reason=%s confidence=%v", i, row, w.callKind, w.reason, w.confidence)
		}
	}
}
