// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestDeferredMaintenanceReopenOwedSchemaMatchesMigration pins the Go DDL of
// the #11728 owed set to migration 369 byte for byte (after the header
// comments), so the schema Job and any Go reader agree on the table.
func TestDeferredMaintenanceReopenOwedSchemaMatchesMigration(t *testing.T) {
	t.Parallel()

	migration := MigrationSQL("deferred_maintenance_reopen_owed")
	if migration == "" {
		t.Fatal("migration deferred_maintenance_reopen_owed not found")
	}
	if !strings.HasSuffix(migration, DeferredMaintenanceReopenOwedSchemaSQL()) {
		t.Fatalf("migration 369 body does not end with DeferredMaintenanceReopenOwedSchemaSQL():\n%s", migration)
	}
}
