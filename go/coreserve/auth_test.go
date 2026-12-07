// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// sessionCookieName and sessionCookieValue are the wire contract an
// external consumer sees: the browser-session cookie the auth chain reads.
const (
	sessionCookieName  = "__Host-eshu_session"
	sessionCookieValue = "fixture-session-secret"
)

// validDEKEnv is a Getenv carrying a well-formed provider-config DEK. A
// host that seals provider secrets supplies one; an unset DEK builds a
// degraded nil-keyring wiring instead of failing, the way core-api starts.
func validDEKEnv(key string) string {
	if key == "ESHU_AUTH_SECRET_ENC_KEY" {
		return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	}
	return ""
}

// fixtureSessionResolver is a fake coreserve.BrowserSessionResolver that
// authenticates exactly one cookie. The auth chain hashes the cookie value
// before calling it ("sha256:" + hex), so the fixture matches the hash.
type fixtureSessionResolver struct{}

func (fixtureSessionResolver) ResolveBrowserSession(
	_ context.Context,
	sessionHash string,
	_ string,
	_ bool,
	_ time.Time,
) (coreserve.AuthContext, bool, error) {
	sum := sha256.Sum256([]byte(sessionCookieValue))
	if sessionHash != "sha256:"+hex.EncodeToString(sum[:]) {
		return coreserve.AuthContext{}, false, nil
	}
	return coreserve.AuthContext{
		Mode:          "browser_session",
		TenantID:      "tenant-1",
		WorkspaceID:   "workspace-1",
		SubjectClass:  "user",
		SubjectIDHash: "subject-hash-1",
	}, true, nil
}

// fixtureSessionLister is the fake session store behind SessionList.
type fixtureSessionLister struct{}

func (fixtureSessionLister) ListSessionsBySubject(
	_ context.Context,
	subjectIDHash string,
	_ time.Time,
	_ string,
	_ int,
	_ int,
) ([]coreserve.BrowserSessionListItem, error) {
	if subjectIDHash != "subject-hash-1" {
		return nil, nil
	}
	return []coreserve.BrowserSessionListItem{{
		TenantID:    "tenant-1",
		WorkspaceID: "workspace-1",
		Current:     true,
	}}, nil
}

