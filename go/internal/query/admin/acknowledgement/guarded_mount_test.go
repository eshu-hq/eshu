// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package acknowledgement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// Fixed answers of admin.RequireSharedPrincipal, the wire contract of the
// guarded mount.
const (
	guardUnconfiguredDetail = "admin mutation authorization context is not configured"
	guardForbiddenDetail    = "this admin mutation requires the shared admin token"
)

func serveAck(mux *http.ServeMux, ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	// A fixed correlation id keeps audit events comparable across requests.
	req.Header.Set("X-Correlation-ID", "guarded-mount-test")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func assertGuardAnswer(t *testing.T, rec *httptest.ResponseRecorder, status int, detail string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, status, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if want := (map[string]any{"detail": detail, "error": http.StatusText(status)}); !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %v, want %v", body, want)
	}
	if rec.Header().Get("Retry-After") != "" || rec.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("headers = %v, want no Retry-After or WWW-Authenticate", rec.Header())
	}
}

// TestMountAcknowledgeRefusesWithoutTheSharedPrincipal pins the guard rows:
// a missing or zero-value context answers 503, every other principal 403,
// and neither reaches the store, the ledger, or the audit appender.
func TestMountAcknowledgeRefusesWithoutTheSharedPrincipal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		ctx    context.Context
		status int
		detail string
	}{
		{"no context", context.Background(), http.StatusServiceUnavailable, guardUnconfiguredDetail},
		{"zero-value context", auth.ContextWithAuthContext(context.Background(), auth.AuthContext{}), http.StatusServiceUnavailable, guardUnconfiguredDetail},
		{"scoped", auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped}), http.StatusForbidden, guardForbiddenDetail},
		{"scoped all-scopes", auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped, AllScopes: true}), http.StatusForbidden, guardForbiddenDetail},
		{"browser-session all-scopes", auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeBrowserSession, AllScopes: true}), http.StatusForbidden, guardForbiddenDetail},
		{"shared without all-scopes", auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeShared}), http.StatusForbidden, guardForbiddenDetail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parts := fixture(t)
			mux := http.NewServeMux()
			parts.handler.MountAcknowledge(mux)
			rec := serveAck(mux, tc.ctx, http.MethodPost, acknowledgeRoute, goodBody)
			assertGuardAnswer(t, rec, tc.status, tc.detail)
			if parts.store.resolves != 0 || parts.store.acknowledge != 0 || len(parts.ledger.rows) != 0 || len(parts.appender.events) != 0 {
				t.Fatalf("guard leaked: resolves=%d acknowledge=%d ledger=%d audit=%d",
					parts.store.resolves, parts.store.acknowledge, len(parts.ledger.rows), len(parts.appender.events))
			}
		})
	}
}

// TestMountAcknowledgeSharedPrincipalMatchesMount proves the guard is
// transparent for the shared principal: the guarded mount and Mount answer
// byte-identically and record the same audit events.
func TestMountAcknowledgeSharedPrincipalMatchesMount(t *testing.T) {
	t.Parallel()

	for _, body := range []string{goodBody, `{}`, `not json`} {
		guardedParts, fullParts := fixture(t), fixture(t)
		guarded, full := http.NewServeMux(), http.NewServeMux()
		guardedParts.handler.MountAcknowledge(guarded)
		fullParts.handler.Mount(full)
		ctx := auth.ContextWithAuthContext(context.Background(), adminAuth())
		got := serveAck(guarded, ctx, http.MethodPost, acknowledgeRoute, body)
		want := serveAck(full, ctx, http.MethodPost, acknowledgeRoute, body)
		if got.Code != want.Code || got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
			t.Fatalf("body %s: guarded = %d %s, Mount = %d %s", body, got.Code, got.Body.String(), want.Code, want.Body.String())
		}
		if !reflect.DeepEqual(guardedParts.appender.events, fullParts.appender.events) {
			t.Fatalf("body %s: audit guarded = %v, Mount = %v", body, guardedParts.appender.events, fullParts.appender.events)
		}
	}
}

// TestMountAcknowledgeRegistersOnlyTheWrite proves MountAcknowledge
// registers the acknowledge POST alone: the two reads stay on Mount (404
// here) and the wrong method is 405. Mount without a context still reaches
// the handler.
func TestMountAcknowledgeRegistersOnlyTheWrite(t *testing.T) {
	t.Parallel()

	parts := fixture(t)
	mux := http.NewServeMux()
	parts.handler.MountAcknowledge(mux)
	ctx := auth.ContextWithAuthContext(context.Background(), adminAuth())
	for _, path := range []string{queryRoute, listRoute} {
		if rec := serveAck(mux, ctx, http.MethodPost, path, `{}`); rec.Code != http.StatusNotFound {
			t.Fatalf("POST %s = %d, want 404", path, rec.Code)
		}
	}
	if rec := serveAck(mux, ctx, http.MethodGet, acknowledgeRoute, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d, want 405", acknowledgeRoute, rec.Code)
	}

	full := http.NewServeMux()
	fixture(t).handler.Mount(full)
	rec := serveAck(full, context.Background(), http.MethodPost, acknowledgeRoute, goodBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("Mount without a context = %d %s, want the handler's 200", rec.Code, rec.Body.String())
	}
}
