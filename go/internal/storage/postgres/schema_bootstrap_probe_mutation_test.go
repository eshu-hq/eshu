// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// The tests in this file unit-test the adoption probes and the baseline
// receipt writer over the scripted driver (see
// schema_bootstrap_scripted_test.go), killing the diff-scoped mutants in
// lines 118..230 of schema_bootstrap_public_only.go without a live
// Postgres.

// TestFullBaseline001SQLReturnsBaselineBody proves the adoption baseline
// resolves to the full 001 definition body, so pins computed against it
// track the shipped baseline.
func TestFullBaseline001SQLReturnsBaselineBody(t *testing.T) {
	t.Parallel()

	var want string
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			want = def.SQL
		}
	}
	if want == "" {
		t.Fatal("001 baseline not found in bootstrap definitions")
	}
	if fullBaseline001SQL != want {
		t.Fatal("fullBaseline001SQL is not the 001 baseline body")
	}
	if !strings.Contains(fullBaseline001SQL, "CREATE TABLE IF NOT EXISTS graph_node_owner (") {
		t.Fatal("fullBaseline001SQL does not contain the graph_node_owner table")
	}
}

// TestRecordBaselineReceiptRecordsAdoption proves a successful receipt write
// lands in the in-memory ledger, so later plan checks see it in the same
// run.
func TestRecordBaselineReceiptRecordsAdoption(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t)
	ledger := adoptionLedger(map[schemaMigrationKey]string{})

	if err := executor.recordBaselineReceipt(context.Background(), ledger,
		migrations.BaselinePath, "full", "test-pin"); err != nil {
		t.Fatalf("recordBaselineReceipt() error = %v, want nil", err)
	}
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; got != "test-pin" {
		t.Fatalf("ledger receipt = %q, want test-pin", got)
	}
}

// TestRecordBaselineReceiptErrorWrapsCause proves a failed receipt write
// carries the executor's failure.
func TestRecordBaselineReceiptErrorWrapsCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("receipt boom")
	executor, _, _ := scriptedExecutor(t,
		scriptedRule{match: "INSERT INTO ", execErr: sentinel},
	)
	ledger := adoptionLedger(map[schemaMigrationKey]string{})

	err := executor.recordBaselineReceipt(context.Background(), ledger,
		migrations.BaselinePath, "full", "test-pin")
	if err == nil {
		t.Fatal("recordBaselineReceipt() error = nil, want the write failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("recordBaselineReceipt() error = %v, want it to wrap %v", err, sentinel)
	}
}

// TestContentSubstringIndexesValidReportsVerdict proves the probe reports
// the database's verdict and fails closed carrying the probe's cause.
func TestContentSubstringIndexesValidReportsVerdict(t *testing.T) {
	t.Parallel()

	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, contentValidRule(true))
		valid, err := executor.contentSubstringIndexesValid(context.Background())
		if err != nil {
			t.Fatalf("contentSubstringIndexesValid() error = %v, want nil", err)
		}
		if !valid {
			t.Fatal("contentSubstringIndexesValid() = false, want true")
		}
	})

	t.Run("invalid", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, contentValidRule(false))
		valid, err := executor.contentSubstringIndexesValid(context.Background())
		if err != nil {
			t.Fatalf("contentSubstringIndexesValid() error = %v, want nil", err)
		}
		if valid {
			t.Fatal("contentSubstringIndexesValid() = true, want false")
		}
	})

	t.Run("probe-error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("valid probe boom")
		executor, _, _ := scriptedExecutor(t,
			scriptedRule{match: "eshu_content_substring_indexes_valid()", queryErr: sentinel},
		)
		valid, err := executor.contentSubstringIndexesValid(context.Background())
		if err == nil {
			t.Fatal("contentSubstringIndexesValid() error = nil, want the probe failure")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("contentSubstringIndexesValid() error = %v, want it to wrap %v", err, sentinel)
		}
		if valid {
			t.Fatal("contentSubstringIndexesValid() = true on probe failure, want false")
		}
	})
}

