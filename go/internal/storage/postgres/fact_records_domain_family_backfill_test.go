// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type domainFamilyFakeResult int64

func (r domainFamilyFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r domainFamilyFakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type domainFamilyFakeRow struct {
	factID       string
	factKind     string
	domainFamily *string
}

type domainFamilyFakeRows struct {
	rows    [][]any
	idx     int
	scanErr error
	iterErr error
}

func (r *domainFamilyFakeRows) Next() bool   { r.idx++; return r.idx <= len(r.rows) }
func (r *domainFamilyFakeRows) Err() error   { return r.iterErr }
func (r *domainFamilyFakeRows) Close() error { return nil }
func (r *domainFamilyFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *bool:
			*d = row[i].(bool)
		case *int:
			*d = row[i].(int)
		case *int64:
			*d = row[i].(int64)
		default:
			return fmt.Errorf("unsupported scan dest %T at col %d", dest[i], i)
		}
	}
	return nil
}

type domainFamilyFakeTx struct {
	db          *domainFamilyFakeDB
	committed   bool
	rolledBack  bool
	stageCursor string
	stageRows   int64
	stageSweep  int
	stageReady  bool
	stageFacts  map[string]*string
}

func (t *domainFamilyFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if err := t.db.queryErrs[query]; err != nil {
		return nil, err
	}
	switch query {
	case lockFactRecordsDomainFamilyProgressSQL:
		return &domainFamilyFakeRows{rows: [][]any{{t.stageCursor, t.stageRows, t.stageSweep}}}, nil
	case selectFactRecordsDomainFamilyBatchSQL:
		t.db.selectBatchCalls++
		cursor := args[0].(string)
		limit := args[1].(int)
		var ids []string
		for id, rec := range t.db.records {
			if t.stageFacts[id] == nil && id > cursor {
				ids = append(ids, id)
			}
			_ = rec
		}
		sort.Strings(ids)
		if len(ids) > limit {
			ids = ids[:limit]
		}
		out := make([][]any, 0, len(ids))
		for _, id := range ids {
			out = append(out, []any{id, t.db.records[id].factKind})
		}
		if t.db.onSelect != nil {
			t.db.onSelect(t.db.selectBatchCalls, t.db)
		}
		return &domainFamilyFakeRows{rows: out}, nil
	default:
		return t.db.QueryContext(ctx, query, args...)
	}
}

func (t *domainFamilyFakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := t.db.execErrs[query]; err != nil {
		return nil, err
	}
	switch query {
	case seedFactRecordsDomainFamilyProgressSQL:
		return domainFamilyFakeResult(0), nil
	case updateFactRecordsDomainFamilyBatchSQL:
		t.db.updateBatchCalls++
		ids := []string(args[0].(array.StringArray))
		kinds := []string(args[1].(array.StringArray))
		families := []string(args[2].(array.StringArray))
		var updated int64
		for i := range ids {
			rec, ok := t.db.records[ids[i]]
			if !ok {
				continue
			}
			if t.stageFacts[ids[i]] == nil && rec.factKind == kinds[i] {
				fam := families[i]
				t.stageFacts[ids[i]] = &fam
				updated++
			}
		}
		return domainFamilyFakeResult(updated), nil
	case updateFactRecordsDomainFamilyProgressSQL:
		t.stageCursor = args[1].(string)
		t.stageRows = args[2].(int64)
		t.stageSweep = args[3].(int)
		return domainFamilyFakeResult(1), nil
	case markFactRecordsDomainFamilyReadySQL:
		t.db.markReadyCalls++
		t.stageReady = true
		return domainFamilyFakeResult(1), nil
	default:
		return t.db.ExecContext(ctx, query, args...)
	}
}

func (t *domainFamilyFakeTx) Commit() error {
	if t.db.commitErr != nil {
		return t.db.commitErr
	}
	t.committed = true
	t.db.cursor = t.stageCursor
	t.db.sweepRows = t.stageRows
	t.db.sweepNumber = t.stageSweep
	if t.stageReady {
		t.db.ready = true
	}
	for id, fam := range t.stageFacts {
		if fam != nil {
			copied := *fam
			rec := t.db.records[id]
			rec.domainFamily = &copied
			t.db.records[id] = rec
		}
	}
	return nil
}

func (t *domainFamilyFakeTx) Rollback() error {
	t.rolledBack = true
	return nil
}

