// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package family

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestParseCTIDCursor(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw       string
		wantTID   string
		wantBlock int64
	}{
		{"", "(0,0)", 0},
		{"5ebc3cdd23d40ac2c3ad815ef18178967ba6073b915ae22c2a1e97c9a0c7bace", "(0,0)", 0},
		{"ctid:(0,0)", "(0,0)", 0},
		{"ctid:(42,17)", "(42,17)", 42},
		{"ctid:(1234567,65535)", "(1234567,65535)", 1234567},
		{"ctid:(-1,0)", "(0,0)", 0},
		{"ctid:(1,-1)", "(0,0)", 0},
		{"ctid:(1,abc)", "(0,0)", 0},
		{"ctid:(10,70000)", "(0,0)", 0},
		{"ctid:(1,2", "(0,0)", 0},
		{"ctid:(1,23", "(0,0)", 0},
		{"ctid:1,2)", "(0,0)", 0},
		{"ctid:12,3)", "(0,0)", 0},
		{"ctid:bad", "(0,0)", 0},
	} {
		gotTID, gotBlock := parseCTIDCursor(tc.raw)
		if gotTID != tc.wantTID || gotBlock != tc.wantBlock {
			t.Errorf("parseCTIDCursor(%q) = (%q, %d), want (%q, %d)", tc.raw, gotTID, gotBlock, tc.wantTID, tc.wantBlock)
		}
	}
}

func TestCTIDSQLGuards(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"ctid::text AS row_ctid",
		"ctid > $1::tid",
		"AND domain_family IS NULL",
		"ORDER BY ctid ASC",
		"LIMIT $3",
	} {
		if !strings.Contains(selectCTIDBatchSQL, want) {
			t.Errorf("selectCTIDBatchSQL missing %q", want)
		}
	}
	for _, want := range []string{
		"unnest($1::tid[], $2::text[], $3::text[], $4::text[])",
		"WHERE f.ctid = v.row_ctid",
		"AND f.fact_id = v.fact_id",
		"AND f.domain_family IS NULL",
		"AND f.fact_kind = v.fact_kind",
	} {
		if !strings.Contains(updateCTIDBatchSQL, want) {
			t.Errorf("updateCTIDBatchSQL missing %q", want)
		}
	}
}

type fakeStep struct {
	matchSQL string
	rows     [][]any
	affected int64
	err      error
	scanErr  error
	rowsErr  error
	delay    time.Duration
}

type fakeDB struct {
	steps      []fakeStep
	idx        int
	commits    int
	rollbacks  int
	lastCursor string
	lastSweep  int
	lastRows   int64
}

func (f *fakeDB) next(kind, query string, args ...any) (fakeStep, error) {
	if f.idx >= len(f.steps) {
		return fakeStep{}, fmt.Errorf("unexpected %s query %q (ran out of %d steps)", kind, query, len(f.steps))
	}
	st := f.steps[f.idx]
	f.idx++
	if st.matchSQL != "" && !strings.Contains(query, st.matchSQL) {
		return fakeStep{}, fmt.Errorf("step %d %s query %q does not contain %q", f.idx-1, kind, query, st.matchSQL)
	}
	if strings.Contains(query, "UPDATE fact_records_domain_family_backfill_progress") && len(args) >= 4 {
		f.lastCursor, _ = args[1].(string)
		f.lastRows, _ = args[2].(int64)
		f.lastSweep, _ = args[3].(int)
	}
	if st.delay > 0 {
		time.Sleep(st.delay)
	}
	return st, st.err
}

func (f *fakeDB) Begin(context.Context) (db.Transaction, error) { return f, nil }
func (f *fakeDB) Commit() error                                 { f.commits++; return nil }
func (f *fakeDB) Rollback() error                               { f.rollbacks++; return nil }

func (f *fakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	st, err := f.next("exec", query, args...)
	if err != nil {
		return nil, err
	}
	return fakeResult(st.affected), nil
}

