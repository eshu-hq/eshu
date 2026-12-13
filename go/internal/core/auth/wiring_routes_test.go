// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import "net/http"

// nilDatabaseAuthRoute is one auth route the CoreAuthWiring serves and the
// status it answers when BuildWiring has no database. Path parameters carry
// placeholder values; the handlers fail before resolving them.
type nilDatabaseAuthRoute struct {
	method string
	path   string
	status int
	// why names the failure mode so a changed status is read against the
	// contract instead of silently re-baselined.
	why string
}

// nilDatabaseAuthRoutes is every route registered by the auth-family handlers
// in package query (serve.go CoreAuthWiring), probed against a nil-DB wiring
// with a valid DEK. All 59 answered identically on the pre-move core-api
// wiring (buildCoreAuthWiring in cmd/core-api). Setup routes answer 500
// because newCorePostgresSetupAdapter returns a non-nil adapter around a nil
// DB, so the failure surfaces at query time; every other DB-backed route
// answers 503 from its unwired-store guard.
var nilDatabaseAuthRoutes = []nilDatabaseAuthRoute{
	{http.MethodGet, "/api/v0/auth/setup-state", http.StatusInternalServerError, "setup adapter wraps a nil DB, fails at query time"},
	{http.MethodPost, "/api/v0/auth/setup/admin", http.StatusInternalServerError, "setup adapter wraps a nil DB, fails at query time"},
	{http.MethodPost, "/api/v0/auth/setup/claim", http.StatusInternalServerError, "setup adapter wraps a nil DB, fails at query time"},
	{http.MethodPost, "/api/v0/auth/setup/mfa", http.StatusInternalServerError, "setup adapter wraps a nil DB, fails at query time"},
	{http.MethodGet, "/api/v0/auth/admin/api-tokens", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/audit/events", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/audit/summary", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/idp-group-mappings", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/idp-group-mappings", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodDelete, "/api/v0/auth/admin/idp-group-mappings/m1", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/idp-providers", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/provider-configs", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/provider-configs", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/provider-configs/pc1", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/provider-configs/pc1", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/provider-configs/pc1/disable", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/provider-configs/pc1/enable", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/provider-configs/pc1/revert", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/provider-configs/pc1/revisions", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/role-assignments", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/role-assignments", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/admin/role-assignments/revoke", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/roles", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/admin/sign-in-policy", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPatch, "/api/v0/auth/admin/sign-in-policy", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodDelete, "/api/v0/auth/browser-session", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/browser-session", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPatch, "/api/v0/auth/browser-session/context", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/github/callback", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/github/login", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/api-tokens", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/api-tokens/tok1/revoke", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/api-tokens/tok1/rotate", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/bootstrap", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/break-glass", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/break-glass/session", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/local/invitations", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/invitations", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/invitations/accept", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/invitations/inv1/revoke", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/login", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/mfa/totp/begin", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/mfa/totp/confirm", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/password/rotate", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/users/u1/disable", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/users/u1/mfa-reset", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/local/users/u1/password", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/oidc/callback", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/oidc/login", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodPost, "/api/v0/auth/saml/providers/p1/acs", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/saml/providers/p1/login", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/saml/providers/p1/metadata", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/sessions", http.StatusServiceUnavailable, "store unwired, fails closed"},
	{http.MethodGet, "/api/v0/auth/providers", http.StatusOK, "static or posture response, reads no store"},
	{http.MethodGet, "/api/v0/auth/sign-in-policy", http.StatusOK, "static or posture response, reads no store"},
	{http.MethodGet, "/api/v0/auth/browser-session", http.StatusUnauthorized, "no credential presented, rejected before any store read"},
	{http.MethodGet, "/api/v0/auth/local/api-tokens", http.StatusUnauthorized, "no credential presented, rejected before any store read"},
	{http.MethodGet, "/api/v0/auth/profile", http.StatusUnauthorized, "no credential presented, rejected before any store read"},
	{http.MethodPost, "/api/v0/auth/setup/complete", http.StatusUnauthorized, "no credential presented, rejected before any store read"},
	{http.MethodPost, "/api/v0/auth/admin/provider-configs/pc1/test-connection", http.StatusForbidden, "all-scope admin scope gate rejects before any store read"},
}
