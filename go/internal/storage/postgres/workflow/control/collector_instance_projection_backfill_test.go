// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"

	pgdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func backfillTestLogger(buffer *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(buffer, nil))
}

// TestBackfillCollectorInstanceProjectionsRepairsAndLogsCounts pins the #11755
// owner-role backfill: it runs the exact repair sweep and logs the five
// counts the operator reads, at Info when nothing is suppressed.
func TestBackfillCollectorInstanceProjectionsRepairsAndLogsCounts(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"a", `{}`, sql.NullString{}}, {"b", `{}`, sql.NullString{}}}},
			{Data: [][]any{{false}}},
			{Data: [][]any{{int64(0)}}},
			{},
		},
		ExecResults: []sql.Result{fakeRowsAffected{n: 1}, fakeRowsAffected{n: 0}},
	}
	var logs bytes.Buffer
	got, err := BackfillCollectorInstanceProjections(context.Background(), db, backfillTestLogger(&logs))
	if err != nil {
		t.Fatalf("BackfillCollectorInstanceProjections() error = %v", err)
	}
	if want := (workflow.CollectorInstanceProjectionRepair{Repaired: 1, Raced: 1}); got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
	for _, want := range []string{
		"level=INFO", "event_name=bootstrap.collector_instance_projection.backfilled",
		"repaired_rows=1", "raced_rows=1", "suppressed_rows=0", "not_current_rows=0", "acked_disabled_not_current_rows=0",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("logs = %q, want %q", logs.String(), want)
		}
	}
}

// TestBackfillCollectorInstanceProjectionsIsAFastNoOpWhenCurrent pins the
// idempotent rerun: nothing not current means one list read, no write, no
// recount, and an Info line of zeros.
func TestBackfillCollectorInstanceProjectionsIsAFastNoOpWhenCurrent(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
	var logs bytes.Buffer
	got, err := BackfillCollectorInstanceProjections(context.Background(), db, backfillTestLogger(&logs))
	if err != nil || got != (workflow.CollectorInstanceProjectionRepair{}) || len(db.Queries) != 1 || len(db.Execs) != 0 {
		t.Fatalf("backfill = %+v, %v after %d reads and %d writes, want a one-read no-op", got, err, len(db.Queries), len(db.Execs))
	}
	if !strings.Contains(logs.String(), "repaired_rows=0") || strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want an Info line of zero counts", logs.String())
	}
}

// TestBackfillCollectorInstanceProjectionsFailsClosedOnSuppressedRows pins the
// fence outcome: a row a row-level trigger still drops means the caller is not
// the owner of scanner_advisory_owned_instances, so the backfill fails with the
// typed error instead of leaving an invisible backlog, and still reports the
// counts it measured.
func TestBackfillCollectorInstanceProjectionsFailsClosedOnSuppressedRows(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"owned", `{}`, sql.NullString{}}}},
			{Data: [][]any{{true}}},
			{Data: [][]any{{int64(1)}}},
			{Data: [][]any{{"git", "owned-off", "vendor_quota_exceeded"}}},
		},
		ExecResults: []sql.Result{fakeRowsAffected{n: 0}},
	}
	var logs bytes.Buffer
	got, err := BackfillCollectorInstanceProjections(context.Background(), db, backfillTestLogger(&logs))
	if !errors.Is(err, ErrCollectorInstanceProjectionBackfillSuppressed) {
		t.Fatalf("error = %v, want ErrCollectorInstanceProjectionBackfillSuppressed", err)
	}
	var typed *CollectorInstanceProjectionBackfillSuppressedError
	if !errors.As(err, &typed) || typed.Suppressed != 1 || typed.NotCurrent != 1 || typed.AckedDisabledNotCurrent != 1 {
		t.Fatalf("typed error = %+v, want the suppressed, not-current and acknowledged disabled counts", typed)
	}
	if !strings.Contains(err.Error(), "scanner_advisory_owned_instances") {
		t.Fatalf("error text = %q, want the non-owner cause named", err.Error())
	}
	if want := (workflow.CollectorInstanceProjectionRepair{Suppressed: 1, NotCurrent: 1, AckedDisabledNotCurrent: 1}); got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
	for _, want := range []string{"level=ERROR", "suppressed_rows=1", "not_current_rows=1", "acked_disabled_not_current_rows=1"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("logs = %q, want %q", logs.String(), want)
		}
	}
}

// TestBackfillCollectorInstanceProjectionsWrapsSweepErrors pins that a sweep
// failure keeps its cause for retry classification.
func TestBackfillCollectorInstanceProjectionsWrapsSweepErrors(t *testing.T) {
	t.Parallel()

	cause := errors.New("connection reset")
	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: cause}}}
	var logs bytes.Buffer
	if _, err := BackfillCollectorInstanceProjections(context.Background(), db, backfillTestLogger(&logs)); !errors.Is(err, cause) ||
		errors.Is(err, ErrCollectorInstanceProjectionBackfillSuppressed) {
		t.Fatalf("error = %v, want the sweep cause wrapped and not the suppressed refusal", err)
	}
}

// TestBackfillCollectorInstanceProjectionsRequiresDatabase pins the nil guard.
func TestBackfillCollectorInstanceProjectionsRequiresDatabase(t *testing.T) {
	t.Parallel()

	if _, err := BackfillCollectorInstanceProjections(context.Background(), nil, nil); err == nil {
		t.Fatal("error = nil, want a database-required error")
	}
}

type ackedDisabledErrRows struct {
	nextCalls int
	scanErr   error
	iterErr   error
}

func (r *ackedDisabledErrRows) Next() bool {
	if r.scanErr != nil && r.nextCalls == 0 {
		r.nextCalls++
		return true
	}
	return false
}

func (r *ackedDisabledErrRows) Scan(...any) error { return r.scanErr }
func (r *ackedDisabledErrRows) Err() error        { return r.iterErr }
func (r *ackedDisabledErrRows) Close() error      { return nil }

type ackedDisabledErrDB struct {
	queryErr error
	rows     pgdb.Rows
}

func (d ackedDisabledErrDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (d ackedDisabledErrDB) QueryContext(context.Context, string, ...any) (pgdb.Rows, error) {
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	return d.rows, nil
}

// TestCountAckedDisabledNotCurrentCollectorInstancesWrapsErrors pins typed
// cause preservation across query, scan, and row-iteration failures so retry
// and dead-letter classification still see the underlying error (#11755).
func TestCountAckedDisabledNotCurrentCollectorInstancesWrapsErrors(t *testing.T) {
	t.Parallel()

	querySentinel := errors.New("acked disabled query failed")
	scanSentinel := errors.New("acked disabled scan failed")
	iterSentinel := errors.New("acked disabled iter failed")

	for _, tc := range []struct {
		name string
		db   pgdb.ExecQueryer
		want error
	}{
		{name: "query", db: ackedDisabledErrDB{queryErr: querySentinel}, want: querySentinel},
		{name: "scan", db: ackedDisabledErrDB{rows: &ackedDisabledErrRows{scanErr: scanSentinel}}, want: scanSentinel},
		{name: "iter", db: ackedDisabledErrDB{rows: &ackedDisabledErrRows{iterErr: iterSentinel}}, want: iterSentinel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := NewWorkflowControlStore(tc.db)
			got, err := store.countAckedDisabledNotCurrentCollectorInstances(context.Background())
			if got != 0 || !errors.Is(err, tc.want) {
				t.Fatalf("count = %d, err = %v; want 0 and wrapped %v", got, err, tc.want)
			}
		})
	}
}
