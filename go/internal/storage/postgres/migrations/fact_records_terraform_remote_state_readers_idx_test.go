// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestTerraformRemoteStateReadersIndexMigrationShape pins migration 496
// (#12701) as one isolated concurrent-index statement whose partial predicate
// admits only live git file facts holding a terraform_remote_state data
// source. The tfstate reader query and the Go bootstrap DDL carry the same
// predicate; their packages pin that side.
func TestTerraformRemoteStateReadersIndexMigrationShape(t *testing.T) {
	t.Parallel()

	var migration string
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "496_fact_records_terraform_remote_state_readers_idx.sql") {
			migration = def.SQL
			break
		}
	}
	if migration == "" {
		t.Fatal("migration 496 not found in BootstrapDefinitions()")
	}
	if !coordination.IsSoleConcurrentIndexStatement(migration) {
		t.Fatalf("migration 496 is not one concurrent index statement:\n%s", migration)
	}
	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(migration, ""))
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration 496 must hold exactly one statement, got %d semicolons:\n%s", strings.Count(code, ";"), code)
	}
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_remote_state_readers_idx",
		"ON fact_records (scope_id, generation_id)",
		"fact_kind = 'file'",
		"source_system = 'git'",
		`(payload->'parsed_file_data'->'terraform_data_sources') @> '[{"data_type": "terraform_remote_state"}]'`,
		"is_tombstone = FALSE",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("migration 496 missing %q:\n%s", want, code)
		}
	}
}
