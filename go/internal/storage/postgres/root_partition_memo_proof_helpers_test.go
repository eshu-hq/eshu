// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

const deferredPartitionMemoProofSchemaSQL = testfixtures.DeferredPartitionMemoProofSchemaSQL

var reopenWaitingWakeProofTablesSQL = reducerWaitingItemsSchemaSQLForTest()

func reducerWaitingItemsSchemaSQLForTest() string {
	for _, def := range BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		var out strings.Builder
		for _, head := range []string{
			"CREATE TABLE IF NOT EXISTS reducer_waiting_items (",
			"CREATE INDEX IF NOT EXISTS reducer_waiting_items_wake_idx",
			"CREATE INDEX IF NOT EXISTS reducer_waiting_items_reason_idx",
		} {
			start := strings.Index(def.SQL, head)
			if start < 0 {
				panic("001 baseline is missing reducer_waiting_items DDL: " + head)
			}
			if strings.HasPrefix(head, "CREATE TABLE") {
				end := strings.Index(def.SQL[start:], "\n);\n")
				if end < 0 {
					panic("001 baseline has unterminated reducer_waiting_items table")
				}
				out.WriteString(def.SQL[start : start+end+len("\n);\n")])
			} else {
				end := strings.Index(def.SQL[start:], ";\n")
				if end < 0 {
					panic("001 baseline has unterminated index: " + head)
				}
				out.WriteString(def.SQL[start : start+end+len(";\n")])
			}
		}
		return out.String()
	}
	panic("001 baseline missing")
}

func openDeferredPartitionMemoProofDB(t *testing.T, dsn string) *sql.DB {
	return testfixtures.OpenDeferredPartitionMemoProofDB(t, dsn)
}

func provisionDeferredPartitionMemoSchema(t *testing.T, db *sql.DB) string {
	t.Helper()
	schemaName := testfixtures.ProvisionDeferredPartitionMemoSchema(t, db)
	if _, err := db.ExecContext(context.Background(), reopenWaitingWakeProofTablesSQL+`
CREATE TABLE fact_work_items (
    work_item_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    stage TEXT NOT NULL,
    domain TEXT NOT NULL,
    status TEXT NOT NULL,
    lease_owner TEXT,
    claim_until TIMESTAMPTZ,
    visible_at TIMESTAMPTZ,
    next_attempt_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL,
    reopened_at TIMESTAMPTZ,
    last_requeue_reason TEXT
);`); err != nil {
		t.Fatalf("create deferred partition memo proof wake tables: %v", err)
	}
	return schemaName
}
