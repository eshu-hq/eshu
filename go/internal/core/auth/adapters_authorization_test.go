// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/githublogin"
	"github.com/eshu-hq/eshu/go/internal/oidclogin"
	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestCoreOIDCAndGitHubAdaptersPreserveOwnerAndCatalogAuth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		role        string
		wantAll     bool
		wantEnforce bool
	}{
		{name: "owner", role: "owner", wantAll: true, wantEnforce: false},
		{name: "developer", role: "developer", wantAll: false, wantEnforce: true},
		{name: "tenant_admin", role: "tenant_admin", wantAll: false, wantEnforce: true},
		{name: "operator", role: "operator", wantAll: false, wantEnforce: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			responses := authorizationResolutionRows(test.role)
			db := &authorizationAdapterDB{responses: responses}
			oidcAdapter := &corePostgresOIDCStoreAdapter{
				store: pgstatus.NewOIDCLoginStore(db),
			}
			oidcGot, ok, err := oidcAdapter.ResolveGroupGrants(context.Background(), oidclogin.GrantQuery{
				ProviderConfigID: "provider",
				TenantID:         "tenant",
				WorkspaceID:      "workspace",
				GroupHashes:      []string{"sha256:group"},
				AsOf:             time.Now().UTC(),
			})
			if err != nil || !ok {
				t.Fatalf("OIDC ResolveGroupGrants() = %#v, %v, %t", oidcGot, err, ok)
			}
			assertAuthorizationResolution(t, oidcGot, test.wantAll, test.wantEnforce)

			db = &authorizationAdapterDB{responses: authorizationResolutionRows(test.role)}
			githubAdapter := coreGitHubGrantResolverAdapter{
				oidcStore: pgstatus.NewOIDCLoginStore(db),
			}
			githubGot, ok, err := githubAdapter.ResolveGroupGrants(context.Background(), githublogin.GrantQuery{
				ProviderConfigID: "provider",
				TenantID:         "tenant",
				WorkspaceID:      "workspace",
				GroupHashes:      []string{"sha256:org/team-slug"},
				AsOf:             time.Now().UTC(),
			})
			if err != nil || !ok {
				t.Fatalf("GitHub ResolveGroupGrants() = %#v, %v, %t", githubGot, err, ok)
			}
			assertAuthorizationResolution(t, githubGot, test.wantAll, test.wantEnforce)
		})
	}
}

func TestCoreRefreshAdapterDowngradesRevokedOwnerToCatalogRole(t *testing.T) {
	t.Parallel()

	resolver := &coreRoleGrantResolver{store: pgstatus.NewOIDCLoginStore(&authorizationAdapterDB{
		responses: authorizationResolutionRows("developer"),
	})}
	got, ok, err := resolver.ResolveGroupGrants(context.Background(), oidclogin.GrantQuery{
		ProviderConfigID: "provider",
		TenantID:         "tenant",
		WorkspaceID:      "workspace",
		RoleIDs:          []string{"owner"},
		AsOf:             time.Now().UTC(),
	})
	if err != nil || !ok {
		t.Fatalf("refresh ResolveGroupGrants() = %#v, %v, %t", got, err, ok)
	}
	if got.AllScopes || !got.PermissionCatalogEnforced {
		t.Fatalf("refresh resolution = %#v, want catalog-enforced non-owner", got)
	}
	if got.RoleIDs[0] != "developer" {
		t.Fatalf("refresh role IDs = %#v, want developer after owner revocation", got.RoleIDs)
	}
}

