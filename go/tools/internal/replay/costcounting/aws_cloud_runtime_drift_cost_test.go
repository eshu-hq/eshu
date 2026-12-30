// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// awsCloudRuntimeDriftBudgetRelPath is the committed cost budget for the
// aws_cloud_runtime_drift scenario (fact-kind-registry family aws,
// specs/fact-kind-registry.v1.yaml:44-64, reducer_domain
// aws_cloud_runtime_drift). Unlike every other scenario in this package, the
// production writer for this domain
// (awscloud.PostgresAWSCloudRuntimeDriftWriter) is a Postgres fact writer, not
// a Cypher graph writer — it has no committed cassette or graph-shaped input,
// so the fixture candidates live inline in this file and the budget records
// that explicitly instead of pointing at a cassette path.
var awsCloudRuntimeDriftBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "aws-cloud-runtime-drift.cost-budget.json",
)

// awsCloudRuntimeDriftFixtureCandidates is the deterministic input for both
// the positive and duplicate-invocation N+1 scenarios: two admitted
// aws_cloud_runtime_drift candidates (one orphaned, one unmanaged cloud
// resource), shaped like aws_cloud_runtime_drift_test.go's
// TestPostgresAWSCloudRuntimeDriftWriterPersistsOneFactPerFinding fixture.
func awsCloudRuntimeDriftFixtureCandidates() []model.Candidate {
	return []model.Candidate{
		{
			ID:             "aws_cloud_runtime_drift:arn:aws:lambda:us-east-1:123456789012:function:orphan:orphaned_cloud_resource",
			Kind:           rules.AWSCloudRuntimeDriftPackName,
			CorrelationKey: "arn:aws:lambda:us-east-1:123456789012:function:orphan",
			Confidence:     1,
			State:          model.CandidateStateAdmitted,
			Evidence: []model.EvidenceAtom{
				{
					ID:           "candidate/arn",
					SourceSystem: "reducer/aws_cloud_runtime_drift",
					EvidenceType: cloudruntime.EvidenceTypeCloudResourceARN,
					ScopeID:      "aws:123456789012:us-east-1",
					Key:          "arn",
					Value:        "arn:aws:lambda:us-east-1:123456789012:function:orphan",
					Confidence:   1,
				},
				{
					ID:           "candidate/finding_kind",
					SourceSystem: "reducer/aws_cloud_runtime_drift",
					EvidenceType: cloudruntime.EvidenceTypeFindingKind,
					ScopeID:      "aws:123456789012:us-east-1",
					Key:          "finding_kind",
					Value:        string(cloudruntime.FindingKindOrphanedCloudResource),
					Confidence:   1,
				},
			},
		},
		{
			ID:             "aws_cloud_runtime_drift:arn:aws:lambda:us-east-1:123456789012:function:unmanaged:unmanaged_cloud_resource",
			Kind:           rules.AWSCloudRuntimeDriftPackName,
			CorrelationKey: "arn:aws:lambda:us-east-1:123456789012:function:unmanaged",
			Confidence:     1,
			State:          model.CandidateStateAdmitted,
			Evidence: []model.EvidenceAtom{
				{
					ID:           "candidate/finding_kind",
					SourceSystem: "reducer/aws_cloud_runtime_drift",
					EvidenceType: cloudruntime.EvidenceTypeFindingKind,
					ScopeID:      "aws:123456789012:us-east-1",
					Key:          "finding_kind",
					Value:        string(cloudruntime.FindingKindUnmanagedCloudResource),
					Confidence:   1,
				},
			},
		},
	}
}

// awsCloudRuntimeDriftFixtureARNs are the two ARNs awsCloudRuntimeDriftFixtureCandidates
// evaluates, reused as AWSCloudRuntimeDriftWrite.EvaluatedARNs so the
// generation-authoritative retire (#5848) runs for real in these fixtures
// instead of short-circuiting on an empty evaluated set -- matching what a
// production Handle call always populates from its evidence load.
var awsCloudRuntimeDriftFixtureARNs = []string{
	"arn:aws:lambda:us-east-1:123456789012:function:orphan",
	"arn:aws:lambda:us-east-1:123456789012:function:unmanaged",
}

// awsCloudRuntimeDriftFixtureEvidenceAsOf is the fixed evidence-read watermark
// every fixture write in this file uses. WriteAWSCloudRuntimeDriftFindings
// hard-errors on a zero EvidenceAsOf (#5848), and the exact value does not
// matter for these cost scenarios since nothing here contends for admission.
var awsCloudRuntimeDriftFixtureEvidenceAsOf = time.Date(2026, time.July, 12, 12, 0, 0, 0, time.UTC)

