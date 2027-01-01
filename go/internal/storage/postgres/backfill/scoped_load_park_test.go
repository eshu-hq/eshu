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
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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
	_, database := newBlockPassStore(t)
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
	_, database := newBlockPassStore(t)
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

type hookedBlockPassDB struct {
	*blockPassDB
	onFactQuery func(ctx context.Context, scopeID string, args []any) (db.Rows, bool, error)
}

func (d *hookedBlockPassDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if d.onFactQuery != nil && query == ListDeferredScopedRelationshipFactRecordsQuery && len(args) > 2 {
		scopeID, _ := args[2].(string)
		if rows, handled, err := d.onFactQuery(ctx, scopeID, args); handled {
			d.recordStatement(query)
			return rows, err
		}
	}
	return d.blockPassDB.QueryContext(ctx, query, args...)
}

// TestNonBudgetSiblingAbortFollowedBy57014EmitsZeroParks pins that a sibling
// fatal error canceling groupCtx (surfacing 57014) emits zero parks (#11536 F4).
func TestNonBudgetSiblingAbortFollowedBy57014EmitsZeroParks(t *testing.T) {
	reader, instruments := fanInMetricHarness(t)
	recorder, tracer := recordingTracer()
	_, baseDB := newBlockPassStore(t)

	enteredVictim := make(chan struct{})
	fatalErr := errors.New("fatal disk read error")
	hooked := &hookedBlockPassDB{
		blockPassDB: baseDB,
		onFactQuery: func(ctx context.Context, scopeID string, _ []any) (db.Rows, bool, error) {
			if scopeID == "scope-infra" {
				close(enteredVictim)
				<-ctx.Done()
				return nil, true, &pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"}
			}
			if scopeID == "scope-app" {
				<-enteredVictim
				return nil, true, fatalErr
			}
			return nil, false, nil
		},
	}

	store, _, phases := testStore(hooked)
	store.LoadCatalog = LoadRepositoryCatalog
	store.BatchSize = 1
	store.Workers = 2

	var runErr error
	output := capturePassLog(t, func() { _, runErr = store.RunAllRelationshipEvidence(context.Background(), tracer, instruments) })
	if !errors.Is(runErr, fatalErr) {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want errors.Is(_, %v)", runErr, fatalErr)
	}
	if len(phases.rows) != 0 {
		t.Fatalf("phase rows = %d, want 0 on failed pass", len(phases.rows))
	}
	if got := collectFanInCounter(t, reader, "eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"); got != 0 {
		t.Fatalf("partitions_parked_total = %d, want 0 when sibling abort canceled groupCtx", got)
	}
	if strings.Contains(output, "deferred_backfill_partition_parked ") {
		t.Fatalf("unexpected deferred_backfill_partition_parked log on sibling-canceled 57014\noutput:\n%s", output)
	}
	for _, ev := range findEndedSpan(t, recorder.Ended(), backfillDeferredSpanName).Events() {
		if ev.Name == "partition_load_parked" {
			t.Fatal("unexpected partition_load_parked span event on sibling-canceled 57014")
		}
	}
}

