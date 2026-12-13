// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

type pagedFakeProviderConfigReadStore struct {
	fakeAdminProviderConfigReadStore
	gotLimit  int
	gotOffset int
}

func (f *pagedFakeProviderConfigReadStore) ListProviderConfigDetailsPage(_ context.Context, tenantID string, limit, offset int) ([]Detail, error) {
	f.gotLimit, f.gotOffset = limit, offset
	items := f.list[tenantID]
	start := min(max(offset, 0), len(items))
	end := min(start+max(limit, 0), len(items))
	return items[start:end], nil
}

func (f *pagedFakeProviderConfigReadStore) ListProviderConfigRevisionsPage(_ context.Context, providerConfigID, _ string, limit, offset int) ([]RevisionItem, error) {
	f.gotLimit, f.gotOffset = limit, offset
	items := f.revisions[providerConfigID]
	start := min(max(offset, 0), len(items))
	end := min(start+max(limit, 0), len(items))
	return items[start:end], nil
}

func TestProviderConfigListAndRevisionsPagination(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	store := &pagedFakeProviderConfigReadStore{
		fakeAdminProviderConfigReadStore: fakeAdminProviderConfigReadStore{
			list: map[string][]Detail{
				providerConfigAdminTenant: {
					{ProviderConfigID: "p1", ProviderKind: "oidc", Status: "active"},
					{ProviderConfigID: "p2", ProviderKind: "oidc", Status: "draft"},
					{ProviderConfigID: "p3", ProviderKind: "saml", Status: "active"},
				},
			},
			revisions: map[string][]RevisionItem{
				"p1": {
					{RevisionID: "r3", Status: "active", CreatedAt: now},
					{RevisionID: "r2", Status: "superseded", CreatedAt: now.Add(-time.Hour)},
					{RevisionID: "r1", Status: "superseded", CreatedAt: now.Add(-2 * time.Hour)},
				},
			},
		},
	}
	mux := newProviderConfigReadMux(store)
	adminCtx := auth.AuthContext{AllScopes: true, TenantID: providerConfigAdminTenant, WorkspaceID: "ws-a"}

	for _, target := range []string{
		"/api/v0/auth/admin/provider-configs?limit=501",
		"/api/v0/auth/admin/provider-configs?offset=-1",
		"/api/v0/auth/admin/provider-configs/p1/revisions?limit=0",
		"/api/v0/auth/admin/provider-configs/p1/revisions?offset=-2",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminReadRequest(http.MethodGet, target, adminCtx))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", target, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, adminReadRequest(http.MethodGet, "/api/v0/auth/admin/provider-configs?limit=2&offset=0", adminCtx))
	if rec.Code != http.StatusOK {
		t.Fatalf("configs status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.gotLimit != 3 || store.gotOffset != 0 {
		t.Fatalf("configs store limit=%d offset=%d, want 3, 0", store.gotLimit, store.gotOffset)
	}
	var cfgPayload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &cfgPayload); err != nil {
		t.Fatalf("decode configs: %v", err)
	}
	if cfgPayload["truncated"] != true || cfgPayload["next_offset"] != float64(2) || cfgPayload["count"] != float64(2) {
		t.Fatalf("unexpected configs page: %#v", cfgPayload)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, adminReadRequest(http.MethodGet, "/api/v0/auth/admin/provider-configs/p1/revisions?limit=2&offset=1", adminCtx))
	if rec.Code != http.StatusOK {
		t.Fatalf("revisions status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var revPayload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &revPayload); err != nil {
		t.Fatalf("decode revisions: %v", err)
	}
	if revPayload["truncated"] != false || revPayload["next_offset"] != nil || revPayload["count"] != float64(2) {
		t.Fatalf("unexpected revisions page: %#v", revPayload)
	}
	pg, ok := revPayload["pagination"].(map[string]any)
	if !ok || pg["mode"] != "offset" || pg["total_count"] != float64(3) {
		t.Fatalf("unexpected revisions pagination: %#v", revPayload["pagination"])
	}
}
