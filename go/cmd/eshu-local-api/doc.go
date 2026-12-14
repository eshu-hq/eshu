// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-api binary, which serves the Eshu HTTP query and
// admin surface backed by the configured graph backend and Postgres content
// store. `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER=hash` or `local_hash` explicitly
// forces deterministic no-network local semantic/hybrid retrieval from ready
// persisted vector rows over active curated search documents. `auto_hash`
// selects one governed search_documents provider profile when configured and
// otherwise falls back to local hash query embeddings.
// `ESHU_SAML_PROVIDERS_JSON` or `ESHU_AUTH_SAML_ENABLED=true` (DB-backed
// providers only; `false` disables SAML even with the JSON set) enables SAML
// service-provider metadata,
// login, and ACS routes using IdP metadata loaded from a private environment
// handle and hash-only request/replay/session storage.
// `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE` optionally names a JSON or YAML
// document of GitHub, OIDC, or SAML providers that startup reconciles into
// active DB-backed provider configs (see go/internal/auth/declarative);
// unset keeps the deployment in local-user mode.
//
// When invoked with --version or -v, it prints the embedded application
// version through the test-covered printAPIVersionFlag helper and exits before
// runtime setup. Otherwise the binary boots OTEL telemetry, wires the query
// router and the shared runtime admin mux, including Postgres-backed supply
// chain attachment, advisory evidence, work-item evidence, impact finding,
// impact explanation reads, admission decision readback, optional scoped-token
// registry authentication, hash-only dashboard browser-session cookies,
// optional backend OIDC login that maps hashed external groups to Eshu role
// grants before issuing bounded-staleness browser-session cookies,
// optional redacted semantic provider profile status, optional semantic
// extraction source policy, optional hosted governance status readback from
// safe ESHU_GOVERNANCE_* metadata, optional component-extension registry
// diagnostics when ESHU_COMPONENT_HOME is set, and an optional
// Prometheus/Mimir metrics time-series source for console trends. It listens on
// ESHU_API_ADDR (default :8080) wrapped in otelhttp instrumentation. On SIGINT
// or SIGTERM it gives the HTTP server 30 seconds by default for graceful
// shutdown before exiting.
// ESHU_STATUS_DIAGNOSTIC_REPORT optionally enables a bounded, private
// status-route timing report written after graceful shutdown. It is disabled
// when unset and never records SQL text or credentials.
// Beyond auth/session ledgers, the runtime serves reads only; it does not own
// repo sync, parsing, fact emission, vector builds, or queued projection work.
//
// ESHU_GOVERNANCE_MODE is the one ESHU_GOVERNANCE_* key that is not readback
// metadata: wrapAPIAuth turns it into the route policy the auth middleware
// applies to both bearer tokens and dashboard browser sessions. Unset reads as
// local_no_policy; hosted_multi_tenant, and any value the binary does not
// recognize, refuse an all-scope credential with 403 on grant-bound,
// deployment-scoped, and transitive routes. See go/cmd/eshu-local-api/README.md for the
// allowed values and the operator remedy.
//
// When ESHU_PPROF_ADDR is set, the binary also exposes an opt-in
// net/http/pprof endpoint via runtime.NewPprofServer, bound to the loopback
// interface for port-only inputs so the default does not reach beyond the local
// host.
package main