// TestRunAllWhenAllPartitionsParkWithholdsAllAndLogsParkedCompletion pins the
// len(loaded)==0 && !park.Empty() branch (#11536 F5a).
func TestRunAllWhenAllPartitionsParkWithholdsAllAndLogsParkedCompletion(t *testing.T) {
	reader, instruments := fanInMetricHarness(t)
	_, database := newBlockPassStore(t)
	database.factErrByScope = map[string]error{
		"scope-app":   fmt.Errorf("partition scope-app/gen-app: %w", ErrRelationshipFactLoadBudgetExceeded),
		"scope-infra": &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"},
	}
	store, _, phases := testStore(database)
	store.LoadCatalog = LoadRepositoryCatalog
	store.BatchSize = 1
	store.Workers = 2

	var unchanged map[ScopeGenerationPartition]struct{}
	var runErr error
	output := capturePassLog(t, func() { unchanged, runErr = store.RunAllRelationshipEvidence(context.Background(), nil, instruments) })
	if runErr != nil {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want nil when all partitions park", runErr)
	}
	if len(phases.rows) != 0 || countMemoInserts(database) != 0 || len(unchanged) != 0 {
		t.Fatalf("phases=%d memos=%d unchanged=%v, want 0/0/empty", len(phases.rows), countMemoInserts(database), unchanged)
	}
	if got := collectFanInCounter(t, reader, "eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"); got != 2 {
		t.Fatalf("partitions_parked_total = %d, want 2", got)
	}
	if !strings.Contains(output, "deferred_backfill_completed_parked ") || !strings.Contains(output, "parked_partitions=2") || !strings.Contains(output, "readiness_rows=0") {
		t.Fatalf("missing or malformed deferred_backfill_completed_parked line\noutput:\n%s", output)
	}
	if strings.Contains(output, "deferred_backfill_completed ") {
		t.Fatalf("clean deferred_backfill_completed logged when all partitions parked\noutput:\n%s", output)
	}
}

// TestCallerContextCanceledOrDeadlinedFailsPassWithoutParking pins that a
// canceled or deadlined caller ctx fails loudly rather than parking (#11536 F5b).
func TestCallerContextCanceledOrDeadlinedFailsPassWithoutParking(t *testing.T) {
	cases := []struct {
		name    string
		makeCtx func() (context.Context, context.CancelFunc)
		inQuery func(ctx context.Context, cancel context.CancelFunc) error
	}{
		{
			name: "pre_deadlined_caller_ctx",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			inQuery: func(context.Context, context.CancelFunc) error { return context.DeadlineExceeded },
		},
		{
			name:    "caller_canceled_with_57014",
			makeCtx: func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
			inQuery: func(_ context.Context, cancel context.CancelFunc) error {
				cancel()
				return &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
			},
		},
		{
			name: "caller_deadlined_with_deadline_exceeded",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), time.Millisecond)
			},
			inQuery: func(ctx context.Context, _ context.CancelFunc) error { <-ctx.Done(); return context.DeadlineExceeded },
		},
		{
			name: "caller_deadlined_with_57014",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), time.Millisecond)
			},
			inQuery: func(ctx context.Context, _ context.CancelFunc) error {
				<-ctx.Done()
				return &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader, instruments := fanInMetricHarness(t)
			_, baseDB := newBlockPassStore(t)
			ctx, cancel := tc.makeCtx()
			defer cancel()

			hooked := &hookedBlockPassDB{
				blockPassDB: baseDB,
				onFactQuery: func(qCtx context.Context, _ string, _ []any) (db.Rows, bool, error) {
					return nil, true, tc.inQuery(qCtx, cancel)
				},
			}
			store, _, phases := testStore(hooked)
			store.LoadCatalog = LoadRepositoryCatalog
			store.BatchSize = 1
			store.Workers = 1

			var runErr error
			output := capturePassLog(t, func() {
				_, runErr = store.RunAllRelationshipEvidence(ctx, nil, instruments)
			})
			if runErr == nil {
				t.Fatal("RunAllRelationshipEvidence() error = nil, want failure on canceled/deadlined caller ctx")
			}
			if len(phases.rows) != 0 || countMemoInserts(baseDB) != 0 {
				t.Fatalf("phases=%d memos=%d, want 0/0", len(phases.rows), countMemoInserts(baseDB))
			}
			if got := collectFanInCounter(t, reader, "eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"); got != 0 {
				t.Fatalf("partitions_parked_total = %d, want 0", got)
			}
			if strings.Contains(output, "deferred_backfill_partition_parked ") {
				t.Fatalf("unexpected park log when caller ctx was canceled/deadlined\noutput:\n%s", output)
			}
		})
	}
}

