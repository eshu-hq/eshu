// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/core/auth"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// AuthWiringDeps carries everything BuildAuthWiring needs. It is identical
// to the shared builder's input. A nil DB still builds every handler and
// the DB-backed routes fail closed at request time (session and login
// routes answer 503, setup routes answer 500, as core-api does). A nil
// Getenv reads as an empty environment. The provider-config keyring is
// resolved from Getenv inside the builder, so no secret-bearing type
// crosses this package. An unset DEK builds nil-keyring wiring that starts
// degraded: provider-config secret writes, TOTP enrollment and verification,
// and DB-backed OIDC/GitHub/SAML provider login fail closed at request time
// until a DEK is configured, while env-file providers keep working.
// A malformed DEK fails the build. ProbeHTTPClient
// (v0.4.0) is used only for provider connection-test probes (OIDC
// discovery/JWKS document fetch, SAML metadata_url fetch, and the GitHub
// API-root GET); login connectors do not use it. The host client owns
// timeout, redirect policy, TLS (it must enforce TLS >= 1.2), and
// dial/SSRF policy, and core uses it exactly as given. A nil
// ProbeHTTPClient disables test-connection/enable, which then fail closed
// with the existing audited 503; core never falls back to
// http.DefaultClient. LoginHTTPClient (v0.6.0) is used only for OIDC and
// GitHub login egress (OIDC discovery, JWKS fetches during ID-token
// verification, and the token exchange, plus the GitHub token exchange and
// its user, emails, org-membership, and teams calls); connection-test
// probes do not use it. The host client owns timeout, redirect policy, TLS
// (it must enforce TLS >= 1.2), and dial/SSRF policy, and core uses it
// exactly as given. A nil LoginHTTPClient disables OIDC and GitHub login,
// which then fail closed (503) while every other route keeps working; core
// never falls back to http.DefaultClient.
type AuthWiringDeps = auth.Deps

// ScopedTokenDeps carries the inputs BuildScopedTokenAuth needs. Every
// field is optional except DB and HTTPClient when ESHU_AUTH_RESOURCE_URI is
// set: OIDC bearer discovery and JWKS fetches use HTTPClient (v0.9.5,
// eshu#11945) and fail closed at startup if DB or HTTPClient is nil, never
// falling back to http.DefaultClient. The host client owns timeout, redirect,
// TLS (>= 1.2), and dial/SSRF policy.
type ScopedTokenDeps = auth.ScopedTokenDeps

// ScopedTokenAuth is the scoped-token resolver chain plus the enforcement
// verdict computed the same way core computes it.
type ScopedTokenAuth = auth.ScopedTokenChain

