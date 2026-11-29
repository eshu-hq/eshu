// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query //nolint:dirgate // #6818 move 4b: root auth surface (aliases, forwarders, route policies, handler wiring) stays in package query; moving it into auth/ strands root handler callers and turns this rename into a root-surface relocation, which is a separate follow-up.

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/auth/session"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// publicHTTPPaths lists routes that bypass authentication.
var publicHTTPPaths = map[string]bool{
	"/health":                                true,
	"/healthz":                               true,
	"/readyz":                                true,
	"/metrics":                               true,
	"/admin/status":                          true,
	"/api/v0/health":                         true,
	"/api/v0/docs":                           true,
	"/api/v0/openapi.json":                   true,
	"/api/v0/redoc":                          true,
	"/api/v0/auth/local/login":               true,
	"/api/v0/auth/local/invitations/accept":  true,
	"/api/v0/auth/local/break-glass/session": true,
	// Self-service forced password rotation (issue #4976): a
	// must-change-password credential (the ESHU_ADMIN_USERNAME/PASSWORD
	// [_FILE]-seeded bootstrap admin) never has a session, so this route must
	// bypass AuthMiddleware and rely entirely on RotateLocalIdentityPassword's
	// own current-password (and MFA, when the account has an active factor)
	// re-proof, exactly like /api/v0/auth/local/login above.
	"/api/v0/auth/local/password/rotate": true,
	// First-run setup wizard (#4965): a fresh deployment has no session,
	// bearer token, or prior credential, so these routes must bypass
	// AuthMiddleware and rely entirely on their own bootstrap-credential
	// proof (SetupStore.VerifyBootstrapCredential) plus the permanent
	// SetupStore.SetupNeeded seal check every mutating route re-runs.
	"/api/v0/auth/setup-state": true,
	"/api/v0/auth/setup/claim": true,
	"/api/v0/auth/setup/admin": true,
	"/api/v0/auth/setup/mfa":   true,
}

// AuthMode names the source of an authenticated request context. The type and
// its constants live in auth so a handler-family subpackage can read the
// auth context without importing this package. AuthMode has no methods, so this
// alias costs callers nothing.
type AuthMode = auth.AuthMode

// Compatibility constants preserve this package's public contract.
const (
	// AuthModeShared identifies the legacy shared bearer-token path.
	AuthModeShared = auth.AuthModeShared
	// AuthModeScoped identifies a token resolved through the scoped registry.
	AuthModeScoped = auth.AuthModeScoped
	// AuthModeBrowserSession identifies a server-managed dashboard session.
	AuthModeBrowserSession = auth.AuthModeBrowserSession
)

// Compatibility constants preserve this package's public contract. The
// cookie names live in session (#6642, moved from queryauth by #6818) so a
// handler-family subpackage can name them without importing this package;
// see session for the doc comments.
const (
	BrowserSessionCookieName             = session.BrowserSessionCookieName
	BrowserSessionCSRFCookieName         = session.BrowserSessionCSRFCookieName
	BrowserSessionCookieNameInsecure     = session.BrowserSessionCookieNameInsecure
	BrowserSessionCSRFCookieNameInsecure = session.BrowserSessionCSRFCookieNameInsecure
	// BrowserSessionCSRFHeaderName is required on unsafe dashboard session
	// requests. Not part of the #6642 hoist: only this package's own
	// tryBrowserSessionAuth reads it.
	BrowserSessionCSRFHeaderName = "X-Eshu-CSRF"
)

// ErrBrowserSessionCSRFInvalid identifies a failed CSRF proof for a browser
// session. It lets middleware return 403 instead of treating the caller as
// unauthenticated when a session exists but the request is unsafe.
var ErrBrowserSessionCSRFInvalid = errors.New("browser session csrf token invalid")

// ErrBrowserSessionRefreshRequired identifies an OIDC-backed browser session
// whose external-provider proof exceeded the configured staleness window.
var ErrBrowserSessionRefreshRequired = errors.New("browser session refresh required")

// AuthContext carries request-scoped authorization bounds for query handlers.
// It lives in auth; this alias keeps every existing reference working,
// including the ones in internal/oidcbearer, internal/scopedtoken and
// internal/ask/engine that name it as query.AuthContext. AuthContext has no
// methods, so the alias is complete.
type AuthContext = auth.AuthContext

// ScopedTokenResolver lives in auth (D13, #9669); this alias keeps the
// middleware, the resolver chain, and every dest consumer compiling
// against the identical interface.
type ScopedTokenResolver = auth.ScopedTokenResolver

// BrowserSessionResolver lives in auth (D13, #9669); this alias keeps the
// middleware and every dest consumer compiling against the identical
// interface.
type BrowserSessionResolver = auth.BrowserSessionResolver

