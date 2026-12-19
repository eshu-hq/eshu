// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// bootstrapCredentialLockQuery serializes Generate and Reset against the
// identity_bootstrap_credentials table. ConsumeBootstrapCredential
// deliberately does not take this lock: its atomic conditional
// UPDATE ... WHERE consumed_at IS NULL is itself the concurrency guard (see
// ConsumeBootstrapCredential's doc comment in identity_bootstrap_credential.go).
// 3455 is BootstrapLocalIdentity's own
// local-identity advisory lock (identity_local_sql.go). The two keys are
// held together in one transaction only by GenerateBootstrapAdminWithCredential
// (identity_bootstrap_credential.go), always in the fixed order 3455 then
// 3456; that fixed same-session ordering, not separation, is what rules out
// a deadlock between them.
// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized query, not a credential literal
const bootstrapCredentialLockQuery = `
SELECT pg_advisory_xact_lock(3456)
`

// generateBootstrapCredentialQuery idempotently inserts the sealed one-time
// admin credential envelope. RETURNING 1 only produces a row on a genuine
// insert; a conflict (already provisioned) returns zero rows.
// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized query, not a credential literal
const generateBootstrapCredentialQuery = `
INSERT INTO identity_bootstrap_credentials (
    tenant_id,
    workspace_id,
    subject_id_hash,
    username_hash,
    sealed_credential,
    key_id,
    generated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (tenant_id, workspace_id) DO NOTHING
RETURNING 1
`

// selectBootstrapCredentialQuery returns the retrievable sealed envelope: a
// row consumed (or reset-then-never-regenerated to empty) never matches.
// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized query, not a credential literal
const selectBootstrapCredentialQuery = `
SELECT sealed_credential, key_id
FROM identity_bootstrap_credentials
WHERE tenant_id = $1
  AND workspace_id = $2
  AND consumed_at IS NULL
  AND sealed_credential <> ''
`

// consumeBootstrapCredentialQuery destroys the retrievable ciphertext on the
// bootstrap subject's first successful login and permanently seals
// setup_completed_at (issue #12776). Requiring envelope_present — the STORED
// generated projection of sealed_credential <> ” (migration 533, #12822) —
// ensures a normal owner login after `eshu admin reopen-setup` (where the
// envelope is already empty) is a no-op and never silently re-seals setup,
// without reading the ciphertext column, so the login role needs no
// SELECT (sealed_credential) privilege. subject_id_hash scopes the update so
// a different subject's login can never consume this row.
const consumeBootstrapCredentialQuery = `
UPDATE identity_bootstrap_credentials
SET sealed_credential = '',
    consumed_at = $4,
    setup_completed_at = COALESCE(setup_completed_at, $4)
WHERE tenant_id = $1
  AND workspace_id = $2
  AND subject_id_hash = $3
  AND consumed_at IS NULL
  AND envelope_present = TRUE
`

// selectBootstrapCredentialUsernameHashQuery reads the current owner username
// hash so ResetBootstrapCredential can refuse a mismatched --username override
// after a super-user rename (issue #12776).
// #nosec G101 -- SQL SELECT whose const name contains "Credential"; fully-parameterized query
const selectBootstrapCredentialUsernameHashQuery = `
SELECT username_hash
FROM identity_bootstrap_credentials
WHERE tenant_id = $1
  AND workspace_id = $2
`

// selectBootstrapCredentialSubjectQuery resolves the owning subject for a
// reset; ResetBootstrapCredential fails closed with
// ErrBootstrapCredentialNotFound when no row exists for the tenant/workspace.
const selectBootstrapCredentialSubjectQuery = `
SELECT subject_id_hash
FROM identity_bootstrap_credentials
WHERE tenant_id = $1
  AND workspace_id = $2
`

// selectSetupNeededQuery reports whether first-run setup is still open for
// (tenant, workspace): a bootstrap credential row exists and has not been
// permanently sealed via setup_completed_at (issue #12776).
const selectSetupNeededQuery = `
SELECT EXISTS (
    SELECT 1
    FROM identity_bootstrap_credentials
    WHERE tenant_id = $1
      AND workspace_id = $2
      AND setup_completed_at IS NULL
)
`

// selectSetupClaimOpenQuery reports whether pre-auth wizard steps 1-3 (claim,
// admin, mfa) are still open for (tenant, workspace): neither permanently
// sealed nor already consumed by step 3 (issue #12776).
const selectSetupClaimOpenQuery = `
SELECT EXISTS (
    SELECT 1
    FROM identity_bootstrap_credentials
    WHERE tenant_id = $1
      AND workspace_id = $2
      AND setup_completed_at IS NULL
      AND consumed_at IS NULL
)
`

