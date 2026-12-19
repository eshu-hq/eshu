// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
)

// parityApilibActive replays a core stub snapshot through the apilib port so
// the parity table drives both routes from identical fixtures.
type parityApilibActive struct {
	stub *stubDeltaUnionActive
}

// ReadDeltaUnionActive rewraps the core stub snapshot without copying rows.
func (a parityApilibActive) ReadDeltaUnionActive(ctx context.Context, scopeIDs []string) (apilibadmin.DeltaUnionActiveSnapshot, error) {
	snapshot, err := a.stub.ReadDeltaUnionActive(ctx, scopeIDs)
	if err != nil {
		return apilibadmin.DeltaUnionActiveSnapshot{}, err
	}
	return apilibadmin.DeltaUnionActiveSnapshot{Rows: snapshot.Rows, Deltas: snapshot.Deltas}, nil
}

// parityGraphRows is the complete fixture: the graph holds exactly the
// ACTIVE set for repo-1.
func parityGraphRows() map[string][]map[string]any {
	return map[string][]map[string]any{
		"repo-1": {
			{"rel": "keep.go", "entities": int64(0)},
			{"rel": "x.go", "entities": int64(0)},
		},
	}
}

// parityStubs builds one side's fixtures: a fresh ACTIVE stub plus graph.
func parityStubs() (*stubDeltaUnionActive, *stubDeltaUnionGraph) {
	return &stubDeltaUnionActive{snapshot: deltaUnionActiveSnapshot()},
		&stubDeltaUnionGraph{rows: parityGraphRows()}
}

// serveParityCore answers one GET through the core completeness route.
func serveParityCore(t *testing.T, handler *Handler, query string, cancel bool) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	if cancel {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		stop()
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/delta-union/completeness"+query, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.deltaUnionCompleteness(rec, req)
	return rec
}

// serveParityApilib answers one GET through the apilib serve function. A nil
// store passes through to prove the nil-store verdict; otherwise the caller
// builds the equivalent checker.
func serveParityApilib(t *testing.T, query string, cancel bool, store apilibadmin.DeltaUnionStore) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	if cancel {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		stop()
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/delta-union/completeness"+query, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	apilibadmin.ServeDeltaUnionCompleteness(rec, req, store, nil)
	return rec
}

// TestDeltaUnionCompletenessParityWithApilib is the #11733 acceptance table:
// every non-verdict outcome plus trimming cases must answer byte-identical
// status codes and bodies on the core route and the apilib serve function,
// so consumers need no envelope shim.
func TestDeltaUnionCompletenessParityWithApilib(t *testing.T) {
	t.Parallel()

	scopes501 := "?scope=" + strings.Join(func() []string {
		scopes := make([]string, 501)
		for i := range scopes {
			scopes[i] = fmt.Sprintf("scope-%d", i)
		}
		return scopes
	}(), "&scope=")

	for _, tc := range []struct {
		name     string
		query    string
		cancel   bool
		maxRepos int
		// setup customizes both sides' stubs identically; nil keeps the
		// complete fixture. unconfigured skips the checker entirely.
		setup        func(active *stubDeltaUnionActive, graph *stubDeltaUnionGraph)
		unconfigured bool
		wantCode     int
		// wantScopes pins the trimmed scope filter both sides forward to
		// the ACTIVE read; nil skips the assertion (error paths that
		// never reach the read).
		wantScopes []string
	}{
		{name: "nil store 503", query: "?scope=scope-1", unconfigured: true, wantCode: http.StatusServiceUnavailable},
		{name: "missing scope 400", query: "", setup: func(*stubDeltaUnionActive, *stubDeltaUnionGraph) {}, wantCode: http.StatusBadRequest},
		{name: "blank scopes 400", query: "?scope=++&scope=++", wantCode: http.StatusBadRequest},
		{name: "scope cap 500", query: scopes501, wantCode: http.StatusInternalServerError},
		{
			name: "repository cap 500", query: "?scope=scope-1", maxRepos: 1,
			setup:    func(active *stubDeltaUnionActive, _ *stubDeltaUnionGraph) { addDeltaAndFullScopes(active) },
			wantCode: http.StatusInternalServerError,
		},
		{
			name: "active scopes lower-bound cap 500", query: "?scope=scope-1",
			setup: func(active *stubDeltaUnionActive, _ *stubDeltaUnionGraph) {
				active.err = &apilibadmin.DeltaUnionCapError{Count: 2001, Limit: 2000, Unit: "scopes", AtLeast: true}
			},
			wantCode: http.StatusInternalServerError,
		},
		{
			name: "store failure fixed 500", query: "?scope=scope-1",
			setup: func(active *stubDeltaUnionActive, _ *stubDeltaUnionGraph) {
				active.err = errors.New("pg: connection refused host=db.internal")
			},
			wantCode: http.StatusInternalServerError,
		},
		{
			name: "client cancel 499", query: "?scope=scope-1", cancel: true,
			setup: func(active *stubDeltaUnionActive, _ *stubDeltaUnionGraph) {
				active.err = context.Canceled
			},
			wantCode: 499,
		},
		{
			name: "padded scope trims", query: "?scope=++scope-1++",
			wantCode: http.StatusOK, wantScopes: []string{"scope-1"},
		},
		{
			name: "blank plus padded trims", query: "?scope=++&scope=+scope-1+",
			wantCode: http.StatusOK, wantScopes: []string{"scope-1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			coreActive, coreGraph := parityStubs()
			apilibActive, apilibGraph := parityStubs()
			if tc.setup != nil {
				tc.setup(coreActive, coreGraph)
				tc.setup(apilibActive, apilibGraph)
			}
			var coreHandler *Handler
			var apilibStore apilibadmin.DeltaUnionStore
			if tc.unconfigured {
				coreHandler = &Handler{}
			} else {
				coreHandler = &Handler{Completeness: &DeltaUnionCompletenessChecker{
					Active: coreActive, Graph: coreGraph, MaxRepos: tc.maxRepos,
				}}
				apilibStore = &apilibadmin.DeltaUnionCompletenessChecker{
					Active: parityApilibActive{stub: apilibActive}, Graph: apilibGraph, MaxRepos: tc.maxRepos,
				}
			}
			coreRec := serveParityCore(t, coreHandler, tc.query, tc.cancel)
			apilibRec := serveParityApilib(t, tc.query, tc.cancel, apilibStore)
			if coreRec.Code != tc.wantCode {
				t.Fatalf("core status = %d, want %d; body = %s", coreRec.Code, tc.wantCode, coreRec.Body.String())
			}
			if apilibRec.Code != tc.wantCode {
				t.Fatalf("apilib status = %d, want %d; body = %s", apilibRec.Code, tc.wantCode, apilibRec.Body.String())
			}
			if coreRec.Body.String() != apilibRec.Body.String() {
				t.Fatalf("bodies differ:\ncore:   %s\napilib: %s", coreRec.Body.String(), apilibRec.Body.String())
			}
			if tc.wantScopes != nil {
				for side, got := range map[string][]string{"core": coreActive.scopes, "apilib": apilibActive.scopes} {
					if len(got) != len(tc.wantScopes) {
						t.Fatalf("%s scopes = %v, want %v", side, got, tc.wantScopes)
					}
					for i := range got {
						if got[i] != tc.wantScopes[i] {
							t.Fatalf("%s scopes = %v, want %v", side, got, tc.wantScopes)
						}
					}
				}
			}
		})
	}
}