// GovernanceAuditAppender records validation-safe governance audit events.
// It lives in auth (#6642) so a handler-family subpackage can accept an
// audit appender without importing this package.
type GovernanceAuditAppender = auth.GovernanceAuditAppender

// AuthContextFromContext returns the authenticated request context, if any.
func AuthContextFromContext(ctx context.Context) (AuthContext, bool) {
	return auth.AuthContextFromContext(ctx)
}

// ContextWithAuthContext returns a child context carrying authorization bounds.
//
// This forwards rather than storing under a local key, and that is the whole
// point: the key has exactly one definition, in auth, so middleware here
// and a handler family there read and write the same context slot.
func ContextWithAuthContext(ctx context.Context, authCtx AuthContext) context.Context {
	return auth.ContextWithAuthContext(ctx, authCtx)
}

// ContextWithSharedAuthContext returns a child context carrying the shared
// admin bearer principal: Mode AuthModeShared, SubjectClass "shared_token",
// and AllScopes. It is the exact value authMiddleware injects after a correct
// shared token, so a host that authenticates the shared token itself injects
// the same principal core does.
func ContextWithSharedAuthContext(ctx context.Context) context.Context {
	return ContextWithAuthContext(ctx, sharedAuthContext())
}

func authMiddleware(
	token string,
	resolver ScopedTokenResolver,
	sessionResolver BrowserSessionResolver,
	next http.Handler,
	audit GovernanceAuditAppender,
	authEnforcementConfigured bool,
	oauthChallenge OAuthChallengePolicy,
) http.Handler {
	return authMiddlewareWithAllowedReadAudit(
		token, resolver, sessionResolver, next, audit,
		BrowserSessionRoutePolicy{}, authEnforcementConfigured, oauthChallenge, nil,
	)
}

