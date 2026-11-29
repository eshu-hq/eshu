// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// fakeSweepSteps is a scripted sweep: one start, batches batches, one final.
// A batch whose budget is above failAbove aborts with SQLSTATE 57014 (or
// waits out the step deadline when hang is set) and leaves the cursor where
// it was, as a rolled-back batch transaction does.
type fakeSweepSteps struct {
	batches   int64
	failAbove int64
	hang      bool
	started   bool
	done      int64
	attempts  []int64
	committed []int64
}

func (f *fakeSweepSteps) step(ctx context.Context, budget int64) (winnersFullSweepOutcome, error) {
	if !f.started {
		f.started = true
		return winnersFullSweepOutcome{
			Step:  winnersFullSweepStepStarted,
			Sweep: winnersFullSweep{FullID: 1, Running: true},
		}, nil
	}
	if f.done == f.batches {
		return winnersFullSweepOutcome{
			Step:  winnersFullSweepStepFinished,
			Sweep: winnersFullSweep{FullID: 1, BatchesDone: f.done},
		}, nil
	}
	f.attempts = append(f.attempts, budget)
	if budget > f.failAbove {
		var err error = &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		if f.hang {
			<-ctx.Done()
			err = ctx.Err()
		}
		return winnersFullSweepOutcome{}, &winnersFullSweepBatchError{FullID: 1, Batch: f.done + 1, Err: err}
	}
	f.done++
	f.committed = append(f.committed, budget)
	return winnersFullSweepOutcome{
		Step:  winnersFullSweepStepBatch,
		Sweep: winnersFullSweep{FullID: 1, Running: true, BatchesDone: f.done, RangesDone: f.done == f.batches},
	}, nil
}

