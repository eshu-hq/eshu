// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Fixed messages for setup wizard step failures (#7674), answered through
// tracing.WriteServerFailure: 500 with the cause on the request span, or 499
// on a client cancel. A store error never reaches the body, and a wrong
// bootstrap credential still answers the same 401 for every cause.
const (
	setupStateFailedMessage           = "failed to determine setup state"
	setupCredentialCheckFailedMessage = "failed to verify bootstrap credential"
	setupOwnerResolveFailedMessage    = "failed to resolve setup owner"
	setupAdminPasswordFailedMessage   = "failed to set administrator password"
	setupRecoveryCodesFailedMessage   = "failed to generate recovery codes"
	setupCompleteFailedMessage        = "failed to complete setup"
)

// SetupClaimMode constants reported by GET /api/v0/auth/setup-state.
const (
	SetupClaimModeGeneratedCredential = "generated_credential"
	SetupClaimModeSetupToken          = "setup_token"
	SetupClaimModeSealed              = "sealed"
)

// MinSetupTokenLength is the minimum trimmed byte length accepted for
// ESHU_SETUP_TOKEN[_FILE] (issue #12776). Tokens shorter than 32 bytes fail
// closed.
const MinSetupTokenLength = 32

// NewSetupTokenVerifier returns a constant-time verifier for an operator-
// supplied ESHU_SETUP_TOKEN[_FILE] value using SHA-256 digests and
// crypto/subtle.ConstantTimeCompare so input length never leaks timing
// information. A blank, whitespace-only, or short (<32 byte) token fails
// closed by returning nil.
func NewSetupTokenVerifier(token string) func(string) bool {
	trimmed := strings.TrimSpace(token)
	if len(trimmed) < MinSetupTokenLength {
		return nil
	}
	want := sha256.Sum256([]byte(trimmed))
	return func(candidate string) bool {
		candidate = strings.TrimSpace(candidate)
		if len(candidate) < MinSetupTokenLength {
			return false
		}
		got := sha256.Sum256([]byte(candidate))
		return subtle.ConstantTimeCompare(got[:], want[:]) == 1
	}
}

// SetupHandler serves the first-run setup wizard routes (epic #4962, issue
// #4965, issue #12776): the pre-auth setup-state check, the bootstrap claim
// step, the first-administrator credentials step (with optional username
// rename), the MFA-enrollment step, and the authenticated step-4 seal endpoint
// (POST /api/v0/auth/setup/complete in setup_mfa_handler.go).
type SetupHandler struct {
	Store           SetupStore
	Sessions        BrowserSessionStore
	Audit           GovernanceAuditAppender
	Instruments     *telemetry.Instruments
	NewSecret       func() (string, error)
	Now             func() time.Time
	PasswordCost    int
	IdleTimeout     time.Duration
	AbsoluteTimeout time.Duration
	// CookieSecure selects the Secure-attribute policy for the session cookie
	// issued on wizard step 3. Empty defaults to CookieSecureAuto (#4964).
	CookieSecure CookieSecureMode
	// BootstrapMode echoes ESHU_AUTH_BOOTSTRAP_MODE in the setup-state
	// response so the console can render mode-appropriate guidance. It does
	// not gate any behavior here — SetupNeeded's seal signal is the single
	// source of truth for whether the wizard is reachable.
	BootstrapMode string
	// SetupTokenVerifier checks a submitted setup_token against
	// ESHU_SETUP_TOKEN[_FILE] in constant time (NewSetupTokenVerifier). Nil
	// means setup-token claim is not configured. Ignored once setup is sealed.
	SetupTokenVerifier func(string) bool
	// readEntropy fills the recovery-code buffers. Nil means crypto/rand.Read;
	// tests set it to drive the recovery-code failure step.
	readEntropy func([]byte) (int, error)
}

// Mount registers first-run setup wizard routes. auth.go's publicHTTPPaths
// MUST list the pre-auth routes (setup-state, setup/claim, setup/admin,
// setup/mfa), while POST /api/v0/auth/setup/complete stays authenticated
// behind AuthMiddleware and requires an owner/all-scope session (#12776).
func (h *SetupHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/auth/setup-state", h.handleState)
	mux.HandleFunc("POST /api/v0/auth/setup/claim", h.handleClaim)
	mux.HandleFunc("POST /api/v0/auth/setup/admin", h.handleCreateAdmin)
	mux.HandleFunc("POST /api/v0/auth/setup/mfa", h.handleCompleteMFA)
	mux.HandleFunc("POST /api/v0/auth/setup/complete", h.handleCompleteSetup)
}

