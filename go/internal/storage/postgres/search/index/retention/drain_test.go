// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

var testGeneration = Generation{ScopeID: "scope-a", GenerationID: "gen-old"}

// scriptByTable answers the try lock with true and each table's batches from
// its own queue, so a test scripts the terms and documents walks apart.
func scriptByTable(terms, documents [][][]any) func(string, []any) ([][]any, error) {
	return func(query string, _ []any) ([][]any, error) {
		switch {
		case isTryLock(query):
			return [][]any{{true}}, nil
		case isGenerationLock(query):
			return [][]any{{true, true}}, nil
		case isHeldProbe(query):
			return [][]any{{false}}, nil
		case isTermsBatch(query):
			next := terms[0]
			terms = terms[1:]
			return next, nil
		case isDocumentsBatch(query):
			next := documents[0]
			documents = documents[1:]
			return next, nil
		}
		return nil, errors.New("unexpected statement: " + query)
	}
}

func TestDrainWalksKeysetThenSweepsUntilAFromStartPageIsEmpty(t *testing.T) {
	var cursors [][2]string
	terms := [][][]any{
		page(true, BatchRows, BatchRows, "k1", "d1"), // full page: advance to (k1, d1)
		page(true, 5, 5, "k9", "d9"),                 // short page: re-sweep from the start
		page(true, 0, 0, "", ""),                     // from-start page empty: drained
	}
	documents := [][][]any{page(true, 0, 0, "", "")}
	answer := scriptByTable(terms, documents)
	database := &scriptedDB{answer: func(query string, args []any) ([][]any, error) {
		if isTermsBatch(query) {
			cursors = append(cursors, [2]string{args[2].(string), args[3].(string)})
		}
		return answer(query, args)
	}}
	budget := &Budget{RowCap: 1 << 40}
	report, err := Drain(context.Background(), database, testGeneration, budget)
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if !report.Drained() || report.TermsDeleted != BatchRows+5 || report.DocumentsDeleted != 0 {
		t.Fatalf("report = %+v, want drained with %d terms deleted", report, BatchRows+5)
	}
	want := [][2]string{{"", ""}, {"k1", "d1"}, {"", ""}}
	if len(cursors) != len(want) {
		t.Fatalf("terms cursors = %v, want %v", cursors, want)
	}
	for i := range want {
		if cursors[i] != want[i] {
			t.Fatalf("terms cursor %d = %v, want %v (keyset, then a from-start re-sweep)", i, cursors[i], want[i])
		}
	}
	if report.Batches != 4 || budget.Batches() != 4 || database.commits != 4 {
		t.Fatalf("batches = %d, budget = %d, commits = %d, want 4 each", report.Batches, budget.Batches(), database.commits)
	}
}

// TestDrainResweepRemovesARowInsertedBehindTheCursor: a row that lands behind
// the keyset cursor is found by the from-start re-sweep, which repeats until
// a from-start page comes back empty.
func TestDrainResweepRemovesARowInsertedBehindTheCursor(t *testing.T) {
	terms := [][][]any{
		page(true, 3, 3, "k3", "d3"), // short first page
		page(true, 1, 1, "k0", "d0"), // re-sweep finds the late row
		page(true, 0, 0, "", ""),     // confirmed empty
	}
	database := &scriptedDB{answer: scriptByTable(terms, [][][]any{page(true, 0, 0, "", "")})}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if !report.Drained() || report.TermsDeleted != 4 {
		t.Fatalf("report = %+v, want drained with the late row deleted", report)
	}
	if report.SweepDuration <= 0 {
		t.Fatalf("SweepDuration = %v, want the re-sweep timed apart from the keyset walk", report.SweepDuration)
	}
}

func TestDrainEndsOnABusyLockWithoutRunningABatch(t *testing.T) {
	database := &scriptedDB{answer: func(query string, _ []any) ([][]any, error) {
		if isTryLock(query) {
			return [][]any{{false}}, nil
		}
		return nil, errors.New("batch must not run without the lock: " + query)
	}}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if report.Outcome != OutcomeLockBusy || report.Drained() || database.commits != 0 || database.rollbacks != 1 {
		t.Fatalf("report = %+v commits = %d rollbacks = %d, want lock busy, rolled back", report, database.commits, database.rollbacks)
	}
}

