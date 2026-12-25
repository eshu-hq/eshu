// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package bootstrapauth owns the minimal headless authentication bootstrap and
// OIDC active-session revocation refresh helpers retained by core-api after
// HTTP query/auth serving retired to eshu-api (#13261).
//
// It provides the closed bootstrap-mode enum parser (LoadBootstrapMode),
// environment and OTEL-instrumented DB wrappers, governance audit append
// wiring, deterministic SHA-256 identity hashing, and the bounded OIDC
// active-session refresher worker.
package bootstrapauth
