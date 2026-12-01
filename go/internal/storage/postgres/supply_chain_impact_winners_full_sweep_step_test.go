// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// sweepScriptTx is a scripted step transaction: every query must be scripted
// (an unscripted query fails the step), rows maps a statement to its one row
// (nil means zero rows), errs to a failure. It records execs, queries and the
// commit.
type sweepScriptTx struct {
	rows       map[string][]any
	errs       map[string]error
	execs      []string
	queries    []string
	committed  bool
	rolledBack bool
}

func (t *sweepScriptTx) ExecContext(_ context.Context, q string, _ ...any) (sql.Result, error) {
	t.execs = append(t.execs, q)
	if err := t.errs[q]; err != nil {
		return nil, err
	}
	return driver.RowsAffected(0), nil
}

func (t *sweepScriptTx) QueryContext(_ context.Context, q string, _ ...any) (db.Rows, error) {
	t.queries = append(t.queries, q)
	if err := t.errs[q]; err != nil {
		return nil, err
	}
	v, ok := t.rows[q]
	if !ok {
		return nil, fmt.Errorf("unscripted query: %.120s", strings.TrimSpace(q))
	}
	if v == nil {
		return &fullSweepRow{done: true}, nil
	}
	return &fullSweepRow{values: v}, nil
}

func (t *sweepScriptTx) Commit() error   { t.committed = true; return nil }
func (t *sweepScriptTx) Rollback() error { t.rolledBack = true; return nil }

// sweepScriptDB begins tx.
type sweepScriptDB struct{ tx *sweepScriptTx }

func (d sweepScriptDB) QueryContext(ctx context.Context, q string, args ...any) (db.Rows, error) {
	return d.tx.QueryContext(ctx, q, args...)
}

func (d sweepScriptDB) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return d.tx.ExecContext(ctx, q, args...)
}
func (d sweepScriptDB) Begin(context.Context) (db.Transaction, error) { return d.tx, nil }

// fullSweepRowValues renders s in winnersFullSweepColumns scan order.
func fullSweepRowValues(s winnersFullSweep) []any {
	var target, sStart, prev, ready, started any
	if s.Running {
		target, sStart, prev, ready, started = s.TargetContract, s.SStart, s.PrevWatermark, s.SupportsReady, s.StartedAt
	}
	cursor := []any{nil, nil, nil, nil, nil}
	if c := s.Cursor; c != nil {
		cursor = []any{c.PackageID, c.RepositoryID, c.SubjectDigest, c.C0, c.AdvisoryID}
	}
	c := s.Counts
	out := []any{s.FullID, target, sStart, prev, ready}
	out = append(out, cursor...)
	drained, _ := encodeWinnersCaptureTally(s.DrainedBySource)
	return append(out, s.RangesDone, s.BatchesDone,
		c.Copies, c.Identifiers, c.Drained, c.Inserted, c.Updated, c.Deleted, c.Unchanged, started,
		s.Reason, drained)
}

// sweepStepScript scripts the statements every step reads under the lock:
// the claim, a stale stored contract, the sweep row, the watermark and the
// supports-ready gate.
func sweepStepScript(sweep winnersFullSweep, watermark time.Time, ready bool) *sweepScriptTx {
	return &sweepScriptTx{
		rows: map[string][]any{
			tryClaimSupplyChainImpactWinnersResweepSQL: {true},
			selectSupplyChainImpactWinnersContractSQL:  {SupplyChainImpactWinnersContractVersion - 1, "old"},
			selectWinnersFullSweepSQL:                  fullSweepRowValues(sweep),
			selectWinnersWatermarkSQL:                  {watermark},
			supplyChainImpactSupportsReadySQL:          {ready},
		},
		errs: map[string]error{},
	}
}