func newSweepLoop(t *testing.T, f *fakeSweepSteps, pinned int64) (winnersFullSweepLoop, *sdkmetric.ManualReader) {
	t.Helper()
	instruments, reader := newWakeMetrics(t)
	return winnersFullSweepLoop{
		step: f.step, pinned: pinned, deadline: winnersFullSweepStepDeadline,
		instruments: instruments, logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, reader
}

// sweepHalvings reads the budget halvings counter for cause.
func sweepHalvings(t *testing.T, reader *sdkmetric.ManualReader, cause string) int64 {
	t.Helper()
	return counterByAttr(t, reader, "eshu_dp_supply_chain_impact_winners_full_sweep_budget_halvings_total", "cause", cause)
}

// TestWinnersFullSweepLoopSlowStartsAtTheFloor pins the slow start: an
// unpinned call's first batch runs at WinnersFullSweepMinCopies, never at the
// maximum, and the budget grows only after committed batches.
func TestWinnersFullSweepLoopSlowStartsAtTheFloor(t *testing.T) {
	f := &fakeSweepSteps{batches: 4, failAbove: WinnersFullSweepMaxCopies}
	loop, _ := newSweepLoop(t, f, 0)
	if _, err := loop.run(context.Background()); err != nil {
		t.Fatalf("run = %v", err)
	}
	if f.attempts[0] != WinnersFullSweepMinCopies {
		t.Fatalf("first batch budget = %d, want the floor %d", f.attempts[0], WinnersFullSweepMinCopies)
	}
	for i := 1; i < len(f.committed); i++ {
		if f.committed[i] < f.committed[i-1] {
			t.Fatalf("fast batches shrank the budget: %v", f.committed)
		}
	}
}

// TestWinnersFullSweepLoopHalvesOnStatementTimeoutAndCommits is the round-3
// acceptance test: a step that fails 57014 above budget N makes the call
// commit every batch at or below N, retrying the same cursor, with no error.
func TestWinnersFullSweepLoopHalvesOnStatementTimeoutAndCommits(t *testing.T) {
	const n = 10000
	for _, pinned := range []int64{0, WinnersFullSweepMaxCopies} {
		f := &fakeSweepSteps{batches: 6, failAbove: n}
		loop, reader := newSweepLoop(t, f, pinned)
		if _, err := loop.run(context.Background()); err != nil {
			t.Fatalf("pinned %d: run = %v", pinned, err)
		}
		if f.done != f.batches {
			t.Fatalf("pinned %d: committed %d batches, want %d", pinned, f.done, f.batches)
		}
		for _, b := range f.committed {
			if b > n {
				t.Fatalf("pinned %d: committed a batch at %d, above N=%d: %v", pinned, b, n, f.committed)
			}
		}
		if got := sweepHalvings(t, reader, telemetry.SupplyChainImpactWinnersFullSweepHalvingStatementTimeout); got < 1 {
			t.Fatalf("pinned %d: halvings = %d, want at least one", pinned, got)
		}
	}
}

// TestWinnersFullSweepLoopErrorsAtTheFloor pins the floor: a batch that
// always times out errors after exactly ceil(log2(max/floor)) = 5 halvings
// from the maximum, and the error keeps the statement_timeout class.
func TestWinnersFullSweepLoopErrorsAtTheFloor(t *testing.T) {
	f := &fakeSweepSteps{batches: 3, failAbove: 0}
	loop, reader := newSweepLoop(t, f, WinnersFullSweepMaxCopies)
	_, err := loop.run(context.Background())
	if err == nil {
		t.Fatalf("an always-failing batch returned no error")
	}
	if winnersResweepTimeoutClass(err) != "statement_timeout" || !strings.Contains(err.Error(), "failure class statement_timeout") {
		t.Fatalf("error class = %q, want statement_timeout: %v", winnersResweepTimeoutClass(err), err)
	}
	want := []int64{50000, 25000, 12500, 6250, 3125, WinnersFullSweepMinCopies}
	if len(f.attempts) != len(want) {
		t.Fatalf("attempts = %v, want %v", f.attempts, want)
	}
	for i := range want {
		if f.attempts[i] != want[i] {
			t.Fatalf("attempts = %v, want %v", f.attempts, want)
		}
	}
	if got := sweepHalvings(t, reader, telemetry.SupplyChainImpactWinnersFullSweepHalvingStatementTimeout); got != 5 {
		t.Fatalf("halvings = %d, want 5", got)
	}
}

// TestWinnersFullSweepLoopHalvesOnStepDeadline pins the per-step transaction
// deadline: a batch that outlives it halves and retries like a 57014.
func TestWinnersFullSweepLoopHalvesOnStepDeadline(t *testing.T) {
	f := &fakeSweepSteps{batches: 2, failAbove: WinnersFullSweepMinCopies, hang: true}
	loop, reader := newSweepLoop(t, f, 2*WinnersFullSweepMinCopies)
	loop.deadline = 20 * time.Millisecond
	// The call's own bound: without the step deadline the hanging batch
	// ends only here, and the parent cancellation is never retried.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := loop.run(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := sweepHalvings(t, reader, telemetry.SupplyChainImpactWinnersFullSweepHalvingStepDeadline); got != 1 {
		t.Fatalf("step_deadline halvings = %d, want 1", got)
	}
}

// TestWinnersFullSweepLoopDeadlineAtTheFloorIsAStatementTimeout pins the
// floor for the deadline cause: the call errors with the statement_timeout
// failure class and names the step_deadline cause.
func TestWinnersFullSweepLoopDeadlineAtTheFloorIsAStatementTimeout(t *testing.T) {
	f := &fakeSweepSteps{batches: 1, failAbove: 0, hang: true}
	loop, _ := newSweepLoop(t, f, WinnersFullSweepMinCopies)
	loop.deadline = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := loop.run(ctx)
	if err == nil || !strings.Contains(err.Error(), "failure class statement_timeout, cause step_deadline") {
		t.Fatalf("err = %v, want the statement_timeout class with the step_deadline cause", err)
	}
	if len(f.attempts) != 1 {
		t.Fatalf("attempts = %v, want one at the floor", f.attempts)
	}
}

