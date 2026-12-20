// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func TestAdminHandler_WorkItemsQuery(t *testing.T) {
	store := &stubAdminStore{
		workItems: []WorkItem{
			{
				WorkItemID: "wi-1",
				ScopeID:    "scope-1",
				Stage:      "projector",
				Status:     "failed",
			},
		},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/work-items/query", map[string]any{
		"statuses": []string{"failed"},
		"limit":    50,
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if int(got["count"].(float64)) != 1 {
		t.Errorf("count = %v, want 1", got["count"])
	}
	items := got["items"].([]any)
	first := items[0].(map[string]any)
	if first["work_item_id"] != "wi-1" {
		t.Errorf("work_item_id = %q, want %q", first["work_item_id"], "wi-1")
	}
}

// TestAdminHandler_WorkItemsQueryRendersPriorFailureAndOperatorNote pins #7385:
// an item that kept a prior failure and an operator note renders both keys, and
// an item without them renders neither. The prior failure's details are not a key.
func TestAdminHandler_WorkItemsQueryRendersPriorFailureAndOperatorNote(t *testing.T) {
	note := "triaged by hand"
	store := &stubAdminStore{workItems: []WorkItem{
		{
			WorkItemID: "wi-kept", ScopeID: "scope-1", Stage: "projector", Status: "dead_letter",
			OperatorNote: &note,
			PriorFailure: &PriorFailure{Status: "failed", FailureClass: "graph_write_timeout", FailureMessage: "timed out", UpdatedAt: "2026-06-09T09:00:00Z"},
		},
		{WorkItemID: "wi-plain", ScopeID: "scope-1", Stage: "projector", Status: "failed"},
	}}
	mux := newAdminMux(&Handler{Store: store})

	w := postJSON(mux, "/api/v0/admin/work-items/query", map[string]any{"limit": 50})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}
	items := decodeBody(t, w)["items"].([]any)
	kept, plain := items[0].(map[string]any), items[1].(map[string]any)
	prior, ok := kept["prior_failure"].(map[string]any)
	if !ok || prior["failure_class"] != "graph_write_timeout" || prior["status"] != "failed" || prior["updated_at"] != "2026-06-09T09:00:00Z" {
		t.Fatalf("prior_failure = %v, want the kept failure", kept["prior_failure"])
	}
	if _, leaked := prior["failure_details"]; leaked {
		t.Fatalf("prior_failure carries details text: %v", prior)
	}
	if kept["operator_note"] != note {
		t.Fatalf("operator_note = %v, want %q", kept["operator_note"], note)
	}
	for _, key := range []string{"prior_failure", "operator_note"} {
		if _, present := plain[key]; present {
			t.Fatalf("item without the field renders %q: %v", key, plain)
		}
	}
}

