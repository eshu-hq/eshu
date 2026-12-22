// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// mutationMount names one per-route mount and the route it must register.
type mutationMount struct {
	name  string
	path  string
	mount func(h *Handler, mux *http.ServeMux)
}

var mutationMounts = []mutationMount{
	{"MountRefinalize", "/api/v0/admin/refinalize", (*Handler).MountRefinalize},
	{"MountRecoverGenerations", "/api/v0/admin/recover-generations", (*Handler).MountRecoverGenerations},
	{"MountReplay", "/api/v0/admin/replay", (*Handler).MountReplay},
	{"MountReopen", "/api/v0/admin/reopen", (*Handler).MountReopen},
	{"MountRetireUnclaimedWorkflowItems", "/api/v0/admin/workflow-retire-unclaimed", (*Handler).MountRetireUnclaimedWorkflowItems},
	{"MountDeadLetter", "/api/v0/admin/dead-letter", (*Handler).MountDeadLetter},
	{"MountSkip", "/api/v0/admin/skip", (*Handler).MountSkip},
	{"MountBackfill", "/api/v0/admin/backfill", (*Handler).MountBackfill},
	{"MountReindex", "/api/v0/admin/reindex", (*Handler).MountReindex},
	{"MountCloseNVDBaselineTrip", "/api/v0/admin/nvd-baseline-trip/close", (*Handler).MountCloseNVDBaselineTrip},
	{"MountPauseNVDBaseline", "/api/v0/admin/nvd-baseline/pause", (*Handler).MountPauseNVDBaseline},
	{"MountResumeNVDBaseline", "/api/v0/admin/nvd-baseline/resume", (*Handler).MountResumeNVDBaseline},
}

// The tripwire ports embed a nil interface: any method call panics, so a
// denied request that reaches a port fails the test.
type (
	tripwireRecovery      struct{ RecoveryService }
	tripwireReindexer     struct{ ReindexRequester }
	tripwireRepoReindexer struct{ RepositoryReindexRequester }
	tripwireCatalog       struct{ RepositoryCatalogMatcher }
	tripwireStore         struct{ Store }
)

// countingAudit counts governance audit appends.
type countingAudit struct{ appends atomic.Int64 }

func (a *countingAudit) Append(context.Context, []governanceaudit.Event) error {
	a.appends.Add(1)
	return nil
}

func tripwireHandler(audit *countingAudit) *Handler {
	return &Handler{
		Recovery:            tripwireRecovery{},
		Reindexer:           tripwireReindexer{},
		Repositories:        tripwireCatalog{},
		RepositoryReindexer: tripwireRepoReindexer{},
		Store:               tripwireStore{},
		Audit:               audit,
	}
}

// serveMutation serves one POST and reports a port touch as a test failure
// instead of a crash.
func serveMutation(t *testing.T, mux *http.ServeMux, ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	// A fixed correlation id keeps audit events comparable across requests.
	req.Header.Set("X-Correlation-ID", "guarded-mount-test")
	rec := httptest.NewRecorder()
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("%s %s reached a handler port: %v", method, path, p)
			}
		}()
		mux.ServeHTTP(rec, req)
	}()
	return rec
}

func assertErrorAnswer(t *testing.T, rec *httptest.ResponseRecorder, status int, detail string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, status, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	want := map[string]any{"detail": detail, "error": http.StatusText(status)}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %v, want %v", body, want)
	}
	for _, header := range []string{"Retry-After", "WWW-Authenticate"} {
		if got := rec.Header().Get(header); got != "" {
			t.Fatalf("%s = %q, want unset", header, got)
		}
	}
}

func withAuth(authCtx auth.AuthContext) context.Context {
	return auth.ContextWithAuthContext(context.Background(), authCtx)
}

func sharedPrincipal() auth.AuthContext {
	return auth.AuthContext{Mode: auth.AuthModeShared, SubjectClass: "shared_token", AllScopes: true}
}

// TestMutationMountsAnswer503WithoutAuthContext pins the wiring-fault answer:
// no context, or a zero-value one, answers the fixed 503 with no store call
// and no audit append.
func TestMutationMountsAnswer503WithoutAuthContext(t *testing.T) {
	t.Parallel()

	contexts := map[string]context.Context{
		"no context":         context.Background(),
		"zero-value context": withAuth(auth.AuthContext{}),
	}
	for _, m := range mutationMounts {
		for label, ctx := range contexts {
			t.Run(m.name+"/"+label, func(t *testing.T) {
				t.Parallel()
				audit := &countingAudit{}
				mux := http.NewServeMux()
				m.mount(tripwireHandler(audit), mux)
				rec := serveMutation(t, mux, ctx, http.MethodPost, m.path, `{}`)
				assertErrorAnswer(t, rec, http.StatusServiceUnavailable, sharedPrincipalUnconfiguredMessage)
				if got := audit.appends.Load(); got != 0 {
					t.Fatalf("audit appends = %d, want 0", got)
				}
			})
		}
	}
}

