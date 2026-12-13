// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// maxAuditEventLimit bounds the audit-event read window an admin may
// request through the HTTP query string. The store applies its own cap as well;
// this keeps a hostile or buggy client from requesting an unbounded page.
const maxAuditEventLimit = 500

// defaultAuditEventLimit is the effective page size when the caller omits
// limit. It mirrors defaultGovernanceAuditLimit in
// internal/storage/postgres/governance/audit/store.go so the handler can
// report truncation against the limit the store actually applies.
const defaultAuditEventLimit = 100

// identityListLimit is the LIMIT applied by every tenant-scoped admin
// identity read query (invitations, role assignments, roles, role grants,
// IdP providers, IdP group mappings, API tokens). It must stay in sync with
// the LIMIT 500 clause in each listAdmin*Query constant in
// internal/storage/postgres/identity_admin_reads*.go. When a response returns
// exactly this many rows the list was truncated; the handler signals this via
// a "truncated": true field so callers are not silently shown a partial view.
const identityListLimit = 500

// ReadHandler serves tenant-scoped admin read endpoints for the
// console admin UX: invitations, role assignments, roles+grants, IdP providers,
// IdP group->role mappings, the tenant-wide API token list, and audit links.
//
// Every route requires all-scope admin authentication and reads strictly within
// the caller's own tenant/workspace. No handler returns a secret, hash, invite
// code, credential handle, or external group hash. These are read-only; all
// mutations land in later PRs.
type ReadHandler struct {
	// Store serves the tenant-scoped admin identity reads through the
	// versioned #9669 D3 admission contract, never a direct store
	// handle. AdminIdentityReadAdmission is an alias of ReadStore, so
	// the swap is name-only today and any ReadStore satisfier
	// (including the Postgres adapter below) wires unchanged while
	// the dest side can cite the pin.
	Store AdminIdentityReadAdmission
	// Audit serves the tenant-admin audit links through the versioned
	// #9669 D1/D6 audit-read admission contract. Alias of
	// GovernanceAuditReader; same name-only standing as Store.
	Audit GovernanceAuditReadAdmission
}

// Mount registers the admin identity read routes.
func (h *ReadHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/auth/local/invitations", h.handleListInvitations)
	mux.HandleFunc("GET /api/v0/auth/admin/role-assignments", h.handleListRoleAssignments)
	mux.HandleFunc("GET /api/v0/auth/admin/roles", h.handleListRoles)
	mux.HandleFunc("GET /api/v0/auth/admin/idp-providers", h.handleListIdPProviders)
	mux.HandleFunc("GET /api/v0/auth/admin/idp-group-mappings", h.handleListIdPGroupMappings)
	mux.HandleFunc("GET /api/v0/auth/admin/api-tokens", h.handleListAPITokens)
	mux.HandleFunc("GET /api/v0/auth/admin/audit/events", h.handleListAuditEvents)
	mux.HandleFunc("GET /api/v0/auth/admin/audit/summary", h.handleAuditSummary)
}

// adminScope resolves the all-scope admin caller's tenant/workspace. It writes
// the appropriate error and returns ok=false when the caller is not an
// all-scope admin or carries no tenant. Tenant-scoped admin reads must never run
// without a concrete tenant, so a blank tenant is rejected rather than allowed
// to list across tenants.
func (h *ReadHandler) adminScope(w http.ResponseWriter, r *http.Request) (tenantID, workspaceID string, ok bool) {
	authCtx, found := auth.AuthContextFromContext(r.Context())
	authCtx = auth.NormalizeAuthContext(authCtx)
	if !found || !authCtx.AllScopes {
		querycontract.WriteError(w, http.StatusForbidden, "all-scope admin authentication is required")
		return "", "", false
	}
	if authCtx.TenantID == "" {
		querycontract.WriteError(w, http.StatusForbidden, "admin tenant scope is required")
		return "", "", false
	}
	return authCtx.TenantID, authCtx.WorkspaceID, true
}

// auditScope resolves the audit caller's authorization and tenant scope.
//
// Two caller classes are permitted:
//   - Shared operator (AuthModeShared): tenantID is returned empty, meaning
//     the caller sees all events across all tenants.
//   - Tenant admin (AllScopes=true + non-empty TenantID): tenantID is returned
//     as the caller's own tenant; they see only their tenant's events.
//
// Any other caller (unauthenticated, scoped without AllScopes, tenant session
// without TenantID) gets 403 and ok=false.
func (h *ReadHandler) auditScope(w http.ResponseWriter, r *http.Request) (tenantID string, ok bool) {
	authCtx, found := auth.AuthContextFromContext(r.Context())
	if !found {
		querycontract.WriteError(w, http.StatusForbidden, "authentication is required for audit access")
		return "", false
	}
	authCtx = auth.NormalizeAuthContext(authCtx)
	// Shared operator: global view, no tenant filter.
	if authCtx.Mode == auth.AuthModeShared {
		return "", true
	}
	// Tenant admin: must have AllScopes and a concrete tenant.
	if authCtx.AllScopes && authCtx.TenantID != "" {
		return authCtx.TenantID, true
	}
	querycontract.WriteError(w, http.StatusForbidden, "shared operator or all-scope tenant admin authentication is required for audit access")
	return "", false
}

