// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/samlauth"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Auth-safe provider and CoreServeDeps field-type aliases (v0.1.0): the
// store interfaces and value types an external binary needs to populate
// CoreServeDeps and CoreAuthWiring without importing package query
// directly. Identity aliases only: a Store implemented against these
// names satisfies the underlying query interfaces method-for-method.
type (
	// AuthProviderItem is one login provider safe to expose
	// pre-authentication (opaque config ID, generic label, protocol
	// kind — no secrets, domains, or metadata URLs).
	AuthProviderItem = query.AuthProviderItem
	// AuthProviderStore lists the configured interactive login
	// providers scoped to one tenant.
	AuthProviderStore = query.AuthProviderStore
	// SignInPolicyReadStore is the read surface for tenant sign-in
	// policy backing AuthProviderListHandler.Policy. Nil is safe
	// (local_login_offered defaults to true).
	SignInPolicyReadStore = query.SignInPolicyReadStore

	// GraphQuery is the concurrent-safe read-only graph traversal
	// surface backing CoreServeDeps.Graph.
	GraphQuery = query.GraphQuery
	// QueryProfile names the query runtime profile
	// (CoreServeDeps.Profile).
	QueryProfile = query.QueryProfile
	// ScopedTokenResolver chains the scoped-token resolvers
	// (CoreServeDeps.ScopedTokenResolver).
	ScopedTokenResolver = query.ScopedTokenResolver
	// BrowserSessionResolver resolves server-managed dashboard
	// sessions (CoreServeDeps.BrowserSessionResolver).
	BrowserSessionResolver = query.BrowserSessionResolver
	// GovernanceStatusConfig carries the hosted-governance posture
	// for authz decisions (CoreServeDeps.Governance).
	GovernanceStatusConfig = query.GovernanceStatusConfig
	// GovernanceAuditAppender appends read-authorization audit
	// events (CoreServeDeps.GovernanceAudit).
	GovernanceAuditAppender = query.GovernanceAuditAppender
	// GraphBackend names the configured graph backend
	// (CoreServeDeps.GraphBackend).
	GraphBackend = query.GraphBackend
	// CookieSecureMode selects the Secure attribute mode for
	// session cookies (CoreServeDeps.CookieSecure).
	CookieSecureMode = query.CookieSecureMode
	// MetricsTimeSeriesSource is the prebuilt Prometheus/Mimir
	// time-series source (CoreServeDeps.Metrics).
	MetricsTimeSeriesSource = query.MetricsTimeSeriesSource
)

// Value-type and builder-input aliases (v0.2.0): the request, response, and
// audit value types an external binary names when it maps auth-family
// bodies, plus the telemetry and audit-reader types the auth builders
// take. Identity aliases over the query-level names, not the postgres
// structs behind them.
type (
	// SignInPolicy is the tenant sign-in policy value.
	SignInPolicy = query.SignInPolicy
	// SignInPolicyUpdateRequest is the sign-in policy mutation body.
	SignInPolicyUpdateRequest = query.SignInPolicyUpdateRequest
	// AuthContext is the authenticated request context a resolver
	// returns (BrowserSessionResolver, ScopedTokenResolver).
	AuthContext = query.AuthContext
	// AuthMode names the source of an AuthContext (AuthContext.Mode).
	AuthMode = query.AuthMode
	// BrowserSessionListItem is one metadata-only browser session row
	// served by BrowserSessionListHandler.
	BrowserSessionListItem = query.BrowserSessionListItem
	// SetupOwner is the first-run setup wizard owner value.
	SetupOwner = query.SetupOwner
	// LocalIdentityPasswordReset is the local-identity password-reset
	// value.
	LocalIdentityPasswordReset = query.LocalIdentityPasswordReset
	// SAMLProviderConfig is the SAML provider configuration value.
	SAMLProviderConfig = query.SAMLProviderConfig
	// SAMLPrincipal is the authenticated SAML assertion principal.
	SAMLPrincipal = samlauth.Principal
	// GovernanceAuditEvent is one validation-safe governance audit
	// event.
	GovernanceAuditEvent = governanceaudit.Event
	// GovernanceAuditSummaryReader reads governance audit summaries
	// and, when the store supports it, appends events
	// (AuthWiringDeps.GovernanceAudit).
	GovernanceAuditSummaryReader = query.GovernanceAuditSummaryReader
	// GovernanceAuditSummary is the value GovernanceAuditSummaryReader's
	// Summary method returns, so an external module can implement or
	// consume the reader.
	GovernanceAuditSummary = governanceaudit.Summary
	// OIDCRateLimiter is the per-process OIDC login rate limiter.
	OIDCRateLimiter = query.OIDCRateLimiter
	// Instruments is the OTEL instrument set behind the eshu_dp_*
	// series. A nil *Instruments is valid and turns emission off.
	Instruments = telemetry.Instruments
)

// AuthMode values (v0.2.0): the AuthContext.Mode an external resolver sets
// and an external handler reads, with the wire values core records.
const (
	// AuthModeShared identifies the legacy shared bearer-token path.
	AuthModeShared = query.AuthModeShared
	// AuthModeScoped identifies a token resolved through the scoped registry.
	AuthModeScoped = query.AuthModeScoped
	// AuthModeBrowserSession identifies a server-managed dashboard session.
	AuthModeBrowserSession = query.AuthModeBrowserSession
)

// GraphBackend values (v0.8.0): the configured graph backend behind
// CoreServeDeps.GraphBackend and CodeGraph.Backend, with the wire values
// core records. The type itself is already aliased beside GraphQuery; the
// constants were not.
const (
	// GraphBackendNeo4j selects the Neo4j compatibility adapter.
	GraphBackendNeo4j = query.GraphBackendNeo4j
	// GraphBackendNornicDB selects the NornicDB adapter (the default when
	// ESHU_GRAPH_BACKEND is empty).
	GraphBackendNornicDB = query.GraphBackendNornicDB
)
