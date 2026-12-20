// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

// Per-partition park proofs (#11536): a fact-load budget breach on one
// (scope, generation) partition parks only that partition. Its healthy
// siblings still load, commit evidence, and publish readiness and a memo
// row, while the parked partition publishes nothing and earns no reopen
// skip-set credit. A non-budget error keeps the fail-loud first-error
// latch that cancels the whole pass.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// countMemoInserts counts statements that write the partition memo table.
func countMemoInserts(database *blockPassDB) int {
	count := 0
	for _, stmt := range database.recordedStatements() {
		if strings.Contains(stmt, "deferred_backfill_partition_memo") && strings.Contains(stmt, "INSERT INTO") {
			count++
		}
	}
	return count
}

// TestRunAllParksBudgetPartitionAndPublishesHealthySiblings is the RED
// test: scope-app's partition query dies on the budget sentinel (the
// byte-budget mapping of ErrRelationshipFactLoadBudgetExceeded). The pass
// must return no error, publish scope-infra only, write exactly one memo
// row (scope-infra's), and report the park rather than clean success.
func TestRunAllParksBudgetPartitionAndPublishesHealthySiblings(t *testing.T) {
	budgetErr := fmt.Errorf("partition scope-app/gen-app: %w", ErrRelationshipFactLoadBudgetExceeded)
	assertBudgetPartitionParked(t, budgetErr)
}

// TestRunAllParksStatementTimeoutPartition pins the timeout mapping of the
// same sentinel: the deferred per-partition query carries a 120s
// statement_timeout, and a 57014 cancel on one partition parks it exactly
// like a byte-budget breach on the streaming loaders.
func TestRunAllParksStatementTimeoutPartition(t *testing.T) {
	timeoutErr := &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
	assertBudgetPartitionParked(t, timeoutErr)
}

// assertBudgetPartitionParked drives the whole pass with scope-app's
// partition query failing on err and asserts the per-partition park.
func assertBudgetPartitionParked(t *testing.T, partitionErr error) {
	t.Helper()
	store, database := newBlockPassStore(t)
	database.factErrByScope = map[string]error{"scope-app": partitionErr}
	// Rebuild over the same database so the phases recorder is reachable.
	store, evidence, phases := testStore(database)
	store.LoadCatalog = LoadRepositoryCatalog
	store.BatchSize = 1
	store.Workers = 2

	var unchanged map[ScopeGenerationPartition]struct{}
	var runErr error
	output := capturePassLog(t, func() {
		unchanged, runErr = store.RunAllRelationshipEvidence(context.Background(), nil, nil)
	})
	if runErr != nil {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want nil (one parked partition must not fail the pass)", runErr)
	}
	if len(evidence.calls) == 0 {
		t.Fatal("evidence calls = 0, want the healthy sibling's evidence committed")
	}
	published := phases.publishedPartitions()
	if _, ok := published[[2]string{"scope-infra", "gen-infra"}]; !ok {
		t.Fatalf("published partitions = %v, want scope-infra/gen-infra (healthy sibling publishes)", published)
	}
	if _, ok := published[[2]string{"scope-app", "gen-app"}]; ok {
		t.Fatalf("published partitions = %v, must not contain the parked scope-app/gen-app", published)
	}
	if got := countMemoInserts(database); got != 1 {
		t.Fatalf("memo inserts = %d, want 1 (only the healthy sibling's partition is memoized)", got)
	}
	parked := ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}
	if _, ok := unchanged[parked]; ok {
		t.Fatalf("unchanged (reopen skip-set) contains the parked partition %v", parked)
	}
	if !strings.Contains(output, "deferred_backfill_partition_parked ") ||
		!strings.Contains(output, `scope_id="scope-app"`) {
		t.Fatalf("park log line naming the parked scope missing\noutput:\n%s", output)
	}
	if !strings.Contains(output, "deferred_backfill_completed_parked ") {
		t.Fatalf("parked completion line missing\noutput:\n%s", output)
	}
	if strings.Contains(output, "deferred_backfill_completed ") {
		t.Fatalf("clean deferred_backfill_completed line present on a parked pass\noutput:\n%s", output)
	}
	if got := countBlockLines(output, blockFailedLogName+" ", BlockFactLoad); got != 0 {
		t.Fatalf("fact_load block_failed lines = %d, want 0 (a park degrades, it does not fail)\noutput:\n%s", got, output)
	}
}

