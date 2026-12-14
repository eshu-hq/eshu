// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scopedtoken

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// scriptedIdentityDB answers each read with the next canned result set, in the
// order ResolveIdentityAPITokenHash issues them: subject, roles, permissions,
// scope targets, repository targets. Exec (the last-used update) succeeds.
type scriptedIdentityDB struct {
	responses [][][]any
	next      int
}

func (d *scriptedIdentityDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	rows := &scriptedIdentityRows{rows: d.responses[d.next]}
	d.next++
	return rows, nil
}

func (d *scriptedIdentityDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return driverResult{}, nil
}

type driverResult struct{}

func (driverResult) LastInsertId() (int64, error) { return 0, nil }
func (driverResult) RowsAffected() (int64, error) { return 1, nil }

type scriptedIdentityRows struct {
	rows  [][]any
	index int
}

func (r *scriptedIdentityRows) Next() bool { return r.index < len(r.rows) }
func (r *scriptedIdentityRows) Err() error { return nil }
func (r *scriptedIdentityRows) Close() error {
	return nil
}

func (r *scriptedIdentityRows) Scan(dest ...any) error {
	row := r.rows[r.index]
	r.index++
	for i := range dest {
		if target, ok := dest[i].(*string); ok && i < len(row) {
			*target, _ = row[i].(string)
		}
	}
	return nil
}

// TestPostgresIdentityResolverCarriesAllScopesForPersonalOwnerOnly proves the
// resolver copies the store's owner decision onto the bearer AuthContext
// (#12783) and never grants it to a non-owner personal token or a
// service-principal token.
func TestPostgresIdentityResolverCarriesAllScopesForPersonalOwnerOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		subject []any
		role    string
		want    bool
	}{
		{"personal owner", []any{"sha256:t", "personal", "tenant_a", "workspace_a", "sha256:user", "", "sha256:p"}, "owner", true},
		{"personal developer", []any{"sha256:t", "personal", "tenant_a", "workspace_a", "sha256:user", "", "sha256:p"}, "developer", false},
		{"service principal owner", []any{"sha256:t", "service_principal", "tenant_a", "workspace_a", "", "sp_1", "sha256:p"}, "owner", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			script := &scriptedIdentityDB{responses: [][][]any{
				{tc.subject},
				{{tc.role, "sha256:p"}},
				{{"ask_search", "source_content"}},
				{},
				{},
			}}
			resolver := NewPostgresIdentityResolver(pgstatus.NewScopedAPITokenStore(script))
			got, ok, err := resolver.ResolveScopedToken(context.Background(), "raw-token")
			if err != nil || !ok {
				t.Fatalf("ResolveScopedToken() ok=%v err=%v, want a resolved token", ok, err)
			}
			if got.AllScopes != tc.want {
				t.Fatalf("AllScopes = %v, want %v", got.AllScopes, tc.want)
			}
			if got.Mode != auth.AuthModeScoped || !got.PermissionCatalogEnforced {
				t.Fatalf("auth = %#v, want a catalog-enforced scoped bearer regardless of AllScopes", got)
			}
		})
	}
}
