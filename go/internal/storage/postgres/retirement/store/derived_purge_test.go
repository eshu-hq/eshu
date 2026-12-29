// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const (
	derivedTestRepoID       = "repository:r_0000000a"
	derivedTestScopeID      = "go-reachability://repository:r_0000000a"
	derivedTestGenerationID = "derived-gen-1"
)

// TestPurgeLedgerNamesDerivedScopeAndFacts proves the ledger accounts for the
// derived scope, so the dry-run preview and the ledger compare row for row. The
// fact count is a pre-count: the scope delete cascades facts and reports nothing.
func TestPurgeLedgerNamesDerivedScopeAndFacts(t *testing.T) {
	t.Parallel()

	database, tx := stagePurgeWithDerivedScope(7)
	result, err := NewRetirementPurger(database, database).PurgeRetired(
		context.Background(), PurgeRequest{RepoIDs: []string{derivedTestRepoID}})
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(result.Completed) != 1 {
		t.Fatalf("result = %+v, want one completion", result)
	}
	ledger := purgeLedger(t, tx)
	if ledger["derived_ingestion_scopes"] != 1 || ledger["derived_fact_records"] != 7 {
		t.Fatalf("ledger = %v, want derived_ingestion_scopes 1 and derived_fact_records 7", ledger)
	}
}

// TestPurgeStatementSelectsDerivedScopeByExactID proves the lock names the
// derived scope by equality on the id built from the repository, never through
// the shared fairness key and never through a prefix match: repository:r_1 must
// not reach go-reachability://repository:r_10.

// TestPurgeStatementSelectsDerivedScopeByExactID proves the lock names the
// derived scope by equality on the id built from the repository, never through
// the shared fairness key and never through a prefix match: repository:r_1 must
// not reach go-reachability://repository:r_10.
func TestPurgeStatementSelectsDerivedScopeByExactID(t *testing.T) {
	t.Parallel()

	for name, statement := range map[string]string{
		"purge lock":  purgeLockScopesQuery,
		"capture":     retirementCaptureScopesSQL,
		"fence lock":  fenceLockScopesQuery,
		"fence scope": fenceResolveScopesQuery,
		"fence null":  fenceNullActivePointerQuery,
	} {
		if !strings.Contains(statement, "go-reachability://") {
			t.Errorf("%s does not select the derived scope:\n%s", name, statement)
		}
		upper := strings.ToUpper(statement)
		if strings.Contains(upper, " LIKE ") || strings.Contains(upper, "STARTS_WITH") {
			t.Errorf("%s selects by prefix, which reaches a longer repository id:\n%s", name, statement)
		}
	}
}

// TestDerivedParentRepoIDIsExact pins the one mapping from a scope id to its
// repository, including the look-alikes that must not reach a tombstone.

// TestDerivedScopesOfTakesOnlyTheExactScope proves a longer repository id in the
// locked set is not counted as this repository's derived scope.
func TestDerivedScopesOfTakesOnlyTheExactScope(t *testing.T) {
	t.Parallel()

	got := derivedScopesOf(derivedTestRepoID, []string{"git-scope", derivedTestScopeID, derivedTestScopeID + "0"})
	if len(got) != 1 || got[0] != derivedTestScopeID {
		t.Fatalf("derivedScopesOf = %v, want only %s", got, derivedTestScopeID)
	}
	if got := derivedScopesOf(derivedTestRepoID, []string{"git-scope"}); len(got) != 0 {
		t.Fatalf("derivedScopesOf = %v, want none", got)
	}
}

// TestDerivedPrefixMatchesScannerComponent pins the storage literal to the
// constant the scope ids are built from, once that constant lands (#10027). Until
// then the file is absent and the fixtures above pin the wire form. Replace this
// source read with a direct call to scannercomponent.GoReachabilityScopeID when
// #10027 is on the base.

// TestPurgeWithoutDerivedScopeSendsNoExtraStatement pins that a repository with no
// derived scope purges with the statements and ledger it always had.
func TestPurgeWithoutDerivedScopeSendsNoExtraStatement(t *testing.T) {
	t.Parallel()

	database, tx := stagePurgeScriptedDB()
	if _, err := NewRetirementPurger(database, database).PurgeRetired(context.Background(), purgeTestRequest()); err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	for _, call := range tx.Queries {
		if call.Query == purgeDerivedFactCountQuery {
			t.Fatal("a purge with no derived scope ran the derived fact count")
		}
	}
	ledger := purgeLedger(t, tx)
	if _, named := ledger["derived_ingestion_scopes"]; named {
		t.Fatalf("ledger = %v, want no derived entry", ledger)
	}
}

