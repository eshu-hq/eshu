// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tenant"
)

// BootstrapLocalIdentity creates the first local owner/admin identity exactly
// once, guarded by a transaction-scoped advisory lock.
func (s *IdentitySubjectStore) BootstrapLocalIdentity(
	ctx context.Context,
	record LocalIdentityBootstrapRecord,
) error {
	record = normalizeBootstrapRecord(record)
	if err := validateBootstrapRecord(record); err != nil {
		return err
	}
	tx, err := s.beginLocalIdentityTx(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, localIdentityBootstrapLockQuery); err != nil {
		return fmt.Errorf("lock local identity bootstrap: %w", err)
	}
	count, err := countExistingLocalIdentityUsers(ctx, tx)
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrLocalIdentityBootstrapCompleted
	}
	if err := insertBootstrapLocalIdentity(ctx, tx, record); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit local identity bootstrap: %w", err)
	}
	committed = true
	return nil
}

// CreateLocalIdentityInvitation persists a hash-only invite for assignment-only
// local signup.
func (s *IdentitySubjectStore) CreateLocalIdentityInvitation(
	ctx context.Context,
	record LocalIdentityInvitationRecord,
) error {
	if s.database == nil {
		return errors.New("identity subject store database is required")
	}
	record = normalizeInvitationRecord(record)
	if err := validateInvitationRecord(record); err != nil {
		return err
	}
	if _, err := s.database.ExecContext(
		ctx,
		createLocalIdentityInvitationQuery,
		record.InviteID,
		record.TenantID,
		record.WorkspaceID,
		record.InviteCodeHash,
		record.InviteeHandleHash,
		record.InviterSubjectIDHash,
		record.RoleID,
		record.Status,
		record.PolicyRevisionHash,
		record.ExpiresAt,
		record.CreatedAt,
		record.UpdatedAt,
	); err != nil {
		return fmt.Errorf("create local identity invitation: %w", err)
	}
	return nil
}

