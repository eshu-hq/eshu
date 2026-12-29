// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
