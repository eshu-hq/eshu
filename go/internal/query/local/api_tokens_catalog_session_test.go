// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// developerCatalogSession marks a session the way every real non-admin SSO
// login does: catalog enforced, the developer role's feature list, which does
// not include "tokens" (that feature is granted only to tenant_admin and owner
// in specs/authorization-catalog.v1.yaml).
func developerCatalogSession(a *auth.AuthContext) {
	a.PermissionCatalogEnforced = true
	a.AllowedPermissionFeatures = []string{"ask_search", "docs_semantic", "repository_content", "service_runtime"}
}

func tokenRouteRequest(path string, body string, class string, mutate ...func(*auth.AuthContext)) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	return ssoRequest(req, class, false, mutate...)
}

func TestNonAdminSSOBrowserSessionManagesOwnTokensWithoutTokensFeature(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"external_github_user", "external_oidc_user", "external_saml"} {
		for _, op := range []string{"create", "rotate", "revoke"} {
			t.Run(class+"/"+op, func(t *testing.T) {
				t.Parallel()
				fake := &fakeStore{resolvedUserID: "user-durable", resolvedUserIDFound: true}
				store := &provisioningStore{fakeStore: fake, userID: "user-sso-1"}
				handler := &IdentityHandler{Store: store, NewSecret: sequenceSecrets("user-cand", "token-2", "raw-token")}
				mux := http.NewServeMux()
				handler.Mount(mux)
				var req *http.Request
				wantStatus := http.StatusCreated
				switch op {
				case "create":
					req = tokenRouteRequest("/api/v0/auth/local/api-tokens", `{}`, class, developerCatalogSession)
				case "rotate":
					req = tokenRouteRequest("/api/v0/auth/local/api-tokens/token-1/rotate", `{}`, class, developerCatalogSession)
				default:
					req = tokenRouteRequest("/api/v0/auth/local/api-tokens/token-1/revoke", `{}`, class, developerCatalogSession)
					wantStatus = http.StatusNoContent
				}
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != wantStatus {
					t.Fatalf("status = %d, want %d for a developer session without the tokens feature: %s", rec.Code, wantStatus, rec.Body.String())
				}
				switch op {
				case "create":
					if fake.createdAPIToken.TokenClass != "personal" {
						t.Fatalf("created token = %#v, want a personal token", fake.createdAPIToken)
					}
				case "rotate":
					if fake.rotatedAPIToken.OwnerSubjectIDHash != "sha256:sso-subject" {
						t.Fatalf("rotation owner = %q, want the caller's own subject", fake.rotatedAPIToken.OwnerSubjectIDHash)
					}
				default:
					if fake.revokedAPIToken.OwnerSubjectIDHash != "sha256:sso-subject" {
						t.Fatalf("revoke owner = %q, want the caller's own subject", fake.revokedAPIToken.OwnerSubjectIDHash)
					}
				}
			})
		}
	}
}

func TestScopedBearerWithoutTokensFeatureStaysForbidden(t *testing.T) {
	t.Parallel()
	routes := map[string]string{
		"create": "/api/v0/auth/local/api-tokens",
		"rotate": "/api/v0/auth/local/api-tokens/token-1/rotate",
		"revoke": "/api/v0/auth/local/api-tokens/token-1/revoke",
	}
	for op, path := range routes {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			fake := &fakeStore{resolvedUserID: "user-durable", resolvedUserIDFound: true}
			handler := &IdentityHandler{Store: fake, NewSecret: sequenceSecrets("user-cand", "token-2", "raw-token")}
			mux := http.NewServeMux()
			handler.Mount(mux)
			req := tokenRouteRequest(path, `{}`, "user", developerCatalogSession, func(a *auth.AuthContext) {
				a.Mode = auth.AuthModeScoped
			})
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 for a scoped bearer without the tokens feature: %s", rec.Code, rec.Body.String())
			}
			if fake.createdAPIToken.TokenID != "" || fake.rotatedAPIToken.OldTokenID != "" || fake.revokedAPIToken.TokenID != "" {
				t.Fatal("a token mutation reached the store despite the permission denial")
			}
		})
	}
}

func TestCreateAPITokenForeignUserIDDoesNotProvision(t *testing.T) {
	t.Parallel()
	cases := map[string]*fakeStore{
		"subject not durable yet":        {},
		"subject has another durable id": {resolvedUserID: "user-mine", resolvedUserIDFound: true},
	}
	for name, fake := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &provisioningStore{fakeStore: fake, userID: "user-sso-1"}
			rec := postToken(store, `{"user_id":"someone-else"}`, "external_github_user", false)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
			if len(store.calls) != 0 {
				t.Fatalf("provision calls = %d, want 0: a denied foreign user_id must not write identity rows", len(store.calls))
			}
		})
	}
}

func TestCreateAPITokenOwnUserIDStillProvisions(t *testing.T) {
	t.Parallel()
	fake := &fakeStore{resolvedUserID: "user-mine", resolvedUserIDFound: true}
	store := &provisioningStore{fakeStore: fake, userID: "user-mine"}
	rec := postToken(store, `{"user_id":"user-mine"}`, "external_github_user", false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 1 || fake.createdAPIToken.UserID != "user-mine" {
		t.Fatalf("calls=%d user=%q, want one sync then a token for the caller's own user", len(store.calls), fake.createdAPIToken.UserID)
	}
}
