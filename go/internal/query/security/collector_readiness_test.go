// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubReadinessQueryer struct {
	rows      db.Rows
	err       error
	lastQuery string
}

func (q *stubReadinessQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.lastQuery = query
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

type stubReadinessRows struct {
	vals    []int
	idx     int
	scanErr error
	rowsErr error
	closed  bool
}

func (r *stubReadinessRows) Next() bool {
	if len(r.vals) == 0 || r.idx > 0 {
		return false
	}
	r.idx++
	return true
}

func (r *stubReadinessRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	for i := range dest {
		if ptr, ok := dest[i].(*int); ok && i < len(r.vals) {
			*ptr = r.vals[i]
		}
	}
	return nil
}

func (r *stubReadinessRows) Err() error { return r.rowsErr }
func (r *stubReadinessRows) Close() error {
	r.closed = true
	return nil
}

func TestPostgresCollectorReadinessSummaryStoreNilAndDecoding(t *testing.T) {
	t.Parallel()

	if store := NewPostgresCollectorReadinessSummaryStoreWithReadStore(nil); store != nil {
		t.Fatalf("NewPostgresCollectorReadinessSummaryStoreWithReadStore(nil) = %#v, want nil", store)
	}
	if _, err := (PostgresCollectorReadinessSummaryStore{}).SummarizeCollectorReadiness(context.Background()); err == nil {
		t.Fatal("zero-value store expected error on nil reader")
	}

	sqlText := CollectorReadinessSummarySQL()
	if !strings.Contains(sqlText, "collector_instances") || !strings.Contains(sqlText, "workflow_work_items") {
		t.Fatalf("CollectorReadinessSummarySQL missing expected tables:\n%s", sqlText)
	}
	if strings.Contains(sqlText, "fact_records") {
		t.Fatalf("CollectorReadinessSummarySQL must never reference fact_records:\n%s", sqlText)
	}

	rows := &stubReadinessRows{vals: []int{9, 2, 1, 4, 2}}
	q := &stubReadinessQueryer{rows: rows}
	store := NewPostgresCollectorReadinessSummaryStoreWithReadStore(q)
	got, err := store.SummarizeCollectorReadiness(context.Background())
	if err != nil {
		t.Fatalf("SummarizeCollectorReadiness: %v", err)
	}
	want := PostureCollectorReadiness{
		Total:            9,
		Disabled:         2,
		Degraded:         1,
		Live:             4,
		ZeroObservations: 2,
		Available:        true,
	}
	if got != want {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
	if !rows.closed {
		t.Fatal("expected rows.Close() to be called")
	}
	if q.lastQuery != collectorReadinessSummarySQL {
		t.Fatal("expected shipped collectorReadinessSummarySQL to be executed")
	}

	emptyRows := &stubReadinessRows{}
	gotEmpty, err := NewPostgresCollectorReadinessSummaryStoreWithReadStore(&stubReadinessQueryer{rows: emptyRows}).SummarizeCollectorReadiness(context.Background())
	if err != nil {
		t.Fatalf("SummarizeCollectorReadiness(empty): %v", err)
	}
	if !gotEmpty.Available || gotEmpty.Total != 0 || !emptyRows.closed {
		t.Fatalf("empty summary = %+v closed=%v, want available zero counts and closed", gotEmpty, emptyRows.closed)
	}
}

func TestPostgresCollectorReadinessSummaryStoreWrapsErrors(t *testing.T) {
	t.Parallel()

	querySentinel := errors.New("connection refused")
	_, err := NewPostgresCollectorReadinessSummaryStoreWithReadStore(&stubReadinessQueryer{
		err: querySentinel,
	}).SummarizeCollectorReadiness(context.Background())
	if !errors.Is(err, querySentinel) {
		t.Fatalf("query error = %v, want wrapped %v", err, querySentinel)
	}

	scanSentinel := errors.New("bad column type")
	_, err = NewPostgresCollectorReadinessSummaryStoreWithReadStore(&stubReadinessQueryer{
		rows: &stubReadinessRows{vals: []int{1, 0, 0, 1, 0}, scanErr: scanSentinel},
	}).SummarizeCollectorReadiness(context.Background())
	if !errors.Is(err, scanSentinel) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanSentinel)
	}

	iterSentinel := errors.New("stream reset")
	_, err = NewPostgresCollectorReadinessSummaryStoreWithReadStore(&stubReadinessQueryer{
		rows: &stubReadinessRows{rowsErr: iterSentinel},
	}).SummarizeCollectorReadiness(context.Background())
	if !errors.Is(err, iterSentinel) {
		t.Fatalf("rows.Err = %v, want wrapped %v", err, iterSentinel)
	}
}
