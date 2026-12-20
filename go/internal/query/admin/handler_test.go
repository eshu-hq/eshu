// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
)

// --- stub implementations ---

type stubRecoveryHandler struct {
	refinalizeResult recovery.RefinalizeResult
	refinalizeErr    error
	refinalizeFilter recovery.RefinalizeFilter
	replayResult     recovery.ReplayResult
	replayErr        error
}

type stubReindexRequester struct {
	ingesters   []string
	requestedAt time.Time
	err         error
}

func (s *stubRecoveryHandler) Refinalize(_ context.Context, filter recovery.RefinalizeFilter) (recovery.RefinalizeResult, error) {
	s.refinalizeFilter = filter
	return s.refinalizeResult, s.refinalizeErr
}

func (s *stubRecoveryHandler) ReplayFailed(_ context.Context, _ recovery.ReplayFilter) (recovery.ReplayResult, error) {
	return s.replayResult, s.replayErr
}

func (s *stubReindexRequester) RequestReindex(_ context.Context, ingester string) (time.Time, error) {
	s.ingesters = append(s.ingesters, ingester)
	return s.requestedAt, s.err
}

type stubAdminStore struct {
	workItems               []WorkItem
	workItemsErr            error
	deadLetterRows          []DeadLetterWorkItem
	deadLetterFilter        DeadLetterListFilter
	deadLetterCalls         int
	deadLettered            []WorkItem
	deadLetterErr           error
	skipped                 []WorkItem
	skipErr                 error
	retiredUnclaimed        []RetiredUnclaimedItem
	retireUnclaimedErr      error
	retireUnclaimedKind     string
	retireUnclaimedInstance string
	replayed                []WorkItem
	replayErr               error
	replayFilter            ReplayWorkItemFilter
	unsafeTargets           []UnsafeReplayTarget
	unsafeTargetsErr        error
	unsafeFilter            UnsafeReplayTargetFilter
	unsafeCalls             int

	supersededTargets []SupersededReplayTarget
	supersededErr     error
	supersededFilter  UnsafeReplayTargetFilter
	supersededCalls   int
	claim             ReplayIdempotencyClaim
	claimErr          error
	claimKey          string
	claimExpiry       time.Duration
	claimCalls        int
	completeErr       error
	completedKey      string
	completedClaimAt  time.Time
	completed         bool
	backfillRow       *BackfillRequest
	backfillErr       error
	replayEvents      []ReplayEvent
	replayEvtErr      error
	decisions         []DecisionRow
	decisionsErr      error
	evidence          []EvidenceRow
	evidenceErr       error

	inputInvalidFactRows   []InputInvalidFact
	inputInvalidFactFilter InputInvalidFactListFilter
	inputInvalidFactCalls  int
	inputInvalidFactErr    error

	changedSincePoisonedLinkRows   []ChangedSincePoisonedLink
	changedSincePoisonedLinkFilter ChangedSincePoisonedLinkFilter
	changedSincePoisonedLinkCalls  int
	changedSincePoisonedLinkErr    error

	reopened     ReopenResult
	reopenErr    error
	reopenFilter ReopenFilter
	reopenCalls  int
	resolveScope string
	resolveGen   string
	resolveErr   error
	resolveCalls int
}

func (s *stubAdminStore) ListWorkItems(_ context.Context, _ WorkItemFilter) ([]WorkItem, error) {
	return s.workItems, s.workItemsErr
}

func (s *stubAdminStore) ListDeadLetterWorkItems(
	_ context.Context,
	f DeadLetterListFilter,
) ([]DeadLetterWorkItem, error) {
	s.deadLetterCalls++
	s.deadLetterFilter = f
	return s.deadLetterRows, s.deadLetterErr
}

func (s *stubAdminStore) DeadLetterWorkItems(_ context.Context, _ DeadLetterFilter) ([]WorkItem, error) {
	return s.deadLettered, s.deadLetterErr
}

func (s *stubAdminStore) SkipRepositoryWorkItems(_ context.Context, _ string, _ string) ([]WorkItem, error) {
	return s.skipped, s.skipErr
}

func (s *stubAdminStore) RetireUnclaimedWorkflowItems(_ context.Context, kind, instanceID, _ string) ([]RetiredUnclaimedItem, error) {
	s.retireUnclaimedKind = kind
	s.retireUnclaimedInstance = instanceID
	return s.retiredUnclaimed, s.retireUnclaimedErr
}

