// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/githublogin"
	"github.com/eshu-hq/eshu/go/internal/oidclogin"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestLocalStartupWiresAuthorizationReconciliation(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	dir := filename[:strings.LastIndex(filename, string(os.PathSeparator))]
	source, err := os.ReadFile(filepath.Join(dir, "wiring.go"))
	if err != nil {
		t.Fatalf("read wiring.go: %v", err)
	}
	text := string(source)
	for _, want := range []string{"reconcileAuthorizationCatalog(ctx, seedIdentityDB, logger)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("wiring.go missing startup reconciliation contract %q", want)
		}
	}
	reconcileSource, err := os.ReadFile(filepath.Join(dir, "authorization_reconciliation.go"))
	if err != nil {
		t.Fatalf("read authorization_reconciliation.go: %v", err)
	}
	for _, want := range []string{
		"ReconcileBuiltInAuthorizationCatalog(ctx)",
		"authorization catalog reconciliation complete",
	} {
		if !strings.Contains(string(reconcileSource), want) {
			t.Fatalf("authorization reconciliation helper missing %q", want)
		}
	}
}

func TestLocalOIDCGitHubAndRefreshAdaptersPreserveAuthorizationFlags(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"owner", "developer"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			wantAll := role == "owner"
			db := &localAuthorizationDB{responses: localAuthorizationRows(role)}
			oidcAdapter := &postgresOIDCStoreAdapter{store: pgstatus.NewOIDCLoginStore(db)}
			oidcGot, ok, err := oidcAdapter.ResolveGroupGrants(context.Background(), oidclogin.GrantQuery{
				ProviderConfigID: "provider", TenantID: "tenant", WorkspaceID: "workspace",
				GroupHashes: []string{"sha256:group"}, AsOf: time.Now().UTC(),
			})
			if err != nil || !ok {
				t.Fatalf("OIDC ResolveGroupGrants() = %#v, %v, %t", oidcGot, err, ok)
			}
			assertLocalAuthorization(t, oidcGot, wantAll)

			db = &localAuthorizationDB{responses: localAuthorizationRows(role)}
			githubAdapter := githubGrantResolverAdapter{oidcStore: pgstatus.NewOIDCLoginStore(db)}
			githubGot, ok, err := githubAdapter.ResolveGroupGrants(context.Background(), githublogin.GrantQuery{
				ProviderConfigID: "provider", TenantID: "tenant", WorkspaceID: "workspace",
				GroupHashes: []string{"sha256:org/team-slug"}, AsOf: time.Now().UTC(),
			})
			if err != nil || !ok {
				t.Fatalf("GitHub ResolveGroupGrants() = %#v, %v, %t", githubGot, err, ok)
			}
			assertLocalAuthorization(t, githubGot, wantAll)

			db = &localAuthorizationDB{responses: localAuthorizationRows(role)}
			refreshAdapter := &postgresRoleGrantResolver{store: pgstatus.NewOIDCLoginStore(db)}
			refreshGot, ok, err := refreshAdapter.ResolveGroupGrants(context.Background(), oidclogin.GrantQuery{
				ProviderConfigID: "provider", TenantID: "tenant", WorkspaceID: "workspace",
				GroupHashes: []string{"sha256:group"}, AsOf: time.Now().UTC(),
			})
			if err != nil || !ok {
				t.Fatalf("refresh ResolveGroupGrants() = %#v, %v, %t", refreshGot, err, ok)
			}
			assertLocalAuthorization(t, refreshGot, wantAll)

			db = &localAuthorizationDB{responses: localAuthorizationRows(role)}
			refreshAdapter = &postgresRoleGrantResolver{store: pgstatus.NewOIDCLoginStore(db)}
			refreshGot, ok, err = refreshAdapter.ResolveGroupGrants(context.Background(), oidclogin.GrantQuery{
				ProviderConfigID: "provider", TenantID: "tenant", WorkspaceID: "workspace",
				RoleIDs: []string{role}, AsOf: time.Now().UTC(),
			})
			if err != nil || !ok {
				t.Fatalf("active-role refresh ResolveGroupGrants() = %#v, %v, %t", refreshGot, err, ok)
			}
			assertLocalAuthorization(t, refreshGot, wantAll)
		})
	}
}

func assertLocalAuthorization(t *testing.T, got oidclogin.GrantResolution, wantAll bool) {
	t.Helper()
	if got.AllScopes != wantAll || got.PermissionCatalogEnforced == wantAll {
		t.Fatalf("authorization = %#v, want AllScopes=%t and enforcement=%t", got, wantAll, !wantAll)
	}
	if !wantAll && (!reflect.DeepEqual(got.AllowedPermissionFeatures, []string{"repository_content"}) ||
		!reflect.DeepEqual(got.AllowedPermissionDataClasses, []string{"source_content"})) {
		t.Fatalf("non-owner grants = %#v/%#v, want repository_content/source_content",
			got.AllowedPermissionFeatures, got.AllowedPermissionDataClasses)
	}
}

func localAuthorizationRows(role string) []localAuthorizationRowsResponse {
	if role == "owner" {
		return []localAuthorizationRowsResponse{{values: [][]any{{"owner", "sha256:policy"}}}}
	}
	return []localAuthorizationRowsResponse{
		{values: [][]any{{role, "sha256:policy"}}},
		{values: [][]any{{"scope_a"}}},
		{values: [][]any{{"repo_a", "scope_a"}}},
		{values: [][]any{{"repository_content", "source_content"}}},
	}
}

type localAuthorizationDB struct {
	responses []localAuthorizationRowsResponse
}

type localAuthorizationRowsResponse struct {
	values [][]any
	index  int
}

func (d *localAuthorizationDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if len(d.responses) == 0 {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	response := d.responses[0]
	d.responses = d.responses[1:]
	return &response, nil
}

func (*localAuthorizationDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return localAuthorizationResult{}, nil
}

func (r *localAuthorizationRowsResponse) Next() bool {
	return r.index < len(r.values)
}

func (r *localAuthorizationRowsResponse) Scan(dest ...any) error {
	if !r.Next() {
		return fmt.Errorf("scan after rows exhausted")
	}
	row := r.values[r.index]
	r.index++
	for i, target := range dest {
		value, ok := row[i].(string)
		if !ok {
			return fmt.Errorf("row value %d is %T, want string", i, row[i])
		}
		pointer, ok := target.(*string)
		if !ok {
			return fmt.Errorf("scan target %d is %T, want *string", i, target)
		}
		*pointer = value
	}
	return nil
}

func (*localAuthorizationRowsResponse) Err() error   { return nil }
func (*localAuthorizationRowsResponse) Close() error { return nil }

type localAuthorizationResult struct{}

func (localAuthorizationResult) LastInsertId() (int64, error) { return 0, nil }
func (localAuthorizationResult) RowsAffected() (int64, error) { return 1, nil }
