// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestServeWorkItemsQueryBoundsAndPagination(t *testing.T) {
	t.Parallel()

	for _, body := range []string{`{"limit":-1}`, `{"limit":501}`, `{"offset":-1}`} {
		rec := serveWorkItems(t, body, &fakeWorkItemStore{}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: want 400, got %d (%s)", body, rec.Code, rec.Body.String())
		}
	}

	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	store := &fakeWorkItemStore{items: []WorkItem{
		{WorkItemID: "w1", CreatedAt: now, UpdatedAt: now},
		{WorkItemID: "w2", CreatedAt: now, UpdatedAt: now},
		{WorkItemID: "w3", CreatedAt: now, UpdatedAt: now},
	}}
	rec := serveWorkItems(t, `{"limit":2,"offset":4}`, store, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("paginated query: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if store.got.Limit != 3 {
		t.Fatalf("store limit probe = %d, want 3", store.got.Limit)
	}
	if store.got.Offset != 4 {
		t.Fatalf("store offset = %d, want 4", store.got.Offset)
	}
	body := decodeWorkItems(t, rec)
	if body["count"] != float64(2) || body["truncated"] != true || body["next_offset"] != float64(6) {
		t.Fatalf("unexpected pagination fields: %v", body)
	}
	pg, ok := body["pagination"].(map[string]any)
	if !ok || pg["mode"] != "offset" || pg["has_more"] != true || pg["returned"] != float64(2) || pg["limit"] != float64(2) {
		t.Fatalf("unexpected pagination metadata: %v", body["pagination"])
	}
	if pg["total_count"] != float64(7) || pg["total_count_accuracy"] != "lower_bound" {
		t.Fatalf("pagination total_count = %v (%v), want 7 (lower_bound)", pg["total_count"], pg["total_count_accuracy"])
	}
	nextArgs, _ := pg["next_args"].(map[string]any)
	if nextArgs["offset"] != float64(6) {
		t.Fatalf("pagination.next_args = %v, want offset 6", nextArgs)
	}
}

func TestServeDecisionsQueryBoundsEvidenceAndPagination(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`{"repository_id":"r1","source_run_id":"run1","limit":-1}`,
		`{"repository_id":"r1","source_run_id":"run1","limit":501}`,
		`{"repository_id":"r1","source_run_id":"run1","offset":-1}`,
	} {
		rec := serveDecisions(t, body, &fakeDecisionStore{}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: want 400, got %d (%s)", body, rec.Code, rec.Body.String())
		}
	}

	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	ev := make([]EvidenceRow, 55)
	for i := range ev {
		ev[i] = EvidenceRow{EvidenceID: fmt.Sprintf("ev-%02d", i), DecisionID: "d1", CreatedAt: now}
	}
	store := &fakeDecisionStore{
		decisions: []DecisionRow{
			{DecisionID: "d1", RepositoryID: "r1", SourceRunID: "run1", CreatedAt: now},
			{DecisionID: "d2", RepositoryID: "r1", SourceRunID: "run1", CreatedAt: now},
		},
		evidence: map[string][]EvidenceRow{"d1": ev},
	}
	rec := serveDecisions(t, `{"repository_id":"r1","source_run_id":"run1","include_evidence":true,"limit":1,"offset":2}`, store, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("paginated decisions: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if store.got.Limit != 2 || store.got.Offset != 2 {
		t.Fatalf("store filter = %+v, want limit=2 offset=2", store.got)
	}
	body := decodeJSONBody(t, rec)
	if body["count"] != float64(1) || body["truncated"] != true || body["next_offset"] != float64(3) {
		t.Fatalf("unexpected pagination fields: %v", body)
	}
	decs, _ := body["decisions"].([]any)
	first, _ := decs[0].(map[string]any)
	gotEv, _ := first["evidence"].([]any)
	if len(gotEv) != 50 {
		t.Fatalf("decision evidence len = %d, want capped at 50", len(gotEv))
	}
	if first["evidence_truncated"] != true {
		t.Fatalf("decision evidence_truncated = %v, want true", first["evidence_truncated"])
	}
	if _, ok := body["pagination"].(map[string]any); !ok {
		t.Fatalf("missing pagination metadata: %v", body)
	}
}

func TestServeReplayEventsQueryBoundsAndPagination(t *testing.T) {
	t.Parallel()

	for _, body := range []string{`{"limit":-1}`, `{"limit":501}`, `{"offset":-1}`} {
		rec := serveReplayEvents(t, body, &fakeReplayEventStore{}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: want 400, got %d (%s)", body, rec.Code, rec.Body.String())
		}
	}

	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	store := &fakeReplayEventStore{items: []ReplayEvent{
		{ReplayEventID: "re-1", CreatedAt: now},
		{ReplayEventID: "re-2", CreatedAt: now},
	}}
	rec := serveReplayEvents(t, `{"limit":1,"offset":1}`, store, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if store.got.Limit != 2 || store.got.Offset != 1 {
		t.Fatalf("store filter = %+v, want limit=2 offset=1", store.got)
	}
	body := decodeJSONBody(t, rec)
	if body["count"] != float64(1) || body["truncated"] != true || body["next_offset"] != float64(2) {
		t.Fatalf("unexpected replay pagination: %v", body)
	}
	if _, ok := body["pagination"].(map[string]any); !ok {
		t.Fatalf("missing pagination metadata: %v", body)
	}
}

func TestServeReindexProgressPagination(t *testing.T) {
	t.Parallel()

	store := &fakeMaintenanceStore{
		watermark: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		states: map[string]FullReconcileState{
			"s1": {HasProjectedFull: true, LastStoredFullAt: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)},
			"s2": {HasProjectedFull: true, LastStoredFullAt: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)},
			"s3": {HasProjectedFull: true, LastStoredFullAt: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)},
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/reindex/progress?scope_id=s1&scope_id=s2&scope_id=s3&limit=2&offset=1", nil)
	rec := httptest.NewRecorder()
	ServeReindexProgress(rec, req, store, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"pagination"`) {
		t.Fatalf("missing pagination metadata: %s", rec.Body.String())
	}
}
