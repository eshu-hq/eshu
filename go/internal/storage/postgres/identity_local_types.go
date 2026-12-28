// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"time"
)

const (
	defaultLocalIdentityLockoutThreshold = 5
	defaultLocalIdentityLockoutWindow    = 15 * time.Minute
	localIdentityOwnerRoleID             = "owner"
)

// Local identity sentinel errors keep handler mapping stable without exposing
// credential material or account existence beyond the intended status.
var (
	ErrLocalIdentityAdminMFARequired      = errors.New("local identity admin mfa required")
	ErrLocalIdentityBootstrapCompleted    = errors.New("local identity bootstrap already completed")
	ErrLocalIdentityBreakGlassUnavailable = errors.New("local identity break-glass recovery unavailable")
	ErrLocalIdentityInvitationRequired    = errors.New("local identity invitation required")
	ErrLocalIdentityAPITokenUnavailable   = errors.New("local identity api token unavailable")
	ErrLocalIdentityTransactionRequired   = errors.New("local identity store transaction support is required")
	// ErrLocalIdentityMFARequiredByPolicy means the tenant's sign-in policy
	// has RequireMFAForAllUsers=true (issue #4968) and this invitation
	// acceptance did not enroll an MFA factor. Distinct from
	// ErrLocalIdentityAdminMFARequired, which is the unconditional
	// admin/owner-bootstrap MFA requirement independent of tenant policy.
	ErrLocalIdentityMFARequiredByPolicy = errors.New("local identity mfa required by tenant sign-in policy")
)

// LocalIdentityBootstrapRecord contains hash-only first-owner setup state.
type LocalIdentityBootstrapRecord struct {
	TenantID               string
	WorkspaceID            string
	UserID                 string
	SubjectIDHash          string
	ProfileHandleHash      string
	PasswordHash           string
	PasswordAlgorithm      string
	PasswordParametersHash string
	MFAFactorID            string
	MFAFactorKind          string
	MFACredentialHandle    string
	RecoveryCodeHashes     []string
	PolicyRevisionHash     string
	CreatedAt              time.Time
	// MustChangePassword forces a rotation before this credential can ever
	// obtain a full session (issue #4976). Set true only for the
	// ESHU_ADMIN_USERNAME/PASSWORD[_FILE]-seeded bootstrap admin
	// (go/cmd/core-api/seed.go seedCoreBootstrapAdminFromEnv); the
	// ESHU_AUTH_BOOTSTRAP_MODE=generated path sets it false because the
	// first-run setup wizard (#4965) already achieves effective rotation.
	MustChangePassword bool
}

// LocalIdentityInvitationRecord stores one hash-only invite and role assignment.
type LocalIdentityInvitationRecord struct {
	InviteID             string
	TenantID             string
	WorkspaceID          string
	InviteCodeHash       string
	InviteeHandleHash    string
	InviterSubjectIDHash string
	RoleID               string
	Status               string
	PolicyRevisionHash   string
	ExpiresAt            time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// LocalIdentityInvitationAcceptance creates a user from a live invitation.
type LocalIdentityInvitationAcceptance struct {
	InviteCodeHash         string
	UserID                 string
	SubjectIDHash          string
	ProfileHandleHash      string
	PasswordHash           string
	PasswordAlgorithm      string
	PasswordParametersHash string
	MFAFactorID            string
	MFAFactorKind          string
	MFACredentialHandle    string
	RecoveryCodeHashes     []string
	AcceptedAt             time.Time
}

// LocalIdentityAuthContext is the authorization context resolved for a
// break-glass local identity.
//
// RoleIDs, PermissionCatalogEnforced, AllowedPermissionFeatures, and
// AllowedPermissionDataClasses carry the same permission-catalog snapshot a
// scoped token for the same roles would carry, so a cookie session enforces
// identically. They are populated only for non-all-scope (non-admin) logins;
// all-scope sessions keep PermissionCatalogEnforced=false and remain fail-open.
type LocalIdentityAuthContext struct {
	TenantID                     string
	WorkspaceID                  string
	SubjectIDHash                string
	SubjectClass                 string
	PolicyRevisionHash           string
	AllScopes                    bool
	RoleIDs                      []string
	PermissionCatalogEnforced    bool
	AllowedPermissionFeatures    []string
	AllowedPermissionDataClasses []string
}

// LocalIdentityPasswordReset rotates the local password and clears lockout.
type LocalIdentityPasswordReset struct {
	UserID                 string
	CredentialID           string
	PasswordHash           string
	PasswordAlgorithm      string
	PasswordParametersHash string
	ResetAt                time.Time
}

// LocalIdentityMFAReset revokes old MFA factors and installs recovery hashes.
type LocalIdentityMFAReset struct {
	UserID              string
	MFAFactorID         string
	MFAFactorKind       string
	MFACredentialHandle string
	RecoveryCodeHashes  []string
	ResetAt             time.Time
}

// LocalIdentityDisableUser disables a user and revokes active local sessions.
type LocalIdentityDisableUser struct {
	UserID     string
	DisabledAt time.Time
}

// LocalIdentityBreakGlassWindow stores one operator-enabled recovery window.
type LocalIdentityBreakGlassWindow struct {
	RecoveryID         string
	TenantID           string
	WorkspaceID        string
	SubjectIDHash      string
	BreakGlassCodeHash string
	Status             string
	ReasonCode         string
	PolicyRevisionHash string
	EnabledAt          time.Time
	ExpiresAt          time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// LocalIdentityBreakGlassAttempt resolves a time-boxed recovery proof.
type LocalIdentityBreakGlassAttempt struct {
	BreakGlassCodeHash string
	Now                time.Time
}

// LocalIdentityAPITokenCreate stores one generated API token hash.
type LocalIdentityAPITokenCreate struct {
	TokenID            string
	TokenHash          string
	TokenClass         string
	TenantID           string
	WorkspaceID        string
	UserID             string
	ServicePrincipalID string
	DisplayHandleHash  string
	// DisplayLabel is the real, non-secret operator-facing label persisted as
	// plaintext (issue #3708). It is display-only and distinct from
	// DisplayHandleHash, which remains a one-way hash of the same input.
	DisplayLabel       string
	PolicyRevisionHash string
	IssuedAt           time.Time
	ExpiresAt          time.Time
}

// LocalIdentityAPITokenRevoke revokes one active generated API token.
type LocalIdentityAPITokenRevoke struct {
	TokenID     string
	TenantID    string
	WorkspaceID string
	RevokedAt   time.Time
	// OwnerSubjectIDHash, when non-empty, restricts the revoke to a token the
	// named subject owns via an atomic ownership predicate (self-service
	// revoke, issue #5164). Empty keeps the unrestricted all-scope admin path.
	OwnerSubjectIDHash string
}

// LocalIdentityAPITokenRotate atomically revokes one token and inserts its replacement.
type LocalIdentityAPITokenRotate struct {
	OldTokenID      string
	NewTokenID      string
	NewTokenHash    string
	TenantID        string
	WorkspaceID     string
	RotatedAt       time.Time
	NewTokenExpires time.Time
	// OwnerSubjectIDHash, when non-empty, restricts the rotation to a token the
	// named subject owns via an atomic ownership predicate on the replacement
	// insert (self-service rotate, issue #5164). Empty keeps the unrestricted
	// all-scope admin path.
	OwnerSubjectIDHash string
}

type localIdentityInvitationRow struct {
	InviteID           string
	TenantID           string
	WorkspaceID        string
	RoleID             string
	PolicyRevisionHash string
}
