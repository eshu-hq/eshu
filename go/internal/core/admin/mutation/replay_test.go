// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const (
	replayRoute       = "/api/v0/admin/replay"
	replayLedgerTable = "admin_replay_requests"
	payloadField      = "payload"
)

func TestMountReplayRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountReplay(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountReplay(nil, ...) returned nil error")
	}
}

func TestMountReplayGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountReplay, replayRoute,
		`{"scope_id":"s","reason":"r","idempotency_key":"k"}`, nilStoreDetail)
}

// The 503 details core answers a shared principal with over a nil DB: the
// admin store's, and the recovery port's for the routes that need it.
const (
	nilStoreDetail    = "admin store not configured"
	nilRecoveryDetail = "recovery handler not configured"
)

// requireGuardAndNilStore checks a mount's refusals: no auth context and a
// non-shared principal are refused by the guard, and a shared principal over
// a nil DB gets core's 503 with nilDetail. None of them appends an audit
// event.
func requireGuardAndNilStore(t *testing.T, mount func(*http.ServeMux, mutation.Deps) error, route, body, nilDetail string) {
	t.Helper()
	shared := query.ContextWithSharedAuthContext
	withAuth := func(a query.AuthContext) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context { return query.ContextWithAuthContext(ctx, a) }
	}
	cases := []struct {
		name       string
		ctx        func(context.Context) context.Context
		wantStatus int
		wantDetail string
	}{
		{name: "shared principal reaches the nil store", ctx: shared, wantStatus: http.StatusServiceUnavailable, wantDetail: nilDetail},
		{name: "no auth context", ctx: func(ctx context.Context) context.Context { return ctx }, wantStatus: http.StatusServiceUnavailable, wantDetail: "authorization context is not configured"},
		{name: "scoped token", ctx: withAuth(query.AuthContext{Mode: query.AuthModeScoped, AllScopes: true}), wantStatus: http.StatusForbidden},
		{name: "browser session", ctx: withAuth(query.AuthContext{Mode: query.AuthModeBrowserSession, AllScopes: true}), wantStatus: http.StatusForbidden},
		{name: "shared without all scopes", ctx: withAuth(query.AuthContext{Mode: query.AuthModeShared}), wantStatus: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			appender := &recordingAppender{}
			mux := http.NewServeMux()
			if err := mount(mux, mutation.Deps{Audit: appender}); err != nil {
				t.Fatalf("mount: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(body))
			req = req.WithContext(tc.ctx(req.Context()))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantDetail != "" {
				var payload struct {
					Detail string `json:"detail"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
					t.Fatalf("decode body %q: %v", rec.Body.String(), err)
				}
				if !strings.Contains(payload.Detail, tc.wantDetail) {
					t.Fatalf("detail = %q, want it to name %q", payload.Detail, tc.wantDetail)
				}
			}
			if n := appender.count(); n != 0 {
				t.Fatalf("refused request appended %d audit events, want 0", n)
			}
		})
	}
}

// TestReplayAndReopenShareTheLedgerRows pins the shared idempotency ledger:
// both operations claim on admin_replay_requests, so both manifests carry
// the same three rows on it, and neither carries a Trigger or RetiredBy row.
func TestReplayAndReopenShareTheLedgerRows(t *testing.T) {
	t.Parallel()
	ledgerRows := func(id mutation.OperationID) []mutation.Grant {
		var out []mutation.Grant
		for _, g := range operationGrants(t, id) {
			if g.Trigger != "" || g.RetiredBy != "" {
				t.Errorf("%s row %s %s names Trigger %q RetiredBy %q; no trigger needs a privilege", id, g.Privilege, g.Table, g.Trigger, g.RetiredBy)
			}
			if g.Table == replayLedgerTable {
				out = append(out, g)
			}
		}
		return out
	}
	replay, reopen := ledgerRows(mutation.Replay), ledgerRows(mutation.Reopen)
	if len(replay) != 3 {
		t.Fatalf("replay has %d %s rows, want INSERT, SELECT and UPDATE", len(replay), replayLedgerTable)
	}
	if !slices.EqualFunc(replay, reopen, func(a, b mutation.Grant) bool {
		return a.Kind == b.Kind && a.Schema == b.Schema && a.Table == b.Table && a.Privilege == b.Privilege &&
			slices.Equal(a.Columns, b.Columns)
	}) {
		t.Fatalf("ledger rows differ:\nreplay %+v\nreopen %+v", replay, reopen)
	}
}

// TestReplayAndReopenNeverNamePayload keeps the payload columns out of both
// manifests: neither operation reads or writes a row's payload.
func TestReplayAndReopenNeverNamePayload(t *testing.T) {
	t.Parallel()
	for _, id := range []mutation.OperationID{mutation.Replay, mutation.Reopen} {
		for _, g := range operationGrants(t, id) {
			switch g.Table {
			case "fact_work_items", "shared_projection_intents", "ingestion_scopes":
				if slices.Contains(g.Columns, payloadField) {
					t.Fatalf("%s grants %s on %s(%s)", id, g.Privilege, g.Table, payloadField)
				}
			}
		}
	}
}
