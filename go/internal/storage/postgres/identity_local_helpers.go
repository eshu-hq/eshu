// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// localIdentityRoleUpsertAdvisoryLockPrefix namespaces the
	// per-(tenant, role) role-upsert advisory lock key. Go-computed FNV-64a
	// keys and small fixed integer keys (3455, 3456 — see
	// identity_local_sql.go and identity_bootstrap_credential_sql.go) share
	// the same pg_advisory_xact_lock(bigint) keyspace; the prefix makes
	// accidental collision with 3455, 3456, and other named lock domains
	// negligible, mirroring the same per-entity pattern
	// lock/platform_graph.go and lock/package_registry_identity.go already use.
	localIdentityRoleUpsertAdvisoryLockPrefix = "eshu:local_identity_role_upsert:"
	localIdentityRoleUpsertAdvisoryLockQuery  = "SELECT pg_advisory_xact_lock($1::bigint)"
	maxLocalIdentityRoleUpsertAdvisoryLockKey = uint64(1<<63 - 1)
)

// lockLocalIdentityRoleUpsert acquires a transaction-scoped,
// per-(tenant_id, role_id) advisory lock before assignLocalIdentityRole's
// identity_roles upsert and seedBuiltInAuthorizationCatalog's identity_roles
// insert run, so two concurrent role writers for the SAME (tenant, role)
// serialize instead of racing. SeedBuiltInAuthorizationCatalog,
// ReconcileBuiltInAuthorizationCatalog, and
// EnsureTenantCatalogForDeclarativeProviders reach it through
// seedBuiltInAuthorizationCatalog, which locks roles sorted ascending by
// role.Role (lock-then-insert per role).
//
// Lock-ordering hierarchy: the global lock order across local-identity paths
// is strictly acyclic with 3455, 3456, invite-row FOR UPDATE, and MFA reset:
// 3455 -> per-(tenant, role) -> 3456 -> per-user MFA reset (and invite row
// FOR UPDATE -> per-(tenant, role)). Catalog seeding takes only
// per-(tenant, role) locks in ascending role order, so it cannot cycle with
// 3455, 3456, the invite-row FOR UPDATE, or MFA reset locks.
//
//   - Plain BootstrapLocalIdentity takes 3455 (localIdentityBootstrapLockQuery,
//     identity_local_sql.go), locks all built-in roles in ascending order via
//     insertBootstrapLocalIdentity -> seedBuiltInAuthorizationCatalog, and
//     re-enters the "owner" lock via assignLocalIdentityRole.
//   - GenerateBootstrapAdminWithCredential (identity_bootstrap_credential.go)
//     follows the same 3455 -> built-in per-(tenant, role) -> reentrant "owner"
//     sequence and then takes 3456 (bootstrapCredentialLockQuery,
//     identity_bootstrap_credential_sql.go) via insertBootstrapCredentialInTx.
//     Because 3456 is acquired AFTER per-(tenant, role) keys there, no
//     3456-only caller may ever acquire this per-(tenant, role) key.
//   - AcceptLocalIdentityInvitation pins its invite row with SELECT ... FOR
//     UPDATE (selectLocalIdentityInvitationForAcceptQuery) and then takes this
//     per-(tenant, role) key inside assignLocalIdentityRole; it never takes
//     3455, 3456, or lockLocalIdentityMFAReset.
//   - SeedBuiltInAuthorizationCatalog, ReconcileBuiltInAuthorizationCatalog,
//     and EnsureTenantCatalogForDeclarativeProviders reach
//     seedBuiltInAuthorizationCatalog via seedBuiltInAuthorizationCatalogInTx
//     (short per-tenant transactions on db.Beginner, or inline on a
//     caller-owned db.Transaction), taking only per-(tenant, role) locks in
//     ascending role.Role order.
//   - Disjoint from lockLocalIdentityMFAReset: although bootstrap and
//     invitation acceptance both insert initial MFA rows via
//     insertLocalIdentityMFA, neither acquires lockLocalIdentityMFAReset, and
//     none of ResetLocalIdentityMFA, ResetBootstrapCredential, or
//     CompleteSetupMFA acquires lockLocalIdentityRoleUpsert.
//
// pg_advisory_xact_lock only holds until commit or rollback inside a
// transaction. Every transaction-owning caller (BootstrapLocalIdentity,
// GenerateBootstrapAdminWithCredential, AcceptLocalIdentityInvitation, and
// seedBuiltInAuthorizationCatalogInTx for Seed/Reconcile/Ensure) passes a
// db.Transaction even though this helper accepts db.ExecQueryer, matching
// assignLocalIdentityRole's signature so the lock and the statements it guards
// share one transaction.
func lockLocalIdentityRoleUpsert(ctx context.Context, database db.ExecQueryer, tenantID, roleID string) error {
	if _, err := database.ExecContext(
		ctx,
		localIdentityRoleUpsertAdvisoryLockQuery,
		localIdentityRoleUpsertAdvisoryLockKey(tenantID, roleID),
	); err != nil {
		return fmt.Errorf("acquire local identity role upsert lock: %w", err)
	}
	return nil
}

