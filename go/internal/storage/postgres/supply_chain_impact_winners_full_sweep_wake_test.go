// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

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
			err := winners.WakeFullSweepAfterCommit(store, context.Background(), time.Unix(1000, 0).UTC())
			if (err != nil) != (tc.commitErr != nil) {
				t.Fatalf("wake error = %v, want error %v", err, tc.commitErr != nil)
			}
			if got := waitingWakeRequeues(t, reader); got != tc.want {
				t.Fatalf("waiting_wake requeue = %d, want %d", got, tc.want)
			}
			if got := waitingWakeOutcome(t, reader, telemetry.WaitingWakeOutcomeReopened); got < 1 {
				t.Fatalf("outcome reopened = %d, want the wake statement counted even on rollback", got)
			}
		})
	}
}
