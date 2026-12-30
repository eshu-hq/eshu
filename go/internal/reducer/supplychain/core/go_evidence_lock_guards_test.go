// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	sctestutil "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func narrowTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return inst, reader
}

func goReachabilityRepositoryFact(repositoryID string) facts.Envelope {
	return sctestutil.PackageConsumptionFactWithRange("fact:11327:"+repositoryID, goCrossScopeTestPackage, repositoryID, "v1.0.0")
}

func goEvidenceWrite(pairs ...GoEvidenceGeneration) SupplyChainImpactWrite {
	write := retractTestWrite()
	write.GoEvidence = pairs
	return write
}

// pairsLoader is a loader with the pairs seam: it resolves two of the three go scopes
// the filter names and returns evidence for both.
type pairsLoader struct {
	goCrossScopeBackedLoader
	resolved GoReachabilityEvidence
}

func (l *pairsLoader) ListActiveGoReachabilityEvidence(
	_ context.Context,
	filter GoReachabilityFactFilter,
) ([]facts.Envelope, []GoEvidenceGeneration, error) {
	l.goFilters = append(l.goFilters, filter)
	return l.resolved.Facts, l.resolved.Generations, nil
}

// TestGoEvidenceLoadReturnsExactlyTheResolvedPairs pins ruling 4.7 at the handler:
// three repositories asked, two resolved, the pass carries two pairs to the writer
// and the writer locks and rechecks those two.
func TestGoEvidenceLoadReturnsExactlyTheResolvedPairs(t *testing.T) {
	t.Parallel()

	resolved := GoReachabilityEvidence{Generations: []GoEvidenceGeneration{
		{ScopeID: "go-reachability://repository:r_2", GenerationID: "gen-2"},
		{ScopeID: "go-reachability://repository:r_1", GenerationID: "gen-1"},
	}}
	loader := &pairsLoader{resolved: resolved}
	handler := SupplyChainImpactHandler{FactLoader: loader}
	envelopes := []facts.Envelope{
		goReachabilityRepositoryFact("r_1"), goReachabilityRepositoryFact("r_2"), goReachabilityRepositoryFact("r_3"),
	}
	loaded, err := handler.loadGoReachabilityEvidence(context.Background(), envelopes)
	if err != nil {
		t.Fatalf("loadGoReachabilityEvidence() error = %v", err)
	}
	if len(loader.goFilters) != 1 || len(loader.goFilters[0].RepositoryIDs) != 3 {
		t.Fatalf("filters = %+v, want one load asking about three repositories", loader.goFilters)
	}
	if !slices.Equal(loaded.Generations, resolved.Generations) {
		t.Fatalf("pairs = %v, want exactly the loader's two resolved pairs", loaded.Generations)
	}
	write := handler.impactWrite(reducercontract.Intent{}, nil, evidence.SupplyChainImpactLoadedEvidence{GoEvidence: loaded.Generations}, 1)
	if !slices.Equal(write.GoEvidence, resolved.Generations) {
		t.Fatalf("write.GoEvidence = %v, want the loader's pairs", write.GoEvidence)
	}
	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	beginner.state.goEvidenceCurrent = 2
	write.FencingToken = 1
	write.ScopeID, write.GenerationID = "scope", "gen"
	if _, err := (PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write); err != nil {
		t.Fatalf("write error = %v", err)
	}
	var locks int
	for _, call := range beginner.state.all {
		if call.Query == SupplyChainImpactGoEvidenceSharedLockQuery {
			locks++
		}
		if call.Query == writer.SupplyChainImpactGoEvidenceRecheckQuery && len(call.Args[0].([]string)) != 2 {
			t.Fatalf("recheck covers %v, want the two resolved pairs", call.Args[0])
		}
	}
	if locks != 2 {
		t.Fatalf("shared locks = %d, want 2", locks)
	}
}

// factsOnlyGoLoader has the fact-only Go seam and not the pairs seam.
type factsOnlyGoLoader struct{}

