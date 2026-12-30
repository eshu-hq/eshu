// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type requeueWakeCountRows struct {
	reopened int64
	cleared  int64
	done     bool
}

func (r *requeueWakeCountRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *requeueWakeCountRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.reopened
	if len(dest) > 1 {
		*dest[1].(*int64) = r.cleared
	}
	return nil
}

func (*requeueWakeCountRows) Err() error   { return nil }
func (*requeueWakeCountRows) Close() error { return nil }

type emptyRows struct{}

func (*emptyRows) Next() bool        { return false }
func (*emptyRows) Scan(...any) error { return nil }
func (*emptyRows) Err() error        { return nil }
func (*emptyRows) Close() error      { return nil }

type requeueWakeFake struct {
	reopened  int64
	commitErr error
}

func (f *requeueWakeFake) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResultWithRowsAffected{rowsAffected: 1}, nil
}

func (f *requeueWakeFake) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &emptyRows{}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") {
		return &requeueWakeCountRows{reopened: f.reopened, cleared: f.reopened}, nil
	}
	return &emptyRows{}, nil
}

func (f *requeueWakeFake) Begin(context.Context) (db.Transaction, error) {
	return requeueWakeFakeTx{f}, nil
}

type requeueWakeFakeTx struct{ *requeueWakeFake }

func (t requeueWakeFakeTx) Commit() error   { return t.commitErr }
func (t requeueWakeFakeTx) Rollback() error { return nil }

// TestWinnersFullSweepWakeRequeueCounterFollowsCommit pins the bounded full
// sweep's post-commit wake to the #11624 contract: the wake runs in its own
// transaction, so its reopened-row count is deferred to that transaction's
// commit. A rolled-back wake keeps the requeue counter at 0 while the outcome
// counter still records the statement. Dropping the deferWakeRequeues and
// flush pair from wakeWinnersFullSweepAfterCommit turns the rollback case red.
func TestWinnersFullSweepWakeRequeueCounterFollowsCommit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		commitErr error
		want      int64
	}{
		{name: "committed counts reopened rows", want: 3},
		{name: "rolled back counts nothing", commitErr: errors.New("commit failed"), want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instruments, reader := newWakeMetrics(t)
			store := NewSupplyChainImpactWinnersStore(&requeueWakeFake{reopened: 3, commitErr: tc.commitErr}).
				WithInstruments(instruments)
			err := WakeFullSweepAfterCommit(store, context.Background(), time.Unix(1000, 0).UTC())
			if (err != nil) != (tc.commitErr != nil) {
				t.Fatalf("wake error = %v, want error %v", err, tc.commitErr != nil)
			}
			gotRequeues := wakeCounterByAttr(t, reader, "eshu_dp_reducer_requeue_total",
				telemetry.MetricDimensionReason, string(telemetry.RequeueReasonWaitingWake))
			if gotRequeues != tc.want {
				t.Fatalf("waiting_wake requeue = %d, want %d", gotRequeues, tc.want)
			}
			gotOutcome := wakeCounterByAttr(t, reader, "eshu_dp_reducer_waiting_wake_total",
				telemetry.MetricDimensionOutcome, telemetry.WaitingWakeOutcomeReopened)
			if gotOutcome < 1 {
				t.Fatalf("outcome reopened = %d, want the wake statement counted even on rollback", gotOutcome)
			}
		})
	}
}