// selectBootstrapSetupCompletedBySlotQuery reports whether the bootstrap slot
// is already sealed. Run inside pg_advisory_xact_lock(3456).
const selectBootstrapSetupCompletedBySlotQuery = `
SELECT setup_completed_at IS NOT NULL
FROM identity_bootstrap_credentials
WHERE tenant_id = $1
  AND workspace_id = $2
`

// selectBootstrapSetupStateBySlotQuery reports both setup_completed_at and
// consumed_at for the bootstrap slot under pg_advisory_xact_lock(3456).
const selectBootstrapSetupStateBySlotQuery = `
SELECT setup_completed_at IS NOT NULL, consumed_at IS NOT NULL
FROM identity_bootstrap_credentials
WHERE tenant_id = $1
  AND workspace_id = $2
`

// selectBootstrapSetupCompletedStateQuery reports both the permanent seal
// (setup_completed_at) and one-time envelope consumption (consumed_at) for
// (tenant, workspace, subject). CompleteSetupMFA runs this inside its
// pg_advisory_xact_lock(3456) critical section so racing calls cannot double-
// rotate MFA or double-seal the wizard (issues #4990, #12776).
const selectBootstrapSetupCompletedStateQuery = `
SELECT setup_completed_at IS NOT NULL, consumed_at IS NOT NULL
FROM identity_bootstrap_credentials
WHERE tenant_id = $1
  AND workspace_id = $2
  AND subject_id_hash = $3
`

// completeSetupSealQuery atomically destroys any remaining bootstrap envelope
// and records the permanent setup_completed_at seal for a subject during step 3
// (defer_seal=false). Requiring consumed_at IS NULL guarantees a second MFA
// call cannot run after an earlier defer_seal=true call already consumed step 3.
const completeSetupSealQuery = `
UPDATE identity_bootstrap_credentials
SET sealed_credential = '',
    consumed_at = COALESCE(consumed_at, $4),
    setup_completed_at = $4
WHERE tenant_id = $1
  AND workspace_id = $2
  AND subject_id_hash = $3
  AND setup_completed_at IS NULL
  AND consumed_at IS NULL
`

// completeSetupSealBySlotQuery atomically destroys any remaining bootstrap
// envelope and records the permanent setup_completed_at seal for the fixed
// (tenant, workspace) slot (POST /api/v0/auth/setup/complete, issue #12776).
const completeSetupSealBySlotQuery = `
UPDATE identity_bootstrap_credentials
SET sealed_credential = '',
    consumed_at = COALESCE(consumed_at, $3),
    setup_completed_at = $3
WHERE tenant_id = $1
  AND workspace_id = $2
  AND setup_completed_at IS NULL
`

// consumeSetupBootstrapCredentialDeferredQuery destroys the one-time bootstrap
// envelope during wizard step 3 (defer_seal=true) without sealing
// setup_completed_at yet, so step 4 can finish provider configuration before
// calling POST /api/v0/auth/setup/complete (issue #12776).
// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized query, not a credential literal
const consumeSetupBootstrapCredentialDeferredQuery = `
UPDATE identity_bootstrap_credentials
SET sealed_credential = '',
    consumed_at = $4
WHERE tenant_id = $1
  AND workspace_id = $2
  AND subject_id_hash = $3
  AND setup_completed_at IS NULL
  AND consumed_at IS NULL
`

// reopenSetupQuery clears setup_completed_at (and clears consumed_at only when
// no envelope remains — NOT envelope_present, the STORED generated projection
// of sealed_credential <> ” from migration 533 (#12822) — so no consumed
// ciphertext can ever become retrievable again) for the explicit, env-gated
// `eshu admin reopen-setup` CLI (issue #12776). Gating on envelope_present
// keeps this statement free of any sealed_credential read, so it runs under
// a role with no SELECT (sealed_credential) privilege.
const reopenSetupQuery = `
UPDATE identity_bootstrap_credentials
SET setup_completed_at = NULL,
    consumed_at = CASE WHEN NOT envelope_present THEN NULL ELSE consumed_at END
WHERE tenant_id = $1
  AND workspace_id = $2
`

// selectLocalIdentitySubjectCollisionQuery checks whether another user already
// holds the target subject_id_hash before renaming the bootstrap owner during
// setup step 2 (issue #12776).
const selectLocalIdentitySubjectCollisionQuery = `
SELECT EXISTS (
    SELECT 1
    FROM identity_users
    WHERE subject_id_hash = $1
      AND user_id <> $2
)
`

// renameLocalIdentityUserQuery atomically updates the bootstrap owner's
// subject_id_hash and profile_handle_hash while preserving user_id,
// memberships, and owner role assignments (issue #12776).
const renameLocalIdentityUserQuery = `
UPDATE identity_users
SET subject_id_hash = $2,
    profile_handle_hash = NULLIF($3, ''),
    updated_at = $4
WHERE user_id = $1
  AND tombstoned_at IS NULL
`