// buildAuthedMux assembles the authed serving mux the way eshu-api does:
// BuildAuthWiring for the handlers, BuildScopedTokenAuth for enforcement,
// and a fake resolver plus fake store swapped in for the Postgres ones.
func buildAuthedMux(t *testing.T) http.Handler {
	t.Helper()
	wiring, err := coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{Getenv: validDEKEnv})
	if err != nil {
		t.Fatalf("BuildAuthWiring(no DB): %v", err)
	}
	wiring.SessionList = &coreserve.BrowserSessionListHandler{Store: fixtureSessionLister{}}

	scoped, err := coreserve.BuildScopedTokenAuth(context.Background(), coreserve.ScopedTokenDeps{APIKey: "fixture-key"})
	if err != nil {
		t.Fatalf("BuildScopedTokenAuth: %v", err)
	}
	if !scoped.EnforcementConfigured {
		t.Fatal("EnforcementConfigured = false with an API key, want true")
	}

	mux, err := coreserve.NewCoreServeMux(coreserve.CoreServeDeps{
		APIKey:                    "fixture-key",
		ScopedTokenResolver:       scoped.Resolver,
		BrowserSessionResolver:    fixtureSessionResolver{},
		AuthEnforcementConfigured: scoped.EnforcementConfigured,
		Auth:                      wiring,
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	return mux
}

func getSessions(mux http.Handler, cookieValue string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/sessions", nil)
	if cookieValue != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookieValue})
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestAuthedSessionListViaExportedSurface is the #11709 acceptance: an
// external consumer mounts an authed route using only exported names, with
// zero outbound HTTP calls.
func TestAuthedSessionListViaExportedSurface(t *testing.T) {
	var hits atomic.Int64
	installHTTPGuard(t, &hits)
	mux := buildAuthedMux(t)

	rec := getSessions(mux, sessionCookieValue)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v0/auth/sessions with cookie = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Sessions []struct {
			TenantID    string `json:"tenant_id"`
			WorkspaceID string `json:"workspace_id"`
			Current     bool   `json:"current"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode sessions body %s: %v", rec.Body.String(), err)
	}
	if len(body.Sessions) != 1 || body.Sessions[0].TenantID != "tenant-1" ||
		body.Sessions[0].WorkspaceID != "workspace-1" || !body.Sessions[0].Current {
		t.Fatalf("sessions body = %s, want the single fixture session", rec.Body.String())
	}

	for name, cookie := range map[string]string{"no cookie": "", "wrong cookie": "someone-elses-secret"} {
		if got := getSessions(mux, cookie).Code; got != http.StatusUnauthorized {
			t.Errorf("GET /api/v0/auth/sessions with %s = %d, want 401", name, got)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("outbound HTTP calls = %d, want 0", got)
	}
}

// TestBuildAuthWiringNoDatabaseFailsClosed proves the no-DB wiring answers
// 503 for the session route instead of panicking or unmounting.
func TestBuildAuthWiringNoDatabaseFailsClosed(t *testing.T) {
	wiring, err := coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{Getenv: validDEKEnv})
	if err != nil {
		t.Fatalf("BuildAuthWiring: %v", err)
	}
	mux, err := coreserve.NewCoreServeMux(coreserve.CoreServeDeps{Auth: wiring})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	if got := getSessions(mux, "").Code; got != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/v0/auth/sessions with no DB = %d, want 503", got)
	}
}

// TestBuildAuthWiringUnsetDEKBuildsDegradedWiring pins the degraded startup
// contract core-api has (#12273): an unset DEK builds nil-keyring wiring
// with no error. It asserts build tolerance, not the request-time
// fail-closed path: nil-keyring request-time fail-closed paths are pinned
// core-side by go/internal/core/auth nil_keyring_test.go, not here.
// A malformed DEK is still a startup error, never silently unencrypted
// wiring.
func TestBuildAuthWiringUnsetDEKBuildsDegradedWiring(t *testing.T) {
	for name, getenv := range map[string]func(string) string{
		"zero deps": nil,
		"unset DEK": func(string) string { return "" },
	} {
		wiring, err := coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{Getenv: getenv})
		if err != nil || wiring == nil {
			t.Errorf("BuildAuthWiring(%s) = (%v, %v), want degraded wiring without error", name, wiring, err)
		}
	}

	malformed := func(key string) string {
		if key == "ESHU_AUTH_SECRET_ENC_KEY" {
			return "not-base64-!!"
		}
		return ""
	}
	wiring, err := coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{Getenv: malformed})
	if err == nil || wiring != nil || !strings.Contains(err.Error(), "configure provider secret keyring") {
		t.Errorf("BuildAuthWiring(malformed DEK) = (%v, %v), want configure provider secret keyring error", wiring, err)
	}
}

// TestBuildAuthWiringAcceptsProbeHTTPClient pins the v0.4.0 probe seam
// through the exported surface only: a host supplies its own client for
// provider connection-test probes via AuthWiringDeps.ProbeHTTPClient, and
// a nil client still builds. It asserts build tolerance, not the
// request-time fail-closed path: the tester is internal to the wiring, so
// the nil-client 503 is pinned by the core-side constructor tests (nil
// probe yields a nil tester) and the handler 503 legs, not here.
func TestBuildAuthWiringAcceptsProbeHTTPClient(t *testing.T) {
	probe := &http.Client{Timeout: 15 * time.Second}
	wiring, err := coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{
		Getenv:          validDEKEnv,
		ProbeHTTPClient: probe,
	})
	if err != nil || wiring == nil {
		t.Fatalf("BuildAuthWiring(with ProbeHTTPClient) = (%v, %v), want wiring", wiring, err)
	}
	wiring, err = coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{Getenv: validDEKEnv})
	if err != nil || wiring == nil {
		t.Fatalf("BuildAuthWiring(nil ProbeHTTPClient) = (%v, %v), want wiring", wiring, err)
	}
}

// TestBuildAuthWiringAcceptsLoginHTTPClient pins the v0.6.0 login seam
// through the exported surface only: a host supplies its own client for
// OIDC and GitHub login egress (OIDC discovery, JWKS fetches during
// ID-token verification, and the token exchange, plus the GitHub token
// exchange and its user, emails, org-membership, and teams calls) via
// AuthWiringDeps.LoginHTTPClient, and a nil client still builds.
// Connection-test probes never use it. It asserts build tolerance, not
// the request-time fail-closed path: the nil-client fail-closed 503 and
// the one Warn per enabled family (auth.oidc.login_client_missing and
// auth.github.login_client_missing) are pinned core-side by the parent
// login-client tests, not here. LoginHTTPClient is a struct field on
// the AuthWiringDeps alias, not a new top-level name, so it adds no
// name to the pinned surface.
func TestBuildAuthWiringAcceptsLoginHTTPClient(t *testing.T) {
	login := &http.Client{Timeout: 15 * time.Second}
	wiring, err := coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{
		Getenv:          validDEKEnv,
		LoginHTTPClient: login,
	})
	if err != nil || wiring == nil {
		t.Fatalf("BuildAuthWiring(with LoginHTTPClient) = (%v, %v), want wiring", wiring, err)
	}
	wiring, err = coreserve.BuildAuthWiring(coreserve.AuthWiringDeps{Getenv: validDEKEnv})
	if err != nil || wiring == nil {
		t.Fatalf("BuildAuthWiring(nil LoginHTTPClient) = (%v, %v), want wiring", wiring, err)
	}
}

type noopScopedTokenConnector struct{}

func (noopScopedTokenConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, driver.ErrBadConn
}

func (noopScopedTokenConnector) Driver() driver.Driver { return nil }

// TestBuildScopedTokenAuthHTTPClientContract pins the v0.9.5 OIDC bearer
// HTTPClient seam (eshu#11945) through the exported coreserve surface only:
// ScopedTokenDeps.HTTPClient compiles and succeeds when ESHU_AUTH_RESOURCE_URI
// is unset, and fails closed at startup when ESHU_AUTH_RESOURCE_URI is set
// with either a nil DB or a nil HTTPClient.
func TestBuildScopedTokenAuthHTTPClientContract(t *testing.T) {
	ctx := context.Background()
	client := &http.Client{Timeout: 15 * time.Second}
	if _, err := coreserve.BuildScopedTokenAuth(ctx, coreserve.ScopedTokenDeps{
		HTTPClient: client,
		Getenv:     func(string) string { return "" },
	}); err != nil {
		t.Fatalf("BuildScopedTokenAuth(HTTPClient, OIDC off) error = %v", err)
	}

	oidcEnv := func(key string) string {
		if key == "ESHU_AUTH_RESOURCE_URI" {
			return "https://eshu.example.invalid"
		}
		return ""
	}
	if _, err := coreserve.BuildScopedTokenAuth(ctx, coreserve.ScopedTokenDeps{
		HTTPClient: client,
		Getenv:     oidcEnv,
	}); err == nil {
		t.Fatal("BuildScopedTokenAuth(OIDC on, nil DB) error = nil, want fail-closed error")
	}

	db := sql.OpenDB(noopScopedTokenConnector{})
	t.Cleanup(func() { _ = db.Close() })
	if _, err := coreserve.BuildScopedTokenAuth(ctx, coreserve.ScopedTokenDeps{
		DB:     db,
		Getenv: oidcEnv,
	}); err == nil {
		t.Fatal("BuildScopedTokenAuth(OIDC on, nil HTTPClient) error = nil, want fail-closed error")
	}
}

// TestExportedConstructorsAreNilTolerant pins the nil semantics eshu-api
// relies on when a dependency is unwired.
func TestExportedConstructorsAreNilTolerant(t *testing.T) {
	if got := coreserve.NewBrowserSessionResolver(nil, nil); got != nil {
		t.Errorf("NewBrowserSessionResolver(nil DB) = %v, want nil", got)
	}
	if got := coreserve.NewOIDCRateLimiter(func(string) string { return "" }, nil); got != nil {
		t.Errorf("NewOIDCRateLimiter(OIDC off) = %v, want nil", got)
	}
	var db *sql.DB
	store := coreserve.NewGovernanceAuditStore(db, nil, nil)
	if store != nil {
		t.Errorf("NewGovernanceAuditStore(nil DB) = %v, want nil", store)
	}
	if got := coreserve.NewGovernanceAuditAppender(store); got != nil {
		t.Errorf("NewGovernanceAuditAppender(nil store) = %v, want nil", got)
	}
	mode, err := coreserve.LoadAuthBootstrapMode(nil)
	if err != nil || mode != "generated" {
		t.Errorf("LoadAuthBootstrapMode(nil) = %q, %v; want generated, nil", mode, err)
	}
	if _, err := coreserve.LoadAuthBootstrapMode(func(string) string { return "bogus" }); err == nil {
		t.Error("LoadAuthBootstrapMode(bogus) err = nil, want a closed-enum error")
	}
}

// TestValueTypeAliasesResolve pins the value types eshu-api names when it
// maps request and response bodies. Compilation is the assertion.
func TestValueTypeAliasesResolve(t *testing.T) {
	_ = coreserve.SignInPolicy{}
	_ = coreserve.SignInPolicyUpdateRequest{}
	_ = coreserve.AuthContext{}
	_ = coreserve.GovernanceAuditEvent{}
	_ = coreserve.BrowserSessionListItem{}
	_ = coreserve.SetupOwner{}
	_ = coreserve.LocalIdentityPasswordReset{}
	_ = coreserve.SAMLProviderConfig{}
	_ = coreserve.SAMLPrincipal{}
	var _ *coreserve.OIDCRateLimiter
	var _ coreserve.GovernanceAuditSummaryReader = fixtureAuditSummaryReader{}
}

// TestAuthModeNamesAuthContextSource proves an external resolver can set and
// read AuthContext.Mode through coreserve alone, and that the constants carry
// the wire values core's auth chain and audit records use.
func TestAuthModeNamesAuthContextSource(t *testing.T) {
	for mode, want := range map[coreserve.AuthMode]string{
		coreserve.AuthModeShared:         "shared",
		coreserve.AuthModeScoped:         "scoped",
		coreserve.AuthModeBrowserSession: "browser_session",
	} {
		ctx := coreserve.AuthContext{Mode: mode}
		if string(ctx.Mode) != want {
			t.Errorf("AuthContext{Mode: %q}.Mode = %q, want %q", mode, ctx.Mode, want)
		}
	}
}

// fixtureAuditSummaryReader proves an external module can implement
// GovernanceAuditSummaryReader: its Summary method names the return type
// through coreserve.GovernanceAuditSummary alone.
type fixtureAuditSummaryReader struct{}

func (fixtureAuditSummaryReader) Summary(context.Context) (coreserve.GovernanceAuditSummary, error) {
	return coreserve.GovernanceAuditSummary{}, nil
}

// TestNewInstrumentsUsesSharedScope proves a caller-supplied MeterProvider
// yields instruments under the same scope core emits under, so eshu-api and
// core-api produce identical eshu_dp_* series.
func TestNewInstrumentsUsesSharedScope(t *testing.T) {
	if _, err := coreserve.NewInstruments(nil); err == nil {
		t.Fatal("NewInstruments(nil provider) err = nil, want an error")
	}

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := coreserve.NewInstruments(provider)
	if err != nil || instruments == nil {
		t.Fatalf("NewInstruments = (%v, %v), want instruments", instruments, err)
	}
	instruments.FactsEmitted.Add(context.Background(), 1)
	if again, err := coreserve.NewInstruments(provider); err != nil || again == nil {
		t.Fatalf("second NewInstruments on one provider = (%v, %v), want success", again, err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	const wantScope = "eshu/go/data-plane"
	found := false
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != wantScope {
			continue
		}
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_facts_emitted_total" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("eshu_dp_facts_emitted_total not emitted under scope %q; scopes: %+v", wantScope, rm.ScopeMetrics)
	}
}