func TestAdminHandler_WorkItemsQuery_NoStore(t *testing.T) {
	h := &Handler{}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/work-items/query", map[string]any{})

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

func TestAdminHandler_DecisionsQuery(t *testing.T) {
	now := time.Now().UTC()
	store := &stubAdminStore{
		decisions: []DecisionRow{
			{
				DecisionID:   "dec-1",
				DecisionType: "project_workloads",
				RepositoryID: "repo-1",
				SourceRunID:  "run-1",
				WorkItemID:   "wi-1",
				Subject:      "workload-a",
				CreatedAt:    now,
			},
		},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/decisions/query", map[string]any{
		"repository_id": "repo-1",
		"source_run_id": "run-1",
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if int(got["count"].(float64)) != 1 {
		t.Errorf("count = %v, want 1", got["count"])
	}
}

func TestAdminHandler_DecisionsQuery_MissingFields(t *testing.T) {
	store := &stubAdminStore{}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/decisions/query", map[string]any{})

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestAdminHandler_DeadLetter(t *testing.T) {
	store := &stubAdminStore{
		deadLettered: []WorkItem{
			{WorkItemID: "wi-1", Status: "dead_letter"},
		},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/dead-letter", map[string]any{
		"work_item_ids": []string{"wi-1"},
		"failure_class": "manual_override",
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if int(got["count"].(float64)) != 1 {
		t.Errorf("count = %v, want 1", got["count"])
	}
}

func TestAdminHandler_DeadLetter_NoSelector(t *testing.T) {
	store := &stubAdminStore{}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/dead-letter", map[string]any{})

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestAdminHandler_Skip(t *testing.T) {
	store := &stubAdminStore{
		skipped: []WorkItem{
			{WorkItemID: "wi-1", Status: "dead_letter"},
		},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/skip", map[string]any{
		"repository_id": "repo-1",
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if int(got["count"].(float64)) != 1 {
		t.Errorf("count = %v, want 1", got["count"])
	}
}

func TestAdminHandler_Skip_EmptyRepoID(t *testing.T) {
	store := &stubAdminStore{}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/skip", map[string]any{
		"repository_id": "",
	})

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

// TestAdminHandler_Skip_AmbiguousSelector pins the joint scope-selector
// contract (#7732): a selector matching more than one scope fails closed
// with 409 and names the matched scopes, instead of dead-lettering rows
// across every matched scope.
func TestAdminHandler_Skip_AmbiguousSelector(t *testing.T) {
	audit := &testutil.FakeGovernanceAuditAppender{}
	store := &stubAdminStore{
		skipErr: ScopeSelectorAmbiguousError{Selector: "repo-x", ScopeIDs: []string{"scope-a", "scope-b"}},
	}
	h := &Handler{Store: store, Audit: audit}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/skip", map[string]any{
		"repository_id": "repo-x",
	})

	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusConflict, w.Body.String())
	}
	for _, want := range []string{"scope-a", "scope-b"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("409 body names %q: %s", want, w.Body.String())
		}
	}
	if len(audit.Events) != 1 || audit.Events[0].ReasonCode != "skip_refused_ambiguous_scope" {
		t.Fatalf("want skip_refused_ambiguous_scope denied audit, got %+v", audit.Events)
	}
	assertAuditValid(t, audit.Events)
}

