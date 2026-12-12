// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const reconcileSkippedMetric = "eshu_dp_reducer_waiting_reconcile_skipped_total"

// reconcileFakeDB scripts one audit pass over a single parked wait and
// records every statement with where it ran ("pool" or "tx").
type reconcileFakeDB struct {
	steps []string

	// poolState and txState are the queue row (status, failure_class) the
	// unlocked and the under-lock reads return; nil means the row is gone.
	poolState []any
	txState   []any
	// lockMiss makes the SKIP LOCKED wait-row lock return no row.
	lockMiss bool

	beginErr, lockErr, stateErr, deleteErr, commitErr error
	// rowsErr surfaces from the delete result's RowsAffected.
	rowsErr error
}

func (d *reconcileFakeDB) record(scope, op string) { d.steps = append(d.steps, scope+":"+op) }

func (d *reconcileFakeDB) query(scope, query string) (db.Rows, error) {
	switch {
	case query == selectWaitingAuditBatchQuery:
		d.record(scope, "batch")
		return &queueFakeRows{rows: [][]any{{
			"wi-audit", string(WaitingKindGenerationActive),
			waitingScopeGenerationKey("scope-1", "gen-1"), "scope-1", "gen-1",
			string(reducer.DomainSQLRelationshipMaterialization),
			reducercontract.GenerationActivationNotReadyFailureClass,
			time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC),
		}}}, nil
	case query == waitingQueueStateQuery:
		d.record(scope, "state")
		row := d.poolState
		if scope == "tx" {
			if d.stateErr != nil {
				return nil, d.stateErr
			}
			row = d.txState
		}
		if row == nil {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{row}}, nil
	case strings.Contains(query, "FROM reducer_waiting_items") &&
		strings.Contains(query, "FOR UPDATE SKIP LOCKED") &&
		strings.Contains(query, "WHERE work_item_id = $1"):
		d.record(scope, "lock")
		if d.lockErr != nil {
			return nil, d.lockErr
		}
		if d.lockMiss {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{int64(1)}}}, nil
	default:
		d.record(scope, "other-query")
		return &queueFakeRows{}, nil
	}
}

func (d *reconcileFakeDB) exec(scope, query string) (sql.Result, error) {
	if query != deleteWaitingRowQuery {
		d.record(scope, "other-exec")
		return fakeResult{}, nil
	}
	d.record(scope, "delete")
	if d.deleteErr != nil {
		return nil, d.deleteErr
	}
	if d.rowsErr != nil {
		return repoDriftRowsAffectedErrResult{err: d.rowsErr}, nil
	}
	return fakeResult{}, nil
}

func (d *reconcileFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return d.query("pool", query)
}

func (d *reconcileFakeDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	return d.exec("pool", query)
}

func (d *reconcileFakeDB) Begin(context.Context) (db.Transaction, error) {
	d.record("pool", "begin")
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return reconcileFakeTx{d}, nil
}

type reconcileFakeTx struct{ d *reconcileFakeDB }

func (t reconcileFakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return t.d.query("tx", query)
}

func (t reconcileFakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	return t.d.exec("tx", query)
}

func (t reconcileFakeTx) Commit() error {
	t.d.record("tx", "commit")
	return t.d.commitErr
}

func (t reconcileFakeTx) Rollback() error {
	t.d.record("tx", "rollback")
	return nil
}

func claimedQueueState() []any {
	return []any{"claimed", sql.NullString{}}
}

func parkedQueueState() []any {
	return []any{"retrying", sql.NullString{
		String: reducercontract.GenerationActivationNotReadyFailureClass, Valid: true,
	}}
}