// TestFactRecordsCatalogProvenRequiresPartitionedPKAndNotNull proves the
// catalog proof demands all three predicates and fails closed carrying the
// probe's cause.
func TestFactRecordsCatalogProvenRequiresPartitionedPKAndNotNull(t *testing.T) {
	t.Parallel()

	t.Run("proven", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, catalogProofRule(true, true, true))
		partitioned, pk, notNull, err := executor.factRecordsCatalogProven(context.Background())
		if err != nil {
			t.Fatalf("factRecordsCatalogProven() error = %v, want nil", err)
		}
		if !partitioned || !pk || !notNull {
			t.Fatalf("factRecordsCatalogProven() = (%v, %v, %v), want all true",
				partitioned, pk, notNull)
		}
	})

	t.Run("reports-triple", func(t *testing.T) {
		t.Parallel()

		// The probe only reports the catalog shape; the refusal lives in
		// adoptOrPromoteBaselines, which the adoption suite pins
		// (TestAdoptRefusesUnprovenCatalog).
		executor, _, _ := scriptedExecutor(t, catalogProofRule(true, false, true))
		partitioned, pk, notNull, err := executor.factRecordsCatalogProven(context.Background())
		if err != nil {
			t.Fatalf("factRecordsCatalogProven() error = %v, want nil", err)
		}
		if !partitioned || pk || !notNull {
			t.Fatalf("factRecordsCatalogProven() = (%v, %v, %v), want (true, false, true)",
				partitioned, pk, notNull)
		}
	})

	t.Run("probe-error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("catalog probe boom")
		executor, _, _ := scriptedExecutor(t,
			scriptedRule{match: "c.relname = 'fact_records' AND c.relkind = 'p'", queryErr: sentinel},
		)
		partitioned, pk, notNull, err := executor.factRecordsCatalogProven(context.Background())
		if err == nil {
			t.Fatal("factRecordsCatalogProven() error = nil, want the probe failure")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("factRecordsCatalogProven() error = %v, want it to wrap %v", err, sentinel)
		}
		if partitioned || pk || notNull {
			t.Fatalf("factRecordsCatalogProven() = (%v, %v, %v) on probe failure, want all false",
				partitioned, pk, notNull)
		}
	})
}

// TestInvalidIndexNamesListsInvalid proves the invalid-index probe lists
// every invalid index and fails closed on query, scan, and iteration
// failures.
func TestInvalidIndexNamesListsInvalid(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, invalidNamesRule())
		names, err := executor.invalidIndexNames(context.Background())
		if err != nil {
			t.Fatalf("invalidIndexNames() error = %v, want nil", err)
		}
		if len(names) != 0 {
			t.Fatalf("invalidIndexNames() = %v, want empty", names)
		}
	})

	t.Run("lists", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, invalidNamesRule("bad_idx"))
		names, err := executor.invalidIndexNames(context.Background())
		if err != nil {
			t.Fatalf("invalidIndexNames() error = %v, want nil", err)
		}
		if len(names) != 1 || names[0] != "bad_idx" {
			t.Fatalf("invalidIndexNames() = %v, want [bad_idx]", names)
		}
	})

	t.Run("query-error", func(t *testing.T) {
		t.Parallel()

		// A mutant that skips the query error check dereferences the
		// nil rows in the deferred Close. Recover that panic into a
		// clean failure: a probe failure must surface as an error,
		// never as a crash, so the gate can judge the kill.
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("invalidIndexNames() panicked on probe failure: %v", r)
			}
		}()
		sentinel := errors.New("invalid probe boom")
		executor, _, _ := scriptedExecutor(t,
			scriptedRule{match: "NOT i.indisvalid ORDER BY 1", queryErr: sentinel},
		)
		if _, err := executor.invalidIndexNames(context.Background()); !errors.Is(err, sentinel) {
			t.Fatalf("invalidIndexNames() error = %v, want it to wrap %v", err, sentinel)
		}
	})

	t.Run("scan-error", func(t *testing.T) {
		t.Parallel()

		// A ragged row (two columns for one destination) makes
		// database/sql's Scan fail; the probe must fail closed carrying
		// the cause. The cause is a stdlib error no test can hold, so
		// the test pins that the scan failure stays unwrappable
		// (errors.Unwrap non-nil), which a %v downgrade would break.
		executor, _, _ := scriptedExecutor(t, scriptedRule{
			match:   "NOT i.indisvalid ORDER BY 1",
			columns: []string{"relname", "extra"},
			rows:    [][]driver.Value{{"bad_idx", "ragged"}},
		})
		_, err := executor.invalidIndexNames(context.Background())
		if err == nil {
			t.Fatal("invalidIndexNames() error = nil, want the scan failure")
		}
		if !strings.Contains(err.Error(), "scan invalid index") {
			t.Fatalf("invalidIndexNames() error = %v, want the scan failure", err)
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("invalidIndexNames() error = %v, want the scan cause preserved", err)
		}
	})

	t.Run("rows-error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("invalid iteration boom")
		executor, _, _ := scriptedExecutor(t, scriptedRule{
			match:   "NOT i.indisvalid ORDER BY 1",
			columns: []string{"relname"},
			rows:    [][]driver.Value{{"bad_idx"}},
			rowErr:  sentinel,
		})
		if _, err := executor.invalidIndexNames(context.Background()); !errors.Is(err, sentinel) {
			t.Fatalf("invalidIndexNames() error = %v, want it to wrap %v", err, sentinel)
		}
	})
}

