// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type call struct {
	tx    int
	query string
	args  []any
}

type reply struct {
	rows     [][]any
	affected int64
	err      error
}

type scriptedDB struct {
	handler   func(call) reply
	calls     []call
	begins    int
	commits   int
	rollbacks int
}

func (d *scriptedDB) Begin(context.Context) (db.Transaction, error) {
	d.begins++
	return &scriptedTx{db: d, id: d.begins}, nil
}

func (d *scriptedDB) queriesIn(tx int) []string {
	var out []string
	for _, c := range d.calls {
		if c.tx == tx {
			out = append(out, c.query)
		}
	}
	return out
}

func (d *scriptedDB) callsFor(query string) []call {
	var out []call
	for _, c := range d.calls {
		if c.query == query {
			out = append(out, c)
		}
	}
	return out
}

type scriptedTx struct {
	db     *scriptedDB
	id     int
	closed bool
}

func (t *scriptedTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	c := call{tx: t.id, query: query, args: args}
	t.db.calls = append(t.db.calls, c)
	r := t.db.handler(c)
	return scriptedResult(r.affected), r.err
}

func (t *scriptedTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	c := call{tx: t.id, query: query, args: args}
	t.db.calls = append(t.db.calls, c)
	r := t.db.handler(c)
	if r.err != nil {
		return nil, r.err
	}
	return &scriptedRows{rows: r.rows}, nil
}

func (t *scriptedTx) QueryRowContext(context.Context, string, ...any) db.Row {
	return scriptedRow{}
}

func (t *scriptedTx) Commit() error {
	if !t.closed {
		t.closed = true
		t.db.commits++
	}
	return nil
}

func (t *scriptedTx) Rollback() error {
	if !t.closed {
		t.closed = true
		t.db.rollbacks++
	}
	return nil
}

type scriptedResult int64

func (r scriptedResult) LastInsertId() (int64, error) { return 0, nil }
func (r scriptedResult) RowsAffected() (int64, error) { return int64(r), nil }

type scriptedRow struct{}

func (scriptedRow) Scan(...any) error { return sql.ErrNoRows }

type scriptedRows struct {
	rows [][]any
	idx  int
}

func (r *scriptedRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *scriptedRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch ptr := dest[i].(type) {
		case *string:
			*ptr = row[i].(string)
		case *bool:
			*ptr = row[i].(bool)
		default:
			return fmt.Errorf("unsupported scan type %T", dest[i])
		}
	}
	return nil
}

func (r *scriptedRows) Err() error   { return nil }
func (r *scriptedRows) Close() error { return nil }

type script struct {
	sets     []string
	supports int64
	deleted  int64
	override func(call) (reply, bool)
}

func (s script) handle(c call) reply {
	if s.override != nil {
		if r, ok := s.override(c); ok {
			return r
		}
	}
	switch c.query {
	case censusSetsQuery:
		limit := c.args[1].(int)
		listed := s.sets
		if len(listed) > limit {
			listed = listed[:limit]
		}
		rows := make([][]any, 0, len(listed))
		for _, id := range listed {
			rows = append(rows, []any{id})
		}
		return reply{rows: rows}
	case tryLockQuery:
		ids := c.args[0].([]string)
		rows := make([][]any, 0, len(ids))
		for _, id := range ids {
			rows = append(rows, []any{id, true})
		}
		return reply{rows: rows}
	case classifyQuery:
		ids := c.args[0].([]string)
		rows := make([][]any, 0, len(ids))
		for _, id := range ids {
			rows = append(rows, []any{id, true, true})
		}
		return reply{rows: rows}
	case deleteSupportsQuery:
		return reply{affected: s.supports}
	case deleteSetsQuery:
		return reply{affected: s.deleted}
	case settleQuery:
		return reply{}
	}
	return reply{}
}

func sweepWith(t *testing.T, s script, opts Options) (Result, *scriptedDB, error) {
	t.Helper()
	database := &scriptedDB{handler: s.handle}
	res, err := Sweep(context.Background(), database, opts)
	return res, database, err
}