// TestStepWinnersFullSweepGateClosedWritesNothing pins round-3 ruling
// decision 1: a gate that reads not ready under the lock ends the step with
// Skipped and SupportsNotReady. A running sweep is aborted by
// abortWinnersFullSweepSQL and only that commits; an idle one commits
// nothing. No batch, start, stamp or single-transaction full runs.
func TestStepWinnersFullSweepGateClosedWritesNothing(t *testing.T) {
	prev := time.Unix(1000, 0).UTC()
	running := winnersFullSweep{
		FullID: 4, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
		SupportsReady: true, SStart: prev.Add(time.Minute), PrevWatermark: prev, BatchesDone: 2, StartedAt: prev,
	}
	for name, tc := range map[string]struct {
		sweep     winnersFullSweep
		wantAbort bool
	}{
		"running sweep is aborted": {running, true},
		"idle sweep stays idle":    {winnersFullSweep{FullID: 3}, false},
	} {
		tx := sweepStepScript(tc.sweep, prev, false)
		store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
		out, err := store.stepWinnersFullSweep(context.Background(), winnersFullSweepRequest{guard: winnersFullUnlessCurrent}, 7)
		if err != nil {
			t.Fatalf("%s: step error %v", name, err)
		}
		if !out.Result.Skipped || !out.Result.SupportsNotReady {
			t.Fatalf("%s: result %+v, want Skipped and SupportsNotReady", name, out.Result)
		}
		if got := slices.Contains(tx.execs, abortWinnersFullSweepSQL); got != tc.wantAbort {
			t.Fatalf("%s: abort ran = %v, want %v", name, got, tc.wantAbort)
		}
		if tx.committed != tc.wantAbort {
			t.Fatalf("%s: committed = %v, want %v (only the abort commits)", name, tx.committed, tc.wantAbort)
		}
		if out.Aborted != tc.wantAbort {
			t.Fatalf("%s: outcome Aborted = %v, want %v", name, out.Aborted, tc.wantAbort)
		}
		for _, q := range append(slices.Clone(tx.queries), tx.execs...) {
			for _, forbidden := range []string{startWinnersFullSweepSQL, advanceWinnersFullSweepSQL, finishWinnersFullSweepSQL, stampWinnersFullWatermarkSQL} {
				if q == forbidden {
					t.Fatalf("%s: a closed gate ran %.60s", name, strings.TrimSpace(forbidden))
				}
			}
		}
	}
}

// TestStepWinnersFullSweepGateReadErrorAbortsNothing pins the error half of
// decision 1: an unreadable gate is the step's error, never a closed gate,
// and nothing is aborted or committed.
func TestStepWinnersFullSweepGateReadErrorAbortsNothing(t *testing.T) {
	prev := time.Unix(1000, 0).UTC()
	tx := sweepStepScript(winnersFullSweep{
		FullID: 4, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
		SupportsReady: true, SStart: prev, PrevWatermark: prev, StartedAt: prev,
	}, prev, true)
	boom := errors.New("gate unreadable")
	tx.errs[supplyChainImpactSupportsReadySQL] = boom
	store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
	_, err := store.stepWinnersFullSweep(context.Background(), winnersFullSweepRequest{guard: winnersFullUnlessCurrent}, 7)
	if !errors.Is(err, boom) {
		t.Fatalf("step error = %v, want the gate read error", err)
	}
	if slices.Contains(tx.execs, abortWinnersFullSweepSQL) || tx.committed {
		t.Fatalf("a gate read error aborted (%v) or committed (%v)", slices.Contains(tx.execs, abortWinnersFullSweepSQL), tx.committed)
	}
}

// resweepFullCallers returns the functions of the package's non-test Go
// sources that call resweepFull.
func resweepFullCallers(t *testing.T, sources map[string]string) []string {
	t.Helper()
	var callers []string
	fset := token.NewFileSet()
	for name, body := range sources {
		file, err := parser.ParseFile(fset, name, body, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "resweepFull" {
					callers = append(callers, fn.Name.Name)
				}
				return true
			})
		}
	}
	slices.Sort(callers)
	return callers
}

// TestResweepFullHasOneCaller guards decision 1: the single-transaction full
// is reachable only through ResweepWinners (the #3389 backfill and the
// unguarded backstop), never from a maintainer route. The seeded half shows
// the scan catches a planted second caller.
func TestResweepFullHasOneCaller(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = string(raw)
	}
	if got := resweepFullCallers(t, sources); !slices.Equal(got, []string{"ResweepWinners"}) {
		t.Fatalf("resweepFull callers = %v, want only ResweepWinners", got)
	}
	sources["seeded_caller.go"] = "package postgres\nfunc (s SupplyChainImpactWinnersStore) planted() { _, _ = s.resweepFull(nil) }\n"
	if got := resweepFullCallers(t, sources); len(got) != 2 {
		t.Fatalf("seeded caller not caught: %v", got)
	}
}