// awsCloudRuntimeDriftFixtureFencingToken is the fixed fencing token every
// fixture write in this file uses. WriteAWSCloudRuntimeDriftFindings
// hard-errors on a zero FencingToken (#5875 P1: the writer no longer derives
// it from EvidenceAsOf, so leaving this field unset -- as these fixtures did
// before that fix -- is a real rejection, not a stand-in value): a real
// Postgres sequence never issues 0 (ascending sequences default to MINVALUE
// 1), so 0 unambiguously means "never issued". The exact nonzero value does
// not matter for these cost scenarios since nothing here contends for
// admission.
const awsCloudRuntimeDriftFixtureFencingToken int64 = 1

// postgresExecCountingQueryer is an in-memory db.ExecQueryer that
// records each ExecContext call. QueryContext is never exercised by
// PostgresAWSCloudRuntimeDriftWriter (it only writes). The supply_chain_impact
// writer reads the rows it is about to overwrite inside its transaction
// (#9695), so QueryContext returns an empty cursor, not nil rows, except for
// the scope pass-state fence statement (#10422), which decides from its
// returned row: the fence anchor answers fence-open (not fenced, recorded)
// so the cost scenario exercises the record path.
type postgresExecCountingQueryer struct {
	execCalls atomic.Int64
}

func (q *postgresExecCountingQueryer) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	q.execCalls.Add(1)
	// A batched fact upsert binds one array per column, so its first argument
	// is the fact id array: report one row affected per id, as Postgres does
	// when every row lands. A fixed 1 would read as a shortfall on a two-row
	// batch and run the #11213 owner probe, a query a full write never issues.
	if len(args) > 0 {
		if factIDs, ok := args[0].([]string); ok {
			return postgresFakeResult{rows: int64(len(factIDs))}, nil
		}
	}
	return postgresFakeResult{}, nil
}

func (q *postgresExecCountingQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "WITH stale AS MATERIALIZED") {
		return &postgresFenceOpenRows{}, nil
	}
	if strings.Contains(query, "WITH retracted AS (") {
		return &postgresRetractCountRows{}, nil
	}
	return postgresEmptyRows{}, nil
}

// postgresRetractCountRows answers the CTE-based tombstoned/marked count
// row the supply-chain retraction returns since #10827 (it used to report
// RowsAffected). Cost fixtures supersede nothing, so the row counts zero
// tombstoned findings and zero marked keys.
type postgresRetractCountRows struct{ done bool }

func (r *postgresRetractCountRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *postgresRetractCountRows) Scan(dest ...any) error {
	if len(dest) != 2 {
		return fmt.Errorf("retract count row wants (tombstoned, marked), got %d destinations", len(dest))
	}
	tombstoned, ok := dest[0].(*int64)
	if !ok {
		return fmt.Errorf("retract count tombstoned destination is %T, want *int64", dest[0])
	}
	marked, ok := dest[1].(*int64)
	if !ok {
		return fmt.Errorf("retract count marked destination is %T, want *int64", dest[1])
	}
	*tombstoned, *marked = 0, 0
	return nil
}

func (r *postgresRetractCountRows) Err() error   { return nil }
func (r *postgresRetractCountRows) Close() error { return nil }

// postgresEmptyRows is a db.Rows cursor with no rows.
type postgresEmptyRows struct{}

func (postgresEmptyRows) Next() bool        { return false }
func (postgresEmptyRows) Scan(...any) error { return nil }
func (postgresEmptyRows) Err() error        { return nil }
func (postgresEmptyRows) Close() error      { return nil }

// postgresFenceOpenRows answers the #10422 generation-fence statement with
// its fence-open decision row: fenced=false, recorded=1.
type postgresFenceOpenRows struct {
	done bool
}

func (r *postgresFenceOpenRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *postgresFenceOpenRows) Scan(dest ...any) error {
	if len(dest) != 2 {
		return fmt.Errorf("fence decision row wants (fenced, recorded), got %d destinations", len(dest))
	}
	fenced, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("fence decision fenced destination is %T, want *bool", dest[0])
	}
	recorded, ok := dest[1].(*int64)
	if !ok {
		return fmt.Errorf("fence decision recorded destination is %T, want *int64", dest[1])
	}
	*fenced = false
	*recorded = 1
	return nil
}

func (r *postgresFenceOpenRows) Err() error   { return nil }
func (r *postgresFenceOpenRows) Close() error { return nil }

func (q *postgresExecCountingQueryer) count() int64 { return q.execCalls.Load() }