// BuildAuthWiring builds the auth-family handlers (local identity,
// sessions, setup, sign-in policy, OIDC/SAML/GitHub login, provider list,
// provider-config admin) over the same implementation core-api runs. An
// unset DEK builds nil-keyring wiring with no error: every mode starts
// degraded and secret-backed writes fail closed at request time, the same
// degraded startup core-api has. A malformed DEK fails with "configure
// provider secret keyring" in every mode.
func BuildAuthWiring(deps AuthWiringDeps) (*CoreAuthWiring, error) {
	return auth.BuildWiring(deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// BuildScopedTokenAuth builds the scoped-token resolver chain and the
// enforcement verdict: an API key, a file registry, or an OIDC bearer
// resolver turns enforcement on. A configured-but-broken registry or OIDC
// bearer source is an error, never a silent downgrade.
func BuildScopedTokenAuth(ctx context.Context, deps ScopedTokenDeps) (ScopedTokenAuth, error) {
	return auth.BuildScopedTokenChain(ctx, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// NewBrowserSessionResolver builds the auth-chain browser-session resolver
// over Postgres. It returns nil without a database.
func NewBrowserSessionResolver(db *sql.DB, instruments *Instruments) BrowserSessionResolver {
	return auth.NewBrowserSessionResolver(db, instruments)
}

// NewOIDCRateLimiter builds the OIDC login rate limiter from env, or nil
// when OIDC is off. The budget is per process: each binary keeps its own.
func NewOIDCRateLimiter(getenv func(string) string, instruments *Instruments) *OIDCRateLimiter {
	return auth.NewOIDCRateLimiter(getenv, instruments)
}

// LoadAuthBootstrapMode reads ESHU_AUTH_BOOTSTRAP_MODE through getenv,
// defaulting to "generated" and failing closed outside the closed enum.
func LoadAuthBootstrapMode(getenv func(string) string) (string, error) {
	return auth.LoadBootstrapMode(getenv) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// NewGovernanceAuditStore builds the Postgres governance audit store. It
// returns nil without a database; a nil logger falls back to the process
// default.
func NewGovernanceAuditStore(
	db *sql.DB,
	instruments *Instruments,
	logger *slog.Logger,
) GovernanceAuditSummaryReader {
	return query.CoreGovernanceAuditStore(db, instruments, logger)
}

// NewGovernanceAuditAppender adapts a governance audit store into the
// append surface the auth chain and admin handlers need. A reader without
// append support yields nil, which disables audit recording without
// failing startup.
func NewGovernanceAuditAppender(reader GovernanceAuditSummaryReader) GovernanceAuditAppender {
	return query.CoreGovernanceAuditAppender(reader)
}

// NewInstruments registers the eshu_dp_* instruments on provider under the
// same meter scope core uses, so every binary emits identical series. A nil
// provider is an error; callers that want emission off pass a nil
// *Instruments instead. Traces use the otel global tracer, so the caller's
// global TracerProvider applies. This constructor does not install the
// invariant violation reporter: every runtime main must wire
// invariant.SetViolationReporter(telemetry.InvariantReporter(inst)) after
// building instruments, or invariant violations log without counting on
// eshu_dp_runtime_invariant_violations_total.
func NewInstruments(provider metric.MeterProvider) (*Instruments, error) {
	if provider == nil {
		return nil, errors.New("coreserve: meter provider is required")
	}
	return telemetry.NewInstruments(provider.Meter(telemetry.DefaultSignalName)) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// GovernanceStatusConfigFromEnv loads the redacted governance posture from
// ESHU_GOVERNANCE_* environment values, the way core-api does. Consumers
// MUST derive CoreServeDeps.Governance from it, passing whether a shared
// API token is configured, and MUST NOT leave Governance zero: the zero
// value selects the permissive all-scope admission policy (as for
// local_no_policy), so a binary that omits it admits tenant-bound all-scope
// callers in a multi-tenant mode where core-api refuses them. A nil getenv
// reads as an empty environment.
func GovernanceStatusConfigFromEnv(getenv func(string) string, tokenConfigured bool) GovernanceStatusConfig {
	return query.GovernanceStatusConfigFromEnv(getenv, tokenConfigured)
}

// ContextWithSharedAuthContext (v0.3.0) returns a child context carrying the
// shared admin principal: Mode AuthModeShared, SubjectClass "shared_token",
// and AllScopes, the exact value core's auth middleware injects after a
// correct shared token. It grants that all-scope principal and checks
// nothing itself: the host MUST authenticate the shared token first, or the
// admin routes it guards are open to any caller.
func ContextWithSharedAuthContext(ctx context.Context) context.Context {
	return query.ContextWithSharedAuthContext(ctx)
}

// AuthContextFromContext (v0.3.0) returns the authenticated request
// context, if any, from the one context slot core's middleware and handlers
// share.
func AuthContextFromContext(ctx context.Context) (AuthContext, bool) {
	return query.AuthContextFromContext(ctx)
}

// WrapCoreAuth (v0.9.4) wraps next in core's production authentication
// middleware chain: shared-key, scoped-token, and browser-session resolution
// with the deployment enforcement predicate, governance audit, and governance
// route policy derived from deps.Governance. Public paths (such as /health
// and /readyz) bypass authentication. It is a one-line identity forwarder to
// query.WrapCoreAuth so external hosts guarding standalone mounts run the
// exact same middleware as NewCoreServeMux.
func WrapCoreAuth(next http.Handler, deps CoreServeDeps) http.Handler {
	return query.WrapCoreAuth(next, deps)
}
