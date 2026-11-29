// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	retireRoute             = "/api/v0/admin/repository-retirements"
	retireGoodBody          = `{"repositories":["trigger-repo"],"reason":"repository archived","idempotency_key":"key-1"}`
	guardUnconfiguredDetail = "admin mutation authorization context is not configured"
	guardForbiddenDetail    = "this admin mutation requires the shared admin token"
)

// countingCatalog wraps the scripted catalog and counts lookups.
type countingCatalog struct {
	*scriptedCatalog
	mu      sync.Mutex
	lookups int
}

func (c *countingCatalog) MatchRepositories(ctx context.Context, selector string) ([]querycontract.RepositoryCatalogEntry, error) {
	c.mu.Lock()
	c.lookups++
	c.mu.Unlock()
	return c.scriptedCatalog.MatchRepositories(ctx, selector)
}

// eventLog records audit appends.
type eventLog struct {
	mu     sync.Mutex
	events []governanceaudit.Event
}

func (l *eventLog) Append(_ context.Context, events []governanceaudit.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, events...)
	return nil
}

type guardedFixture struct {
	handler   *Handler
	catalog   *countingCatalog
	triggerer *scriptedTriggerer
	audit     *eventLog
}

func newGuardedFixture() guardedFixture {
	handler, catalog, triggerer := handlerFixture()
	counting := &countingCatalog{scriptedCatalog: catalog}
	audit := &eventLog{}
	handler.Catalog = counting
	handler.Audit = audit
	handler.Clock = func() time.Time { return time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) }
	return guardedFixture{handler: handler, catalog: counting, triggerer: triggerer, audit: audit}
}

func serveRetire(mux *http.ServeMux, ctx context.Context, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, retireRoute, strings.NewReader(body)).WithContext(ctx)
	// A fixed correlation id keeps audit events comparable across requests.
	req.Header.Set("X-Correlation-ID", "guarded-mount-test")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func sharedContext() context.Context {
	return auth.ContextWithAuthContext(context.Background(),
		auth.AuthContext{Mode: auth.AuthModeShared, SubjectClass: "shared_token", AllScopes: true})
}

// TestMountRetireRepositoryRefusesWithoutTheSharedPrincipal pins the guard
// rows: a missing or zero-value context answers 503, every other principal
// 403, and neither reaches the catalog, the trigger, or the audit appender.
func TestMountRetireRepositoryRefusesWithoutTheSharedPrincipal(t *testing.T) {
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
			f := newGuardedFixture()
			mux := http.NewServeMux()
			f.handler.MountRetireRepository(mux)
			rec := serveRetire(mux, tc.ctx, http.MethodPost, retireGoodBody)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tc.status, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body %q: %v", rec.Body.String(), err)
			}
			if want := (map[string]any{"detail": tc.detail, "error": http.StatusText(tc.status)}); !reflect.DeepEqual(body, want) {
				t.Fatalf("body = %v, want %v", body, want)
			}
			if rec.Header().Get("Retry-After") != "" || rec.Header().Get("WWW-Authenticate") != "" {
				t.Fatalf("headers = %v, want no Retry-After or WWW-Authenticate", rec.Header())
			}
			if f.catalog.lookups != 0 || len(f.triggerer.calls) != 0 || len(f.audit.events) != 0 {
				t.Fatalf("guard leaked: lookups=%d triggers=%d audit=%d",
					f.catalog.lookups, len(f.triggerer.calls), len(f.audit.events))
			}
		})
	}
}

// TestMountRetireRepositorySharedPrincipalMatchesMount proves the guard is
// transparent for the shared principal: the guarded mount and Mount answer
// byte-identically and record the same audit events.
func TestMountRetireRepositorySharedPrincipalMatchesMount(t *testing.T) {
	t.Parallel()

	for _, body := range []string{retireGoodBody, `{}`, `not json`} {
		guardedFix, fullFix := newGuardedFixture(), newGuardedFixture()
		guarded, full := http.NewServeMux(), http.NewServeMux()
		guardedFix.handler.MountRetireRepository(guarded)
		fullFix.handler.Mount(full)
		got := serveRetire(guarded, sharedContext(), http.MethodPost, body)
		want := serveRetire(full, sharedContext(), http.MethodPost, body)
		if got.Code != want.Code || got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
			t.Fatalf("body %s: guarded = %d %s, Mount = %d %s", body, got.Code, got.Body.String(), want.Code, want.Body.String())
		}
		if len(guardedFix.triggerer.calls) != len(fullFix.triggerer.calls) ||
			!reflect.DeepEqual(guardedFix.audit.events, fullFix.audit.events) {
			t.Fatalf("body %s: triggers %d/%d, audit %v/%v", body,
				len(guardedFix.triggerer.calls), len(fullFix.triggerer.calls), guardedFix.audit.events, fullFix.audit.events)
		}
	}
}

// TestMountRetireRepositoryRegistersOnlyItsRoute proves the wrong method is
// 405, and that Mount without a context still reaches the handler.
func TestMountRetireRepositoryRegistersOnlyItsRoute(t *testing.T) {
	t.Parallel()

	f := newGuardedFixture()
	mux := http.NewServeMux()
	f.handler.MountRetireRepository(mux)
	if rec := serveRetire(mux, sharedContext(), http.MethodGet, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d, want 405", retireRoute, rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/collector-failures/acknowledge", strings.NewReader(`{}`)).
		WithContext(sharedContext())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST another admin route = %d, want 404", rec.Code)
	}

	full := http.NewServeMux()
	newGuardedFixture().handler.Mount(full)
	if rec := serveRetire(full, context.Background(), http.MethodPost, retireGoodBody); rec.Code != http.StatusAccepted {
		t.Fatalf("Mount without a context = %d %s, want the handler's 202", rec.Code, rec.Body.String())
	}
}