type domainFamilyFakeDB struct {
	ready            bool
	cursor           string
	sweepRows        int64
	sweepNumber      int
	records          map[string]domainFamilyFakeRow
	readyProbeCalls  int
	selectBatchCalls int
	updateBatchCalls int
	markReadyCalls   int
	beginCalls       int
	beginErr         error
	commitErr        error
	readyErr         error
	readyRows        *domainFamilyFakeRows
	queryErrs        map[string]error
	execErrs         map[string]error
	onSelect         func(call int, d *domainFamilyFakeDB)
	onCommit         func(call int, d *domainFamilyFakeDB)
}

func newDomainFamilyFakeDB() *domainFamilyFakeDB {
	return &domainFamilyFakeDB{
		sweepNumber: 1,
		records:     map[string]domainFamilyFakeRow{},
		queryErrs:   map[string]error{},
		execErrs:    map[string]error{},
	}
}

func (d *domainFamilyFakeDB) Begin(context.Context) (db.Transaction, error) {
	d.beginCalls++
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	stageFacts := make(map[string]*string, len(d.records))
	for id, rec := range d.records {
		if rec.domainFamily != nil {
			copied := *rec.domainFamily
			stageFacts[id] = &copied
		}
	}
	tx := &domainFamilyFakeTx{
		db:          d,
		stageCursor: d.cursor,
		stageRows:   d.sweepRows,
		stageSweep:  d.sweepNumber,
		stageReady:  d.ready,
		stageFacts:  stageFacts,
	}
	return &domainFamilyCommitHookTx{domainFamilyFakeTx: tx, hook: d.onCommit, call: d.beginCalls}, nil
}

type domainFamilyCommitHookTx struct {
	*domainFamilyFakeTx
	hook func(call int, d *domainFamilyFakeDB)
	call int
}

func (t *domainFamilyCommitHookTx) Commit() error {
	if err := t.domainFamilyFakeTx.Commit(); err != nil {
		return err
	}
	if t.hook != nil {
		t.hook(t.call, t.db)
	}
	return nil
}

func (d *domainFamilyFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case factRecordsDomainFamilyReadySQL:
		d.readyProbeCalls++
		if d.readyErr != nil {
			return nil, d.readyErr
		}
		if d.readyRows != nil {
			return d.readyRows, nil
		}
		return &domainFamilyFakeRows{rows: [][]any{{d.ready}}}, nil
	default:
		return nil, fmt.Errorf("unexpected QueryContext query: %s", query)
	}
}

func (d *domainFamilyFakeDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected ExecContext query: %s", query)
}

func TestFactRecordsDomainFamilyBackfillFastPathWhenReady(t *testing.T) {
	t.Parallel()

	fake := newDomainFamilyFakeDB()
	fake.ready = true
	fake.records["fact-001"] = domainFamilyFakeRow{factID: "fact-001", factKind: "file"}

	report, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), nil, FactRecordsDomainFamilyBackfillOptions{})
	if err == nil {
		t.Fatal("nil database must fail")
	}
	_ = report

	report, err = RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{})
	if err != nil {
		t.Fatalf("ready pass failed: %v", err)
	}
	if !report.Ready || !report.AlreadyReady || report.MarkedReady || report.RowsUpdated != 0 || report.BatchesRun != 0 {
		t.Fatalf("unexpected ready report: %+v", report)
	}
	if fake.readyProbeCalls != 1 || fake.selectBatchCalls != 0 || fake.beginCalls != 0 {
		t.Fatalf("fast path must run 1 probe and 0 scans/txs: probe=%d select=%d begin=%d",
			fake.readyProbeCalls, fake.selectBatchCalls, fake.beginCalls)
	}
}

func TestFactRecordsDomainFamilyBackfillFailsClosedWithoutAdvancingCursor(t *testing.T) {
	t.Parallel()

	fake := newDomainFamilyFakeDB()
	fake.cursor = "fact-000"
	fake.records["fact-001"] = domainFamilyFakeRow{factID: "fact-001", factKind: "file"}
	fake.records["fact-002"] = domainFamilyFakeRow{factID: "fact-002", factKind: "unmapped_future_kind"}

	_, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
		BatchesPerPass: 5,
		PageSize:       10,
	})
	if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("error = %v, want wrapping facts.ErrUnknownFactDomainFamily", err)
	}
	if !strings.Contains(err.Error(), "fact-002") || !strings.Contains(err.Error(), "unmapped_future_kind") {
		t.Fatalf("error %q must name fact_id and fact_kind", err.Error())
	}
	if fake.cursor != "fact-000" || fake.updateBatchCalls != 0 || fake.ready {
		t.Fatalf("cursor/writes mutated on fail-closed rollback: cursor=%q updates=%d ready=%v",
			fake.cursor, fake.updateBatchCalls, fake.ready)
	}
}

