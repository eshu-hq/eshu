// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package declarative reconciles operator-declared identity providers into
// DB-backed provider configs at process startup (#12777, epic #12773).
//
// An operator sets ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE to a JSON or YAML
// document declaring GitHub OAuth, OIDC (including Okta OIDC), or SAML
// (including Okta SAML) providers. Secret material is never inline in that
// document: each entry names secret files (client_secret_file,
// sp_private_key_file, sp_certificate_file) whose contents are sealed by
// the provider-config store under the deployment data-encryption key. On
// every boot the reconciler idempotently converges
// identity_provider_configs rows (plus revisions and
// identity_provider_group_role_mappings) to the declared state and leaves
// each declared provider active, so the providers appear on the login page
// without any Admin UI step.
//
// When the environment variable is unset, or the file declares zero enabled
// providers, reconciliation is a clean no-op and the deployment stays in
// local-user mode. A configured but unreadable or invalid file, an
// unreadable secret file, a missing data-encryption key while enabled
// providers exist, an unknown role_id, or a provider-kind conflict with an
// existing row all fail startup closed with an actionable error. Secret
// values never appear in errors, logs, spans, or audit events.
//
// The conflict domain is one identity_provider_configs row per
// (tenant_id, provider_config_id): the underlying store serializes
// concurrent writers with a row lock, duplicate creates resolve through
// the store's conflict-safe insert plus a convergence re-read, and
// deterministic revision ids (a DEK-keyed HMAC over the configuration
// and secret; branding converges separately on the provider row) make
// concurrent replica boots and plain restarts converge instead of
// churning revisions.
package declarative