// derivedTestCounter sums one counter from the reader, by outcome attribute.

// TestPurgeCountsDerivedScopesOnlyWhenPresent proves the purge counter moves by
// the derived scopes it committed, and stays silent for a plain repository.
func TestPurgeCountsDerivedScopesOnlyWhenPresent(t *testing.T) {
	t.Parallel()

	instruments, reader := derivedTestInstruments(t)
	database, _ := stagePurgeWithDerivedScope(3)
	purger := NewRetirementPurger(database, database)
	purger.Instruments = instruments
	if _, err := purger.PurgeRetired(context.Background(), PurgeRequest{RepoIDs: []string{derivedTestRepoID}}); err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	const name = "eshu_dp_repository_retirement_derived_scopes_purged_total"
	if totals := derivedTestCounter(t, reader, name); totals[""] != 1 {
		t.Fatalf("derived scopes purged = %v, want 1", totals)
	}

	plainInstruments, plainReader := derivedTestInstruments(t)
	plainDB, _ := stagePurgeScriptedDB()
	plain := NewRetirementPurger(plainDB, plainDB)
	plain.Instruments = plainInstruments
	if _, err := plain.PurgeRetired(context.Background(), purgeTestRequest()); err != nil {
		t.Fatalf("plain PurgeRetired: %v", err)
	}
	if totals := derivedTestCounter(t, plainReader, name); len(totals) != 0 {
		t.Fatalf("plain purge moved the derived counter: %v", totals)
	}
}

// TestRetirementPlanSeedKeepsDecoyRows pins the plan corpus shape the heavy
// run proved load-bearing: without generations and facts for other scopes,
// scope_generations holds 50 rows and fact_records holds only the target's
// 5,000, so a sequential scan is the planner's correct answer and the plan
// proof fails on its own corpus instead of on a statement.

// stagePurgeWithDerivedScope stages one fenced purge whose scope lock returns the
// repository's own scope and its derived scope.
func stagePurgeWithDerivedScope(derivedFacts int64) (*fakeTransactionalDB, *fakeTx) {
	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_derived", derivedTestRepoID, "git-scope", "pending", "fenced"}}},
			{Data: [][]any{{"git-scope"}, {derivedTestScopeID}}},
			{Data: [][]any{}},
			{Data: [][]any{{"git-scope", "gen-1"}, {derivedTestScopeID, derivedTestGenerationID}}},
			{Data: [][]any{{int64(0), int64(0), int64(0), int64(0), int64(0)}}},
			{Data: [][]any{{derivedFacts}}},
		},
	}
	return &fakeTransactionalDB{tx: tx}, tx
}

// purgeLedger decodes the deleted-row ledger the purge wrote on the tombstone.
func purgeLedger(t *testing.T, tx *fakeTx) map[string]int64 {
	t.Helper()
	for _, call := range tx.Execs {
		if call.Query == purgeCompleteTombstoneQuery {
			ledger := map[string]int64{}
			if err := json.Unmarshal([]byte(call.Args[1].(string)), &ledger); err != nil {
				t.Fatalf("decode ledger: %v", err)
			}
			return ledger
		}
	}
	t.Fatal("the purge wrote no tombstone completion")
	return nil
}

func derivedTestCounter(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	totals := map[string]int64{}
	for _, scoped := range collected.ScopeMetrics {
		for _, m := range scoped.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is %T, want an int64 sum", name, m.Data)
			}
			for _, point := range sum.DataPoints {
				outcome, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionOutcome))
				totals[outcome.AsString()] += point.Value
			}
		}
	}
	return totals
}

func derivedTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("derived-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return instruments, reader
}

func TestPurgeWrapsDerivedFactCountError(t *testing.T) {
	t.Parallel()
	boom := errors.New("count boom")
	database, tx := stagePurgeWithDerivedScope(0)
	tx.QueryResponses = append(tx.QueryResponses[:len(tx.QueryResponses)-1],
		pgfake.Rows{FailWith: boom})
	_, err := NewRetirementPurger(database, database).PurgeRetired(context.Background(), PurgeRequest{RepoIDs: []string{derivedTestRepoID}})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "retirement purge count derived facts") {
		t.Fatalf("purge err = %v, want wrapped derived-fact count failure", err)
	}
}
