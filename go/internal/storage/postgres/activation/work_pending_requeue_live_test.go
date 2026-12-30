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
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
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

	before := workPendingDBNow(t, f)
	result, err := f.oblig.Finalize(f.ctx, *obligation)
	after := workPendingDBNow(t, f)
	if err != nil || result.Outcome != activation.OutcomeWorkPending {
		t.Fatalf("finalize while handler claimed = %+v err=%v, want work_pending", result, err)
	}
	if state := f.obligationState(t, f.gen); state != "leased" {
		t.Fatalf("obligation state after work_pending = %q, want leased", state)
	}
	// The update ran between the two database-clock reads, so the shortened
	// lease must land in [before+delay, after+delay]. The bracket is read from
	// the database clock, so a slow runner widens it instead of flaking, while
	// a unit mistake in the delay argument (ms vs s) or a lease left at the
	// 30-minute claim value falls outside it.
	assertWorkPendingLeaseBracket(t, workPendingLeaseUntil(t, f), before, after)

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
	// can take the row back immediately. The probe is judged on the database
	// clock, not elapsed wall time: once the DB says the shortened lease has
	// lapsed, a reclaim is legitimate and the probe stops before claiming.
	shortened := workPendingLeaseUntil(t, f)
	for workPendingDBNow(t, f).Before(shortened) {
		work, err := f.oblig.Claim(f.ctx, "wp-fence-spinner", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if work == nil {
			break
		}
		if work.ScopeID == f.scope && work.GenerationID == f.gen {
			if claimedAt := workPendingDBNow(t, f); claimedAt.Before(shortened) {
				t.Fatalf("work_pending obligation reclaimed at %s, before its shortened lease expired at %s, want unclaimable until WorkPendingRetryDelay",
					claimedAt, shortened)
			}
			t.Skipf("runner stalled past WorkPendingRetryDelay (%v) between Finalize and the same-drain probe; the not-reclaimable assertion is unprovable on this run",
				activation.WorkPendingRetryDelay)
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
	rowBefore := f.row(t, intent.IntentID, false)
	clockBefore := workPendingDBNow(t, f)
	again, err := f.oblig.Finalize(f.ctx, *second)
	clockAfter := workPendingDBNow(t, f)
	if err != nil || again.Outcome != activation.OutcomeWorkPending || again.Woken != 0 {
		t.Fatalf("reclaimed finalize while handler in flight = %+v err=%v, want work_pending woken=0", again, err)
	}
	f.mustEqual(t, "in-flight deployment_mapping row", intent.IntentID, rowBefore)
	var token int64
	if err := f.db.QueryRowContext(f.ctx,
		"SELECT claim_token FROM activation_obligations WHERE scope_id=$1 AND generation_id=$2 AND state='leased'",
		f.scope, f.gen).Scan(&token); err != nil {
		t.Fatal(err)
	}
	if token != second.LeaseToken {
		t.Fatalf("after repeated work_pending: claim_token=%d, want %d", token, second.LeaseToken)
	}
	assertWorkPendingLeaseBracket(t, workPendingLeaseUntil(t, f), clockBefore, clockAfter)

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

// TestActivationObligationWorkPendingRequeueOnlyShortensLive pins the LEAST
// guard in requeueWorkPendingQuery (#12581): a claim made with a lease
// already shorter than WorkPendingRetryDelay keeps its own expiry through a
// work_pending Finalize. Replacing LEAST(lease_until, X) with X would push the
// lease out to the full delay and fail this test.
func TestActivationObligationWorkPendingRequeueOnlyShortensLive(t *testing.T) {
	f := newActivationMatrix(t, "activation_wp_short", true)
	f.enqueueClaim(t, reducer.DomainDeploymentMapping, f.scope, f.gen, "work-pending-short")
	f.maintenance(t)
	shortLease := activation.WorkPendingRetryDelay - 2*time.Second
	obligation := f.claimObligation(t, "wp-short-owner", shortLease, f.gen)
	claimed := workPendingLeaseUntil(t, f)

	result, err := f.oblig.Finalize(f.ctx, *obligation)
	if err != nil || result.Outcome != activation.OutcomeWorkPending {
		t.Fatalf("finalize while handler claimed = %+v err=%v, want work_pending", result, err)
	}
	if got := workPendingLeaseUntil(t, f); !got.Equal(claimed) {
		t.Fatalf("lease_until after work_pending = %s, want unchanged %s: a lease shorter than WorkPendingRetryDelay (%v) must never be lengthened",
			got, claimed, activation.WorkPendingRetryDelay)
	}
}

// workPendingDBNow reads the database wall clock the lease columns use.
func workPendingDBNow(t *testing.T, f activationMatrix) time.Time {
	t.Helper()
	var now time.Time
	if err := f.db.QueryRowContext(f.ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now
}

// workPendingLeaseUntil reads the fixture obligation's lease expiry.
func workPendingLeaseUntil(t *testing.T, f activationMatrix) time.Time {
	t.Helper()
	var leaseUntil time.Time
	if err := f.db.QueryRowContext(f.ctx,
		"SELECT lease_until FROM activation_obligations WHERE scope_id=$1 AND generation_id=$2",
		f.scope, f.gen).Scan(&leaseUntil); err != nil {
		t.Fatal(err)
	}
	return leaseUntil
}

// assertWorkPendingLeaseBracket requires leaseUntil to equal the database
// clock at the update plus WorkPendingRetryDelay, given that the update ran
// between the before and after clock reads.
func assertWorkPendingLeaseBracket(t *testing.T, leaseUntil, before, after time.Time) {
	t.Helper()
	const slack = 5 * time.Millisecond
	low := before.Add(activation.WorkPendingRetryDelay - slack)
	high := after.Add(activation.WorkPendingRetryDelay + slack)
	if leaseUntil.Before(low) || leaseUntil.After(high) {
		t.Fatalf("lease_until after work_pending = %s, want within [%s, %s] (WorkPendingRetryDelay %v from the update on the database clock); the full claim lease parks the obligation (#12581)",
			leaseUntil, low, high, activation.WorkPendingRetryDelay)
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