// storeReady reports whether the read store is wired, writing 503 when not.
func (h *ReadHandler) storeReady(w http.ResponseWriter) bool {
	if h == nil || h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin identity read store is unavailable")
		return false
	}
	return true
}

func (h *ReadHandler) handleListInvitations(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "identity_admin.invitations", auth.PermissionFeatureIdentityAdmin) {
		return
	}
	tenantID, workspaceID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	limit, offset, errMsg := parseIdentityPageParams(r, identityListDefaultLimit, identityListLimit)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	items, truncated, pg, err := loadPagedIdentityList(h.Store, limit, offset,
		func(s PagedReadStore, l, o int) ([]InvitationListItem, error) {
			return s.ListAdminInvitationsPage(r.Context(), tenantID, workspaceID, l, o)
		},
		func(s AdminIdentityReadAdmission) ([]InvitationListItem, error) {
			return s.ListAdminInvitations(r.Context(), tenantID, workspaceID)
		},
	)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list invitations failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, invitationListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row := map[string]any{
			"invite_id":    item.InviteID,
			"role_id":      item.RoleID,
			"status":       item.Status,
			"expires_at":   item.ExpiresAt,
			"created_at":   item.CreatedAt,
			"updated_at":   item.UpdatedAt,
			"tenant_id":    item.TenantID,
			"workspace_id": item.WorkspaceID,
		}
		audit.AddOptionalTime(row, "accepted_at", item.AcceptedAt)
		audit.AddOptionalTime(row, "revoked_at", item.RevokedAt)
		out = append(out, row)
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"invitations": out,
		"count":       len(out),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": identityNextOffset(offset, len(out), truncated),
		"pagination":  pg,
	})
}

func (h *ReadHandler) handleListRoleAssignments(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "roles_grants.assignments", auth.PermissionFeatureRolesGrants) {
		return
	}
	tenantID, workspaceID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	limit, offset, errMsg := parseIdentityPageParams(r, identityListDefaultLimit, identityListLimit)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
	items, truncated, pg, err := loadPagedIdentityList(h.Store, limit, offset,
		func(s PagedReadStore, l, o int) ([]RoleAssignmentListItem, error) {
			return s.ListAdminRoleAssignmentsPage(r.Context(), tenantID, workspaceID, userID, l, o)
		},
		func(s AdminIdentityReadAdmission) ([]RoleAssignmentListItem, error) {
			return s.ListAdminRoleAssignments(r.Context(), tenantID, workspaceID, userID)
		},
	)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list role assignments failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, roleAssignmentListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row := map[string]any{
			"user_id":           item.UserID,
			"role_id":           item.RoleID,
			"assignment_source": item.AssignmentSource,
			"status":            item.Status,
			"effective_at":      item.EffectiveAt,
			"tenant_id":         item.TenantID,
			"workspace_id":      item.WorkspaceID,
		}
		audit.AddOptionalTime(row, "expires_at", item.ExpiresAt)
		out = append(out, row)
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"role_assignments": out,
		"count":            len(out),
		"limit":            limit,
		"offset":           offset,
		"truncated":        truncated,
		"next_offset":      identityNextOffset(offset, len(out), truncated),
		"pagination":       pg,
	})
}

func (h *ReadHandler) handleListRoles(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "roles_grants.roles", auth.PermissionFeatureRolesGrants) {
		return
	}
	tenantID, _, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	limit, offset, errMsg := parseIdentityPageParams(r, identityListDefaultLimit, identityListLimit)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	items, grantsTruncated, rolesHasMore, pg, err := loadPagedAdminRoles(r.Context(), h.Store, tenantID, limit, offset)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list roles failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, roleListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		grants := make([]map[string]any, 0, len(item.Grants))
		for _, grant := range item.Grants {
			grants = append(grants, map[string]any{
				"grant_id":    grant.GrantID,
				"action":      grant.Action,
				"feature":     grant.Feature,
				"data_class":  grant.DataClass,
				"scope_class": grant.ScopeClass,
				"status":      grant.Status,
			})
		}
		out = append(out, map[string]any{
			"role_id":  item.RoleID,
			"status":   item.Status,
			"built_in": item.BuiltIn,
			"grants":   grants,
		})
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"roles":            out,
		"count":            len(out),
		"limit":            limit,
		"offset":           offset,
		"truncated":        rolesHasMore || grantsTruncated,
		"grants_truncated": grantsTruncated,
		"next_offset":      identityNextOffset(offset, len(out), rolesHasMore),
		"pagination":       pg,
	})
}

