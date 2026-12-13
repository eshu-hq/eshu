// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// loginRowsDB serves the tenant-scoped active-login-provider query with a
// fixed set of rows, each (provider_config_id, provider_kind, display_label,
// brand_preset).
type loginRowsDB struct{ rows [][]string }

func (f *loginRowsDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &loginRows{data: f.rows}, nil
}

func (f *loginRowsDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("loginRowsDB: unexpected exec")
}

type loginRows struct {
	data [][]string
	idx  int
}

func (r *loginRows) Next() bool { r.idx++; return r.idx <= len(r.data) }
func (r *loginRows) Scan(dest ...any) error {
	for i, v := range r.data[r.idx-1] {
		*dest[i].(*string) = v
	}
	return nil
}
func (r *loginRows) Err() error   { return nil }
func (r *loginRows) Close() error { return nil }

// TestCoreListLoginProvidersAppliesOperatorBranding is the shared-core twin of
// the local API's branding proof (#12774): operator label and preset reach the
// pre-auth list, and an unsafe stored label or a preset that does not fit the
// kind falls back to the generic protocol label and icon.
func TestCoreListLoginProvidersAppliesOperatorBranding(t *testing.T) {
	t.Parallel()

	store := &coreAuthProviderListStore{
		identity: pgstatus.NewIdentitySubjectStore(&loginRowsDB{rows: [][]string{
			{"pc_okta", "external_oidc", "Example Okta", "okta"},
			{"pc_plain", "external_saml", "", ""},
			{"pc_gh", "external_github", "", "github"},
			{"pc_unsafe", "external_oidc", "<script>x</script>", "saml"},
		}}),
		samlRuntimeEnabled:   true,
		githubRuntimeEnabled: true,
	}
	items, err := store.ListLoginProviders(context.Background(), "default")
	if err != nil {
		t.Fatalf("ListLoginProviders() error = %v", err)
	}
	want := []query.AuthProviderItem{
		{ProviderConfigID: "pc_okta", DisplayLabel: "Example Okta", ProviderKind: "oidc", IconHint: "okta"},
		{ProviderConfigID: "pc_plain", DisplayLabel: "Single sign-on (SAML)", ProviderKind: "saml", IconHint: "saml"},
		{ProviderConfigID: "pc_gh", DisplayLabel: "GitHub", ProviderKind: "github", IconHint: "github"},
		{ProviderConfigID: "pc_unsafe", DisplayLabel: "Single sign-on (OIDC)", ProviderKind: "oidc", IconHint: "oidc"},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items, want %d: %+v", len(items), len(want), items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, items[i], want[i])
		}
	}
}
