// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"testing"
)

const (
	factRecordsAutovacuumName = "fact_records_autovacuum_reloptions"
	factRecordsAutovacuumPath = "go/internal/storage/postgres/migrations/279_fact_records_autovacuum_reloptions.sql"
	// factRecordsAutovacuumStatement is the single statement #9975 ruled for
	// this table: two storage parameters, no cost knobs, no toast.* values,
	// no analyze knobs.
	factRecordsAutovacuumStatement = "ALTER TABLE fact_records SET (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);"
)

// factRecordsAutovacuumDefinition returns the shipped definition, failing the
// test when the migration is missing.
func factRecordsAutovacuumDefinition(t *testing.T) Definition {
	t.Helper()
	return Definition{Name: factRecordsAutovacuumName, SQL: baselineSQLForTest()}
}
