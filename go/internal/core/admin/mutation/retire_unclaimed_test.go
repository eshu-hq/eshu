// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query"
)

// recordingAppender counts audit events so a test can assert a silent path.
type recordingAppender struct {
	mu     sync.Mutex
	events []governanceaudit.Event
}

func (r *recordingAppender) Append(_ context.Context, events []governanceaudit.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, events...)
	return nil
}

func (r *recordingAppender) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func TestOperationRoutesMatchTheirMounts(t *testing.T) {
	t.Parallel()
	for _, op := range mutation.Operations() {
		scenario, ok := liveScenarios[op.ID]
		if !ok {
			t.Fatalf("operation %q has no scenario row", op.ID)
		}
		mux := http.NewServeMux()
		if err := scenario.mount(mux, mutation.Deps{}); err != nil {
			t.Fatalf("mount %q: %v", op.ID, err)
		}
		req := httptest.NewRequest(op.Method, op.Path, nil)
		_, pattern := mux.Handler(req)
		if want := op.Method + " " + op.Path; pattern != want {
			t.Fatalf("operation %q: mounted pattern %q, registry says %q", op.ID, pattern, want)
		}
	}
}

func TestMountWorkflowRetireUnclaimedRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountWorkflowRetireUnclaimed(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountWorkflowRetireUnclaimed(nil, ...) returned nil error")
	}
}

func TestMountWorkflowRetireUnclaimedGuardAndNilStore(t *testing.T) {
	t.Parallel()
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
		{name: "shared principal reaches the nil store", ctx: shared, wantStatus: http.StatusServiceUnavailable, wantDetail: "admin store not configured"},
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
			if err := mutation.MountWorkflowRetireUnclaimed(mux, mutation.Deps{Audit: appender}); err != nil {
				t.Fatalf("mount: %v", err)
			}
			body := strings.NewReader(`{"collector_kind":"git","collector_instance_id":"x"}`)
			req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/workflow-retire-unclaimed", body)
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
