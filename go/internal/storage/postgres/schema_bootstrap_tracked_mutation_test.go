// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// The tests in this file drive applyTrackedDefinitions and
// applyTrackedMigration over the scripted driver (see
// schema_bootstrap_scripted_test.go), killing the diff-scoped mutants in
// the tracked-apply path without a live Postgres.

const trackedLedgerTable = `"public".eshu_schema_migrations`

// trackedBounds runs statements with a lock_timeout so the set_config and
// invalid-index-cleanup legs execute, all against the scripted driver.
func trackedBounds() schemaStatementBounds {
	return schemaStatementBounds{lockTimeout: time.Second, lockRetryBudget: time.Minute}
}

func trackedLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// TestApplyTrackedMigrationSuccessRecordsReceipt proves the plain
// apply-and-record path executes the definition DDL and writes its ledger
// receipt on success.
func TestApplyTrackedMigrationSuccessRecordsReceipt(t *testing.T) {
	t.Parallel()

	executor, _, db := scriptedExecutor(t,
		append(ledgerLoadRules("public", trackedLedgerTable, nil), invalidIndexProbeRule())...,
	)
	defs := []Definition{{Name: "simple", Path: "simple.sql", SQL: "SELECT tracked_success_marker;", Variant: ""}}

	if err := executor.applyTrackedDefinitions(context.Background(), defs, trackedBounds(), trackedLogger()); err != nil {
		t.Fatalf("applyTrackedDefinitions() error = %v, want nil", err)
	}
	if !execLogContains(db, "tracked_success_marker") {
		t.Fatal("tracked definition DDL was not executed")
	}
	if !execLogContains(db, "INSERT INTO "+trackedLedgerTable) {
		t.Fatal("tracked definition receipt was not recorded")
	}
}

// TestApplyTrackedMigrationAdoptionErrorAbortsRun proves a refused baseline
// adoption (here a 557 receipt that does not match the pin) fails the whole
// run before any DDL executes.
func TestApplyTrackedMigrationAdoptionErrorAbortsRun(t *testing.T) {
	t.Parallel()

	executor, _, db := scriptedExecutor(t,
		ledgerLoadRules("public", trackedLedgerTable, ledgerReceiptValues(map[schemaMigrationKey]string{
			{path: legacy557Path, variant: "full"}: "bogus-checksum",
		}))...,
	)
	defs := []Definition{{Name: "baseline", Path: migrations.BaselinePath, SQL: "SELECT tracked_adoption_marker;"}}

	err := executor.applyTrackedDefinitions(context.Background(), defs, trackedBounds(), trackedLogger())
	if err == nil {
		t.Fatal("applyTrackedDefinitions() error = nil, want the 557 pin refusal")
	}
	if !strings.Contains(err.Error(), "557") {
		t.Fatalf("applyTrackedDefinitions() error = %v, want the 557 pin refusal", err)
	}
	if execLogContains(db, "tracked_adoption_marker") {
		t.Fatal("refused adoption still executed definition DDL")
	}
}

// TestApplyTrackedMigrationFailureWrapsCause proves a failed definition
// execution wraps the executor's error with the definition name, so the
// operator sees what failed and why.
func TestApplyTrackedMigrationFailureWrapsCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("tracked DDL boom")
	executor, _, _ := scriptedExecutor(t,
		scriptedRule{match: "tracked_boom_marker", execErr: sentinel},
	)
	def := Definition{Name: "boomer", Path: "boom.sql", SQL: "SELECT tracked_boom_marker;"}
	plan := schemaMigrationPlan{definition: def, checksum: "checksum", variant: "full", apply: true}
	ledger := schemaMigrationLedger{schema: "public", table: trackedLedgerTable, applied: map[schemaMigrationKey]string{}}

	err := executor.applyTrackedMigration(context.Background(), plan, ledger,
		schemaStatementBounds{}, coordination.NewLockRetryAllowance(time.Minute), trackedLogger(), 0, 1)
	if err == nil {
		t.Fatal("applyTrackedMigration() error = nil, want the DDL failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("applyTrackedMigration() error = %v, want it to wrap %v", err, sentinel)
	}
	if !strings.Contains(err.Error(), "boomer") {
		t.Fatalf("applyTrackedMigration() error = %v, want it to name the definition", err)
	}
}

// trackedBaselineDef builds a 001-path definition carrying a distinctive
// marker token, so tests assert on exactly the statement the plan ran. The
// variant marker carries a test full checksum because the tracked migrator
// rejects variant definitions without one.
func trackedBaselineDef(variant, marker, extraSQL string) Definition {
	return Definition{
		Name:         "baseline",
		Path:         migrations.BaselinePath,
		SQL:          "SELECT " + marker + "; " + extraSQL,
		Variant:      variant,
		FullChecksum: "test-full-checksum",
	}
}