// scriptSweepStart scripts the start transaction's reads past the plan: an
// empty staging queue for the bounded collapse, the DB clock, and the start
// compare-and-set returning started.
func scriptSweepStart(tx *sweepScriptTx, clock time.Time, started winnersFullSweep) {
	tx.rows[selectWinnersStagingCollapseBoundSQL] = []any{int64(0), int64(0), int64(0)}
	tx.rows[selectWinnersKeyedTickClockSQL] = []any{clock}
	tx.rows[startWinnersFullSweepSQL] = fullSweepRowValues(started)
	scriptWinnersStagingResidualEmpty(tx)
}

// TestStepWinnersFullSweepSupportsReadyStartsOnlyWhileFullNeeded pins round-3
// ruling decision 3: the supports-ready call re-reads full_needed under the
// lock and starts a sweep (reason supports_ready, scope marks recorded) only
// while it is still true; otherwise it writes nothing.
func TestStepWinnersFullSweepSupportsReadyStartsOnlyWhileFullNeeded(t *testing.T) {
	prev := time.Unix(1000, 0).UTC()
	req := winnersFullSweepRequest{guard: winnersFullUnlessNewer, reason: "supports_ready"}
	for _, needed := range []bool{false, true} {
		tx := sweepStepScript(winnersFullSweep{FullID: 5}, prev, true)
		tx.rows[selectSupplyChainImpactWinnersContractSQL] = []any{SupplyChainImpactWinnersContractVersion, "current"}
		tx.rows[selectSupplyChainImpactWinnersSupportsGateSQL] = []any{true, needed}
		started := winnersFullSweep{
			FullID: 6, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
			SupportsReady: true, SStart: prev.Add(time.Hour), PrevWatermark: prev, StartedAt: prev, Reason: "supports_ready",
		}
		scriptSweepStart(tx, prev.Add(time.Hour), started)
		store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
		out, err := store.stepWinnersFullSweep(context.Background(), req, 7)
		if err != nil {
			t.Fatalf("full_needed %v: step error %v", needed, err)
		}
		ranStart := slices.Contains(tx.queries, startWinnersFullSweepSQL)
		recorded := slices.Contains(tx.execs, recordWinnersFullSweepScopeMarksSQL)
		if needed {
			if out.Step != winnersFullSweepStepStarted || !ranStart || !recorded || !tx.committed {
				t.Fatalf("full_needed true: step %d start %v recorded %v committed %v; want a committed start with its scope set",
					out.Step, ranStart, recorded, tx.committed)
			}
			continue
		}
		if !out.Result.Skipped || out.SkipReason != "full_not_needed" || ranStart || recorded || tx.committed {
			t.Fatalf("full_needed false: %+v reason %q start %v recorded %v committed %v; want nothing written",
				out.Result, out.SkipReason, ranStart, recorded, tx.committed)
		}
	}
}

// TestStepWinnersFullSweepContinueOnlyNeverStarts pins the continue-only
// call of the keyed-cap route (round-3 ruling decision 2, rule A): with no
// sweep running it writes nothing, and a running sweep that needs a restart
// is aborted, never restarted, so the keyed tick re-proves its reason.
func TestStepWinnersFullSweepContinueOnlyNeverStarts(t *testing.T) {
	prev := time.Unix(1000, 0).UTC()
	req := winnersFullSweepRequest{guard: winnersFullUnlessNewer, reason: "keyed_cap", continueOnly: true}
	moved := winnersFullSweep{
		FullID: 8, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
		SupportsReady: true, SStart: prev, PrevWatermark: prev.Add(-time.Minute), StartedAt: prev,
	}
	for name, tc := range map[string]struct {
		sweep      winnersFullSweep
		wantReason string
		wantAbort  bool
	}{
		"idle":                     {winnersFullSweep{FullID: 7}, "no_running_sweep", false},
		"running, watermark moved": {moved, "restart_not_proven", true},
	} {
		tx := sweepStepScript(tc.sweep, prev, true)
		tx.rows[selectSupplyChainImpactWinnersContractSQL] = []any{SupplyChainImpactWinnersContractVersion, "current"}
		store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
		out, err := store.stepWinnersFullSweep(context.Background(), req, 7)
		if err != nil {
			t.Fatalf("%s: step error %v", name, err)
		}
		if !out.Result.Skipped || out.SkipReason != tc.wantReason || slices.Contains(tx.queries, startWinnersFullSweepSQL) {
			t.Fatalf("%s: %+v reason %q; want Skipped %q and no start", name, out.Result, out.SkipReason, tc.wantReason)
		}
		if got := slices.Contains(tx.execs, abortWinnersFullSweepSQL); got != tc.wantAbort || tx.committed != tc.wantAbort {
			t.Fatalf("%s: abort %v committed %v, want %v", name, got, tx.committed, tc.wantAbort)
		}
	}
}

