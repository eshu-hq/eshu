// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestAdminQueryRoutesBoundsAndPagination(t *testing.T) {
	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	ev := make([]EvidenceRow, 55)
	for i := range ev {
		ev[i] = EvidenceRow{EvidenceID: fmt.Sprintf("ev-%02d", i), DecisionID: "dec-1", CreatedAt: now}
	}
	store := &stubAdminStore{
		decisions: []DecisionRow{
			{DecisionID: "dec-1", RepositoryID: "repo-1", SourceRunID: "run-1", CreatedAt: now},
			{DecisionID: "dec-2", RepositoryID: "repo-1", SourceRunID: "run-1", CreatedAt: now},
		},
		evidence: ev,
		replayEvents: []ReplayEvent{
			{ReplayEventID: "re-1", WorkItemID: "wi-1", ScopeID: "s1", GenerationID: "g1", CreatedAt: now},
			{ReplayEventID: "re-2", WorkItemID: "wi-2", ScopeID: "s1", GenerationID: "g1", CreatedAt: now},
		},
	}
	mux := newAdminMux(&Handler{Store: store})

	// Negative / >500 limit and negative offset must 400.
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v0/admin/decisions/query", map[string]any{"repository_id": "repo-1", "source_run_id": "run-1", "limit": -1}},
		{"/api/v0/admin/decisions/query", map[string]any{"repository_id": "repo-1", "source_run_id": "run-1", "limit": 501}},
		{"/api/v0/admin/decisions/query", map[string]any{"repository_id": "repo-1", "source_run_id": "run-1", "offset": -1}},
		{"/api/v0/admin/replay-events/query", map[string]any{"limit": -1}},
		{"/api/v0/admin/replay-events/query", map[string]any{"limit": 501}},
		{"/api/v0/admin/replay-events/query", map[string]any{"offset": -1}},
		{"/api/v0/admin/work-items/query", map[string]any{"limit": 501}},
		{"/api/v0/admin/dead-letters/query", map[string]any{"limit": 10, "timeout_ms": 1000, "offset": -1}},
		{"/api/v0/admin/input-invalid-facts/query", map[string]any{"scope_id": "s1", "generation_id": "g1", "limit": 10, "timeout_ms": 1000, "offset": -1}},
	} {
		w := postJSON(mux, tc.path, tc.body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s %v: status = %d, want 400; body=%s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}

	// Decisions pagination + bounded nested evidence cap (50) with evidence_truncated.
	w := postJSON(mux, "/api/v0/admin/decisions/query", map[string]any{
		"repository_id":    "repo-1",
		"source_run_id":    "run-1",
		"include_evidence": true,
		"limit":            1,
		"offset":           2,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("decisions status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	got := decodeBody(t, w)
	if got["truncated"] != true || got["next_offset"] != float64(3) || got["evidence_truncated"] != true {
		t.Fatalf("decisions pagination = %v", got)
	}
	decs := got["decisions"].([]any)
	first := decs[0].(map[string]any)
	if len(first["evidence"].([]any)) != 50 || first["evidence_truncated"] != true {
		t.Fatalf("decision nested evidence not capped at 50: %v", first)
	}

	// Replay events pagination.
	w = postJSON(mux, "/api/v0/admin/replay-events/query", map[string]any{"limit": 1, "offset": 3})
	if w.Code != http.StatusOK {
		t.Fatalf("replay-events status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	got = decodeBody(t, w)
	if got["truncated"] != true || got["next_offset"] != float64(4) {
		t.Fatalf("replay-events pagination = %v", got)
	}
	pg, ok := got["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("replay-events missing pagination metadata: %v", got)
	}
	if pg["total_count"] != float64(5) || pg["total_count_accuracy"] != "lower_bound" {
		t.Fatalf("replay-events pagination total_count = %v (%v), want 5 (lower_bound)", pg["total_count"], pg["total_count_accuracy"])
	}
	nextArgs, _ := pg["next_args"].(map[string]any)
	if nextArgs["offset"] != float64(4) {
		t.Fatalf("replay-events pagination.next_args = %v, want offset 4", nextArgs)
	}
}

func TestReindexProgressLimitOffset(t *testing.T) {
	reader := &stubReindexProgressReader{
		fleetRequestedAt: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		states: map[string]scope.FullReconcileState{
			"s1": {HasProjectedFull: true, LastStoredFullAt: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)},
			"s2": {HasProjectedFull: true, LastStoredFullAt: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)},
			"s3": {HasProjectedFull: true, LastStoredFullAt: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)},
		},
	}
	mux := newAdminMux(&Handler{ReindexProgress: reader})
	req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/reindex/progress?scope_id=s1&limit=0", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 status = %d, want 400", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v0/admin/reindex/progress?scope_id=s1&scope_id=s2&scope_id=s3&limit=2&offset=1", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("paginated status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	got := decodeBody(t, rec)
	scopes := got["scopes"].([]any)
	if len(scopes) != 2 || got["next_offset"] != nil {
		t.Fatalf("unexpected page: %v", got)
	}
	pg, ok := got["pagination"].(map[string]any)
	if !ok || pg["total_count"] != float64(3) || pg["returned"] != float64(2) || pg["has_more"] != false {
		t.Fatalf("unexpected pagination: %v", got["pagination"])
	}
}