// AcceptLocalIdentityInvitation creates a user only from a live invitation.
func (s *IdentitySubjectStore) AcceptLocalIdentityInvitation(
	ctx context.Context,
	acceptance LocalIdentityInvitationAcceptance,
) error {
	acceptance = normalizeInvitationAcceptance(acceptance)
	if err := validateInvitationAcceptance(acceptance); err != nil {
		return err
	}
	tx, err := s.beginLocalIdentityTx(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	invite, ok, err := selectLocalIdentityInvitation(ctx, tx, acceptance.InviteCodeHash, acceptance.AcceptedAt)
	if err != nil {
		return err
	}
	if !ok {
		return ErrLocalIdentityInvitationRequired
	}
	// Sign-in policy MFA-for-all-users gate (issue #4968): read inside this
	// same transaction, using the invite's own tenant_id, so the check and the
	// identity insert below observe a consistent snapshot.
	requireMFA, err := signInPolicyRequiresMFAForUsers(ctx, tx, invite.TenantID)
	if err != nil {
		return err
	}
	if requireMFA && acceptance.MFAFactorID == "" {
		return ErrLocalIdentityMFARequiredByPolicy
	}
	if err := insertInvitedLocalIdentity(ctx, tx, invite, acceptance); err != nil {
		return err
	}
	if _, err := tx.ExecContext(
		ctx,
		markLocalIdentityInvitationAcceptedQuery,
		invite.InviteID,
		acceptance.UserID,
		acceptance.AcceptedAt,
	); err != nil {
		return fmt.Errorf("mark local identity invitation accepted: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit local identity invitation acceptance: %w", err)
	}
	committed = true
	return nil
}

// resolveLocalIdentityRoles returns the active membership role IDs for one local
// user within a tenant/workspace as of the given time.
func (s *IdentitySubjectStore) resolveLocalIdentityRoles(
	ctx context.Context,
	tenantID string,
	workspaceID string,
	userID string,
	asOf time.Time,
) ([]string, error) {
	tenantID = strings.TrimSpace(tenantID)
	workspaceID = strings.TrimSpace(workspaceID)
	userID = strings.TrimSpace(userID)
	if tenantID == "" || workspaceID == "" || userID == "" {
		return nil, nil
	}
	if asOf.IsZero() {
		asOf = time.Now()
	}
	rows, err := s.database.QueryContext(
		ctx,
		resolveLocalIdentityRolesQuery,
		tenantID,
		workspaceID,
		userID,
		asOf.UTC(),
		maxOIDCGrantLimit,
	)
	if err != nil {
		return nil, fmt.Errorf("resolve local identity roles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	roles := make([]string, 0)
	for rows.Next() {
		var roleID string
		if err := rows.Scan(&roleID); err != nil {
			return nil, fmt.Errorf("resolve local identity roles: %w", err)
		}
		roles = append(roles, roleID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve local identity roles: %w", err)
	}
	return cleanBrowserSessionStrings(roles), nil
}

// ResolveLocalIdentityBreakGlass returns an auth context only for a live,
// operator-enabled, unconsumed break-glass window.
func (s *IdentitySubjectStore) ResolveLocalIdentityBreakGlass(
	ctx context.Context,
	attempt LocalIdentityBreakGlassAttempt,
) (LocalIdentityAuthContext, error) {
	if s.database == nil {
		return LocalIdentityAuthContext{}, errors.New("identity subject store database is required")
	}
	attempt.BreakGlassCodeHash = strings.TrimSpace(attempt.BreakGlassCodeHash)
	if attempt.Now.IsZero() {
		attempt.Now = time.Now().UTC()
	}
	rows, err := s.database.QueryContext(
		ctx,
		consumeLocalIdentityBreakGlassQuery,
		attempt.BreakGlassCodeHash,
		attempt.Now,
	)
	if err != nil {
		return LocalIdentityAuthContext{}, fmt.Errorf("resolve local identity break-glass: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return LocalIdentityAuthContext{}, ErrLocalIdentityBreakGlassUnavailable
	}
	var auth LocalIdentityAuthContext
	if err := rows.Scan(
		&auth.TenantID,
		&auth.WorkspaceID,
		&auth.SubjectIDHash,
		&auth.PolicyRevisionHash,
	); err != nil {
		return LocalIdentityAuthContext{}, fmt.Errorf("resolve local identity break-glass: %w", err)
	}
	auth.SubjectClass = "break_glass"
	auth.AllScopes = true
	return auth, rows.Err()
}

func (s *IdentitySubjectStore) beginLocalIdentityTx(ctx context.Context) (db.Transaction, error) {
	if s.database == nil {
		return nil, errors.New("identity subject store database is required")
	}
	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return nil, ErrLocalIdentityTransactionRequired
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin local identity transaction: %w", err)
	}
	return tx, nil
}

func countExistingLocalIdentityUsers(ctx context.Context, database db.ExecQueryer) (int64, error) {
	rows, err := database.QueryContext(ctx, countExistingLocalIdentityUsersQuery)
	if err != nil {
		return 0, fmt.Errorf("count existing local identity users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, errors.New("count existing local identity users returned no rows")
	}
	var count int64
	if err := rows.Scan(&count); err != nil {
		return 0, fmt.Errorf("count existing local identity users: %w", err)
	}
	return count, rows.Err()
}

func insertBootstrapLocalIdentity(
	ctx context.Context,
	tx db.Transaction,
	record LocalIdentityBootstrapRecord,
) error {
	if _, err := tx.ExecContext(ctx, tenantstore.UpsertTenantRecordQuery, record.TenantID, "active", "", record.PolicyRevisionHash, record.CreatedAt, scalars.NullTime(time.Time{})); err != nil {
		return fmt.Errorf("upsert bootstrap tenant: %w", err)
	}
	if _, err := tx.ExecContext(ctx, tenantstore.UpsertWorkspaceRecordQuery, record.TenantID, record.WorkspaceID, "active", "", record.PolicyRevisionHash, record.CreatedAt, scalars.NullTime(time.Time{})); err != nil {
		return fmt.Errorf("upsert bootstrap workspace: %w", err)
	}
	if err := seedBuiltInAuthorizationCatalog(
		ctx,
		tx,
		record.TenantID,
		record.PolicyRevisionHash,
		record.CreatedAt,
	); err != nil {
		return fmt.Errorf("seed bootstrap authorization catalog: %w", err)
	}
	if err := insertLocalIdentityUserCredential(ctx, tx, localIdentityUserCredentialRecord{
		UserID:                 record.UserID,
		SubjectIDHash:          record.SubjectIDHash,
		ProfileHandleHash:      record.ProfileHandleHash,
		CredentialID:           localIdentityCredentialID(record.UserID, "initial"),
		PasswordHash:           record.PasswordHash,
		PasswordAlgorithm:      record.PasswordAlgorithm,
		PasswordParametersHash: record.PasswordParametersHash,
		CreatedAt:              record.CreatedAt,
		MustChangePassword:     record.MustChangePassword,
	}); err != nil {
		return err
	}
	if err := insertLocalIdentityMFA(ctx, tx, record.UserID, record.MFAFactorID, record.MFAFactorKind, record.MFACredentialHandle, record.RecoveryCodeHashes, record.CreatedAt); err != nil {
		return err
	}
	return assignLocalIdentityRole(ctx, tx, localIdentityRoleAssignment{
		TenantID:           record.TenantID,
		WorkspaceID:        record.WorkspaceID,
		UserID:             record.UserID,
		RoleID:             localIdentityOwnerRoleID,
		Source:             "bootstrap",
		PolicyRevisionHash: record.PolicyRevisionHash,
		AssignedAt:         record.CreatedAt,
	})
}

func insertInvitedLocalIdentity(
	ctx context.Context,
	database db.ExecQueryer,
	invite localIdentityInvitationRow,
	acceptance LocalIdentityInvitationAcceptance,
) error {
	if err := insertLocalIdentityUserCredential(ctx, database, localIdentityUserCredentialRecord{
		UserID:                 acceptance.UserID,
		SubjectIDHash:          acceptance.SubjectIDHash,
		ProfileHandleHash:      acceptance.ProfileHandleHash,
		CredentialID:           localIdentityCredentialID(acceptance.UserID, "initial"),
		PasswordHash:           acceptance.PasswordHash,
		PasswordAlgorithm:      acceptance.PasswordAlgorithm,
		PasswordParametersHash: acceptance.PasswordParametersHash,
		CreatedAt:              acceptance.AcceptedAt,
	}); err != nil {
		return err
	}
	if acceptance.MFAFactorID != "" {
		if err := insertLocalIdentityMFA(ctx, database, acceptance.UserID, acceptance.MFAFactorID, acceptance.MFAFactorKind, acceptance.MFACredentialHandle, acceptance.RecoveryCodeHashes, acceptance.AcceptedAt); err != nil {
			return err
		}
	}
	return assignLocalIdentityRole(ctx, database, localIdentityRoleAssignment{
		TenantID:           invite.TenantID,
		WorkspaceID:        invite.WorkspaceID,
		UserID:             acceptance.UserID,
		RoleID:             invite.RoleID,
		Source:             "invitation",
		PolicyRevisionHash: invite.PolicyRevisionHash,
		AssignedAt:         acceptance.AcceptedAt,
	})
}
