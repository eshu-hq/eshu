// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11250 relationship-activation park/commit interleave and contention proofs: coarse and narrowed relationship_generation_active waits parked in an activation's open window past the rendezvous timeout are reopened by the post-commit re-wake without audit/backstop, in all orders, with zero 40P01 under concurrency; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

type relationshipResolutionWaitCause struct {
	repos    []string
	blocking []string
}

func (relationshipResolutionWaitCause) Error() string   { return "relationship resolution not ready" }
func (relationshipResolutionWaitCause) Retryable() bool { return true }
func (relationshipResolutionWaitCause) FailureClass() string {
	return correlation.WorkloadMaterializationResolutionNotReadyFailureClass
}

type narrowedRelationshipResolutionWaitCause struct {
	relationshipResolutionWaitCause
}

func (c narrowedRelationshipResolutionWaitCause) CorpusWaitRepoIDs() []string { return c.repos }
func (c narrowedRelationshipResolutionWaitCause) CorpusWaitBlockingScopeIDs() []string {
	return c.blocking
}

func requireRelationshipWaiterWoken(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	waiterID string,
) {
	t.Helper()
	got := readWaitingRow(t, ctx, database, waiterID)
	if got.waitRows != 0 {
		t.Fatalf("waiter %s still parked (wait rows = %d, visible_at = %v): relationship activation wake was lost and only audit/backstop can reopen it (#11250)",
			waiterID, got.waitRows, got.visibleAt.Time)
	}
	if got.status != "retrying" && got.status != "claimed" {
		t.Fatalf("waiter %s status = %q, want retrying or claimed", waiterID, got.status)
	}
	if got.attempts != 1 {
		t.Fatalf("waiter %s attempt_count = %d, want 1 (non-counting wait)", waiterID, got.attempts)
	}
}

