// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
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
