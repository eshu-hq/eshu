// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ExternalIdentitySource names which SSO provider family a durable identity
// row was synced from. It doubles as the membership_source and the role
// assignment_source, so a sweep for one provider never touches roles an
// operator assigned or another provider synced.
type ExternalIdentitySource string

const (
	// ExternalIdentitySourceGitHub marks rows synced from a GitHub OAuth login.
	ExternalIdentitySourceGitHub ExternalIdentitySource = "external_github"
	// ExternalIdentitySourceOIDC marks rows synced from a generic or Okta OIDC
	// login.
	ExternalIdentitySourceOIDC ExternalIdentitySource = "external_oidc"
)

var (
	// ErrExternalIdentityInactive reports that the SSO subject's durable user,
	// tenant, workspace, or membership is disabled, tombstoned, expired, or not
	// yet effective. Provisioning never reactivates any of them.
	ErrExternalIdentityInactive = errors.New("external identity is not active in this tenant workspace")
	// ErrExternalIdentityNoDurableRoles reports that, after syncing, the subject
	// holds no active durable role, so a personal token would authenticate to
	// nothing. Stale role revocations are committed before this is returned.
	ErrExternalIdentityNoDurableRoles = errors.New("external identity holds no active durable role")
)

// ExternalIdentityProvision describes one SSO session whose durable identity
// must exist before the subject can own a personal API token. Every field comes
// from the server-resolved browser session, never from a request body.
type ExternalIdentityProvision struct {
	// NewUserID is the user_id used only when no row exists for SubjectIDHash.
	NewUserID     string
	TenantID      string
	WorkspaceID   string
	SubjectIDHash string
	Source        ExternalIdentitySource
	// PolicyRevisionHash is stamped on every synced role so token resolution sees
	// a single policy revision.
	PolicyRevisionHash string
	// RoleIDs is the session's role set; only those that exist as active durable
	// roles in TenantID are written.
	RoleIDs    []string
	ObservedAt time.Time
}

// EnsureExternalIdentityUser makes an SSO subject durable enough to own a
// personal API token and returns its internal user_id. In one transaction,
// serialized per subject by an advisory lock, it creates the identity_users row
// when absent (never a credential row, so local password login and bootstrap
// counting still ignore it), activates the tenant membership, mirrors the
// session's roles onto identity_membership_roles, and tombstones roles an
// earlier sync wrote that the session no longer holds.
//
// It never reactivates a disabled or tombstoned user or membership
// (ErrExternalIdentityInactive) and never overwrites an operator-assigned
// role. When no active durable role remains it commits the revocations and
// returns the user_id with ErrExternalIdentityNoDurableRoles. Retries and
// concurrent calls for the same subject converge on one user, one membership,
// and one row per role.
func (s *IdentitySubjectStore) EnsureExternalIdentityUser(
	ctx context.Context,
	provision ExternalIdentityProvision,
) (string, error) {
	provision, err := normalizeExternalIdentityProvision(provision)
	if err != nil {
		return "", err
	}
	tx, err := s.beginLocalIdentityTx(ctx)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, externalIdentityProvisionLockQuery,
		"eshu:external-identity:"+provision.SubjectIDHash); err != nil {
		return "", fmt.Errorf("lock external identity provisioning: %w", err)
	}
	userID, err := ensureExternalIdentityUserRow(ctx, tx, provision)
	if err != nil {
		return "", err
	}
	if err := syncExternalIdentityMembership(ctx, tx, provision, userID); err != nil {
		return "", err
	}
	effective, err := syncExternalIdentityRoles(ctx, tx, provision, userID)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit external identity provisioning: %w", err)
	}
	committed = true
	if effective == 0 {
		slog.WarnContext(ctx, "external identity holds no active durable role; personal token refused",
			"source", string(provision.Source), "tenant_id", provision.TenantID, "workspace_id", provision.WorkspaceID)
		return userID, ErrExternalIdentityNoDurableRoles
	}
	return userID, nil
}

func normalizeExternalIdentityProvision(p ExternalIdentityProvision) (ExternalIdentityProvision, error) {
	p.NewUserID = strings.TrimSpace(p.NewUserID)
	p.TenantID = strings.TrimSpace(p.TenantID)
	p.WorkspaceID = strings.TrimSpace(p.WorkspaceID)
	p.SubjectIDHash = strings.TrimSpace(p.SubjectIDHash)
	p.PolicyRevisionHash = strings.TrimSpace(p.PolicyRevisionHash)
	p.RoleIDs = cleanBrowserSessionStrings(p.RoleIDs)
	p.ObservedAt = p.ObservedAt.UTC()
	switch p.Source {
	case ExternalIdentitySourceGitHub, ExternalIdentitySourceOIDC:
	default:
		return p, fmt.Errorf("external identity provisioning source %q is not supported", p.Source)
	}
	switch {
	case p.NewUserID == "", p.TenantID == "", p.WorkspaceID == "", p.SubjectIDHash == "", p.PolicyRevisionHash == "":
		return p, errors.New("external identity provisioning requires user, tenant, workspace, subject, and policy revision")
	case len(p.RoleIDs) == 0:
		return p, errors.New("external identity provisioning requires at least one role")
	case p.ObservedAt.IsZero():
		return p, errors.New("external identity provisioning requires observed_at")
	}
	return p, nil
}

