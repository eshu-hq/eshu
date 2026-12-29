// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

const localIdentityBootstrapLockQuery = `
SELECT pg_advisory_xact_lock(3455)
`

const countExistingLocalIdentityUsersQuery = `
SELECT COUNT(DISTINCT u.user_id)
FROM identity_users u
JOIN identity_local_credentials c ON c.user_id = u.user_id
WHERE u.tombstoned_at IS NULL
  AND c.status = 'active'
  AND c.revoked_at IS NULL
`

const insertLocalIdentityUserQuery = `
INSERT INTO identity_users (
    user_id,
    subject_id_hash,
    status,
    profile_handle_hash,
    created_at,
    updated_at,
    disabled_at,
    tombstoned_at
) VALUES ($1, $2, 'active', NULLIF($3, ''), $4, $4, NULL, NULL)
`

// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized INSERT, not a credential literal
const insertLocalIdentityCredentialQuery = `
INSERT INTO identity_local_credentials (
    credential_id,
    user_id,
    password_hash,
    password_algorithm,
    password_parameters_hash,
    status,
    created_at,
    rotated_at,
    expires_at,
    revoked_at,
    must_change_password
) VALUES ($1, $2, $3, $4, $5, 'active', $6, $6, NULL, NULL, $7)
`

const insertLocalIdentityMFAFactorQuery = `
INSERT INTO identity_mfa_factors (
    factor_id,
    user_id,
    factor_kind,
    status,
    secret_credential_handle,
    public_key_hash,
    created_at,
    verified_at,
    last_used_at,
    revoked_at
) VALUES ($1, $2, $3, 'active', NULLIF($4, ''), NULL, $5, $5, NULL, NULL)
`

const insertLocalIdentityRecoveryCodeQuery = `
INSERT INTO identity_mfa_recovery_codes (
    user_id,
    factor_id,
    recovery_code_hash,
    status,
    created_at,
    used_at,
    revoked_at
) VALUES ($1, $2, $3, 'active', $4, NULL, NULL)
`

const upsertLocalIdentityRoleQuery = `
INSERT INTO identity_roles (
    tenant_id,
    role_id,
    role_key_hash,
    status,
    built_in,
    policy_revision_hash,
    created_at,
    updated_at,
    tombstoned_at
) VALUES ($1, $2, $3, 'active', true, $4, $5, $5, NULL)
ON CONFLICT (tenant_id, role_id) DO UPDATE
SET status = 'active',
    built_in = true,
    policy_revision_hash = EXCLUDED.policy_revision_hash,
    updated_at = EXCLUDED.updated_at,
    tombstoned_at = NULL
`

const insertLocalIdentityMembershipQuery = `
INSERT INTO identity_tenant_memberships (
    tenant_id,
    workspace_id,
    user_id,
    status,
    membership_source,
    policy_revision_hash,
    effective_at,
    expires_at,
    disabled_at,
    tombstoned_at,
    created_at,
    updated_at
) VALUES ($1, $2, $3, 'active', $4, $5, $6, NULL, NULL, NULL, $6, $6)
ON CONFLICT (tenant_id, workspace_id, user_id) DO UPDATE
SET status = 'active',
    membership_source = EXCLUDED.membership_source,
    policy_revision_hash = EXCLUDED.policy_revision_hash,
    effective_at = EXCLUDED.effective_at,
    disabled_at = NULL,
    tombstoned_at = NULL,
    updated_at = EXCLUDED.updated_at
`

const insertLocalIdentityMembershipRoleQuery = `
INSERT INTO identity_membership_roles (
    tenant_id,
    workspace_id,
    user_id,
    role_id,
    assignment_source,
    status,
    policy_revision_hash,
    effective_at,
    expires_at,
    tombstoned_at,
    created_at,
    updated_at
) VALUES ($1, $2, $3, $4, $5, 'active', $6, $7, NULL, NULL, $7, $7)
ON CONFLICT (tenant_id, workspace_id, user_id, role_id) DO UPDATE
SET assignment_source = EXCLUDED.assignment_source,
    status = 'active',
    policy_revision_hash = EXCLUDED.policy_revision_hash,
    effective_at = EXCLUDED.effective_at,
    tombstoned_at = NULL,
    updated_at = EXCLUDED.updated_at
`
