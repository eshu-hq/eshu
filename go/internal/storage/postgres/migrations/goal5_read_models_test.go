// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
	"strings"
	"testing"
)

const (
	goal5WorkItemsVaultMigration = "goal5_work_items_and_vault_inventory_current"
	goal5GCPIAMBindingsMigration = "goal5_gcp_iam_bindings_current"
)

// goal5ReadModelsSQL returns the named migration's SQL with comments removed
// and whitespace collapsed, or fails the test when the migration is absent.
func goal5ReadModelsSQL(t *testing.T, name string) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name != name {
			continue
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		return strings.ReplaceAll(code, " )", ")")
	}
	t.Fatalf("BootstrapDefinitions() has no %s migration", name)
	return ""
}

// TestGoal5ReadModelsMigrationShape pins migration 501 (#12262): both
// current-state tables, their scope cascade and fencing columns, and every
// read index the issue's filters name.
func TestGoal5ReadModelsMigrationShape(t *testing.T) {
	t.Parallel()

	code := goal5ReadModelsSQL(t, goal5WorkItemsVaultMigration)
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS work_items_current (",
		"CREATE TABLE IF NOT EXISTS vault_inventory_current (",
		"PRIMARY KEY (scope_id, provider, provider_work_item_id)",
		"PRIMARY KEY (scope_id, entity_kind, entity_key)",
		"ON work_items_current (work_item_key, scope_id);",
		"ON work_items_current (project_key, updated_at DESC, work_item_key) WHERE project_key <> '';",
		"ON work_items_current (project_key, status, updated_at DESC) WHERE project_key <> '';",
		"ON work_items_current (issue_type, status, updated_at DESC) WHERE issue_type <> '';",
		"ON work_items_current (priority, status, updated_at DESC) WHERE priority <> '';",
		"ON work_items_current (epic_key) WHERE epic_key <> '';",
		"ON work_items_current (sprint_name, sprint_state) WHERE sprint_name <> '';",
		"ON work_items_current USING GIN (labels);",
		"ON work_items_current USING GIN (linked_repository_ids);",
		"ON work_items_current USING GIN (to_tsvector('english'::regconfig, summary || ' ' || work_item_key));",
		"ON vault_inventory_current (vault_cluster_id, namespace, entity_kind);",
		"ON vault_inventory_current (mount_path, entity_kind) WHERE mount_path <> '';",
		"ON vault_inventory_current (role_name) WHERE role_name <> '';",
		"ON vault_inventory_current (policy_name) WHERE policy_name <> '';",
		"ON vault_inventory_current (kv_path) WHERE kv_path <> '';",
		"ON vault_inventory_current USING GIN (capabilities);",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration 501 missing %q", want)
		}
	}
	if got := strings.Count(code, "REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE"); got != 2 {
		t.Errorf("scope cascade references = %d, want 2", got)
	}
	if got := strings.Count(code, "fencing_token BIGINT NOT NULL DEFAULT 0"); got != 2 {
		t.Errorf("fencing_token columns = %d, want 2", got)
	}
}

// TestGoal5VaultInventoryHasNoSecretColumns pins the #12262 security
// invariant: vault_inventory_current never gains a column whose name
// suggests a secret value, token, lease, or credential. fencing_token is the
// write fence, not a Vault token.
func TestGoal5VaultInventoryHasNoSecretColumns(t *testing.T) {
	t.Parallel()

	code := goal5ReadModelsSQL(t, goal5WorkItemsVaultMigration)
	start := strings.Index(code, "CREATE TABLE IF NOT EXISTS vault_inventory_current (")
	if start < 0 {
		t.Fatal("vault_inventory_current table not found")
	}
	body, _, found := strings.Cut(code[start:], "PRIMARY KEY")
	if !found {
		t.Fatal("vault_inventory_current primary key not found")
	}
	column := regexp.MustCompile(`(?:\(|, )([a-z_]+) (?:TEXT|BIGINT|INTEGER|JSONB|TIMESTAMPTZ)`)
	matches := column.FindAllStringSubmatch(body, -1)
	if len(matches) < 20 {
		t.Fatalf("parsed %d vault_inventory_current columns, want the full column list", len(matches))
	}
	for _, m := range matches {
		name := m[1]
		if name == "fencing_token" {
			continue
		}
		for _, forbidden := range []string{"secret", "token", "lease", "credential", "password", "value"} {
			if strings.Contains(name, forbidden) {
				t.Errorf("vault_inventory_current column %q contains forbidden fragment %q", name, forbidden)
			}
		}
	}
}

// TestGoal5GCPIAMBindingsMigrationShape pins migration 502 (#12262): the
// gcp_iam_bindings_current table, its scope cascade, fencing column, and
// primary key. No secondary index: no reader query exists yet to justify one.
func TestGoal5GCPIAMBindingsMigrationShape(t *testing.T) {
	t.Parallel()

	code := goal5ReadModelsSQL(t, goal5GCPIAMBindingsMigration)
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS gcp_iam_bindings_current (",
		"scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE",
		"binding_key TEXT NOT NULL",
		"fencing_token BIGINT NOT NULL DEFAULT 0",
		"condition_present BOOLEAN NULL",
		"members JSONB NOT NULL DEFAULT '[]'::jsonb",
		"member_principals TEXT[] NOT NULL DEFAULT '{}'::text[]",
		"observed_at TIMESTAMPTZ NOT NULL",
		"updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
		"PRIMARY KEY (scope_id, binding_key)",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration 502 missing %q", want)
		}
	}
	if strings.Contains(code, "CREATE INDEX") {
		t.Error("migration 502 adds a secondary index without a reader query to justify it")
	}
	for _, forbidden := range []string{"cloud_resource_uid", "member_count", "raw_member", "email"} {
		if strings.Contains(code, forbidden) {
			t.Errorf("migration 502 carries forbidden column fragment %q", forbidden)
		}
	}
}
