// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

type recordingAuditAppender struct {
	mu     sync.Mutex
	events []coreserve.GovernanceAuditEvent
}

func (r *recordingAuditAppender) Append(_ context.Context, events []coreserve.GovernanceAuditEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, events...)
	return nil
}

func (r *recordingAuditAppender) snapshot() []coreserve.GovernanceAuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]coreserve.GovernanceAuditEvent, len(r.events))
	copy(out, r.events)
	return out
}

type fixtureScopedTokenResolver struct {
	token string
	ctx   coreserve.AuthContext
}

func (f fixtureScopedTokenResolver) ResolveScopedToken(_ context.Context, rawToken string) (coreserve.AuthContext, bool, error) {
	if rawToken != f.token {
		return coreserve.AuthContext{}, false, nil
	}
	return f.ctx, true, nil
}

// TestWrapCoreAuthSharedKeyAndRejection proves WrapCoreAuth enforces shared API
// keys on protected routes, attaches the shared AuthContext on valid tokens,
// and denies missing or invalid credentials with 401 without calling next.
func TestWrapCoreAuthSharedKeyAndRejection(t *testing.T) {
	t.Parallel()

	var called bool
	var gotAuth coreserve.AuthContext
	var hasAuth bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		gotAuth, hasAuth = coreserve.AuthContextFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
		APIKey:                    "shared-secret-key",
		AuthEnforcementConfigured: true,
	})

	t.Run("shared_bearer_accepted", func(t *testing.T) {
		called, hasAuth = false, false
		gotAuth = coreserve.AuthContext{}
		req := httptest.NewRequest(http.MethodPost, "/api/v0/answer-quality/score", nil)
		req.Header.Set("Authorization", "Bearer shared-secret-key")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !called {
			t.Fatalf("status = %d, called = %v; want 200 and called=true; body=%s", rec.Code, called, rec.Body.String())
		}
		if !hasAuth || gotAuth.Mode != coreserve.AuthModeShared || !gotAuth.AllScopes {
			t.Fatalf("AuthContext = (%+v, %v); want Mode=shared, AllScopes=true", gotAuth, hasAuth)
		}
	})

	t.Run("missing_auth_returns_401", func(t *testing.T) {
		called = false
		req := httptest.NewRequest(http.MethodPost, "/api/v0/answer-quality/score", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || called {
			t.Fatalf("status = %d, called = %v; want 401 and called=false; body=%s", rec.Code, called, rec.Body.String())
		}
	})

	t.Run("invalid_bearer_returns_401", func(t *testing.T) {
		called = false
		req := httptest.NewRequest(http.MethodPost, "/api/v0/answer-quality/score", nil)
		req.Header.Set("Authorization", "Bearer wrong-key")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || called {
			t.Fatalf("status = %d, called = %v; want 401 and called=false; body=%s", rec.Code, called, rec.Body.String())
		}
	})
}

// TestWrapCoreAuthPublicPathBypass proves public paths (/health, /readyz)
// bypass authentication even when APIKey and AuthEnforcementConfigured are on.
func TestWrapCoreAuthPublicPathBypass(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"/health", "/readyz"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})
			handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
				APIKey:                    "shared-secret-key",
				AuthEnforcementConfigured: true,
			})
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || !called {
				t.Fatalf("GET %s = %d, called = %v; want 200 and called=true", path, rec.Code, called)
			}
		})
	}
}

