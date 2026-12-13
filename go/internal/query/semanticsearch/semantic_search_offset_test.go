// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semanticsearch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/searchretrieval"
)

func semanticOffsetIndex(total int) *fakeSemanticSearchIndexStore {
	candidates := make([]searchretrieval.Candidate, 0, total)
	for i := 1; i <= total; i++ {
		candidates = append(candidates, searchretrieval.Candidate{
			Document: testutil.SemanticSearchDocumentFixture(
				fmt.Sprintf("searchdoc:%02d", i), "repo-payments", "Payments doc", "payment runbook",
			),
			Score:    float64(100 - i),
			Metadata: map[string]string{"search_method": "bm25"},
		})
	}
	return &fakeSemanticSearchIndexStore{result: SemanticSearchIndexResult{
		IndexedDocumentCount: total,
		Candidates:           candidates,
	}}
}

func semanticOffsetRequest(t *testing.T, mux *http.ServeMux, body map[string]any) (int, map[string]any, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, testutil.SemanticSearchHTTPRequest(t, body))
	if rec.Code != http.StatusOK {
		return rec.Code, nil, rec.Body.String()
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return rec.Code, envelope.Data.(map[string]any), rec.Body.String()
}

// TestSemanticSearchOffsetReadsTheWholeWindow is the #12746 regression: the
// handler retrieved only limit rows and then skipped offset of them, so page
// two came back short instead of continuing the ranked list.
func TestSemanticSearchOffsetReadsTheWholeWindow(t *testing.T) {
	t.Parallel()
	index := semanticOffsetIndex(5)
	handler := &SemanticSearchHandler{Index: index, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	var ids []string
	offset := 0
	for page := 0; page < 4; page++ {
		status, data, raw := semanticOffsetRequest(t, mux, map[string]any{
			"repo_id": "repo-payments", "query": "payment runbook", "mode": "keyword",
			"limit": 2, "offset": offset, "timeout_ms": 250,
		})
		if status != http.StatusOK {
			t.Fatalf("offset %d status = %d body=%s", offset, status, raw)
		}
		if got, want := index.query.Request.Limit, offset+2; got != want {
			t.Fatalf("offset %d retrieval limit = %d, want window %d", offset, got, want)
		}
		if got := data["limit"]; got != float64(2) {
			t.Fatalf("page limit = %#v, want 2", got)
		}
		for _, item := range data["results"].([]any) {
			doc := item.(map[string]any)["document"].(map[string]any)
			ids = append(ids, doc["id"].(string))
		}
		next, ok := data["next_offset"].(float64)
		if !ok {
			break
		}
		offset = int(next)
	}
	want := "searchdoc:01,searchdoc:02,searchdoc:03,searchdoc:04,searchdoc:05"
	if got := strings.Join(ids, ","); got != want {
		t.Fatalf("paged ids = %s, want %s", got, want)
	}
}

// TestSemanticSearchOffsetWithheldAtRankedWindow pins next_offset withholding
// at the 100-row ranked window, where the next page could not be served.
func TestSemanticSearchOffsetWithheldAtRankedWindow(t *testing.T) {
	t.Parallel()
	handler := &SemanticSearchHandler{Index: semanticOffsetIndex(120), Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)
	status, data, raw := semanticOffsetRequest(t, mux, map[string]any{
		"repo_id": "repo-payments", "query": "payment runbook", "mode": "keyword",
		"limit": 10, "offset": 95, "timeout_ms": 250,
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d body=%s", status, raw)
	}
	if got := len(data["results"].([]any)); got != 5 {
		t.Fatalf("results = %d, want the 5 rows left in the ranked window", got)
	}
	if data["next_offset"] != nil {
		t.Fatalf("next_offset = %#v, want withheld at the ranked window", data["next_offset"])
	}
	pageMeta := data["pagination"].(map[string]any)
	if _, ok := pageMeta["next_args"]; ok {
		t.Fatalf("pagination.next_args = %#v, want withheld", pageMeta["next_args"])
	}
}

func TestSemanticSearchOffsetRejections(t *testing.T) {
	t.Parallel()
	cases := map[string]map[string]any{
		"negative":       {"offset": -1},
		"past window":    {"offset": 100},
		"huge":           {"offset": int64(9223372036854775807)},
		"rerank reorder": {"offset": 2, "rerank": true},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			index := semanticOffsetIndex(3)
			handler := &SemanticSearchHandler{Index: index, Profile: querycontract.ProfileProduction}
			mux := http.NewServeMux()
			handler.Mount(mux)
			body := map[string]any{
				"repo_id": "repo-payments", "query": "payment runbook", "mode": "keyword",
				"limit": 2, "timeout_ms": 250,
			}
			for k, v := range extra {
				body[k] = v
			}
			status, _, raw := semanticOffsetRequest(t, mux, body)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 body=%s", status, raw)
			}
			if index.calls != 0 {
				t.Fatalf("index calls = %d, want none for a rejected offset", index.calls)
			}
		})
	}
}

// TestSemanticSearchRerankWithholdsOffsetContinuation pins that a reranked
// page hands out no offset continuation, since offset paging with rerank
// answers 400.
func TestSemanticSearchRerankWithholdsOffsetContinuation(t *testing.T) {
	t.Parallel()
	handler := &SemanticSearchHandler{Index: semanticOffsetIndex(5), Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)
	status, data, raw := semanticOffsetRequest(t, mux, map[string]any{
		"repo_id": "repo-payments", "query": "payment runbook", "mode": "keyword",
		"limit": 2, "rerank": true, "timeout_ms": 250,
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d body=%s", status, raw)
	}
	if data["truncated"] != true || data["next_offset"] != nil {
		t.Fatalf("truncated=%#v next_offset=%#v, want truncated with no offset continuation", data["truncated"], data["next_offset"])
	}
	if _, ok := data["pagination"].(map[string]any)["next_args"]; ok {
		t.Fatalf("pagination.next_args present on a reranked page: %#v", data["pagination"])
	}
}