// Begin lets postgresExecCountingQueryer double as a db.Beginner, so
// InstrumentedDB.Begin can wrap it (#5848: PostgresAWSCloudRuntimeDriftWriter
// now writes through a transaction for the insert-admission check, the
// versioned upsert, and the generation-authoritative retire). ExecContext
// calls made through the returned transaction still route through this same
// counting queryer, so both the raw exec count and the instrumented histogram
// observation count stay meaningful.
func (q *postgresExecCountingQueryer) Begin(context.Context) (db.Transaction, error) {
	return postgresCountingTx{q: q}, nil
}

// postgresCountingTx adapts postgresExecCountingQueryer into a no-op
// db.Transaction: ExecContext/QueryContext forward to the same counting
// queryer, Commit/Rollback are no-ops. There is no real transactional
// isolation here; this fixture only needs call counting.
type postgresCountingTx struct {
	q *postgresExecCountingQueryer
}

func (tx postgresCountingTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.q.ExecContext(ctx, query, args...)
}

func (tx postgresCountingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.q.QueryContext(ctx, query, args...)
}

func (postgresCountingTx) Commit() error   { return nil }
func (postgresCountingTx) Rollback() error { return nil }

// postgresFakeResult is a no-op sql.Result for the counting queryer above.
type postgresFakeResult struct{ rows int64 }

func (postgresFakeResult) LastInsertId() (int64, error) { return 0, nil }

// RowsAffected reports the rows a batch bound, or 1 for any other statement.
func (r postgresFakeResult) RowsAffected() (int64, error) {
	if r.rows > 0 {
		return r.rows, nil
	}
	return 1, nil
}

// newInstrumentedAWSCloudRuntimeDriftWriter builds the production
// awscloud.PostgresAWSCloudRuntimeDriftWriter (constructed at
// go/internal/app/reducer/handlers/wiring.go:61
// "AWSCloudRuntimeDriftWriter: awscloud.PostgresAWSCloudRuntimeDriftWriter{DB:
// database}"), wired over a postgresExecCountingQueryer wrapped by the
// production postgres.InstrumentedDB — the same wrapper
// go/internal/app/reducer/observed_service_wiring.go buildObservedReducerService
// applies to the real *sql.DB ("instrumentedDB := &postgres.InstrumentedDB{
// Inner: postgres.SQLDB{DB: db}, ..., StoreName: "reducer"}") before
// threading it into buildReducerService as database, which
// wiring_handlers.go then receives as its database parameter.
// postgres.InstrumentedDB.ExecContext records one observation on the
// eshu_dp_postgres_query_duration_seconds histogram per call
// (operation="write", store="reducer") — the PRIMARY instrument this scenario
// asserts, not a hand-counted call slice.
func newInstrumentedAWSCloudRuntimeDriftWriter(t *testing.T) (
	writer awscloud.PostgresAWSCloudRuntimeDriftWriter,
	exec *postgresExecCountingQueryer,
	reader *sdkmetric.ManualReader,
) {
	t.Helper()

	inst, manualReader := newManualReaderInstruments(t)
	exec = &postgresExecCountingQueryer{}
	instrumentedDB := &postgres.InstrumentedDB{Inner: exec, Instruments: inst, StoreName: "reducer"}
	writer = awscloud.PostgresAWSCloudRuntimeDriftWriter{
		DB:  drift.AWSCloudRuntimeDriftAdmissionBeginner{Beginner: instrumentedDB},
		Now: func() time.Time { return time.Date(2026, time.July, 12, 12, 0, 0, 0, time.UTC) },
	}
	return writer, exec, manualReader
}

// collectHistogramCount reads one named Float64 histogram's total observation
// count off a Collect snapshot: the sum of every data point's Count field.
// Unlike collectCounter (a Sum[int64] counter), eshu_dp_postgres_query_duration_seconds
// is a duration histogram, but each ExecContext call records exactly one
// observation, so its total Count is a genuine per-call cost signal recorded
// by production instrumentation, not a hand-counted call slice.
func collectHistogramCount(rm metricdata.ResourceMetrics, name string) uint64 {
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				return 0
			}
			var total uint64
			for _, dp := range hist.DataPoints {
				total += dp.Count
			}
			return total
		}
	}
	return 0
}