func TestFactRecordsDomainFamilyBackfillBoundedPassAndTwoSweepInvariant(t *testing.T) {
	t.Parallel()

	fake := newDomainFamilyFakeDB()
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("fact-%03d", i)
		fake.records[id] = domainFamilyFakeRow{factID: id, factKind: "file"}
	}
	preFilled := "code"
	fake.records["fact-006"] = domainFamilyFakeRow{factID: "fact-006", factKind: "content", domainFamily: &preFilled}

	// Pass 1: bounded to 2 batches of pageSize 2 -> updates 4 rows, persists DB cursor at fact-004.
	r1, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
		BatchesPerPass: 2,
		PageSize:       2,
		PassBudget:     time.Minute,
	})
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if r1.RowsUpdated != 4 || r1.BatchesRun != 2 || r1.SweepComplete || r1.Ready || r1.CursorFactID != "fact-004" {
		t.Fatalf("pass 1 report = %+v, want RowsUpdated=4 BatchesRun=2 SweepComplete=false Ready=false Cursor=fact-004", r1)
	}
	if fake.cursor != "fact-004" || fake.sweepRows != 4 || fake.sweepNumber != 1 {
		t.Fatalf("durable progress after pass 1 = cursor:%q rows:%d sweep:%d", fake.cursor, fake.sweepRows, fake.sweepNumber)
	}

	// Pass 2 resumes from DB cursor fact-004, updates fact-005 (< pageSize -> EOF with sweepRows=5 > 0):
	// resets cursor to "" and advances sweep_number=2, SweepComplete=true, Ready=false.
	r2, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
		BatchesPerPass: 5,
		PageSize:       2,
		PassBudget:     time.Minute,
	})
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if r2.RowsUpdated != 1 || !r2.SweepComplete || r2.Ready || r2.MarkedReady || fake.cursor != "" || fake.sweepRows != 0 || fake.sweepNumber != 2 {
		t.Fatalf("pass 2 report/progress = %+v / (cursor=%q rows=%d sweep=%d)", r2, fake.cursor, fake.sweepRows, fake.sweepNumber)
	}

	// Simulate an old writer inserting a NULL row behind previous cursor between Sweep 1 and Sweep 2.
	fake.records["fact-000"] = domainFamilyFakeRow{factID: "fact-000", factKind: "aws_resource"}

	// Pass 3 (Sweep 2) catches fact-000, hits EOF with sweepRows=1 > 0 -> resets to sweep 3, NOT ready!
	r3, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
		BatchesPerPass: 5,
		PageSize:       2,
		PassBudget:     time.Minute,
	})
	if err != nil {
		t.Fatalf("pass 3: %v", err)
	}
	if r3.RowsUpdated != 1 || !r3.SweepComplete || r3.Ready || fake.ready || fake.sweepNumber != 3 {
		t.Fatalf("pass 3 report = %+v, want SweepComplete=true Ready=false sweep=3", r3)
	}
	if got := fake.records["fact-000"].domainFamily; got == nil || *got != "cloud_infra" {
		t.Fatalf("fact-000 domain_family = %v, want cloud_infra", got)
	}

	// Pass 4 (Sweep 3) walks '' -> EOF with 0 rows updated -> stamps marker and marks Ready.
	r4, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
		BatchesPerPass: 5,
		PageSize:       2,
		PassBudget:     time.Minute,
	})
	if err != nil {
		t.Fatalf("pass 4: %v", err)
	}
	if !r4.SweepComplete || !r4.Ready || !r4.MarkedReady || r4.RowsUpdated != 0 || !fake.ready {
		t.Fatalf("pass 4 report = %+v, want MarkedReady=true Ready=true", r4)
	}

	// Pass 5 hits marker fast path.
	r5, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{})
	if err != nil {
		t.Fatalf("pass 5: %v", err)
	}
	if !r5.AlreadyReady || !r5.Ready || fake.markReadyCalls != 1 {
		t.Fatalf("pass 5 report = %+v, markReadyCalls=%d", r5, fake.markReadyCalls)
	}
}

