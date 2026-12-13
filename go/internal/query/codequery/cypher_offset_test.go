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

// postCypherRoute posts body to one Cypher route and decodes a 200 reply.
func postCypherRoute(t *testing.T, h *CodeHandler, path string, handle func(*CodeHandler, http.ResponseWriter, *http.Request), body string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handle(h, w, req)
	var data map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &data)
	return w.Code, data, w.Body.String()
}

// TestCypherFirstPageWithholdsUnservableContinuation is the #12746 review
// P1-3 regression: a truncated page 1 advertised next_offset and
// pagination.next_args for a statement whose offset continuation the route
// then refused with 400. A statement is offset-pageable only when the route
// appended the terminal LIMIT, the final RETURN carries ORDER BY outside any
// string or comment, and the caller wrote no SKIP of their own.
func TestCypherFirstPageWithholdsUnservableContinuation(t *testing.T) {
	t.Parallel()
	queries := map[string]string{
		"no order by":               "MATCH (n) RETURN n.name AS name",
		"order by only in string":   "MATCH (n) WHERE n.note = 'ORDER BY x' RETURN n.name AS name",
		"order by only in comment":  "MATCH (n) RETURN n.name AS name // ORDER BY name",
		"order by only in block":    "MATCH (n) RETURN n.name AS name /* ORDER BY name */",
		"order by only before with": "MATCH (n) WITH n ORDER BY n.name LIMIT 1 MATCH (n)--(m) RETURN m.name AS name",
		"caller skip":               "MATCH (n) RETURN n.name AS name ORDER BY name SKIP 1",
		"union":                     "MATCH (n:A) RETURN n.name AS name UNION MATCH (n:B) RETURN n.name AS name ORDER BY name",
	}
	routes := []struct {
		path   string
		handle func(*CodeHandler, http.ResponseWriter, *http.Request)
	}{
		{"/api/v0/code/cypher", (*CodeHandler).handleCypherQuery},
		{"/api/v0/code/visualize", (*CodeHandler).handleVisualizeQuery},
	}
	rows := []map[string]any{{"name": "a"}, {"name": "b"}, {"name": "c"}}
	h := &CodeHandler{Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return rows, nil
	}}}
	for name, query := range queries {
		for _, route := range routes {
			t.Run(name+route.path, func(t *testing.T) {
				t.Parallel()
				body, _ := json.Marshal(map[string]any{"cypher_query": query, "limit": 2})
				code, data, raw := postCypherRoute(t, h, route.path, route.handle, string(body))
				if code != http.StatusOK {
					t.Fatalf("status = %d body=%s", code, raw)
				}
				if data["truncated"] != true {
					t.Fatalf("truncated = %#v, want true", data["truncated"])
				}
				if data["next_offset"] != nil {
					t.Fatalf("next_offset = %#v, want null for a statement offset cannot page", data["next_offset"])
				}
				if page, _ := data["pagination"].(map[string]any); page["next_args"] != nil {
					t.Fatalf("pagination.next_args = %#v, want omitted", page["next_args"])
				}
			})
		}
	}
}

// TestCypherOffsetRejectsCallerSkip pins the 400 for offset > 0 on a
// statement with its own SKIP: splicing a second SKIP produced invalid Cypher.
// SKIP inside a string literal or as a property name does not count.
func TestCypherOffsetRejectsCallerSkip(t *testing.T) {
	t.Parallel()
	h := &CodeHandler{Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
		t.Error("graph must not be read for a rejected offset")
		return nil, nil
	}}}
	for _, route := range []struct {
		path   string
		handle func(*CodeHandler, http.ResponseWriter, *http.Request)
	}{
		{"/api/v0/code/cypher", (*CodeHandler).handleCypherQuery},
		{"/api/v0/code/visualize", (*CodeHandler).handleVisualizeQuery},
	} {
		body := `{"cypher_query": "MATCH (n) RETURN n ORDER BY n.id SKIP 5", "limit": 10, "offset": 10}`
		code, _, raw := postCypherRoute(t, h, route.path, route.handle, body)
		if code != http.StatusBadRequest || !strings.Contains(raw, "SKIP") {
			t.Fatalf("%s status = %d body=%s, want 400 naming SKIP", route.path, code, raw)
		}
	}
}

// TestCypherOffsetIgnoresKeywordsInLiteralsAndProperties proves the shape
// scan is lexer-aware: a SKIP in a string and a .skip/.order property do not
// block paging, and the spliced SKIP lands before the appended LIMIT.
func TestCypherOffsetIgnoresKeywordsInLiteralsAndProperties(t *testing.T) {
	t.Parallel()
	var seen string
	h := &CodeHandler{Neo4j: fakeGraphReader{run: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
		seen = cypher
		return []map[string]any{{"name": "a"}}, nil
	}}}
	body, _ := json.Marshal(map[string]any{
		"cypher_query": "MATCH (n) WHERE n.note <> 'SKIP 3' AND n.skip = 1 RETURN n.order AS name ORDER BY name, n.id",
		"limit":        2, "offset": 4,
	})
	code, _, raw := postCypherRoute(t, h, "/api/v0/code/cypher", (*CodeHandler).handleCypherQuery, string(body))
	if code != http.StatusOK {
		t.Fatalf("status = %d body=%s", code, raw)
	}
	if !strings.HasSuffix(seen, "\nSKIP 4\nLIMIT 3") {
		t.Fatalf("cypher = %q, want spliced SKIP 4 before LIMIT 3", seen)
	}
}
