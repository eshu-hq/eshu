// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type winnersWakeDB struct{ tx db.Transaction }

func (winnersWakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("the resweep must run inside its transaction")
}

func (d winnersWakeDB) Begin(context.Context) (db.Transaction, error) { return d.tx, nil }

type winnersWakeTx struct {
	db.Transaction
	wake func() db.Rows
}

func (t winnersWakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if query == reducerqueue.WakeWinnersWatermarkQuery {
		return t.wake(), nil
	}
	return t.Transaction.QueryContext(ctx, query, args...)
}

func wakeCounterByAttr(t *testing.T, reader *sdkmetric.ManualReader, metricName, attrKey, attrVal string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value(attribute.Key(attrKey)); ok && v.AsString() == attrVal {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// TestWinnersResweepRequeueCounterFollowsCommit pins the two production winners
// transaction owners: the full resweep and the keyed tick open the deferral
// before their in-transaction wake and flush it only after Commit succeeds.
func TestWinnersResweepRequeueCounterFollowsCommit(t *testing.T) {
	t.Parallel()
	paths := []struct {
		name string
		tx   func(commitErr error, reopened int64) db.Transaction
		run  func(SupplyChainImpactWinnersStore) error
	}{
		{
			name: "full resweep",
			tx: func(commitErr error, reopened int64) db.Transaction {
				return winnersWakeTx{
					Transaction: &winnersFakeTx{claim: winnersClaimed(true), commitErr: commitErr},
					wake:        func() db.Rows { return winnersCounts(reopened, reopened) },
				}
			},
			run: func(s SupplyChainImpactWinnersStore) error {
				_, err := s.ResweepWinners(context.Background())
				return err
			},
		},
	}
	outcomes := []struct {
		name      string
		commitErr error
		want      int64
	}{
		{name: "committed counts reopened rows", want: 3},
		{name: "rolled back counts nothing", commitErr: errors.New("commit failed"), want: 0},
	}
	for _, path := range paths {
		for _, outcome := range outcomes {
			t.Run(path.name+"/"+outcome.name, func(t *testing.T) {
				t.Parallel()
				instruments, reader := newWakeMetrics(t)
				store := NewSupplyChainImpactWinnersStore(winnersWakeDB{tx: path.tx(outcome.commitErr, 3)}).
					WithInstruments(instruments)
				err := path.run(store)
				if (err != nil) != (outcome.commitErr != nil) {
					t.Fatalf("resweep error = %v, want error %v", err, outcome.commitErr != nil)
				}
				gotRequeues := wakeCounterByAttr(t, reader, "eshu_dp_reducer_requeue_total",
					telemetry.MetricDimensionReason, string(telemetry.RequeueReasonWaitingWake))
				if gotRequeues != outcome.want {
					t.Fatalf("waiting_wake requeue = %d, want %d", gotRequeues, outcome.want)
				}
				gotOutcome := wakeCounterByAttr(t, reader, "eshu_dp_reducer_waiting_wake_total",
					telemetry.MetricDimensionOutcome, telemetry.WaitingWakeOutcomeReopened)
				if gotOutcome < 1 {
					t.Fatalf("outcome reopened = %d, want the wake statement counted even on rollback", gotOutcome)
				}
			})
		}
	}
}