func TestFactRecordsDomainFamilyUpdateSQLIsGuarded(t *testing.T) {
	t.Parallel()

	for _, fragment := range []string{
		"FROM unnest($1::text[], $2::text[], $3::text[]) AS v(fact_id, fact_kind, domain_family)",
		"WHERE f.fact_id = v.fact_id",
		"AND f.domain_family IS NULL",
		"AND f.fact_kind = v.fact_kind",
	} {
		if !strings.Contains(updateFactRecordsDomainFamilyBatchSQL, fragment) {
			t.Fatalf("updateFactRecordsDomainFamilyBatchSQL missing guard %q", fragment)
		}
	}
	for _, fragment := range []string{
		"WHERE fact_id > $1",
		"AND domain_family IS NULL",
		"ORDER BY fact_id ASC",
		"LIMIT $2",
	} {
		if !strings.Contains(selectFactRecordsDomainFamilyBatchSQL, fragment) {
			t.Fatalf("selectFactRecordsDomainFamilyBatchSQL missing keyset clause %q", fragment)
		}
	}
}

func TestFactRecordsDomainFamilyBackfillSkippedUpdateDoesNotStampReady(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		pageSize int
	}{
		{name: "partial_final_batch", pageSize: 5},
		{name: "full_page_then_empty_eof", pageSize: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newDomainFamilyFakeDB()
			fake.records["fact-001"] = domainFamilyFakeRow{factID: "fact-001", factKind: "file"}
			fake.onSelect = func(call int, d *domainFamilyFakeDB) {
				if call == 1 {
					rec := d.records["fact-001"]
					rec.factKind = "content"
					d.records["fact-001"] = rec
				}
			}

			r1, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
				BatchesPerPass: 5,
				PageSize:       tc.pageSize,
				PassBudget:     time.Minute,
			})
			if err != nil {
				t.Fatalf("pass 1: %v", err)
			}
			if !r1.SweepComplete || r1.Ready || r1.MarkedReady || r1.RowsUpdated != 0 || fake.ready || fake.markReadyCalls != 0 {
				t.Fatalf("skipped update must not stamp ready: report=%+v fakeReady=%v markCalls=%d", r1, fake.ready, fake.markReadyCalls)
			}
			if fake.records["fact-001"].domainFamily != nil {
				t.Fatalf("fact-001 must remain NULL after concurrent fact_kind rewrite")
			}

			r2, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
				BatchesPerPass: 5,
				PageSize:       tc.pageSize,
				PassBudget:     time.Minute,
			})
			if err != nil {
				t.Fatalf("pass 2: %v", err)
			}
			if r2.RowsUpdated != 1 || !r2.SweepComplete || r2.Ready || fake.ready {
				t.Fatalf("pass 2 must fill skipped row without stamping ready yet: report=%+v fakeReady=%v", r2, fake.ready)
			}

			r3, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), fake, FactRecordsDomainFamilyBackfillOptions{
				BatchesPerPass: 5,
				PageSize:       tc.pageSize,
				PassBudget:     time.Minute,
			})
			if err != nil {
				t.Fatalf("pass 3: %v", err)
			}
			if !r3.SweepComplete || !r3.Ready || !r3.MarkedReady || !fake.ready {
				t.Fatalf("pass 3 clean zero-observation sweep must stamp ready: report=%+v fakeReady=%v", r3, fake.ready)
			}
		})
	}
}

func TestFactRecordsDomainFamilyReadyErrorAndEmptyPaths(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("probe boom")

	if ready, err := FactRecordsDomainFamilyReady(context.Background(), nil); ready || err == nil {
		t.Fatalf("nil queryer = (%v, %v), want (false, err)", ready, err)
	}

	cases := []struct {
		name      string
		setup     func(*domainFamilyFakeDB)
		wantErrIs error
	}{
		{
			name:      "query_error",
			setup:     func(d *domainFamilyFakeDB) { d.readyErr = sentinel },
			wantErrIs: sentinel,
		},
		{
			name:      "empty_rows_nil_err",
			setup:     func(d *domainFamilyFakeDB) { d.readyRows = &domainFamilyFakeRows{} },
			wantErrIs: nil,
		},
		{
			name:      "empty_rows_iter_err",
			setup:     func(d *domainFamilyFakeDB) { d.readyRows = &domainFamilyFakeRows{iterErr: sentinel} },
			wantErrIs: sentinel,
		},
		{
			name:      "scan_error",
			setup:     func(d *domainFamilyFakeDB) { d.readyRows = &domainFamilyFakeRows{rows: [][]any{{true}}, scanErr: sentinel} },
			wantErrIs: sentinel,
		},
		{
			name:      "post_scan_iter_err",
			setup:     func(d *domainFamilyFakeDB) { d.readyRows = &domainFamilyFakeRows{rows: [][]any{{true}}, iterErr: sentinel} },
			wantErrIs: sentinel,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newDomainFamilyFakeDB()
			tc.setup(fake)
			ready, err := FactRecordsDomainFamilyReady(context.Background(), fake)
			if ready {
				t.Fatalf("ready = true, want false")
			}
			if tc.wantErrIs == nil {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
			} else if !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("err = %v, want errors.Is(%v)", err, tc.wantErrIs)
			}
		})
	}
}