func (f *fakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	st, err := f.next("query", query, args...)
	if err != nil {
		return nil, err
	}
	return &fakeRows{data: st.rows, scanErr: st.scanErr, rowsErr: st.rowsErr}, nil
}

type fakeResult int64

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type fakeRows struct {
	data    [][]any
	pos     int
	scanErr error
	rowsErr error
}

func (r *fakeRows) Next() bool {
	if r.pos >= len(r.data) {
		return false
	}
	r.pos++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.pos-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *bool:
			*d = row[i].(bool)
		case *string:
			*d = row[i].(string)
		case *int64:
			*d = row[i].(int64)
		case *int:
			*d = row[i].(int)
		default:
			return fmt.Errorf("unsupported scan dest %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.rowsErr }
func (r *fakeRows) Close() error { return nil }

func TestRunPassAlreadyReadyFastPath(t *testing.T) {
	t.Parallel()

	fake := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{true}}},
	}}
	rep, err := RunPass(context.Background(), fake, Options{})
	if err != nil || !rep.Ready || !rep.AlreadyReady || rep.BatchesRun != 0 {
		t.Fatalf("RunPass = (%+v, %v), want Ready=true AlreadyReady=true BatchesRun=0", rep, err)
	}
}

func TestRunPassMidRangePageCapEmptySkipAndTwoSweepReady(t *testing.T) {
	t.Parallel()

	// Pass 1: legacy hex cursor -> starts at block 0, hits PageSize=2 at (0,2),
	// then skips empty blocks 0..10 (next step advances past block 10), then hits EOF -> Sweep 2.
	fake := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(20)}}},
		// Step 1: legacy hex cursor, 2 rows hit PageSize=2 mid-range -> cursor ctid:(0,2)
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"5ebc3cdd", int64(0), 1}}},
		{matchSQL: "ORDER BY ctid ASC", rows: [][]any{{"(0,1)", "f1", "file"}, {"(0,2)", "f2", "file"}}},
		{matchSQL: "UPDATE fact_records AS f", affected: 2},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
		// Step 2: empty range blocks [0,10) -> EmptyRangesSkipped=1, cursor ctid:(10,0)
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,2)", int64(2), 1}}},
		{matchSQL: "ORDER BY ctid ASC", rows: nil},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
		// Step 3: final range [10,20) >= totalBlocks(20) -> refresh shape + 1 row -> EOF sweep reset to sweep 2
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(10,0)", int64(2), 1}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(20)}}},
		{matchSQL: "ORDER BY ctid ASC", rows: [][]any{{"(15,1)", "f3", "file"}}},
		{matchSQL: "UPDATE fact_records AS f", affected: 1},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
	}}
	rep, err := RunPass(context.Background(), fake, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10})
	if err != nil {
		t.Fatalf("pass 1 err: %v", err)
	}
	if !rep.SweepComplete || rep.Ready || rep.MarkedReady || rep.RowsUpdated != 3 || rep.EmptyRangesSkipped != 1 || rep.SweepNumber != 2 || rep.Cursor != "ctid:(0,0)" {
		t.Fatalf("pass 1 report = %+v", rep)
	}
	if fake.lastCursor != "ctid:(0,0)" || fake.lastRows != 0 || fake.lastSweep != 2 {
		t.Fatalf("persisted sweep reset = (%q, %d, %d), want (ctid:(0,0), 0, 2)", fake.lastCursor, fake.lastRows, fake.lastSweep)
	}

	// Pass 2: clean sweep 2 sees 0 NULL rows -> stamps ready marker.
	fake2 := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 2}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
		{matchSQL: "ORDER BY ctid ASC", rows: nil},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_markers"},
	}}
	rep2, err := RunPass(context.Background(), fake2, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10})
	if err != nil || !rep2.SweepComplete || !rep2.Ready || !rep2.MarkedReady {
		t.Fatalf("pass 2 = (%+v, %v), want SweepComplete=true Ready=true MarkedReady=true", rep2, err)
	}
}