// TestMutationMountsAnswer403ForNonSharedPrincipals pins the authorization
// answer: every principal other than the shared all-scopes one answers the
// fixed 403 with no store call and no audit append.
func TestMutationMountsAnswer403ForNonSharedPrincipals(t *testing.T) {
	t.Parallel()

	principals := map[string]auth.AuthContext{
		"scoped":                     {Mode: auth.AuthModeScoped, TenantID: "t", WorkspaceID: "w"},
		"scoped all-scopes":          {Mode: auth.AuthModeScoped, AllScopes: true},
		"browser-session all-scopes": {Mode: auth.AuthModeBrowserSession, AllScopes: true},
		"shared without all-scopes":  {Mode: auth.AuthModeShared, SubjectClass: "shared_token"},
	}
	for _, m := range mutationMounts {
		for label, principal := range principals {
			t.Run(m.name+"/"+label, func(t *testing.T) {
				t.Parallel()
				audit := &countingAudit{}
				mux := http.NewServeMux()
				m.mount(tripwireHandler(audit), mux)
				rec := serveMutation(t, mux, withAuth(principal), http.MethodPost, m.path, `{}`)
				assertErrorAnswer(t, rec, http.StatusForbidden, sharedPrincipalRequiredMessage)
				if got := audit.appends.Load(); got != 0 {
					t.Fatalf("audit appends = %d, want 0", got)
				}
			})
		}
	}
}

// TestMutationMountsSharedPrincipalMatchesMount proves the guard is
// transparent for the shared principal: the per-route mount and Mount give
// a byte-identical answer and the same audit count from the same handler.
func TestMutationMountsSharedPrincipalMatchesMount(t *testing.T) {
	t.Parallel()

	bodies := []string{`{}`, `{"scope_ids":["scope-a"]}`, `not json`}
	for _, m := range mutationMounts {
		for _, body := range bodies {
			t.Run(fmt.Sprintf("%s/%s", m.name, body), func(t *testing.T) {
				t.Parallel()
				guardedAudit, fullAudit := &countingAudit{}, &countingAudit{}
				guarded := http.NewServeMux()
				m.mount(&Handler{Audit: guardedAudit}, guarded)
				full := http.NewServeMux()
				(&Handler{Audit: fullAudit}).Mount(full)

				ctx := withAuth(sharedPrincipal())
				got := serveMutation(t, guarded, ctx, http.MethodPost, m.path, body)
				want := serveMutation(t, full, ctx, http.MethodPost, m.path, body)
				if got.Code != want.Code || got.Body.String() != want.Body.String() ||
					!reflect.DeepEqual(got.Header(), want.Header()) {
					t.Fatalf("guarded = %d %v %s, Mount = %d %v %s",
						got.Code, got.Header(), got.Body.String(), want.Code, want.Header(), want.Body.String())
				}
				if guardedAudit.appends.Load() != fullAudit.appends.Load() {
					t.Fatalf("audit appends guarded = %d, Mount = %d", guardedAudit.appends.Load(), fullAudit.appends.Load())
				}
				if strings.Contains(got.Body.String(), sharedPrincipalUnconfiguredMessage) ||
					strings.Contains(got.Body.String(), sharedPrincipalRequiredMessage) {
					t.Fatalf("shared principal got the guard answer: %s", got.Body.String())
				}
			})
		}
	}
}

// TestMutationMountsRegisterOnlyTheirRoute proves each per-route mount
// registers exactly its own POST route: every other admin mutation path is
// 404 and the wrong method is 405.
func TestMutationMountsRegisterOnlyTheirRoute(t *testing.T) {
	t.Parallel()

	for _, m := range mutationMounts {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			m.mount(&Handler{}, mux)
			ctx := withAuth(sharedPrincipal())
			for _, other := range mutationMounts {
				if other.path == m.path {
					continue
				}
				if rec := serveMutation(t, mux, ctx, http.MethodPost, other.path, `{}`); rec.Code != http.StatusNotFound {
					t.Fatalf("POST %s = %d, want 404", other.path, rec.Code)
				}
			}
			if rec := serveMutation(t, mux, ctx, http.MethodGet, m.path, ""); rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("GET %s = %d, want 405", m.path, rec.Code)
			}
		})
	}
}

// TestMutationMountsLeaveMountUnguarded proves Mount stays as it was: with
// no auth context the full mount still reaches each handler, which answers
// on its own terms rather than with the guard's 503.
func TestMutationMountsLeaveMountUnguarded(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	(&Handler{}).Mount(mux)
	for _, m := range mutationMounts {
		rec := serveMutation(t, mux, context.Background(), http.MethodPost, m.path, `{}`)
		if strings.Contains(rec.Body.String(), sharedPrincipalUnconfiguredMessage) {
			t.Fatalf("Mount POST %s answered the guard 503: %s", m.path, rec.Body.String())
		}
		if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
			t.Fatalf("Mount POST %s = %d, want the handler's own answer", m.path, rec.Code)
		}
	}
}
