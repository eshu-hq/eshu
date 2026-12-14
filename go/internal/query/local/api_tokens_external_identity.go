// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	// SubjectClassExternalGitHubUser is the SubjectClass a GitHub OAuth browser
	// session carries.
	SubjectClassExternalGitHubUser = "external_github_user"
	// SubjectClassExternalOIDCUser is the SubjectClass a generic or Okta OIDC
	// browser session carries.
	SubjectClassExternalOIDCUser = "external_oidc_user"
)

var (
	// ErrExternalIdentityInactive reports that an SSO subject's durable user,
	// tenant, workspace, or membership is disabled, tombstoned, or expired. The
	// handler answers 403 and never reactivates anything.
	ErrExternalIdentityInactive = errors.New("external identity is not active in this tenant workspace")
	// ErrExternalIdentityNoDurableRoles reports that an SSO session maps to no
	// active durable role, so a personal token would authenticate to nothing.
	// The handler answers 403 rather than minting a dead token.
	ErrExternalIdentityNoDurableRoles = errors.New("external identity holds no active durable role")
)

// ExternalIdentityProvision carries one SSO browser session's server-resolved
// identity to the store (#12783). Nothing here comes from a request body.
type ExternalIdentityProvision struct {
	// NewUserID is the user_id to use only when the subject has no durable row.
	NewUserID          string
	TenantID           string
	WorkspaceID        string
	SubjectIDHash      string
	SubjectClass       string
	PolicyRevisionHash string
	RoleIDs            []string
	ObservedAt         time.Time
}

// ExternalIdentityProvisioner is an optional extension of IdentityProfileLister
// for stores that can make a GitHub or OIDC SSO subject durable. It is a
// separate interface, like PagedAPITokenListStore, so the frozen session
// admission method set does not change. EnsureExternalIdentityUser must be
// idempotent and safe under concurrent calls for one subject, must write no
// local credential, and must return ErrExternalIdentityInactive or
// ErrExternalIdentityNoDurableRoles (wrapped is fine) for a refused subject.
type ExternalIdentityProvisioner interface {
	EnsureExternalIdentityUser(ctx context.Context, provision ExternalIdentityProvision) (userID string, err error)
}

// provisionableExternalSession reports whether authCtx is a server-managed
// GitHub or OIDC browser session whose durable identity this package may
// create. SAML sessions are excluded on purpose: SAML login resolves through an
// existing durable user, so their subject already resolves. A bearer-token
// context never provisions, even with an external SubjectClass.
func provisionableExternalSession(authCtx auth.AuthContext) bool {
	if authCtx.Mode != auth.AuthModeBrowserSession ||
		strings.TrimSpace(authCtx.SubjectIDHash) == "" ||
		strings.TrimSpace(authCtx.TenantID) == "" ||
		strings.TrimSpace(authCtx.WorkspaceID) == "" {
		return false
	}
	switch authCtx.SubjectClass {
	case SubjectClassExternalGitHubUser, SubjectClassExternalOIDCUser:
		return true
	default:
		return false
	}
}

// resolveSelfServiceUserID returns the caller's own internal user_id. A GitHub
// or OIDC browser session on a store that can provision makes its subject
// durable first (syncing tenant membership and roles from the session), so no
// local password account is needed. Every other caller resolves by subject
// hash exactly as before.
func (h *IdentityHandler) resolveSelfServiceUserID(
	ctx context.Context,
	authCtx auth.AuthContext,
) (string, bool, error) {
	provisioner, ok := h.Store.(ExternalIdentityProvisioner)
	if !ok || !provisionableExternalSession(authCtx) {
		return h.Store.ResolveLocalIdentityUserID(ctx, authCtx.SubjectIDHash)
	}
	newUserID := h.newID()
	if newUserID == "" {
		return "", false, errors.New("generate external identity user id")
	}
	policyRevision := strings.TrimSpace(authCtx.PolicyRevisionHash)
	if policyRevision == "" {
		policyRevision = PolicyRevision(authCtx.TenantID, authCtx.WorkspaceID)
	}
	userID, err := provisioner.EnsureExternalIdentityUser(ctx, ExternalIdentityProvision{
		NewUserID:          newUserID,
		TenantID:           strings.TrimSpace(authCtx.TenantID),
		WorkspaceID:        strings.TrimSpace(authCtx.WorkspaceID),
		SubjectIDHash:      strings.TrimSpace(authCtx.SubjectIDHash),
		SubjectClass:       authCtx.SubjectClass,
		PolicyRevisionHash: policyRevision,
		RoleIDs:            append([]string(nil), authCtx.RoleIDs...),
		ObservedAt:         h.now(),
	})
	if err != nil {
		return "", false, err
	}
	return userID, true, nil
}

// writeExternalIdentityDenied answers a refused SSO identity with 403 and a
// denied token_lifecycle audit event. It returns false for any other error so
// the caller can answer 500.
func (h *IdentityHandler) writeExternalIdentityDenied(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, ErrExternalIdentityInactive) && !errors.Is(err, ErrExternalIdentityNoDurableRoles) {
		return false
	}
	h.auditLocalIdentity(r, governanceaudit.EventTypeTokenLifecycle, governanceaudit.DecisionDenied, "api_token_external_identity_denied", "")
	querycontract.WriteError(w, http.StatusForbidden,
		"your single sign-on identity has no active role in this workspace; ask an administrator to map your group to a role")
	return true
}

// resyncExternalIdentityForRotation refreshes a GitHub or OIDC subject's synced
// roles before its token is rotated, so a role removed at the identity provider
// stops reaching the replacement token. Callers that are not provisionable
// sessions pass straight through, as does an all-scope admin: rotation by an
// admin is unrestricted and never depends on the admin's own durable roles, so
// a file-configured admin with no durable role is not locked out of rotating
// tokens. It writes the response and returns false when the rotation must not
// proceed.
func (h *IdentityHandler) resyncExternalIdentityForRotation(
	w http.ResponseWriter,
	r *http.Request,
	authCtx auth.AuthContext,
) bool {
	if _, ok := h.Store.(ExternalIdentityProvisioner); !ok || authCtx.AllScopes || !provisionableExternalSession(authCtx) {
		return true
	}
	if _, _, err := h.resolveSelfServiceUserID(r.Context(), authCtx); err != nil {
		if h.writeExternalIdentityDenied(w, r, err) {
			return false
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, apiAccessKeyRotateFailedMessage)
		return false
	}
	return true
}