func TestRunPassFailsClosedOnUnknownFactKindWithoutMovingCursor(t *testing.T) {
	t.Parallel()

	fake := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(10)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(10)}}},
		{matchSQL: "ORDER BY ctid ASC", rows: [][]any{{"(0,1)", "f-bad", "unknown.kind.xyz"}}},
	}}
	_, err := RunPass(context.Background(), fake, Options{BatchesPerPass: 2, PageSize: 10, BlocksPerBatch: 10})
	if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("err = %v, want ErrUnknownFactDomainFamily", err)
	}
	if fake.rollbacks != 1 || fake.commits != 0 {
		t.Fatalf("rollbacks=%d commits=%d, want 1/0", fake.rollbacks, fake.commits)
	}
}

func TestRunPassPartitionedOrEmptyTableCompletesWithoutScan(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		relkind     string
		totalBlocks int64
	}{
		{"partitioned_nonzero_blocks", "p", 10},
		{"heap_zero_blocks", "r", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeDB{steps: []fakeStep{
				{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
				{matchSQL: "pg_relation_size", rows: [][]any{{tc.relkind, tc.totalBlocks}}},
				{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
				{matchSQL: "FOR UPDATE", rows: [][]any{{"", int64(0), 1}}},
				{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
				{matchSQL: "INSERT INTO fact_records_domain_family_backfill_markers"},
			}}
			rep, err := RunPass(context.Background(), fake, Options{})
			if err != nil || !rep.Ready || !rep.MarkedReady {
				t.Fatalf("RunPass(%s) = (%+v, %v), want Ready=true MarkedReady=true", tc.name, rep, err)
			}
		})
	}
}

func TestOptionsWithDefaults(t *testing.T) {
	t.Parallel()

	d := (Options{}).withDefaults()
	if d.BatchesPerPass != DefaultBatchesPerPass || d.PageSize != DefaultPageSize ||
		d.BlocksPerBatch != DefaultBlocksPerBatch || d.MaxEmptyRangesPerPass != DefaultMaxEmptyRangesPerPass ||
		d.PassBudget != DefaultPassBudget {
		t.Fatalf("zero defaults = %+v", d)
	}
	custom := (Options{BatchesPerPass: 3, PageSize: 7, BlocksPerBatch: 9, MaxEmptyRangesPerPass: 4, PassBudget: 2}).withDefaults()
	if custom.BatchesPerPass != 3 || custom.PageSize != 7 || custom.BlocksPerBatch != 9 ||
		custom.MaxEmptyRangesPerPass != 4 || custom.PassBudget != 2 {
		t.Fatalf("custom options overwritten = %+v", custom)
	}
}

func TestRunPassRespectsBatchEmptyAndBudgetBounds(t *testing.T) {
	t.Parallel()

	// BatchesPerPass=1 stops after 1 batch even though more blocks remain.
	fakeBatch := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(100)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
		{matchSQL: "ORDER BY ctid ASC", rows: [][]any{{"(0,1)", "f1", "file"}}},
		{matchSQL: "UPDATE fact_records AS f", affected: 1},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
	}}
	rep, err := RunPass(context.Background(), fakeBatch, Options{BatchesPerPass: 1, PageSize: 2, BlocksPerBatch: 10, MaxEmptyRangesPerPass: 5})
	if err != nil || rep.BatchesRun != 1 || rep.SweepComplete {
		t.Fatalf("batch cap = (%+v, %v), want BatchesRun=1 SweepComplete=false", rep, err)
	}

	// MaxEmptyRangesPerPass=1 stops after 1 empty range even though BatchesPerPass=5.
	fakeEmpty := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(100)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
		{matchSQL: "ORDER BY ctid ASC", rows: nil},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
	}}
	rep, err = RunPass(context.Background(), fakeEmpty, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10, MaxEmptyRangesPerPass: 1})
	if err != nil || rep.EmptyRangesSkipped != 1 || rep.BatchesRun != 0 {
		t.Fatalf("empty cap = (%+v, %v), want EmptyRangesSkipped=1 BatchesRun=0", rep, err)
	}

	// PassBudget stops loop after deadline elapses even when batch/empty caps allow more steps.
	fakeBudget := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(100)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
		{matchSQL: "ORDER BY ctid ASC", rows: nil},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress", delay: 5 * time.Millisecond},
	}}
	rep, err = RunPass(context.Background(), fakeBudget, Options{BatchesPerPass: 5, BlocksPerBatch: 10, MaxEmptyRangesPerPass: 5, PassBudget: 2 * time.Millisecond})
	if err != nil || rep.EmptyRangesSkipped != 1 || rep.BatchesRun != 0 {
		t.Fatalf("budget cap = (%+v, %v), want EmptyRangesSkipped=1 BatchesRun=0", rep, err)
	}
}