func (h *SetupHandler) handleState(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	needed, err := h.Store.SetupNeeded(r.Context())
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupStateFailedMessage)
		return
	}
	claimMode := SetupClaimModeSealed
	if needed {
		if h.SetupTokenVerifier != nil {
			claimMode = SetupClaimModeSetupToken
		} else {
			claimMode = SetupClaimModeGeneratedCredential
		}
	}
	WriteJSON(w, http.StatusOK, SetupStateResponse{
		NeedsSetup:    needed,
		BootstrapMode: h.BootstrapMode,
		ClaimMode:     claimMode,
	})
}

func (h *SetupHandler) handleClaim(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !h.requireSetupOpen(w, r) || !h.requireSetupClaimOpen(w, r, "claim") {
		return
	}
	var req setupClaimRequest
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid setup claim request"+UnknownFieldSuffix(err))
		return
	}
	ok, err := h.verifySetupProof(r.Context(), req.Username, req.Password, req.SetupToken)
	if err != nil {
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_claim_error")
		h.recordOutcome(r, "claim_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupCredentialCheckFailedMessage)
		return
	}
	if !ok {
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_claim_invalid")
		h.recordOutcome(r, "claim_denied")
		WriteError(w, http.StatusUnauthorized, setupInvalidCredentialMessage)
		return
	}
	h.auditSetup(r, governanceaudit.DecisionAllowed, "setup_claimed")
	h.recordOutcome(r, "claim_allowed")
	WriteJSON(w, http.StatusOK, map[string]any{"status": "claimed"})
}

func (h *SetupHandler) handleCreateAdmin(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !h.requireSetupOpen(w, r) || !h.requireSetupClaimOpen(w, r, "admin") {
		return
	}
	var req setupAdminRequest
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid setup admin request"+UnknownFieldSuffix(err))
		return
	}
	if err := validateSetupNewPassword(req.NewPassword); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	newUsername, err := validateSetupNewUsername(req.NewUsername)
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	owner, ok := h.verifyAndResolveOwner(w, r, req.Username, req.Password, req.SetupToken, "admin")
	if !ok {
		return
	}
	passwordHash, err := h.hashPassword(req.NewPassword)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid new password")
		return
	}
	credentialID, err := h.newID()
	if err != nil {
		h.recordOutcome(r, "admin_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupAdminPasswordFailedMessage)
		return
	}
	now := h.now()
	var newSubjectHash, newProfileHash string
	if newUsername != "" {
		newSubjectHash = localIdentityHash(newUsername)
		newProfileHash = newSubjectHash
	}
	if err := h.Store.UpdateSetupAdmin(r.Context(), SetupAdminUpdate{
		TenantID:             owner.TenantID,
		WorkspaceID:          owner.WorkspaceID,
		CurrentSubjectIDHash: owner.SubjectIDHash,
		NewSubjectIDHash:     newSubjectHash,
		NewProfileHandleHash: newProfileHash,
		Password: LocalIdentityPasswordReset{
			UserID:                 owner.UserID,
			CredentialID:           credentialID,
			PasswordHash:           passwordHash,
			PasswordAlgorithm:      "bcrypt",
			PasswordParametersHash: localIdentityHash("bcrypt"),
			ResetAt:                now,
		},
	}); err != nil {
		if errors.Is(err, ErrSetupUsernameConflict) {
			h.auditSetup(r, governanceaudit.DecisionDenied, "setup_admin_username_conflict")
			h.recordOutcome(r, "admin_denied")
			WriteError(w, http.StatusConflict, "new_username is already in use")
			return
		}
		if errors.Is(err, ErrSetupAlreadyCompleted) {
			WriteError(w, http.StatusGone, "first-run setup is no longer available; this instance already has an identity")
			return
		}
		if errors.Is(err, ErrSetupCredentialsConsumed) {
			h.auditSetup(r, governanceaudit.DecisionDenied, "setup_admin_already_consumed")
			h.recordOutcome(r, "admin_denied")
			WriteError(w, http.StatusConflict, setupCredentialsConsumedMessage)
			return
		}
		h.recordOutcome(r, "admin_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupAdminPasswordFailedMessage)
		return
	}
	h.auditSetup(r, governanceaudit.DecisionAllowed, "setup_admin_password_set")
	h.recordOutcome(r, "admin_allowed")
	resp := map[string]any{
		"status":       "admin_created",
		"tenant_id":    owner.TenantID,
		"workspace_id": owner.WorkspaceID,
	}
	if newUsername != "" {
		resp["username"] = newUsername
	}
	WriteJSON(w, http.StatusOK, resp)
}

// verifySetupProof checks either the submitted setup_token (when non-empty,
// against ESHU_SETUP_TOKEN[_FILE] in constant time) or the bootstrap
// username/password against the sealed envelope.
func (h *SetupHandler) verifySetupProof(
	ctx context.Context,
	username, password, setupToken string,
) (bool, error) {
	if strings.TrimSpace(setupToken) != "" {
		if h.SetupTokenVerifier == nil {
			return false, nil
		}
		return h.SetupTokenVerifier(setupToken), nil
	}
	return h.Store.VerifyBootstrapCredential(ctx, username, password)
}

// verifyAndResolveOwner reproves the bootstrap credential or setup_token and
// resolves its owning identity, the shared prelude for the admin and MFA
// steps. On failure it writes the response itself and returns ok=false.
func (h *SetupHandler) verifyAndResolveOwner(
	w http.ResponseWriter,
	r *http.Request,
	username, password, setupToken, step string,
) (SetupOwner, bool) {
	ok, err := h.verifySetupProof(r.Context(), username, password, setupToken)
	if err != nil {
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_"+step+"_error")
		h.recordOutcome(r, step+"_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupCredentialCheckFailedMessage)
		return SetupOwner{}, false
	}
	if !ok {
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_"+step+"_invalid")
		h.recordOutcome(r, step+"_denied")
		WriteError(w, http.StatusUnauthorized, setupInvalidCredentialMessage)
		return SetupOwner{}, false
	}
	owner, err := h.Store.ResolveSetupOwner(r.Context())
	if err != nil {
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_"+step+"_owner_unresolved")
		h.recordOutcome(r, step+"_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupOwnerResolveFailedMessage)
		return SetupOwner{}, false
	}
	return owner, true
}

// requireSetupOpen re-checks SetupNeeded on every mutating call and fails
// closed with 410 Gone once it returns false, so the wizard cannot be
// re-entered after completion or after any identity otherwise comes to
// exist (#4965, #12776 permanent-sealing requirement).
func (h *SetupHandler) requireSetupOpen(w http.ResponseWriter, r *http.Request) bool {
	needed, err := h.Store.SetupNeeded(r.Context())
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupStateFailedMessage)
		return false
	}
	if !needed {
		WriteError(w, http.StatusGone, "first-run setup is no longer available; this instance already has an identity")
		return false
	}
	return true
}

// requireSetupClaimOpen rejects pre-auth steps 1-3 once step 3 (including
// defer_seal=true) has already consumed the bootstrap credentials, preventing
// ESHU_SETUP_TOKEN[_FILE] or generated credentials from re-entering steps 1-3
// while authenticated step 4 (POST /api/v0/auth/setup/complete) remains open
// (issue #12776).
func (h *SetupHandler) requireSetupClaimOpen(w http.ResponseWriter, r *http.Request, step string) bool {
	open, err := h.Store.SetupClaimOpen(r.Context())
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupStateFailedMessage)
		return false
	}
	if !open {
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_"+step+"_already_consumed")
		h.recordOutcome(r, step+"_denied")
		WriteError(w, http.StatusConflict, setupCredentialsConsumedMessage)
		return false
	}
	return true
}

