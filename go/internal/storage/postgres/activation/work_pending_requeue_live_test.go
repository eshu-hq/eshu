// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12581 a work_pending Finalize (deployment_mapping handler still claimed) shortens the 30m claim lease to WorkPendingRetryDelay: not reclaimable in the same drain cycle, reclaimed by a second owner with a higher token that fences the first, repeated idempotently while the handler is in flight, and completed after the handler's late Fail or Ack, on the full bootstrap schema in isolated disposable PostgreSQL schemas
//eshu:readiness:env ESHU_DEFERRED_PARTITION_PROOF_DSN

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
)

// TestActivationObligationWorkPendingRequeueLive is the #12581 regression:
// with the production 30-minute lease, a Finalize that lands while a
// deployment_mapping handler is still claimed returns work_pending. The
// obligation must become claimable again at poll cadence
// (WorkPendingRetryDelay), not after the full lease: the Ifá
// incremental-default cell waited 30s with the phase already published
// and completed=0 because the 30m lease parked the row. A second owner
// must reclaim it with a higher token once the shortened lease expires
// and complete it after the handler's late Fail.
func TestActivationObligationWorkPendingRequeueLive(t *testing.T) {
	f := newActivationMatrix(t, "activation_wp_requeue", true)
	intent := f.enqueueClaim(t, reducer.DomainDeploymentMapping, f.scope, f.gen, "work-pending-requeue")
	obligation := f.claimObligation(t, "wp-requeue-owner", 30*time.Minute, f.gen)
	f.maintenance(t)
	assertActivationBackwardPhase(t, f.ctx, f.db, f.target, true)

	result, err := f.oblig.Finalize(f.ctx, *obligation)
	if err != nil || result.Outcome != activation.OutcomeWorkPending {
		t.Fatalf("finalize while handler claimed = %+v err=%v, want work_pending", result, err)
	}
	if state := f.obligationState(t, f.gen); state != "leased" {
		t.Fatalf("obligation state after work_pending = %q, want leased", state)
	}
	var leaseSecs float64
	if err := f.db.QueryRowContext(f.ctx,
		"SELECT EXTRACT(EPOCH FROM lease_until - clock_timestamp()) FROM activation_obligations WHERE scope_id=$1 AND generation_id=$2",
		f.scope, f.gen).Scan(&leaseSecs); err != nil {
		t.Fatal(err)
	}
	if leaseSecs <= 0 || leaseSecs > activation.WorkPendingRetryDelay.Seconds()+2 {
		t.Fatalf("lease_until after work_pending is %.1fs from the database clock, want within WorkPendingRetryDelay %v (+2s slack); the full claim lease parks the obligation (#12581)",
			leaseSecs, activation.WorkPendingRetryDelay)
	}

	if err := f.reducerQ.Fail(f.ctx, intent, crossrepo.BackwardEvidenceNotReadyError{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
	}); err != nil {
		t.Fatal(err)
	}
	assertActivationTargetRetry(t, f.ctx, f.db, intent.ScopeID, intent.GenerationID, "retrying",
		crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass)

	// The consumer's next poll tick reclaims the expired shortened lease
	// instead of waiting out the 30-minute claim lease.
	deadline := time.Now().Add(30 * time.Second)
	var reclaimed *activation.Obligation
	for reclaimed == nil {
		work, err := f.oblig.Claim(f.ctx, "wp-requeue-owner-2", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if work != nil && work.ScopeID == f.scope && work.GenerationID == f.gen {
			reclaimed = work
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("work_pending obligation was not reclaimable within 30s of the shortened lease")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if reclaimed.LeaseToken <= obligation.LeaseToken {
		t.Fatalf("reclaimed claim_token = %d, want > %d", reclaimed.LeaseToken, obligation.LeaseToken)
	}
	if done, err := f.finalize(reclaimed); err != nil || !done {
		t.Fatalf("reclaimed finalize complete=%v err=%v", done, err)
	}
	f.mustClaimable(t, intent.IntentID)
}

// TestActivationObligationWorkPendingRequeueFencingLive pins the #12581
// interleavings: the shortened lease is not claimable inside the same drain
// cycle (no hot spin), a reclaim while the deployment_mapping handler is
// still in flight fences the first owner and repeats work_pending
// idempotently (no wake, no completion, lease shortened again under the new
// token), and the obligation completes once the handler acknowledges.
// Fresh pending rows still claim ahead of this expired retry; that ordering
// is TestActivationObligationClaimIgnoresFinishedRowsLive's
// prioritizes_pending_ahead_of_expired_leased_retries (#12478).
func TestActivationObligationWorkPendingRequeueFencingLive(t *testing.T) {
	f := newActivationMatrix(t, "activation_wp_fence", true)
	intent := f.enqueueClaim(t, reducer.DomainDeploymentMapping, f.scope, f.gen, "work-pending-fence")
	first := f.claimObligation(t, "wp-fence-owner-1", 30*time.Minute, f.gen)
	f.maintenance(t)
	result, err := f.oblig.Finalize(f.ctx, *first)
	if err != nil || result.Outcome != activation.OutcomeWorkPending {
		t.Fatalf("first finalize = %+v err=%v, want work_pending", result, err)
	}

	// Same drain cycle: the shortened lease has not expired, so no claimer
	// can take the row back immediately.
	for {
		work, err := f.oblig.Claim(f.ctx, "wp-fence-spinner", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if work == nil {
			break
		}
		if work.ScopeID == f.scope && work.GenerationID == f.gen {
			t.Fatal("work_pending obligation reclaimed in the same drain cycle as its requeue, want unclaimable until WorkPendingRetryDelay")
		}
	}

	awaitWorkPendingLeaseExpiry(t, f)
	second := f.claimObligation(t, "wp-fence-owner-2", 30*time.Minute, f.gen)
	if second.LeaseToken <= first.LeaseToken {
		t.Fatalf("reclaimed claim_token = %d, want > %d", second.LeaseToken, first.LeaseToken)
	}
	if stale, err := f.oblig.Finalize(f.ctx, *first); err != nil || stale.Outcome != activation.OutcomeNotOwner {
		t.Fatalf("first owner finalize after reclaim = %+v err=%v, want not_owner", stale, err)
	}

	// The handler is still claimed: the new owner's Finalize repeats
	// work_pending, wakes nothing, and shortens its own lease again.
	before := f.row(t, intent.IntentID, false)
	again, err := f.oblig.Finalize(f.ctx, *second)
	if err != nil || again.Outcome != activation.OutcomeWorkPending || again.Woken != 0 {
		t.Fatalf("reclaimed finalize while handler in flight = %+v err=%v, want work_pending woken=0", again, err)
	}
	f.mustEqual(t, "in-flight deployment_mapping row", intent.IntentID, before)
	var token int64
	var leaseSecs float64
	if err := f.db.QueryRowContext(f.ctx,
		"SELECT claim_token, EXTRACT(EPOCH FROM lease_until - clock_timestamp()) FROM activation_obligations WHERE scope_id=$1 AND generation_id=$2 AND state='leased'",
		f.scope, f.gen).Scan(&token, &leaseSecs); err != nil {
		t.Fatal(err)
	}
	if token != second.LeaseToken || leaseSecs <= 0 || leaseSecs > activation.WorkPendingRetryDelay.Seconds()+2 {
		t.Fatalf("after repeated work_pending: claim_token=%d lease=%.1fs, want token %d and lease within %v",
			token, leaseSecs, second.LeaseToken, activation.WorkPendingRetryDelay)
	}

	if err := f.reducerQ.Ack(f.ctx, intent, reducercontract.Result{IntentID: intent.IntentID, Domain: intent.Domain}); err != nil {
		t.Fatal(err)
	}
	awaitWorkPendingLeaseExpiry(t, f)
	third := f.claimObligation(t, "wp-fence-owner-3", 30*time.Minute, f.gen)
	if done, err := f.finalize(third); err != nil || !done {
		t.Fatalf("finalize after handler ack complete=%v err=%v", done, err)
	}
	if state := f.obligationState(t, f.gen); state != "completed" {
		t.Fatalf("obligation state = %q, want completed", state)
	}
}

// awaitWorkPendingLeaseExpiry waits on the database clock for the shortened
// work_pending lease to lapse; fixtures never rewrite lease timestamps.
func awaitWorkPendingLeaseExpiry(t *testing.T, f activationMatrix) {
	t.Helper()
	deadline := time.Now().Add(activation.WorkPendingRetryDelay + 10*time.Second)
	for {
		var expired bool
		if err := f.db.QueryRowContext(f.ctx,
			"SELECT lease_until<=clock_timestamp() FROM activation_obligations WHERE scope_id=$1 AND generation_id=$2",
			f.scope, f.gen).Scan(&expired); err != nil {
			t.Fatal(err)
		}
		if expired {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("work_pending lease did not lapse within %v on the database clock", activation.WorkPendingRetryDelay+10*time.Second)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
