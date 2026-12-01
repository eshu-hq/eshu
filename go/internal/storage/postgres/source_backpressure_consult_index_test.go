// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestFactWorkItemsReducerClaimableSourceIndexMigration pins migration 378
// (#11512): a single isolated CREATE INDEX CONCURRENTLY IF NOT EXISTS
// statement targeting stage='reducer' AND status IN ('pending','retrying') so
// bootstrap runs it in autocommit without blocking queue writers (#7004).
func TestFactWorkItemsReducerClaimableSourceIndexMigration(t *testing.T) {
	t.Parallel()

	const name = "fact_work_items_reducer_claimable_source_idx"
	migration := MigrationSQL(name)
	normalized := strings.Join(strings.Fields(migration), " ")
	for _, fragment := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + name,
		"ON fact_work_items ( COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown'), visible_at, work_item_id )",
		"WHERE stage = 'reducer' AND status IN ('pending', 'retrying')",
	} {
		if !strings.Contains(normalized, strings.Join(strings.Fields(fragment), " ")) {
			t.Fatalf("migration %q missing %q", name, fragment)
		}
	}
	_, statement, found := strings.Cut(migration, "CREATE INDEX")
	if !found {
		t.Fatalf("migration %q has no CREATE INDEX statement", name)
	}
	if terminators := strings.Count(statement, ";"); terminators != 1 {
		t.Fatalf("concurrent index migration %q has %d SQL statements, want 1", name, terminators)
	}
	if !coordination.IsSoleConcurrentIndexStatement(migration) {
		t.Fatalf("migration %q is not one isolated concurrent-index statement", name)
	}
}