func TestSweepDeletesDisabledRunsCensusOnly(t *testing.T) {
	t.Parallel()

	res, database, err := sweepWith(t, script{sets: []string{"aa", "bb"}}, Options{Deletes: false})
	if err != nil {
		t.Fatalf("Sweep() error = %v", err)
	}
	if res.Census.UnreferencedSets != 2 {
		t.Fatalf("UnreferencedSets = %d, want 2", res.Census.UnreferencedSets)
	}
	if database.begins != 1 || database.commits != 0 || database.rollbacks != 1 {
		t.Fatalf("tx counts begins=%d commits=%d rollbacks=%d, want 1/0/1 (read-only census)", database.begins, database.commits, database.rollbacks)
	}
	if len(database.callsFor(deleteSupportsQuery)) != 0 || len(database.callsFor(deleteSetsQuery)) != 0 {
		t.Fatal("DELETE statement issued while Deletes=false")
	}
}

func TestSweepBatchRunsInFixedOrderAndClampsBatchRows(t *testing.T) {
	t.Parallel()

	res, database, err := sweepWith(t, script{
		sets:     []string{"set-1", "set-2"},
		supports: 12,
		deleted:  2,
	}, Options{
		Deletes:   true,
		BatchRows: 50_000, // must clamp to BatchRows (10,000)
	})
	if err != nil {
		t.Fatalf("Sweep() error = %v", err)
	}
	wantBatch := []string{
		setLockTimeoutQuery, tryLockQuery, classifyQuery,
		deleteSupportsQuery, deleteSetsQuery, settleQuery,
	}
	if got := database.queriesIn(2); !reflect.DeepEqual(got, wantBatch) {
		t.Fatalf("batch order = %v, want %v", got, wantBatch)
	}
	if got := database.callsFor(setLockTimeoutQuery)[0].args[0]; got != "500ms" {
		t.Fatalf("lock_timeout = %v, want 500ms", got)
	}
	if got := database.callsFor(deleteSupportsQuery)[0].args[2]; got != BatchRows {
		t.Fatalf("deleteSupports limit = %v, want clamped %d", got, BatchRows)
	}
	if res.SetsSwept != 2 || res.Batches != 1 {
		t.Fatalf("SetsSwept=%d Batches=%d, want 2/1", res.SetsSwept, res.Batches)
	}
	if res.RowsSwept[SupportsTable] != 12 || res.RowsSwept[SupportSetsTable] != 2 {
		t.Fatalf("RowsSwept = %v, want supports=12 sets=2", res.RowsSwept)
	}
}

func TestSweepContinuesLargeSetAcrossBoundedTransactions(t *testing.T) {
	t.Parallel()

	deleteCall := 0
	s := script{
		sets: []string{"big-set"},
		override: func(c call) (reply, bool) {
			switch c.query {
			case deleteSupportsQuery:
				deleteCall++
				if deleteCall == 1 {
					return reply{affected: 5}, true
				}
				return reply{affected: 2}, true
			case deleteSetsQuery:
				if deleteCall == 1 {
					return reply{affected: 0}, true
				}
				return reply{affected: 1}, true
			case settleQuery:
				if deleteCall == 1 {
					return reply{rows: [][]any{{"big-set"}}}, true
				}
				return reply{}, true
			}
			return reply{}, false
		},
	}

	res, _, err := sweepWith(t, s, Options{Deletes: true, BatchRows: 5})
	if err != nil {
		t.Fatalf("Sweep() error = %v", err)
	}
	if res.Batches != 2 || res.SetsSwept != 1 {
		t.Fatalf("Batches=%d SetsSwept=%d, want 2/1", res.Batches, res.SetsSwept)
	}
	if res.RowsSwept[SupportsTable] != 7 || res.RowsSwept[SupportSetsTable] != 1 {
		t.Fatalf("RowsSwept = %v, want supports=7 sets=1", res.RowsSwept)
	}
	if res.Skipped[SkipLockBusy] != 0 {
		t.Fatalf("Skipped[lock_busy] = %d, want 0 for normal continuation", res.Skipped[SkipLockBusy])
	}
}