// TestWinnersFullSweepLoopDoesNotRetryOtherFailures pins what is not a batch
// abort: a 57014 from a start or final step, another batch error, and a
// cancelled call all return at once with no halving.
func TestWinnersFullSweepLoopDoesNotRetryOtherFailures(t *testing.T) {
	timeout := &pgconn.PgError{Code: "57014"}
	cases := map[string]error{
		"start step timeout": timeout,
		"batch sql error":    &winnersFullSweepBatchError{Err: &pgconn.PgError{Code: "23505"}},
	}
	for name, stepErr := range cases {
		calls := 0
		instruments, reader := newWakeMetrics(t)
		loop := winnersFullSweepLoop{
			step: func(context.Context, int64) (winnersFullSweepOutcome, error) {
				calls++
				return winnersFullSweepOutcome{}, stepErr
			},
			pinned: WinnersFullSweepMaxCopies, deadline: time.Second, instruments: instruments,
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		if _, err := loop.run(context.Background()); !errors.Is(err, stepErr) {
			t.Fatalf("%s: err = %v, want the step error", name, err)
		}
		if calls != 1 {
			t.Fatalf("%s: step ran %d times, want 1", name, calls)
		}
		for _, cause := range []string{telemetry.SupplyChainImpactWinnersFullSweepHalvingStatementTimeout, telemetry.SupplyChainImpactWinnersFullSweepHalvingStepDeadline} {
			if got := sweepHalvings(t, reader, cause); got != 0 {
				t.Fatalf("%s: %s halvings = %d, want 0", name, cause, got)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	loop := winnersFullSweepLoop{
		step: func(context.Context, int64) (winnersFullSweepOutcome, error) {
			calls++
			cancel()
			return winnersFullSweepOutcome{}, &winnersFullSweepBatchError{Err: context.Canceled}
		},
		pinned: WinnersFullSweepMaxCopies, deadline: time.Second,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if _, err := loop.run(ctx); err == nil || calls != 1 {
		t.Fatalf("cancelled call: err = %v after %d steps, want an error after 1", err, calls)
	}
}

// TestWinnersFullSweepLoopRecordsProgressGauges pins the sweep-row gauges:
// running with the committed batch count after a batch, and 0 after the
// finish.
func TestWinnersFullSweepLoopRecordsProgressGauges(t *testing.T) {
	f := &fakeSweepSteps{batches: 2, failAbove: WinnersFullSweepMaxCopies}
	loop, reader := newSweepLoop(t, f, 0)
	if _, err := loop.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := sweepGauge(t, reader, "eshu_dp_supply_chain_impact_winners_full_sweep_in_progress"); got != 0 {
		t.Fatalf("in_progress after finish = %d, want 0", got)
	}
	if got := sweepGauge(t, reader, "eshu_dp_supply_chain_impact_winners_full_sweep_batches_done"); got != 0 {
		t.Fatalf("batches_done after finish = %d, want 0", got)
	}
	loop.instruments.RecordSupplyChainImpactWinnersFullSweepProgress(context.Background(), true, 7, 9000)
	if got := sweepGauge(t, reader, "eshu_dp_supply_chain_impact_winners_full_sweep_copies_scanned"); got != 9000 {
		t.Fatalf("copies_scanned = %d, want 9000", got)
	}
}

// sweepGauge reads one int64 gauge's last value.
func sweepGauge(t *testing.T, reader *sdkmetric.ManualReader, name string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if g, ok := m.Data.(metricdata.Gauge[int64]); ok && m.Name == name && len(g.DataPoints) > 0 {
				return g.DataPoints[len(g.DataPoints)-1].Value
			}
		}
	}
	t.Fatalf("gauge %s not recorded", name)
	return 0
}

// TestWinnersFullSweepLoopDoesNotHalveOnParentCancellation pins review P3-2:
// a batch whose 57014 comes from the caller's own cancellation (shutdown) is
// the call's error, never a budget halving: no retry, no halving count.
func TestWinnersFullSweepLoopDoesNotHalveOnParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	instruments, reader := newWakeMetrics(t)
	calls := 0
	loop := winnersFullSweepLoop{
		step: func(context.Context, int64) (winnersFullSweepOutcome, error) {
			calls++
			cancel()
			return winnersFullSweepOutcome{}, &winnersFullSweepBatchError{
				FullID: 1, Batch: 1,
				Err: &pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"},
			}
		},
		pinned: 4 * WinnersFullSweepMinCopies, deadline: winnersFullSweepStepDeadline,
		instruments: instruments, logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if _, err := loop.run(ctx); err == nil {
		t.Fatal("run = nil error, want the cancelled batch's error")
	}
	if calls != 1 {
		t.Fatalf("steps = %d, want 1 (no retry after the caller cancelled)", calls)
	}
	if n := sweepHalvings(t, reader, telemetry.SupplyChainImpactWinnersFullSweepHalvingStatementTimeout); n != 0 {
		t.Fatalf("halvings = %d, want 0 for a parent cancellation", n)
	}
}
