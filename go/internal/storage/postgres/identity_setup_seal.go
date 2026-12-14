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
)

// ErrLocalIdentityUsernameConflict indicates the target username hash is
// already held by another identity_users row.
var ErrLocalIdentityUsernameConflict = errors.New("local identity username already exists")

// ErrSetupAlreadyCompleted indicates the first-run setup wizard has already
// been sealed via setup_completed_at.
var ErrSetupAlreadyCompleted = errors.New("first-run setup is already completed")

// ErrSetupCredentialsConsumed indicates step 3 (MFA enrollment) has already
// consumed the setup credentials; only authenticated step 4 completion remains.
var ErrSetupCredentialsConsumed = errors.New("setup credentials have already been consumed")

// ErrBootstrapCredentialUsernameMismatch indicates a reset-initial-credential
// caller supplied a username whose hash does not match the bootstrap row's
// current owning username (for example, using the pre-rename username).
var ErrBootstrapCredentialUsernameMismatch = errors.New("bootstrap credential username does not match owning identity")

// SetupAdminUpdate carries the atomic setup step-2 update: rotating the owner's
// local password and optionally renaming the owner's login username (updating
// subject_id_hash and profile_handle_hash while keeping user_id, memberships,
// and owner role intact).
type SetupAdminUpdate struct {
	TenantID             string
	WorkspaceID          string
	CurrentSubjectIDHash string
	NewSubjectIDHash     string
	NewProfileHandleHash string
	Password             LocalIdentityPasswordReset
}