// TestWrapCoreAuthScopedTokenAndEnforcement proves WrapCoreAuth forwards
// ScopedTokenResolver and AuthEnforcementConfigured: a scoped-token-only
// deployment rejects headerless calls when enforcement is true, admits valid
// scoped tokens with their resolved AuthContext, and keeps dev-open when
// enforcement is false.
func TestWrapCoreAuthScopedTokenAndEnforcement(t *testing.T) {
	t.Parallel()

	resolver := fixtureScopedTokenResolver{
		token: "scoped-token-abc",
		ctx: coreserve.AuthContext{
			Mode:                 coreserve.AuthModeScoped,
			TenantID:             "tenant-1",
			WorkspaceID:          "workspace-1",
			SubjectClass:         "service_principal",
			SubjectIDHash:        "sp-hash-1",
			AllowedRepositoryIDs: []string{"repo-1"},
		},
	}

	t.Run("scoped_token_accepted_and_headerless_rejected_under_enforcement", func(t *testing.T) {
		t.Parallel()
		var gotAuth coreserve.AuthContext
		var hasAuth bool
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			gotAuth, hasAuth = coreserve.AuthContextFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		})
		handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
			ScopedTokenResolver:       resolver,
			AuthEnforcementConfigured: true,
		})

		// Headerless request must be denied even though APIKey is empty.
		const scopedPath = "/api/v0/freshness/services/changed-since?service_id=svc-a&since_generation_id=gen-1"
		headerless := httptest.NewRecorder()
		handler.ServeHTTP(headerless, httptest.NewRequest(http.MethodGet, scopedPath, nil))
		if headerless.Code != http.StatusUnauthorized || called {
			t.Fatalf("headerless = %d, called = %v; want 401 and called=false", headerless.Code, called)
		}

		// Valid scoped token is admitted on a scoped-allowed route.
		req := httptest.NewRequest(http.MethodGet, scopedPath, nil)
		req.Header.Set("Authorization", "Bearer scoped-token-abc")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !called {
			t.Fatalf("scoped bearer = %d, called = %v; want 200 and called=true; body=%s", rec.Code, called, rec.Body.String())
		}
		if !hasAuth || gotAuth.Mode != coreserve.AuthModeScoped ||
			gotAuth.TenantID != "tenant-1" || gotAuth.WorkspaceID != "workspace-1" {
			t.Fatalf("AuthContext = (%+v, %v); want scoped tenant-1/workspace-1", gotAuth, hasAuth)
		}
	})

	t.Run("enforcement_false_without_api_key_stays_open", func(t *testing.T) {
		t.Parallel()
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})
		handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
			ScopedTokenResolver:       resolver,
			AuthEnforcementConfigured: false,
		})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/freshness/services/changed-since?service_id=svc-a&since_generation_id=gen-1", nil))
		if rec.Code != http.StatusOK || !called {
			t.Fatalf("dev-open status = %d, called = %v; want 200 and called=true", rec.Code, called)
		}
	})
}

// TestWrapCoreAuthBrowserSession proves WrapCoreAuth resolves browser session
// cookies through BrowserSessionResolver, attaches the browser-session
// AuthContext on identity-bound routes, and rejects unknown cookies with 401.
func TestWrapCoreAuthBrowserSession(t *testing.T) {
	t.Parallel()

	var gotAuth coreserve.AuthContext
	var hasAuth bool
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		gotAuth, hasAuth = coreserve.AuthContextFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
		APIKey:                    "shared-secret-key",
		BrowserSessionResolver:    fixtureSessionResolver{},
		AuthEnforcementConfigured: true,
	})

	validReq := httptest.NewRequest(http.MethodGet, "/api/v0/auth/sessions", nil)
	validReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionCookieValue})
	validRec := httptest.NewRecorder()
	handler.ServeHTTP(validRec, validReq)
	if validRec.Code != http.StatusOK || !called {
		t.Fatalf("valid cookie = %d, called = %v; want 200 and called=true; body=%s", validRec.Code, called, validRec.Body.String())
	}
	if !hasAuth || gotAuth.Mode != coreserve.AuthModeBrowserSession ||
		gotAuth.TenantID != "tenant-1" || gotAuth.SubjectIDHash != "subject-hash-1" {
		t.Fatalf("AuthContext = (%+v, %v); want browser_session tenant-1/subject-hash-1", gotAuth, hasAuth)
	}

	called = false
	badReq := httptest.NewRequest(http.MethodGet, "/api/v0/auth/sessions", nil)
	badReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "invalid-session-cookie"})
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized || called {
		t.Fatalf("invalid cookie = %d, called = %v; want 401 and called=false", badRec.Code, called)
	}
}

