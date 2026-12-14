// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func TestCreateAPITokenBlankWorkspaceNeverProvisions(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "must-not-be-used"}
	rec := postToken(store, `{}`, "external_github_user", false, func(a *auth.AuthContext) { a.WorkspaceID = "" })
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (no durable user for a workspace-less session): %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("provision calls = %d, want 0 for a session with no workspace", len(store.calls))
	}
}

func TestCreateAPITokenUserIDGenerationFailureIsServerErrorWithoutProvisioning(t *testing.T) {
	t.Parallel()
	store := &provisioningStore{fakeStore: &fakeStore{}, userID: "user-sso-1"}
	handler := &IdentityHandler{Store: store, NewSecret: func() (string, error) { return "", errors.New("entropy unavailable") }}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/local/api-tokens", bytes.NewBufferString(`{}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, ssoRequest(req, "external_github_user", false))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 || store.createdAPIToken.TokenID != "" {
		t.Fatalf("calls=%d created=%#v, want no provisioning and no token after an id failure", len(store.calls), store.createdAPIToken)
	}
}

func TestRotateAPITokenWithoutProvisionerStorePassesThrough(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	rec := rotateRequest(store, "external_oidc_user", false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 for a store that cannot provision: %s", rec.Code, rec.Body.String())
	}
	if store.rotatedAPIToken.OldTokenID != "token-1" || store.rotatedAPIToken.OwnerSubjectIDHash != "sha256:sso-subject" {
		t.Fatalf("rotation = %#v, want the owner-scoped rotation to proceed", store.rotatedAPIToken)
	}
}

func TestExternalIdentityRefusalWritesDeniedTokenLifecycleAudit(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"create", "rotate"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			audit := &testutil.FakeGovernanceAuditAppender{}
			store := &provisioningStore{fakeStore: &fakeStore{}, err: ErrExternalIdentityNoDurableRoles}
			handler := &IdentityHandler{Store: store, Audit: audit, NewSecret: sequenceSecrets("user-cand", "token-2", "raw")}
			mux := http.NewServeMux()
			handler.Mount(mux)
			path := "/api/v0/auth/local/api-tokens"
			if op == "rotate" {
				path += "/token-1/rotate"
			}
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, ssoRequest(req, "external_github_user", false))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
			var found bool
			for _, event := range audit.Events {
				if event.Type == governanceaudit.EventTypeTokenLifecycle &&
					event.Decision == governanceaudit.DecisionDenied &&
					event.ReasonCode == "api_token_external_identity_denied" {
					found = true
				}
			}
			if !found {
				t.Fatalf("audit events = %#v, want a denied token_lifecycle api_token_external_identity_denied event", audit.Events)
			}
		})
	}
}
