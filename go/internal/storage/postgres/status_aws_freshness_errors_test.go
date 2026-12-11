// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// backlogRows scripts one queued-backlog result for the error-path tests: an
// optional single row, an optional Scan failure, and an optional Err() value.
type backlogRows struct {
	hasRow  bool
	scanErr error
	errErr  error
	served  bool
}

func (r *backlogRows) Next() bool {
	if !r.hasRow || r.served {
		return false
	}
	r.served = true
	return true
}

func (r *backlogRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	seconds, ok := dest[0].(*float64)
	if !ok {
		return errors.New("backlogRows: dest[0] is not *float64")
	}
	deferred, ok := dest[1].(*int64)
	if !ok {
		return errors.New("backlogRows: dest[1] is not *int64")
	}
	*seconds, *deferred = 0, 0
	return nil
}

func (r *backlogRows) Err() error   { return r.errErr }
func (r *backlogRows) Close() error { return nil }

type backlogQueryer struct {
	rows     *backlogRows
	queryErr error
}

func (q backlogQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return q.rows, nil
}

// TestReadAWSFreshnessQueuedBacklogWrapsDatabaseErrors pins that every
// database failure on the queued-backlog read keeps its cause reachable with
// errors.Is, so retry and dead-letter classification upstream still sees the
// driver error instead of flattened text.
func TestReadAWSFreshnessQueuedBacklogWrapsDatabaseErrors(t *testing.T) {
	t.Parallel()

	cause := errors.New("driver: connection reset")
	cases := map[string]backlogQueryer{
		"query":              {queryErr: cause},
		"rows err, no row":   {rows: &backlogRows{errErr: cause}},
		"scan":               {rows: &backlogRows{hasRow: true, scanErr: cause}},
		"rows err after row": {rows: &backlogRows{hasRow: true, errErr: cause}},
	}
	for name, queryer := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, err := readAWSFreshnessQueuedBacklog(
				context.Background(),
				queryer,
				time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC),
			)
			if !errors.Is(err, cause) {
				t.Fatalf("readAWSFreshnessQueuedBacklog() error = %v, want wrapped %v", err, cause)
			}
		})
	}
}

// TestReadAWSFreshnessQueuedBacklogEmptyResultIsZero pairs the error cases
// with the success path: no row and no Err() reads as an empty backlog.
func TestReadAWSFreshnessQueuedBacklogEmptyResultIsZero(t *testing.T) {
	t.Parallel()

	age, deferred, err := readAWSFreshnessQueuedBacklog(
		context.Background(),
		backlogQueryer{rows: &backlogRows{}},
		time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC),
	)
	if err != nil || age != 0 || deferred != 0 {
		t.Fatalf("readAWSFreshnessQueuedBacklog() = (%s, %d, %v), want (0, 0, nil)", age, deferred, err)
	}
}