func TestIsReadyAndRelationShapeErrorsWrapCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom")

	// IsReady: nil queryer, query err, empty-with-rowsErr, empty-without-err, scan err, post-scan rowsErr
	if ready, err := IsReady(context.Background(), nil); ready || err == nil {
		t.Fatalf("IsReady(nil) = (%v, %v), want (false, err)", ready, err)
	}
	if ready, err := IsReady(context.Background(), &fakeDB{steps: []fakeStep{{err: sentinel}}}); ready || !errors.Is(err, sentinel) {
		t.Fatalf("IsReady query err = (%v, %v)", ready, err)
	}
	if ready, err := IsReady(context.Background(), &fakeDB{steps: []fakeStep{{rowsErr: sentinel}}}); ready || !errors.Is(err, sentinel) {
		t.Fatalf("IsReady empty rowsErr = (%v, %v)", ready, err)
	}
	if ready, err := IsReady(context.Background(), &fakeDB{steps: []fakeStep{{}}}); ready || err != nil {
		t.Fatalf("IsReady empty no-err = (%v, %v), want (false, nil)", ready, err)
	}
	if ready, err := IsReady(context.Background(), &fakeDB{steps: []fakeStep{{rows: [][]any{{true}}, scanErr: sentinel}}}); ready || !errors.Is(err, sentinel) {
		t.Fatalf("IsReady scanErr = (%v, %v)", ready, err)
	}
	if ready, err := IsReady(context.Background(), &fakeDB{steps: []fakeStep{{rows: [][]any{{true}}, rowsErr: sentinel}}}); ready || !errors.Is(err, sentinel) {
		t.Fatalf("IsReady post-scan rowsErr = (%v, %v)", ready, err)
	}

	// readRelationShape: query err, empty-with-rowsErr, missing-row, scanErr, post-scan rowsErr
	if _, _, err := readRelationShape(context.Background(), &fakeDB{steps: []fakeStep{{err: sentinel}}}); !errors.Is(err, sentinel) {
		t.Fatalf("readRelationShape query err = %v", err)
	}
	if _, _, err := readRelationShape(context.Background(), &fakeDB{steps: []fakeStep{{rowsErr: sentinel}}}); !errors.Is(err, sentinel) {
		t.Fatalf("readRelationShape empty rowsErr = %v", err)
	}
	if _, _, err := readRelationShape(context.Background(), &fakeDB{steps: []fakeStep{{}}}); err == nil || !strings.Contains(err.Error(), "missing fact_records") {
		t.Fatalf("readRelationShape missing row = %v", err)
	}
	if _, _, err := readRelationShape(context.Background(), &fakeDB{steps: []fakeStep{{rows: [][]any{{"r", int64(1)}}, scanErr: sentinel}}}); !errors.Is(err, sentinel) {
		t.Fatalf("readRelationShape scanErr = %v", err)
	}
	if _, _, err := readRelationShape(context.Background(), &fakeDB{steps: []fakeStep{{rows: [][]any{{"r", int64(1)}}, rowsErr: sentinel}}}); !errors.Is(err, sentinel) {
		t.Fatalf("readRelationShape post-scan rowsErr = %v", err)
	}
}

