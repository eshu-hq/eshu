// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	localAPITokensDefaultLimit = 100
	localAPITokensMaxLimit     = 500
)

// PagedAPITokenListStore is an optional extension implemented by stores that
// support SQL-level limit/offset pagination without changing the frozen v0
// session admission method set.
type PagedAPITokenListStore interface {
	ListAPITokensBySubjectPage(ctx context.Context, subjectIDHash string, asOf time.Time, limit, offset int) ([]IdentityAPITokenListItem, error)
}

// This file holds the self-service authorization helpers for the generated
// API-token create/revoke/rotate handlers (issue #5164). They are split out of
// api_tokens.go to keep that file under the repo's 500-line cap.
// The security contract they implement is exercised by root package query's
// identity_api_tokens_self_service_test.go.

// authorizeTokenMutation admits a caller to a token create/revoke/rotate route
// (issue #5164). An all-scope caller keeps the pre-existing unrestricted admin
// path — including the shared-operator context, which legitimately carries no
// SubjectIDHash. Any other caller is a non-admin self-service actor and must be
// an authenticated browser/scoped subject (SubjectIDHash present); the handler
// then constrains the write to that subject's own tokens. An unauthenticated or
// subject-less non-admin caller is rejected with 401 before any store call.
func (h *IdentityHandler) authorizeTokenMutation(w http.ResponseWriter, r *http.Request) (auth.AuthContext, bool) {
	authCtx, ok := auth.AuthContextFromContext(r.Context())
	if !ok {
		querycontract.WriteUnauthorized(w, r)
		return auth.AuthContext{}, false
	}
	authCtx = auth.NormalizeAuthContext(authCtx)
	if authCtx.AllScopes {
		return authCtx, true
	}
	if authCtx.SubjectIDHash == "" {
		querycontract.WriteUnauthorized(w, r)
		return auth.AuthContext{}, false
	}
	return authCtx, true
}

// requireTokenMutationPermission applies the catalog "tokens" feature gate to a
// token create/revoke/rotate route, except for a non-admin browser session
// managing its own personal tokens (#12783). Every real non-admin SSO session
// carries PermissionCatalogEnforced with a feature list that omits "tokens"
// (the catalog grants it only to tenant_admin and owner), so gating them here
// would lock every developer, operator, or analyst out of their own tokens.
// Those callers stay bounded by enforceSelfServiceTokenCreateScope and the
// OwnerSubjectIDHash predicate on revoke and rotate, so they can only touch
// their own personal tokens. An all-scope admin, and any non-browser caller such
// as a scoped bearer token, still needs the "tokens" feature.
func (h *IdentityHandler) requireTokenMutationPermission(
	w http.ResponseWriter,
	r *http.Request,
	authCtx auth.AuthContext,
	capability string,
) bool {
	if !authCtx.AllScopes && authCtx.Mode == auth.AuthModeBrowserSession {
		return true
	}
	return h.requirePermissionFeature(
		w,
		r,
		governanceaudit.EventTypeTokenLifecycle,
		capability,
		auth.PermissionFeatureTokens,
	)
}

// selfServiceTokenOwner returns the subject hash a revoke/rotate must be scoped
// to, or "" for an all-scope admin whose mutation stays unrestricted. Keeping
// this a single helper guarantees revoke and rotate compute ownership scope
// identically (issue #5164).
func selfServiceTokenOwner(authCtx auth.AuthContext) string {
	if authCtx.AllScopes {
		return ""
	}
	return authCtx.SubjectIDHash
}

// writeSelfServiceTokenNotFound converts an owner-scoped store miss into a
// non-disclosing 404 (issue #5164). It fires only for a self-service caller
// (ownerSubjectIDHash set) when the store reports the token is not one the
// caller owns; an all-scope admin (empty owner hash) is never routed here, so
// the admin path keeps its existing error mapping. Returning 404 for both
// "does not exist" and "exists but not yours" prevents a caller from probing
// another subject's token IDs by error-code differences.
func (h *IdentityHandler) writeSelfServiceTokenNotFound(w http.ResponseWriter, ownerSubjectIDHash string, err error) bool {
	if ownerSubjectIDHash == "" || !errors.Is(err, ErrIdentityAPITokenNotFound) {
		return false
	}
	querycontract.WriteError(w, http.StatusNotFound, "api token not found")
	return true
}

