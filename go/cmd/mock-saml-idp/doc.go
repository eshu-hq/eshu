// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the mock-saml-idp binary, a minimal, self-contained
// SAML 2.0 identity provider used only by local and CI browser-auth E2E
// suites (issue #11889) to prove Eshu's SAML login flow against a real SAML
// counterparty without depending on a live third-party IdP.
//
// It serves two endpoints — GET /metadata and /sso (HTTP-Redirect and
// HTTP-POST AuthnRequests) — backed by one configured synthetic example.test
// identity (Server.identity) and an ephemeral RSA keypair minted at boot
// (see keys.go). Every login completes immediately with no credential
// prompt: there is exactly one identity to choose from, selected at process
// startup through MOCK_SAML_* environment variables, not at request time.
// This binary must never be pointed at by anything other than a test SP; it
// carries no SP registry, no credential check, and no rate limiting.
package main
