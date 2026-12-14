// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// externalIdentityProvisionLockQuery serializes provisioning for ONE external
// subject. The key is namespaced and hashed to a bigint so it can never
// collide with the fixed local-bootstrap advisory lock (3455) or any other
// numeric key in this package. Two concurrent token creations or rotations by
// the same SSO subject queue here instead of racing the user, membership, and
// role upserts, so the lock order inside one transaction is always user ->
// membership -> roles, and two different subjects never contend on a row.
const externalIdentityProvisionLockQuery = `
SELECT pg_advisory_xact_lock(hashtextextended($1, 0))
`

// insertExternalIdentityUserQuery creates the durable identity_users row for an
// SSO subject. It writes NO identity_local_credentials row, so the subject can
// never satisfy the credential join that local password login and bootstrap
// counting both require. ON CONFLICT DO NOTHING keeps an existing row
// (including a disabled or tombstoned one) untouched; its state is read back
// by selectExternalIdentityUserQuery and never reactivated here.
const insertExternalIdentityUserQuery = `
INSERT INTO identity_users (
    user_id,
    subject_id_hash,
    status,
    profile_handle_hash,
    created_at,
    updated_at,
    disabled_at,
    tombstoned_at
) VALUES ($1, $2, 'active', NULL, $3, $3, NULL, NULL)
ON CONFLICT (subject_id_hash) DO NOTHING
`

// selectExternalIdentityUserQuery reads back the row that owns the subject
// hash. A row is usable only when it is active and has NO local credential: a
// local account whose login handle hashes to the same value as an SSO subject
// (the hashes share one format) must never be adopted, because its holder
// could then sign in with a password and inherit the SSO subject's roles.
const selectExternalIdentityUserQuery = `
SELECT
    u.user_id,
    (
        u.status = 'active'
        AND u.disabled_at IS NULL
        AND u.tombstoned_at IS NULL
        AND NOT EXISTS (
            SELECT 1 FROM identity_local_credentials c WHERE c.user_id = u.user_id
        )
    ) AS usable
FROM identity_users u
WHERE u.subject_id_hash = $1
`

// upsertExternalIdentityMembershipQuery makes the subject a member of the
// session's tenant/workspace. It never reactivates a membership an operator
// disabled or tombstoned: on conflict the DO UPDATE only fires for a live,
// effective, unexpired membership, and RETURNING yields no row otherwise,
// which the caller reports as an inactive identity. Effective and unexpired are
// judged at GREATEST(observed time, database clock), the same predicate token
// resolution uses, so a future-dated membership is refused here instead of
// refreshed and then failing later at the bearer. Tenant and workspace must
// both be active so the insert cannot hit a foreign-key error.
const upsertExternalIdentityMembershipQuery = `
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
)
SELECT $1, $2, $3, 'active', $4, $5, $6, NULL, NULL, NULL, $6, $6
WHERE EXISTS (
    SELECT 1
    FROM tenants ten
    JOIN workspaces ws ON ws.tenant_id = ten.tenant_id
    WHERE ten.tenant_id = $1
      AND ws.workspace_id = $2
      AND ten.status = 'active'
      AND ten.tombstoned_at IS NULL
      AND ws.status = 'active'
      AND ws.tombstoned_at IS NULL
)
ON CONFLICT (tenant_id, workspace_id, user_id) DO UPDATE
SET policy_revision_hash = EXCLUDED.policy_revision_hash,
    updated_at = EXCLUDED.updated_at
WHERE identity_tenant_memberships.status = 'active'
  AND identity_tenant_memberships.disabled_at IS NULL
  AND identity_tenant_memberships.tombstoned_at IS NULL
  AND identity_tenant_memberships.effective_at <= GREATEST(EXCLUDED.effective_at, clock_timestamp())
  AND (
      identity_tenant_memberships.expires_at IS NULL
      OR identity_tenant_memberships.expires_at > GREATEST(EXCLUDED.effective_at, clock_timestamp())
  )
RETURNING 1
`

