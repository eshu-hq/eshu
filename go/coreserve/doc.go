// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coreserve is the versioned shared auth serving library
// (eshu-hq/eshu#11618): the serving seam of package query
// (CoreServeDeps, CoreAuthWiring, NewCoreServeMux) re-exported under
// module github.com/eshu-hq/eshu/go/coreserve so exactly one binary
// computes a given auth family while eshu-api and core-api converge on
// the same pinned implementation during the transition.
//
// Every exported name is a type alias (identity-preserving, no conversion
// layer, no copied query tree) or a one-line forwarder, with no logic of
// its own: fixture Store implementations written against this package
// satisfy the underlying query interfaces directly. NewCoreServeMux
// delegates to query.NewCoreServeMux; this package adds no middleware, no
// routes, and no runtime path of its own.
//
// The surface splits across six files: coreserve.go carries the serving
// seam (CoreServeDeps, CoreAuthWiring, NewCoreServeMux), types.go carries
// the provider, field, and value-type aliases an external binary needs to
// populate the seam without importing package query (v0.2.0 adds AuthMode
// and its constants for AuthContext.Mode), handlers.go carries
// the auth-family handler aliases naming every CoreAuthWiring field,
// cookie.go (v0.2.0) carries the cookie-secure constants and
// ValidateCookieSecureMode, and auth.go (v0.2.0) carries the builders that let an external binary mount
// the authed routes without forking handlers: BuildAuthWiring,
// BuildScopedTokenAuth, NewBrowserSessionResolver, NewOIDCRateLimiter,
// LoadAuthBootstrapMode, NewGovernanceAuditStore,
// NewGovernanceAuditAppender, NewInstruments, and GovernanceStatusConfigFromEnv. The builders forward to
// go/internal/core/auth, the one implementation core-api also runs.
// postgres.go (next minor tag, pending; no tag is cut for this change)
// carries NewBoundedConnector, a one-line forwarder over core's bounded
// Postgres connector (internal/storage/postgres/boundederr), the same
// wrapper core's writer pool uses: inner must yield pgx stdlib
// connections, a nil logger uses slog.Default, and the driver error stays
// behind Unwrap while the caller sees one fixed text per failure class.
// The caller owns DSN parsing and pool sizing.
//
// Governance posture: consumers must derive CoreServeDeps.Governance from
// GovernanceStatusConfigFromEnv, as core-api does, and not leave it zero. The
// zero value selects the permissive all-scope admission policy, so a binary
// that omits it admits tenant-bound all-scope bearers in a multi-tenant mode
// where core-api refuses them.
//
// Secret boundary: no secretcrypto type appears in the exported surface.
// The provider-config keyring is resolved inside go/internal/core/auth
// from AuthWiringDeps.Getenv (the module links secretcrypto
// transitively). An unset or malformed DEK fails BuildAuthWiring, the
// same startup failure core-api has.
//
// v0.2.0 surface limits: component.Policy, status.AnswerNarrationStatus,
// APIRouter, and the ExtraMounts hook are deliberately NOT re-exported.
// External callers leave ComponentPolicy, NarrationPosture, and
// ExtraMounts zero (nil/empty), which the underlying mux already treats
// as safe no-op defaults. The first-admin seed and the OIDC session
// refresh worker are not exported either: exactly one binary, core-api,
// runs startup writes and the background refresh. Widening the surface
// needs a follow-up version, not a local fork.
//
// Per-process behavior: the OIDC rate limiter keeps one budget per
// binary, and traces use the otel global tracer, so the caller's global
// TracerProvider applies. NewInstruments registers under the same meter
// scope core uses, so both binaries produce identical eshu_dp_* series.
//
// Module discipline: this directory is its own module
// (github.com/eshu-hq/eshu/go/coreserve) with no replace directives; the
// parent require pins the Leaf A merge-commit pseudo-version (no parent
// go/v* tag is ever cut), and consumers pin the go/coreserve/vX.Y.Z tag,
// never a pseudo-versioned fork. The parent module
// resolves go/apilib through a replace that dependents never see, so this
// module requires the go/apilib tag whose tree matches the pinned parent
// commit; minimal version selection carries that floor to every consumer.
//
// Observability: pure delegation. This package defines no new metric,
// span, log, status field, env var, queue, worker, lease, batch, runtime
// knob, or graph query. Operators keep diagnosing the auth family through
// the existing core-api query handler spans and /readyz probe. A pool
// opened over NewBoundedConnector emits core's existing
// postgres.store.error record, once per bounded failure, on the logger
// the caller passes, except a caller-canceled request, which logs
// nothing. Timeouts and SQLSTATE class 22 and 23 errors log at WARN; the
// rest log at ERROR. That record keeps the driver detail the client text
// drops.
package coreserve
