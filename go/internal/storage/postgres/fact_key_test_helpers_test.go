// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// bridgeRetentionFamilyDSN maps the live-postgres-readiness runner's family
// DSN onto the shared helper's generic variable, as the retention live tests
// do. Twin of bridgeRetentionFamilyDSN in retention/generation/samesha_live_test.go.
func bridgeRetentionFamilyDSN(t *testing.T) {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
}

// factKeyTables are the key sidecars the retention deletes must empty.
// Twin of the list in retention/generation/fact_keys_live_test.go, which
// package postgres cannot import: the two copies must stay identical.
var factKeyTables = []string{
	factkeys.RelationshipReferenceTable,
	factkeys.ManifestConsumptionTable,
	factkeys.RegistryIdentityTable,
	factkeys.SecurityAlertReconciliationTable,
}

// requireFactKeyForeignKeysDropped fails unless the migrated schema has no
// foreign key referencing fact_records. Twin of the helper in
// retention/generation/fact_keys_live_test.go: the two copies must stay
// identical.
func requireFactKeyForeignKeysDropped(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	if got := testfixtures.FactRecordsForeignKeys(t, ctx, database); len(got) != 0 {
		t.Fatalf("migrated schema still has foreign keys referencing fact_records: %v", got)
	}
}

// assertNoOrphanFactKeys fails on any orphan key row. Twin of the helper in
// retention/generation/fact_keys_live_test.go: the two copies must stay
// identical.
func assertNoOrphanFactKeys(t *testing.T, ctx context.Context, database *sql.DB, when string) {
	t.Helper()
	for table, count := range orphanFactKeys(t, ctx, database) {
		if count != 0 {
			t.Errorf("%s: %s has %d orphan key rows, want 0", when, table, count)
		}
	}
}

// orphanFactKeys runs the shipped operator census (factkeys.OrphanCensusSQL)
// and sums its orphan rows by table. Twin of the helper in
// retention/generation/fact_keys_live_test.go: the two copies must stay
// identical.
func orphanFactKeys(t *testing.T, ctx context.Context, database *sql.DB) map[string]int64 {
	t.Helper()
	orphans := make(map[string]int64, len(factKeyTables))
	for _, row := range testfixtures.FactKeyOrphanCensus(t, ctx, database) {
		orphans[row.Table] += row.Orphans
	}
	return orphans
}

// factKeyRowsFor counts one sidecar's rows for a scope generation. Twin of
// the helper in retention/generation/fact_keys_live_test.go: the two copies
// must stay identical.
func factKeyRowsFor(t *testing.T, ctx context.Context, database *sql.DB, table, scopeID, generationID string) int64 {
	t.Helper()
	var count int64
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE scope_id = $1 AND generation_id = $2`,
		scopeID, generationID).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}
