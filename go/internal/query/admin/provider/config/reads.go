// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	providerConfigDefaultLimit = 100
	providerConfigListLimit    = 500
)

// PagedReadStore is an optional extension implemented by stores that support
// SQL-level limit/offset pagination without changing the frozen v0
// ProviderConfigReadAdmission method set.
type PagedReadStore interface {
	ListProviderConfigDetailsPage(ctx context.Context, tenantID string, limit, offset int) ([]Detail, error)
	ListProviderConfigRevisionsPage(ctx context.Context, providerConfigID, tenantID string, limit, offset int) ([]RevisionItem, error)
}

// ReadHandler serves the DB-backed identity provider-config
// CRUD read endpoints (#4966, epic #4962). No route ever returns a secret:
// only has_secret, secret_fingerprint (a non-reversible short hash of the
// envelope ciphertext), and key_id are secret-adjacent. This handler never
// imports secretcrypto — see secretcrypto_open_boundary_test.go.
type ReadHandler struct {
	Store ReadStore
}

// Mount registers the admin provider-config read routes.
func (h *ReadHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/auth/admin/provider-configs", h.handleList)
	mux.HandleFunc("GET /api/v0/auth/admin/provider-configs/{provider_config_id}", h.handleGet)
	mux.HandleFunc("GET /api/v0/auth/admin/provider-configs/{provider_config_id}/revisions", h.handleListRevisions)
}

func (h *ReadHandler) storeReady(w http.ResponseWriter) bool {
	if h == nil || h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin provider config read store is unavailable")
		return false
	}
	return true
}

func (h *ReadHandler) adminScope(w http.ResponseWriter, r *http.Request) (tenantID string, ok bool) {
	authCtx, found := auth.AuthContextFromContext(r.Context())
	authCtx = auth.NormalizeAuthContext(authCtx)
	if !found || !authCtx.AllScopes {
		querycontract.WriteError(w, http.StatusForbidden, "all-scope admin authentication is required")
		return "", false
	}
	if authCtx.TenantID == "" {
		querycontract.WriteError(w, http.StatusForbidden, "admin tenant scope is required")
		return "", false
	}
	return authCtx.TenantID, true
}

func (h *ReadHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "identity_admin.provider_configs", auth.PermissionFeatureIdentityAdmin) {
		return
	}
	tenantID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	limit, offset, errMsg := parseProviderConfigPageParams(r)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	var (
		items     []Detail
		truncated bool
		pg        pagination.Metadata
		err       error
	)
	if paged, ok := h.Store.(PagedReadStore); ok {
		items, err = paged.ListProviderConfigDetailsPage(r.Context(), tenantID, limit+1, offset)
		if err == nil {
			truncated = len(items) > limit
			if truncated {
				items = items[:limit]
			}
			pg = pagination.OffsetLowerBound(len(items), limit, offset, truncated, "")
		}
	} else {
		items, err = h.Store.ListProviderConfigDetails(r.Context(), tenantID)
		if err == nil {
			total := len(items)
			start := min(offset, total)
			end := min(start+limit, total)
			truncated = end < total || (offset == 0 && total == providerConfigListLimit)
			items = items[start:end]
			if total == providerConfigListLimit {
				pg = pagination.OffsetLowerBound(len(items), limit, offset, truncated, "")
			} else {
				pg = pagination.OffsetExact(len(items), limit, offset, total, truncated, "")
			}
		}
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list provider configs failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, providerConfigListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, providerConfigDetailJSON(item))
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"provider_configs": out,
		"count":            len(out),
		"limit":            limit,
		"offset":           offset,
		"truncated":        truncated,
		"next_offset":      providerConfigNextOffset(offset, len(out), truncated),
		"pagination":       pg,
	})
}