// TestRetiredWebhookTriggerTablesPresentListsTables proves the retired-table
// probe lists every surviving retired table and fails closed on query,
// scan, and iteration failures.
func TestRetiredWebhookTriggerTablesPresentListsTables(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, retiredTablesRule())
		names, err := executor.retiredWebhookTriggerTablesPresent(context.Background())
		if err != nil {
			t.Fatalf("retiredWebhookTriggerTablesPresent() error = %v, want nil", err)
		}
		if len(names) != 0 {
			t.Fatalf("retiredWebhookTriggerTablesPresent() = %v, want empty", names)
		}
	})

	t.Run("lists", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, retiredTablesRule("aws_freshness_triggers"))
		names, err := executor.retiredWebhookTriggerTablesPresent(context.Background())
		if err != nil {
			t.Fatalf("retiredWebhookTriggerTablesPresent() error = %v, want nil", err)
		}
		if len(names) != 1 || names[0] != "aws_freshness_triggers" {
			t.Fatalf("retiredWebhookTriggerTablesPresent() = %v, want [aws_freshness_triggers]", names)
		}
	})

	t.Run("query-error", func(t *testing.T) {
		t.Parallel()

		// A mutant that skips the query error check dereferences the
		// nil rows in the deferred Close. Recover that panic into a
		// clean failure: a probe failure must surface as an error,
		// never as a crash, so the gate can judge the kill.
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("retiredWebhookTriggerTablesPresent() panicked on probe failure: %v", r)
			}
		}()
		sentinel := errors.New("retired probe boom")
		executor, _, _ := scriptedExecutor(t,
			scriptedRule{match: "IN ('aws_freshness_triggers'", queryErr: sentinel},
		)
		if _, err := executor.retiredWebhookTriggerTablesPresent(context.Background()); !errors.Is(err, sentinel) {
			t.Fatalf("retiredWebhookTriggerTablesPresent() error = %v, want it to wrap %v", err, sentinel)
		}
	})

	t.Run("scan-error", func(t *testing.T) {
		t.Parallel()

		// A ragged row (two columns for one destination) makes
		// database/sql's Scan fail; the probe must fail closed carrying
		// the cause. The cause is a stdlib error no test can hold, so
		// the test pins that the scan failure stays unwrappable
		// (errors.Unwrap non-nil), which a %v downgrade would break.
		executor, _, _ := scriptedExecutor(t, scriptedRule{
			match:   "IN ('aws_freshness_triggers'",
			columns: []string{"relname", "extra"},
			rows:    [][]driver.Value{{"aws_freshness_triggers", "ragged"}},
		})
		_, err := executor.retiredWebhookTriggerTablesPresent(context.Background())
		if err == nil {
			t.Fatal("retiredWebhookTriggerTablesPresent() error = nil, want the scan failure")
		}
		if !strings.Contains(err.Error(), "scan retired webhook") {
			t.Fatalf("retiredWebhookTriggerTablesPresent() error = %v, want the scan failure", err)
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("retiredWebhookTriggerTablesPresent() error = %v, want the scan cause preserved", err)
		}
	})

	t.Run("rows-error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("retired iteration boom")
		executor, _, _ := scriptedExecutor(t, scriptedRule{
			match:   "IN ('aws_freshness_triggers'",
			columns: []string{"relname"},
			rows:    [][]driver.Value{{"aws_freshness_triggers"}},
			rowErr:  sentinel,
		})
		if _, err := executor.retiredWebhookTriggerTablesPresent(context.Background()); !errors.Is(err, sentinel) {
			t.Fatalf("retiredWebhookTriggerTablesPresent() error = %v, want it to wrap %v", err, sentinel)
		}
	})
}

// TestRolePolicyStateExistsProbesAuthority proves the role-policy probe
// reports presence and fails closed carrying the probe's cause.
func TestRolePolicyStateExistsProbesAuthority(t *testing.T) {
	t.Parallel()

	t.Run("present", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, rolePolicyRule(true))
		exists, err := executor.rolePolicyStateExists(context.Background())
		if err != nil {
			t.Fatalf("rolePolicyStateExists() error = %v, want nil", err)
		}
		if !exists {
			t.Fatal("rolePolicyStateExists() = false, want true")
		}
	})

	t.Run("absent", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t, rolePolicyRule(false))
		exists, err := executor.rolePolicyStateExists(context.Background())
		if err != nil {
			t.Fatalf("rolePolicyStateExists() error = %v, want nil", err)
		}
		if exists {
			t.Fatal("rolePolicyStateExists() = true, want false")
		}
	})

	t.Run("probe-error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("role probe boom")
		executor, _, _ := scriptedExecutor(t,
			scriptedRule{match: "role_policy_state", queryErr: sentinel},
		)
		exists, err := executor.rolePolicyStateExists(context.Background())
		if err == nil {
			t.Fatal("rolePolicyStateExists() error = nil, want the probe failure")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("rolePolicyStateExists() error = %v, want it to wrap %v", err, sentinel)
		}
		if exists {
			t.Fatal("rolePolicyStateExists() = true on probe failure, want false")
		}
	})
}
