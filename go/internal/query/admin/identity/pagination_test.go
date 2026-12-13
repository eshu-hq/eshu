// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

type pagedFakeAdminIdentityReadStore struct {
	fakeAdminIdentityReadStore
	gotLimit  int
	gotOffset int
}

func slicePage[T any](items []T, limit, offset int) []T {
	start := min(max(offset, 0), len(items))
	end := min(start+max(limit, 0), len(items))
	return items[start:end]
}

func (f *pagedFakeAdminIdentityReadStore) ListAdminInvitationsPage(_ context.Context, tenantID, _ string, limit, offset int) ([]InvitationListItem, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return slicePage(f.invitations[tenantID], limit, offset), nil
}

func (f *pagedFakeAdminIdentityReadStore) ListAdminRoleAssignmentsPage(_ context.Context, tenantID, _, _ string, limit, offset int) ([]RoleAssignmentListItem, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return slicePage(f.assignments[tenantID], limit, offset), nil
}

func (f *pagedFakeAdminIdentityReadStore) ListAdminRolesPage(_ context.Context, tenantID string, limit, offset int) ([]RoleListItem, bool, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return slicePage(f.roles[tenantID], limit, offset), f.grantsTruncated, nil
}

func (f *pagedFakeAdminIdentityReadStore) ListAdminIdPProvidersPage(_ context.Context, tenantID string, limit, offset int) ([]IdPProviderListItem, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return slicePage(f.providers[tenantID], limit, offset), nil
}

func (f *pagedFakeAdminIdentityReadStore) ListAdminIdPGroupMappingsPage(_ context.Context, tenantID, _, afterRef string, limit int) ([]IdPGroupMappingListItem, error) {
	f.gotLimit = limit
	var filtered []IdPGroupMappingListItem
	for _, item := range f.groupMappings[tenantID] {
		if afterRef == "" || item.MappingRef > afterRef {
			filtered = append(filtered, item)
		}
	}
	return slicePage(filtered, limit, 0), nil
}

func (f *pagedFakeAdminIdentityReadStore) ListAdminAPITokensPage(_ context.Context, tenantID, _ string, limit, offset int) ([]APITokenListItem, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return slicePage(f.apiTokens[tenantID], limit, offset), nil
}

func TestAdminIdentityListsPaginationAndGrantsDisclosure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	ref1 := strings.Repeat("a", 64)
	ref2 := strings.Repeat("b", 64)
	ref3 := strings.Repeat("c", 64)

	store := &pagedFakeAdminIdentityReadStore{
		fakeAdminIdentityReadStore: fakeAdminIdentityReadStore{
			grantsTruncated: true,
			roles: map[string][]RoleListItem{
				"tenant-a": {
					{RoleID: "r1", Status: "active"},
					{RoleID: "r2", Status: "active"},
					{RoleID: "r3", Status: "active"},
				},
			},
			groupMappings: map[string][]IdPGroupMappingListItem{
				"tenant-a": {
					{MappingRef: ref1, ProviderConfigID: "p1", RoleID: "r1", Status: "active", EffectiveAt: now, TenantID: "tenant-a", WorkspaceID: "ws-a"},
					{MappingRef: ref2, ProviderConfigID: "p1", RoleID: "r2", Status: "active", EffectiveAt: now, TenantID: "tenant-a", WorkspaceID: "ws-a"},
					{MappingRef: ref3, ProviderConfigID: "p1", RoleID: "r3", Status: "active", EffectiveAt: now, TenantID: "tenant-a", WorkspaceID: "ws-a"},
				},
			},
			invitations: map[string][]InvitationListItem{
				"tenant-a": {{InviteID: "i1", CreatedAt: now}, {InviteID: "i2", CreatedAt: now}},
			},
		},
	}

	handler := &ReadHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)
	ctx := auth.AuthContext{AllScopes: true, TenantID: "tenant-a", WorkspaceID: "ws-a"}

	// Roles: verifies limit+1 probe, grants_truncated disclosure, next_offset, and pagination.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/auth/admin/roles?limit=2&offset=0", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), ctx))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("roles status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var rolesResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rolesResp); err != nil {
		t.Fatalf("decode roles: %v", err)
	}
	if rolesResp["truncated"] != true || rolesResp["grants_truncated"] != true || rolesResp["next_offset"] != float64(2) {
		t.Fatalf("unexpected roles response: %#v", rolesResp)
	}
	if pg, ok := rolesResp["pagination"].(map[string]any); !ok || pg["mode"] != "offset" || pg["has_more"] != true {
		t.Fatalf("unexpected roles pagination: %#v", rolesResp["pagination"])
	}

	// IdP group mappings: verifies configurable limit + cursor pagination.
	req = httptest.NewRequest(http.MethodGet, "/api/v0/auth/admin/idp-group-mappings?limit=2", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), ctx))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("mappings status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var mapResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &mapResp); err != nil {
		t.Fatalf("decode mappings: %v", err)
	}
	if mapResp["truncated"] != true || mapResp["next_after_ref"] != ref2 || mapResp["limit"] != float64(2) {
		t.Fatalf("unexpected mappings response: %#v", mapResp)
	}
	if pg, ok := mapResp["pagination"].(map[string]any); !ok || pg["mode"] != "cursor" || pg["has_more"] != true {
		t.Fatalf("unexpected mappings pagination: %#v", mapResp["pagination"])
	}

	// Validation: rejects out-of-range limit or negative offset.
	for _, target := range []string{
		"/api/v0/auth/local/invitations?limit=501",
		"/api/v0/auth/admin/roles?offset=-1",
		"/api/v0/auth/admin/idp-group-mappings?limit=0",
	} {
		req = httptest.NewRequest(http.MethodGet, target, nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), ctx))
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", target, rec.Code)
		}
	}
}
