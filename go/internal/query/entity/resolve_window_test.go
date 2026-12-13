// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	entitycontract "github.com/eshu-hq/eshu/go/internal/query/querycontract/entity"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	testcontent "github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// cappedNameSearchStore enforces the production SearchEntityNames probe cap
// (content_reader_entity_names.go) so a handler that asks for a deeper window
// fails the way ContentReader does instead of silently succeeding.
type cappedNameSearchStore struct {
	testcontent.FakePortContentStore
	total  int
	limits []int
}

func (s *cappedNameSearchStore) SearchEntityNames(_ context.Context, search entitycontract.EntityNameSearch) ([]querycontract.EntityContent, error) {
	s.limits = append(s.limits, search.Limit)
	if search.Limit > entitycontract.EntityNameSearchProbeLimit {
		return nil, fmt.Errorf("entity name search limit %d exceeds %d", search.Limit, entitycontract.EntityNameSearchProbeLimit)
	}
	rows := make([]querycontract.EntityContent, 0, search.Limit)
	for i := 0; i < s.total && len(rows) < search.Limit; i++ {
		rows = append(rows, querycontract.EntityContent{
			EntityID: fmt.Sprintf("content-entity:e%04d", i), RepoID: "repo-a",
			RelativePath: fmt.Sprintf("src/f%04d.go", i), EntityType: "Function", EntityName: search.Name,
		})
	}
	return rows, nil
}

func postResolve(t *testing.T, handler *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v0/entities/resolve", bytes.NewBufferString(body))
	handler.ResolveEntity(rec, req)
	return rec
}

// assertWindowEndPage checks a page that reaches the 200-row resolve window:
// 200 OK, rows up to the window end, truncated, and no continuation.
func assertWindowEndPage(t *testing.T, rec *httptest.ResponseRecorder, wantCount int) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	body := testutil.DecodeResponseBody(t, rec)
	if got := len(body["entities"].([]any)); got != wantCount {
		t.Fatalf("entities = %d, want %d", got, wantCount)
	}
	if body["truncated"] != true {
		t.Fatalf("truncated = %#v, want true", body["truncated"])
	}
	if body["next_offset"] != nil {
		t.Fatalf("next_offset = %#v, want null past the resolve window", body["next_offset"])
	}
	page, _ := body["pagination"].(map[string]any)
	if page["next_args"] != nil {
		t.Fatalf("pagination.next_args = %#v, want omitted past the resolve window", page["next_args"])
	}
}

// TestResolveEntityGlobalTypedOffsetStaysInsideNameSearchCap is the #12746
// review P1-1 regression: a global typed resolve at offset+limit > 200 asked
// SearchEntityNames for more than 201 rows and answered 500.
func TestResolveEntityGlobalTypedOffsetStaysInsideNameSearchCap(t *testing.T) {
	t.Parallel()
	store := &cappedNameSearchStore{total: 300}
	handler := &Handler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec := postResolve(t, handler, `{"name":"handler","type":"function","limit":100,"offset":150}`)
	assertWindowEndPage(t, rec, 50)
	for _, limit := range store.limits {
		if limit > entitycontract.EntityNameSearchProbeLimit {
			t.Fatalf("SearchEntityNames limit = %d, want <= %d", limit, entitycontract.EntityNameSearchProbeLimit)
		}
	}
}

// TestResolveEntityNameFirstOffsetStaysInsideNameSearchCap covers the
// untyped name-first fan-out: its content branch shares the same cap.
func TestResolveEntityNameFirstOffsetStaysInsideNameSearchCap(t *testing.T) {
	t.Parallel()
	store := &cappedNameSearchStore{total: 300}
	handler := &Handler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec := postResolve(t, handler, `{"name":"handler","limit":100,"offset":199}`)
	assertWindowEndPage(t, rec, 1)
}

// TestResolveEntityOffsetPastWindowRejected pins the 400 for an offset at or
// past the 200-row resolve window.
func TestResolveEntityOffsetPastWindowRejected(t *testing.T) {
	t.Parallel()
	store := &cappedNameSearchStore{total: 300}
	handler := &Handler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec := postResolve(t, handler, `{"name":"handler","type":"function","offset":200}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "offset must be <= 199") {
		t.Fatalf("status = %d body=%s, want 400 offset bound", rec.Code, rec.Body.String())
	}
	if len(store.limits) != 0 {
		t.Fatalf("SearchEntityNames called %d times for a rejected offset", len(store.limits))
	}
}

// keyCountingStore records the unique key count of every exact-key
// enrichment lookup on top of the fake's own 101-key cap.
type keyCountingStore struct {
	testcontent.FakePortContentStore
	keyBatches []int
}

func (s *keyCountingStore) ListRepoEntitiesByKeys(ctx context.Context, repoID string, keys []querycontract.EntityContentKey) ([]querycontract.EntityContent, error) {
	s.keyBatches = append(s.keyBatches, len(keys))
	return s.FakePortContentStore.ListRepoEntitiesByKeys(ctx, repoID, keys)
}

// TestResolveEntityRepoScopedDeepOffsetEnrichesOnlyThePage is the #12746
// review P1-1 regression for the repo-scoped graph path: enrichment ran over
// the whole offset+limit+1 window before slicing, so a deep offset sent more
// than 101 keys to ListRepoEntitiesByKeys and answered 500.
func TestResolveEntityRepoScopedDeepOffsetEnrichesOnlyThePage(t *testing.T) {
	t.Parallel()
	reader := graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
		if !strings.Contains(cypher, "REPO_CONTAINS") || !strings.Contains(cypher, "e.name = $name") {
			return []map[string]any{{"id": "repo-a", "name": "repo-a", "repo_id": "repo-a"}}, nil
		}
		limit, _ := params["limit"].(int)
		rows := make([]map[string]any, 0, limit)
		for i := 0; i < 300 && len(rows) < limit; i++ {
			rows = append(rows, map[string]any{
				"id": fmt.Sprintf("function:h%04d", i), "labels": []any{"Function"}, "name": "handler",
				"file_path": fmt.Sprintf("src/h%04d.go", i), "repo_id": "repo-a", "repo_name": "repo-a",
			})
		}
		return rows, nil
	}}
	store := &keyCountingStore{FakePortContentStore: testcontent.FakePortContentStore{
		Repositories: []querycontract.RepositoryCatalogEntry{{ID: "repo-a", Name: "repo-a"}},
	}}
	handler := &Handler{Neo4j: reader, Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec := postResolve(t, handler, `{"name":"handler","type":"function","repo_id":"repo-a","limit":10,"offset":150}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	body := testutil.DecodeResponseBody(t, rec)
	ids := entityIDs(t, body)
	if len(ids) != 10 || ids[0] != "function:h0150" {
		t.Fatalf("page ids = %v, want 10 rows starting at function:h0150", ids)
	}
	if next, _ := body["next_offset"].(float64); int(next) != 160 {
		t.Fatalf("next_offset = %#v, want 160", body["next_offset"])
	}
	for _, n := range store.keyBatches {
		if n > 10 {
			t.Fatalf("enrichment key batch = %d, want <= page size 10", n)
		}
	}
}
