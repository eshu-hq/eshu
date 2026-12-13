// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githublogin

import (
	"context"
	"testing"
	"time"
)

func TestCompleteGitHubLoginPropagatesOwnerAndCatalogAuthorization(t *testing.T) {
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
			provider := testProvider()
			store := &fakeStateStore{
				consume: StateRecord{
					StateHash:        SHA256Hash("state-secret"),
					ProviderConfigID: provider.ProviderConfigID,
					TenantID:         provider.TenantID,
					WorkspaceID:      provider.WorkspaceID,
					RedirectURIHash:  SHA256Hash(provider.RedirectURL),
					ExpiresAt:        now.Add(time.Minute),
				},
				consumeOK: true,
			}
			service := NewService(Config{Providers: []ProviderConfig{provider}}, store,
				fixedGithubGrantResolver{resolution: GrantResolution{
					RoleIDs:                      []string{test.role},
					AllScopes:                    test.wantAll,
					PermissionCatalogEnforced:    test.wantEnforce,
					AllowedPermissionFeatures:    []string{"repository_content"},
					AllowedPermissionDataClasses: []string{"source_content"},
				}},
				fakeConnectorFactory(Identity{
					Subject: "12345", Email: "user@example.test",
					ActiveOrgs: []string{"eshu-hq"}, TeamHandles: []string{"eshu-hq/team-slug"},
				}), WithNow(func() time.Time { return now }))

			complete, err := service.CompleteGitHubLogin(context.Background(), CompleteRequest{
				State: "state-secret", Code: "auth-code",
			})
			if err != nil {
				t.Fatalf("CompleteGitHubLogin() error = %v", err)
			}
			if complete.Auth.AllScopes != test.wantAll ||
				complete.Auth.PermissionCatalogEnforced != test.wantEnforce {
				t.Fatalf("auth = %#v, want AllScopes=%t enforcement=%t", complete.Auth, test.wantAll, test.wantEnforce)
			}
		})
	}
}

type fixedGithubGrantResolver struct {
	resolution GrantResolution
}

func (r fixedGithubGrantResolver) ResolveGroupGrants(
	context.Context,
	GrantQuery,
) (GrantResolution, bool, error) {
	return r.resolution, true, nil
}