func TestDrainEndsOnAnIneligibleGeneration(t *testing.T) {
	database := &scriptedDB{answer: scriptByTable([][][]any{page(false, 0, 0, "", "")}, nil)}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if report.Outcome != OutcomeIneligible || database.commits != 0 {
		t.Fatalf("report = %+v commits = %d, want ineligible and nothing committed", report, database.commits)
	}
}

func TestDrainYieldsOnLockTimeoutAndDeadlock(t *testing.T) {
	for _, code := range []string{"55P03", "40P01"} {
		database := &scriptedDB{answer: func(query string, _ []any) ([][]any, error) {
			if isTryLock(query) {
				return [][]any{{true}}, nil
			}
			return nil, &pgconn.PgError{Code: code}
		}}
		report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
		if err != nil {
			t.Fatalf("%s: Drain() error = %v, want a yield outcome", code, err)
		}
		if report.Outcome != OutcomeLockYield || database.commits != 0 {
			t.Fatalf("%s: report = %+v commits = %d, want lock yield", code, report, database.commits)
		}
	}
}

func TestDrainReturnsOtherBatchErrors(t *testing.T) {
	database := &scriptedDB{answer: func(query string, _ []any) ([][]any, error) {
		if isTryLock(query) {
			return [][]any{{true}}, nil
		}
		return nil, &pgconn.PgError{Code: "42P01"}
	}}
	if _, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40}); err == nil {
		t.Fatal("Drain() error = nil, want the batch error")
	}
}

func TestDrainStopsWhenAPageDeletesNothing(t *testing.T) {
	database := &scriptedDB{answer: scriptByTable([][][]any{page(true, 3, 0, "k", "d")}, nil)}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if report.Outcome != OutcomeStalled {
		t.Fatalf("Outcome = %q, want %q", report.Outcome, OutcomeStalled)
	}
}

// TestDrainRunsOneBatchThenHonorsTheBudget: the first batch of a pass always
// runs, then the row cap or the deadline stops the drain undrained.
func TestDrainRunsOneBatchThenHonorsTheBudget(t *testing.T) {
	for name, budget := range map[string]*Budget{
		"row cap":  {RowCap: 1},
		"deadline": {RowCap: 1 << 40, Deadline: time.Now().Add(-time.Hour)},
	} {
		database := &scriptedDB{answer: scriptByTable([][][]any{page(true, BatchRows, BatchRows, "k", "d")}, nil)}
		report, err := Drain(context.Background(), database, testGeneration, budget)
		if err != nil {
			t.Fatalf("%s: Drain() error = %v", name, err)
		}
		if report.Outcome != OutcomeBudget || report.Batches != 1 || report.TermsDeleted != BatchRows {
			t.Fatalf("%s: report = %+v, want one batch then budget_exhausted", name, report)
		}
	}
}

// TestDrainHonorsCancellationBetweenBatches cancels after the first committed
// batch; the drain returns the error before starting another.
func TestDrainHonorsCancellationBetweenBatches(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	database := &scriptedDB{answer: scriptByTable([][][]any{
		page(true, BatchRows, BatchRows, "k", "d"),
		page(true, BatchRows, BatchRows, "k2", "d2"),
	}, nil)}
	budget := &Budget{RowCap: 1 << 40, afterBatch: cancel}
	report, err := Drain(ctx, database, testGeneration, budget)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Drain() error = %v, want context.Canceled", err)
	}
	if report.Batches != 1 || report.TermsDeleted != BatchRows || report.Drained() {
		t.Fatalf("report = %+v, want one committed batch and not drained", report)
	}
}