func TestRunFactRecordsDomainFamilyBatchErrorPaths(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("batch boom")
	cases := []struct {
		name      string
		pageSize  int
		setup     func(*domainFamilyFakeDB)
		wantErrIs error
	}{
		{
			name:      "begin_error",
			pageSize:  1,
			setup:     func(d *domainFamilyFakeDB) { d.beginErr = sentinel },
			wantErrIs: sentinel,
		},
		{
			name:      "seed_progress_error",
			pageSize:  1,
			setup:     func(d *domainFamilyFakeDB) { d.execErrs[seedFactRecordsDomainFamilyProgressSQL] = sentinel },
			wantErrIs: sentinel,
		},
		{
			name:      "lock_progress_error",
			pageSize:  1,
			setup:     func(d *domainFamilyFakeDB) { d.queryErrs[lockFactRecordsDomainFamilyProgressSQL] = sentinel },
			wantErrIs: sentinel,
		},
		{
			name:      "select_batch_error",
			pageSize:  1,
			setup:     func(d *domainFamilyFakeDB) { d.queryErrs[selectFactRecordsDomainFamilyBatchSQL] = sentinel },
			wantErrIs: sentinel,
		},
		{
			name:     "map_unknown_kind_error",
			pageSize: 1,
			setup: func(d *domainFamilyFakeDB) {
				d.records["fact-1"] = domainFamilyFakeRow{factID: "fact-1", factKind: "unknown.kind"}
			},
			wantErrIs: facts.ErrUnknownFactDomainFamily,
		},
		{
			name:     "apply_batch_error",
			pageSize: 1,
			setup: func(d *domainFamilyFakeDB) {
				d.records["fact-1"] = domainFamilyFakeRow{factID: "fact-1", factKind: "file"}
				d.execErrs[updateFactRecordsDomainFamilyBatchSQL] = sentinel
			},
			wantErrIs: sentinel,
		},
		{
			name:     "save_progress_error",
			pageSize: 1,
			setup: func(d *domainFamilyFakeDB) {
				d.records["fact-1"] = domainFamilyFakeRow{factID: "fact-1", factKind: "file"}
				d.execErrs[updateFactRecordsDomainFamilyProgressSQL] = sentinel
			},
			wantErrIs: sentinel,
		},
		{
			name:     "commit_batch_error",
			pageSize: 1,
			setup: func(d *domainFamilyFakeDB) {
				d.records["fact-1"] = domainFamilyFakeRow{factID: "fact-1", factKind: "file"}
				d.commitErr = sentinel
			},
			wantErrIs: sentinel,
		},
		{
			name:     "finish_sweep_reset_error",
			pageSize: 5,
			setup: func(d *domainFamilyFakeDB) {
				d.records["fact-1"] = domainFamilyFakeRow{factID: "fact-1", factKind: "file"}
				d.execErrs[updateFactRecordsDomainFamilyProgressSQL] = sentinel
			},
			wantErrIs: sentinel,
		},
		{
			name:     "finish_sweep_mark_ready_error",
			pageSize: 5,
			setup: func(d *domainFamilyFakeDB) {
				d.execErrs[markFactRecordsDomainFamilyReadySQL] = sentinel
			},
			wantErrIs: sentinel,
		},
		{
			name:     "finish_sweep_commit_ready_error",
			pageSize: 5,
			setup: func(d *domainFamilyFakeDB) {
				d.commitErr = sentinel
			},
			wantErrIs: sentinel,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newDomainFamilyFakeDB()
			tc.setup(fake)
			var report FactRecordsDomainFamilyBackfillReport
			done, err := runFactRecordsDomainFamilyBatch(context.Background(), fake, tc.pageSize, &report)
			if done {
				t.Fatalf("done = true on error, want false")
			}
			if !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("err = %v, want errors.Is(%v)", err, tc.wantErrIs)
			}
		})
	}
}
