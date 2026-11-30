// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package auth owns the one implementation of the auth-family wiring
// that core-api and the versioned go/coreserve module share
// (eshu-hq/eshu#11709): the Postgres-backed adapters for local identity,
// browser sessions, setup, sign-in policy, OIDC, SAML, GitHub login,
// provider configuration, and the scoped-token resolver chain, plus the
// builders that assemble them into a query.CoreAuthWiring.
//
// The package exists because go/internal/query must never import
// secretcrypto (TestNoQueryFileImportsSecretcrypto walks every file under
// it), so the keyring-touching adapters cannot live there. They moved here
// from cmd/core-api unchanged in logic so a second binary can build the
// same wiring without forking handlers.
//
// The exported surface is deliberately small: BuildWiring and Deps,
// BuildScopedTokenChain with ScopedTokenDeps and ScopedTokenChain,
// NewBrowserSessionResolver, NewOIDCRateLimiter, LoadBootstrapMode with the
// BootstrapMode constants, EnvOrEmpty, InstrumentedDB, and
// NewOIDCSessionRefreshWorker. No secretcrypto type appears in any
// signature: BuildWiring resolves the provider-config keyring from
// Deps.Getenv itself and, matching core-api on main, fails when the DEK is
// unset or malformed. Deps.ProbeHTTPClient is the host-supplied HTTP client
// used only for provider connection-test probes (OIDC discovery/JWKS, SAML
// metadata_url, GitHub API root); login connectors never use it, and the
// host client owns timeout, redirect, TLS (>= 1.2), and dial/SSRF policy.
// The first-admin seed stays in cmd/core-api and
// NewOIDCSessionRefreshWorker is for core-api only, so exactly one binary
// runs startup writes and the background refresh.
//
// Every builder is nil-tolerant: a nil database still builds every handler
// and the DB-backed routes fail closed at request time (session and login
// routes answer 503, setup routes answer 500, as core-api does on main), a
// nil Getenv reads as an empty environment, a nil Logger falls back to
// the process default, and a nil ProbeHTTPClient disables provider-config
// test-connection/enable (audited 503) while every other route keeps
// working — core never falls back to http.DefaultClient for probes.
// Telemetry is carried over unchanged:
// store spans come from the otel global tracer (so the caller's global
// TracerProvider applies) and metrics from the injected
// telemetry.Instruments; nil instruments turn emission off.
//
// No-observability-change: pure relocation, no new metric, span, log key,
// status field, env var, queue, worker, lease, or runtime knob.
package auth