// updateBootstrapCredentialSubjectQuery keeps identity_bootstrap_credentials
// aligned with a renamed setup owner's subject_id_hash and username_hash in
// the same transaction as renameLocalIdentityUserQuery (issue #12776).
// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized query, not a credential literal
const updateBootstrapCredentialSubjectQuery = `
UPDATE identity_bootstrap_credentials
SET subject_id_hash = $3,
    username_hash = $4
WHERE tenant_id = $1
  AND workspace_id = $2
  AND subject_id_hash = $5
`

// selectBootstrapCredentialOwnerUserIDQuery resolves the active local user
// that owns a bootstrap credential's subject, so Reset can rotate its bcrypt
// hash in the same transaction as the envelope re-seal.
// #nosec G101 -- SQL DML whose const name contains "Credential"; the value is a fully-parameterized query, not a credential literal
const selectBootstrapCredentialOwnerUserIDQuery = `
SELECT user_id
FROM identity_users
WHERE subject_id_hash = $1
  AND tombstoned_at IS NULL
`

// resetBootstrapCredentialQuery unconditionally re-arms retrieval: it always
// clears consumed_at, regardless of the row's prior consumption state, since
// the whole point of a reset is to make the credential retrievable again.
// It deliberately NEVER touches setup_completed_at (issue #12776): rotating
// the local password and recovery code must never reopen the first-run setup
// wizard once setup has been sealed.
const resetBootstrapCredentialQuery = `
UPDATE identity_bootstrap_credentials
SET sealed_credential = $3,
    key_id = $4,
    consumed_at = NULL,
    reset_at = $5,
    reset_count = reset_count + 1
WHERE tenant_id = $1
  AND workspace_id = $2
`

// rotateBootstrapCredentialPasswordQuery keeps the database password and the
// sealed envelope from ever diverging: it rotates the same user's active
// local credential in the same transaction as resetBootstrapCredentialQuery.
const rotateBootstrapCredentialPasswordQuery = `
UPDATE identity_local_credentials
SET password_hash = $2,
    password_algorithm = $3,
    password_parameters_hash = $4,
    rotated_at = $5
WHERE user_id = $1
  AND status = 'active'
  AND revoked_at IS NULL
`

// revokeBootstrapCredentialRecoveryFactorsQuery revokes only the $2-kind MFA
// factor(s) for a user (ResetBootstrapCredential always passes
// localIdentityRecoveryCodeFactorKind). This is deliberately narrower than
// revokeLocalIdentityMFAFactorsQuery (identity_local_sql.go), which revokes
// every active factor regardless of kind: a bootstrap credential reset must
// never revoke a TOTP factor the admin enrolled after bootstrap.
const revokeBootstrapCredentialRecoveryFactorsQuery = `
UPDATE identity_mfa_factors
SET status = 'revoked',
    revoked_at = $3
WHERE user_id = $1
  AND factor_kind = $2
  AND status = 'active'
  AND revoked_at IS NULL
`

// revokeBootstrapCredentialRecoveryCodesQuery revokes only the recovery codes
// owned by a $2-kind MFA factor (ResetBootstrapCredential always passes
// localIdentityRecoveryCodeFactorKind). identity_mfa_recovery_codes.factor_id
// is a plain foreign key into identity_mfa_factors with no kind constraint of
// its own, and insertLocalIdentityMFA (identity_local_helpers.go) is a shared
// helper the general admin MFA-reset endpoint (ResetLocalIdentityMFA,
// identity_local_lifecycle.go) also calls with an operator-supplied
// mfa_factor_kind alongside recovery codes — so a TOTP-kind factor can end up
// owning rows in identity_mfa_recovery_codes even though TOTP enrollment
// itself never inserts there. Reusing the unscoped
// revokeLocalIdentityRecoveryCodesQuery (identity_local_sql.go) here would
// therefore silently destroy that TOTP factor's backup codes on every
// bootstrap credential reset (issue #5602 codex review). Scoping this query
// by owning factor_kind, mirroring revokeBootstrapCredentialRecoveryFactorsQuery
// above, keeps the reset from ever touching a factor kind other than
// recovery_code.
const revokeBootstrapCredentialRecoveryCodesQuery = `
UPDATE identity_mfa_recovery_codes
SET status = 'revoked',
    revoked_at = $3
WHERE user_id = $1
  AND status = 'active'
  AND revoked_at IS NULL
  AND factor_id IN (
      SELECT factor_id
      FROM identity_mfa_factors
      WHERE user_id = $1
        AND factor_kind = $2
  )
`
