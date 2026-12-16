// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type domainFamilyWrapperStep struct {
	matchSQL string
	rows     [][]any
	affected int64
	err      error
}

type domainFamilyWrapperDB struct {
	steps []domainFamilyWrapperStep
	idx   int
}

func (d *domainFamilyWrapperDB) next(kind, query string) (domainFamilyWrapperStep, error) {
	if d.idx >= len(d.steps) {
		return domainFamilyWrapperStep{}, fmt.Errorf("unexpected %s query %q", kind, query)
	}
	st := d.steps[d.idx]
	d.idx++
	if st.matchSQL != "" && !strings.Contains(query, st.matchSQL) {
		return domainFamilyWrapperStep{}, fmt.Errorf("step %d query %q missing %q", d.idx-1, query, st.matchSQL)
	}
	return st, st.err
}

func (d *domainFamilyWrapperDB) Begin(context.Context) (db.Transaction, error) { return d, nil }
func (d *domainFamilyWrapperDB) Commit() error                                 { return nil }
func (d *domainFamilyWrapperDB) Rollback() error                               { return nil }

func (d *domainFamilyWrapperDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	st, err := d.next("exec", query)
	if err != nil {
		return nil, err
	}
	return domainFamilyWrapperResult(st.affected), nil
}

func (d *domainFamilyWrapperDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	st, err := d.next("query", query)
	if err != nil {
		return nil, err
	}
	return &domainFamilyWrapperRows{data: st.rows}, nil
}

type domainFamilyWrapperResult int64

func (r domainFamilyWrapperResult) LastInsertId() (int64, error) { return 0, nil }
func (r domainFamilyWrapperResult) RowsAffected() (int64, error) { return int64(r), nil }

type domainFamilyWrapperRows struct {
	data [][]any
	pos  int
}

func (r *domainFamilyWrapperRows) Next() bool {
	if r.pos >= len(r.data) {
		return false
	}
	r.pos++
	return true
}

func (r *domainFamilyWrapperRows) Scan(dest ...any) error {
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

func (r *domainFamilyWrapperRows) Err() error   { return nil }
func (r *domainFamilyWrapperRows) Close() error { return nil }

func TestFactRecordsDomainFamilyBackfillWrapper(t *testing.T) {
	t.Parallel()

	if ready, err := FactRecordsDomainFamilyReady(context.Background(), nil); ready || err == nil {
		t.Fatalf("FactRecordsDomainFamilyReady(nil) = (%v, %v), want (false, err)", ready, err)
	}
	if _, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), nil, FactRecordsDomainFamilyBackfillOptions{}); err == nil {
		t.Fatal("RunFactRecordsDomainFamilyBackfillPass(nil) = nil, want error")
	}

	sentinel := errors.New("ready probe err")
	if _, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), &domainFamilyWrapperDB{
		steps: []domainFamilyWrapperStep{{err: sentinel}},
	}, FactRecordsDomainFamilyBackfillOptions{}); !errors.Is(err, sentinel) {
		t.Fatalf("ready probe err = %v, want %v", err, sentinel)
	}

	fast, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), &domainFamilyWrapperDB{
		steps: []domainFamilyWrapperStep{
			{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{true}}},
		},
	}, FactRecordsDomainFamilyBackfillOptions{})
	if err != nil || !fast.Ready || !fast.AlreadyReady || fast.BatchesRun != 0 {
		t.Fatalf("already-ready fast path = (%+v, %v)", fast, err)
	}

	delegated := &domainFamilyWrapperDB{steps: []domainFamilyWrapperStep{
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "fact_records_domain_family_backfill_markers", rows: [][]any{{false}}},
		{matchSQL: "pg_relation_size", rows: [][]any{{"r", int64(20)}}},
		{matchSQL: "INSERT INTO fact_records_domain_family_backfill_progress"},
		{matchSQL: "FOR UPDATE", rows: [][]any{{"ctid:(0,0)", int64(0), 1}}},
		{matchSQL: "ORDER BY ctid ASC", rows: nil},
		{matchSQL: "UPDATE fact_records_domain_family_backfill_progress"},
	}}
	rep, err := RunFactRecordsDomainFamilyBackfillPass(context.Background(), delegated, FactRecordsDomainFamilyBackfillOptions{
		BatchesPerPass: 2, PageSize: 2, BlocksPerBatch: 10, MaxEmptyRangesPerPass: 1,
	})
	if err != nil || rep.EmptyRangesSkipped != 1 || rep.CursorFactID != "ctid:(10,0)" || rep.Ready {
		t.Fatalf("delegated ctid pass = (%+v, %v)", rep, err)
	}
}
