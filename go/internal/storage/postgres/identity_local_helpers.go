// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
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

var errLocalIdentityRecoveryCodeInvalid = errors.New("local identity recovery code invalid")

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

func selectLocalIdentityCredential(
	ctx context.Context,
	database db.ExecQueryer,
	subjectIDHash string,
	asOf time.Time,
) (localIdentityCredentialRow, bool, error) {
	return scanLocalIdentityCredential(ctx, database, selectLocalIdentityCredentialQuery, subjectIDHash, asOf)
}

// selectLocalIdentityCredentialForUpdate is selectLocalIdentityCredential
// against the row-locking query variant (see
// selectLocalIdentityCredentialForUpdateQuery); it must be called inside a
// transaction.
func selectLocalIdentityCredentialForUpdate(
	ctx context.Context,
	tx db.ExecQueryer,
	subjectIDHash string,
	asOf time.Time,
) (localIdentityCredentialRow, bool, error) {
	return scanLocalIdentityCredential(ctx, tx, selectLocalIdentityCredentialForUpdateQuery, subjectIDHash, asOf)
}

// scanLocalIdentityCredential runs one credential-select query variant and
// scans its single-row result. Shared by selectLocalIdentityCredential (plain
// read, used by login) and selectLocalIdentityCredentialForUpdate (row-locked
// read, used by RotateLocalIdentityPassword) so the column list and scan order
// can never drift between the two query texts.
func scanLocalIdentityCredential(
	ctx context.Context,
	database db.ExecQueryer,
	query string,
	subjectIDHash string,
	asOf time.Time,
) (localIdentityCredentialRow, bool, error) {
	rows, err := database.QueryContext(ctx, query, subjectIDHash, asOf)
	if err != nil {
		return localIdentityCredentialRow{}, false, fmt.Errorf("select local identity credential: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return localIdentityCredentialRow{}, false, nil
	}
	var row localIdentityCredentialRow
	var disabledAt sql.NullTime
	var lockedUntil sql.NullTime
	if err := rows.Scan(
		&row.UserID,
		&row.TenantID,
		&row.WorkspaceID,
		&row.SubjectIDHash,
		&row.PasswordHash,
		&row.Status,
		&disabledAt,
		&lockedUntil,
		&row.FailedAttempts,
		&row.HasAdminRole,
		&row.HasActiveMFA,
		&row.PolicyRevisionHash,
		&row.MustChangePassword,
	); err != nil {
		return localIdentityCredentialRow{}, false, fmt.Errorf("select local identity credential: %w", err)
	}
	if disabledAt.Valid {
		row.DisabledAt = disabledAt.Time.UTC()
	}
	if lockedUntil.Valid {
		row.LockedUntil = lockedUntil.Time.UTC()
	}
	return row, true, rows.Err()
}

func consumeLocalIdentityRecoveryCode(
	ctx context.Context,
	database db.ExecQueryer,
	userID string,
	attempt LocalIdentityAuthenticationAttempt,
) error {
	consumeAt := attempt.ConsumeRecoveryCodeAt
	if consumeAt.IsZero() {
		consumeAt = attempt.Now
	}
	result, err := database.ExecContext(ctx, consumeLocalIdentityRecoveryCodeQuery, userID, attempt.MFARecoveryCodeHash, consumeAt)
	if err != nil {
		return fmt.Errorf("consume local identity recovery code: %w", err)
	}
	if result != nil {
		affected, err := result.RowsAffected()
		if err == nil && affected == 0 {
			return errLocalIdentityRecoveryCodeInvalid
		}
	}
	return nil
}

func (s *IdentitySubjectStore) recordFailedLocalIdentityAttempt(
	ctx context.Context,
	row localIdentityCredentialRow,
	now time.Time,
) (LocalIdentityAuthenticationResult, error) {
	result := failedLocalIdentityAttemptOutcome(row, now)
	if err := writeFailedLocalIdentityAttempt(ctx, s.database, row.UserID, result.LockedUntil, now); err != nil {
		return LocalIdentityAuthenticationResult{}, err
	}
	return result, nil
}

// recordFailedLocalIdentityAttemptInTx records a failed attempt on tx and
// commits before returning. RotateLocalIdentityPassword calls this while its
// row-locked transaction holds a pooled connection, so writing through the
// pool would ask for a second connection and wait on itself (issue #7499);
// committing here also keeps the write durable, since the deferred rollback
// would otherwise discard it. committed is set only after a successful
// commit, so a failed write still rolls back through the caller's defer.
func (s *IdentitySubjectStore) recordFailedLocalIdentityAttemptInTx(
	ctx context.Context,
	tx db.Transaction,
	committed *bool,
	row localIdentityCredentialRow,
	now time.Time,
) (LocalIdentityAuthenticationResult, error) {
	result := failedLocalIdentityAttemptOutcome(row, now)
	if err := writeFailedLocalIdentityAttempt(ctx, tx, row.UserID, result.LockedUntil, now); err != nil {
		return LocalIdentityAuthenticationResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return LocalIdentityAuthenticationResult{}, fmt.Errorf("commit local identity failed attempt: %w", err)
	}
	*committed = true
	return result, nil
}

// failedLocalIdentityAttemptOutcome computes the lockout result for one more
// failed attempt without writing anything, so pool and transaction callers
// share the threshold/window decision.
func failedLocalIdentityAttemptOutcome(row localIdentityCredentialRow, now time.Time) LocalIdentityAuthenticationResult {
	failedAttempts := row.FailedAttempts + 1
	lockedUntil := time.Time{}
	status := LocalIdentityAuthInvalid
	if failedAttempts >= defaultLocalIdentityLockoutThreshold {
		lockedUntil = now.Add(defaultLocalIdentityLockoutWindow)
		status = LocalIdentityAuthLocked
	}
	return LocalIdentityAuthenticationResult{Status: status, LockedUntil: lockedUntil}
}

// writeFailedLocalIdentityAttempt executes the failed-attempt upsert on exec.
func writeFailedLocalIdentityAttempt(
	ctx context.Context,
	exec db.ExecQueryer,
	userID string,
	lockedUntil time.Time,
	now time.Time,
) error {
	if _, err := exec.ExecContext(
		ctx,
		upsertLocalIdentityFailedAttemptQuery,
		userID,
		defaultLocalIdentityLockoutThreshold,
		scalars.NullTime(lockedUntil),
		now,
	); err != nil {
		return fmt.Errorf("record local identity failed attempt: %w", err)
	}
	return nil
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
