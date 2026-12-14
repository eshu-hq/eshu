// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// provisioningStore is fakeStore plus the optional ExternalIdentityProvisioner
// extension, so these tests exercise the SSO personal-token path (#12783)
// through the real handler mux.
type provisioningStore struct {
	*fakeStore
	calls  []ExternalIdentityProvision
	userID string
	err    error
}

func (s *provisioningStore) EnsureExternalIdentityUser(
	_ context.Context,
	provision ExternalIdentityProvision,
) (string, error) {
	s.calls = append(s.calls, provision)
	return s.userID, s.err
}

func ssoRequest(req *http.Request, class string, allScopes bool, mutate ...func(*auth.AuthContext)) *http.Request {
	authCtx := auth.AuthContext{
		Mode:               auth.AuthModeBrowserSession,
		TenantID:           "tenant-1",
		WorkspaceID:        "workspace-1",
		SubjectClass:       class,
		SubjectIDHash:      "sha256:sso-subject",
		PolicyRevisionHash: "sha256:policy",
		RoleIDs:            []string{"developer"},
		AllScopes:          allScopes,
	}
	for _, m := range mutate {
		m(&authCtx)
	}
	return req.WithContext(auth.ContextWithAuthContext(req.Context(), authCtx))
}

func postToken(store IdentityProfileLister, body string, class string, allScopes bool, mutate ...func(*auth.AuthContext)) *httptest.ResponseRecorder {
	handler := &IdentityHandler{Store: store, NewSecret: sequenceSecrets("user-cand", "token-1", "raw-sso-token")}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/local/api-tokens", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, ssoRequest(req, class, allScopes, mutate...))
	return rec
}

func TestCreateAPITokenProvisionsExternalSSOSubject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		class     string
		allScopes bool
	}{
		{"github non-admin", "external_github_user", false},
		{"oidc non-admin", "external_oidc_user", false},
		{"github owner all-scopes", "external_github_user", true},
		{"oidc owner all-scopes", "external_oidc_user", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
			rec := postToken(store, `{"display_label":"laptop"}`, tc.class, tc.allScopes)
			if rec.Code != http.StatusCreated {
				t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
			}
			if len(store.calls) != 1 {
				t.Fatalf("provision calls = %d, want 1", len(store.calls))
			}
			call := store.calls[0]
			if call.SubjectIDHash != "sha256:sso-subject" || call.SubjectClass != tc.class ||
				call.TenantID != "tenant-1" || call.WorkspaceID != "workspace-1" ||
				call.PolicyRevisionHash != "sha256:policy" ||
				len(call.RoleIDs) != 1 || call.RoleIDs[0] != "developer" || call.ObservedAt.IsZero() {
				t.Fatalf("provision call = %#v, want the server-resolved session fields", call)
			}
			if call.NewUserID == "" {
				t.Fatal("provision call carries no candidate user id")
			}
			created := store.createdAPIToken
			if created.UserID != "user-sso-1" || created.TokenClass != "personal" ||
				created.TenantID != "tenant-1" || created.WorkspaceID != "workspace-1" {
				t.Fatalf("created token = %#v, want a personal token for the provisioned user in the session workspace", created)
			}
		})
	}
}

func TestCreateAPITokenFallsBackToSessionPolicyRevision(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
	rec := postToken(store, `{}`, "external_oidc_user", false, func(a *auth.AuthContext) { a.PolicyRevisionHash = "" })
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if want := PolicyRevision("tenant-1", "workspace-1"); store.calls[0].PolicyRevisionHash != want {
		t.Fatalf("policy revision = %q, want %q (same fallback the token record uses)", store.calls[0].PolicyRevisionHash, want)
	}
}

func TestCreateAPITokenDeniesExternalIdentityRefusals(t *testing.T) {
	t.Parallel()
	for _, refusal := range []error{ErrExternalIdentityInactive, ErrExternalIdentityNoDurableRoles} {
		for _, allScopes := range []bool{false, true} {
			t.Run(fmt.Sprintf("%v/all=%v", refusal, allScopes), func(t *testing.T) {
				t.Parallel()
				store := &provisioningStore{fakeStore: &fakeStore{}, err: fmt.Errorf("sync: %w", refusal)}
				rec := postToken(store, `{}`, "external_github_user", allScopes)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
				}
				if store.createdAPIToken.TokenID != "" {
					t.Fatalf("a token was created for a refused identity: %#v", store.createdAPIToken)
				}
			})
		}
	}
}

func TestCreateAPITokenProvisionFailureIsServerError(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, err: errors.New("connection reset")}
	rec := postToken(store, `{}`, "external_github_user", false)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if store.createdAPIToken.TokenID != "" {
		t.Fatal("a token was created after a provisioning failure")
	}
}

