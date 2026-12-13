// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
)

func TestSeedBuiltInAuthorizationCatalogIsIdempotentAndCatalogBacked(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := NewIdentitySubjectStore(db)
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 2; i++ {
		if err := store.SeedBuiltInAuthorizationCatalog(
			context.Background(), "tenant_a", "sha256:policy", now,
		); err != nil {
			t.Fatalf("SeedBuiltInAuthorizationCatalog() call %d error = %v", i+1, err)
		}
	}
	if got := countCatalogExecs(db.execs, "INSERT INTO identity_roles"); got != 14 {
		t.Fatalf("role seed exec count = %d, want 14", got)
	}
	if got := countCatalogExecs(db.execs, "INSERT INTO identity_role_grants"); got < 2 {
		t.Fatalf("grant seed exec count = %d, want grants from both calls", got)
	}
	for _, exec := range db.execs {
		if strings.Contains(exec.query, "INSERT INTO identity_role_grants") &&
			!strings.Contains(exec.query, "ON CONFLICT (tenant_id, role_id, grant_id) DO NOTHING") {
			t.Fatalf("grant seed is not insert-only:\n%s", exec.query)
		}
	}
}

func TestReconcileBuiltInAuthorizationCatalogBackfillsActiveTenants(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{"tenant_existing", "sha256:existing-policy"}},
		}},
	}
	tenantCount, err := NewIdentitySubjectStore(db).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if err != nil {
		t.Fatalf("ReconcileBuiltInAuthorizationCatalog() error = %v", err)
	}
	if tenantCount != 1 {
		t.Fatalf("reconciled tenant count = %d, want 1", tenantCount)
	}
	if len(db.queries) != 1 || !strings.Contains(db.queries[0].query, "FROM tenants") {
		t.Fatalf("tenant reconciliation query = %#v, want active tenant scan", db.queries)
	}
	if got := countCatalogExecs(db.execs, "INSERT INTO identity_roles"); got != 7 {
		t.Fatalf("backfill role exec count = %d, want seven roles", got)
	}
	if countCatalogExecs(db.execs, "INSERT INTO identity_role_grants") == 0 {
		t.Fatal("backfill inserted no catalog grants")
	}
}

func TestReconcileBuiltInAuthorizationCatalogDefaultsLegacyPolicyRevision(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{"legacy_tenant", ""}},
		}},
	}
	tenantCount, err := NewIdentitySubjectStore(db).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if err != nil {
		t.Fatalf("ReconcileBuiltInAuthorizationCatalog() error = %v", err)
	}
	if tenantCount != 1 {
		t.Fatalf("reconciled tenant count = %d, want 1", tenantCount)
	}
	foundDefault := false
	for _, exec := range db.execs {
		for _, arg := range exec.args {
			if arg == defaultAuthorizationCatalogPolicyRevisionHash {
				foundDefault = true
			}
		}
	}
	if !foundDefault {
		t.Fatalf("legacy tenant seed did not use default policy revision %q", defaultAuthorizationCatalogPolicyRevisionHash)
	}
}

func TestCatalogAuthorizationGrantsMatchEveryBuiltInRole(t *testing.T) {
	t.Parallel()

	catalog, err := capabilitycatalog.Load()
	if err != nil {
		t.Fatalf("capabilitycatalog.Load() error = %v", err)
	}
	got := catalogPermissionSnapshot(catalog.Authorization)
	want := map[string]map[string][]string{
		"owner": {
			"admin.manage":          {"admin_metadata"},
			"admin_recovery":        {"admin_metadata", "status_metadata"},
			"ask_search":            {"ask_reasoning", "documentation_semantic", "source_content"},
			"audit_export":          {"audit_sensitive"},
			"cloud_iac":             {"cloud_iac"},
			"docs_semantic":         {"documentation_semantic"},
			"identity_admin":        {"admin_metadata"},
			"operations_status":     {"catalog_metadata", "status_metadata"},
			"operator_dead_letters": {"repository_metadata", "service_runtime", "status_metadata"},
			"repository_content":    {"repository_metadata", "source_content"},
			"roles_grants":          {"admin_metadata", "catalog_metadata"},
			"secrets_iam":           {"secret_iam_risk"},
			"service_runtime":       {"repository_metadata", "service_runtime", "status_metadata"},
			"supply_chain":          {"supply_chain_security"},
			"tokens":                {"token_metadata"},
		},
		"tenant_admin": {
			"admin.manage":      {"admin_metadata"},
			"identity_admin":    {"admin_metadata"},
			"operations_status": {"catalog_metadata", "status_metadata"},
			"roles_grants":      {"admin_metadata", "catalog_metadata"},
			"tokens":            {"token_metadata"},
		},
		"developer": {
			"ask_search":         {"ask_reasoning", "documentation_semantic", "source_content"},
			"docs_semantic":      {"documentation_semantic"},
			"repository_content": {"repository_metadata", "source_content"},
			"service_runtime":    {"repository_metadata", "service_runtime"},
		},
		"operator": {
			"admin_recovery":        {"admin_metadata", "status_metadata"},
			"operations_status":     {"catalog_metadata", "status_metadata"},
			"operator_dead_letters": {"repository_metadata", "service_runtime", "status_metadata"},
			"service_runtime":       {"repository_metadata", "service_runtime", "status_metadata"},
		},
		"security_analyst": {
			"audit_export": {"audit_sensitive"},
			"cloud_iac":    {"cloud_iac"},
			"secrets_iam":  {"secret_iam_risk"},
			"supply_chain": {"supply_chain_security"},
		},
		"auditor": {
			"audit_export":      {"audit_sensitive", "status_metadata"},
			"operations_status": {"catalog_metadata", "status_metadata"},
		},
		"sensitive_data_reader": {
			"sensitive.data.read": {"ask_reasoning", "audit_sensitive", "cloud_iac", "documentation_semantic", "secret_iam_risk", "source_content", "supply_chain_security"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog permission snapshot = %#v, want %#v", got, want)
	}
}

func catalogPermissionSnapshot(catalog capabilitycatalog.AuthorizationCatalog) map[string]map[string][]string {
	snapshot := make(map[string]map[string]map[string]struct{})
	for _, grant := range catalogAuthorizationGrants(catalog) {
		if snapshot[grant.roleID] == nil {
			snapshot[grant.roleID] = make(map[string]map[string]struct{})
		}
		if snapshot[grant.roleID][grant.feature] == nil {
			snapshot[grant.roleID][grant.feature] = make(map[string]struct{})
		}
		snapshot[grant.roleID][grant.feature][grant.dataClass] = struct{}{}
	}
	result := make(map[string]map[string][]string, len(snapshot))
	for role, features := range snapshot {
		result[role] = make(map[string][]string, len(features))
		for feature, dataClasses := range features {
			for dataClass := range dataClasses {
				result[role][feature] = append(result[role][feature], dataClass)
			}
			sort.Strings(result[role][feature])
		}
	}
	return result
}

func countCatalogExecs(execs []fakeExecCall, want string) int {
	count := 0
	for _, exec := range execs {
		if strings.Contains(exec.query, want) {
			count++
		}
	}
	return count
}
