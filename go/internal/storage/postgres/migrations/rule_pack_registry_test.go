// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestRulePackRegistryMigrationContract pins migration 033 as pure idempotent
// DDL creating rule_pack_registry and its status/domain index without DML,
// triggers, or SECURITY DEFINER functions.
func TestRulePackRegistryMigrationContract(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "033_rule_pack_registry.sql")
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS rule_pack_registry",
		"name TEXT PRIMARY KEY",
		"domain TEXT NOT NULL,",
		"source TEXT NOT NULL CHECK (source IN ('embedded', 'external'))",
		"version TEXT NOT NULL",
		"pack_digest TEXT NOT NULL",
		"evidence_source TEXT NOT NULL",
		"worker_lane TEXT NOT NULL",
		"provenance_prefix TEXT NOT NULL DEFAULT ''",
		"granted_outputs JSONB NOT NULL DEFAULT '{}'::jsonb",
		"pack_metadata JSONB NOT NULL DEFAULT '{}'::jsonb",
		"status TEXT NOT NULL CHECK (status IN ('active', 'retired'))",
		"registered_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
		"updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
		"retired_at TIMESTAMPTZ",
		"CREATE UNIQUE INDEX IF NOT EXISTS rule_pack_registry_active_domain_uidx ON rule_pack_registry (domain) WHERE status = 'active'",
		"CREATE INDEX IF NOT EXISTS rule_pack_registry_status_domain_idx ON rule_pack_registry (status, domain)",
	} {
		if !containsSQLForTest(sql, want) {
			t.Errorf("033 migration missing %q", want)
		}
	}

	stripped := strings.ToLower(sqlLineCommentPattern.ReplaceAllString(sql, ""))
	for _, forbidden := range []string{
		"insert into",
		"update ",
		"delete from",
		"create trigger",
		"security definer",
	} {
		if strings.Contains(stripped, forbidden) {
			t.Errorf("033 migration must be pure DDL without %q", forbidden)
		}
	}

	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "033_rule_pack_registry.sql") && def.PublicOnly {
			t.Fatal("033_rule_pack_registry.sql must not be PublicOnly")
		}
	}
}