// SetupNeeded reports whether first-run setup is still open for (tenantID,
// workspaceID): an identity_bootstrap_credentials row exists with
// setup_completed_at IS NULL (issue #12776). Once setup_completed_at is set,
// SetupNeeded returns false permanently even if ResetBootstrapCredential later
// rotates the password/recovery code and clears consumed_at.
func (s *IdentitySubjectStore) SetupNeeded(
	ctx context.Context,
	tenantID, workspaceID string,
) (bool, error) {
	if s.database == nil {
		return false, errors.New("identity subject store database is required")
	}
	tenantID = strings.TrimSpace(tenantID)
	workspaceID = strings.TrimSpace(workspaceID)
	if tenantID == "" || workspaceID == "" {
		return false, errors.New("setup needed check requires tenant_id and workspace_id")
	}
	rows, err := s.database.QueryContext(ctx, selectSetupNeededQuery, tenantID, workspaceID)
	if err != nil {
		return false, fmt.Errorf("select setup needed: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var needed bool
	if err := rows.Scan(&needed); err != nil {
		return false, fmt.Errorf("select setup needed: %w", err)
	}
	return needed, rows.Err()
}

// SetupClaimOpen reports whether pre-auth wizard steps 1-3 (claim, admin, mfa)
// are still open for (tenantID, workspaceID): the bootstrap row exists and
// neither setup_completed_at nor consumed_at is set (issue #12776).
func (s *IdentitySubjectStore) SetupClaimOpen(
	ctx context.Context,
	tenantID, workspaceID string,
) (bool, error) {
	if s.database == nil {
		return false, errors.New("identity subject store database is required")
	}
	tenantID = strings.TrimSpace(tenantID)
	workspaceID = strings.TrimSpace(workspaceID)
	if tenantID == "" || workspaceID == "" {
		return false, errors.New("setup claim open check requires tenant_id and workspace_id")
	}
	rows, err := s.database.QueryContext(ctx, selectSetupClaimOpenQuery, tenantID, workspaceID)
	if err != nil {
		return false, fmt.Errorf("select setup claim open: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var open bool
	if err := rows.Scan(&open); err != nil {
		return false, fmt.Errorf("select setup claim open: %w", err)
	}
	return open, rows.Err()
}

// ReopenSetup clears setup_completed_at on the (tenantID, workspaceID)
// bootstrap credential row under pg_advisory_xact_lock(3456) so the first-run
// setup wizard can be entered again (issue #12776). Callers (the explicit
// `eshu admin reopen-setup --confirm` CLI) are responsible for enforcing the
// ESHU_AUTH_SETUP_REOPEN=true and --confirm fail-closed gates and recording
// the durable `setup_reopened` governance audit event.
func (s *IdentitySubjectStore) ReopenSetup(
	ctx context.Context,
	tenantID, workspaceID string,
) error {
	tenantID = strings.TrimSpace(tenantID)
	workspaceID = strings.TrimSpace(workspaceID)
	if tenantID == "" || workspaceID == "" {
		return errors.New("reopen setup requires tenant_id and workspace_id")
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

	if _, err := tx.ExecContext(ctx, bootstrapCredentialLockQuery); err != nil {
		return fmt.Errorf("lock bootstrap credential: %w", err)
	}
	result, err := tx.ExecContext(ctx, reopenSetupQuery, tenantID, workspaceID)
	if err != nil {
		return fmt.Errorf("reopen setup: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("reopen setup: %w", err)
	}
	if affected == 0 {
		return ErrBootstrapCredentialNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reopen setup: %w", err)
	}
	committed = true
	return nil
}

// CompleteSetup atomically seals first-run setup for (tenantID, workspaceID)
// under pg_advisory_xact_lock(3456), setting setup_completed_at and ensuring
// any remaining bootstrap credential ciphertext is cleared and marked consumed
// (issue #12776). completed is false with no error when a concurrent caller
// already sealed setup or no bootstrap row exists.
func (s *IdentitySubjectStore) CompleteSetup(
	ctx context.Context,
	tenantID, workspaceID string,
	completedAt time.Time,
) (bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	workspaceID = strings.TrimSpace(workspaceID)
	if tenantID == "" || workspaceID == "" {
		return false, errors.New("complete setup requires tenant_id and workspace_id")
	}
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	} else {
		completedAt = completedAt.UTC()
	}

	tx, err := s.beginLocalIdentityTx(ctx)
	if err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, bootstrapCredentialLockQuery); err != nil {
		return false, fmt.Errorf("lock bootstrap credential: %w", err)
	}
	sealed, err := selectBootstrapSetupCompletedBySlot(ctx, tx, tenantID, workspaceID)
	if err != nil {
		return false, err
	}
	if sealed {
		return false, nil
	}
	result, err := tx.ExecContext(ctx, completeSetupSealBySlotQuery, tenantID, workspaceID, completedAt)
	if err != nil {
		return false, fmt.Errorf("complete setup seal: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("complete setup seal: %w", err)
	}
	if affected == 0 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit complete setup: %w", err)
	}
	committed = true
	return true, nil
}

// UpdateSetupAdmin atomically updates the bootstrap owner's password and, when
// NewSubjectIDHash differs from CurrentSubjectIDHash, renames the owner's
// subject_id_hash and profile_handle_hash across identity_users and
// identity_bootstrap_credentials in the same advisory-locked transaction
// (issue #12776). Memberships, owner role assignments, credentials, and MFA
// factors all foreign-key on user_id and stay intact.
func (s *IdentitySubjectStore) UpdateSetupAdmin(
	ctx context.Context,
	in SetupAdminUpdate,
) error {
	in = normalizeSetupAdminUpdate(in)
	if err := validateSetupAdminUpdate(in); err != nil {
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

	if _, err := tx.ExecContext(ctx, bootstrapCredentialLockQuery); err != nil {
		return fmt.Errorf("lock bootstrap credential: %w", err)
	}
	sealed, consumed, err := selectBootstrapSetupStateBySlot(ctx, tx, in.TenantID, in.WorkspaceID)
	if err != nil {
		return err
	}
	if sealed {
		return ErrSetupAlreadyCompleted
	}
	if consumed {
		return ErrSetupCredentialsConsumed
	}

	if in.NewSubjectIDHash != "" && in.NewSubjectIDHash != in.CurrentSubjectIDHash {
		collides, err := selectLocalIdentitySubjectCollision(ctx, tx, in.NewSubjectIDHash, in.Password.UserID)
		if err != nil {
			return err
		}
		if collides {
			return ErrLocalIdentityUsernameConflict
		}
		res, err := tx.ExecContext(
			ctx, renameLocalIdentityUserQuery,
			in.Password.UserID, in.NewSubjectIDHash, in.NewProfileHandleHash, in.Password.ResetAt,
		)
		if err != nil {
			return fmt.Errorf("rename local identity user: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("rename local identity user: %w", err)
		}
		if affected == 0 {
			return errors.New("rename local identity user: no active user matched")
		}
		bootRes, err := tx.ExecContext(
			ctx, updateBootstrapCredentialSubjectQuery,
			in.TenantID, in.WorkspaceID, in.NewSubjectIDHash, in.NewProfileHandleHash, in.CurrentSubjectIDHash,
		)
		if err != nil {
			return fmt.Errorf("update bootstrap credential subject: %w", err)
		}
		bootAffected, err := bootRes.RowsAffected()
		if err != nil {
			return fmt.Errorf("update bootstrap credential subject: %w", err)
		}
		if bootAffected == 0 {
			return errors.New("update bootstrap credential subject: no bootstrap row matched")
		}
	}

	if _, err := tx.ExecContext(ctx, revokeLocalIdentityCredentialsQuery, in.Password.UserID, in.Password.ResetAt); err != nil {
		return fmt.Errorf("revoke local identity credentials: %w", err)
	}
	if _, err := tx.ExecContext(
		ctx,
		insertLocalIdentityCredentialQuery,
		in.Password.CredentialID,
		in.Password.UserID,
		in.Password.PasswordHash,
		in.Password.PasswordAlgorithm,
		in.Password.PasswordParametersHash,
		in.Password.ResetAt,
		false,
	); err != nil {
		return fmt.Errorf("insert setup local identity credential: %w", err)
	}
	if _, err := tx.ExecContext(ctx, clearLocalIdentityFailedAttemptsQuery, in.Password.UserID); err != nil {
		return fmt.Errorf("clear local identity failed attempts: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update setup admin: %w", err)
	}
	committed = true
	return nil
}

func selectBootstrapSetupCompletedBySlot(
	ctx context.Context,
	database db.ExecQueryer,
	tenantID, workspaceID string,
) (bool, error) {
	rows, err := database.QueryContext(ctx, selectBootstrapSetupCompletedBySlotQuery, tenantID, workspaceID)
	if err != nil {
		return false, fmt.Errorf("select bootstrap setup completed state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("select bootstrap setup completed state: %w", err)
		}
		return true, nil // missing row fails closed as already sealed
	}
	var sealed bool
	if err := rows.Scan(&sealed); err != nil {
		return false, fmt.Errorf("select bootstrap setup completed state: %w", err)
	}
	return sealed, rows.Err()
}

func selectBootstrapSetupStateBySlot(
	ctx context.Context,
	database db.ExecQueryer,
	tenantID, workspaceID string,
) (sealed bool, consumed bool, err error) {
	rows, err := database.QueryContext(ctx, selectBootstrapSetupStateBySlotQuery, tenantID, workspaceID)
	if err != nil {
		return false, false, fmt.Errorf("select bootstrap setup slot state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, false, fmt.Errorf("select bootstrap setup slot state: %w", err)
		}
		return true, true, nil // missing row fails closed as already sealed
	}
	if err := rows.Scan(&sealed, &consumed); err != nil {
		return false, false, fmt.Errorf("select bootstrap setup slot state: %w", err)
	}
	return sealed, consumed, rows.Err()
}

func verifyBootstrapCredentialUsernameHash(
	ctx context.Context,
	database db.ExecQueryer,
	tenantID, workspaceID, wantUsernameHash string,
) error {
	wantUsernameHash = strings.TrimSpace(wantUsernameHash)
	if wantUsernameHash == "" {
		return nil
	}
	rows, err := database.QueryContext(ctx, selectBootstrapCredentialUsernameHashQuery, tenantID, workspaceID)
	if err != nil {
		return fmt.Errorf("select bootstrap credential username hash: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("select bootstrap credential username hash: %w", err)
		}
		return ErrBootstrapCredentialNotFound
	}
	var storedHash string
	if err := rows.Scan(&storedHash); err != nil {
		return fmt.Errorf("select bootstrap credential username hash: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("select bootstrap credential username hash: %w", err)
	}
	storedHash = strings.TrimSpace(storedHash)
	if storedHash != "" && storedHash != wantUsernameHash {
		return ErrBootstrapCredentialUsernameMismatch
	}
	return nil
}

func selectLocalIdentitySubjectCollision(
	ctx context.Context,
	database db.ExecQueryer,
	subjectIDHash, excludeUserID string,
) (bool, error) {
	rows, err := database.QueryContext(ctx, selectLocalIdentitySubjectCollisionQuery, subjectIDHash, excludeUserID)
	if err != nil {
		return false, fmt.Errorf("check local identity username collision: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var exists bool
	if err := rows.Scan(&exists); err != nil {
		return false, fmt.Errorf("check local identity username collision: %w", err)
	}
	return exists, rows.Err()
}

func normalizeSetupAdminUpdate(in SetupAdminUpdate) SetupAdminUpdate {
	in.TenantID = strings.TrimSpace(in.TenantID)
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.CurrentSubjectIDHash = strings.TrimSpace(in.CurrentSubjectIDHash)
	in.NewSubjectIDHash = strings.TrimSpace(in.NewSubjectIDHash)
	in.NewProfileHandleHash = strings.TrimSpace(in.NewProfileHandleHash)
	if in.NewSubjectIDHash != "" && in.NewProfileHandleHash == "" {
		in.NewProfileHandleHash = in.NewSubjectIDHash
	}
	in.Password = normalizePasswordReset(in.Password)
	return in
}

func validateSetupAdminUpdate(in SetupAdminUpdate) error {
	if in.TenantID == "" || in.WorkspaceID == "" || in.CurrentSubjectIDHash == "" {
		return errors.New("setup admin update requires tenant_id, workspace_id, and current_subject_id_hash")
	}
	return validatePasswordReset(in.Password)
}