const (
	setupCredentialsConsumedMessage = "setup credentials were already finalized; complete setup via POST /api/v0/auth/setup/complete"
	setupInvalidCredentialMessage   = "invalid setup credential or setup token; " +
		"verify ESHU_SETUP_TOKEN[_FILE] if configured, or retrieve/reset the bootstrap credential with " +
		"`eshu admin initial-credential` or `eshu admin reset-initial-credential`"
)

const (
	setupMinPasswordLength = 12
	setupMinUsernameLength = 2
	setupMaxUsernameLength = 128
)

// validateSetupNewPassword enforces the wizard's server-side password floor.
func validateSetupNewPassword(newPassword string) error {
	if strings.TrimSpace(newPassword) == "" {
		return errors.New("new_password is required")
	}
	if len(newPassword) < setupMinPasswordLength {
		return fmt.Errorf("new_password must be at least %d characters", setupMinPasswordLength)
	}
	return nil
}

// validateSetupNewUsername validates an optional super-user username override
// for setup step 2. An omitted (empty) field returns ("", nil) to keep the
// existing username unchanged; a whitespace-only or malformed handle is
// rejected with a bounded validation error.
func validateSetupNewUsername(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("new_username must not be blank")
	}
	if len(trimmed) < setupMinUsernameLength || len(trimmed) > setupMaxUsernameLength {
		return "", fmt.Errorf("new_username must be between %d and %d characters", setupMinUsernameLength, setupMaxUsernameLength)
	}
	if !isASCIIAlphaNum(trimmed[0]) {
		return "", errors.New("new_username must start with an ASCII letter or digit")
	}
	for i := 0; i < len(trimmed); i++ {
		if !isSetupUsernameChar(trimmed[i]) {
			return "", errors.New("new_username may contain only ASCII letters, digits, '.', '_', '-', '@', or '+'")
		}
	}
	return trimmed, nil
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isSetupUsernameChar(b byte) bool {
	if isASCIIAlphaNum(b) {
		return true
	}
	switch b {
	case '.', '_', '-', '@', '+':
		return true
	default:
		return false
	}
}
