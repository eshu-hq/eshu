// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

const listActiveTenantPolicyRevisionsQuery = `
SELECT tenant_id, policy_revision_hash
FROM tenants
WHERE status = 'active'
  AND tombstoned_at IS NULL
ORDER BY tenant_id ASC
`

const seedBuiltInAuthorizationRoleQuery = `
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
ON CONFLICT (tenant_id, role_id) DO NOTHING
`

const seedBuiltInAuthorizationGrantQuery = `
INSERT INTO identity_role_grants (
    tenant_id,
    role_id,
    grant_id,
    action,
    feature,
    data_class,
    scope_class,
    scope_id_hash,
    repository_id_hash,
    status,
    policy_revision_hash,
    effective_at,
    expires_at,
    tombstoned_at,
    created_at,
    updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, NULL, NULL, 'active', $8, $9, NULL, NULL, $9, $9)
ON CONFLICT (tenant_id, role_id, grant_id) DO NOTHING
`