func TestAdminHandler_Replay(t *testing.T) {
	store := &stubAdminStore{
		replayed: []WorkItem{
			{WorkItemID: "wi-1", Status: "pending"},
		},
		claim: ReplayIdempotencyClaim{Claimed: true},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/replay", map[string]any{
		"failure_class":   "transient_error",
		"reason":          "reducer flake cleared after backend restart",
		"idempotency_key": "replay-key-1",
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if got["status"] != "replayed" {
		t.Errorf("status = %q, want %q", got["status"], "replayed")
	}
	if got["duplicate"] != false {
		t.Errorf("duplicate = %v, want false", got["duplicate"])
	}
	if !store.completed || store.completedKey != "replay-key-1" {
		t.Errorf("expected idempotency completion recorded for replay-key-1, got completed=%v key=%q", store.completed, store.completedKey)
	}
}

func TestAdminHandler_Replay_NoSelector(t *testing.T) {
	store := &stubAdminStore{}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/replay", map[string]any{})

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestAdminHandler_Backfill(t *testing.T) {
	now := time.Now().UTC()
	store := &stubAdminStore{
		backfillRow: &BackfillRequest{
			BackfillRequestID: "bf-1",
			ScopeID:           strPtr("scope-1"),
			OperatorNote:      strPtr("test backfill"),
			CreatedAt:         now,
		},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/backfill", map[string]any{
		"scope_id": "scope-1",
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if got["status"] != "accepted" {
		t.Errorf("status = %q, want %q", got["status"], "accepted")
	}
}

func TestAdminHandler_Backfill_NoSelector(t *testing.T) {
	store := &stubAdminStore{}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/backfill", map[string]any{})

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestAdminHandler_ReplayEventsQuery(t *testing.T) {
	now := time.Now().UTC()
	store := &stubAdminStore{
		replayEvents: []ReplayEvent{
			{
				ReplayEventID: "re-1",
				WorkItemID:    "wi-1",
				ScopeID:       "scope-1",
				GenerationID:  "gen-1",
				CreatedAt:     now,
			},
		},
	}
	h := &Handler{Store: store}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/replay-events/query", map[string]any{
		"limit": 50,
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if int(got["count"].(float64)) != 1 {
		t.Errorf("count = %v, want 1", got["count"])
	}
}

func TestAdminHandler_ReplayEventsQuery_NoStore(t *testing.T) {
	h := &Handler{}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/replay-events/query", map[string]any{})

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

type atomicBackfillStore struct {
	*stubAdminStore
	failScopes map[string]error
	claims     map[string]ReplayIdempotencyClaim
	inserts    int
}

func (s *atomicBackfillStore) RequestBackfillKeyed(
	_ context.Context,
	key, fingerprint string,
	_ time.Time,
	input BackfillInput,
) (ReplayIdempotencyClaim, *BackfillRequest, error) {
	if s.claims == nil {
		s.claims = map[string]ReplayIdempotencyClaim{}
	}
	if prior, ok := s.claims[key]; ok {
		return prior, nil, nil
	}
	if err, bad := s.failScopes[input.ScopeID]; bad {
		return ReplayIdempotencyClaim{Claimed: true}, nil, err
	}
	if err, bad := s.failScopes[input.GenerationID]; bad {
		return ReplayIdempotencyClaim{Claimed: true}, nil, err
	}
	s.inserts++
	scope := input.ScopeID
	row := &BackfillRequest{BackfillRequestID: "bf-1", ScopeID: &scope, CreatedAt: keylessFixtureTime}
	s.claims[key] = ReplayIdempotencyClaim{Status: ReplayRequestStatusInProgress, Fingerprint: fingerprint}
	return ReplayIdempotencyClaim{Claimed: true}, row, nil
}

func (s *atomicBackfillStore) CompleteReplayIdempotency(_ context.Context, key string, _ time.Time, count int, ids []string, _ time.Time) error {
	row := s.claims[key]
	row.Status = ReplayRequestStatusCompleted
	row.ReplayedCount = count
	row.WorkItemIDs = append([]string(nil), ids...)
	s.claims[key] = row
	return nil
}

func TestAdminHandler_Backfill_UnknownScopeAndGeneration(t *testing.T) {
	cases := []struct {
		name       string
		body       map[string]any
		err        error
		wantReason string
	}{
		{
			name:       "unknown scope_id",
			body:       map[string]any{"scope_id": "missing-scope"},
			err:        ErrScopeSelectorNotFound,
			wantReason: "backfill_refused_unknown_scope",
		},
		{
			name:       "unknown generation_id",
			body:       map[string]any{"generation_id": "missing-gen"},
			err:        ErrBackfillGenerationNotFound,
			wantReason: "backfill_refused_unknown_generation",
		},
	}
	for _, tc := range cases {
		t.Run("keyless/"+tc.name, func(t *testing.T) {
			auditLog := &recordingAudit{}
			h := &Handler{
				Store: &stubAdminStore{backfillErr: tc.err},
				Audit: auditLog,
			}
			mux := newAdminMux(h)

			w := postJSON(mux, "/api/v0/admin/backfill", tc.body)
			if w.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body = %s", w.Code, w.Body.String())
			}
			assertReasons(t, auditLog, tc.wantReason)
		})
	}
}

func TestAdminHandler_Backfill_KeyedUnknownScopeDoesNotStrandKey(t *testing.T) {
	store := &atomicBackfillStore{
		stubAdminStore: &stubAdminStore{},
		failScopes: map[string]error{
			"missing-scope": ErrScopeSelectorNotFound,
			"missing-gen":   ErrBackfillGenerationNotFound,
		},
	}
	auditLog := &recordingAudit{}
	h := &Handler{Store: store, Audit: auditLog}

	first := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"missing-scope"}`, "bf-key-1")
	if first.Code != http.StatusNotFound {
		t.Fatalf("unknown scope status = %d, want 404: %s", first.Code, first.Body.String())
	}
	if len(store.claims) != 0 {
		t.Fatalf("ledger claims = %+v, want zero stranded rows after 404", store.claims)
	}

	genMiss := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"generation_id":"missing-gen"}`, "bf-key-1")
	if genMiss.Code != http.StatusNotFound {
		t.Fatalf("unknown generation status = %d, want 404: %s", genMiss.Code, genMiss.Body.String())
	}
	if len(store.claims) != 0 {
		t.Fatalf("ledger claims after generation miss = %+v, want zero", store.claims)
	}

	retry := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"valid-scope"}`, "bf-key-1")
	if retry.Code != http.StatusOK {
		t.Fatalf("retry with valid scope status = %d, want 200: %s", retry.Code, retry.Body.String())
	}
	if store.inserts != 1 || store.claims["bf-key-1"].Status != ReplayRequestStatusCompleted {
		t.Fatalf("inserts = %d, claim = %+v; want 1 insert and completed claim", store.inserts, store.claims["bf-key-1"])
	}
	assertReasons(t, auditLog, "backfill_refused_unknown_scope", "backfill_refused_unknown_generation", "backfill_accepted")
}