func (h *ReadHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "identity_admin.provider_configs", auth.PermissionFeatureIdentityAdmin) {
		return
	}
	tenantID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	providerConfigID := strings.TrimSpace(querycontract.PathParam(r, "provider_config_id"))
	if providerConfigID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "provider_config_id is required")
		return
	}
	detail, found, err := h.Store.GetProviderConfigDetail(r.Context(), providerConfigID, tenantID)
	if err != nil {
		slog.ErrorContext(r.Context(), "admin get provider config failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, providerConfigReadFailedMessage)
		return
	}
	if !found {
		querycontract.WriteError(w, http.StatusNotFound, "provider config not found")
		return
	}
	querycontract.WriteJSON(w, http.StatusOK, providerConfigDetailJSON(detail))
}

func (h *ReadHandler) handleListRevisions(w http.ResponseWriter, r *http.Request) {
	if !h.storeReady(w) {
		return
	}
	if !audit.RequirePermissionFeature(w, r, "identity_admin.provider_configs", auth.PermissionFeatureIdentityAdmin) {
		return
	}
	tenantID, ok := h.adminScope(w, r)
	if !ok {
		return
	}
	providerConfigID := strings.TrimSpace(querycontract.PathParam(r, "provider_config_id"))
	if providerConfigID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "provider_config_id is required")
		return
	}
	limit, offset, errMsg := parseProviderConfigPageParams(r)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	var (
		items     []RevisionItem
		truncated bool
		pg        pagination.Metadata
		err       error
	)
	if paged, ok := h.Store.(PagedReadStore); ok {
		items, err = paged.ListProviderConfigRevisionsPage(r.Context(), providerConfigID, tenantID, limit+1, offset)
		if err == nil {
			truncated = len(items) > limit
			if truncated {
				items = items[:limit]
			}
			pg = pagination.OffsetLowerBound(len(items), limit, offset, truncated, "")
		}
	} else {
		items, err = h.Store.ListProviderConfigRevisions(r.Context(), providerConfigID, tenantID)
		if err == nil {
			total := len(items)
			start := min(offset, total)
			end := min(start+limit, total)
			truncated = end < total
			items = items[start:end]
			pg = pagination.OffsetExact(len(items), limit, offset, total, truncated, "")
		}
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "admin list provider config revisions failed", "err", err)
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, providerConfigRevisionListFailedMessage)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row := map[string]any{
			"revision_id": item.RevisionID,
			"status":      item.Status,
			"has_secret":  item.HasSecret,
			"created_at":  item.CreatedAt,
		}
		audit.AddOptionalTime(row, "activated_at", item.ActivatedAt)
		audit.AddOptionalTime(row, "superseded_at", item.SupersededAt)
		out = append(out, row)
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"revisions":   out,
		"count":       len(out),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": providerConfigNextOffset(offset, len(out), truncated),
		"pagination":  pg,
	})
}

func parseProviderConfigPageParams(r *http.Request) (int, int, string) {
	limit := providerConfigDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > providerConfigListLimit {
			return 0, 0, fmt.Sprintf("limit must be an integer between 1 and %d", providerConfigListLimit)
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

func providerConfigNextOffset(offset, returned int, truncated bool) *int {
	if !truncated || returned <= 0 {
		return nil
	}
	next := offset + returned
	return &next
}

// providerConfigDetailJSON projects Detail into the API
// response shape. It never includes a secret field — only has_secret,
// secret_fingerprint, and key_id.
func providerConfigDetailJSON(detail Detail) map[string]any {
	row := map[string]any{
		"provider_config_id":      detail.ProviderConfigID,
		"provider_kind":           detail.ProviderKind,
		"status":                  detail.Status,
		"active_revision_id":      detail.ActiveRevisionID,
		"configuration":           detail.Configuration,
		"has_secret":              detail.HasSecret,
		"shadowed_by_environment": detail.ShadowedByEnvironment,
		"managed_by":              detail.ManagedBy,
		"created_at":              detail.CreatedAt,
		"updated_at":              detail.UpdatedAt,
	}
	if detail.DisplayLabel != "" {
		row["display_label"] = detail.DisplayLabel
	}
	if detail.BrandPreset != "" {
		row["brand_preset"] = detail.BrandPreset
	}
	if detail.SecretFingerprint != "" {
		row["secret_fingerprint"] = detail.SecretFingerprint
	}
	if detail.SecretKeyID != "" {
		row["key_id"] = detail.SecretKeyID
	}
	return row
}