func (s *stubAdminStore) ReplayFailedWorkItems(_ context.Context, f ReplayWorkItemFilter) ([]WorkItem, error) {
	s.replayFilter = f
	return s.replayed, s.replayErr
}

func (s *stubAdminStore) UnsafeReplayTargets(_ context.Context, f UnsafeReplayTargetFilter) ([]UnsafeReplayTarget, error) {
	s.unsafeCalls++
	s.unsafeFilter = f
	return s.unsafeTargets, s.unsafeTargetsErr
}

func (s *stubAdminStore) SupersededReplayTargets(_ context.Context, f UnsafeReplayTargetFilter) ([]SupersededReplayTarget, error) {
	s.supersededCalls++
	s.supersededFilter = f
	return s.supersededTargets, s.supersededErr
}

func (s *stubAdminStore) ReopenCompletedWork(_ context.Context, f ReopenFilter) (ReopenResult, error) {
	s.reopenCalls++
	s.reopenFilter = f
	return s.reopened, s.reopenErr
}

func (s *stubAdminStore) ResolveReopenTarget(_ context.Context, _ string) (string, string, error) {
	s.resolveCalls++
	return s.resolveScope, s.resolveGen, s.resolveErr
}

func (s *stubAdminStore) ClaimReplayIdempotency(_ context.Context, key, _ string, _ time.Time, expiry time.Duration) (ReplayIdempotencyClaim, error) {
	s.claimCalls++
	s.claimKey = key
	s.claimExpiry = expiry
	return s.claim, s.claimErr
}

func (s *stubAdminStore) CompleteReplayIdempotency(_ context.Context, key string, claimedAt time.Time, _ int, _ []string, _ time.Time) error {
	s.completed = true
	s.completedKey = key
	s.completedClaimAt = claimedAt
	return s.completeErr
}

func (s *stubAdminStore) RequestBackfill(_ context.Context, _ BackfillInput) (*BackfillRequest, error) {
	return s.backfillRow, s.backfillErr
}

func (s *stubAdminStore) ListReplayEvents(_ context.Context, _ ReplayEventFilter) ([]ReplayEvent, error) {
	return s.replayEvents, s.replayEvtErr
}

func (s *stubAdminStore) ListDecisions(_ context.Context, _ DecisionQueryFilter) ([]DecisionRow, error) {
	return s.decisions, s.decisionsErr
}

func (s *stubAdminStore) ListEvidence(_ context.Context, _ string) ([]EvidenceRow, error) {
	return s.evidence, s.evidenceErr
}

func (s *stubAdminStore) ListReducerInputInvalidFacts(
	_ context.Context,
	f InputInvalidFactListFilter,
) ([]InputInvalidFact, error) {
	s.inputInvalidFactCalls++
	s.inputInvalidFactFilter = f
	return s.inputInvalidFactRows, s.inputInvalidFactErr
}

func (s *stubAdminStore) ListChangedSincePoisonedLinks(
	_ context.Context,
	f ChangedSincePoisonedLinkFilter,
) ([]ChangedSincePoisonedLink, error) {
	s.changedSincePoisonedLinkCalls++
	s.changedSincePoisonedLinkFilter = f
	return s.changedSincePoisonedLinkRows, s.changedSincePoisonedLinkErr
}

// --- helpers ---

func newAdminMux(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	h.Mount(mux)
	return mux
}

func postJSON(mux *http.ServeMux, path string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func getJSON(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode body: %v\nbody: %s", err, w.Body.String())
	}
	return got
}

// strPtr returns a pointer to s for use in test fixtures.
func strPtr(s string) *string {
	return &s
}

// Ensure sql.DB is referenced so the import is valid in future test
// extensions that require database integration.
var _ *sql.DB

// --- core admin endpoint tests ---

func TestAdminHandler_Refinalize(t *testing.T) {
	stub := &stubRecoveryHandler{
		refinalizeResult: recovery.RefinalizeResult{
			Enqueued:                          2,
			ScopeIDs:                          []string{"scope-1", "scope-2"},
			GenerationsRetired:                3,
			SharedProjectionAcceptanceCleared: 4,
		},
	}
	h := &Handler{Recovery: stub}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/refinalize", map[string]any{
		"scope_ids": []string{"scope-1", "scope-2"},
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got := decodeBody(t, w)
	if int(got["enqueued"].(float64)) != 2 {
		t.Errorf("enqueued = %v, want 2", got["enqueued"])
	}
	if int(got["generations_retired"].(float64)) != 3 {
		t.Errorf("generations_retired = %v, want 3", got["generations_retired"])
	}
	if int(got["shared_projection_acceptance_cleared"].(float64)) != 4 {
		t.Errorf("shared_projection_acceptance_cleared = %v, want 4", got["shared_projection_acceptance_cleared"])
	}
}