func (h *ReadHandler) handleListIdPProviders(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "identity_admin.idp_providers", auth.PermissionFeatureIdentityAdmin) {
		return
	}
	tenantID, _, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	limit, offset, errMsg := parseIdentityPageParams(r, identityListDefaultLimit, identityListLimit)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	items, truncated, pg, err := loadPagedIdentityList(h.Store, limit, offset,
		func(s PagedReadStore, l, o int) ([]IdPProviderListItem, error) {
			return s.ListAdminIdPProvidersPage(r.Context(), tenantID, l, o)
		},
		func(s AdminIdentityReadAdmission) ([]IdPProviderListItem, error) {
			return s.ListAdminIdPProviders(r.Context(), tenantID)
		},
	)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list idp providers failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, idpProviderListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"provider_config_id": item.ProviderConfigID,
			"provider_kind":      item.ProviderKind,
			"status":             item.Status,
		})
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"providers":   out,
		"count":       len(out),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": identityNextOffset(offset, len(out), truncated),
		"pagination":  pg,
	})
}

func (h *ReadHandler) handleListIdPGroupMappings(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "roles_grants.idp_group_mappings", auth.PermissionFeatureRolesGrants) {
		return
	}
	tenantID, workspaceID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	afterRef, ok := afterRefCursor(w, r)
	if !ok {
		return
	}
	limit, errMsg := parseIdentityLimitParam(r, identityListLimit, identityListLimit)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	items, truncated, err := loadPagedGroupMappings(r.Context(), h.Store, tenantID, workspaceID, afterRef, limit)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list idp group mappings failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, idpGroupMappingListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row := map[string]any{
			"mapping_ref":        item.MappingRef,
			"provider_config_id": item.ProviderConfigID,
			"role_id":            item.RoleID,
			"status":             item.Status,
			"effective_at":       item.EffectiveAt,
			"tenant_id":          item.TenantID,
			"workspace_id":       item.WorkspaceID,
		}
		audit.AddOptionalTime(row, "expires_at", item.ExpiresAt)
		out = append(out, row)
	}
	nextAfterRef := ""
	var nextArgs map[string]any
	if truncated && len(items) > 0 {
		nextAfterRef = items[len(items)-1].MappingRef
		nextArgs = map[string]any{"after_ref": nextAfterRef}
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"group_mappings": out,
		"count":          len(out),
		"limit":          limit,
		"truncated":      truncated,
		"next_after_ref": nextAfterRef,
		"pagination":     pagination.CursorLowerBound(len(out), limit, afterRef != "", truncated, nextArgs, ""),
	})
}

func (h *ReadHandler) handleListAPITokens(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "tokens.admin_list", auth.PermissionFeatureTokens) {
		return
	}
	tenantID, workspaceID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	limit, offset, errMsg := parseIdentityPageParams(r, identityListDefaultLimit, identityListLimit)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	items, truncated, pg, err := loadPagedIdentityList(h.Store, limit, offset,
		func(s PagedReadStore, l, o int) ([]APITokenListItem, error) {
			return s.ListAdminAPITokensPage(r.Context(), tenantID, workspaceID, l, o)
		},
		func(s AdminIdentityReadAdmission) ([]APITokenListItem, error) {
			return s.ListAdminAPITokens(r.Context(), tenantID, workspaceID)
		},
	)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list api tokens failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, apiAccessKeyListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row := map[string]any{
			"token_id":     item.TokenID,
			"token_class":  item.TokenClass,
			"status":       item.Status,
			"issued_at":    item.IssuedAt,
			"tenant_id":    item.TenantID,
			"workspace_id": item.WorkspaceID,
		}
		if item.UserID != "" {
			row["user_id"] = item.UserID
		}
		if item.ServicePrincipalID != "" {
			row["service_principal_id"] = item.ServicePrincipalID
		}
		if item.DisplayLabel != "" {
			row["display_label"] = item.DisplayLabel
		}
		audit.AddOptionalTime(row, "expires_at", item.ExpiresAt)
		audit.AddOptionalTime(row, "revoked_at", item.RevokedAt)
		out = append(out, row)
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"tokens":      out,
		"count":       len(out),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": identityNextOffset(offset, len(out), truncated),
		"pagination":  pg,
	})
}
