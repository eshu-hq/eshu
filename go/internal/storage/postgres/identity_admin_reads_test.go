// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// adminReadQueryCase pairs an admin read-list SQL string with the columns it
// must select and the secret/hash columns it must never select.
type adminReadQueryCase struct {
	name      string
	query     string
	want      []string
	forbidden []string
	params    []string
}

// TestAdminIdentityReadQueriesSecurity verifies every admin identity read-list
// query selects only metadata columns, is tenant-scoped by parameter, is
// bounded by LIMIT, and never selects a hashed secret, invite code, credential
// handle, or external group hash.
func TestAdminIdentityReadQueriesSecurity(t *testing.T) {
	t.Parallel()

	cases := []adminReadQueryCase{
		{
			name:  "invitations",
			query: listAdminInvitationsQuery,
			// tombstoned_at IS NULL required: identity_invitations has tombstoned_at
			// independent of status; the active partial index requires BOTH.
			want: []string{"invite_id", "role_id", "status", "expires_at", "accepted_at", "revoked_at", "tombstoned_at IS NULL"},
			forbidden: []string{
				"invite_code_hash", "invitee_handle_hash", "inviter_subject_id_hash",
			},
			params: []string{"$1", "$2"},
		},
		{
			name:  "role_assignments",
			query: listAdminRoleAssignmentsQuery,
			// tombstoned_at IS NULL required: identity_membership_roles has tombstoned_at
			// independent of status.
			want:      []string{"user_id", "role_id", "assignment_source", "status", "effective_at", "expires_at", "tombstoned_at IS NULL"},
			forbidden: []string{"policy_revision_hash"},
			params:    []string{"$1", "$2", "$3"},
		},
		{
			name:  "roles",
			query: listAdminRolesQuery,
			// tombstoned_at IS NULL required: identity_roles has tombstoned_at
			// independent of status.
			want:      []string{"role_id", "status", "built_in", "tombstoned_at IS NULL"},
			forbidden: []string{"role_key_hash", "policy_revision_hash"},
			params:    []string{"$1"},
		},
		{
			name:  "role_grants",
			query: listAdminRoleGrantsQuery,
			// tombstoned_at IS NULL required: identity_role_grants has tombstoned_at
			// independent of status; role and grant set must agree on liveness.
			want:      []string{"role_id", "grant_id", "action", "feature", "data_class", "scope_class", "status", "tombstoned_at IS NULL"},
			forbidden: []string{"scope_id_hash", "repository_id_hash", "policy_revision_hash"},
			params:    []string{"$1"},
		},
		{
			name:  "idp_providers",
			query: listAdminIdPProvidersQuery,
			// tombstoned_at IS NULL required: identity_provider_configs has tombstoned_at
			// independent of status.
			want: []string{"provider_config_id", "provider_kind", "status", "tombstoned_at IS NULL"},
			forbidden: []string{
				"provider_key_hash", "issuer_hash", "metadata_url_hash",
				"entity_id_hash", "client_id_hash", "credential_handle",
			},
			params: []string{"$1"},
		},
		{
			name:  "idp_group_mappings",
			query: listAdminIdPGroupMappingsQuery,
			// tombstoned_at IS NULL required: identity_provider_group_role_mappings has
			// tombstoned_at independent of status.
			want:      []string{"mapping_ref", "provider_config_id", "role_id", "status", "effective_at", "expires_at", "tombstoned_at IS NULL"},
			forbidden: []string{"policy_revision_hash"},
			params:    []string{"$1", "$2", "$3"},
		},
		{
			name:  "api_tokens",
			query: listAdminAPITokensQuery,
			// identity_token_metadata has no tombstoned_at column; tokens use
			// revoked_at + status instead. display_label is the real,
			// non-secret operator-facing label (issue #3708); it is safe to
			// return to a tenant admin, unlike display_handle_hash.
			want:      []string{"token_id", "token_class", "user_id", "service_principal_id", "status", "issued_at", "expires_at", "revoked_at", "display_label"},
			forbidden: []string{"token_hash", "display_handle_hash"},
			params:    []string{"$1", "$2"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.want {
				if !strings.Contains(tc.query, want) {
					t.Errorf("%s query missing column %q", tc.name, want)
				}
			}
			for _, forbidden := range tc.forbidden {
				if strings.Contains(tc.query, forbidden) {
					t.Errorf("%s query must not expose secret column %q", tc.name, forbidden)
				}
			}
			// The external_group_hash column is the hashed group-name secret. It
			// may appear only inside the mapping_ref SHA-256 digest input (which is
			// one-way and opaque) and must never be SELECTed as a bare output
			// column. Assert it is not selected bare in any form.
			if tc.name == "idp_group_mappings" {
				if !mappingGroupHashOnlyInDigest(tc.query) {
					t.Errorf("idp_group_mappings query exposes external_group_hash outside the mapping_ref digest")
				}
			}
			for _, param := range tc.params {
				if !strings.Contains(tc.query, param) {
					t.Errorf("%s query missing bind parameter %q", tc.name, param)
				}
			}
			if !strings.Contains(tc.query, "LIMIT") {
				t.Errorf("%s query must be bounded by LIMIT", tc.name)
			}
			if !strings.Contains(tc.query, "tenant_id = $1") {
				t.Errorf("%s query must scope by tenant_id = $1", tc.name)
			}
		})
	}
}