// TestWaitingRelationshipActivationParkInterleaveLive proves that both coarse
// and narrowed relationship_generation_active waits are reopened after an
// activation commits even when the activation's transaction stays open past
// reducerqueue.NarrowedParkRendezvousTimeout (so the #11256 park rendezvous degrades and
// the park's satisfaction re-check misses the uncommitted activation), plus
// both unheld orders (#11250).
func TestWaitingRelationshipActivationParkInterleaveLive(t *testing.T) {
	ctx := context.Background()

	t.Run("coarse/held_window", func(t *testing.T) {
		base, targetDSN := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID, genID, waiterID := "rel-coarse-held", "rel-coarse-g1", "rel-coarse-waiter"
		seedNarrowWaitScope(t, ctx, base, scopeID, genID, "pending", clock)
		addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, reducer.DomainWorkloadMaterialization, clock)

		waiterDB := pingedFairnessDB(t, ctx, targetDSN)

		hook, reached, release := newCommitHold(t)
		providerDB := pingedFairnessDB(t, ctx, targetDSN)
		store := pgrel.NewRelationshipStore(holdBeforeCommitDB{
			SQLDB:          postgres.SQLDB{DB: providerDB},
			onBeforeCommit: hook,
		})
		done := make(chan error, 1)
		go func() { done <- store.ActivateResolutionGeneration(ctx, genID, scopeID) }()

		select {
		case <-reached:
		case err := <-done:
			t.Fatalf("activation finished before commit hold: %v", err)
		case <-time.After(30 * time.Second):
			t.Fatal("activation never reached commit hold")
		}

		// Claim and park while the activation holds its transaction open past
		// reducerqueue.NarrowedParkRendezvousTimeout (3s): lockInflightOwnGateConsumersSQL
		// only locked already-claimed rows, so a fresh claim inside the window
		// parks cleanly, its #11256 rendezvous degrades at 3s, and its re-check
		// misses the uncommitted activation.
		waiterQ, intent := claimWaitingRow(t, ctx, waiterDB, &clock, reducer.DomainWorkloadMaterialization)
		if err := waiterQ.Fail(ctx, intent, relationshipResolutionWaitCause{}); err != nil {
			t.Fatalf("park inside window: %v", err)
		}
		if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
			t.Fatalf("wait rows inside window = %d, want 1 (parked)", got.waitRows)
		}

		release()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("activation: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("activation did not finish after release")
		}
		requireRelationshipWaiterWoken(t, ctx, base, waiterID)
	})

	t.Run("coarse/park_first", func(t *testing.T) {
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID, genID, waiterID := "rel-coarse-pf", "rel-coarse-pf-g1", "rel-coarse-pf-waiter"
		seedNarrowWaitScope(t, ctx, base, scopeID, genID, "pending", clock)
		addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, reducer.DomainWorkloadMaterialization, clock)

		waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, reducer.DomainWorkloadMaterialization)
		if err := waiterQ.Fail(ctx, intent, relationshipResolutionWaitCause{}); err != nil {
			t.Fatalf("park first: %v", err)
		}
		if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
			t.Fatalf("wait rows after park = %d, want 1", got.waitRows)
		}
		if err := pgrel.NewRelationshipStore(postgres.SQLDB{DB: base}).ActivateResolutionGeneration(ctx, genID, scopeID); err != nil {
			t.Fatalf("activation: %v", err)
		}
		requireRelationshipWaiterWoken(t, ctx, base, waiterID)
	})

	t.Run("coarse/provider_first", func(t *testing.T) {
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID, genID, waiterID := "rel-coarse-prf", "rel-coarse-prf-g1", "rel-coarse-prf-waiter"
		seedNarrowWaitScope(t, ctx, base, scopeID, genID, "pending", clock)
		addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, reducer.DomainWorkloadMaterialization, clock)

		waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, reducer.DomainWorkloadMaterialization)
		if err := pgrel.NewRelationshipStore(postgres.SQLDB{DB: base}).ActivateResolutionGeneration(ctx, genID, scopeID); err != nil {
			t.Fatalf("activation: %v", err)
		}
		if err := waiterQ.Fail(ctx, intent, relationshipResolutionWaitCause{}); err != nil {
			t.Fatalf("park after activation: %v", err)
		}
		requireRelationshipWaiterWoken(t, ctx, base, waiterID)
	})

	t.Run("narrowed/held_window", func(t *testing.T) {
		base, targetDSN := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		waiterScope, waiterGen, waiterID := "rel-nar-waiter-scope", "rel-nar-waiter-g1", "rel-nar-waiter"
		blockerScope, blockerGen := "rel-nar-blocker-scope", "rel-nar-blocker-g1"
		seedNarrowWaitScope(t, ctx, base, waiterScope, waiterGen, "active", clock)
		seedNarrowWaitScope(t, ctx, base, blockerScope, blockerGen, "pending", clock)
		addOwnGateItem(t, ctx, base, waiterID, waiterScope, waiterGen, reducer.DomainWorkloadMaterialization, clock)

		waiterDB := pingedFairnessDB(t, ctx, targetDSN)
		waiterQ, intent := claimWaitingRow(t, ctx, waiterDB, &clock, reducer.DomainWorkloadMaterialization)

		hook, reached, release := newCommitHold(t)
		providerDB := pingedFairnessDB(t, ctx, targetDSN)
		store := pgrel.NewRelationshipStore(holdBeforeCommitDB{
			SQLDB:          postgres.SQLDB{DB: providerDB},
			onBeforeCommit: hook,
		})
		done := make(chan error, 1)
		go func() { done <- store.ActivateResolutionGeneration(ctx, blockerGen, blockerScope) }()

		select {
		case <-reached:
		case err := <-done:
			t.Fatalf("blocker activation finished before commit hold: %v", err)
		case <-time.After(30 * time.Second):
			t.Fatal("blocker activation never reached commit hold")
		}

		cause := narrowedRelationshipResolutionWaitCause{
			relationshipResolutionWaitCause: relationshipResolutionWaitCause{
				repos:    []string{"repo-nar-1"},
				blocking: []string{blockerScope},
			},
		}
		if err := waiterQ.Fail(ctx, intent, cause); err != nil {
			t.Fatalf("park narrowed inside window: %v", err)
		}
		if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
			t.Fatalf("narrowed wait rows inside window = %d, want 1 (parked)", got.waitRows)
		}

		release()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("blocker activation: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("blocker activation did not finish after release")
		}
		requireRelationshipWaiterWoken(t, ctx, base, waiterID)
	})

	t.Run("narrowed/park_first", func(t *testing.T) {
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		waiterScope, waiterGen, waiterID := "rel-nar-pf-scope", "rel-nar-pf-g1", "rel-nar-pf-waiter"
		blockerScope, blockerGen := "rel-nar-pf-blocker", "rel-nar-pf-blocker-g1"
		seedNarrowWaitScope(t, ctx, base, waiterScope, waiterGen, "active", clock)
		seedNarrowWaitScope(t, ctx, base, blockerScope, blockerGen, "pending", clock)
		addOwnGateItem(t, ctx, base, waiterID, waiterScope, waiterGen, reducer.DomainWorkloadMaterialization, clock)

		waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, reducer.DomainWorkloadMaterialization)
		cause := narrowedRelationshipResolutionWaitCause{
			relationshipResolutionWaitCause: relationshipResolutionWaitCause{
				repos:    []string{"repo-nar-pf"},
				blocking: []string{blockerScope},
			},
		}
		if err := waiterQ.Fail(ctx, intent, cause); err != nil {
			t.Fatalf("park narrowed first: %v", err)
		}
		if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
			t.Fatalf("narrowed wait rows after park = %d, want 1", got.waitRows)
		}
		if err := pgrel.NewRelationshipStore(postgres.SQLDB{DB: base}).ActivateResolutionGeneration(ctx, blockerGen, blockerScope); err != nil {
			t.Fatalf("blocker activation: %v", err)
		}
		requireRelationshipWaiterWoken(t, ctx, base, waiterID)
	})

	t.Run("narrowed/provider_first", func(t *testing.T) {
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		waiterScope, waiterGen, waiterID := "rel-nar-prf-scope", "rel-nar-prf-g1", "rel-nar-prf-waiter"
		blockerScope, blockerGen := "rel-nar-prf-blocker", "rel-nar-prf-blocker-g1"
		seedNarrowWaitScope(t, ctx, base, waiterScope, waiterGen, "active", clock)
		seedNarrowWaitScope(t, ctx, base, blockerScope, blockerGen, "pending", clock)
		addOwnGateItem(t, ctx, base, waiterID, waiterScope, waiterGen, reducer.DomainWorkloadMaterialization, clock)

		waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, reducer.DomainWorkloadMaterialization)
		if err := pgrel.NewRelationshipStore(postgres.SQLDB{DB: base}).ActivateResolutionGeneration(ctx, blockerGen, blockerScope); err != nil {
			t.Fatalf("blocker activation: %v", err)
		}
		cause := narrowedRelationshipResolutionWaitCause{
			relationshipResolutionWaitCause: relationshipResolutionWaitCause{
				repos:    []string{"repo-nar-prf"},
				blocking: []string{blockerScope},
			},
		}
		if err := waiterQ.Fail(ctx, intent, cause); err != nil {
			t.Fatalf("park narrowed after activation: %v", err)
		}
		requireRelationshipWaiterWoken(t, ctx, base, waiterID)
	})
}

