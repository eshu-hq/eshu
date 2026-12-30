// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11250 tx-backed phase_committed park/commit interleave and contention proofs: both coarse and exact phase_committed waits parked inside the deferred-backfill fan-in publish transaction window are reopened after commit without audit/backstop, in all orders, with zero 40P01 under concurrency; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

type phaseCommittedTestCause struct {
	class string
}

func (c phaseCommittedTestCause) Error() string        { return "phase not ready: " + c.class }
func (phaseCommittedTestCause) Retryable() bool        { return true }
func (c phaseCommittedTestCause) FailureClass() string { return c.class }

func requirePhaseWaiterWoken(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	waiterID string,
) {
	t.Helper()
	got := readWaitingRow(t, ctx, database, waiterID)
	if got.waitRows != 0 {
		t.Fatalf("waiter %s still parked (wait rows = %d, visible_at = %v): phase publish wake was lost and only audit/backstop can reopen it (#11250)",
			waiterID, got.waitRows, got.visibleAt.Time)
	}
	if got.status != "retrying" && got.status != "claimed" {
		t.Fatalf("waiter %s status = %q, want retrying or claimed", waiterID, got.status)
	}
	if got.attempts != 1 {
		t.Fatalf("waiter %s attempt_count = %d, want 1 (non-counting wait)", waiterID, got.attempts)
	}
}

func publishBackfillPhaseForTest(
	ctx context.Context,
	store IngestionStore,
	scopeID, genID string,
) error {
	part := backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: genID}
	published, err := store.BackfillStore().PublishDeferredBackfillPartitions(
		ctx,
		map[backfill.ScopeGenerationPartition][]string{part: {"repo-" + scopeID}},
		nil, "", 1, nil,
	)
	if err != nil {
		return err
	}
	if published != 1 {
		return fmt.Errorf("published = %d, want 1", published)
	}
	return nil
}

// TestWaitingPhasePublishParkInterleaveLive proves that the tx-backed
// deferred-backfill phase publish reopens BOTH coarse and exact
// phase_committed waits parked inside its open transaction window, plus both
// unheld orders (#11250).
func TestWaitingPhasePublishParkInterleaveLive(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		domain reducercontract.Domain
		class  string
	}{
		{
			name:   "coarse",
			domain: reducer.DomainDeployableUnitCorrelation,
			class:  dependency.DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass,
		},
		{
			name:   "exact",
			domain: reducer.DomainDeploymentMapping,
			class:  crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/held_window", func(t *testing.T) {
			base, targetDSN := openWaitingDB(t, ctx)
			clock := time.Now().UTC().Truncate(time.Second)
			scopeID, genID, waiterID := "phase-held-"+tc.name, "phase-held-g1", "phase-held-waiter"
			seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
			addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, tc.domain, clock)

			waiterDB := pingedFairnessDB(t, ctx, targetDSN)
			waiterQ, intent := claimWaitingRow(t, ctx, waiterDB, &clock, tc.domain)

			hook, reached, release := newCommitHold(t)
			providerDB := pingedFairnessDB(t, ctx, targetDSN)
			ingestion := NewIngestionStore(holdBeforeCommitDB{
				SQLDB:          SQLDB{DB: providerDB},
				onBeforeCommit: hook,
			})
			done := make(chan error, 1)
			go func() { done <- publishBackfillPhaseForTest(ctx, ingestion, scopeID, genID) }()

			select {
			case <-reached:
			case err := <-done:
				t.Fatalf("phase publish finished before commit hold: %v", err)
			case <-time.After(30 * time.Second):
				t.Fatal("phase publish never reached commit hold")
			}

			if err := waiterQ.Fail(ctx, intent, phaseCommittedTestCause{class: tc.class}); err != nil {
				t.Fatalf("park inside window: %v", err)
			}
			if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
				t.Fatalf("wait rows inside window = %d, want 1 (parked)", got.waitRows)
			}

			release()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("phase publish: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("phase publish did not finish after release")
			}
			requirePhaseWaiterWoken(t, ctx, base, waiterID)
		})

		t.Run(tc.name+"/park_first", func(t *testing.T) {
			base, _ := openWaitingDB(t, ctx)
			clock := time.Now().UTC().Truncate(time.Second)
			scopeID, genID, waiterID := "phase-pf-"+tc.name, "phase-pf-g1", "phase-pf-waiter"
			seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
			addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, tc.domain, clock)

			waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, tc.domain)
			if err := waiterQ.Fail(ctx, intent, phaseCommittedTestCause{class: tc.class}); err != nil {
				t.Fatalf("park first: %v", err)
			}
			if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
				t.Fatalf("wait rows after park = %d, want 1", got.waitRows)
			}
			if err := publishBackfillPhaseForTest(ctx, NewIngestionStore(SQLDB{DB: base}), scopeID, genID); err != nil {
				t.Fatalf("phase publish: %v", err)
			}
			requirePhaseWaiterWoken(t, ctx, base, waiterID)
		})

		t.Run(tc.name+"/provider_first", func(t *testing.T) {
			base, _ := openWaitingDB(t, ctx)
			clock := time.Now().UTC().Truncate(time.Second)
			scopeID, genID, waiterID := "phase-prf-"+tc.name, "phase-prf-g1", "phase-prf-waiter"
			seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
			addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, tc.domain, clock)

			waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, tc.domain)
			if err := publishBackfillPhaseForTest(ctx, NewIngestionStore(SQLDB{DB: base}), scopeID, genID); err != nil {
				t.Fatalf("phase publish: %v", err)
			}
			if err := waiterQ.Fail(ctx, intent, phaseCommittedTestCause{class: tc.class}); err != nil {
				t.Fatalf("park after phase publish: %v", err)
			}
			requirePhaseWaiterWoken(t, ctx, base, waiterID)
		})
	}
}

