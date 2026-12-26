// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "testing"

// TestSecurityAlertReconciliationAndAdvisoryLoadersEqualFactReadsPRLive is the
// PR-triggered scheduled-lane twin (#12364, #12346) of the #11198/#11199
// supports-reader equality proof. It runs the identical equality assertion body
// in the postgres-scheduled fanout group using ESHU_POSTGRES_DSN on an isolated
// schema so pull requests touching the reconciliation or supports-page loaders
// exercise the live PostgreSQL proof before merge.
func TestSecurityAlertReconciliationAndAdvisoryLoadersEqualFactReadsPRLive(t *testing.T) {
	db, ctx := openPreC2IsolatedSchemaLiveDB(t, "b2c_reader_equality_pr",
		workflowControlIntegrationDSNEnv+" is not set; skipping Postgres integration test")
	runSecurityAlertReconciliationAndAdvisoryLoadersEqualFactReadsLive(t, ctx, db)
}