// TestCostBudget_AWSCloudRuntimeDrift is the positive cost-counting gate for
// the aws_cloud_runtime_drift reducer projection (the aws family in
// specs/fact-kind-registry.v1.yaml, C-14 issue #4367). It drives the
// production
// awscloud.PostgresAWSCloudRuntimeDriftWriter.WriteAWSCloudRuntimeDriftFindings
// over two deterministic admitted candidates through a real
// InstrumentedDB-backed sdkmetric.ManualReader, then asserts the
// eshu_dp_postgres_query_duration_seconds observation count is within the
// committed budget.
//
// Instrument read: eshu_dp_postgres_query_duration_seconds (a histogram, not a
// counter — see collectHistogramCount).
// WriteAWSCloudRuntimeDriftFindings now runs THREE statements per call inside
// one transaction (#5848): the insert-admission check, the batched versioned
// upsert (reducerBatchInsertVersionedFacts,
// go/internal/reducer/factwrite/batch_insert.go, issue #5317 — two
// admitted candidates still fit one chunk), and the generation-authoritative
// retire. That raised this budget from 1 to 3; the companion N+1 negative
// controls below still exceed the tightened budget because a duplicate
// invocation or a within-call N+1 both multiply all three statements, not
// just the insert.
func TestCostBudget_AWSCloudRuntimeDrift(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, awsCloudRuntimeDriftBudgetRelPath)
	writer, exec, reader := newInstrumentedAWSCloudRuntimeDriftWriter(t)

	if _, err := writer.WriteAWSCloudRuntimeDriftFindings(context.Background(), awscloud.AWSCloudRuntimeDriftWrite{
		IntentID:      "intent-aws-drift-cost",
		ScopeID:       "aws:123456789012:us-east-1",
		GenerationID:  "generation-aws-cost",
		SourceSystem:  "aws",
		Cause:         "reducer/aws_cloud_runtime_drift",
		EvidenceAsOf:  awsCloudRuntimeDriftFixtureEvidenceAsOf,
		FencingToken:  awsCloudRuntimeDriftFixtureFencingToken,
		Candidates:    awsCloudRuntimeDriftFixtureCandidates(),
		EvaluatedARNs: awsCloudRuntimeDriftFixtureARNs,
	}); err != nil {
		t.Fatalf("WriteAWSCloudRuntimeDriftFindings() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	// PRIMARY assertion: read eshu_dp_postgres_query_duration_seconds's
	// observation count off the real otel reader. This histogram is recorded
	// by the production postgres.InstrumentedDB.ExecContext wrapper, NOT by a
	// hand-counted call slice.
	observations := collectHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds")
	maxObservations := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")
	if observations > maxObservations {
		t.Fatalf(
			"eshu_dp_postgres_query_duration_seconds observations = %d exceeds budget %d "+
				"(scenario=%s): algorithmic regression detected",
			observations, maxObservations, budget.Scenario,
		)
	}
	if observations == 0 {
		t.Fatal("eshu_dp_postgres_query_duration_seconds observations = 0: instrument not recording (false green guard)")
	}

	// SECONDARY assertion: raw ExecContext call count from the counting
	// queryer.
	execs := exec.count()
	if maxExecs, ok := budget.Budgets["statements_executed"]; ok {
		if execs > maxExecs {
			t.Fatalf(
				"statements_executed = %d exceeds budget %d (scenario=%s): too many Postgres write operations",
				execs, maxExecs, budget.Scenario,
			)
		}
		if execs == 0 {
			t.Fatal("statements_executed = 0: executor not recording (false green guard)")
		}
	}

	t.Logf(
		"scenario=%s eshu_dp_postgres_query_duration_seconds_observations=%d (budget=%d) statements_executed=%d (budget=%d)",
		budget.Scenario, observations, maxObservations, execs, budget.Budgets["statements_executed"],
	)
}

// TestCostBudget_AWSCloudRuntimeDrift_N1_ExceedsBudget is a negative control
// for the DUPLICATE-INVOCATION regression shape: a retry without an
// idempotency check, or an evidence-loader/candidate-dedup bug that admits
// the same candidate set twice, doubling Postgres write cost for identical
// logical work. This control simulates exactly that: it calls
// WriteAWSCloudRuntimeDriftFindings TWICE with the SAME candidate set and
// asserts the accumulated observation count EXCEEDS the committed budget.
// Even though WriteAWSCloudRuntimeDriftFindings now batches all candidates of
// a single Write call into one ExecContext round-trip (issue #5317), two
// separate Write calls still cost two round-trips, so this remains a valid
// negative control against the tightened budget=1. The companion
// TestCostBudget_AWSCloudRuntimeDrift_WithinCallN1_ExceedsBudget below covers
// the standard WITHIN-CALL N+1 shape (call once per candidate instead of once
// for the whole batch) that the batching migration introduced.
func TestCostBudget_AWSCloudRuntimeDrift_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, awsCloudRuntimeDriftBudgetRelPath)
	candidates := awsCloudRuntimeDriftFixtureCandidates()
	if len(candidates) < 2 {
		t.Fatalf("N+1 control needs >=2 candidates to exceed the budget; fixture has %d", len(candidates))
	}

	writer, _, reader := newInstrumentedAWSCloudRuntimeDriftWriter(t)

	for i := 0; i < 2; i++ {
		if _, err := writer.WriteAWSCloudRuntimeDriftFindings(context.Background(), awscloud.AWSCloudRuntimeDriftWrite{
			IntentID:      "intent-aws-drift-cost",
			ScopeID:       "aws:123456789012:us-east-1",
			GenerationID:  "generation-aws-cost",
			SourceSystem:  "aws",
			Cause:         "reducer/aws_cloud_runtime_drift",
			EvidenceAsOf:  awsCloudRuntimeDriftFixtureEvidenceAsOf,
			FencingToken:  awsCloudRuntimeDriftFixtureFencingToken,
			Candidates:    candidates,
			EvaluatedARNs: awsCloudRuntimeDriftFixtureARNs,
		}); err != nil {
			t.Fatalf("N+1 (duplicate invocation %d) WriteAWSCloudRuntimeDriftFindings() error = %v", i, err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	observations := collectHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds")
	maxObservations := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")

	if observations <= maxObservations {
		t.Fatalf(
			"N+1 negative control: eshu_dp_postgres_query_duration_seconds observations = %d did NOT exceed "+
				"budget %d — budget is too loose to catch duplicate-invocation regressions or the negative "+
				"control is generating too few writes; tighten the budget or increase the duplicate fanout",
			observations, maxObservations,
		)
	}

	t.Logf(
		"N+1 negative control passed: eshu_dp_postgres_query_duration_seconds observations = %d > budget %d "+
			"(N=%d duplicate invocations of a %d-candidate set, scenario=%s)",
		observations, maxObservations, 2, len(candidates), budget.Scenario,
	)
}

// TestCostBudget_AWSCloudRuntimeDrift_WithinCallN1_ExceedsBudget is the
// standard WITHIN-CALL N+1 negative control this batching migration (issue
// #5317) introduced: it drives the SAME production batched dispatch as the
// positive test, calling WriteAWSCloudRuntimeDriftFindings once per fixture
// candidate instead of once for the whole batch — the classic N+1
// anti-pattern for a batched writer — and asserts the accumulated
// eshu_dp_postgres_query_duration_seconds observation count EXCEEDS the
// committed budget.
func TestCostBudget_AWSCloudRuntimeDrift_WithinCallN1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, awsCloudRuntimeDriftBudgetRelPath)
	candidates := awsCloudRuntimeDriftFixtureCandidates()
	if len(candidates) < 2 {
		t.Fatalf("N+1 control needs >=2 candidates to exceed the budget; fixture has %d", len(candidates))
	}

	writer, _, reader := newInstrumentedAWSCloudRuntimeDriftWriter(t)

	for _, candidate := range candidates {
		if _, err := writer.WriteAWSCloudRuntimeDriftFindings(context.Background(), awscloud.AWSCloudRuntimeDriftWrite{
			IntentID:      "intent-aws-drift-cost",
			ScopeID:       "aws:123456789012:us-east-1",
			GenerationID:  "generation-aws-cost",
			SourceSystem:  "aws",
			Cause:         "reducer/aws_cloud_runtime_drift",
			EvidenceAsOf:  awsCloudRuntimeDriftFixtureEvidenceAsOf,
			FencingToken:  awsCloudRuntimeDriftFixtureFencingToken,
			Candidates:    []model.Candidate{candidate},
			EvaluatedARNs: awsCloudRuntimeDriftFixtureARNs,
		}); err != nil {
			t.Fatalf("within-call N+1 WriteAWSCloudRuntimeDriftFindings() error = %v", err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	observations := collectHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds")
	maxObservations := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")

	if observations <= maxObservations {
		t.Fatalf(
			"within-call N+1 negative control: eshu_dp_postgres_query_duration_seconds observations = %d did "+
				"NOT exceed budget %d — budget is too loose to catch N+1 regressions or the negative control is "+
				"generating too few writes; tighten the budget or increase the N+1 fanout",
			observations, maxObservations,
		)
	}

	t.Logf(
		"within-call N+1 negative control passed: eshu_dp_postgres_query_duration_seconds observations = %d > "+
			"budget %d (N=%d candidates, scenario=%s)",
		observations, maxObservations, len(candidates), budget.Scenario,
	)
}
