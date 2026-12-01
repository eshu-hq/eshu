// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11916 disposable PostgreSQL 18 concurrency proof that 6 concurrent ClaimBatch claimers and 2 concurrent SupersedeStaleReducerGenerations sweepers across expired unready holders, ready reclaimable holds, active siblings, and live stale leases preserve lock ordering (fact_work_items -> fact_work_item_leases), lease exclusivity, and zero orphaned fact_work_item_leases rows; isolated schemas; under 1 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestBatchClaimAndSweepConcurrentExpiredHolders11916Live proves lock-order
// and lease safety under concurrent ClaimBatch workers and concurrent
// SupersedeStaleReducerGenerations sweepers across shared and disjoint keys.
func TestBatchClaimAndSweepConcurrentExpiredHolders11916Live(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11916 concurrent proof")
	}

	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	runAt := now.Add(30 * time.Minute)
	expiredAt := now.Add(10 * time.Minute)
	liveUntil := runAt.Add(time.Hour)

	const (
		stalePairs     = 6
		reclaimReady   = 4
		unrelatedReady = 8
	)

	// Stale expired unready holders blocking active-generation siblings.
	for i := 0; i < stalePairs; i++ {
		sc := fmt.Sprintf("scope-11916-c-stale-%02d", i)
		seedStaleGateScope(t, ctx, db, sc, now)
		seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("c-stale-exp-%02d", i),
			scopeID:        sc,
			generationID:   "gen-old-" + sc,
			domain:         string(reducer.DomainAWSCloudImageMaterialization),
			conflictDomain: reducerConflictDomainScope,
			conflictKey:    sc,
			sourceSystem:   "aws",
			updatedAt:      now.Add(-2 * time.Hour),
		}, "claimed", "dead-stale", expiredAt, now.Add(-time.Hour))
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("c-stale-sib-%02d", i),
			scopeID:        sc,
			generationID:   "gen-active-" + sc,
			domain:         string(reducer.DomainWorkloadMaterialization),
			conflictDomain: reducerConflictDomainScope,
			conflictKey:    sc,
			sourceSystem:   "aws",
			updatedAt:      now.Add(time.Duration(i) * time.Second),
		})
	}

	// Active scope with ready expired holds awaiting reclaim + unrelated pending rows.
	scopeAct := "scope-11916-c-act"
	seedGateScope(t, ctx, db, scopeAct, "gen-11916-c-act", now)
	for i := 0; i < reclaimReady; i++ {
		key := fmt.Sprintf("reclaim-key-%02d", i)
		seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("c-reclaim-%02d", i),
			scopeID:        scopeAct,
			generationID:   "gen-11916-c-act",
			domain:         string(reducer.DomainWorkloadMaterialization),
			conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey:    key,
			sourceSystem:   "git",
			updatedAt:      now.Add(-time.Minute),
		}, "claimed", "dead-reclaim", expiredAt, now.Add(-10*time.Minute))
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("c-reclaim-sib-%02d", i),
			scopeID:        scopeAct,
			generationID:   "gen-11916-c-act",
			domain:         string(reducer.DomainDeploymentMapping),
			conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey:    key,
			sourceSystem:   "git",
			updatedAt:      now.Add(-2 * time.Minute),
		})
	}
	for i := 0; i < unrelatedReady; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("c-free-%02d", i),
			scopeID:        scopeAct,
			generationID:   "gen-11916-c-act",
			domain:         string(reducer.DomainWorkloadMaterialization),
			conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey:    fmt.Sprintf("free-key-%02d", i),
			sourceSystem:   "git",
			updatedAt:      now.Add(time.Duration(i) * time.Second),
		})
	}

	// Live stale holder that must never be stolen or superseded.
	scopeLive := "scope-11916-c-live"
	seedStaleGateScope(t, ctx, db, scopeLive, now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "c-live-guard",
		scopeID:        scopeLive,
		generationID:   "gen-old-" + scopeLive,
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeLive,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-time.Hour),
	}, "running", "live-guard-owner", liveUntil, now)

	const (
		claimers = 6
		sweepers = 2
	)
	var (
		mu      sync.Mutex
		claimed = map[string]int{}
		swept   int
		start   = make(chan struct{})
		wg      sync.WaitGroup
	)
	for i := 0; i < claimers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cdb := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			q := staleGateQueue(cdb, fmt.Sprintf("c-claimer-%d", i), runAt)
			<-start
			for r := 0; r < 15; r++ {
				intents, err := q.ClaimBatch(ctx, 4)
				if err != nil {
					t.Errorf("claimer %d round %d: %v", i, r, err)
					return
				}
				mu.Lock()
				for _, in := range intents {
					claimed[in.IntentID]++
				}
				mu.Unlock()
			}
		}(i)
	}
	for i := 0; i < sweepers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sdb := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			q := staleGateQueue(sdb, fmt.Sprintf("c-sweeper-%d", i), runAt)
			<-start
			for r := 0; r < 10; r++ {
				n, err := q.SupersedeStaleReducerGenerations(ctx, 4)
				if err != nil {
					t.Errorf("sweeper %d round %d: %v", i, r, err)
					return
				}
				mu.Lock()
				swept += n
				mu.Unlock()
			}
		}(i)
	}
	close(start)
	wg.Wait()

	// Drain any remaining siblings unblocked on the last concurrent sweep pass.
	drainQ := staleGateQueue(db, "c-drain", runAt)
	for r := 0; r < 5; r++ {
		intents, err := drainQ.ClaimBatch(ctx, 16)
		if err != nil {
			t.Fatalf("drain ClaimBatch: %v", err)
		}
		if len(intents) == 0 {
			break
		}
		for _, in := range intents {
			claimed[in.IntentID]++
		}
	}

	if swept != stalePairs {
		t.Fatalf("concurrent sweepers superseded %d rows, want %d", swept, stalePairs)
	}
	wantClaimed := stalePairs + reclaimReady + unrelatedReady
	if len(claimed) != wantClaimed {
		t.Fatalf("claimed %d distinct items (%v), want %d", len(claimed), claimed, wantClaimed)
	}
	for id, n := range claimed {
		if n != 1 {
			t.Fatalf("item %q claimed %d times, want 1", id, n)
		}
	}
	for i := 0; i < reclaimReady; i++ {
		sib := fmt.Sprintf("c-reclaim-sib-%02d", i)
		if claimed[sib] != 0 {
			t.Fatalf("reclaim sibling %q was claimed while holder reclaimed", sib)
		}
	}
	if claimed["c-live-guard"] != 0 || staleGateRowStatus(t, ctx, db, "c-live-guard") != "running" {
		t.Fatalf("live guard row was stolen or superseded")
	}
	var orphanLeases int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_item_leases AS l
LEFT JOIN fact_work_items AS w ON w.work_item_id = l.work_item_id
WHERE w.work_item_id IS NULL OR w.status NOT IN ('claimed', 'running')`).Scan(&orphanLeases); err != nil {
		t.Fatalf("count orphan lease rows: %v", err)
	}
	if orphanLeases != 0 {
		t.Fatalf("found %d orphaned fact_work_item_leases rows after concurrent claim+sweep", orphanLeases)
	}
}
