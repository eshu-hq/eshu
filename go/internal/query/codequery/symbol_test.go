// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

func TestCodeHandlerFindSymbolRejectsHugeOffset(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{Content: content.FakePortContentStore{}, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/symbols/search",
		bytes.NewBufferString(`{"symbol":"renderApp","offset":10001}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "offset must be <= 10000") {
		t.Fatalf("body = %s, want offset bound error", w.Body.String())
	}
}

// TestCodeHandlerFindSymbolGraphOnlyOffsetPages pins the #12746 graph-only
// offset contract: with no content searcher the repo-anchored graph read
// fetches the offset+limit+1 window and the handler slices the page from it,
// so offset 1 starts at the second row and the truncated page chains on.
// Before #12746 the graph-only path refused any offset with 400.
func TestCodeHandlerFindSymbolGraphOnlyOffsetPages(t *testing.T) {
	t.Parallel()

	var limits []any
	reader := fakeGraphReader{run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
		if !strings.Contains(cypher, "$query") {
			return []map[string]any{{"id": "repo-a", "name": "repo-a", "repo_id": "repo-a"}}, nil
		}
		limits = append(limits, params["limit"])
		rows := make([]map[string]any, 0, 4)
		for _, id := range []string{"fn-1", "fn-2", "fn-3", "fn-4"} {
			rows = append(rows, map[string]any{
				"entity_id": id, "name": "renderApp", "labels": []any{"Function"},
				"file_path": "src/" + id + ".go", "repo_id": "repo-a", "repo_name": "repo-a",
			})
		}
		return rows, nil
	}}
	handler := &CodeHandler{Neo4j: reader, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/symbols/search",
		bytes.NewBufferString(`{"symbol":"renderApp","repo_id":"repo-a","limit":2,"offset":1}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s limits=%v", got, want, w.Body.String(), limits)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	results, _ := body["results"].([]any)
	if len(results) != 2 || results[0].(map[string]any)["entity_id"] != "fn-2" {
		t.Fatalf("results = %#v, want fn-2 and fn-3", body["results"])
	}
	if body["next_offset"] != float64(3) || body["truncated"] != true {
		t.Fatalf("next_offset = %#v truncated = %#v, want 3 and true", body["next_offset"], body["truncated"])
	}
}

func TestCodeHandlerFindSymbolRejectsMissingBackends(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/symbols/search",
		bytes.NewBufferString(`{"symbol":"renderApp"}`),
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusServiceUnavailable; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "symbol lookup backend is unavailable") {
		t.Fatalf("body = %s, want backend unavailable error", w.Body.String())
	}
}