// TestWaitingPhasePublishParkContentionLive runs concurrent coarse and exact
// phase_committed parks alongside a held deferred-backfill phase publish,
// reducer claims, and the waiting audit, requiring zero 40P01 deadlocks and
// zero stranded waiters (#11250).
func TestWaitingPhasePublishParkContentionLive(t *testing.T) {
	ctx := context.Background()
	for _, auditThroughout := range []bool{false, true} {
		name := "seeded"
		if auditThroughout {
			name = "audit_throughout"
		}
		t.Run(name, func(t *testing.T) {
			runPhasePublishContentionRound(t, ctx, "phase-contend-"+name, auditThroughout)
		})
	}
}

func runPhasePublishContentionRound(t *testing.T, ctx context.Context, prefix string, auditThroughout bool) {
	base, targetDSN := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	scopeID, genID := prefix+"-scope", prefix+"-g1"
	seedOwnGateScope(t, ctx, base, scopeID, genID, clock)

	const totalWaiters = 6
	type waiterSpec struct {
		intent reducercontract.Intent
		domain reducercontract.Domain
		class  string
	}
	specs := make([]waiterSpec, 0, totalWaiters)
	for i := range totalWaiters {
		id := fmt.Sprintf("%s-waiter-%d", prefix, i)
		domain := reducer.DomainDeployableUnitCorrelation
		class := dependency.DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass
		if i%2 == 1 {
			domain = reducer.DomainDeploymentMapping
			class = crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass
		}
		addOwnGateItem(t, ctx, base, id, scopeID, genID, domain, clock)
		seedQ := newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock, domain)
		intent, ok, err := seedQ.Claim(ctx)
		if err != nil || !ok || intent.IntentID != id {
			t.Fatalf("claim waiter %s: got %q ok=%v err=%v", id, intent.IntentID, ok, err)
		}
		specs = append(specs, waiterSpec{intent: intent, domain: domain, class: class})
	}

	deadlocksBefore := databaseDeadlocks(t, ctx, base)
	errs := &contentionErrors{}

	parkQueues := make(map[string]reducerqueue.ReducerQueue, len(specs))
	for _, spec := range specs {
		parkQueues[spec.intent.IntentID] = newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock, spec.domain)
	}
	claimQ := newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock,
		reducer.DomainDeployableUnitCorrelation, reducer.DomainDeploymentMapping)
	auditDB := SQLDB{DB: pingedFairnessDB(t, ctx, targetDSN)}
	providerDB := pingedFairnessDB(t, ctx, targetDSN)

	park := func(wg *sync.WaitGroup, spec waiterSpec) {
		queue := parkQueues[spec.intent.IntentID]
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs.add("park "+spec.intent.IntentID, queue.Fail(ctx, spec.intent, phaseCommittedTestCause{class: spec.class}))
		}()
	}

	hook, reached, release := newCommitHold(t)
	pubDone := make(chan error, 1)
	go func() {
		ingestion := NewIngestionStore(holdBeforeCommitDB{
			SQLDB:          SQLDB{DB: providerDB},
			onBeforeCommit: hook,
		})
		pubDone <- publishBackfillPhaseForTest(ctx, ingestion, scopeID, genID)
	}()
	select {
	case <-reached:
	case err := <-pubDone:
		t.Fatalf("phase publish finished before commit hold: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("phase publish never reached commit hold")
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

	split := totalWaiters
	if auditThroughout {
		split = totalWaiters / 2
	}
	var inWindow sync.WaitGroup
	for _, spec := range specs[:split] {
		park(&inWindow, spec)
	}
	inWindow.Wait()
	if !auditThroughout {
		close(stopAudit)
		audit.Wait()
	}

	var acrossCommit sync.WaitGroup
	for _, spec := range specs[split:] {
		park(&acrossCommit, spec)
	}
	release()
	select {
	case err := <-pubDone:
		if err != nil {
			t.Fatalf("phase publish: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("phase publish never committed after release")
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
		got := readWaitingRow(t, ctx, base, spec.intent.IntentID)
		if got.waitRows != 0 {
			t.Errorf("waiter %s still parked after phase publish committed (status %q, visible_at %v): lost wake (#11250)",
				spec.intent.IntentID, got.status, got.visibleAt.Time)
		}
		if got.attempts != 1 {
			t.Errorf("waiter %s attempt_count = %d, want 1", spec.intent.IntentID, got.attempts)
		}
	}
	reopened, _, _, err := reducerqueue.AuditWaitingItems(ctx, SQLDB{DB: base}, nil, time.Now().UTC(), reducerqueue.DefaultWaitingAuditInterval, 100)
	if err != nil {
		t.Fatalf("final audit: %v", err)
	}
	if reopened != 0 {
		t.Errorf("final audit reopened %d waits, want 0", reopened)
	}
	requireNoNewDeadlocks(t, ctx, base, deadlocksBefore)
	t.Logf("round %s: %d reducer claims of woken phase waiters", prefix, claims.Load())
}
