// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// The MFA recovery-code issuance contract lives in auth (D13, #9669); these
// aliases keep the wizard and its tests pinned to the identical count and
// per-code entropy.
const (
	setupRecoveryCodeCount = auth.MFARecoveryCodeCount
	setupRecoveryCodeBytes = auth.MFARecoveryCodeBytes
)

// handleCompleteMFA is the wizard's MFA-enrollment step (step 3): reprove the
// bootstrap credential or setup_token, generate a fresh set of MFA recovery
// codes, issue the authenticated owner browser session, and then atomically
// rotate MFA and consume (and, unless defer_seal is true, permanently seal via
// setup_completed_at) the bootstrap credential (#4965, #4990, #12776).
func (h *SetupHandler) handleCompleteMFA(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !h.requireSetupOpen(w, r) || !h.requireSetupClaimOpen(w, r, "mfa") {
		return
	}
	var req setupMFARequest
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid setup mfa request"+UnknownFieldSuffix(err))
		return
	}
	owner, ok := h.verifyAndResolveOwner(w, r, req.Username, req.Password, req.SetupToken, "mfa")
	if !ok {
		return
	}
	codes, err := h.generateRecoveryCodes()
	if err != nil {
		h.recordOutcome(r, "mfa_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupRecoveryCodesFailedMessage)
		return
	}
	now := h.now()

	issued, sessionOK := issueLocalSessionCookies(
		w, r, h.Sessions, h.newSecret, now, h.idleTimeout(), h.absoluteTimeout(), h.cookieSecureMode(),
		LocalIdentityAuthContext{
			TenantID:      owner.TenantID,
			WorkspaceID:   owner.WorkspaceID,
			SubjectIDHash: owner.SubjectIDHash,
			SubjectClass:  "local_user",
			AllScopes:     true,
		},
	)
	if !sessionOK {
		h.recordOutcome(r, "mfa_error")
		return
	}

	mfaFactorID, err := h.newID()
	if err != nil {
		h.recordOutcome(r, "mfa_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupCompleteFailedMessage)
		return
	}

	completed, err := h.Store.CompleteSetupMFA(r.Context(), CompleteSetupMFAInput{
		TenantID:           owner.TenantID,
		WorkspaceID:        owner.WorkspaceID,
		SubjectIDHash:      owner.SubjectIDHash,
		UserID:             owner.UserID,
		MFAFactorID:        mfaFactorID,
		MFAFactorKind:      "recovery_code",
		RecoveryCodeHashes: localIdentityHashes(codes),
		DeferSeal:          req.DeferSeal,
		Now:                now,
	})
	if err != nil {
		h.recordOutcome(r, "mfa_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupCompleteFailedMessage)
		return
	}
	if !completed {
		// Never emit Set-Cookie on a 409 losing race (issue #12776 P3-6):
		// headers have not been flushed yet, so stripping Set-Cookie guarantees
		// the losing caller receives no session cookies alongside the 409.
		w.Header().Del("Set-Cookie")
		h.auditSetup(r, governanceaudit.DecisionDenied, "setup_mfa_concurrent_completion")
		h.recordOutcome(r, "mfa_denied")
		WriteError(w, http.StatusConflict, "setup was already completed by a concurrent request")
		return
	}

	status := "completed"
	auditReason := "setup_completed"
	if req.DeferSeal {
		status = "mfa_enrolled"
		auditReason = "setup_mfa_enrolled"
	}
	h.auditSetup(r, governanceaudit.DecisionAllowed, auditReason)
	h.recordOutcome(r, "mfa_allowed")
	WriteJSON(w, http.StatusOK, SetupCompleteResponse{
		Status:            status,
		RecoveryCodes:     codes,
		Auth:              issued.Auth,
		CSRFToken:         issued.CSRFToken,
		IdleExpiresAt:     issued.IdleExpiresAt,
		AbsoluteExpiresAt: issued.AbsoluteExpiresAt,
	})
}

// handleCompleteSetup is step 4 of the setup wizard (issue #12776): requires
// an authenticated owner/all-scope session (issued by step 3 with
// defer_seal=true or by local login), atomically records setup_completed_at,
// and permanently seals every /api/v0/auth/setup/* route shut (410 Gone).
func (h *SetupHandler) handleCompleteSetup(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	authCtx, ok := AuthContextFromContext(r.Context())
	if !ok || (authCtx.Mode == "" && !authCtx.AllScopes && authCtx.SubjectIDHash == "") {
		WriteError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if !authCtx.AllScopes {
		h.auditSetupActor(r, authCtx, governanceaudit.DecisionDenied, "setup_complete_forbidden")
		h.recordOutcome(r, "complete_denied")
		WriteError(w, http.StatusForbidden, "owner or administrator role is required to complete setup")
		return
	}
	if !h.requireSetupOpen(w, r) {
		return
	}
	if err := decodeOptionalSetupCompleteBody(r); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid setup complete request"+UnknownFieldSuffix(err))
		return
	}

	now := h.now()
	completed, err := h.Store.CompleteSetup(r.Context(), now)
	if err != nil {
		h.recordOutcome(r, "complete_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, setupCompleteFailedMessage)
		return
	}
	if !completed {
		h.auditSetupActor(r, authCtx, governanceaudit.DecisionDenied, "setup_complete_concurrent_completion")
		h.recordOutcome(r, "complete_denied")
		WriteError(w, http.StatusConflict, "setup was already completed by a concurrent request")
		return
	}

	h.auditSetupActor(r, authCtx, governanceaudit.DecisionAllowed, "setup_completed")
	h.recordOutcome(r, "complete_allowed")
	WriteJSON(w, http.StatusOK, SetupSealResponse{
		Status:           "completed",
		SetupCompletedAt: now,
	})
}

// decodeOptionalSetupCompleteBody permits an empty body or `{}` while still
// rejecting malformed JSON or unknown fields via ReadJSON.
func decodeOptionalSetupCompleteBody(r *http.Request) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	cloned := r.Clone(r.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(raw))
	var req setupCompleteRequest
	return ReadJSON(cloned, &req)
}

// generateRecoveryCodes delegates to the auth-owned issuance contract. It
// does not use h.newSecret, which tests override with a deterministic
// sequence for session-secret assertions, so a NewSecret double never makes
// recovery codes predictable. Production always reads crypto/rand; only
// package tests set readEntropy, to drive the failure step.
func (h *SetupHandler) generateRecoveryCodes() ([]string, error) {
	readEntropy := h.readEntropy
	if readEntropy == nil {
		readEntropy = rand.Read
	}
	return auth.GenerateMFARecoveryCodes(readEntropy)
}
