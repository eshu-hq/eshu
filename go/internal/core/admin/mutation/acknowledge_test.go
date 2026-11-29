// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const acknowledgeRoute = "/api/v0/admin/collector-failures/acknowledge"

func TestMountCollectorFailuresAcknowledgeRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountCollectorFailuresAcknowledge(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountCollectorFailuresAcknowledge(nil, ...) returned nil error")
	}
}

// TestMountCollectorFailuresAcknowledgeGuardAndNilStore pins the guard in
// front of core's handler and core's 503 for a nil writer pool. No refused
// request appends audit.
func TestMountCollectorFailuresAcknowledgeGuardAndNilStore(t *testing.T) {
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
		{
			name: "shared principal reaches the nil store", ctx: shared, wantStatus: http.StatusServiceUnavailable,
			wantDetail: "collector terminal failure acknowledgement is not configured",
		},
		{
			name: "no auth context", ctx: func(ctx context.Context) context.Context { return ctx }, wantStatus: http.StatusServiceUnavailable,
			wantDetail: "authorization context is not configured",
		},
		{name: "scoped token", ctx: withAuth(query.AuthContext{Mode: query.AuthModeScoped, AllScopes: true}), wantStatus: http.StatusForbidden},
		{name: "browser session", ctx: withAuth(query.AuthContext{Mode: query.AuthModeBrowserSession, AllScopes: true}), wantStatus: http.StatusForbidden},
		{name: "shared without all scopes", ctx: withAuth(query.AuthContext{Mode: query.AuthModeShared}), wantStatus: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			appender := &recordingAppender{}
			mux := http.NewServeMux()
			if err := mutation.MountCollectorFailuresAcknowledge(mux, mutation.Deps{Audit: appender}); err != nil {
				t.Fatalf("mount: %v", err)
			}
			body := strings.NewReader(`{"collector_kind":"git","instance_id":"x","scope_id":"s","reason":"r","idempotency_key":"k"}`)
			req := httptest.NewRequest(http.MethodPost, acknowledgeRoute, body)
			req = req.WithContext(tc.ctx(req.Context()))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantDetail != "" && !strings.Contains(rec.Body.String(), tc.wantDetail) {
				t.Fatalf("body = %s, want it to name %q", rec.Body.String(), tc.wantDetail)
			}
			if n := appender.count(); n != 0 {
				t.Fatalf("refused request appended %d audit events, want 0", n)
			}
		})
	}
}

// TestMountCollectorFailuresAcknowledgeMountsOnlyAcknowledge pins that the
// two acknowledgement reads keep their own lane: the mount registers the
// acknowledge route alone.
func TestMountCollectorFailuresAcknowledgeMountsOnlyAcknowledge(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	if err := mutation.MountCollectorFailuresAcknowledge(mux, mutation.Deps{}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	for _, path := range []string{"/api/v0/admin/collector-failures/acknowledgements/query", "/api/v0/admin/collector-failures/query"} {
		_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, path, nil))
		if pattern != "" {
			t.Fatalf("POST %s is mounted as %q, want it unmounted", path, pattern)
		}
	}
	_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, acknowledgeRoute, nil))
	if pattern != "POST "+acknowledgeRoute {
		t.Fatalf("acknowledge pattern = %q, want POST %s", pattern, acknowledgeRoute)
	}
}

// TestCollectorFailuresAcknowledgeManifestShape pins the rules the live
// proof does not restate: no trigger rows, no retired rows, the shared
// ledger table, and SELECT on the operator reason only because the upsert
// reads EXCLUDED.
func TestCollectorFailuresAcknowledgeManifestShape(t *testing.T) {
	t.Parallel()
	grants := operationGrants(t, mutation.CollectorFailuresAcknowledge)
	tables := map[string][]mutation.Privilege{}
	units := 0
	for _, g := range grants {
		if g.Trigger != "" || g.RetiredBy != "" {
			t.Fatalf("row %s %s names trigger %q retired by %q; the written tables have no trigger", g.Privilege, g.Table, g.Trigger, g.RetiredBy)
		}
		if g.Kind == mutation.ObjectSchema {
			units++
			continue
		}
		units += len(g.Columns)
		tables[g.Table] = append(tables[g.Table], g.Privilege)
	}
	if units != 59 {
		t.Fatalf("manifest has %d column units, want 59", units)
	}
	for table, want := range map[string][]mutation.Privilege{
		"collector_instances":                         {mutation.PrivilegeSelect},
		"workflow_work_items":                         {mutation.PrivilegeSelect},
		"collector_terminal_failure_acknowledgements": {mutation.PrivilegeInsert, mutation.PrivilegeSelect, mutation.PrivilegeUpdate},
		"admin_replay_requests":                       {mutation.PrivilegeInsert, mutation.PrivilegeSelect, mutation.PrivilegeUpdate},
	} {
		got := slices.Sorted(slices.Values(tables[table]))
		if !slices.Equal(got, want) {
			t.Fatalf("%s privileges = %v, want %v", table, got, want)
		}
		delete(tables, table)
	}
	if len(tables) != 0 {
		t.Fatalf("manifest touches unexpected tables %v", tables)
	}
	for _, g := range grants {
		if g.Table == "collector_instances" && slices.ContainsFunc(g.Columns, func(c string) bool { return strings.HasPrefix(c, "projection_") && c != "projection_current" }) {
			t.Fatalf("collector_instances SELECT %v names a projection column other than projection_current", g.Columns)
		}
	}
}