// TestRunAllNonBudgetPartitionErrorStillFailsPass is the negative pin: a
// generic partition error keeps today's fail-loud contract. The pass
// errors, no partition publishes, and no memo row is written — exactly as
// the latched first error has always behaved.
func TestRunAllNonBudgetPartitionErrorStillFailsPass(t *testing.T) {
	store, database := newBlockPassStore(t)
	plain := errors.New("connection refused")
	database.factErrByScope = map[string]error{"scope-app": plain}
	store, _, phases := testStore(database)
	store.LoadCatalog = LoadRepositoryCatalog
	store.BatchSize = 1
	store.Workers = 2

	var runErr error
	output := capturePassLog(t, func() {
		_, runErr = store.RunAllRelationshipEvidence(context.Background(), nil, nil)
	})
	if runErr == nil {
		t.Fatal("RunAllRelationshipEvidence() error = nil, want the loud whole-pass failure")
	}
	if !errors.Is(runErr, plain) {
		t.Fatalf("error = %v, want it to wrap the injected failure", runErr)
	}
	if len(phases.rows) != 0 {
		t.Fatalf("phase rows = %d, want 0 on a failed pass", len(phases.rows))
	}
	if got := countMemoInserts(database); got != 0 {
		t.Fatalf("memo inserts = %d, want 0 on a failed pass", got)
	}
	if strings.Contains(output, "deferred_backfill_partition_parked ") {
		t.Fatalf("park line present for a non-budget error\noutput:\n%s", output)
	}
	if got := countBlockLines(output, blockFailedLogName+" ", BlockFactLoad); got != 1 {
		t.Fatalf("fact_load block_failed lines = %d, want exactly 1\noutput:\n%s", got, output)
	}
}

// TestLoadAcrossPartitionsReturnsParkedSet pins the loader-level contract
// the targeted pass consumes: the parked set is typed degraded state, the
// healthy facts still merge, and the parked partition contributes no facts
// and no memo skip-set membership.
func TestLoadAcrossPartitionsReturnsParkedSet(t *testing.T) {
	store, database := newBlockPassStore(t)
	database.factErrByScope = map[string]error{
		"scope-app": fmt.Errorf("partition scope-app/gen-app: %w", ErrRelationshipFactLoadBudgetExceeded),
	}
	catalog, _, err := LoadRepositoryCatalog(context.Background(), database)
	if err != nil {
		t.Fatalf("LoadRepositoryCatalog: %v", err)
	}
	params, ok := BuildDeferredScopedFactQueryParams(catalog)
	if !ok {
		t.Fatal("BuildDeferredScopedFactQueryParams: no anchors")
	}
	partitions := []ScopeGenerationPartition{
		{ScopeID: "scope-app", GenerationID: "gen-app"},
		{ScopeID: "scope-infra", GenerationID: "gen-infra"},
	}
	var loaded int
	var park *PartitionLoadPark
	var skipped map[ScopeGenerationPartition]struct{}
	capturePassLog(t, func() {
		loadedFacts, skip, p, factsErr := store.LoadDeferredScopedFactsAcrossPartitionsWithPark(
			context.Background(), database, params, partitions, nil)
		skipped = skip
		park = p
		loaded = len(loadedFacts)
		if factsErr != nil {
			t.Fatalf("LoadDeferredScopedFactsAcrossPartitionsWithPark() error = %v, want nil", factsErr)
		}
	})
	if loaded != 1 {
		t.Fatalf("loaded facts = %d, want 1 (the healthy sibling's cross-repo fact)", loaded)
	}
	if park == nil || !park.Contains(ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}) {
		t.Fatalf("park = %+v, want it to contain scope-app/gen-app", park)
	}
	if park.Contains(ScopeGenerationPartition{ScopeID: "scope-infra", GenerationID: "gen-infra"}) {
		t.Fatalf("park = %+v, must not contain the healthy scope-infra/gen-infra", park)
	}
	if _, ok := skipped[ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}]; ok {
		t.Fatal("memo skip-set contains the parked partition: a park is never a memo hit")
	}
}

// TestParkedPartitionCounterCarriesOnlyTheReasonLabel pins the operator
// signal shape: one parked partition is one counter increment labeled
// reason=fact_load_budget_exceeded, with no scope identity on the metric
// (the log and span event name the scope instead).
func TestParkedPartitionCounterCarriesOnlyTheReasonLabel(t *testing.T) {
	reader, instruments := fanInMetricHarness(t)
	_, database := newBlockPassStore(t)
	database.factErrByScope = map[string]error{
		"scope-app": fmt.Errorf("partition scope-app/gen-app: %w", ErrRelationshipFactLoadBudgetExceeded),
	}
	store, _, _ := testStore(database)
	store.LoadCatalog = LoadRepositoryCatalog
	store.BatchSize = 1
	store.Workers = 2
	capturePassLog(t, func() {
		if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, instruments); err != nil {
			t.Fatalf("RunAllRelationshipEvidence() error = %v, want nil", err)
		}
	})
	if got := collectFanInCounter(t, reader, "eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"); got != 1 {
		t.Fatalf("partitions_parked_total{reason=fact_load_budget_exceeded} = %d, want 1", got)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, record := range scopeMetrics.Metrics {
			if record.Name != "eshu_dp_deferred_backfill_partitions_parked_total" {
				continue
			}
			sum := record.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				if _, found := dp.Attributes.Value("scope_id"); found {
					t.Fatal("parked counter carries a scope_id label: scope identity belongs in logs and spans, never metrics")
				}
			}
		}
	}
}