// TestPassDrainsOldestFirstAndLeavesTheRestUndrained: once the budget is
// spent, the pass attempts no further generation and none of them counts as
// drained.
func TestPassDrainsOldestFirstAndLeavesTheRestUndrained(t *testing.T) {
	database := &scriptedDB{answer: scriptByTable(
		[][][]any{page(true, BatchRows, BatchRows, "k", "d")}, nil)}
	pass := NewPass(1, time.Time{}, nil)
	older := Generation{ScopeID: "scope-a", GenerationID: "gen-older"}
	newer := Generation{ScopeID: "scope-a", GenerationID: "gen-newer"}
	if err := pass.Run(context.Background(), database, []Generation{older, newer}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !pass.Ran() || pass.Drained(older.GenerationID) || pass.Drained(newer.GenerationID) {
		t.Fatal("want the pass to run and neither generation drained")
	}
	if _, attempted := pass.Report(newer.GenerationID); attempted {
		t.Fatal("newer generation was attempted after the budget ran out")
	}
	terms, documents, batches, _, _ := pass.Totals()
	if terms != BatchRows || documents != 0 || batches != 1 {
		t.Fatalf("Totals() = %d terms, %d documents, %d batches, want %d, 0, 1", terms, documents, batches, BatchRows)
	}
}

func TestBudgetExhausted(t *testing.T) {
	now := time.Now()
	if (&Budget{}).Exhausted(now) {
		t.Fatal("a budget with no batch yet must allow the first batch")
	}
	spent := &Budget{RowCap: 10, rows: 10, batches: 1}
	if !spent.Exhausted(now) {
		t.Fatal("rows at the cap must exhaust the budget")
	}
	late := &Budget{RowCap: 10, batches: 1, Deadline: now}
	if !late.Exhausted(now) {
		t.Fatal("reaching the deadline must exhaust the budget")
	}
	open := &Budget{RowCap: 10, rows: 9, batches: 1, Deadline: now.Add(time.Minute)}
	if open.Exhausted(now) {
		t.Fatal("rows under the cap before the deadline must not exhaust the budget")
	}
}

// TestDrainCountsOnlyCommittedBatches pins #8276 review thread A: Batches
// (and so SearchIndexBatches and the search_index_batches histogram) counts
// the batch transactions that committed. A busy lock, an ineligible
// generation or a lock yield rolls back and is not counted, but it still
// spends the pass's first-batch allowance, so a pass past its deadline does
// not try one generation after another.
func TestDrainCountsOnlyCommittedBatches(t *testing.T) {
	busy := func(query string, _ []any) ([][]any, error) {
		if isTryLock(query) {
			return [][]any{{false}}, nil
		}
		return nil, errors.New("unexpected statement: " + query)
	}
	yield := func(query string, _ []any) ([][]any, error) {
		if isTryLock(query) {
			return [][]any{{true}}, nil
		}
		return nil, &pgconn.PgError{Code: "55P03"}
	}
	committedThenYield := func() func(string, []any) ([][]any, error) {
		terms := 0
		return func(query string, _ []any) ([][]any, error) {
			switch {
			case isTryLock(query):
				return [][]any{{true}}, nil
			case isGenerationLock(query):
				return [][]any{{true, true}}, nil
			case isTermsBatch(query) && terms == 0:
				terms++
				return page(true, BatchRows, BatchRows, "a", "b"), nil
			}
			return nil, &pgconn.PgError{Code: "40P01"}
		}
	}
	for _, tc := range []struct {
		name    string
		answer  func(string, []any) ([][]any, error)
		outcome Outcome
		want    int
	}{
		{"lock-busy", busy, OutcomeLockBusy, 0},
		{"ineligible", scriptByTable([][][]any{page(false, 0, 0, "", "")}, nil), OutcomeIneligible, 0},
		{"lock-yield", yield, OutcomeLockYield, 0},
		{"one-commit-then-yield", committedThenYield(), OutcomeLockYield, 1},
	} {
		database := &scriptedDB{answer: tc.answer}
		budget := &Budget{RowCap: 1 << 40}
		report, err := Drain(context.Background(), database, testGeneration, budget)
		if err != nil {
			t.Fatalf("%s: Drain() error = %v", tc.name, err)
		}
		if report.Outcome != tc.outcome || report.Batches != tc.want || budget.Batches() != tc.want || database.commits != tc.want {
			t.Fatalf("%s: outcome %s, report batches %d, budget batches %d, commits %d; want %s and %d committed",
				tc.name, report.Outcome, report.Batches, budget.Batches(), database.commits, tc.outcome, tc.want)
		}
	}

	late := &Budget{RowCap: 1 << 40, Deadline: time.Now().Add(-time.Second)}
	if report, err := Drain(context.Background(), &scriptedDB{answer: busy}, testGeneration, late); err != nil || report.Outcome != OutcomeLockBusy {
		t.Fatalf("first attempt past the deadline: report %+v err %v, want one busy attempt", report, err)
	}
	report, err := Drain(context.Background(), &scriptedDB{answer: busy}, Generation{ScopeID: "scope-b", GenerationID: "gen-b"}, late)
	if err != nil || report.Outcome != OutcomeBudget {
		t.Fatalf("second generation past the deadline: report %+v err %v, want budget exhausted by the rolled-back attempt", report, err)
	}
}

// heldScript answers terms batches from the queue and every held probe on
// the terms table with held, so a test can stage rows another session holds
// (#10855). Documents batches must not run: a held terms table ends the drain.
func heldScript(terms [][][]any, held bool) func(string, []any) ([][]any, error) {
	base := scriptByTable(terms, nil)
	return func(query string, args []any) ([][]any, error) {
		if isHeldProbe(query) {
			return [][]any{{held}}, nil
		}
		return base(query, args)
	}
}

// TestDrainEndsRowsHeldInsteadOfDrainedWhenRowsAreSkipped pins the #10855
// held-vs-drained distinction: with FOR UPDATE SKIP LOCKED a from-start page
// comes back empty both when the table is drained and when another session
// holds every remaining row. Only the lock-free probe tells them apart; a
// held table must end rows_held (retried next pass), never drained, or the
// prune would admit a generation whose rows are still there.
func TestDrainEndsRowsHeldInsteadOfDrainedWhenRowsAreSkipped(t *testing.T) {
	for _, tc := range []struct {
		name    string
		terms   [][][]any
		deleted int64
	}{
		{"empty page, rows held", [][][]any{page(true, 0, 0, "", "")}, 0},
		{"short page deletes the free rows, rest held", [][][]any{page(true, 5, 5, "k5", "d5")}, 5},
	} {
		database := &scriptedDB{answer: heldScript(tc.terms, true)}
		report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
		if err != nil {
			t.Fatalf("%s: Drain() error = %v", tc.name, err)
		}
		if report.Outcome != OutcomeRowsHeld || report.Drained() {
			t.Fatalf("%s: report = %+v, want rows_held and not drained", tc.name, report)
		}
		if report.TermsDeleted != tc.deleted || database.commits != 1 {
			t.Fatalf("%s: deleted %d in %d commits, want %d in 1 (free rows still commit)", tc.name, report.TermsDeleted, database.commits, tc.deleted)
		}
	}
}

// TestDrainEndsRowsHeldWhenTheGenerationRowIsHeld pins the other #10855
// wait-free edge: the generation row's key-share lock is taken before any
// search row, so a generation row another transaction holds exclusively (a
// purge deleting it) ends the drain rows_held with no batch statement run
// and nothing committed — the batch never holds search rows while waiting
// for the generation row, which is the order that deadlocked the purge.
func TestDrainEndsRowsHeldWhenTheGenerationRowIsHeld(t *testing.T) {
	database := &scriptedDB{answer: func(query string, _ []any) ([][]any, error) {
		switch {
		case isTryLock(query):
			return [][]any{{true}}, nil
		case isGenerationLock(query):
			return [][]any{{true, false}}, nil
		}
		return nil, errors.New("batch must not run while the generation row is held: " + query)
	}}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if report.Outcome != OutcomeRowsHeld || report.Rows() != 0 || database.commits != 0 {
		t.Fatalf("report = %+v commits = %d, want rows_held with nothing committed", report, database.commits)
	}
}

// probeScript answers terms/documents batches from their queues and held
// probes from probes in order, so a test can stage a trailing page that is
// empty at the cursor while rows behind it are held.
func probeScript(terms, documents [][][]any, probes []bool) func(string, []any) ([][]any, error) {
	base := scriptByTable(terms, documents)
	return func(query string, args []any) ([][]any, error) {
		if isHeldProbe(query) {
			next := probes[0]
			probes = probes[1:]
			return [][]any{{next}}, nil
		}
		return base(query, args)
	}
}

// TestDrainResweepsAfterEmptyTrailingPageAndFindsHeldRows pins the empty
// trailing page after a full page: selected == 0 at a non-start cursor is
// not a stall, so the walk re-sweeps from the start, where the held probe
// finds the rows another session holds behind the cursor.
func TestDrainResweepsAfterEmptyTrailingPageAndFindsHeldRows(t *testing.T) {
	terms := [][][]any{
		page(true, BatchRows, BatchRows, "k1", "d1"), // full page: advance
		page(true, 0, 0, "", ""),                     // empty trailing page at (k1, d1)
		page(true, 0, 0, "", ""),                     // from-start re-sweep: all rows held
	}
	// Probes: nothing at/after the trailing cursor, then held from the start.
	database := &scriptedDB{answer: probeScript(terms, nil, []bool{false, true})}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if report.Outcome != OutcomeRowsHeld || report.Drained() {
		t.Fatalf("report = %+v, want rows_held from the from-start re-sweep", report)
	}
	if report.TermsDeleted != BatchRows || database.commits != 3 {
		t.Fatalf("deleted %d in %d commits, want %d in 3", report.TermsDeleted, database.commits, BatchRows)
	}
}

// TestDrainResweepsAfterEmptyTrailingPageAndDrains pins an exact
// BatchRows-sized table: the full page empties it, the trailing page at the
// cursor is empty, and only the from-start empty re-sweep proves drained.
func TestDrainResweepsAfterEmptyTrailingPageAndDrains(t *testing.T) {
	terms := [][][]any{
		page(true, BatchRows, BatchRows, "k1", "d1"),
		page(true, 0, 0, "", ""),
		page(true, 0, 0, "", ""),
	}
	documents := [][][]any{page(true, 0, 0, "", "")}
	// Probes: trailing terms, from-start terms, documents; all free.
	database := &scriptedDB{answer: probeScript(terms, documents, []bool{false, false, false})}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if !report.Drained() || report.TermsDeleted != BatchRows {
		t.Fatalf("report = %+v, want drained with %d terms deleted", report, BatchRows)
	}
	if database.commits != 4 {
		t.Fatalf("commits = %d, want 4 (full, trailing, re-sweep, documents)", database.commits)
	}
}

// TestDrainFullPageSkipsTheHeldProbe: a full page advances the keyset cursor
// whatever another session holds behind it, so it must not spend a probe
// round trip; held rows behind the cursor are settled by the from-start
// re-sweep (and its probe) once a page comes back short.
func TestDrainFullPageSkipsTheHeldProbe(t *testing.T) {
	terms := [][][]any{
		page(true, BatchRows, BatchRows, "k1", "d1"),
		page(true, 5, 5, "k9", "d9"),
		page(true, 0, 0, "", ""),
	}
	base := scriptByTable(terms, [][][]any{page(true, 0, 0, "", "")})
	probes := 0
	database := &scriptedDB{answer: func(query string, args []any) ([][]any, error) {
		if isHeldProbe(query) {
			probes++
		}
		return base(query, args)
	}}
	report, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
	if err != nil || !report.Drained() {
		t.Fatalf("report = %+v err = %v, want drained", report, err)
	}
	// Terms: the short page and the empty from-start page probe once each;
	// documents: its empty from-start page probes once. The full page never.
	if probes != 3 {
		t.Fatalf("held probes = %d, want 3 (one per short page, none for the full page)", probes)
	}
}
