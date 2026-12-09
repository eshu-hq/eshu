// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

type escapedPathScopedResolver struct{}

func (escapedPathScopedResolver) ResolveScopedToken(context.Context, string) (auth.AuthContext, bool, error) {
	return auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "tenant-a", AllowedScopeIDs: []string{"scope-a"}}, true, nil
}

// TestV1AliasKeepsEscapedSlashForScopedTopology pins that the v1 alias
// rewrites the escaped path too. A live object id holds '/', so clients send
// it as %2F; when only URL.Path was rewritten, EscapedPath() still began with
// /api/v1/, the scoped-route gate refused the request with 403, and the v0
// pattern never matched. The chain is the wiring.go layering (deprecation outer, v1 alias, then auth).
func TestV1AliasKeepsEscapedSlashForScopedTopology(t *testing.T) {
	t.Parallel()
	var gotObjectID string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/kubernetes/topology/{object_id}", func(w http.ResponseWriter, r *http.Request) {
		gotObjectID = r.PathValue("object_id")
		w.WriteHeader(http.StatusOK)
	})
	authed := query.AuthMiddlewareWithScopedTokens("", escapedPathScopedResolver{}, mux)
	handler := deprecationHeadersMiddleware(v1PrefixAliasMiddleware(authed), "test-sunset")
	for _, target := range []string{
		"/api/v1/kubernetes/topology/k8s%2Fcluster%2Fns%2Fobj",
		"/api/v0/kubernetes/topology/k8s%2Fcluster%2Fns%2Fobj",
	} {
		gotObjectID = ""
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer scoped-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body=%s", target, rec.Code, rec.Body.String())
		}
		if gotObjectID != "k8s/cluster/ns/obj" {
			t.Fatalf("%s object_id = %q, want k8s/cluster/ns/obj", target, gotObjectID)
		}
	}
}