func authMiddlewareWithRoutePolicy(
	token string,
	resolver ScopedTokenResolver,
	sessionResolver BrowserSessionResolver,
	next http.Handler,
	audit GovernanceAuditAppender,
	policy BrowserSessionRoutePolicy,
	authEnforcementConfigured bool,
	oauthChallenge OAuthChallengePolicy,
	allowedAudit GovernanceAuditAppender,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Public paths: skip auth.
		if publicHTTPRoute(r) {
			next.ServeHTTP(w, r)
			return
		}

		authorization := r.Header.Get("Authorization")
		if strings.TrimSpace(authorization) == "" {
			if sessionResolver != nil {
				if tryBrowserSessionAuth(w, r, sessionResolver, next, audit, policy) {
					return
				}
			}
			// Dev-mode open reads apply only when NO explicit auth source is
			// configured. authEnforcementConfigured is the wiring-time
			// predicate (shared key OR scoped-token file OR OIDC bearer
			// audience); it deliberately EXCLUDES the always-wired Postgres
			// identity resolver and the browser-session resolver, both
			// unconditional in production. Counting either would make this
			// constant-true and 401 the documented demo-open reads. The
			// cookie path above self-enforces before this branch, so a
			// cookieless headerless request in the open posture stays open.
			// See the *AndEnforcement constructors and cmd/api +
			// cmd/mcp-server wiring.
			if !authEnforcementConfigured {
				next.ServeHTTP(w, r)
				return
			}
			// Row 1 (issue #5163 decision table): a credential-less request
			// denied under an enforcing posture is exactly the client that
			// should be steered to the RFC 9728 discovery document, so attach
			// the OAuth challenge (a nil policy leaves r unchanged and the 401
			// byte-identical to today).
			recordReadAuthorizationDenied(r, audit)
			unauthorizedResponse(w, requestWithOAuthChallenge(r, oauthChallenge))
			return
		}

		scheme, credentials, found := strings.Cut(authorization, " ")
		if !found || strings.ToLower(strings.TrimSpace(scheme)) != "bearer" {
			// Row 8: a non-Bearer scheme is not a recognized issued token, so
			// augment (a browser sending a cookie never reaches here — the
			// cookie path self-enforces above).
			recordReadAuthorizationDenied(r, audit)
			unauthorizedResponse(w, requestWithOAuthChallenge(r, oauthChallenge))
			return
		}

		credentials = strings.TrimSpace(credentials)
		if credentials == "" {
			// Row 8: an empty Bearer credential is not a recognized issued
			// token, so augment.
			recordReadAuthorizationDenied(r, audit)
			unauthorizedResponse(w, requestWithOAuthChallenge(r, oauthChallenge))
			return
		}

		if resolver != nil {
			authCtx, ok, err := resolver.ResolveScopedToken(r.Context(), credentials)
			if err != nil {
				// Rows 5/6/7/11: augment ONLY when the resolver signals the
				// credential was never a recognized issued token
				// (ErrBearerCredentialUnrecognized — a JWT whose issuer is not
				// in the active snapshot, or a pre-verify unparseable JWT). A
				// post-match denial (expired, bad signature, wrong audience,
				// malformed verified claims, no grants) or an infra error stays
				// bare: that credential WAS understood, so pointing it at
				// discovery is noise, and a bare 401 on an infra error is the
				// fail-safe against anthropics/claude-code#59467. The one
				// infra error that is not a 401 is an unreachable identity
				// store (below, #7586): a 503 carries no OAuth challenge
				// either, so the fail-safe still holds.
				if errors.Is(err, querycontract.ErrIdentityStoreUnavailable) {
					// #7586: the identity store could not answer, so the
					// credential was never judged. Say so with a retryable 503
					// instead of a 401 that reads as a credential problem. No
					// OAuth challenge: nothing about the credential is wrong,
					// and the handler never runs, so this fails closed.
					recordReadAuthorizationUnavailable(r, audit, identityStoreUnavailableReason)
					querycontract.WriteIdentityStoreUnavailable(w, r)
					return
				}
				recordBearerResolutionDenied(r, audit, err)
				if errors.Is(err, ErrBearerCredentialUnrecognized) {
					r = requestWithOAuthChallenge(r, oauthChallenge)
				}
				unauthorizedResponse(w, r)
				return
			}
			if ok {
				authCtx = normalizeAuthContext(authCtx)
				// #6450 residual item 1: allowlist membership used to be the
				// whole bearer gate, so a bearer carrying AllScopes entered
				// every grant-bound route with its grant predicate inert and
				// read every tenant's rows. scopedBearerRouteDenialReason now
				// holds it to the same route policy the cookie session branch
				// below applies, and says which of the two refusals it is so
				// the audit row is actionable.
				if authCtx.Mode == AuthModeScoped {
					if reason := scopedBearerRouteDenialReason(r, authCtx, policy); reason != "" {
						recordScopedRouteAuthorizationDeniedWithReason(r, audit, authCtx, reason)
						scopedRouteDeniedResponse(w, r)
						return
					}
				}
				// F-9 (#5170): record the ALLOWED decision for this scoped-token
				// or OIDC-bearer read, immediately before dispatch, mirroring the
				// denial recording above. recordScopedReadAuthorized no-ops when
				// allowedAudit is nil (every caller except the mcp-server
				// transport middleware), so this is byte-identical to today for
				// every other constructor.
				recordScopedReadAuthorized(r, allowedAudit, authCtx)
				next.ServeHTTP(w, r.WithContext(ContextWithAuthContext(r.Context(), authCtx)))
				return
			}
		}

		if token == "" || !constantTimeEqual(credentials, token) {
			// Row 9: the credential matched no resolver and is not the shared
			// token — an unrecognized opaque (or IdP-less JWT-shaped)
			// credential — so augment. A correct shared token never reaches
			// here; it matches and serves below. (Documented residual
			// #59467 risk: a client that presents a genuinely invalid token
			// still gets steered to discovery here, but that client had no
			// working credential anyway.)
			recordReadAuthorizationDenied(r, audit)
			unauthorizedResponse(w, requestWithOAuthChallenge(r, oauthChallenge))
			return
		}

		next.ServeHTTP(w, r.WithContext(ContextWithSharedAuthContext(r.Context())))
	})
}

func tryBrowserSessionAuth(
	w http.ResponseWriter,
	r *http.Request,
	resolver BrowserSessionResolver,
	next http.Handler,
	audit GovernanceAuditAppender,
	policy BrowserSessionRoutePolicy,
) bool {
	sessionValue, ok := browserSessionCookieValue(r)
	if !ok {
		return false
	}
	requireCSRF := browserSessionRequiresCSRF(r.Method)
	csrfToken := strings.TrimSpace(r.Header.Get(BrowserSessionCSRFHeaderName))
	authCtx, ok, err := resolver.ResolveBrowserSession(
		r.Context(),
		BrowserSessionSecretHash(sessionValue),
		BrowserSessionSecretHash(csrfToken),
		requireCSRF,
		time.Now().UTC(),
	)
	if errors.Is(err, ErrBrowserSessionCSRFInvalid) {
		recordReadAuthorizationDenied(r, audit)
		csrfDeniedResponse(w, r)
		return true
	}
	if errors.Is(err, ErrBrowserSessionRefreshRequired) {
		recordReadAuthorizationDeniedWithReason(r, audit, "oidc_session_reauth_required")
		unauthorizedResponse(w, r)
		return true
	}
	if err != nil || !ok {
		recordReadAuthorizationDenied(r, audit)
		unauthorizedResponse(w, r)
		return true
	}
	authCtx = normalizeBrowserSessionAuthContext(authCtx)
	if authCtx.Mode == AuthModeBrowserSession {
		if reason := browserSessionRouteDenialReason(r, authCtx, policy); reason != "" {
			recordScopedRouteAuthorizationDeniedWithReason(r, audit, authCtx, reason)
			scopedRouteDeniedResponse(w, r)
			return true
		}
	}
	next.ServeHTTP(w, r.WithContext(ContextWithAuthContext(r.Context(), authCtx)))
	return true
}

