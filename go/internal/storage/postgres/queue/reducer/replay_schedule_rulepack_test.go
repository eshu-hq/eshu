// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type rulePackReplayFakeDB struct {
	queries     []string
	queryResps  []db.Rows
	queryErrs   []error
	execResults []int64
	execErrs    []error
	queryIdx    int
	execIdx     int
}

func (f *rulePackReplayFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	idx := f.queryIdx
	f.queryIdx++
	if idx < len(f.queryErrs) && f.queryErrs[idx] != nil {
		return nil, f.queryErrs[idx]
	}
	if idx < len(f.queryResps) {
		return f.queryResps[idx], nil
	}
	return &boolRows{}, nil
}

func (f *rulePackReplayFakeDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	idx := f.execIdx
	f.execIdx++
	if idx < len(f.execErrs) && f.execErrs[idx] != nil {
		return nil, f.execErrs[idx]
	}
	var affected int64
	if idx < len(f.execResults) {
		affected = f.execResults[idx]
	}
	return rulePackRowsAffected(affected), nil
}

type boolRows struct {
	vals []bool
	idx  int
}

func (r *boolRows) Next() bool {
	if r.idx >= len(r.vals) {
		return false
	}
	r.idx++
	return true
}

func (r *boolRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.vals[r.idx-1]
	return nil
}

func (r *boolRows) Err() error   { return nil }
func (r *boolRows) Close() error { return nil }

type rulePackRowsAffected int64

func (r rulePackRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r rulePackRowsAffected) RowsAffected() (int64, error) { return int64(r), nil }

func sampleRulePackIntent() projectorcontract.ReducerIntent[reducercontract.Domain] {
	return projectorcontract.ReducerIntent[reducercontract.Domain]{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainS3LogsToMaterialization,
		EntityKey:    "aws_resource_materialization:scope-1",
		Reason:       "rule_pack_registry_reconcile",
		SourceSystem: "rule_pack_registry",
	}
}

