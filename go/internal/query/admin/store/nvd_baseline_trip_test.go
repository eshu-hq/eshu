// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type nvdTripLatchQueryer struct {
	found         bool
	readErr       error
	open          bool
	high          int64
	page          bool
	quiet         int64
	eligible      bool
	streak        int64
	sampledAt     time.Time
	revision      int64
	writeAffected int64
	writeQuery    string
	writeArgs     []any
}

func (q *nvdTripLatchQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if q.readErr != nil {
		return nil, q.readErr
	}
	return &nvdTripLatchRows{q: q}, nil
}

func (q *nvdTripLatchQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	q.writeQuery = query
	q.writeArgs = append([]any(nil), args...)
	return nvdTripLatchResult(q.writeAffected), nil
}

type nvdTripLatchResult int64

func (r nvdTripLatchResult) LastInsertId() (int64, error) { return 0, nil }
func (r nvdTripLatchResult) RowsAffected() (int64, error) { return int64(r), nil }

type nvdTripLatchRows struct {
	q    *nvdTripLatchQueryer
	done bool
}

func (r *nvdTripLatchRows) Next() bool {
	if r.done || !r.q.found {
		return false
	}
	r.done = true
	return true
}

func (r *nvdTripLatchRows) Scan(dest ...any) error {
	if len(dest) != 8 {
		return errors.New("expected 8 latch columns")
	}
	*dest[0].(*sql.NullBool) = sql.NullBool{Bool: r.q.open, Valid: true}
	*dest[1].(*sql.NullInt64) = sql.NullInt64{Int64: r.q.high, Valid: true}
	*dest[2].(*sql.NullBool) = sql.NullBool{Bool: r.q.page, Valid: true}
	*dest[3].(*sql.NullInt64) = sql.NullInt64{Int64: r.q.quiet, Valid: true}
	*dest[4].(*sql.NullBool) = sql.NullBool{Bool: r.q.eligible, Valid: true}
	*dest[5].(*sql.NullInt64) = sql.NullInt64{Int64: r.q.streak, Valid: true}
	*dest[6].(*sql.NullTime) = sql.NullTime{Time: r.q.sampledAt, Valid: true}
	*dest[7].(*sql.NullInt64) = sql.NullInt64{Int64: r.q.revision, Valid: true}
	return nil
}

func (r *nvdTripLatchRows) Err() error   { return nil }
func (r *nvdTripLatchRows) Close() error { return nil }

func TestPostgresStoreNVDBaselineTripLatchAdapterRoundTrip(t *testing.T) {
	t.Parallel()

	sampledAt := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	q := &nvdTripLatchQueryer{
		found:         true,
		open:          true,
		high:          2,
		page:          true,
		quiet:         6,
		eligible:      true,
		streak:        3,
		sampledAt:     sampledAt,
		revision:      7,
		writeAffected: 1,
	}
	ps := &postgresStore{database: q}
	latchStore := ps.NVDBaselineTripLatchStore()
	if latchStore == nil {
		t.Fatal("NVDBaselineTripLatchStore() = nil, want non-nil adapter")
	}

	got, found, err := latchStore.ReadNVDBaselineTripLatch(context.Background(), "run-1")
	if err != nil || !found {
		t.Fatalf("ReadNVDBaselineTripLatch = (%+v, %v, %v), want found row", got, found, err)
	}
	want := coordvuln.NVDBaselineTripLatch{
		State: coordvuln.NVDBaselineTripState{
			Open:             true,
			ConsecutiveHigh:  2,
			Page:             true,
			ReEnableSamples:  6,
			ReEnableEligible: true,
			SoftQuietStreak:  3,
		},
		SampledAt: sampledAt,
		Revision:  7,
	}
	if got != want {
		t.Fatalf("read latch = %+v, want %+v", got, want)
	}

	applied, err := latchStore.WriteNVDBaselineTripLatch(context.Background(), "run-1", coordvuln.NVDBaselineTripLatch{
		State:     coordvuln.NVDBaselineTripState{},
		SampledAt: sampledAt,
	}, 7)
	if err != nil || !applied {
		t.Fatalf("WriteNVDBaselineTripLatch = (%v, %v), want applied", applied, err)
	}
	if !strings.Contains(q.writeQuery, "UPDATE vulnerability_nvd_baseline_trip_latches") {
		t.Fatalf("unexpected write query: %s", q.writeQuery)
	}
	if len(q.writeArgs) != 9 || q.writeArgs[0] != "run-1" || q.writeArgs[8] != int64(7) {
		t.Fatalf("write args = %#v, want run-1 and expected revision 7", q.writeArgs)
	}
}

func TestPostgresStoreNVDBaselineTripLatchAdapterNilDatabase(t *testing.T) {
	t.Parallel()
	ps := &postgresStore{}
	if got := ps.NVDBaselineTripLatchStore(); got != nil {
		t.Fatalf("nil database NVDBaselineTripLatchStore() = %v, want nil", got)
	}
}

func TestPostgresStoreNVDBaselineTripLatchAdapterNotFoundAndError(t *testing.T) {
	t.Parallel()

	notFoundStore := (&postgresStore{database: &nvdTripLatchQueryer{found: false}}).NVDBaselineTripLatchStore()
	got, found, err := notFoundStore.ReadNVDBaselineTripLatch(context.Background(), "missing-run")
	if err != nil || found || got != (coordvuln.NVDBaselineTripLatch{}) {
		t.Fatalf("not found read = (%+v, %v, %v), want zero latch, found=false, err=nil", got, found, err)
	}

	wantErr := errors.New("connection lost")
	errStore := (&postgresStore{database: &nvdTripLatchQueryer{readErr: wantErr}}).NVDBaselineTripLatchStore()
	got, found, err = errStore.ReadNVDBaselineTripLatch(context.Background(), "err-run")
	if !errors.Is(err, wantErr) || found || got != (coordvuln.NVDBaselineTripLatch{}) {
		t.Fatalf("error read = (%+v, %v, %v), want wrapped %v, found=false", got, found, err, wantErr)
	}
}