// TestApplyTrackedDefinitionsSkipsRecordedBaselineWithoutDDL proves the C6
// deferred-baseline rule: a full-requested 001 whose deferred receipt
// already exists (and whose indexes are valid, so no recovery applies)
// executes no DDL and records nothing new.
func TestApplyTrackedDefinitionsSkipsRecordedBaselineWithoutDDL(t *testing.T) {
	t.Parallel()

	def := trackedBaselineDef("full", "tracked_recorded_marker", "")
	// The C6 rule compares the recorded deferred receipt against the
	// shipped deferred baseline pin, not against this definition's own
	// checksum, so the fixture receipt carries the real deferred pin.
	pin := migrationChecksum(migrations.DeferredBaselineSQL())
	executor, _, db := scriptedExecutor(t,
		append(ledgerLoadRules("public", trackedLedgerTable, ledgerReceiptValues(map[schemaMigrationKey]string{
			{path: migrations.BaselinePath, variant: "deferred"}: pin,
		})), invalidIndexProbeRule(), contentValidRule(false))...,
	)

	if err := executor.applyTrackedDefinitions(context.Background(), []Definition{def}, trackedBounds(), trackedLogger()); err != nil {
		t.Fatalf("applyTrackedDefinitions() error = %v, want nil", err)
	}
	if execLogContains(db, "tracked_recorded_marker") {
		t.Fatal("recorded baseline definition was re-executed; the C6 rule must skip its DDL")
	}
}

// TestApplyTrackedDefinitionsDeferredMismatchFailsClosed proves a deferred
// receipt that matches neither the computed checksum fails the run instead
// of silently skipping or applying.
func TestApplyTrackedDefinitionsDeferredMismatchFailsClosed(t *testing.T) {
	t.Parallel()

	def := trackedBaselineDef("full", "tracked_mismatch_marker", "")
	executor, _, _ := scriptedExecutor(t,
		append(ledgerLoadRules("public", trackedLedgerTable, ledgerReceiptValues(map[schemaMigrationKey]string{
			{path: migrations.BaselinePath, variant: "deferred"}: "bogus-checksum",
		})), invalidIndexProbeRule(), contentValidRule(false))...,
	)

	err := executor.applyTrackedDefinitions(context.Background(), []Definition{def}, trackedBounds(), trackedLogger())
	if err == nil {
		t.Fatal("applyTrackedDefinitions() error = nil, want the deferred checksum refusal")
	}
	if !strings.Contains(err.Error(), "checksum changed") {
		t.Fatalf("applyTrackedDefinitions() error = %v, want the deferred checksum refusal", err)
	}
}

// TestApplyTrackedDefinitionsDeferredReceiptSkipsReapply proves a
// deferred-variant 001 request whose deferred receipt already matches takes
// the recorded plan and executes nothing: the C6 deferred-receipt rule only
// gates full-variant requests, and a matching recorded plan never rebuilds.
func TestApplyTrackedDefinitionsDeferredReceiptSkipsReapply(t *testing.T) {
	t.Parallel()

	def := trackedBaselineDef("deferred", "tracked_deferred_marker", "")
	pin := migrationChecksum(def.SQL)
	executor, _, db := scriptedExecutor(t,
		append(ledgerLoadRules("public", trackedLedgerTable, ledgerReceiptValues(map[schemaMigrationKey]string{
			{path: migrations.BaselinePath, variant: "deferred"}: pin,
		})), invalidIndexProbeRule(), contentValidRule(false))...,
	)

	if err := executor.applyTrackedDefinitions(context.Background(), []Definition{def}, trackedBounds(), trackedLogger()); err != nil {
		t.Fatalf("applyTrackedDefinitions() error = %v, want nil", err)
	}
	if execLogContains(db, "tracked_deferred_marker") {
		t.Fatal("recorded deferred definition was re-executed; the recorded plan must skip its DDL")
	}
	if execLogContains(db, "DELETE FROM "+trackedLedgerTable) {
		t.Fatal("recorded plan ran the recovery-delete path without an invalid index")
	}
}

// TestApplyTrackedDefinitionsCustomVariantIgnoresDeferredReceipt proves the
// C6 deferred-receipt rule only gates full-variant requests: a
// non-full-variant 001 request applies its DDL even when a deferred receipt
// exists, because only a full bootstrap can later promote it.
func TestApplyTrackedDefinitionsCustomVariantIgnoresDeferredReceipt(t *testing.T) {
	t.Parallel()

	def := trackedBaselineDef("custom", "tracked_custom_marker", "")
	executor, _, db := scriptedExecutor(t,
		append(ledgerLoadRules("public", trackedLedgerTable, ledgerReceiptValues(map[schemaMigrationKey]string{
			{path: migrations.BaselinePath, variant: "deferred"}: migrationChecksum(migrations.DeferredBaselineSQL()),
		})), invalidIndexProbeRule(), contentValidRule(false))...,
	)

	if err := executor.applyTrackedDefinitions(context.Background(), []Definition{def}, trackedBounds(), trackedLogger()); err != nil {
		t.Fatalf("applyTrackedDefinitions() error = %v, want nil", err)
	}
	if !execLogContains(db, "tracked_custom_marker") {
		t.Fatal("custom-variant baseline DDL was not executed")
	}
	if !execLogContains(db, "INSERT INTO "+trackedLedgerTable) {
		t.Fatal("custom-variant baseline receipt was not recorded")
	}
}