func (factsOnlyGoLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func (factsOnlyGoLoader) ListActiveGoReachabilityFacts(context.Context, GoReachabilityFactFilter) ([]facts.Envelope, error) {
	return []facts.Envelope{}, nil
}

// TestGoEvidenceFactsOnlyLoaderFailsClosed pins that a loader that cannot report the go
// scopes it resolved fails the pass: a resolved scope with zero facts would otherwise be
// neither locked nor rechecked.
func TestGoEvidenceFactsOnlyLoaderFailsClosed(t *testing.T) {
	t.Parallel()

	_, err := (SupplyChainImpactHandler{FactLoader: factsOnlyGoLoader{}}).loadGoReachabilityEvidence(
		context.Background(), []facts.Envelope{goReachabilityRepositoryFact("r_1")})
	if err == nil {
		t.Fatal("loadGoReachabilityEvidence() error = nil, want it to fail closed for a facts-only loader")
	}
}

type goEvidenceFailingImpactWriter struct{ err error }

func (w goEvidenceFailingImpactWriter) WriteSupplyChainImpactFindings(context.Context, SupplyChainImpactWrite) (SupplyChainImpactWriteResult, error) {
	return SupplyChainImpactWriteResult{}, w.err
}

// TestHandlerCountsAGoEvidenceRecheckAbortByReason pins the abort counter (#11327):
// the typed refusal counts once under its closed reason, and any other writer error
// counts nothing.
func TestHandlerCountsAGoEvidenceRecheckAbortByReason(t *testing.T) {
	t.Parallel()

	inst, reader := narrowTestInstruments(t)
	count := func(err error) {
		handler := SupplyChainImpactHandler{Writer: goEvidenceFailingImpactWriter{err: err}, Instruments: inst}
		if _, got := handler.writeFindingsWithSuppressionDiff(context.Background(), reducercontract.Intent{}, evidence.SupplyChainImpactLoadedEvidence{}, SupplyChainImpactWrite{}); got == nil {
			t.Fatal("write error was swallowed")
		}
	}
	count(&SupplyChainImpactGoEvidenceChangedError{Cause: GoEvidenceCauseGenerationChanged})
	count(&SupplyChainImpactGoEvidenceChangedError{Cause: GoEvidenceCauseLockTimeout, Err: errors.New("55P03")})
	count(errors.New("some other writer failure"))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	got := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_go_evidence_recheck_aborts_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				reason, _ := point.Attributes.Value("reason")
				got[reason.AsString()] += point.Value
			}
		}
	}
	if got[GoEvidenceCauseGenerationChanged] != 1 || got[GoEvidenceCauseLockTimeout] != 1 || len(got) != 2 {
		t.Fatalf("aborts = %v, want one generation_changed and one lock_timeout", got)
	}
}

// TestWriteFailsLoudWhenTheWriteTransactionIsNotReadCommitted pins the isolation guard
// (#11327, ruling 1.4): the recheck is only safe under READ COMMITTED, because under
// REPEATABLE READ the snapshot is taken before the lock wait and the recheck would
// silently pass. A transaction that reports another level fails with a plain error,
// never the non-counting class, so the misconfiguration is loud. Production opens the
// write transaction through SQLDB.Begin, which calls BeginTx with nil options: the
// server's default_transaction_isolation, read committed unless an operator changed it.
func TestWriteFailsLoudWhenTheWriteTransactionIsNotReadCommitted(t *testing.T) {
	t.Parallel()

	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	beginner.state.goEvidenceCurrent = 1
	beginner.state.goEvidenceIsolation = "repeatable read"
	_, err := (PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(),
		goEvidenceWrite(GoEvidenceGeneration{ScopeID: "go-reachability://repository:r_a", GenerationID: "gen-a"}))
	if err == nil {
		t.Fatal("a repeatable-read write transaction passed the recheck")
	}
	var changed *SupplyChainImpactGoEvidenceChangedError
	if errors.As(err, &changed) {
		t.Fatalf("error = %v, want a plain counting error, not the non-counting class", err)
	}
	if beginner.state.commits != 0 {
		t.Fatalf("commits = %d, want a rollback", beginner.state.commits)
	}
}

// slowOwedMarker is an owed marker that takes a fixed time, as a marker waiting on its
// work-item row would.
type slowOwedMarker struct{ spend time.Duration }

func (m slowOwedMarker) RecordFanOutOwed(context.Context, factwrite.Execer) error {
	time.Sleep(m.spend)
	return nil
}

// TestLockWaitHistogramIncludesTheOwedMarker pins ruling 2.5 of the marker ruling: the
// lock-wait histogram observes the time from the first shared lock through the owed
// marker, so a fence timeout behind a stalled marker can be explained, and the write-tx
// histogram records the pass as committed.
func TestLockWaitHistogramIncludesTheOwedMarker(t *testing.T) {
	t.Parallel()

	inst, reader := narrowTestInstruments(t)
	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	beginner.state.goEvidenceCurrent = 1
	write := goEvidenceWrite(GoEvidenceGeneration{ScopeID: "go-reachability://repository:r_a", GenerationID: "gen-a"})
	write.Owed = slowOwedMarker{spend: 60 * time.Millisecond}
	if _, err := (PostgresSupplyChainImpactWriter{DB: beginner, Instruments: inst}).WriteSupplyChainImpactFindings(context.Background(), write); err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var lockWaitSum float64
	var lockWaitCount uint64
	committed := uint64(0)
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_supply_chain_impact_go_evidence_lock_wait_seconds":
				for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					lockWaitSum += point.Sum
					lockWaitCount += point.Count
				}
			case "eshu_dp_supply_chain_impact_write_tx_duration_seconds":
				for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					if outcome, _ := point.Attributes.Value("outcome"); outcome.AsString() == "committed" {
						committed += point.Count
					}
				}
			}
		}
	}
	if lockWaitCount != 1 || lockWaitSum < 0.06 {
		t.Fatalf("lock-wait observations = %d sum = %.3fs, want one observation of at least the marker's 60 ms", lockWaitCount, lockWaitSum)
	}
	if committed != 1 {
		t.Fatalf("committed write-tx observations = %d, want 1", committed)
	}
}