// TestWaitingAuditReconcileLocksWaitRowBeforeDelete pins the #12621
// reconcile: the delete runs in a transaction, after the wait row was locked
// without waiting and the queue row was re-read under that lock. A re-park
// that already owns or adopted the wait row skips the delete and is counted.
func TestWaitingAuditReconcileLocksWaitRowBeforeDelete(t *testing.T) {
	t.Parallel()
	prefix := []string{"pool:batch", "pool:state", "pool:begin", "tx:lock"}
	cases := []struct {
		name       string
		database   *reconcileFakeDB
		reconciled int64
		skipReason string
		steps      []string
	}{
		{
			name:       "moved row is deleted",
			database:   &reconcileFakeDB{poolState: claimedQueueState(), txState: claimedQueueState()},
			reconciled: 1,
			steps:      append(slices.Clone(prefix), "tx:state", "tx:delete", "tx:commit"),
		},
		{
			name:       "missing queue row is deleted",
			database:   &reconcileFakeDB{},
			reconciled: 1,
			steps:      append(slices.Clone(prefix), "tx:state", "tx:delete", "tx:commit"),
		},
		{
			name:       "locked wait row is left alone",
			database:   &reconcileFakeDB{poolState: claimedQueueState(), lockMiss: true},
			skipReason: "wait_row_unavailable",
			steps:      append(slices.Clone(prefix), "tx:rollback"),
		},
		{
			name:       "re-parked queue row keeps its wait row",
			database:   &reconcileFakeDB{poolState: claimedQueueState(), txState: parkedQueueState()},
			skipReason: "queue_row_parked",
			steps:      append(slices.Clone(prefix), "tx:state", "tx:rollback"),
		},
		{
			name: "retrying queue row with non-waiting failure class is deleted",
			database: &reconcileFakeDB{
				poolState: claimedQueueState(),
				txState:   []any{"retrying", sql.NullString{String: "transient_db_error", Valid: true}},
			},
			reconciled: 1,
			steps:      append(slices.Clone(prefix), "tx:state", "tx:delete", "tx:commit"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instruments, reader := newEnqueueInstruments(t)
			_, reconciled, _, err := AuditWaitingItems(context.Background(), tc.database,
				instruments, time.Now().UTC(), DefaultWaitingAuditInterval, 10)
			if err != nil {
				t.Fatalf("AuditWaitingItems() error = %v", err)
			}
			if reconciled != tc.reconciled {
				t.Errorf("reconciled = %d, want %d", reconciled, tc.reconciled)
			}
			if !slices.Equal(tc.database.steps, tc.steps) {
				t.Errorf("steps = %v, want %v", tc.database.steps, tc.steps)
			}
			rm := collectAckParkMetrics(t, reader)
			class := reducercontract.GenerationActivationNotReadyFailureClass
			for _, reason := range []string{"wait_row_unavailable", "queue_row_parked"} {
				want := int64(0)
				if reason == tc.skipReason {
					want = 1
				}
				if got := counterWithLabels(rm, reconcileSkippedMetric,
					map[string]string{"reason": reason, "failure_class": class}); got != want {
					t.Errorf("skipped{reason=%s} = %d, want %d", reason, got, want)
				}
			}
		})
	}
}

// TestWaitingAuditReconcileSkipIsNilInstrumentSafe runs both skip paths with
// no instruments at all.
func TestWaitingAuditReconcileSkipIsNilInstrumentSafe(t *testing.T) {
	t.Parallel()
	for name, database := range map[string]*reconcileFakeDB{
		"locked":   {poolState: claimedQueueState(), lockMiss: true},
		"reparked": {poolState: claimedQueueState(), txState: parkedQueueState()},
	} {
		_, reconciled, _, err := AuditWaitingItems(context.Background(), database,
			nil, time.Now().UTC(), DefaultWaitingAuditInterval, 10)
		if err != nil || reconciled != 0 {
			t.Errorf("%s: reconciled = %d, err = %v, want 0, nil", name, reconciled, err)
		}
		if slices.Contains(database.steps, "tx:delete") || slices.Contains(database.steps, "pool:delete") {
			t.Errorf("%s: deleted the wait row: %v", name, database.steps)
		}
	}
}