func mappingGroupHashOnlyInDigest(query string) bool {
	return strings.Count(query, "external_group_hash") == 1 &&
		strings.Contains(query, "external_group_hash, 'UTF8')), 'hex') AS mapping_ref")
}

func TestAdminGroupHashGuardRejectsSameLineColumn(t *testing.T) {
	t.Parallel()

	if !mappingGroupHashOnlyInDigest(listAdminIdPGroupMappingsQuery) {
		t.Fatal("current mapping query should keep the group hash inside its digest")
	}
	seeded := strings.Replace(listAdminIdPGroupMappingsQuery,
		"AS mapping_ref,", "AS mapping_ref, external_group_hash,", 1)
	if seeded == listAdminIdPGroupMappingsQuery {
		t.Fatal("failed to seed a raw group hash output column")
	}
	if mappingGroupHashOnlyInDigest(seeded) {
		t.Fatal("guard accepted a same-line raw group hash output column")
	}
}

// TestAdminIdentityReadsNilDatabase verifies every admin read returns an error
// when the store has no database handle.
func TestAdminIdentityReadsNilDatabase(t *testing.T) {
	t.Parallel()

	store := &IdentitySubjectStore{database: nil}
	if _, err := store.ListAdminInvitationsPage(nil, "tenant", "workspace", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminInvitationsPage: expected error for nil database")
	}
	if _, err := store.ListAdminRoleAssignmentsPage(nil, "tenant", "workspace", "", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminRoleAssignmentsPage: expected error for nil database")
	}
	if _, _, err := store.ListAdminRolesPage(nil, "tenant", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminRolesPage: expected error for nil database")
	}
	if _, err := store.ListAdminIdPProvidersPage(nil, "tenant", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminIdPProvidersPage: expected error for nil database")
	}
	if _, err := store.ListAdminIdPGroupMappingsPage(nil, "tenant", "workspace", "", 500); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminIdPGroupMappingsPage: expected error for nil database")
	}
	if _, err := store.ListAdminAPITokensPage(nil, "tenant", "workspace", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminAPITokensPage: expected error for nil database")
	}
}

// TestAdminIdentityReadQueriesExcludeTombstones verifies that every admin
// identity read-list query for tables that carry tombstoned_at filters out
// soft-deleted rows via "tombstoned_at IS NULL".
//
// Background: tombstoned_at is INDEPENDENT of status — the active partial
// indexes on these tables require BOTH status='active' AND tombstoned_at IS NULL.
// A tombstoned row can still carry status='active', so filtering by status alone
// would return deleted rows. The login/resolution paths (identity_local_sql.go,
// identity_saml_sql.go, identity_api_tokens_sql.go, resolveOIDCGroupRolesQuery)
// all exclude tombstones; these admin list queries must agree.
//
// identity_token_metadata has no tombstoned_at column; tokens use revoked_at
// and status instead, so the api_tokens query is explicitly excluded here.
func TestAdminIdentityReadQueriesExcludeTombstones(t *testing.T) {
	t.Parallel()

	tombstoneQueries := []struct {
		name  string
		query string
	}{
		{"invitations", listAdminInvitationsQuery},
		{"role_assignments", listAdminRoleAssignmentsQuery},
		{"roles", listAdminRolesQuery},
		{"role_grants", listAdminRoleGrantsQuery},
		{"idp_providers", listAdminIdPProvidersQuery},
		{"idp_group_mappings", listAdminIdPGroupMappingsQuery},
	}

	for _, tc := range tombstoneQueries {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(tc.query, "tombstoned_at IS NULL") {
				t.Errorf("%s query must filter tombstoned rows with 'tombstoned_at IS NULL'; "+
					"a tombstoned row can still carry status='active' and would be returned without this filter", tc.name)
			}
		})
	}

	// Confirm api_tokens does NOT have tombstoned_at (would be a schema error
	// if the column were added and this filter were omitted).
	t.Run("api_tokens_no_tombstone_column", func(t *testing.T) {
		t.Parallel()
		if strings.Contains(listAdminAPITokensQuery, "tombstoned_at") {
			t.Error("api_tokens query references tombstoned_at but identity_token_metadata has no such column; update the query or this assertion")
		}
	})
}

// TestAdminIdentityReadsRejectBlankTenant verifies every admin read rejects a
// blank tenant id before touching the database, so an empty AuthContext can
// never list across tenants.
func TestAdminIdentityReadsRejectBlankTenant(t *testing.T) {
	t.Parallel()

	store := &IdentitySubjectStore{database: &fakeExecQueryer{}}
	if _, err := store.ListAdminInvitationsPage(nil, "  ", "workspace", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminInvitationsPage: expected error for blank tenant")
	}
	if _, err := store.ListAdminRoleAssignmentsPage(nil, "", "workspace", "", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminRoleAssignmentsPage: expected error for blank tenant")
	}
	if _, _, err := store.ListAdminRolesPage(nil, "", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminRolesPage: expected error for blank tenant")
	}
	if _, err := store.ListAdminIdPProvidersPage(nil, "", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminIdPProvidersPage: expected error for blank tenant")
	}
	if _, err := store.ListAdminIdPGroupMappingsPage(nil, "", "workspace", "", 500); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminIdPGroupMappingsPage: expected error for blank tenant")
	}
	if _, err := store.ListAdminAPITokensPage(nil, "", "workspace", 100, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Error("ListAdminAPITokensPage: expected error for blank tenant")
	}
}
