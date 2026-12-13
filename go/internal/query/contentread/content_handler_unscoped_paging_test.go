// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// pageFields decodes the continuation fields of a search reply.
func pageFields(t *testing.T, raw []byte) (nextOffset any, page map[string]any) {
	t.Helper()
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := env.Data["next_offset"]; !ok {
		t.Fatalf("next_offset key missing from %s", raw)
	}
	page, _ = env.Data["pagination"].(map[string]any)
	if page == nil {
		t.Fatalf("pagination missing from %s", raw)
	}
	return env.Data["next_offset"], page
}

var pagingPartial = &querycontract.SearchPartial{
	Reason:      querycontract.SearchPartialCandidateBudgetExceeded,
	RowsMatched: 4,
	Cursor:      querycontract.SearchCursor{RepoID: "r9", RelativePath: "z.go"},
}

// TestSearchFilesUnorderedWithholdsOffsetContinuation is the #12746 review
// P1-3 regression: order="unordered" refuses offset > 0 with 400, so its
// truncated page must not advertise next_offset or offset next_args.
func TestSearchFilesUnorderedWithholdsOffsetContinuation(t *testing.T) {
	t.Parallel()
	store := &unscopedSearchStore{unorderedPg: querycontract.FileSearchPage{
		Files: []querycontract.FileContent{{RepoID: "r1", RelativePath: "a.go"}}, More: true,
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, _ := postFileSearch(t, h, context.Background(), `{"query":"render","limit":1,"order":"unordered"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	next, page := pageFields(t, rec.Body.Bytes())
	if next != nil || page["next_args"] != nil {
		t.Fatalf("next_offset = %#v next_args = %#v, want neither for an unordered page", next, page["next_args"])
	}
	if page["has_more"] != true {
		t.Fatalf("has_more = %#v, want true", page["has_more"])
	}
}

// TestSearchFilesUnscopedPartialPageIsCursorMode covers a budget-cut page:
// the continuation is the partial cursor plus the remaining offset, never a
// bare next_offset that would restart the walk from the first key.
func TestSearchFilesUnscopedPartialPageIsCursorMode(t *testing.T) {
	t.Parallel()
	store := &unscopedSearchStore{page: querycontract.FileSearchPage{
		Files: []querycontract.FileContent{}, Partial: pagingPartial,
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, _ := postFileSearch(t, h, context.Background(), `{"query":"render","limit":2,"offset":6}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	next, page := pageFields(t, rec.Body.Bytes())
	if next != nil {
		t.Fatalf("next_offset = %#v, want null on a cursor page", next)
	}
	if page["mode"] != "cursor" {
		t.Fatalf("pagination.mode = %#v, want cursor", page["mode"])
	}
	args, _ := page["next_args"].(map[string]any)
	cursor, _ := args["cursor"].(map[string]any)
	if cursor["repo_id"] != "r9" || cursor["relative_path"] != "z.go" || args["offset"] != float64(2) {
		t.Fatalf("next_args = %#v, want partial cursor and offset 6-4=2", args)
	}
}

// TestSearchEntitiesUnscopedResumedPageIsCursorMode covers a resumed (cursor
// supplied) entity page that the budget did not cut: the continuation keeps
// the request cursor and advances the offset inside it.
func TestSearchEntitiesUnscopedResumedPageIsCursorMode(t *testing.T) {
	t.Parallel()
	store := &unscopedEntitySearchStore{page: querycontract.EntitySearchPage{
		Entities: []querycontract.EntityContent{{EntityID: "entity-1", RepoID: "r1", RelativePath: "a.go"}},
		More:     true,
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, _ := postEntitySearch(t, h, context.Background(),
		`{"query":"render","limit":1,"cursor":{"repo_id":"r0","relative_path":"m.go","start_line":3,"entity_id":"e0"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	next, page := pageFields(t, rec.Body.Bytes())
	if next != nil {
		t.Fatalf("next_offset = %#v, want null on a cursor page", next)
	}
	if page["mode"] != "cursor" {
		t.Fatalf("pagination.mode = %#v, want cursor", page["mode"])
	}
	args, _ := page["next_args"].(map[string]any)
	cursor, _ := args["cursor"].(map[string]any)
	if cursor["entity_id"] != "e0" || args["offset"] != float64(1) {
		t.Fatalf("next_args = %#v, want request cursor and offset 1", args)
	}
}

// TestSearchFilesGroupedCarriesPagination covers the group_by="repo_id"
// shape (#12746 review P2-1): it pages by offset, so it carries next_offset
// and pagination like every other file-search shape.
func TestSearchFilesGroupedCarriesPagination(t *testing.T) {
	t.Parallel()
	store := &unscopedSearchStore{groupPage: querycontract.FileSearchGroupPage{
		Groups: []querycontract.RepoContentMatchGroup{{RepoID: "r1"}, {RepoID: "r2"}}, More: true,
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, _ := postFileSearch(t, h, context.Background(), `{"query":"render","limit":2,"offset":4,"group_by":"repo_id"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	next, page := pageFields(t, rec.Body.Bytes())
	if next != float64(6) {
		t.Fatalf("next_offset = %#v, want 6", next)
	}
	if args, _ := page["next_args"].(map[string]any); args["offset"] != float64(6) {
		t.Fatalf("next_args = %#v, want offset 6", page["next_args"])
	}
}