// TestWaitingAuditReconcileWrapsErrors proves every failure of the reconcile
// transaction surfaces with its cause, counts nothing as reconciled, and
// never leaves the transaction open.
func TestWaitingAuditReconcileWrapsErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	moved := func() *reconcileFakeDB {
		return &reconcileFakeDB{poolState: claimedQueueState(), txState: claimedQueueState()}
	}
	cases := map[string]func(*reconcileFakeDB){
		"begin":  func(d *reconcileFakeDB) { d.beginErr = boom },
		"lock":   func(d *reconcileFakeDB) { d.lockErr = boom },
		"state":  func(d *reconcileFakeDB) { d.stateErr = boom },
		"delete": func(d *reconcileFakeDB) { d.deleteErr = boom },
		"commit": func(d *reconcileFakeDB) { d.commitErr = boom },
	}
	for name, inject := range cases {
		database := moved()
		inject(database)
		_, reconciled, _, err := AuditWaitingItems(context.Background(), database,
			nil, time.Now().UTC(), DefaultWaitingAuditInterval, 10)
		if !errors.Is(err, boom) {
			t.Errorf("%s: err = %v, want wrapped cause", name, err)
		}
		if reconciled != 0 {
			t.Errorf("%s: reconciled = %d, want 0", name, reconciled)
		}
		began := name != "begin"
		ended := slices.Contains(database.steps, "tx:rollback") || slices.Contains(database.steps, "tx:commit")
		if began && !ended {
			t.Errorf("%s: transaction left open: %v", name, database.steps)
		}
	}
}

// TestWaitingAuditReconcileRequiresBeginner rejects a database that cannot
// hold the wait-row lock across the re-read and the delete, instead of
// falling back to the racy two-autocommit form.
func TestWaitingAuditReconcileRequiresBeginner(t *testing.T) {
	t.Parallel()
	database := &reconcileFakeDB{poolState: claimedQueueState()}
	_, _, _, err := AuditWaitingItems(context.Background(), struct{ db.ExecQueryer }{database},
		nil, time.Now().UTC(), DefaultWaitingAuditInterval, 10)
	if err == nil || !strings.Contains(err.Error(), "Begin") {
		t.Fatalf("err = %v, want a missing-Begin error", err)
	}
	if slices.Contains(database.steps, "pool:delete") {
		t.Fatalf("deleted without a transaction: %v", database.steps)
	}
}

// TestReconcileWaitingRowReportsNotDeletedOnError calls the reconcile
// directly: the audit loop returns on the error before it reads the bool, so
// only this level proves a failed reconcile never claims a delete.
func TestReconcileWaitingRowReportsNotDeletedOnError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	row := waitingAuditRow{
		workItemID:   "wi-audit",
		kind:         WaitingKindGenerationActive,
		keyJSON:      waitingScopeGenerationKey("scope-1", "gen-1"),
		failureClass: reducercontract.GenerationActivationNotReadyFailureClass,
	}
	cases := map[string]func(*reconcileFakeDB){
		"begin":         func(d *reconcileFakeDB) { d.beginErr = boom },
		"lock":          func(d *reconcileFakeDB) { d.lockErr = boom },
		"state":         func(d *reconcileFakeDB) { d.stateErr = boom },
		"delete":        func(d *reconcileFakeDB) { d.deleteErr = boom },
		"rows affected": func(d *reconcileFakeDB) { d.rowsErr = boom },
		"commit":        func(d *reconcileFakeDB) { d.commitErr = boom },
	}
	for name, inject := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := &reconcileFakeDB{txState: claimedQueueState()}
			inject(database)
			deleted, err := reconcileWaitingRow(context.Background(), database, nil, row)
			if deleted {
				t.Error("deleted = true, want false")
			}
			if !errors.Is(err, boom) {
				t.Errorf("err = %v, want wrapped cause", err)
			}
		})
	}
	t.Run("no beginner", func(t *testing.T) {
		t.Parallel()
		database := struct{ db.ExecQueryer }{&reconcileFakeDB{}}
		deleted, err := reconcileWaitingRow(context.Background(), database, nil, row)
		if deleted {
			t.Error("deleted = true, want false")
		}
		if err == nil || !strings.Contains(err.Error(), "Begin") {
			t.Errorf("err = %v, want a missing-Begin error", err)
		}
	})
}

// TestWaitingQueueRowParkedReportsNotParkedOnError proves a failed queue-state
// read returns its cause and never reports the row as parked.
func TestWaitingQueueRowParkedReportsNotParkedOnError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	database := reconcileFakeTx{&reconcileFakeDB{stateErr: boom}}
	parked, err := waitingQueueRowParked(context.Background(), database,
		"wi-audit", reducercontract.GenerationActivationNotReadyFailureClass)
	if parked {
		t.Error("parked = true, want false")
	}
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want wrapped cause", err)
	}
}
