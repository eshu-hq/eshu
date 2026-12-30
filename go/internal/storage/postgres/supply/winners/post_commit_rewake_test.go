// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type postCommitWakeCountRows struct {
	reopened int64
	cleared  int64
	scanned  bool
}

func (r *postCommitWakeCountRows) Next() bool {
	if r.scanned {
		return false
	}
	r.scanned = true
	return true
}

func (r *postCommitWakeCountRows) Scan(dest ...any) error {
	if len(dest) >= 1 {
		if p, ok := dest[0].(*int64); ok {
			*p = r.reopened
		}
	}
	if len(dest) >= 2 {
		if p, ok := dest[1].(*int64); ok {
			*p = r.cleared
		}
	}
	return nil
}

func (*postCommitWakeCountRows) Err() error   { return nil }
func (*postCommitWakeCountRows) Close() error { return nil }

type postCommitRewakeRecordingDB struct {
	mu          sync.Mutex
	queries     []string
	sawDeadline []bool
	sawCtxErr   []error
	failOnIndex int
	block       bool
	reopened    int64
}

func (d *postCommitRewakeRecordingDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResultWithRowsAffected{rowsAffected: 1}, nil
}

func (d *postCommitRewakeRecordingDB) QueryContext(ctx context.Context, query string, _ ...any) (db.Rows, error) {
	d.mu.Lock()
	idx := len(d.queries)
	_, hasDeadline := ctx.Deadline()
	d.queries = append(d.queries, query)
	d.sawDeadline = append(d.sawDeadline, hasDeadline)
	d.sawCtxErr = append(d.sawCtxErr, ctx.Err())
	fail := d.failOnIndex >= 0 && idx == d.failOnIndex
	block := d.block
	reopened := d.reopened
	d.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if fail {
		return nil, errors.New("injected wake error")
	}
	return &postCommitWakeCountRows{reopened: reopened, cleared: reopened}, nil
}

func assertWakeCounterPresent(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				matched := true
				for k, v := range want {
					got, ok := dp.Attributes.Value(attribute.Key(k))
					if !ok || got.AsString() != v {
						matched = false
						break
					}
				}
				if matched && dp.Value > 0 {
					return
				}
			}
		}
	}
	t.Fatalf("counter %s with labels %v not found with value > 0", name, want)
}

// TestWinnersPostCommitWakeSurvivesCancelAndTimesOut pins the #11250 winners
// post-commit re-wake contract: detached from caller cancel, bounded timeout,
// zero-watermark no-op, and best-effort error metering.
func TestWinnersPostCommitWakeSurvivesCancelAndTimesOut(t *testing.T) {
	t.Parallel()
	if WinnersPostCommitWakeTimeout <= 0 || WinnersPostCommitWakeTimeout >= reducerqueue.DefaultWaitingAuditInterval {
		t.Fatalf("WinnersPostCommitWakeTimeout = %v, want (0, %v)", WinnersPostCommitWakeTimeout, reducerqueue.DefaultWaitingAuditInterval)
	}

	t.Run("survives canceled caller", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1, reopened: 2}
		instruments, reader := newWakeMetrics(t)
		store := NewSupplyChainImpactWinnersStore(fake).WithInstruments(instruments)
		store.wakeWinnersWaitsAfterCommit(ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		if len(fake.queries) != 1 || fake.queries[0] != reducerqueue.WakeWinnersWatermarkQuery {
			t.Fatalf("queries = %q, want one reducerqueue.WakeWinnersWatermarkQuery", fake.queries)
		}
		if !fake.sawDeadline[0] || fake.sawCtxErr[0] != nil {
			t.Fatalf("deadline=%v ctxErr=%v, want live bounded context", fake.sawDeadline[0], fake.sawCtxErr[0])
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		assertWakeCounterPresent(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSiteWinnersPostCommit, "outcome": telemetry.WaitingWakeOutcomeReopened})
	})

	t.Run("zero watermark skips", func(t *testing.T) {
		t.Parallel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1}
		NewSupplyChainImpactWinnersStore(fake).wakeWinnersWaitsAfterCommit(context.Background(), time.Time{})
		if len(fake.queries) != 0 {
			t.Fatalf("queries = %d, want 0 for zero watermark", len(fake.queries))
		}
	})

	t.Run("skip flag skips non-zero watermark", func(t *testing.T) {
		t.Parallel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1}
		store := NewSupplyChainImpactWinnersStore(fake)
		store.skipWinnersPostCommitWake = true
		store.wakeWinnersWaitsAfterCommit(context.Background(), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		if len(fake.queries) != 0 {
			t.Fatalf("queries = %d, want 0 when skipWinnersPostCommitWake is set", len(fake.queries))
		}
	})

	t.Run("timeout bounds and meters error", func(t *testing.T) {
		t.Parallel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1, block: true}
		instruments, reader := newWakeMetrics(t)
		store := NewSupplyChainImpactWinnersStore(fake).WithInstruments(instruments)
		start := time.Now()
		store.wakeWinnersWaitsAfterCommitWithin(context.Background(), time.Now().UTC(), 40*time.Millisecond)
		if time.Since(start) > 5*time.Second {
			t.Fatalf("post-commit wake exceeded timeout bound")
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		assertWakeCounterPresent(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSiteWinnersPostCommit, "outcome": telemetry.WaitingWakeOutcomeError})
	})
}