// upsertExternalIdentityRolesQuery mirrors the session's role set onto durable
// membership roles. Only roles that already exist as ACTIVE identity_roles in
// the session's tenant are written: a role is never invented here, so a
// file-configured grant whose role has no durable row contributes nothing.
// The conflict clause only touches rows this sync owns: a live row with the
// same assignment_source (refresh), or a row an earlier sync revoked, marked
// by the assignment_source suffix ':revoked' (the identity provider granted
// the role again). A row an operator revoked keeps the plain source with
// status 'revoked', so it is never revived, and an operator-assigned row for
// the same role is left exactly as set. Rows go in role_id order so lock
// order is deterministic. Every row carries the session's single policy
// revision hash because token resolution rejects a role set spanning more
// than one revision.
const upsertExternalIdentityRolesQuery = `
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
)
SELECT r.tenant_id, $2, $3, r.role_id, $4, 'active', $5, $6, NULL, NULL, $6, $6
FROM identity_roles r
WHERE r.tenant_id = $1
  AND r.role_id = ANY($7::text[])
  AND r.status = 'active'
  AND r.tombstoned_at IS NULL
ORDER BY r.role_id ASC
ON CONFLICT (tenant_id, workspace_id, user_id, role_id) DO UPDATE
SET status = 'active',
    assignment_source = EXCLUDED.assignment_source,
    policy_revision_hash = EXCLUDED.policy_revision_hash,
    tombstoned_at = NULL,
    updated_at = EXCLUDED.updated_at
WHERE (
        identity_membership_roles.assignment_source = EXCLUDED.assignment_source
        AND identity_membership_roles.status = 'active'
        AND identity_membership_roles.tombstoned_at IS NULL
    )
    OR identity_membership_roles.assignment_source = EXCLUDED.assignment_source || ':revoked'
`

// revokeStaleExternalIdentityRolesQuery tombstones roles an earlier sync wrote
// that the SSO session no longer holds, so a role removed at the identity
// provider stops reaching the subject's personal tokens at the next sync. It
// only touches rows with this sync's own assignment_source, never an
// operator-assigned role, and marks them with the ':revoked' source suffix so
// upsertExternalIdentityRolesQuery can tell them apart from an operator
// revocation.
const revokeStaleExternalIdentityRolesQuery = `
UPDATE identity_membership_roles
SET status = 'revoked',
    assignment_source = assignment_source || ':revoked',
    tombstoned_at = $5,
    updated_at = $5
WHERE tenant_id = $1
  AND workspace_id = $2
  AND user_id = $3
  AND assignment_source = $4
  AND status = 'active'
  AND tombstoned_at IS NULL
  AND NOT (role_id = ANY($6::text[]))
`

// countExternalIdentityEffectiveRolesQuery counts the roles a personal token for
// this subject would actually resolve to, using the same active/effective
// predicates as resolveIdentityPersonalAPITokenRolesQuery. The caller's
// observed time is captured before the per-subject lock wait, so a worker
// serialized behind another can carry an earlier timestamp than rows the
// winner just committed; GREATEST with the database clock keeps those rows
// visible. Zero means a token
// minted now would authenticate to nothing, so the caller refuses to mint it.
const countExternalIdentityEffectiveRolesQuery = `
SELECT COUNT(*)
FROM identity_membership_roles mr
JOIN identity_roles r
    ON r.tenant_id = mr.tenant_id
   AND r.role_id = mr.role_id
WHERE mr.tenant_id = $1
  AND mr.workspace_id = $2
  AND mr.user_id = $3
  AND mr.status = 'active'
  AND mr.tombstoned_at IS NULL
  AND mr.effective_at <= GREATEST($4::timestamptz, clock_timestamp())
  AND (mr.expires_at IS NULL OR mr.expires_at > GREATEST($4::timestamptz, clock_timestamp()))
  AND r.status = 'active'
  AND r.tombstoned_at IS NULL
`
