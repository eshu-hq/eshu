// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// GitHubLoginSchemaSQL returns the GitHub login state DDL.
// The DDL stays in core because bootstrap-data-plane is the sole
// production applier for auth tables; the GitHub login runtime store
// moved to the eshu-api satellite with the auth/session lifecycle.
func GitHubLoginSchemaSQL() string {
	return githubLoginSchemaSQL
}

const githubLoginSchemaSQL = `
CREATE TABLE IF NOT EXISTS identity_github_login_states (
    state_hash TEXT PRIMARY KEY,
    provider_config_id TEXT NOT NULL REFERENCES identity_provider_configs(provider_config_id) ON DELETE CASCADE,
    tenant_id TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    redirect_uri_hash TEXT NOT NULL,
    return_to_path TEXT NULL,
    issued_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (tenant_id, workspace_id)
        REFERENCES workspaces(tenant_id, workspace_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS identity_github_login_states_active_idx
    ON identity_github_login_states (provider_config_id, expires_at DESC)
    WHERE consumed_at IS NULL;
`
