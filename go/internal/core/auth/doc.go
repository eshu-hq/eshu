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
// BootstrapMode constants, LoadSetupTokenVerifier with SetupTokenEnv /
// SetupTokenFileEnv, EnvOrEmpty, InstrumentedDB, and
// NewOIDCSessionRefreshWorker. No secretcrypto type appears in any
// signature: BuildWiring resolves the provider-config keyring from
// Deps.Getenv itself, building a nil keyring when the DEK is unset (every
// mode starts; secret writes fail closed at request time) and failing when
// the DEK is malformed. Deps.ProbeHTTPClient is the host-supplied HTTP client
// used only for provider connection-test probes (OIDC discovery/JWKS, SAML
// metadata_url, GitHub API root); login connectors never use it.
// Deps.LoginHTTPClient is the separate host-supplied client used only for
// OIDC and GitHub login egress (discovery, JWKS, token exchange, and the
// GitHub identity calls); connection-test probes never use it.
// ScopedTokenDeps.HTTPClient is the host-supplied client used only for
// OIDC bearer discovery and JWKS fetches when ESHU_AUTH_RESOURCE_URI is
// configured. For all three clients the host owns timeout, redirect, TLS
// (>= 1.2), and dial/SSRF policy, and core uses each client exactly as
// given.
// The first-admin seed stays in cmd/core-api and
// NewOIDCSessionRefreshWorker is for core-api only, so exactly one binary
// runs startup writes and the background refresh.
//
// Every builder is nil-tolerant: a nil database still builds every handler
// and the DB-backed routes fail closed at request time (session and login
// routes answer 503, setup routes answer 500, as core-api does on main), a
// nil Getenv reads as an empty environment, a nil Logger falls back to
// the process default, a nil ProbeHTTPClient disables provider-config
// test-connection/enable (audited 503), a nil LoginHTTPClient
// disables OIDC and GitHub login (503, with one operator Warn per family)
// while every other route keeps working, and a nil ScopedTokenDeps.HTTPClient
// fails BuildScopedTokenChain closed when OIDC bearer is configured — core
// never falls back to http.DefaultClient for probes, login, or bearer
// verification. BuildScopedTokenChain also wires WithTelemetry on the
// Postgres identity resolver so identity-store outages increment
// eshu_dp_auth_identity_store_unavailable_total and log on the host logger.
// Store telemetry is carried over unchanged: spans come from the otel
// global tracer (so the caller's global TracerProvider applies) and
// metrics from the injected telemetry.Instruments; nil instruments turn
// emission off. The one signal added with the login seam is that Warn, so
// a host that omits the client sees why its login routes answer 503.
package auth
