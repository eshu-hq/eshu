// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// TestTerraformRemoteStateReadersIndexDDLMatchesMigration pins the bootstrap
// DDL to migration 496 (#12701): the same index name, key and partial
// predicate, differing only by CONCURRENTLY. A drift would leave a
// bootstrapped schema with an index the planner cannot match to the reader
// query that migration 496 serves.
func TestTerraformRemoteStateReadersIndexDDLMatchesMigration(t *testing.T) {
	t.Parallel()

	var migration string
	for _, def := range migrations.BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "496_fact_records_terraform_remote_state_readers_idx.sql") {
			migration = def.SQL
		}
	}
	if migration == "" {
		t.Fatal("migration 496 not found")
	}
	statement := func(sql string) string {
		var kept []string
		for _, line := range strings.Split(sql, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "--") {
				kept = append(kept, trimmed)
			}
		}
		return strings.Join(kept, " ")
	}
	want := strings.Replace(statement(migration), "CREATE INDEX CONCURRENTLY", "CREATE INDEX", 1)
	if got := statement(terraformRemoteStateReadersFactRecordReadIndexesSQL); got != want {
		t.Fatalf("bootstrap DDL drifted from migration 496:\n got: %s\nwant: %s", got, want)
	}
	if !strings.Contains(factRecordSchemaSQL, terraformRemoteStateReadersFactRecordReadIndexesSQL) {
		t.Fatal("factRecordSchemaSQL does not apply the terraform_remote_state reader index")
	}
}