func TestShouldWakeWinnersShard(t *testing.T) {
	t.Parallel()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	cases := []struct {
		name            string
		shardID         int
		prevGlobal      time.Time
		globalWatermark time.Time
		want            bool
	}{
		{name: "zero global never wakes shard 0", shardID: 0, prevGlobal: t1, globalWatermark: time.Time{}, want: false},
		{name: "shard 0 wakes even when global unchanged", shardID: 0, prevGlobal: t1, globalWatermark: t1, want: true},
		{name: "non-zero shard wakes on first global watermark", shardID: 3, prevGlobal: time.Time{}, globalWatermark: t1, want: true},
		{name: "non-zero shard wakes when global advances", shardID: 3, prevGlobal: t1, globalWatermark: t2, want: true},
		{name: "non-zero shard skips when global unchanged", shardID: 3, prevGlobal: t1, globalWatermark: t1, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := shouldWakeWinnersShard(tc.shardID, tc.prevGlobal, tc.globalWatermark); got != tc.want {
				t.Fatalf("shouldWakeWinnersShard(%d, %v, %v) = %v, want %v",
					tc.shardID, tc.prevGlobal, tc.globalWatermark, got, tc.want)
			}
		})
	}
}

type keyedWakeTx struct {
	db.Transaction
	wake func() db.Rows
}

func (w keyedWakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if query == reducerqueue.WakeWinnersWatermarkQuery {
		return w.wake(), nil
	}
	return w.Transaction.QueryContext(ctx, query, args...)
}

type keyedWakeDB struct {
	tx db.Transaction
}

func (d keyedWakeDB) Begin(context.Context) (db.Transaction, error) { return d.tx, nil }

func (d keyedWakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected pool query")
}

// TestWinnersKeyedTickWakeRequeueCounterFollowsCommit pins the keyed tick
// in-tx wake deferral to commit (#11624): committed ticks count reopened rows,
// rolled-back ticks count zero on waiting_wake while still counting the wake
// statement outcome.
func TestWinnersKeyedTickWakeRequeueCounterFollowsCommit(t *testing.T) {
	t.Parallel()
	outcomes := []struct {
		name      string
		commitErr error
		want      int64
	}{
		{name: "committed counts reopened rows", want: 3},
		{name: "rolled back counts nothing", commitErr: errors.New("commit failed"), want: 0},
	}
	for _, outcome := range outcomes {
		t.Run(outcome.name, func(t *testing.T) {
			t.Parallel()
			instruments, reader := newWakeMetrics(t)
			tx := keyedWakeTx{
				Transaction: &phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100, commitErr: outcome.commitErr},
				wake:        func() db.Rows { return &phaseFakeRows{row: []any{int64(3), int64(3)}} },
			}
			store := NewSupplyChainImpactWinnersStore(keyedWakeDB{tx: tx}).WithInstruments(instruments)
			_, err := store.ResweepWinnersKeyed(context.Background())
			if (err != nil) != (outcome.commitErr != nil) {
				t.Fatalf("ResweepWinnersKeyed() err = %v, wantErr %v", err, outcome.commitErr != nil)
			}
			if got := counterByAttr(t, reader, "eshu_dp_reducer_requeue_total", telemetry.MetricDimensionReason, string(telemetry.RequeueReasonWaitingWake)); got != outcome.want {
				t.Fatalf("waiting_wake requeue = %d, want %d", got, outcome.want)
			}
			if got := counterByAttr(t, reader, "eshu_dp_reducer_waiting_wake_total", telemetry.MetricDimensionOutcome, telemetry.WaitingWakeOutcomeReopened); got < 1 {
				t.Fatalf("waiting_wake outcome reopened = %d, want >= 1", got)
			}
		})
	}
}