// TestFinishWinnersFullSweepDrainsRecordedScopeMarksBeforeTheStamp pins
// round-3 ruling decision 4 on the final transaction: the recorded scope
// marks are deleted (with the NVD trip tally) before the watermark stamp
// reads the residual minimum, the set is cleared, and the result reports the
// batches' drained marks plus the scope drain, in total and by trigger
// source.
func TestFinishWinnersFullSweepDrainsRecordedScopeMarksBeforeTheStamp(t *testing.T) {
	prev := time.Unix(1000, 0).UTC()
	sweep := winnersFullSweep{
		FullID: 9, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
		SupportsReady: true, SStart: prev.Add(time.Hour), PrevWatermark: prev, StartedAt: prev, RangesDone: true,
		BatchesDone: 3, Reason: "keyed_cap",
		DrainedBySource: winnersCaptureTally{"fact_upsert": 5, "scanner": 2},
	}
	tx := sweepStepScript(sweep, prev, true)
	tx.rows[selectWinnersStagingCollapseBoundSQL] = []any{int64(0), int64(0), int64(0)}
	tx.rows[deleteWinnersFullSweepScopeMarksSQL] = []any{"activation", int64(4)}
	tx.rows[stampWinnersFullWatermarkSQL] = []any{prev.Add(time.Hour)}
	finished := sweep
	finished.Running, finished.RangesDone = false, false
	tx.rows[finishWinnersFullSweepSQL] = fullSweepRowValues(finished)
	tx.rows[countWinnersKeyedRemainingSQL] = []any{int64(0)}
	scriptWinnersStagingResidualEmpty(tx)
	tx.rows[selectWinnersFullSweepPreStartLeftSQL] = nil
	store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
	out, err := store.stepWinnersFullSweep(context.Background(), winnersFullSweepRequest{guard: winnersFullUnlessCurrent}, 7)
	if err != nil {
		t.Fatalf("final step error %v (queries %d)", err, len(tx.queries))
	}
	if out.Step != winnersFullSweepStepFinished || !tx.committed {
		t.Fatalf("final step %d committed %v, want a committed finish", out.Step, tx.committed)
	}
	drain := slices.Index(tx.queries, deleteWinnersFullSweepScopeMarksSQL)
	stamp := slices.Index(tx.queries, stampWinnersFullWatermarkSQL)
	if drain < 0 || stamp < 0 || drain > stamp {
		t.Fatalf("scope drain at %d, stamp at %d; the drain must run before the stamp", drain, stamp)
	}
	if !slices.Contains(tx.execs, clearWinnersFullSweepScopeMarksSQL) {
		t.Fatalf("the final transaction did not clear the recorded scope set")
	}
	if !strings.Contains(deleteWinnersFullSweepScopeMarksSQL, winnersDirtyTallyCTEs) ||
		!strings.Contains(deleteWinnersFullSweepScopeMarksSQL, "m.dirty_version = d.dirty_version") ||
		!strings.Contains(deleteWinnersFullSweepScopeMarksSQL, "ORDER BY "+winnersDirtyKeyOrderClause("d")+"\n    FOR UPDATE OF d") {
		t.Fatalf("scope drain must recheck the version, lock in key order and carry the NVD trip tally")
	}
	r := out.Result
	if r.FullSweepReason != "keyed_cap" {
		t.Fatalf("final result FullSweepReason = %q, want the sweep row's start reason keyed_cap", r.FullSweepReason)
	}
	if r.Identifiers != 11 || r.TriggerCaptured.Activation != 4 || r.TriggerCaptured.Scanner != 2 {
		t.Fatalf("final result identifiers %d captured %+v; want 11 marks with activation 4, scanner 2", r.Identifiers, r.TriggerCaptured)
	}
}

