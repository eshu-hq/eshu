// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
)

// TestIdentityAPITokenResolutionAllScopesOnlyForPersonalOwner pins #12783:
// built-in catalog seeding gives the owner role no scope or repository target
// rows, so a personal token held by an owner resolves AllScopes=true (the same
// owner shortcut OIDC and browser sessions use). Every other role, and every
// service-principal token even when it holds the owner role, stays bounded by
// its explicit targets.
func TestIdentityAPITokenResolutionAllScopesOnlyForPersonalOwner(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		tokenClass string
		roles      []string
		want       bool
	}{
		{"personal owner", "personal", []string{"developer", "owner"}, true},
		{"personal developer", "personal", []string{"developer"}, false},
		{"personal tenant admin", "personal", []string{"tenant_admin"}, false},
		{"service principal holding owner", "service_principal", []string{"owner"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			roleRows := make([][]any, 0, len(tc.roles))
			for _, role := range tc.roles {
				roleRows = append(roleRows, []any{role, "sha256:policy-a"})
			}
			subject := []any{"sha256:token", tc.tokenClass, "tenant_a", "workspace_a", "sha256:user-subject", "", "sha256:token-policy"}
			if tc.tokenClass == "service_principal" {
				subject = []any{"sha256:token", tc.tokenClass, "tenant_a", "workspace_a", "", "sp_automation", "sha256:token-policy"}
			}
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{subject}},
				{rows: roleRows},
				{rows: [][]any{{"ask_search", "source_content"}}},
				{rows: [][]any{}},
				{rows: [][]any{}},
			}}
			resolution, ok, err := NewScopedAPITokenStore(db).ResolveIdentityAPITokenHash(context.Background(), "sha256:token", now)
			if err != nil || !ok {
				t.Fatalf("ResolveIdentityAPITokenHash() ok=%v err=%v, want a resolved token", ok, err)
			}
			if resolution.AllScopes != tc.want {
				t.Fatalf("AllScopes = %v, want %v for %s with roles %v", resolution.AllScopes, tc.want, tc.tokenClass, tc.roles)
			}
		})
	}
}

// TestSeededOwnerRoleHoldsEveryFeatureOtherBuiltInRolesHold pins why an owner
// token can stay catalog-enforced while carrying AllScopes (#12783): the
// authorization catalog seeds owner with every permission family any other
// built-in role holds, so AllScopes widens scope without narrowing features.
func TestSeededOwnerRoleHoldsEveryFeatureOtherBuiltInRolesHold(t *testing.T) {
	t.Parallel()
	catalog, err := capabilitycatalog.Load()
	if err != nil {
		t.Fatalf("capabilitycatalog.Load() error = %v", err)
	}
	// Only permission-family names gate a route. A role grant whose action has
	// no family (sensitive.data.read today) is seeded under its action name and
	// no handler checks it, so it is not a gating feature.
	gating := make(map[string]struct{}, len(catalog.Authorization.PermissionFamilies))
	for _, family := range catalog.Authorization.PermissionFamilies {
		gating[family.Family] = struct{}{}
	}
	snapshot := catalogPermissionSnapshot(catalog.Authorization)
	owner := snapshot["owner"]
	if len(owner) == 0 {
		t.Fatal("owner role has no seeded grants")
	}
	for role, features := range snapshot {
		for feature := range features {
			if _, isGating := gating[feature]; !isGating {
				continue
			}
			if _, ok := owner[feature]; !ok {
				t.Errorf("owner is missing feature %q that built-in role %q holds", feature, role)
			}
		}
	}
}