func TestRunPassSkippedUpdateDoesNotStampReady(t *testing.T) {
	t.Parallel()

	// Both shapes simulate concurrent fact_kind rewrite / delete where the SELECT
	// observed NULL candidate row(s) (len(batch) > 0) but UPDATE reported RowsAffected=0.
	// nextSweepRows MUST count len(batch), not updated, so sweep 1 resets without
	// stamping ready and a clean zero-observation sweep 2 is required before MarkedReady.
	t.Run("partial_final_batch", func(t *testing.T) {
		t.Parallel()
		fake1 := &fakeDB{steps: []fakeStep{
			{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
			{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "ORDER BY ctid ASC", rows: [][]any{{"(0,1)", "f1", "file"}}},
			{matchSQL: "UPDATE fact_records AS f", affected: 0},
			{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
		}}
		rep1, err := RunPass(context.Background(), fake1, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10})
		if err != nil || !rep1.SweepComplete || rep1.Ready || rep1.MarkedReady || rep1.RowsUpdated != 0 || rep1.SweepNumber != 2 || fake1.lastCursor != "ctid:(0,0)" || fake1.lastSweep != 2 {
			t.Fatalf("partial_final_batch sweep 1 = (%+v, %v, cursor=%q sweep=%d), want reset to sweep 2 without MarkedReady", rep1, err, fake1.lastCursor, fake1.lastSweep)
		}

		fake2 := &fakeDB{steps: []fakeStep{
			{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
			{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 2}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "ORDER BY ctid ASC", rows: nil},
			{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_markers"},
		}}
		rep2, err := RunPass(context.Background(), fake2, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10})
		if err != nil || !rep2.SweepComplete || !rep2.Ready || !rep2.MarkedReady {
			t.Fatalf("partial_final_batch sweep 2 = (%+v, %v), want MarkedReady=true", rep2, err)
		}
	})

	t.Run("full_page_then_empty_eof", func(t *testing.T) {
		t.Parallel()
		fake1 := &fakeDB{steps: []fakeStep{
			{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			// Step 1: full page (PageSize=2), both rows skipped by UPDATE (affected=0) -> sweep_rows_updated persisted as 2
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
			{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "ORDER BY ctid ASC", rows: [][]any{{"(0,1)", "f1", "file"}, {"(0,2)", "f2", "file"}}},
			{matchSQL: "UPDATE fact_records AS f", affected: 0},
			{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
			// Step 2: empty EOF sees sweep_rows_updated=2 -> resets to sweep 2 without stamping ready
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
			{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,2)", int64(2), 1}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "ORDER BY ctid ASC", rows: nil},
			{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
		}}
		rep1, err := RunPass(context.Background(), fake1, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10})
		if err != nil || !rep1.SweepComplete || rep1.Ready || rep1.MarkedReady || rep1.RowsUpdated != 0 || rep1.SweepNumber != 2 || fake1.lastCursor != "ctid:(0,0)" || fake1.lastSweep != 2 {
			t.Fatalf("full_page_then_empty_eof sweep 1 = (%+v, %v, cursor=%q sweep=%d), want reset to sweep 2 without MarkedReady", rep1, err, fake1.lastCursor, fake1.lastSweep)
		}

		fake2 := &fakeDB{steps: []fakeStep{
			{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
			{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 2}}},
			{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(5)}}},
			{matchSQL: "ORDER BY ctid ASC", rows: nil},
			{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
			{matchSQL: "INSERT INTO fact_records_domain_family_backfill_markers"},
		}}
		rep2, err := RunPass(context.Background(), fake2, Options{BatchesPerPass: 5, PageSize: 2, BlocksPerBatch: 10})
		if err != nil || !rep2.SweepComplete || !rep2.Ready || !rep2.MarkedReady {
			t.Fatalf("full_page_then_empty_eof sweep 2 = (%+v, %v), want MarkedReady=true", rep2, err)
		}
	})
}