func TestSweepHandlesLockTimeoutSkipIneligibleAndDeadlock(t *testing.T) {
	t.Parallel()

	t.Run("55P03 rolls back batch counts lock_timeout and continues", func(t *testing.T) {
		t.Parallel()
		batchNum := 0
		s := script{
			sets:     []string{"set-1", "set-2"},
			supports: 3,
			deleted:  1,
			override: func(c call) (reply, bool) {
				if c.query == deleteSupportsQuery {
					batchNum++
					if batchNum == 1 {
						return reply{err: &pgconn.PgError{Code: "55P03", Message: "lock timeout"}}, true
					}
				}
				return reply{}, false
			},
		}
		res, _, err := sweepWith(t, s, Options{Deletes: true, BatchSets: 1})
		if err != nil {
			t.Fatalf("Sweep() error = %v, want nil on 55P03", err)
		}
		if res.Skipped[SkipLockTimeout] != 1 || res.SetsSwept != 1 || res.Batches != 1 {
			t.Fatalf("result = %+v, want lock_timeout=1 swept=1 batches=1", res)
		}
	})

	t.Run("40P01 deadlock surfaces error visibly", func(t *testing.T) {
		t.Parallel()
		s := script{
			sets: []string{"set-1"},
			override: func(c call) (reply, bool) {
				if c.query == deleteSupportsQuery {
					return reply{err: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}}, true
				}
				return reply{}, false
			},
		}
		_, _, err := sweepWith(t, s, Options{Deletes: true})
		if err == nil {
			t.Fatal("Sweep() error = nil, want 40P01 deadlock error")
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40P01" {
			t.Fatalf("error = %v, want wrapped 40P01", err)
		}
	})

	t.Run("classify ineligible and busy sets", func(t *testing.T) {
		t.Parallel()
		s := script{
			sets: []string{"busy-advisory", "busy-row", "ineligible-ref"},
			override: func(c call) (reply, bool) {
				switch c.query {
				case tryLockQuery:
					return reply{rows: [][]any{
						{"busy-advisory", false},
						{"busy-row", true},
						{"ineligible-ref", true},
					}}, true
				case classifyQuery:
					return reply{rows: [][]any{
						{"busy-row", true, false},
						{"ineligible-ref", false, false},
					}}, true
				}
				return reply{}, false
			},
		}
		res, database, err := sweepWith(t, s, Options{Deletes: true})
		if err != nil {
			t.Fatalf("Sweep() error = %v", err)
		}
		if res.Skipped[SkipLockBusy] != 2 || res.Skipped[SkipIneligible] != 1 {
			t.Fatalf("Skipped = %v, want lock_busy=2 ineligible=1", res.Skipped)
		}
		if res.Batches != 0 || database.commits != 0 {
			t.Fatalf("Batches=%d commits=%d, want 0/0 when nothing claimed", res.Batches, database.commits)
		}
	})

	t.Run("row cap and deadline stop pass cleanly", func(t *testing.T) {
		t.Parallel()
		s := script{sets: []string{"s1", "s2", "s3"}, supports: 10, deleted: 1}
		res, _, err := sweepWith(t, s, Options{Deletes: true, BatchSets: 1, RowCap: 10})
		if err != nil {
			t.Fatalf("Sweep() error = %v", err)
		}
		if res.Capped != CapRows || res.Batches != 1 {
			t.Fatalf("Capped=%q Batches=%d, want rows/1", res.Capped, res.Batches)
		}

		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		calls := 0
		res2, _, err := sweepWith(t, s, Options{
			Deletes:   true,
			BatchSets: 1,
			Deadline:  now.Add(time.Second),
			now: func() time.Time {
				calls++
				if calls >= 2 {
					return now.Add(2 * time.Second)
				}
				return now
			},
		})
		if err != nil {
			t.Fatalf("Sweep() deadline error = %v", err)
		}
		if res2.Capped != CapDeadline || res2.Batches != 1 {
			t.Fatalf("Capped=%q Batches=%d, want deadline/1", res2.Capped, res2.Batches)
		}
	})
}