// localIdentityRoleUpsertAdvisoryLockKey deterministically derives the
// per-(tenant, role) pg_advisory_xact_lock key from the namespaced prefix,
// tenant, and role, so every caller locking the same (tenant, role)
// converges on the same key.
func localIdentityRoleUpsertAdvisoryLockKey(tenantID, roleID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(localIdentityRoleUpsertAdvisoryLockPrefix))
	_, _ = h.Write([]byte(strings.TrimSpace(tenantID)))
	_, _ = h.Write([]byte("\x00"))
	_, _ = h.Write([]byte(strings.TrimSpace(roleID)))
	return int64(h.Sum64() & maxLocalIdentityRoleUpsertAdvisoryLockKey)
}

func selectLocalIdentityInvitation(
	ctx context.Context,
	database db.ExecQueryer,
	inviteCodeHash string,
	asOf time.Time,
) (localIdentityInvitationRow, bool, error) {
	rows, err := database.QueryContext(ctx, selectLocalIdentityInvitationForAcceptQuery, inviteCodeHash, asOf)
	if err != nil {
		return localIdentityInvitationRow{}, false, fmt.Errorf("select local identity invitation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return localIdentityInvitationRow{}, false, nil
	}
	var row localIdentityInvitationRow
	if err := rows.Scan(&row.InviteID, &row.TenantID, &row.WorkspaceID, &row.RoleID, &row.PolicyRevisionHash); err != nil {
		return localIdentityInvitationRow{}, false, fmt.Errorf("select local identity invitation: %w", err)
	}
	return row, true, rows.Err()
}

type localIdentityUserCredentialRecord struct {
	UserID                 string
	SubjectIDHash          string
	ProfileHandleHash      string
	CredentialID           string
	PasswordHash           string
	PasswordAlgorithm      string
	PasswordParametersHash string
	CreatedAt              time.Time
	// MustChangePassword forces rotation before this credential can obtain a
	// session (issue #4976). See LocalIdentityBootstrapRecord.MustChangePassword.
	MustChangePassword bool
}

type localIdentityRoleAssignment struct {
	TenantID           string
	WorkspaceID        string
	UserID             string
	RoleID             string
	Source             string
	PolicyRevisionHash string
	AssignedAt         time.Time
}

func insertLocalIdentityUserCredential(
	ctx context.Context,
	database db.ExecQueryer,
	record localIdentityUserCredentialRecord,
) error {
	if _, err := database.ExecContext(ctx, insertLocalIdentityUserQuery, record.UserID, record.SubjectIDHash, record.ProfileHandleHash, record.CreatedAt); err != nil {
		return fmt.Errorf("insert local identity user: %w", err)
	}
	if _, err := database.ExecContext(
		ctx,
		insertLocalIdentityCredentialQuery,
		record.CredentialID,
		record.UserID,
		record.PasswordHash,
		record.PasswordAlgorithm,
		record.PasswordParametersHash,
		record.CreatedAt,
		record.MustChangePassword,
	); err != nil {
		return fmt.Errorf("insert local identity credential: %w", err)
	}
	return nil
}

func insertLocalIdentityMFA(
	ctx context.Context,
	database db.ExecQueryer,
	userID string,
	factorID string,
	factorKind string,
	credentialHandle string,
	recoveryCodeHashes []string,
	createdAt time.Time,
) error {
	if _, err := database.ExecContext(ctx, insertLocalIdentityMFAFactorQuery, factorID, userID, factorKind, credentialHandle, createdAt); err != nil {
		return fmt.Errorf("insert local identity mfa factor: %w", err)
	}
	for _, hash := range recoveryCodeHashes {
		if _, err := database.ExecContext(ctx, insertLocalIdentityRecoveryCodeQuery, userID, factorID, hash, createdAt); err != nil {
			return fmt.Errorf("insert local identity recovery code: %w", err)
		}
	}
	return nil
}

func assignLocalIdentityRole(
	ctx context.Context,
	database db.ExecQueryer,
	assignment localIdentityRoleAssignment,
) error {
	if err := lockLocalIdentityRoleUpsert(ctx, database, assignment.TenantID, assignment.RoleID); err != nil {
		return err
	}
	if _, err := database.ExecContext(
		ctx,
		upsertLocalIdentityRoleQuery,
		assignment.TenantID,
		assignment.RoleID,
		localIdentityRoleKeyHash(assignment.RoleID),
		assignment.PolicyRevisionHash,
		assignment.AssignedAt,
	); err != nil {
		return fmt.Errorf("upsert local identity role: %w", err)
	}
	if _, err := database.ExecContext(
		ctx,
		insertLocalIdentityMembershipQuery,
		assignment.TenantID,
		assignment.WorkspaceID,
		assignment.UserID,
		assignment.Source,
		assignment.PolicyRevisionHash,
		assignment.AssignedAt,
	); err != nil {
		return fmt.Errorf("insert local identity membership: %w", err)
	}
	if _, err := database.ExecContext(
		ctx,
		insertLocalIdentityMembershipRoleQuery,
		assignment.TenantID,
		assignment.WorkspaceID,
		assignment.UserID,
		assignment.RoleID,
		assignment.Source,
		assignment.PolicyRevisionHash,
		assignment.AssignedAt,
	); err != nil {
		return fmt.Errorf("insert local identity membership role: %w", err)
	}
	return nil
}

func localIdentityCredentialID(userID string, suffix string) string {
	return "credential:" + strings.TrimSpace(userID) + ":" + strings.TrimSpace(suffix)
}

func localIdentityRoleKeyHash(roleID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(roleID)))
	return "sha256:" + hex.EncodeToString(sum[:])
}