// enforceSelfServiceTokenCreateScope constrains a non-admin create request to a
// PERSONAL token bound to the caller's OWN subject (issue #5164). A service
// principal is never the caller's own identity, and a browser session cannot
// legitimately name another user's internal user_id, so both are refused with
// 403. The caller's own user_id is resolved from the session subject via the
// same store call self-service TOTP enrollment uses; an unresolvable subject
// fails closed with 403 rather than falling through to a blank owner. On
// success it rewrites the request to the caller's own personal token so the
// downstream create record cannot carry a foreign target.
func (h *IdentityHandler) enforceSelfServiceTokenCreateScope(
	w http.ResponseWriter,
	r *http.Request,
	req *localIdentityAPITokenCreateRequest,
	authCtx auth.AuthContext,
) bool {
	class := localIdentityDefault(req.TokenClass, localIdentityAPITokenClassPersonal)
	if class != localIdentityAPITokenClassPersonal || strings.TrimSpace(req.ServicePrincipalID) != "" {
		h.auditLocalIdentity(r, governanceaudit.EventTypeTokenLifecycle, governanceaudit.DecisionDenied, "api_token_self_service_scope_denied", "")
		querycontract.WriteError(w, http.StatusForbidden, "self-service api token creation is limited to your own personal token")
		return false
	}
	if !h.denyForeignUserIDBeforeProvisioning(w, r, req, authCtx) {
		return false
	}
	userID, found, err := h.resolveSelfServiceUserID(r.Context(), authCtx)
	if err != nil {
		if h.writeExternalIdentityDenied(w, r, err) {
			return false
		}
		slog.ErrorContext(r.Context(), "resolve self-service api token user id failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, apiAccessKeyCreateFailedMessage)
		return false
	}
	if !found {
		h.auditLocalIdentity(r, governanceaudit.EventTypeTokenLifecycle, governanceaudit.DecisionDenied, "api_token_self_service_scope_denied", "")
		querycontract.WriteError(w, http.StatusForbidden, "self-service api token creation requires a resolvable local identity")
		return false
	}
	if supplied := strings.TrimSpace(req.UserID); supplied != "" && supplied != userID {
		h.auditLocalIdentity(r, governanceaudit.EventTypeTokenLifecycle, governanceaudit.DecisionDenied, "api_token_self_service_scope_denied", "")
		querycontract.WriteError(w, http.StatusForbidden, "self-service api token creation cannot target another user")
		return false
	}
	req.TokenClass = localIdentityAPITokenClassPersonal
	req.UserID = userID
	req.ServicePrincipalID = ""
	return true
}

// denyForeignUserIDBeforeProvisioning refuses a self-service create that names
// a user_id the caller does not own before an SSO subject is provisioned, so a
// denied request writes no identity rows (#12783). It applies only where
// provisioning would otherwise run (a provisionable browser session on a store
// that can provision) and only when the request names a user_id. The check is a
// read: an existing durable user must match the supplied id, and a subject with
// no durable user yet cannot match any caller-supplied id because the new id is
// generated server-side. It returns true when the request may continue.
func (h *IdentityHandler) denyForeignUserIDBeforeProvisioning(
	w http.ResponseWriter,
	r *http.Request,
	req *localIdentityAPITokenCreateRequest,
	authCtx auth.AuthContext,
) bool {
	supplied := strings.TrimSpace(req.UserID)
	if supplied == "" || !provisionableExternalSession(authCtx) {
		return true
	}
	if _, ok := h.Store.(ExternalIdentityProvisioner); !ok {
		return true
	}
	existing, found, err := h.Store.ResolveLocalIdentityUserID(r.Context(), authCtx.SubjectIDHash)
	if err != nil {
		slog.ErrorContext(r.Context(), "resolve self-service api token user id failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, apiAccessKeyCreateFailedMessage)
		return false
	}
	if found && existing == supplied {
		return true
	}
	h.auditLocalIdentity(r, governanceaudit.EventTypeTokenLifecycle, governanceaudit.DecisionDenied, "api_token_self_service_scope_denied", "")
	querycontract.WriteError(w, http.StatusForbidden, "self-service api token creation cannot target another user")
	return false
}

func (h *IdentityHandler) listAPITokensPage(
	ctx context.Context,
	subjectIDHash string,
	now time.Time,
	limit, offset int,
) ([]IdentityAPITokenListItem, bool, pagination.Metadata, error) {
	if paged, ok := h.Store.(PagedAPITokenListStore); ok {
		items, err := paged.ListAPITokensBySubjectPage(ctx, subjectIDHash, now, limit+1, offset)
		if err != nil {
			return nil, false, pagination.Metadata{}, err
		}
		truncated := len(items) > limit
		if truncated {
			items = items[:limit]
		}
		return items, truncated, pagination.OffsetLowerBound(len(items), limit, offset, truncated, ""), nil
	}
	items, err := h.Store.ListAPITokensBySubject(ctx, subjectIDHash, now)
	if err != nil {
		return nil, false, pagination.Metadata{}, err
	}
	total := len(items)
	start := min(offset, total)
	end := min(start+limit, total)
	truncated := end < total
	page := items[start:end]
	return page, truncated, pagination.OffsetExact(len(page), limit, offset, total, truncated, ""), nil
}

func parseLocalPageParams(r *http.Request, defaultLimit, maxLimit int) (int, int, string) {
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > maxLimit {
			return 0, 0, fmt.Sprintf("limit must be an integer between 1 and %d", maxLimit)
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, "offset must be a non-negative integer"
		}
		offset = v
	}
	return limit, offset, ""
}

func localNextOffset(offset, returned int, truncated bool) *int {
	if !truncated || returned <= 0 {
		return nil
	}
	next := offset + returned
	return &next
}
