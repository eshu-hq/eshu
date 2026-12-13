// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package oidclogin

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

func TestCompleteOIDCLoginPropagatesOwnerAndCatalogAuthorization(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name        string
		role        string
		wantAll     bool
		wantEnforce bool
	}{
		{name: "owner", role: "owner", wantAll: true, wantEnforce: false},
		{name: "developer", role: "developer", wantAll: false, wantEnforce: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeStateStore{
				consume: StateRecord{
					StateHash:        SHA256Hash("state-secret"),
					NonceHash:        SHA256Hash("nonce-secret"),
					ProviderConfigID: "oidc-dev",
					TenantID:         "tenant_a",
					WorkspaceID:      "workspace_a",
					RedirectURIHash:  SHA256Hash("https://eshu.example.test/callback"),
					ExpiresAt:        now.Add(time.Minute),
				},
				consumeOK: true,
			}
			service := NewService(Config{Providers: []ProviderConfig{{
				ProviderConfigID: "oidc-dev",
				IssuerURL:        "https://idp.example.test",
				ClientID:         "client",
				RedirectURL:      "https://eshu.example.test/callback",
				TenantID:         "tenant_a",
				WorkspaceID:      "workspace_a",
			}}}, store, fixedGrantResolver{resolution: GrantResolution{
				RoleIDs:                      []string{test.role},
				AllScopes:                    test.wantAll,
				PermissionCatalogEnforced:    test.wantEnforce,
				AllowedPermissionFeatures:    []string{"repository_content"},
				AllowedPermissionDataClasses: []string{"source_content"},
			}}, func(context.Context, ProviderConfig) (Connector, error) {
				return &fakeConnector{claims: VerifiedClaims{
					Subject: "subject", Nonce: "nonce-secret", Groups: []string{"group"},
				}}, nil
			}, WithNow(func() time.Time { return now }))

			complete, err := service.CompleteOIDCLogin(context.Background(), auth.OIDCLoginCompleteRequest{
				State: "state-secret", Code: "auth-code",
			})
			if err != nil {
				t.Fatalf("CompleteOIDCLogin() error = %v", err)
			}
			if complete.Auth.AllScopes != test.wantAll ||
				complete.Auth.PermissionCatalogEnforced != test.wantEnforce {
				t.Fatalf("auth = %#v, want AllScopes=%t enforcement=%t", complete.Auth, test.wantAll, test.wantEnforce)
			}
		})
	}
}
