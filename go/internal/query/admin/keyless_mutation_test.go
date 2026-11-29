// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// keylessFixtureTime is the fixed clock every keyless characterization row
// carries, so the pinned bodies are byte-stable.
var keylessFixtureTime = time.Date(2026, 11, 29, 10, 11, 12, 345678000, time.UTC)

// keylessWorkItem is the one work item the keyless dead-letter and skip
// characterizations return.
func keylessWorkItem() WorkItem {
	return WorkItem{
		WorkItemID: "wi-1", ScopeID: "scope-a", GenerationID: "gen-1", Stage: "reducer",
		Domain: "workload_identity", Status: "dead_letter", AttemptCount: 3,
		CreatedAt: keylessFixtureTime, UpdatedAt: keylessFixtureTime,
	}
}

// keylessCase is one D7 mutation sent without an Idempotency-Key header.
type keylessCase struct {
	name, path, body string
	store            *stubAdminStore
	handler          func(s *stubAdminStore) *Handler
	wantStatus       int
	wantBody         string
}

func keylessCases() []keylessCase {
	scope := "scope-a"
	return []keylessCase{
		{
			name: "dead-letter", path: "/api/v0/admin/dead-letter", body: `{"scope_id":" scope-a ","operator_note":" note "}`,
			store:      &stubAdminStore{deadLettered: []WorkItem{keylessWorkItem()}},
			handler:    func(s *stubAdminStore) *Handler { return &Handler{Store: s} },
			wantStatus: http.StatusOK,
			wantBody:   `{"count":1,"items":[{"attempt_count":3,"created_at":"2026-11-29T10:11:12Z","domain":"workload_identity","generation_id":"gen-1","scope_id":"scope-a","stage":"reducer","status":"dead_letter","updated_at":"2026-11-29T10:11:12Z","work_item_id":"wi-1"}]}` + "\n",
		},
		{
			name: "skip", path: "/api/v0/admin/skip", body: `{"repository_id":"repo-a","operator_note":"n"}`,
			store:      &stubAdminStore{skipped: []WorkItem{keylessWorkItem()}},
			handler:    func(s *stubAdminStore) *Handler { return &Handler{Store: s} },
			wantStatus: http.StatusOK,
			wantBody:   `{"count":1,"items":[{"attempt_count":3,"created_at":"2026-11-29T10:11:12Z","domain":"workload_identity","generation_id":"gen-1","scope_id":"scope-a","stage":"reducer","status":"dead_letter","updated_at":"2026-11-29T10:11:12Z","work_item_id":"wi-1"}]}` + "\n",
		},
		{
			name: "backfill", path: "/api/v0/admin/backfill", body: `{"scope_id":"scope-a"}`,
			store:      &stubAdminStore{backfillRow: &BackfillRequest{BackfillRequestID: "backfill-1", ScopeID: &scope, CreatedAt: keylessFixtureTime}},
			handler:    func(s *stubAdminStore) *Handler { return &Handler{Store: s} },
			wantStatus: http.StatusOK,
			wantBody:   `{"backfill_request":{"backfill_request_id":"backfill-1","created_at":"2026-11-29T10:11:12Z","scope_id":"scope-a"},"status":"accepted"}` + "\n",
		},
		{
			name: "workspace reindex", path: "/api/v0/admin/reindex", body: `{"ingester":"repository"}`,
			store: &stubAdminStore{},
			handler: func(s *stubAdminStore) *Handler {
				return &Handler{Store: s, Reindexer: &stubReindexRequester{requestedAt: keylessFixtureTime}}
			},
			wantStatus: http.StatusAccepted,
			wantBody:   `{"detail":"` + reindexAcceptedDetail + `","force":true,"ingester":"repository","requested_at":"2026-11-29T10:11:12.345678Z","scope":"workspace","status":"accepted"}` + "\n",
		},
		{
			name: "repository reindex", path: "/api/v0/admin/reindex", body: `{"scope":"repository","repositories":["payments","orders"]}`,
			store: &stubAdminStore{},
			handler: func(s *stubAdminStore) *Handler {
				return &Handler{
					Store: s, Repositories: repositoryCatalogFixture(),
					RepositoryReindexer: &stubRepositoryReindexer{requestedAt: keylessFixtureTime},
				}
			},
			wantStatus: http.StatusAccepted,
			wantBody: `{"detail":"` + repositoryReindexAcceptedDetail + `","force":true,"ingester":"repository","repositories":[` +
				`{"repository_id":"repository:r_orders","requested_at":"2026-11-29T10:11:12.345678Z","scope_id":"git-repository-scope:repository:r_orders"},` +
				`{"repository_id":"repository:r_payments","requested_at":"2026-11-29T10:11:12.345678Z","scope_id":"git-repository-scope:repository:r_payments"}],` +
				`"scope":"repository","status":"accepted"}` + "\n",
		},
	}
}

// TestKeylessD7MutationsAnswerTodaysBytes pins the exact status and body of
// backfill, dead-letter, skip, and both reindex scopes sent without an
// Idempotency-Key header (#11759): the optional key must leave the keyless
// wire answer byte-for-byte unchanged and must never touch the
// admin_replay_requests ledger or the pre-claim scope resolver.
func TestKeylessD7MutationsAnswerTodaysBytes(t *testing.T) {
	t.Parallel()
	for _, tc := range keylessCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			tc.handler(tc.store).Mount(mux)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := rec.Body.String(); got != tc.wantBody {
				t.Fatalf("body =\n%s\nwant\n%s", got, tc.wantBody)
			}
			if tc.store.claimCalls != 0 || tc.store.completed || tc.store.resolveCalls != 0 {
				t.Fatalf("keyless request touched the ledger or resolver: claims=%d completed=%v resolves=%d",
					tc.store.claimCalls, tc.store.completed, tc.store.resolveCalls)
			}
		})
	}
}
