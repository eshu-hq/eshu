// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// TestHandleCypherQueryOffsetPaging covers the #12746 offset contract for
// the read-only Cypher route: SKIP lands right before the appended terminal
// LIMIT, consecutive pages chain through next_offset, and the last page
// withholds it.
func TestHandleCypherQueryOffsetPaging(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{{"name": "a"}, {"name": "b"}, {"name": "c"}, {"name": "d"}, {"name": "e"}}
	var seen []string
	stub := fakeGraphReader{
		run: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			seen = append(seen, cypher)
			skip := 0
			for _, candidate := range []int{2, 4} {
				if strings.HasSuffix(cypher, "\nSKIP "+strconv.Itoa(candidate)+"\nLIMIT 3") {
					skip = candidate
				}
			}
			end := min(skip+3, len(rows))
			return rows[skip:end], nil
		},
	}
	h := &CodeHandler{Neo4j: stub}

	page := func(offset int) map[string]any {
		t.Helper()
		body := `{"cypher_query": "MATCH (n) RETURN n.name AS name ORDER BY name", "limit": 2, "offset": ` +
			strconv.Itoa(offset) + `}`
		req := httptest.NewRequest(http.MethodPost, "/api/v0/code/cypher", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.handleCypherQuery(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("offset %d status = %d body=%s", offset, w.Code, w.Body.String())
		}
		var data map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return data
	}

	first := page(0)
	if got := first["next_offset"]; got != float64(2) {
		t.Fatalf("page 1 next_offset = %#v, want 2", got)
	}
	second := page(2)
	if got := second["next_offset"]; got != float64(4) {
		t.Fatalf("page 2 next_offset = %#v, want 4", got)
	}
	third := page(4)
	if got := third["next_offset"]; got != nil {
		t.Fatalf("last page next_offset = %#v, want nil", got)
	}
	if results, _ := third["results"].([]any); len(results) != 1 {
		t.Fatalf("last page results = %#v, want one row", third["results"])
	}
	pageMeta, _ := second["pagination"].(map[string]any)
	if pageMeta["mode"] != "offset" || pageMeta["has_more"] != true {
		t.Fatalf("page 2 pagination = %#v, want offset mode with has_more", pageMeta)
	}
	if strings.Contains(seen[0], "SKIP") {
		t.Fatalf("offset 0 cypher = %q, want no SKIP", seen[0])
	}
}

// TestHandleCypherQueryOffsetRejections pins the 400s: out-of-range offsets,
// and offsets the statement cannot page honestly (its own LIMIT, no ORDER BY)
// on both Cypher routes, before any graph read.
func TestHandleCypherQueryOffsetRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
		want string
	}{
		{"negative", `{"cypher_query": "MATCH (n) RETURN n ORDER BY n.id", "offset": -1}`, "offset must be >= 0"},
		{"above cap", `{"cypher_query": "MATCH (n) RETURN n ORDER BY n.id", "offset": 10001}`, "offset must be <= 10000"},
		{"huge", `{"cypher_query": "MATCH (n) RETURN n ORDER BY n.id", "offset": 9223372036854775807}`, "offset must be <= 10000"},
		{"own limit", `{"cypher_query": "MATCH (n) RETURN n ORDER BY n.id LIMIT 5", "limit": 10, "offset": 5}`, "without its own terminal LIMIT"},
		{"unordered", `{"cypher_query": "MATCH (n) RETURN n", "offset": 5}`, "ORDER BY"},
	}
	routes := []struct {
		path   string
		handle func(*CodeHandler, http.ResponseWriter, *http.Request)
	}{
		{"/api/v0/code/cypher", (*CodeHandler).handleCypherQuery},
		{"/api/v0/code/visualize", (*CodeHandler).handleVisualizeQuery},
	}
	for _, tc := range cases {
		for _, route := range routes {
			t.Run(tc.name+route.path, func(t *testing.T) {
				t.Parallel()
				h := &CodeHandler{Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
					t.Error("graph must not be read for a rejected offset")
					return nil, nil
				}}}
				req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				route.handle(h, w, req)
				if w.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), tc.want) {
					t.Fatalf("body = %s, want %q", w.Body.String(), tc.want)
				}
			})
		}
	}
}