func TestCoreSessionAdapterRecordsSSOProofOnlyForOwner(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		all     bool
		enforce bool
	}{
		{name: "owner", all: true, enforce: false},
		{name: "developer", all: false, enforce: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			db := &authorizationAdapterDB{}
			adapter := &corePostgresBrowserSessionAdapter{
				store:        pgstatus.NewBrowserSessionStore(db),
				signInPolicy: pgstatus.NewIdentitySubjectStore(db),
			}
			err := adapter.CreateBrowserSession(context.Background(), query.BrowserSessionCreateRecord{
				SessionHash:               "sha256:session-" + test.name,
				CSRFTokenHash:             "sha256:csrf",
				TenantID:                  "tenant",
				WorkspaceID:               "workspace",
				PolicyRevisionHash:        "sha256:policy",
				RoleIDs:                   []string{test.name},
				AllScopes:                 test.all,
				PermissionCatalogEnforced: test.enforce,
				ExternalProviderConfigID:  "provider",
				ExternalSubjectIDHash:     "sha256:subject",
				ExternalGroupHashes:       []string{"sha256:group"},
				ExternalAuthValidatedAt:   now,
				ExternalAuthStaleAfter:    now.Add(time.Hour),
				IssuedAt:                  now,
				LastSeenAt:                now,
				IdleExpiresAt:             now.Add(time.Hour),
				AbsoluteExpiresAt:         now.Add(8 * time.Hour),
				UpdatedAt:                 now,
			})
			if err != nil {
				t.Fatalf("CreateBrowserSession() error = %v", err)
			}
			proofWrites := 0
			for _, exec := range db.execs {
				if strings.Contains(exec.query, "sso_admin_verified_at") {
					proofWrites++
				}
			}
			wantProofWrites := 0
			if test.all {
				wantProofWrites = 1
			}
			if proofWrites != wantProofWrites {
				t.Fatalf("SSO proof writes = %d, want %d; execs=%#v", proofWrites, wantProofWrites, db.execs)
			}
		})
	}
}

func assertAuthorizationResolution(t *testing.T, got oidclogin.GrantResolution, wantAll, wantEnforce bool) {
	t.Helper()
	if got.AllScopes != wantAll || got.PermissionCatalogEnforced != wantEnforce {
		t.Fatalf("authorization = %#v, want AllScopes=%t PermissionCatalogEnforced=%t", got, wantAll, wantEnforce)
	}
	if wantAll {
		if len(got.AllowedPermissionFeatures) != 0 || len(got.AllowedPermissionDataClasses) != 0 {
			t.Fatalf("owner authorization retained catalog grants: %#v", got)
		}
		return
	}
	if !reflect.DeepEqual(got.AllowedPermissionFeatures, []string{"repository_content"}) ||
		!reflect.DeepEqual(got.AllowedPermissionDataClasses, []string{"source_content"}) {
		t.Fatalf("non-owner authorization grants = %#v/%#v, want repository_content/source_content",
			got.AllowedPermissionFeatures, got.AllowedPermissionDataClasses)
	}
}

func authorizationResolutionRows(role string) []authorizationAdapterRows {
	if role == "owner" {
		return []authorizationAdapterRows{{values: [][]any{{"owner", "sha256:policy"}}}}
	}
	return []authorizationAdapterRows{
		{values: [][]any{{role, "sha256:policy"}}},
		{values: [][]any{{"scope_a"}}},
		{values: [][]any{{"repo_a", "scope_a"}}},
		{values: [][]any{{"repository_content", "source_content"}}},
	}
}

type authorizationAdapterDB struct {
	responses []authorizationAdapterRows
	execs     []authorizationAdapterExec
}

type authorizationAdapterExec struct {
	query string
	args  []any
}

type authorizationAdapterRows struct {
	values [][]any
	index  int
}

func (d *authorizationAdapterDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if len(d.responses) == 0 {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	response := d.responses[0]
	d.responses = d.responses[1:]
	return &response, nil
}

func (d *authorizationAdapterDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	d.execs = append(d.execs, authorizationAdapterExec{query: query, args: append([]any(nil), args...)})
	return authorizationAdapterResult{}, nil
}

func (r *authorizationAdapterRows) Next() bool {
	return r.index < len(r.values)
}

func (r *authorizationAdapterRows) Scan(dest ...any) error {
	if !r.Next() {
		return fmt.Errorf("scan after rows exhausted")
	}
	row := r.values[r.index]
	r.index++
	for i := range dest {
		if i >= len(row) {
			return fmt.Errorf("row has %d values, need %d", len(row), len(dest))
		}
		value, ok := row[i].(string)
		if !ok {
			return fmt.Errorf("row value %d is %T, want string", i, row[i])
		}
		target, ok := dest[i].(*string)
		if !ok {
			return fmt.Errorf("scan target %d is %T, want *string", i, dest[i])
		}
		*target = value
	}
	return nil
}

func (*authorizationAdapterRows) Err() error   { return nil }
func (*authorizationAdapterRows) Close() error { return nil }

type authorizationAdapterResult struct{}

func (authorizationAdapterResult) LastInsertId() (int64, error) { return 0, nil }
func (authorizationAdapterResult) RowsAffected() (int64, error) { return 1, nil }
