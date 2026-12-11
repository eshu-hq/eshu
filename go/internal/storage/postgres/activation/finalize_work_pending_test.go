// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
)

// TestFinalizeWorkPendingRequeuesAtPollCadence pins the #12581 fix: a
// work_pending Finalize (phase ready, wake committed, but a
// deployment_mapping handler still claimed/running or more waiting rows
// than one wake batch) must shorten the obligation's lease to
// WorkPendingRetryDelay in the same transaction, so the consumer reclaims
// and re-finalizes it at poll cadence instead of after the full
// production lease (obligation.DefaultActivationLease, 30m). Before the
// fix the row kept its 30m lease and no claim could settle it inside any
// test-cell or operator budget.
func TestFinalizeWorkPendingRequeuesAtPollCadence(t *testing.T) {
	t.Parallel()

	work := Obligation{
		ScopeID:      "git:work-pending",
		GenerationID: "gen-work-pending-1",
		LeaseOwner:   "owner-1",
		LeaseToken:   7,
	}
	newTx := func() *fakeActivationTx {
		return &fakeActivationTx{
			activeGen:     work.GenerationID,
			leaseToken:    work.LeaseToken,
			leaseOwner:    work.LeaseOwner,
			state:         string(StateLeased),
			unexpired:     true,
			phaseReady:    true,
			wokenRows:     1,
			remainingWork: true,
			stillOwned:    true,
			requeueRows:   1,
		}
	}

	t.Run("work_pending_shortens_lease_and_commits_wake", func(t *testing.T) {
		t.Parallel()
		tx := newTx()
		res, err := NewStore(&fakeActivationDB{tx: tx}).Finalize(context.Background(), work)
		if err != nil {
			t.Fatalf("Finalize() error = %v", err)
		}
		if res.Outcome != OutcomeWorkPending || res.Woken != 1 || res.RetryAfter != WorkPendingRetryDelay {
			t.Fatalf("Finalize() = %+v, want outcome=work_pending woken=1 retry_after=%v", res, WorkPendingRetryDelay)
		}
		if tx.requeueCalls != 1 {
			t.Fatalf("requeueCalls = %d, want 1: a work_pending obligation kept its full lease (#12581)", tx.requeueCalls)
		}
		if !tx.committed || tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want the wake and the lease shortening committed together", tx.committed, tx.rolledBack)
		}
		// requeueWorkPendingQuery takes the delay in milliseconds as its last
		// argument; a unit slip (ns, s, or a flipped operator) would park the
		// row for the wrong time.
		wantMillis := float64(WorkPendingRetryDelay.Milliseconds())
		if n := len(tx.requeueArgs); n == 0 || tx.requeueArgs[n-1] != wantMillis {
			t.Fatalf("requeue args = %v, want the fence followed by %v ms", tx.requeueArgs, wantMillis)
		}
	})

	t.Run("work_pending_requeue_error_wraps_and_rolls_back", func(t *testing.T) {
		t.Parallel()
		tx := newTx()
		injected := errors.New("requeue exec failed")
		tx.requeueErr = injected
		_, err := NewStore(&fakeActivationDB{tx: tx}).Finalize(context.Background(), work)
		if !errors.Is(err, injected) {
			t.Fatalf("Finalize() error = %v, want the requeue error wrapped so retry classification sees it", err)
		}
		if tx.committed {
			t.Fatal("committed = true, want rollback when the requeue statement fails")
		}
	})

	t.Run("runner_store_carries_retry_after", func(t *testing.T) {
		t.Parallel()
		store := RunnerStore{Store: NewStore(&fakeActivationDB{tx: newTx()})}
		res, err := store.FinalizeActivation(context.Background(), obligation.Obligation{
			ScopeID: work.ScopeID, GenerationID: work.GenerationID,
			LeaseOwner: work.LeaseOwner, LeaseToken: work.LeaseToken,
		})
		if err != nil {
			t.Fatalf("FinalizeActivation() error = %v", err)
		}
		if res.Outcome != obligation.OutcomeWorkPending || res.RetryAfter != WorkPendingRetryDelay {
			t.Fatalf("FinalizeActivation() = %+v, want work_pending with retry_after=%v for the consumer's telemetry",
				res, WorkPendingRetryDelay)
		}
	})

	t.Run("work_pending_lost_lease_fence_rolls_back", func(t *testing.T) {
		t.Parallel()
		tx := newTx()
		tx.requeueRows = 0
		_, err := NewStore(&fakeActivationDB{tx: tx}).Finalize(context.Background(), work)
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("Finalize() error = %v, want wrapped ErrLeaseLost", err)
		}
		if tx.committed {
			t.Fatal("committed = true, want rollback when the requeue fence matches no row")
		}
	})

	t.Run("retry_delay_derives_from_poll_interval", func(t *testing.T) {
		t.Parallel()
		if WorkPendingRetryDelay != obligation.DefaultActivationPollInterval/2 {
			t.Fatalf("WorkPendingRetryDelay = %v, want DefaultActivationPollInterval/2 = %v",
				WorkPendingRetryDelay, obligation.DefaultActivationPollInterval/2)
		}
		if WorkPendingRetryDelay <= 0 || WorkPendingRetryDelay >= obligation.DefaultActivationLease {
			t.Fatalf("WorkPendingRetryDelay = %v, want 0 < delay < DefaultActivationLease %v",
				WorkPendingRetryDelay, obligation.DefaultActivationLease)
		}
	})
}
