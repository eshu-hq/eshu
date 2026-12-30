// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type postCommitRewakeRecordingDB struct {
	mu          sync.Mutex
	queries     []string
	sawDeadline []bool
	sawCtxErr   []error
	failOnIndex int // -1 for none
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
	return &waitingWakeCountRows{reopened: reopened, cleared: reopened}, nil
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
		instruments, reader := newEnqueueInstruments(t)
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
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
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
		instruments, reader := newEnqueueInstruments(t)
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
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSiteWinnersPostCommit, "outcome": telemetry.WaitingWakeOutcomeError})
	})
}

// TestRelationshipActivationPostCommitWakeSurvivesCancelAndContinuesOnError
// pins the #11250 relationship-activation post-commit re-wake: detached from
// caller cancel, runs both coarse and narrowed wakes, continues to narrowed
// even if coarse errors, and bounds timeout.
func TestRelationshipActivationPostCommitWakeSurvivesCancelAndContinuesOnError(t *testing.T) {
	t.Parallel()
	if RelationshipActivationPostCommitWakeTimeout <= 0 || RelationshipActivationPostCommitWakeTimeout >= reducerqueue.DefaultWaitingAuditInterval {
		t.Fatalf("RelationshipActivationPostCommitWakeTimeout = %v, want (0, %v)",
			RelationshipActivationPostCommitWakeTimeout, reducerqueue.DefaultWaitingAuditInterval)
	}

	t.Run("survives cancel and runs both wakes", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1, reopened: 1}
		store := NewRelationshipStore(fake)
		store.wakeRelationshipActivationWaitsAfterCommit(ctx, "scope-1", "gen-1")
		if len(fake.queries) != 2 ||
			fake.queries[0] != reducerqueue.ReopenWaitingRowsQuery ||
			fake.queries[1] != reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery {
			t.Fatalf("queries = %d (%q), want coarse then narrowed", len(fake.queries), fake.queries)
		}
		for i := range fake.queries {
			if !fake.sawDeadline[i] || fake.sawCtxErr[i] != nil {
				t.Fatalf("query %d deadline=%v ctxErr=%v, want live bounded ctx", i, fake.sawDeadline[i], fake.sawCtxErr[i])
			}
		}
	})

	t.Run("coarse error still runs narrowed wake", func(t *testing.T) {
		t.Parallel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: 0, reopened: 1}
		instruments, reader := newEnqueueInstruments(t)
		store := NewRelationshipStore(fake).WithInstruments(instruments)
		store.wakeRelationshipActivationWaitsAfterCommit(context.Background(), "scope-1", "gen-1")
		if len(fake.queries) != 2 {
			t.Fatalf("queries = %d, want 2 (narrowed must run even after coarse error)", len(fake.queries))
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSiteRelationshipPostCommit, "outcome": telemetry.WaitingWakeOutcomeError})
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSiteRelationshipPostCommit, "outcome": telemetry.WaitingWakeOutcomeReopened})
	})
}

// TestPhaseWaitsPostCommitWakeRunsCoarseAndExactSurvivesCancel pins the #11250
// coarse+exact post-commit phase re-wake: detached, bounded, runs both coarse
// and exact wakes for enrolled rows, and continues to exact even if coarse
// fails.
func TestPhaseWaitsPostCommitWakeRunsCoarseAndExactSurvivesCancel(t *testing.T) {
	t.Parallel()

	t.Run("survives cancel and wakes coarse plus exact", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1, reopened: 1}
		instruments, reader := newEnqueueInstruments(t)
		reducerqueue.WakePhaseWaitsAfterCommit(ctx, fake, instruments, enrolledBackwardEvidenceRow())
		if len(fake.queries) != 2 {
			t.Fatalf("queries = %d, want 2 (coarse + exact)", len(fake.queries))
		}
		for i := range fake.queries {
			if !fake.sawDeadline[i] || fake.sawCtxErr[i] != nil {
				t.Fatalf("query %d deadline=%v ctxErr=%v, want live bounded ctx", i, fake.sawDeadline[i], fake.sawCtxErr[i])
			}
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSitePhaseCoarsePostCommit, "outcome": telemetry.WaitingWakeOutcomeReopened})
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSitePhaseExactPostCommit, "outcome": telemetry.WaitingWakeOutcomeReopened})
	})

	t.Run("coarse error still runs exact wake", func(t *testing.T) {
		t.Parallel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: 0, reopened: 1}
		instruments, reader := newEnqueueInstruments(t)
		reducerqueue.WakePhaseWaitsAfterCommit(context.Background(), fake, instruments, enrolledBackwardEvidenceRow())
		if len(fake.queries) != 2 {
			t.Fatalf("queries = %d, want 2 (exact must still run after coarse error)", len(fake.queries))
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
			map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSitePhaseExactPostCommit, "outcome": telemetry.WaitingWakeOutcomeReopened})
	})

	t.Run("non-enrolled phase runs coarse only", func(t *testing.T) {
		t.Parallel()
		fake := &postCommitRewakeRecordingDB{failOnIndex: -1, reopened: 1}
		rows := []gpphase.PhaseState{
			ownGenerationPhaseRow("scope-1", "gen-1", gpphase.KeyspaceCodeEntitiesUID, gpphase.PhaseCanonicalNodesCommitted),
			ownGenerationPhaseRow("scope-1", "gen-1", gpphase.KeyspaceCodeEntitiesUID, gpphase.PhaseCanonicalNodesCommitted),
		}
		reducerqueue.WakePhaseWaitsAfterCommit(context.Background(), fake, nil, rows)
		if len(fake.queries) != 1 {
			t.Fatalf("queries = %d, want 1 (deduped coarse wake)", len(fake.queries))
		}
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

func TestWinnersFullSweepPostCommitWakeLogsWarnOnlyOnError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		commitErr error
		wantWarn  bool
	}{
		{name: "success logs no warn", wantWarn: false},
		{name: "error logs warn", commitErr: errors.New("commit failed"), wantWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			instruments, reader := newEnqueueInstruments(t)
			store := NewSupplyChainImpactWinnersStore(&requeueWakeFake{reopened: 1, commitErr: tc.commitErr}).WithInstruments(instruments).WithLogger(logger)
			err := store.wakeWinnersFullSweepAfterCommit(context.Background(), time.Unix(1000, 0).UTC())
			if (err != nil) != tc.wantWarn {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantWarn)
			}
			hasWarn := strings.Contains(buf.String(), "bounded full winners sweep post-commit waiting wake failed")
			if hasWarn != tc.wantWarn {
				t.Fatalf("warn logged = %v (buf=%q), want %v", hasWarn, buf.String(), tc.wantWarn)
			}
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatalf("collect metrics: %v", err)
			}
			assertCounterPresentWithLabels(t, rm, "eshu_dp_reducer_waiting_wake_total",
				map[string]string{telemetry.MetricDimensionWaitingWakeSite: telemetry.WaitingWakeSiteWinnersPostCommit, "outcome": telemetry.WaitingWakeOutcomeReopened})
		})
	}
}
