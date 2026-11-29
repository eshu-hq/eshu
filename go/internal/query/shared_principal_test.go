// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestContextWithSharedAuthContextCarriesTheSharedPrincipal pins the exported
// value: the shared bearer principal with every scope.
func TestContextWithSharedAuthContextCarriesTheSharedPrincipal(t *testing.T) {
	t.Parallel()

	got, ok := AuthContextFromContext(ContextWithSharedAuthContext(context.Background()))
	if !ok {
		t.Fatal("AuthContextFromContext() ok = false, want the injected shared context")
	}
	want := AuthContext{Mode: AuthModeShared, SubjectClass: "shared_token", AllScopes: true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shared context = %#v, want %#v", got, want)
	}
}

// TestContextWithSharedAuthContextMatchesMiddlewareInjection proves the
// export is the value authMiddleware injects for a correct shared token, so
// an external host and core cannot drift apart.
func TestContextWithSharedAuthContextMatchesMiddlewareInjection(t *testing.T) {
	t.Parallel()

	const token = "shared-secret-token"
	var injected AuthContext
	var injectedOK bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		injected, injectedOK = AuthContextFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	handler := authMiddleware(token, nil, nil, next, nil, true, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/refinalize", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || !injectedOK {
		t.Fatalf("middleware status = %d, injected = %v; want 204 with a context", rec.Code, injectedOK)
	}

	exported, _ := AuthContextFromContext(ContextWithSharedAuthContext(context.Background()))
	if !reflect.DeepEqual(injected, exported) {
		t.Fatalf("middleware injected %#v, export carries %#v; want equal", injected, exported)
	}
}
