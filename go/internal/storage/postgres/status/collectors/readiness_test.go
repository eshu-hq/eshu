// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectors

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubReadinessQueryer struct {
	rows      db.Rows
	err       error
	lastQuery string
	lastArgs  []any
}

func (q *stubReadinessQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.lastQuery = query
	q.lastArgs = args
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

func TestSummaryStoreNilAndDecoding(t *testing.T) {
	t.Parallel()

	if store := NewSummaryStore(nil); store != nil {
		t.Fatalf("NewSummaryStore(nil) = %#v, want nil", store)
	}
	if _, err := (*SummaryStore)(nil).SummarizeReadiness(context.Background()); err == nil {
		t.Fatal("nil store expected error on SummarizeReadiness")
	}
	if _, err := (&SummaryStore{}).SummarizeReadiness(context.Background()); err == nil {
		t.Fatal("zero-value store expected error on nil reader")
	}

	sqlText := CollectorReadinessSummarySQL
	if !strings.Contains(sqlText, "collector_instances") || !strings.Contains(sqlText, "workflow_work_items") {
		t.Fatalf("CollectorReadinessSummarySQL missing expected tables:\n%s", sqlText)
	}
	if !strings.Contains(sqlText, "t.updated_at >= $1::timestamptz") || !strings.Contains(sqlText, "s.status = 'completed'") {
		t.Fatalf("CollectorReadinessSummarySQL missing rolling-window or recovery filter:\n%s", sqlText)
	}
	if strings.Contains(sqlText, "fact_records") {
		t.Fatalf("CollectorReadinessSummarySQL must never reference fact_records:\n%s", sqlText)
	}

	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := &stubReadinessRows{vals: []int{9, 2, 1, 4, 2}}
	q := &stubReadinessQueryer{rows: rows}
	store := NewSummaryStore(q)
	store.now = func() time.Time { return fixedNow }
	got, err := store.SummarizeReadiness(context.Background())
	if err != nil {
		t.Fatalf("SummarizeReadiness: %v", err)
	}
	want := Summary{
		Total:            9,
		Disabled:         2,
		Degraded:         1,
		Live:             4,
		ZeroObservations: 2,
	}
	if got != want {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
	if !rows.closed {
		t.Fatal("expected rows.Close() to be called")
	}
	if q.lastQuery != CollectorReadinessSummarySQL {
		t.Fatal("expected shipped CollectorReadinessSummarySQL to be executed")
	}
	if len(q.lastArgs) != 1 {
		t.Fatalf("bound args = %d, want 1 cutoff timestamp", len(q.lastArgs))
	}
	wantCutoff := time.Date(2026, 6, 1, 11, 30, 0, 0, time.UTC)
	if DefaultDegradedWindow != 1800*time.Second {
		t.Fatalf("DefaultDegradedWindow = %v, want 30m (1800s)", DefaultDegradedWindow)
	}
	if gotCutoff, ok := q.lastArgs[0].(time.Time); !ok || !gotCutoff.Equal(wantCutoff) {
		t.Fatalf("cutoff arg = %#v, want %v", q.lastArgs[0], wantCutoff)
	}

	// Non-positive window falls back to DefaultDegradedWindow (30m); positive window is respected.
	for _, tc := range []struct {
		name   string
		window time.Duration
		want   time.Time
	}{
		{name: "zero_window_uses_default", window: 0, want: wantCutoff},
		{name: "negative_window_uses_default", window: -5 * time.Minute, want: wantCutoff},
		{name: "custom_positive_window", window: 10 * time.Minute, want: time.Date(2026, 6, 1, 11, 50, 0, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wq := &stubReadinessQueryer{rows: &stubReadinessRows{vals: []int{1, 0, 0, 1, 0}}}
			ws := NewSummaryStore(wq)
			ws.now = func() time.Time { return fixedNow }
			ws.window = tc.window
			if _, err := ws.SummarizeReadiness(context.Background()); err != nil {
				t.Fatalf("SummarizeReadiness(%s): %v", tc.name, err)
			}
			if gotCutoff, ok := wq.lastArgs[0].(time.Time); !ok || !gotCutoff.Equal(tc.want) {
				t.Fatalf("%s cutoff = %#v, want %v", tc.name, wq.lastArgs[0], tc.want)
			}
		})
	}

	emptyRows := &stubReadinessRows{}
	gotEmpty, err := NewSummaryStore(&stubReadinessQueryer{rows: emptyRows}).SummarizeReadiness(context.Background())
	if err != nil {
		t.Fatalf("SummarizeReadiness(empty): %v", err)
	}
	if gotEmpty != (Summary{}) || !emptyRows.closed {
		t.Fatalf("empty summary = %+v closed=%v, want zero counts and closed", gotEmpty, emptyRows.closed)
	}
}

func TestSummaryStoreWrapsErrors(t *testing.T) {
	t.Parallel()

	querySentinel := errors.New("connection refused")
	_, err := NewSummaryStore(&stubReadinessQueryer{
		err: querySentinel,
	}).SummarizeReadiness(context.Background())
	if !errors.Is(err, querySentinel) {
		t.Fatalf("query error = %v, want wrapped %v", err, querySentinel)
	}

	scanSentinel := errors.New("bad column type")
	_, err = NewSummaryStore(&stubReadinessQueryer{
		rows: &stubReadinessRows{vals: []int{1, 0, 0, 1, 0}, scanErr: scanSentinel},
	}).SummarizeReadiness(context.Background())
	if !errors.Is(err, scanSentinel) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanSentinel)
	}

	iterSentinel := errors.New("stream reset")
	_, err = NewSummaryStore(&stubReadinessQueryer{
		rows: &stubReadinessRows{rowsErr: iterSentinel},
	}).SummarizeReadiness(context.Background())
	if !errors.Is(err, iterSentinel) {
		t.Fatalf("rows.Err = %v, want wrapped %v", err, iterSentinel)
	}
}
