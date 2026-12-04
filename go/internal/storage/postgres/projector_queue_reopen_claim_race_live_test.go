// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11185 disposable PostgreSQL 18 race proof: a reconcile re-open or refinalize re-run racing a projector claim over 30 rounds always leaves exactly one accepted holder, the newest claim, at a strictly higher attempt than every earlier claim; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// reopenClaimRaceRounds is how many reopen-versus-claim races each proof runs.
const reopenClaimRaceRounds = 30

// raceReopenAndClaim starts reopen and a Claim on separate pool connections
// at once. When the claim ran before the re-open committed and found nothing,
// it claims again after both finish, so every round ends with one claim.
func (f *staleFenceFixture) raceReopenAndClaim(round int, reopen func() error) projector.ScopeGenerationWork {
	f.t.Helper()
	ctx := context.Background()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var reopenErr, claimErr error
	var work projector.ScopeGenerationWork
	var claimed bool
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		reopenErr = reopen()
	}()
	go func() {
		defer wg.Done()
		<-start
		work, claimed, claimErr = f.queue.Claim(ctx)
	}()
	close(start)
	wg.Wait()
	if reopenErr != nil || claimErr != nil {
		f.t.Fatalf("round %d: reopen err = %v, claim err = %v", round, reopenErr, claimErr)
	}
	if !claimed {
		return f.claim(fmt.Sprintf("round %d after the race", round))
	}
	return work
}

// assertOneAcceptedHolder checks the round's claim raised the attempt fence
// above every earlier claim, matches the stored row, and that among every
// holder so far only the newest one's Heartbeat is accepted.
func (f *staleFenceFixture) assertOneAcceptedHolder(round int, workItemID string, holders []projector.ScopeGenerationWork) {
	f.t.Helper()
	newest := holders[len(holders)-1]
	for _, earlier := range holders[:len(holders)-1] {
		if newest.AttemptCount <= earlier.AttemptCount {
			f.t.Fatalf("round %d: claim attempt %d is not above an earlier claim's %d: attempt_count went down",
				round, newest.AttemptCount, earlier.AttemptCount)
		}
	}
	if stored := f.readRowState(workItemID); stored.attempt != newest.AttemptCount {
		f.t.Fatalf("round %d: stored attempt %d, newest claim %d", round, stored.attempt, newest.AttemptCount)
	}
	accepted := 0
	for i, holder := range holders {
		if err := f.queue.Heartbeat(context.Background(), holder); err == nil {
			accepted++
			if i != len(holders)-1 {
				f.t.Fatalf("round %d: stale holder at attempt %d was accepted", round, holder.AttemptCount)
			}
		}
	}
	if accepted != 1 {
		f.t.Fatalf("round %d: %d holders accepted, want exactly the newest", round, accepted)
	}
}

// TestProjectorReprojectRacingClaimKeepsOneHolderLive races the skipped-parse
// re-open against a Claim on two connections. Even rounds start from a
// succeeded row (the terminal branch), odd rounds from a running row whose
// lease expired (the expired-lease branch, which Claim reclaims too).
func TestProjectorReprojectRacingClaimKeepsOneHolderLive(t *testing.T) {
	f := newStaleFenceFixture(t)
	ctx := context.Background()
	scopeID := fmt.Sprintf("race-reproject-%d", time.Now().UnixNano())
	generationID := scopeID + "-g"
	f.seedGeneration(scopeID, generationID, "pending", "id1")
	if err := f.queue.Enqueue(ctx, scopeID, generationID); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	workItemID := projectorWorkItemID(scopeID, generationID)
	f.clock = time.Now().UTC().Add(time.Hour) // every re-open's visible_at has passed
	holders := []projector.ScopeGenerationWork{f.claim("seed claim")}
	if err := f.queue.Ack(ctx, holders[0], projectorruntime.Result{}); err != nil {
		t.Fatalf("seed ack: %v", err)
	}
	for round := 1; round <= reopenClaimRaceRounds; round++ {
		reproject := func() error {
			_, err := f.store.ReprojectActiveGeneration(ctx, scope.ActiveReprojection{
				ScopeID: scopeID, GenerationID: generationID, CommitSHA: "c1", PreparseIdentity: "id1", Reason: "interval_elapsed",
			})
			return err
		}
		if round%2 == 1 {
			if err := reproject(); err != nil {
				t.Fatalf("round %d: reopen before the holder: %v", round, err)
			}
			holders = append(holders, f.claim(fmt.Sprintf("round %d holder", round)))
			if _, err := f.db.Exec(`UPDATE fact_work_items SET status = 'running', claim_until = now() - interval '1 second'
WHERE work_item_id = $1`, workItemID); err != nil {
				t.Fatalf("expire lease: %v", err)
			}
		}
		work := f.raceReopenAndClaim(round, reproject)
		holders = append(holders, work)
		f.assertOneAcceptedHolder(round, workItemID, holders)
		if err := f.queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
			t.Fatalf("round %d: newest holder ack: %v", round, err)
		}
	}
}

// TestProjectorRefinalizeRacingClaimKeepsOneHolderLive races a refinalize
// rerun against a Claim while the previous holder's lease is still live. The
// rerun displaces that holder (#11185 keeps this and documents it): its
// writes must be refused from then on, and the claim that follows must take
// a higher attempt.
func TestProjectorRefinalizeRacingClaimKeepsOneHolderLive(t *testing.T) {
	f := newStaleFenceFixture(t)
	scopeID := fmt.Sprintf("race-refinalize-%d", time.Now().UnixNano())
	generationID := scopeID + "-g"
	f.seedGeneration(scopeID, generationID, "active", "")
	workItemID := "refinalize_" + scopeID + "_" + generationID
	f.refinalize(scopeID, generationID)
	f.clock = time.Now().UTC().Add(time.Hour)
	holders := []projector.ScopeGenerationWork{f.claim("seed claim")}
	for round := 1; round <= reopenClaimRaceRounds; round++ {
		work := f.raceReopenAndClaim(round, func() error { return f.refinalizeErr(scopeID, generationID) })
		holders = append(holders, work)
		f.assertOneAcceptedHolder(round, workItemID, holders)
	}
}
