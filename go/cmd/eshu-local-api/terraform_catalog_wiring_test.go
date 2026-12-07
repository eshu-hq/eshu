// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	tfcatalog "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
)

func TestAPIRouterMountsTerraformCatalogHandlers(t *testing.T) {
	t.Parallel()

	router := &query.APIRouter{
		TerraformCatalog: &tfcatalog.Handler{},
	}
	mux := http.NewServeMux()
	router.Mount(mux)

	for _, path := range []string{"/api/v0/terraform/providers", "/api/v0/terraform/modules"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode: auth.AuthModeScoped,
		}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with empty scoped grant status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}
}
