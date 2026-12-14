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
// providers and no active row for an enabled: false entry to disable,
// reconciliation is a clean no-op and the deployment stays in
// local-user mode. A configured but unreadable or invalid file, an
// unreadable secret file, a missing data-encryption key while enabled
// providers exist, an unknown role_id, or a provider-kind conflict with an
// existing row all fail startup closed with an actionable error. Secret
// values never appear in errors, logs, spans, or audit events.
//
// An entry with an explicit enabled: false is the incident kill switch
// (#12793). Before any enabled entry is validated or written, the reconciler
// looks up the row by (tenant_id, provider_config_id): an active row is
// disabled through the store, counted in Summary.Disabled, and audited with
// ReasonProviderDisabled; a missing, tombstoned, or already-inactive row is a
// no-op counted in Summary.Skipped that writes and audits nothing, so repeat
// boots stay silent. A disabled entry needs only provider_config_id and
// provider_kind (no secret files, endpoints, client fields, or keyring),
// never creates a row or a tenant slot, and matches by id alone, ignoring the
// declared kind. Flipping the entry back to enabled re-enables the stored
// revision and re-applies branding and mappings through the normal path.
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