// TestWrapCoreAuthGovernancePolicyAndAudit proves WrapCoreAuth forwards
// Governance (route policy) and GovernanceAudit (audit appender): multi-tenant
// mode denies a tenant-bound all-scope bearer on a grant-bound route with 403
// and appends an audit event, whereas single-tenant mode admits it.
func TestWrapCoreAuthGovernancePolicyAndAudit(t *testing.T) {
	t.Parallel()

	const grantBoundPath = "/api/v0/freshness/services/changed-since?service_id=svc-a&since_generation_id=gen-1"

	t.Run("multi_tenant_denies_all_scope_and_audits", func(t *testing.T) {
		t.Parallel()
		audit := &recordingAuditAppender{}
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})
		gov := coreserve.GovernanceStatusConfigFromEnv(
			governanceEnv(map[string]string{"ESHU_GOVERNANCE_MODE": "hosted_multi_tenant"}),
			false,
		)
		handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
			ScopedTokenResolver:       allScopeBearerResolver{},
			Governance:                gov,
			GovernanceAudit:           audit,
			AuthEnforcementConfigured: true,
		})

		req := httptest.NewRequest(http.MethodGet, grantBoundPath, nil)
		req.Header.Set("Authorization", "Bearer all-scope-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || called {
			t.Fatalf("multi-tenant all-scope = %d, called = %v; want 403 and called=false; body=%s", rec.Code, called, rec.Body.String())
		}
		events := audit.snapshot()
		if len(events) == 0 {
			t.Fatal("GovernanceAudit recorded 0 events on 403 refusal; want >= 1")
		}
	})

	t.Run("single_tenant_admits_all_scope", func(t *testing.T) {
		t.Parallel()
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})
		gov := coreserve.GovernanceStatusConfigFromEnv(
			governanceEnv(map[string]string{"ESHU_GOVERNANCE_MODE": "hosted_single_tenant"}),
			false,
		)
		handler := coreserve.WrapCoreAuth(next, coreserve.CoreServeDeps{
			ScopedTokenResolver:       allScopeBearerResolver{},
			Governance:                gov,
			AuthEnforcementConfigured: true,
		})

		req := httptest.NewRequest(http.MethodGet, grantBoundPath, nil)
		req.Header.Set("Authorization", "Bearer all-scope-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !called {
			t.Fatalf("single-tenant all-scope = %d, called = %v; want 200 and called=true; body=%s", rec.Code, called, rec.Body.String())
		}
	})
}

// TestWrapCoreAuthGuardsMountAnswerQualityScore composes both v0.9.4 exports:
// WrapCoreAuth guarding a standalone MountAnswerQualityScore mux rejects
// unauthenticated POSTs with 401 and serves valid shared-key POSTs with 200.
func TestWrapCoreAuthGuardsMountAnswerQualityScore(t *testing.T) {
	t.Parallel()

	mux := mountAnswerQualityScoreMux(t)
	guarded := coreserve.WrapCoreAuth(mux, coreserve.CoreServeDeps{
		APIKey:                    "shared-secret-key",
		AuthEnforcementConfigured: true,
	})
	body := mustMarshalAnswerQualityJSON(t, sampleAnswerQualityEvidenceMap())

	unauthRec := serveComposeMux(t, guarded, http.MethodPost, answerQualityScoreRoute, body, eshuEnvelopeMIME)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST %s = %d; want 401; body=%s", answerQualityScoreRoute, unauthRec.Code, unauthRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, answerQualityScoreRoute, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer shared-secret-key")
	req.Header.Set("Accept", eshuEnvelopeMIME)
	authedRec := httptest.NewRecorder()
	guarded.ServeHTTP(authedRec, req)
	if authedRec.Code != http.StatusOK {
		t.Fatalf("authenticated POST %s = %d; want 200; body=%s", answerQualityScoreRoute, authedRec.Code, authedRec.Body.String())
	}
	var env struct {
		Data *struct {
			Version string `json:"version"`
			Score   int    `json:"score"`
		} `json:"data"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal(authedRec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode guarded score envelope: %v; body=%s", err, authedRec.Body.String())
	}
	if env.Error != nil || env.Data == nil || env.Data.Version != "answer-quality-scorecard/v1" || env.Data.Score <= 0 {
		t.Fatalf("unexpected guarded score envelope: %+v; body=%s", env, authedRec.Body.String())
	}
}