// ensureExternalIdentityUserRow inserts the user row when absent and reads back
// the winning row. A row that is disabled or tombstoned is refused, never
// reactivated.
func ensureExternalIdentityUserRow(
	ctx context.Context,
	tx db.ExecQueryer,
	p ExternalIdentityProvision,
) (string, error) {
	created, err := tx.ExecContext(ctx, insertExternalIdentityUserQuery, p.NewUserID, p.SubjectIDHash, p.ObservedAt)
	if err != nil {
		return "", fmt.Errorf("insert external identity user: %w", err)
	}
	rows, err := tx.QueryContext(ctx, selectExternalIdentityUserQuery, p.SubjectIDHash)
	if err != nil {
		return "", fmt.Errorf("select external identity user: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("select external identity user: %w", err)
		}
		return "", errors.New("select external identity user returned no row after insert")
	}
	var userID string
	var usable bool
	if err := rows.Scan(&userID, &usable); err != nil {
		return "", fmt.Errorf("scan external identity user: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("select external identity user: %w", err)
	}
	if !usable {
		return "", ErrExternalIdentityInactive
	}
	if n, err := created.RowsAffected(); err == nil && n > 0 {
		slog.InfoContext(ctx, "external identity user provisioned",
			"source", string(p.Source), "tenant_id", p.TenantID, "workspace_id", p.WorkspaceID, "user_id", userID)
	}
	return userID, nil
}

func syncExternalIdentityMembership(
	ctx context.Context,
	tx db.ExecQueryer,
	p ExternalIdentityProvision,
	userID string,
) error {
	rows, err := tx.QueryContext(ctx, upsertExternalIdentityMembershipQuery,
		p.TenantID, p.WorkspaceID, userID, string(p.Source), p.PolicyRevisionHash, p.ObservedAt)
	if err != nil {
		return fmt.Errorf("upsert external identity membership: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("upsert external identity membership: %w", err)
		}
		return ErrExternalIdentityInactive
	}
	return rows.Err()
}

// syncExternalIdentityRoles mirrors the session roles and returns how many
// active effective roles the subject now holds.
func syncExternalIdentityRoles(
	ctx context.Context,
	tx db.ExecQueryer,
	p ExternalIdentityProvision,
	userID string,
) (int, error) {
	if _, err := tx.ExecContext(ctx, upsertExternalIdentityRolesQuery,
		p.TenantID, p.WorkspaceID, userID, string(p.Source), p.PolicyRevisionHash, p.ObservedAt, p.RoleIDs); err != nil {
		return 0, fmt.Errorf("upsert external identity roles: %w", err)
	}
	if _, err := tx.ExecContext(ctx, revokeStaleExternalIdentityRolesQuery,
		p.TenantID, p.WorkspaceID, userID, string(p.Source), p.ObservedAt, p.RoleIDs); err != nil {
		return 0, fmt.Errorf("revoke stale external identity roles: %w", err)
	}
	rows, err := tx.QueryContext(ctx, countExternalIdentityEffectiveRolesQuery,
		p.TenantID, p.WorkspaceID, userID, p.ObservedAt)
	if err != nil {
		return 0, fmt.Errorf("count external identity roles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("count external identity roles: %w", err)
		}
		return 0, errors.New("count external identity roles returned no row")
	}
	var count int
	if err := rows.Scan(&count); err != nil {
		return 0, fmt.Errorf("scan external identity role count: %w", err)
	}
	return count, rows.Err()
}

// ExternalIdentitySourceForSubjectClass maps a browser-session SubjectClass to
// the sync source EnsureExternalIdentityUser accepts. ok is false for every
// class that must not be provisioned this way, including SAML (its login
// already resolves through a durable user) and local users.
func ExternalIdentitySourceForSubjectClass(subjectClass string) (ExternalIdentitySource, bool) {
	switch subjectClass {
	case "external_github_user":
		return ExternalIdentitySourceGitHub, true
	case "external_oidc_user":
		return ExternalIdentitySourceOIDC, true
	default:
		return "", false
	}
}