func TestScheduleRulePackReplayHandlesSucceededClaimedMissingAndConflict(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, time.April, 15, 12, 0, 0, 0, time.UTC)
	intent := sampleRulePackIntent()

	t.Run("reopens succeeded or flags claimed/running replay debt with maintenance_reopen reason", func(t *testing.T) {
		fake := &rulePackReplayFakeDB{
			queryResps: []db.Rows{&boolRows{vals: []bool{true}}},
		}
		q := NewReducerQueue(fake, "owner-1", time.Minute)
		q.Now = func() time.Time { return fixedNow }

		reopened, enqueued, skipped, err := q.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("ScheduleRulePackReplay() error = %v", err)
		}
		if !reopened || enqueued != 0 || skipped {
			t.Fatalf("got (reopened=%v, enqueued=%d, skipped=%v), want (true, 0, false)", reopened, enqueued, skipped)
		}
		if len(fake.queries) != 1 ||
			!strings.Contains(fake.queries[0], "cross_scope_replay_required = CASE") ||
			!strings.Contains(fake.queries[0], "WHEN work.status IN ('claimed', 'running') THEN TRUE") ||
			!strings.Contains(fake.queries[0], telemetry.RequeueReasonMaintenanceReopen.SQLLiteral()) {
			t.Fatalf("schedule SQL missing replay-debt or reason clauses:\n%s", fake.queries[0])
		}
	})

	t.Run("already pending or already flagged row returns matched without duplicate enqueue", func(t *testing.T) {
		fake := &rulePackReplayFakeDB{
			queryResps: []db.Rows{&boolRows{vals: []bool{false}}},
		}
		q := NewReducerQueue(fake, "owner-1", time.Minute)
		q.Now = func() time.Time { return fixedNow }

		reopened, enqueued, skipped, err := q.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("ScheduleRulePackReplay() error = %v", err)
		}
		if reopened || enqueued != 0 || skipped || fake.execIdx != 0 {
			t.Fatalf("got (reopened=%v, enqueued=%d, skipped=%v, execs=%d), want (false, 0, false, 0)", reopened, enqueued, skipped, fake.execIdx)
		}
	})

	t.Run("missing row enqueues intent", func(t *testing.T) {
		fake := &rulePackReplayFakeDB{
			queryResps:  []db.Rows{&boolRows{}},
			execResults: []int64{1, 1},
		}
		q := NewReducerQueue(fake, "owner-1", time.Minute)
		q.Now = func() time.Time { return fixedNow }

		reopened, enqueued, skipped, err := q.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("ScheduleRulePackReplay() error = %v", err)
		}
		if reopened || enqueued != 1 || skipped {
			t.Fatalf("got (reopened=%v, enqueued=%d, skipped=%v), want (false, 1, false)", reopened, enqueued, skipped)
		}
	})

	t.Run("concurrent insert conflict re-schedules winning row for replay debt", func(t *testing.T) {
		// Query order: (1) initial schedule UPDATE -> empty, (2) EnqueueReducerBatch
		// collision check after 0-row insert -> empty, (3) post-conflict schedule UPDATE -> true.
		fake := &rulePackReplayFakeDB{
			queryResps:  []db.Rows{&boolRows{}, &boolRows{}, &boolRows{vals: []bool{true}}},
			execResults: []int64{0},
		}
		q := NewReducerQueue(fake, "owner-1", time.Minute)
		q.Now = func() time.Time { return fixedNow }

		reopened, enqueued, skipped, err := q.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("ScheduleRulePackReplay(conflict) error = %v", err)
		}
		if !reopened || enqueued != 0 || skipped || len(fake.queries) != 3 {
			t.Fatalf("got (reopened=%v, enqueued=%d, skipped=%v, queries=%d), want (true, 0, false, 3)", reopened, enqueued, skipped, len(fake.queries))
		}
	})

	t.Run("terminal dead_letter/failed/superseded row reports skipped=true without reviving", func(t *testing.T) {
		fake := &rulePackReplayFakeDB{
			queryResps:  []db.Rows{&boolRows{}, &boolRows{}, &boolRows{}},
			execResults: []int64{0},
		}
		q := NewReducerQueue(fake, "owner-1", time.Minute)
		q.Now = func() time.Time { return fixedNow }

		reopened, enqueued, skipped, err := q.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("ScheduleRulePackReplay(terminal) error = %v", err)
		}
		if reopened || enqueued != 0 || !skipped {
			t.Fatalf("got (reopened=%v, enqueued=%d, skipped=%v), want (false, 0, true)", reopened, enqueued, skipped)
		}
	})

	t.Run("validation and error propagation", func(t *testing.T) {
		// Unconfigured DB kills validateEnqueue error path (return false, 0, false, err).
		nilQ := ReducerQueue{}
		if reopened, enqueued, skipped, err := nilQ.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen); err == nil || reopened || enqueued != 0 || skipped {
			t.Fatalf("nil queue: got (reopened=%v, enqueued=%d, skipped=%v, err=%v), want (false, 0, false, err)", reopened, enqueued, skipped, err)
		}

		q := NewReducerQueue(&rulePackReplayFakeDB{}, "owner-1", time.Minute)
		badCases := []struct {
			name     string
			intent   projectorcontract.ReducerIntent[reducercontract.Domain]
			reason   telemetry.RequeueReason
			wantWrap bool
		}{
			{"empty scope", projectorcontract.ReducerIntent[reducercontract.Domain]{GenerationID: "g", Domain: intent.Domain, EntityKey: "k"}, telemetry.RequeueReasonMaintenanceReopen, false},
			{"empty gen", projectorcontract.ReducerIntent[reducercontract.Domain]{ScopeID: "s", Domain: intent.Domain, EntityKey: "k"}, telemetry.RequeueReasonMaintenanceReopen, false},
			{"empty domain", projectorcontract.ReducerIntent[reducercontract.Domain]{ScopeID: "s", GenerationID: "g", EntityKey: "k"}, telemetry.RequeueReasonMaintenanceReopen, true},
			{"empty entity key", projectorcontract.ReducerIntent[reducercontract.Domain]{ScopeID: "s", GenerationID: "g", Domain: intent.Domain}, telemetry.RequeueReasonMaintenanceReopen, false},
			{"invalid reason", intent, telemetry.RequeueReason("bogus"), true},
		}
		for _, tc := range badCases {
			reopened, enqueued, skipped, err := q.ScheduleRulePackReplay(context.Background(), tc.intent, tc.reason)
			if err == nil || reopened || enqueued != 0 || skipped {
				t.Errorf("%s: got (reopened=%v, enqueued=%d, skipped=%v, err=%v), want (false, 0, false, err)", tc.name, reopened, enqueued, skipped, err)
			}
			if tc.wantWrap && errors.Unwrap(err) == nil {
				t.Errorf("%s: expected wrapped error, got %v", tc.name, err)
			}
		}

		sentinel := errors.New("db failure")
		errQ := NewReducerQueue(&rulePackReplayFakeDB{queryErrs: []error{sentinel}}, "owner-1", time.Minute)
		if reopened, enqueued, skipped, err := errQ.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen); !errors.Is(err, sentinel) || reopened || enqueued != 0 || skipped {
			t.Fatalf("query error = (%v, %d, %v, %v), want (false, 0, false, %v)", reopened, enqueued, skipped, err, sentinel)
		}

		enqErrQ := NewReducerQueue(&rulePackReplayFakeDB{
			queryResps: []db.Rows{&boolRows{}},
			execErrs:   []error{sentinel},
		}, "owner-1", time.Minute)
		if reopened, enqueued, skipped, err := enqErrQ.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen); !errors.Is(err, sentinel) || reopened || enqueued != 0 || skipped {
			t.Fatalf("enqueue error = (%v, %d, %v, %v), want (false, 0, false, %v)", reopened, enqueued, skipped, err, sentinel)
		}

		conflictErrQ := NewReducerQueue(&rulePackReplayFakeDB{
			queryResps:  []db.Rows{&boolRows{}, &boolRows{}},
			queryErrs:   []error{nil, nil, sentinel},
			execResults: []int64{0},
		}, "owner-1", time.Minute)
		if reopened, enqueued, skipped, err := conflictErrQ.ScheduleRulePackReplay(context.Background(), intent, telemetry.RequeueReasonMaintenanceReopen); !errors.Is(err, sentinel) || reopened || enqueued != 0 || skipped {
			t.Fatalf("post-conflict error = (%v, %d, %v, %v), want (false, 0, false, %v)", reopened, enqueued, skipped, err, sentinel)
		}

		// Direct scheduleDomainReplay error assertions kill internal matched=false returns.
		directQueryErrQ := NewReducerQueue(&rulePackReplayFakeDB{queryErrs: []error{sentinel}}, "owner-1", time.Minute)
		if matched, requeues, err := directQueryErrQ.scheduleDomainReplay(context.Background(), "SELECT 1", "wi-1", intent.Domain, telemetry.RequeueReasonMaintenanceReopen); !errors.Is(err, sentinel) || matched || requeues != 0 {
			t.Fatalf("scheduleDomainReplay(query err) = (%v, %d, %v), want (false, 0, %v)", matched, requeues, err, sentinel)
		}
		scanErr := errors.New("scan failed")
		directScanErrQ := NewReducerQueue(&rulePackReplayFakeDB{queryResps: []db.Rows{&errBoolRows{err: scanErr}}}, "owner-1", time.Minute)
		if matched, requeues, err := directScanErrQ.scheduleDomainReplay(context.Background(), "SELECT 1", "wi-1", intent.Domain, telemetry.RequeueReasonMaintenanceReopen); !errors.Is(err, scanErr) || matched || requeues != 0 {
			t.Fatalf("scheduleDomainReplay(scan err) = (%v, %d, %v), want (false, 0, %v)", matched, requeues, err, scanErr)
		}
	})
}

type errBoolRows struct {
	err error
}

func (r *errBoolRows) Next() bool        { return true }
func (r *errBoolRows) Scan(...any) error { return r.err }
func (r *errBoolRows) Err() error        { return nil }
func (r *errBoolRows) Close() error      { return nil }