func TestCreateAPITokenSSOIsolationStillHolds(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"service principal class": `{"token_class":"service_principal","service_principal_id":"sp-1"}`,
		"another user":            `{"user_id":"someone-else"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
			rec := postToken(store, body, "external_github_user", false)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
			if store.createdAPIToken.TokenID != "" {
				t.Fatal("a token was created despite the isolation denial")
			}
		})
	}
}

func TestCreateAPITokenSSOOwnerExplicitUserTargetSkipsProvisioning(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
	rec := postToken(store, `{"user_id":"user-other"}`, "external_oidc_user", true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("provision calls = %d, want 0 when an admin names the target user", len(store.calls))
	}
	if store.createdAPIToken.UserID != "user-other" {
		t.Fatalf("token user = %q, want the explicit admin target", store.createdAPIToken.UserID)
	}
}

func TestCreateAPITokenNeverProvisionsOutsideExternalBrowserSessions(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		class  string
		mutate func(*auth.AuthContext)
	}{
		"saml session is already durable": {"external_saml", nil},
		"local user":                      {"local_user", nil},
		"scoped bearer with external class": {"external_oidc_user", func(a *auth.AuthContext) {
			a.Mode = auth.AuthModeScoped
		}},
		"missing tenant": {"external_github_user", func(a *auth.AuthContext) { a.TenantID = "" }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeStore{resolvedUserID: "user-durable", resolvedUserIDFound: true}
			store := &provisioningStore{fakeStore: fake, userID: "must-not-be-used"}
			var mutate []func(*auth.AuthContext)
			if tc.mutate != nil {
				mutate = append(mutate, tc.mutate)
			}
			rec := postToken(store, `{}`, tc.class, false, mutate...)
			if len(store.calls) != 0 {
				t.Fatalf("provision calls = %d, want 0", len(store.calls))
			}
			if tc.class == "external_github_user" && tc.mutate != nil {
				return // blank tenant: only the no-provision property matters.
			}
			if rec.Code != http.StatusCreated || fake.createdAPIToken.UserID != "user-durable" {
				t.Fatalf("status=%d user=%q, want the durable user resolved by subject hash", rec.Code, fake.createdAPIToken.UserID)
			}
		})
	}
}

func TestCreateAPITokenExternalSubjectWithoutProvisionerStaysForbidden(t *testing.T) {
	t.Parallel()
	rec := postToken(&fakeStore{}, `{}`, "external_github_user", false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 when the store cannot provision: %s", rec.Code, rec.Body.String())
	}
}

func rotateRequest(store IdentityProfileLister, class string, allScopes bool) *httptest.ResponseRecorder {
	handler := &IdentityHandler{Store: store, NewSecret: sequenceSecrets("user-cand", "token-2", "raw-rotated")}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/local/api-tokens/token-1/rotate", bytes.NewBufferString(`{}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, ssoRequest(req, class, allScopes))
	return rec
}

func TestRotateAPITokenResyncsExternalSubjectFirst(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
	rec := rotateRequest(store, "external_oidc_user", false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 1 || store.rotatedAPIToken.OldTokenID != "token-1" {
		t.Fatalf("calls=%d rotated=%#v, want one resync then the rotation", len(store.calls), store.rotatedAPIToken)
	}
	if store.rotatedAPIToken.OwnerSubjectIDHash != "sha256:sso-subject" {
		t.Fatalf("rotation owner = %q, want the caller's subject", store.rotatedAPIToken.OwnerSubjectIDHash)
	}
}

func TestRotateAPITokenRefusedIdentityDoesNotRotate(t *testing.T) {
	t.Parallel()
	for _, refusal := range []error{ErrExternalIdentityInactive, ErrExternalIdentityNoDurableRoles} {
		store := &provisioningStore{fakeStore: &fakeStore{}, err: refusal}
		rec := rotateRequest(store, "external_github_user", false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%v: status = %d, want 403", refusal, rec.Code)
		}
		if store.rotatedAPIToken.OldTokenID != "" {
			t.Fatalf("%v: rotation ran for a refused identity", refusal)
		}
	}
	store := &provisioningStore{fakeStore: &fakeStore{}, err: errors.New("boom")}
	if rec := rotateRequest(store, "external_github_user", false); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestRotateAPITokenNonExternalSubjectSkipsResync(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "x"}
	if rec := rotateRequest(store, "external_saml", false); rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("calls = %d, want 0 for a durable SAML subject", len(store.calls))
	}
}

func TestListAndRevokeNeverProvision(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
	handler := &IdentityHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	list := httptest.NewRequest(http.MethodGet, "/api/v0/auth/local/api-tokens", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, ssoRequest(list, "external_github_user", false))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", rec.Code, rec.Body.String())
	}
	revoke := httptest.NewRequest(http.MethodPost, "/api/v0/auth/local/api-tokens/token-1/revoke", bytes.NewBufferString(`{}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, ssoRequest(revoke, "external_github_user", false))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("provision calls = %d, want 0: reads and revokes must not write identity rows", len(store.calls))
	}
	if store.revokedAPIToken.OwnerSubjectIDHash != "sha256:sso-subject" {
		t.Fatalf("revoke owner = %q, want the caller's own subject", store.revokedAPIToken.OwnerSubjectIDHash)
	}
}

func TestRotateAPITokenAllScopesAdminIgnoresOwnDurableRoles(t *testing.T) {
	t.Parallel()
	// A file-configured admin session has no durable role, so its own sync is
	// refused; rotating tokens must stay unrestricted for it, as before #12783.
	store := &provisioningStore{fakeStore: &fakeStore{}, err: ErrExternalIdentityNoDurableRoles}
	rec := rotateRequest(store, "external_oidc_user", true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("provision calls = %d, want 0 for an all-scope admin rotation", len(store.calls))
	}
	if store.rotatedAPIToken.OldTokenID != "token-1" || store.rotatedAPIToken.OwnerSubjectIDHash != "" {
		t.Fatalf("rotation = %#v, want the unrestricted admin rotation", store.rotatedAPIToken)
	}
}
