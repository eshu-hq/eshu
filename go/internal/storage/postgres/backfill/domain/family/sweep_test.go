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
		{"ctid:(10,70000)", "(0,0)", 0},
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
	return &fakeRows{data: st.rows}, nil
}

type fakeResult int64

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type fakeRows struct {
	data [][]any
	pos  int
}

func (r *fakeRows) Next() bool {
	if r.pos >= len(r.data) {
		return false
	}
	r.pos++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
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

func (r *fakeRows) Err() error   { return nil }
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

func TestRunPassPartitionedTableCompletesWithoutScan(t *testing.T) {
	t.Parallel()

	fake := &fakeDB{steps: []fakeStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"p", int64(0)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"", int64(0), 1}}},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_markers"},
	}}
	rep, err := RunPass(context.Background(), fake, Options{})
	if err != nil || !rep.Ready || !rep.MarkedReady {
		t.Fatalf("partitioned RunPass = (%+v, %v), want Ready=true MarkedReady=true", rep, err)
	}
}