// TestWaitingRelationshipActivationParkContentionLive runs concurrent coarse
// and narrowed relationship_generation_active parks alongside a held
// activation, a duplicate concurrent activation, reducer claims, and the
// waiting audit, requiring zero 40P01 deadlocks and zero stranded waiters
// (#11250).
func TestWaitingRelationshipActivationParkContentionLive(t *testing.T) {
	ctx := context.Background()
	for _, auditThroughout := range []bool{false, true} {
		name := "seeded"
		if auditThroughout {
			name = "audit_throughout"
		}
		t.Run(name, func(t *testing.T) {
			runRelationshipActivationContentionRound(t, ctx, "rel-contend-"+name, auditThroughout)
		})
	}
}

func runRelationshipActivationContentionRound(t *testing.T, ctx context.Context, prefix string, auditThroughout bool) {
	base, targetDSN := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	targetScope, targetGen := prefix+"-target", prefix+"-target-g1"
	narrowScope, narrowGen := prefix+"-narrow", prefix+"-narrow-g1"
	seedNarrowWaitScope(t, ctx, base, targetScope, targetGen, "pending", clock)
	seedNarrowWaitScope(t, ctx, base, narrowScope, narrowGen, "active", clock)

	const totalWaiters = 6
	type waiterSpec struct {
		id    string
		cause error
	}
	specs := make([]waiterSpec, 0, totalWaiters)
	for i := range totalWaiters {
		id := fmt.Sprintf("%s-waiter-%d", prefix, i)
		if i%2 == 0 {
			addOwnGateItem(t, ctx, base, id, targetScope, targetGen, reducer.DomainWorkloadMaterialization, clock)
		} else {
			addOwnGateItem(t, ctx, base, id, narrowScope, narrowGen, reducer.DomainWorkloadMaterialization, clock)
		}
		var cause error = relationshipResolutionWaitCause{}
		if i%2 == 1 {
			cause = narrowedRelationshipResolutionWaitCause{
				relationshipResolutionWaitCause: relationshipResolutionWaitCause{
					repos:    []string{fmt.Sprintf("repo-%d", i)},
					blocking: []string{targetScope},
				},
			}
		}
		specs = append(specs, waiterSpec{id: id, cause: cause})
	}

	deadlocksBefore := databaseDeadlocks(t, ctx, base)
	errs := &contentionErrors{}

	parkQueues := make([]reducerqueue.ReducerQueue, totalWaiters)
	for i := range totalWaiters {
		parkQueues[i] = newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock, reducer.DomainWorkloadMaterialization)
	}
	claimQ := newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock, reducer.DomainWorkloadMaterialization)
	auditDB := postgres.SQLDB{DB: pingedFairnessDB(t, ctx, targetDSN)}
	providerDB := pingedFairnessDB(t, ctx, targetDSN)
	dupDB := pingedFairnessDB(t, ctx, targetDSN)

	hook, reached, release := newCommitHold(t)
	actDone := make(chan error, 1)
	go func() {
		store := pgrel.NewRelationshipStore(holdBeforeCommitDB{
			SQLDB:          postgres.SQLDB{DB: providerDB},
			onBeforeCommit: hook,
		})
		actDone <- store.ActivateResolutionGeneration(ctx, targetGen, targetScope)
	}()
	select {
	case <-reached:
	case err := <-actDone:
		t.Fatalf("activation finished before commit hold: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("activation never reached commit hold")
	}

	// Claim all waiters inside the open window (after lockInflightOwnGateConsumersSQL
	// already ran, so same-scope coarse rows are not row-locked by the held activation).
	causeByID := make(map[string]error, totalWaiters)
	for _, spec := range specs {
		causeByID[spec.id] = spec.cause
	}
	claimed := make([]reducercontract.Intent, 0, totalWaiters)
	for i := range totalWaiters {
		intent, ok, err := parkQueues[i].Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("claim waiter %d inside window: ok=%v err=%v", i, ok, err)
		}
		claimed = append(claimed, intent)
	}

	park := func(wg *sync.WaitGroup, idx int, intent reducercontract.Intent) {
		queue := parkQueues[idx]
		cause := causeByID[intent.IntentID]
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs.add("park "+intent.IntentID, queue.Fail(ctx, intent, cause))
		}()
	}

	stopLoops := make(chan struct{})
	var loops sync.WaitGroup
	var claims atomic.Int64
	ackContentionLoop(&loops, stopLoops, errs, "reducer claim", func() error {
		_, ok, err := claimQ.Claim(ctx)
		if ok {
			claims.Add(1)
		}
		return err
	})
	stopAudit := make(chan struct{})
	var audit sync.WaitGroup
	ackContentionLoop(&audit, stopAudit, errs, "audit", func() error {
		_, _, _, err := reducerqueue.AuditWaitingItems(ctx, auditDB, nil, time.Now().UTC(), reducerqueue.DefaultWaitingAuditInterval, 100)
		return err
	})

	dupDone := make(chan error, 1)
	go func() {
		dupDone <- pgrel.NewRelationshipStore(postgres.SQLDB{DB: dupDB}).ActivateResolutionGeneration(ctx, targetGen, targetScope)
	}()

	split := totalWaiters
	if auditThroughout {
		split = totalWaiters / 2
	}
	var inWindow sync.WaitGroup
	for i := range split {
		park(&inWindow, i, claimed[i])
	}
	inWindow.Wait()
	if !auditThroughout {
		close(stopAudit)
		audit.Wait()
	}

	var acrossCommit sync.WaitGroup
	for i := split; i < totalWaiters; i++ {
		park(&acrossCommit, i, claimed[i])
	}
	release()
	select {
	case err := <-actDone:
		if err != nil {
			t.Fatalf("activation: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("activation never committed after release")
	}
	select {
	case err := <-dupDone:
		if err != nil {
			errs.add("duplicate activation", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("duplicate activation never finished")
	}
	acrossCommit.Wait()
	if auditThroughout {
		close(stopAudit)
		audit.Wait()
	}
	close(stopLoops)
	loops.Wait()

	msgs, deadlocks := ackContentionSnapshot(errs)
	if deadlocks != 0 {
		t.Errorf("%d 40P01 under contention: %q", deadlocks, msgs)
	}
	for _, msg := range msgs {
		t.Errorf("concurrent step failed: %s", msg)
	}
	for _, spec := range specs {
		got := readWaitingRow(t, ctx, base, spec.id)
		if got.waitRows != 0 {
			t.Errorf("waiter %s still parked after activation committed (status %q, visible_at %v): lost wake (#11250)",
				spec.id, got.status, got.visibleAt.Time)
		}
		if got.attempts != 1 {
			t.Errorf("waiter %s attempt_count = %d, want 1", spec.id, got.attempts)
		}
	}
	reopened, _, _, err := reducerqueue.AuditWaitingItems(ctx, postgres.SQLDB{DB: base}, nil, time.Now().UTC(), reducerqueue.DefaultWaitingAuditInterval, 100)
	if err != nil {
		t.Fatalf("final audit: %v", err)
	}
	if reopened != 0 {
		t.Errorf("final audit reopened %d waits, want 0", reopened)
	}
	requireNoNewDeadlocks(t, ctx, base, deadlocksBefore)
	t.Logf("round %s: %d reducer claims of woken relationship waiters", prefix, claims.Load())
}