func TestAdminHandler_RefinalizeClaimFenceBusyReturnsConflict(t *testing.T) {
	h := &Handler{Recovery: &stubRecoveryHandler{refinalizeErr: recovery.ErrRefinalizeClaimFenceBusy}}
	w := postJSON(newAdminMux(h), "/api/v0/admin/refinalize", map[string]any{"scope_ids": []string{"scope-1"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusConflict, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "blocked/claim_fence_busy") {
		t.Fatalf("body = %s, want blocked/claim_fence_busy", w.Body.String())
	}
}

func TestAdminHandler_Refinalize_MissingBody(t *testing.T) {
	stub := &stubRecoveryHandler{}
	h := &Handler{Recovery: stub}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/refinalize", map[string]any{})

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestAdminHandler_RefinalizeStatusRouteRemovedFromPublicMount(t *testing.T) {
	h := &Handler{Recovery: &stubRecoveryHandler{}}
	mux := newAdminMux(h)

	w := getJSON(mux, "/api/v0/admin/refinalize/status")

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestAdminHandler_TuningReport(t *testing.T) {
	h := &Handler{}
	mux := newAdminMux(h)

	w := getJSON(mux, "/api/v0/admin/shared-projection/tuning-report")

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	got := decodeBody(t, w)
	if got["status"] != "not_applicable" {
		t.Errorf("status = %q, want %q", got["status"], "not_applicable")
	}
}

func TestAdminHandler_Reindex(t *testing.T) {
	requester := &stubReindexRequester{}
	h := &Handler{Reindexer: requester}
	mux := newAdminMux(h)

	w := postJSON(mux, "/api/v0/admin/reindex", map[string]any{
		"ingester": "repository",
		"scope":    "workspace",
		"force":    true,
	})

	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusAccepted, w.Body.String())
	}

	got := decodeBody(t, w)
	if got["status"] != "accepted" {
		t.Errorf("status = %q, want %q", got["status"], "accepted")
	}
	if got, want := len(requester.ingesters), 1; got != want {
		t.Fatalf("RequestReindex call count = %d, want %d", got, want)
	}
	if got, want := requester.ingesters[0], "repository"; got != want {
		t.Fatalf("RequestReindex ingester = %q, want %q", got, want)
	}
}

func TestAdminHandler_Mount_RegistersAllRoutes(t *testing.T) {
	stub := &stubRecoveryHandler{}
	store := &stubAdminStore{}
	h := &Handler{Recovery: stub, Store: store}
	mux := newAdminMux(h)

	routes := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v0/admin/refinalize"},
		{http.MethodGet, "/api/v0/admin/shared-projection/tuning-report"},
		{http.MethodPost, "/api/v0/admin/reindex"},
		{http.MethodGet, "/api/v0/admin/reindex/progress"},
		{http.MethodPost, "/api/v0/admin/work-items/query"},
		{http.MethodPost, "/api/v0/admin/decisions/query"},
		{http.MethodPost, "/api/v0/admin/dead-letters/query"},
		{http.MethodPost, "/api/v0/admin/dead-letter"},
		{http.MethodPost, "/api/v0/admin/skip"},
		{http.MethodPost, "/api/v0/admin/replay"},
		{http.MethodPost, "/api/v0/admin/backfill"},
		{http.MethodPost, "/api/v0/admin/replay-events/query"},
		{http.MethodGet, "/api/v0/admin/delta-union/completeness"},
	}

	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			var body *bytes.Buffer
			if rt.method == http.MethodPost {
				body = bytes.NewBufferString("{}")
			} else {
				body = &bytes.Buffer{}
			}
			req := httptest.NewRequest(rt.method, rt.path, body)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			// Any route should not return 404/405 -- it is registered
			if w.Code == http.StatusNotFound || w.Code == http.StatusMethodNotAllowed {
				t.Errorf("route %s %s returned %d, expected it to be registered", rt.method, rt.path, w.Code)
			}
		})
	}
}
