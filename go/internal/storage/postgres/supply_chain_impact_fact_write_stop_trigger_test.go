// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"
)

// The reject trigger (#10880 PR-C2 k, migration 358) is the database half of the
// finding-fact write stop; the C0 classifier is the reducer half. They are coupled
// by two literals the classifier reads off the real *pgconn.PgError: the SQLSTATE
// and the CONSTRAINT diagnostic. The repo's older triggers (088, 092, 250) raise
// with ERRCODE alone, which leaves the constraint name empty, so a trigger written
// in that style would make the classifier silently never fire. These tests read the
// migration text and pin the pair. The live half (a real INSERT fails with this
// error and classifies) is owed to the lab: ...fact_write_stop_live_test.go.

const (
	factWriteStopMigration = "358_supply_chain_impact_finding_fact_write_stop.sql"
	factWriteStopTrigger   = "fact_records_reject_supply_chain_impact_finding"
	factWriteStopFunction  = "reject_supply_chain_impact_finding_fact_record_write"
)

// raiseStatement captures a RAISE EXCEPTION ... ; statement of a function body.

// triggerDefinition captures the CREATE TRIGGER statement up to its EXECUTE clause.

// factWriteStopTriggerProblems returns every way migrationSQL departs from the
// trigger contract, or nil. It checks executable text only: comment lines are
// removed first, so a description of a forbidden form cannot satisfy or trip it.

// TestFactWriteStopTriggerConstraintMatchesTheClassifier pins the coupling from
// the other side: the literals the classifier compares are the ones the check
// above requires of the migration, so editing the classifier's constant without
// the migration (or the reverse) fails here.
func TestFactWriteStopTriggerConstraintMatchesTheClassifier(t *testing.T) {
	t.Parallel()

	if supplyChainImpactFactWriteRejectConstraint != factWriteStopTrigger {
		t.Fatalf("classifier constraint %q differs from the trigger name %q the migration creates", supplyChainImpactFactWriteRejectConstraint, factWriteStopTrigger)
	}
	if supplyChainImpactFactWriteRejectSQLState != "55000" {
		t.Fatalf("classifier SQLSTATE = %q, want 55000", supplyChainImpactFactWriteRejectSQLState)
	}
}
