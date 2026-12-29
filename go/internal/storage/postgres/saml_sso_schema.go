// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// SAMLSSOSchemaSQL returns the SAML SSO request and replay ledger DDL.
// The DDL stays in core because bootstrap-data-plane is the sole
// production applier for auth tables; the SAML SSO runtime store moved
// to the eshu-api satellite with the auth/session lifecycle.
func SAMLSSOSchemaSQL() string {
	return samlSSOSchemaSQL
}

const samlSSOReturnToPathMigrationSQL = `
ALTER TABLE identity_saml_authn_requests
    ADD COLUMN IF NOT EXISTS return_to_path TEXT NULL;
`

const samlSSOSchemaSQL = `
CREATE TABLE IF NOT EXISTS identity_saml_authn_requests (
    provider_config_id TEXT NOT NULL REFERENCES identity_provider_configs(provider_config_id) ON DELETE CASCADE,
    request_id_hash TEXT NOT NULL,
    relay_state_hash TEXT NOT NULL,
    return_to_path TEXT NULL,
    status TEXT NOT NULL,
    issued_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_config_id, request_id_hash)
);

CREATE UNIQUE INDEX IF NOT EXISTS identity_saml_authn_requests_relay_state_idx
    ON identity_saml_authn_requests (provider_config_id, relay_state_hash)
    WHERE consumed_at IS NULL;

CREATE INDEX IF NOT EXISTS identity_saml_authn_requests_pending_idx
    ON identity_saml_authn_requests (provider_config_id, expires_at)
    WHERE status = 'pending' AND consumed_at IS NULL;

CREATE TABLE IF NOT EXISTS identity_saml_replay_keys (
    provider_config_id TEXT NOT NULL REFERENCES identity_provider_configs(provider_config_id) ON DELETE CASCADE,
    replay_hash TEXT NOT NULL,
    status TEXT NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_config_id, replay_hash)
);

CREATE INDEX IF NOT EXISTS identity_saml_replay_keys_expiry_idx
    ON identity_saml_replay_keys (expires_at);
`