func browserSessionRequiresCSRF(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	default:
		return true
	}
}

// BrowserSessionSecretHash returns the durable hash for a session or CSRF
// secret. It lives in session (#6642, moved from queryauth by #6818); this
// forwarder keeps every existing call site unchanged.
func BrowserSessionSecretHash(secret string) string {
	return session.BrowserSessionSecretHash(secret)
}

// normalizeBrowserSessionAuthContext forwards to
// session.NormalizeBrowserSessionAuthContext. The implementation moved
// there for #6642 so a handler-family subpackage can normalize a browser
// session's auth context without importing this package.
func normalizeBrowserSessionAuthContext(authCtx AuthContext) AuthContext {
	return session.NormalizeBrowserSessionAuthContext(authCtx)
}

func sharedAuthContext() AuthContext {
	return AuthContext{
		Mode:         AuthModeShared,
		SubjectClass: "shared_token",
		AllScopes:    true,
	}
}

// normalizeAuthContext forwards to auth.NormalizeAuthContext. The
// implementation moved there for #6060 lane A so the supply-chain hub can
// normalize without importing this package; every existing caller keeps its
// exact behavior through this wrapper.
func normalizeAuthContext(authCtx AuthContext) AuthContext {
	return auth.NormalizeAuthContext(authCtx)
}

func cleanedAuthStrings(values []string) []string {
	return auth.CleanedStrings(values)
}

// constantTimeEqual compares two strings in constant time to prevent timing attacks.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// unauthorizedResponse writes a 401 JSON error response, including the
// OAuth-challenge-aware WWW-Authenticate header. It lives in querycontract
// (#6642) as WriteUnauthorized, body byte-for-byte preserved; this forwarder
// keeps every existing root call site (across browser_session_handler.go,
// saml_handler.go, profile_handler.go and browser_session_list.go)
// unchanged; the local/ leaf calls querycontract.WriteUnauthorized directly
// (#6642).
func unauthorizedResponse(w http.ResponseWriter, r *http.Request) {
	querycontract.WriteUnauthorized(w, r)
}

// scopedRouteDeniedResponse writes the route-admission 403 for both refusal
// paths -- the scoped-bearer branch and the browser-session branch of
// authMiddlewareWithRoutePolicy. It marks the route-denial signal first, so an
// observer that installed one (go/internal/mcp's transport wrapper, via
// WithScopedRouteDenialSignal) can tell this authorization refusal apart from
// an authentication failure carrying the same status code. Marking here rather
// than at each call site is deliberate: the mark and the response cannot then
// disagree about what the caller received.
func scopedRouteDeniedResponse(w http.ResponseWriter, r *http.Request) {
	markScopedRouteDenied(r.Context())
	const message = "scoped authorization is not yet enabled for this route"
	if querycontract.AcceptsEnvelope(r) {
		WriteJSON(w, http.StatusForbidden, ResponseEnvelope{Error: &ErrorEnvelope{
			Code:          ErrorCodePermissionDenied,
			Message:       message,
			CorrelationID: documentationCorrelationID(r),
		}})
		return
	}
	WriteJSON(w, http.StatusForbidden, map[string]string{
		"error_code":     string(ErrorCodePermissionDenied),
		"message":        message,
		"correlation_id": documentationCorrelationID(r),
	})
}

func csrfDeniedResponse(w http.ResponseWriter, r *http.Request) {
	const message = "csrf token is required for browser session requests"
	if querycontract.AcceptsEnvelope(r) {
		WriteJSON(w, http.StatusForbidden, ResponseEnvelope{Error: &ErrorEnvelope{
			Code:          ErrorCodePermissionDenied,
			Message:       message,
			CorrelationID: documentationCorrelationID(r),
		}})
		return
	}
	WriteJSON(w, http.StatusForbidden, map[string]string{
		"error_code":     string(ErrorCodePermissionDenied),
		"message":        message,
		"correlation_id": documentationCorrelationID(r),
	})
}