// TestMultiTaskPartitionSplitDropsPartialFactsAndCountsParkOnce pins that a
// multi-task partition drops partial facts and parks once (#11536 F5c).
func TestMultiTaskPartitionSplitDropsPartialFactsAndCountsParkOnce(t *testing.T) {
	reader, instruments := fanInMetricHarness(t)
	_, baseDB := newBlockPassStore(t)

	const totalRepos = deferredScopedRepoIDChunkSize*2 + 10
	repoIDs := make([]string, 0, totalRepos)
	for i := 0; i < totalRepos; i++ {
		repoIDs = append(repoIDs, fmt.Sprintf("repo-chunk-%04d", i))
	}
	params := DeferredScopedFactQueryParams{
		RepoIDValues:  array.StringArray(repoIDs),
		NonRepoIDLike: array.StringArray{"%repo-chunk-%"},
	}

	var splitCalls, healthyCalls atomic.Int32
	factRow := func(id, scope, gen, srcRepo string) [][]any {
		return [][]any{contentFactRow(id, scope, gen, "content",
			fmt.Sprintf(`{"repo_id":%q,"artifact_type":"terraform","relative_path":"main.tf","content":"app_repo = \"repo-chunk-0001\"","parsed_file_data":{"terraform_repo_references":[{"ref_kind":"app_repo","value":"repo-chunk-0001","name":"repo-chunk-0001"}]}}`, srcRepo))}
	}
	hooked := &hookedBlockPassDB{
		blockPassDB: baseDB,
		onFactQuery: func(_ context.Context, scopeID string, _ []any) (db.Rows, bool, error) {
			if scopeID == "scope-app" {
				if call := splitCalls.Add(1); call == 1 {
					return &queueFakeRows{rows: factRow("fact-app-partial", "scope-app", "gen-app", "repo-chunk-0000")}, true, nil
				}
				return nil, true, fmt.Errorf("partition scope-app/gen-app: %w", ErrRelationshipFactLoadBudgetExceeded)
			}
			if scopeID == "scope-infra" {
				if healthyCalls.Add(1) == 1 {
					return &queueFakeRows{rows: factRow("fact-infra-healthy", "scope-infra", "gen-infra", "repo-chunk-0002")}, true, nil
				}
				return &queueFakeRows{}, true, nil
			}
			return nil, false, nil
		},
	}

	store, _, _ := testStore(hooked)
	store.Workers = 1 // serialize task 1 before task 2/3 so task 1 deterministically loads facts before budget breach
	partitions := []ScopeGenerationPartition{
		{ScopeID: "scope-app", GenerationID: "gen-app"},
		{ScopeID: "scope-infra", GenerationID: "gen-infra"},
	}

	var loadedIDs []string
	var park *PartitionLoadPark
	output := capturePassLog(t, func() {
		loaded, _, p, err := store.LoadDeferredScopedFactsAcrossPartitionsWithPark(
			context.Background(), hooked, params, partitions, instruments,
		)
		if err != nil {
			t.Fatalf("LoadDeferredScopedFactsAcrossPartitionsWithPark() error = %v", err)
		}
		park = p
		for _, env := range loaded {
			loadedIDs = append(loadedIDs, env.FactID)
		}
	})

	if got := splitCalls.Load(); got != 3 {
		t.Fatalf("scope-app task calls = %d, want 3 (1 succeeded + 2 budget breaches)", got)
	}
	if len(loadedIDs) != 1 || loadedIDs[0] != "fact-infra-healthy" {
		t.Fatalf("loaded fact IDs = %v, want only [fact-infra-healthy] (task 1 partial facts must be dropped)", loadedIDs)
	}
	if park == nil || len(park.Partitions) != 1 || !park.Contains(ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}) {
		t.Fatalf("park = %+v, want solely scope-app/gen-app", park)
	}
	if got := collectFanInCounter(t, reader, "eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"); got != 1 {
		t.Fatalf("partitions_parked_total = %d, want 1 across multi-task partition split", got)
	}
	if got := strings.Count(output, "deferred_backfill_partition_parked "); got != 1 {
		t.Fatalf("deferred_backfill_partition_parked lines = %d, want 1\noutput:\n%s", got, output)
	}
}