// TestFinishWinnersFullSweepSetsBoundedOnlyWhenRowsRemainQueued pins the
// consumer contract of the maintainer's Run loop: it re-ticks immediately
// when a result is Bounded, which on main the over-cap in-tick fallback set
// when residual rows remained. A finished sweep must keep that, or keyed
// catch-up waits the 30 s default interval after the finish. A drained log
// stays unbounded so an idle maintainer returns to its cadence.
func TestFinishWinnersFullSweepSetsBoundedOnlyWhenRowsRemainQueued(t *testing.T) {
	for _, tc := range []struct {
		name      string
		remaining int64
		bounded   bool
	}{
		{"rows remain queued", 3, true},
		{"log drained", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := time.Unix(1000, 0).UTC()
			sweep := winnersFullSweep{
				FullID: 9, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
				SupportsReady: true, SStart: prev.Add(time.Hour), PrevWatermark: prev, StartedAt: prev, RangesDone: true,
				BatchesDone: 3, Reason: "keyed_cap",
			}
			tx := sweepStepScript(sweep, prev, true)
			tx.rows[selectWinnersStagingCollapseBoundSQL] = []any{int64(0), int64(0), int64(0)}
			tx.rows[deleteWinnersFullSweepScopeMarksSQL] = []any{"activation", int64(0)}
			tx.rows[stampWinnersFullWatermarkSQL] = []any{prev.Add(time.Hour)}
			finished := sweep
			finished.Running, finished.RangesDone = false, false
			tx.rows[finishWinnersFullSweepSQL] = fullSweepRowValues(finished)
			tx.rows[countWinnersKeyedRemainingSQL] = []any{tc.remaining}
			scriptWinnersStagingResidualEmpty(tx)
			tx.rows[selectWinnersFullSweepPreStartLeftSQL] = nil
			store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
			out, err := store.stepWinnersFullSweep(context.Background(), winnersFullSweepRequest{guard: winnersFullUnlessCurrent}, 7)
			if err != nil || out.Step != winnersFullSweepStepFinished {
				t.Fatalf("final step %d error %v, want a finish", out.Step, err)
			}
			if out.Result.Remaining != tc.remaining || out.Result.Bounded != tc.bounded {
				t.Fatalf("Remaining %d Bounded %v, want %d and %v", out.Result.Remaining, out.Result.Bounded, tc.remaining, tc.bounded)
			}
		})
	}
}

// scriptWinnersStagingResidualEmpty scripts an empty staging residual.
func scriptWinnersStagingResidualEmpty(tx *sweepScriptTx) {
	tx.rows[selectWinnersStagingResidualSQL] = nil
}

// TestWinnersSupportsGateFullNeededIsDischargedByTheLastSweep pins decision
// 3's discharge: the finish records the sweep's S_start, and full_needed
// compares the marker against GREATEST(watermark, last_full_s_start), so a
// final stamp capped under an older mark does not re-trigger the full. The
// live proof is TestSupplyChainImpactWinnersFullSweepSupportsReadyDischargesLive.
func TestWinnersSupportsGateFullNeededIsDischargedByTheLastSweep(t *testing.T) {
	if !strings.Contains(finishWinnersFullSweepSQL, "last_full_s_start = s_start") {
		t.Fatalf("the finish must record last_full_s_start from the sweep's S_start")
	}
	gate := strings.Join(strings.Fields(selectSupplyChainImpactWinnersSupportsGateSQL), " ")
	for _, want := range []string{
		"> GREATEST( COALESCE( (SELECT MIN(m.materialized_at) FROM supply_chain_impact_winners_materialization AS m WHERE m.singleton = 1",
		"(SELECT last_full_s_start FROM " + winnersFullSweepTable + " WHERE singleton = 1), '-infinity'::timestamptz)) AS full_needed",
	} {
		if !strings.Contains(gate, want) {
			t.Fatalf("full_needed lacks %q:\n%s", want, gate)
		}
	}
}
