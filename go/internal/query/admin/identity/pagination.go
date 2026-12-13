// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

const identityListDefaultLimit = 100

// PagedReadStore is an optional extension implemented by stores that support
// SQL-level limit/offset (and cursor+limit) pagination without changing the
// frozen v0 AdminIdentityReadAdmission method set.
type PagedReadStore interface {
	ListAdminInvitationsPage(ctx context.Context, tenantID, workspaceID string, limit, offset int) ([]InvitationListItem, error)
	ListAdminRoleAssignmentsPage(ctx context.Context, tenantID, workspaceID, userID string, limit, offset int) ([]RoleAssignmentListItem, error)
	ListAdminRolesPage(ctx context.Context, tenantID string, limit, offset int) ([]RoleListItem, bool, error)
	ListAdminIdPProvidersPage(ctx context.Context, tenantID string, limit, offset int) ([]IdPProviderListItem, error)
	ListAdminIdPGroupMappingsPage(ctx context.Context, tenantID, workspaceID, afterRef string, limit int) ([]IdPGroupMappingListItem, error)
	ListAdminAPITokensPage(ctx context.Context, tenantID, workspaceID string, limit, offset int) ([]APITokenListItem, error)
}

func parseIdentityPageParams(r *http.Request, defaultLimit, maxLimit int) (int, int, string) {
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

func parseIdentityLimitParam(r *http.Request, defaultLimit, maxLimit int) (int, string) {
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > maxLimit {
			return 0, fmt.Sprintf("limit must be an integer between 1 and %d", maxLimit)
		}
		limit = v
	}
	return limit, ""
}

func identityNextOffset(offset, returned int, hasMore bool) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	return &next
}

// sliceLegacyIdentityPage slices an unpaged fallback slice returned by legacy
// ReadStore implementations, preserving the legacy full-cap truncation signal.
func sliceLegacyIdentityPage[T any](items []T, limit, offset int) ([]T, bool, pagination.Metadata) {
	total := len(items)
	start := min(offset, total)
	end := min(start+limit, total)
	page := items[start:end]
	hitLegacyCap := total == identityListLimit
	hasMore := end < total || (offset == 0 && hitLegacyCap)
	if hitLegacyCap {
		return page, hasMore, pagination.OffsetLowerBound(len(page), limit, offset, hasMore, "")
	}
	return page, hasMore, pagination.OffsetExact(len(page), limit, offset, total, hasMore, "")
}

// loadPagedIdentityList executes a SQL-paged fetch when store implements
// PagedReadStore, or falls back to the frozen v0 unpaged fetch with in-memory
// slicing.
func loadPagedIdentityList[T any](
	store AdminIdentityReadAdmission,
	limit, offset int,
	pagedFn func(PagedReadStore, int, int) ([]T, error),
	legacyFn func(AdminIdentityReadAdmission) ([]T, error),
) ([]T, bool, pagination.Metadata, error) {
	if paged, ok := store.(PagedReadStore); ok {
		items, err := pagedFn(paged, limit+1, offset)
		if err != nil {
			return nil, false, pagination.Metadata{}, err
		}
		truncated := len(items) > limit
		if truncated {
			items = items[:limit]
		}
		return items, truncated, pagination.OffsetLowerBound(len(items), limit, offset, truncated, ""), nil
	}
	items, err := legacyFn(store)
	if err != nil {
		return nil, false, pagination.Metadata{}, err
	}
	page, truncated, pg := sliceLegacyIdentityPage(items, limit, offset)
	return page, truncated, pg, nil
}

func loadPagedAdminRoles(
	ctx context.Context,
	store AdminIdentityReadAdmission,
	tenantID string,
	limit, offset int,
) ([]RoleListItem, bool, bool, pagination.Metadata, error) {
	if paged, ok := store.(PagedReadStore); ok {
		items, grantsTruncated, err := paged.ListAdminRolesPage(ctx, tenantID, limit+1, offset)
		if err != nil {
			return nil, false, false, pagination.Metadata{}, err
		}
		rolesHasMore := len(items) > limit
		if rolesHasMore {
			items = items[:limit]
		}
		return items, grantsTruncated, rolesHasMore, pagination.OffsetLowerBound(len(items), limit, offset, rolesHasMore, ""), nil
	}
	items, grantsTruncated, err := store.ListAdminRoles(ctx, tenantID)
	if err != nil {
		return nil, false, false, pagination.Metadata{}, err
	}
	page, rolesHasMore, pg := sliceLegacyIdentityPage(items, limit, offset)
	return page, grantsTruncated, rolesHasMore, pg, nil
}

func loadPagedGroupMappings(
	ctx context.Context,
	store AdminIdentityReadAdmission,
	tenantID, workspaceID, afterRef string,
	limit int,
) ([]IdPGroupMappingListItem, bool, error) {
	if paged, ok := store.(PagedReadStore); ok {
		items, err := paged.ListAdminIdPGroupMappingsPage(ctx, tenantID, workspaceID, afterRef, limit+1)
		if err != nil {
			return nil, false, err
		}
		if len(items) > limit {
			return items[:limit], true, nil
		}
		return items, false, nil
	}
	items, err := store.ListAdminIdPGroupMappings(ctx, tenantID, workspaceID, afterRef)
	if err != nil {
		return nil, false, err
	}
	if len(items) > limit {
		return items[:limit], true, nil
	}
	return items, len(items) == identityListLimit, nil
}
