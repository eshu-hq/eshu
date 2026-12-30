// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"
)

type factKeyForeignKeyDrop struct {
	table     string
	migration string
	insertKey string
}

var factKeyForeignKeyDrops = []factKeyForeignKeyDrop{
	{
		table:     "relationship_reference_candidate_keys",
		migration: "relationship_reference_candidate_keys_drop_fact_fk",
		insertKey: `INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, domain_family)
VALUES ($1, $2, $3, 'repo-fk', '|fk|', fact_domain_family('content'))`,
	},
	{
		table:     "package_manifest_consumption_keys",
		migration: "package_manifest_consumption_keys_drop_fact_fk",
		insertKey: `INSERT INTO package_manifest_consumption_keys (fact_id, scope_id, generation_id, repository_id, ecosystem, package_name, domain_family)
VALUES ($1, $2, $3, 'repo-fk', 'npm', 'pkg-fk', fact_domain_family('content'))`,
	},
	{
		table:     "package_registry_identity_keys",
		migration: "package_registry_identity_keys_drop_fact_fk",
		insertKey: `INSERT INTO package_registry_identity_keys (fact_id, scope_id, generation_id, ecosystem, package_name, package_id, domain_family)
VALUES ($1, $2, $3, 'npm', 'pkg-fk', 'pid-fk', fact_domain_family('content'))`,
	},
}

func factKeyForeignKeyDropSQL(table string) string {
	return "DO $$\nDECLARE\n    foreign_key record;\nBEGIN\n" +
		"    FOR foreign_key IN\n" +
		"        SELECT constraint_row.conname\n" +
		"        FROM pg_constraint AS constraint_row\n" +
		"        WHERE constraint_row.contype = 'f'\n" +
		"          AND constraint_row.conrelid = to_regclass('" + table + "')\n" +
		"          AND constraint_row.confrelid = to_regclass('fact_records')\n" +
		"    LOOP\n" +
		"        LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE;\n" +
		"        LOCK TABLE " + table + " IN ACCESS EXCLUSIVE MODE NOWAIT;\n" +
		"        EXECUTE format('ALTER TABLE " + table + " DROP CONSTRAINT IF EXISTS %I', foreign_key.conname);\n" +
		"    END LOOP;\n" +
		"END $$;"
}

func restoreFactKeyForeignKey(t *testing.T, ctx context.Context, database *sql.DB, table string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN IF NOT EXISTS domain_family TEXT"); err != nil {
		t.Fatalf("add domain_family to %s: %v", table, err)
	}
	if _, err := database.ExecContext(ctx, "ALTER TABLE "+table+" ADD CONSTRAINT "+table+
		"_fact_id_fkey FOREIGN KEY (domain_family, fact_id) REFERENCES fact_records(domain_family, fact_id) ON DELETE CASCADE"); err != nil {
		t.Fatalf("restore %s foreign key: %v", table, err)
	}
}
