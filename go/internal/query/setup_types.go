// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"time"
)

// ErrSetupUsernameConflict indicates a requested setup admin new_username is
// already held by another identity user.
var ErrSetupUsernameConflict = errors.New("setup admin username already exists")

// ErrSetupAlreadyCompleted indicates first-run setup was already sealed via
// setup_completed_at.
var ErrSetupAlreadyCompleted = errors.New("first-run setup is already completed")

// ErrSetupCredentialsConsumed indicates step 3 (MFA enrollment) already
// consumed the setup credentials; only authenticated step 4 completion remains.
var ErrSetupCredentialsConsumed = errors.New("setup bootstrap credentials have already been consumed")

// SetupStore is the query-layer port for the first-run setup wizard
// (epic #4962, issue #4965, issue #12776). It never touches secretcrypto or
// DEK material directly — that stays in the cmd/api / core/auth adapter,
// mirroring the split go/cmd/eshu-local-api/seed_initial_admin.go already uses
// (handlers depend on ports, not concrete backend drivers). Every method here
// receives or returns already-hashed/already-verified values, the same "caller
// hashes/seals, store only persists" split LocalIdentityStore uses.
// SetupAdmissionContractVersion versions the #8872 admission-contract
// shape for the first-run setup wizard (epic #4962, issue #4965, #12776).
// Canonical mutations persist through explicit core-owned admission
// contracts: eshu-api keeps the HTTP shape and calls this versioned port,
// which the core-owned Postgres implementation satisfies. A renamed,
// added, removed, or re-signed method fails the frozen method-set test
// until that list is deliberately updated in the same diff; bump this
// version alongside so dest consumers can pin the shape they code against.
// Field-level input-shape changes remain a documented convention.
const SetupAdmissionContractVersion = "v1"

// SetupAdmission is the versioned admission-contract port the API handler
// depends on instead of a direct table handle. It aliases the narrow setup
// store so existing fakes and the core-owned Postgres implementation keep
// satisfying it unchanged.
type SetupAdmission = SetupStore

type SetupStore interface {
	// SetupNeeded reports whether the wizard should still be reachable: the
	// fixed bootstrap slot exists and setup_completed_at IS NULL. Every
	// mutating setup route MUST re-check this and fail closed with 410 Gone
	// when it returns false — once setup_completed_at is recorded, the wizard
	// stays permanently closed even across credential resets or ESHU_SETUP_TOKEN.
	SetupNeeded(ctx context.Context) (bool, error)
	// SetupClaimOpen reports whether pre-auth steps 1-3 (claim, admin, mfa)
	// are still open: setup_completed_at IS NULL AND consumed_at IS NULL.
	// Once step 3 consumes credentials (including defer_seal=true), steps 1-3
	// reject both generated credentials and ESHU_SETUP_TOKEN[_FILE], leaving
	// only authenticated POST /api/v0/auth/setup/complete open (#12776).
	SetupClaimOpen(ctx context.Context) (bool, error)
	// VerifyBootstrapCredential checks submitted plaintext username/password
	// against the sealed bootstrap credential envelope. ok is false for any
	// mismatch, missing, or already-consumed credential — the caller never
	// learns which, so a wrong guess cannot be used to probe instance state.
	VerifyBootstrapCredential(ctx context.Context, username, password string) (ok bool, err error)
	// ResolveSetupOwner resolves the identity the bootstrap credential
	// belongs to, for the admin update and MFA rotation calls that follow a
	// successful claim.
	ResolveSetupOwner(ctx context.Context) (SetupOwner, error)
	// UpdateSetupAdmin atomically updates the setup owner's local password and,
	// when NewSubjectIDHash differs from CurrentSubjectIDHash, renames the
	// owner's login identity (subject_id_hash and profile_handle_hash) while
	// preserving memberships and owner role assignments (#12776).
	UpdateSetupAdmin(ctx context.Context, update SetupAdminUpdate) error
	// CompleteSetupMFA atomically rotates the owner's MFA recovery-code
	// factor and consumes (and, unless DeferSeal is true, permanently seals
	// via setup_completed_at) the bootstrap credential in one advisory-locked
	// transaction (#4990, #12776). completed is false with no error when a
	// concurrent caller already won — the caller's generated recovery codes
	// were never persisted and MUST be discarded.
	CompleteSetupMFA(ctx context.Context, in CompleteSetupMFAInput) (completed bool, err error)
	// CompleteSetup atomically seals setup_completed_at and destroys any
	// remaining bootstrap credential envelope for the fixed bootstrap slot
	// (Step 4 POST /api/v0/auth/setup/complete, #12776). completed is false
	// with no error when setup was already sealed by a concurrent request.
	CompleteSetup(ctx context.Context, completedAt time.Time) (completed bool, err error)
}

// SetupAdminUpdate carries the atomic step-2 admin password rotation and
// optional username rename inputs.
type SetupAdminUpdate struct {
	TenantID             string
	WorkspaceID          string
	CurrentSubjectIDHash string
	NewSubjectIDHash     string
	NewProfileHandleHash string
	Password             LocalIdentityPasswordReset
}

// CompleteSetupMFAInput carries the caller-hashed recovery codes and owner
// identity CompleteSetupMFA needs to atomically rotate MFA and consume (and
// optionally seal) the bootstrap credential.
type CompleteSetupMFAInput struct {
	TenantID            string
	WorkspaceID         string
	SubjectIDHash       string
	UserID              string
	MFAFactorID         string
	MFAFactorKind       string
	MFACredentialHandle string
	RecoveryCodeHashes  []string
	DeferSeal           bool
	Now                 time.Time
}

// SetupOwner identifies the local identity the bootstrap credential belongs
// to, resolved after a successful claim.
type SetupOwner struct {
	UserID        string
	SubjectIDHash string
	TenantID      string
	WorkspaceID   string
}

// SetupStateResponse is the public, pre-auth GET /api/v0/auth/setup-state body.
type SetupStateResponse struct {
	NeedsSetup    bool   `json:"needs_setup"`
	BootstrapMode string `json:"bootstrap_mode"`
	ClaimMode     string `json:"claim_mode"`
}

// SetupCompleteResponse is returned by the MFA-enrollment step (step 3). It
// carries the newly generated recovery codes exactly once — the console must
// render them with copy-all and download, and must not advance past this
// step until the operator confirms they saved them. The codes are never
// logged or persisted in clear text; only their hashes reach storage.
type SetupCompleteResponse struct {
	Status            string                     `json:"status"`
	RecoveryCodes     []string                   `json:"recovery_codes"`
	Auth              BrowserSessionAuthResponse `json:"auth"`
	CSRFToken         string                     `json:"csrf_token,omitempty"`
	IdleExpiresAt     time.Time                  `json:"idle_expires_at,omitempty"`
	AbsoluteExpiresAt time.Time                  `json:"absolute_expires_at,omitempty"`
}

// SetupSealResponse is returned by POST /api/v0/auth/setup/complete (step 4).
type SetupSealResponse struct {
	Status           string    `json:"status"`
	SetupCompletedAt time.Time `json:"setup_completed_at"`
}