// TestGenuineFailureOfTheClosingStatementsIsNotTheTypedClass pins that a database error
// from the recheck or the shared lock that is not a lock timeout comes back as a plain
// error, so the queue counts it (a permission or syntax failure must not retry forever
// as a free deferral).
func TestGenuineFailureOfTheClosingStatementsIsNotTheTypedClass(t *testing.T) {
	t.Parallel()

	for name, failOn := range map[string]string{
		"recheck": writer.SupplyChainImpactGoEvidenceRecheckQuery,
		"lock":    SupplyChainImpactGoEvidenceSharedLockQuery,
	} {
		beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
		beginner.state.goEvidenceCurrent = 1
		beginner.state.failOn = failOn
		write := goEvidenceWrite(GoEvidenceGeneration{ScopeID: "go-reachability://repository:r_a", GenerationID: "gen-a"})
		_, err := (PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write)
		var changed *SupplyChainImpactGoEvidenceChangedError
		if err == nil || errors.As(err, &changed) {
			t.Fatalf("%s failure = %v, want a plain error the queue counts", name, err)
		}
		if got := writer.WriteTxOutcomeLabel(err); got != "rolled_back" {
			t.Fatalf("%s failure outcome = %q, want rolled_back", name, got)
		}
	}
}

// TestPreLockStatementViolationSeededTable is the seeded RED/GREEN table of the one pre-lock
// classifier (arbiter ruling of 2026-11-24, plain reads). GREEN variants are the production
// suppression candidate read and plain reads; RED variants are derived from that production
// constant by appending each locking clause, plus writes, table locks and the scope-table
// cases.
func TestPreLockStatementViolationSeededTable(t *testing.T) {
	t.Parallel()

	candidates := writer.SelectSuppressionCandidatesQuery
	for name, tc := range map[string]struct {
		statement string
		want      bool
	}{
		"production candidate read":         {candidates, false},
		"plain queue read":                  {"SELECT 1 FROM fact_work_items WHERE stage = 'reducer'", false},
		"scope pointer read":                {"SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1", false},
		"scope generation join read":        {"SELECT 1 FROM scope_generations AS g JOIN ingestion_scopes AS s ON s.scope_id = g.scope_id", false},
		"fact insert":                       {"INSERT INTO fact_records (fact_id) VALUES ($1)", false},
		"candidates FOR UPDATE":             {candidates + " FOR UPDATE", true},
		"candidates FOR NO KEY UPDATE OF w": {candidates + " FOR NO KEY UPDATE OF w", true},
		"candidates FOR SHARE":              {candidates + " FOR SHARE", true},
		"candidates FOR KEY SHARE":          {candidates + " FOR KEY SHARE", true},
		"candidates FOR UPDATE SKIP LOCKED": {candidates + " FOR UPDATE SKIP LOCKED", true},
		"data-modifying CTE over the queue": {"WITH m AS (UPDATE fact_work_items SET status = 'x' RETURNING 1) SELECT 1 FROM m", true},
		"insert into the queue":             {"INSERT INTO fact_work_items (work_item_id) VALUES ($1)", true},
		"delete from the queue":             {"DELETE FROM fact_work_items WHERE work_item_id = $1", true},
		"queue table lock":                  {"LOCK TABLE fact_work_items IN EXCLUSIVE MODE", true},
		"scope row update":                  {"UPDATE ingestion_scopes SET status = 'x' WHERE scope_id = $1", true},
		"generation insert":                 {"INSERT INTO scope_generations (generation_id) VALUES ($1)", true},
		"generation row lock":               {"SELECT 1 FROM scope_generations WHERE scope_id = $1 FOR UPDATE", true},
		"scope row share lock":              {"SELECT 1 FROM ingestion_scopes WHERE scope_id = $1 FOR SHARE", true},
		"scope row delete":                  {"DELETE FROM ingestion_scopes WHERE scope_id = $1", true},
	} {
		if got := SupplyChainImpactPreLockStatementViolation(tc.statement) != ""; got != tc.want {
			t.Errorf("%s: violation = %v, want %v", name, got, tc.want)
		}
	}
}
