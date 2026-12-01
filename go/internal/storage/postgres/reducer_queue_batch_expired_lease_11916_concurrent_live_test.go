// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11916 disposable PostgreSQL 18 concurrency proofs (unit-scale and >=10,500-row 5-condition at-scale contention) that concurrent ClaimBatch claimers, SupersedeStaleReducerGenerations sweepers, and live-lease Heartbeat renewals across re-pended generations, hot shared conflict keys, expired unready/ready holds, and active live leases preserve lock ordering (fact_work_items -> fact_work_item_leases), zero 23505 conflicts, zero 40P01 deadlocks, lease exclusivity, and zero orphaned fact_work_item_leases rows; isolated schemas; under 10 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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

// TestBatchClaimAndSweepAtScaleContention11916Live proves all 5 contention
// conditions simultaneously against live PostgreSQL 18: re-pended generations,
// >= 10,000 contended backlog rows across domains and hot shared conflict keys,
// 6 concurrent ClaimBatch workers, 3 concurrent SupersedeStaleReducerGenerations
// sweepers, and a concurrent Heartbeat renewal worker on live leases.
func TestBatchClaimAndSweepAtScaleContention11916Live(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11916 at-scale contention proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

	runAt := time.Now().UTC().Truncate(time.Second)
	now := runAt.Add(-30 * time.Minute)
	expiredAt := runAt.Add(-10 * time.Minute)
	liveUntil := runAt.Add(time.Hour)
	attemptAt := now.UTC().Truncate(time.Microsecond)

	fx := seedAtScaleContention11916Fixture(t, ctx, db, now, expiredAt, liveUntil, attemptAt)
	if fx.totalSeededRows < 10000 {
		t.Fatalf("seeded %d fact_work_items rows, want >= 10000", fx.totalSeededRows)
	}

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("11916-scale-contention"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}

	const (
		claimers   = 6
		sweepers   = 3
		claimLimit = 16
		sweepLimit = 200
		budget     = 30 * time.Second
	)
	var (
		mu        sync.Mutex
		claimed   = make(map[string]int, fx.wantClaimed)
		swept     atomic.Int64
		hbCount   atomic.Int64
		sweepDone atomic.Bool
		start     = make(chan struct{})
		stopHB    = make(chan struct{})
		sweepWG   sync.WaitGroup
		claimWG   sync.WaitGroup
		hbWG      sync.WaitGroup
	)

	// Heartbeat goroutine renewing all 20 live leases (10 stale-gen + 10 active-gen).
	hbWG.Add(1)
	go func() {
		defer hbWG.Done()
		hbDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		q := ReducerQueue{
			database:      SQLDB{DB: hbDB},
			LeaseOwner:    "scale-hb-owner",
			LeaseDuration: time.Hour,
			Now:           func() time.Time { return time.Now().UTC() },
		}
		<-start
		for {
			for _, intent := range fx.liveIntents {
				if err := q.Heartbeat(ctx, intent); err != nil {
					t.Errorf("live lease Heartbeat(%s): %v", intent.IntentID, err)
					return
				}
				hbCount.Add(1)
			}
			select {
			case <-stopHB:
				return
			case <-time.After(15 * time.Millisecond):
			}
		}
	}()

	for i := 0; i < sweepers; i++ {
		sweepWG.Add(1)
		go func(i int) {
			defer sweepWG.Done()
			sdb := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			q := staleGateQueue(sdb, fmt.Sprintf("scale-sweeper-%d", i), runAt)
			<-start
			empty := 0
			for empty < 2 {
				n, err := q.SupersedeStaleReducerGenerations(ctx, sweepLimit)
				if err != nil {
					t.Errorf("sweeper %d: %v", i, err)
					return
				}
				if n > 0 {
					swept.Add(int64(n))
					empty = 0
				} else {
					empty++
					time.Sleep(5 * time.Millisecond)
				}
			}
		}(i)
	}

	for i := 0; i < claimers; i++ {
		claimWG.Add(1)
		go func(i int) {
			defer claimWG.Done()
			cdb := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			q := ReducerQueue{
				database:      SQLDB{DB: cdb},
				LeaseOwner:    fmt.Sprintf("scale-claimer-%d", i),
				LeaseDuration: time.Hour,
				Instruments:   instruments,
				Now:           func() time.Time { return runAt },
			}
			<-start
			empty := 0
			for {
				intents, err := q.ClaimBatch(ctx, claimLimit)
				if err != nil {
					t.Errorf("claimer %d: %v", i, err)
					return
				}
				if len(intents) > 0 {
					mu.Lock()
					for _, in := range intents {
						claimed[in.IntentID]++
					}
					mu.Unlock()
					empty = 0
					continue
				}
				if !sweepDone.Load() {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				empty++
				if empty >= 3 {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}(i)
	}

	started := time.Now()
	close(start)
	sweepWG.Wait()
	sweepDone.Store(true)
	claimWG.Wait()
	close(stopHB)
	hbWG.Wait()
	elapsed := time.Since(started)

	main23505 := liveLeaseConflictCounterSum(t, ctx, reader, "batch", "main")
	mirror23505 := liveLeaseConflictCounterSum(t, ctx, reader, "batch", "mirror")
	t.Logf("at-scale contention 11916: rows=%d claimers=%d sweepers=%d swept=%d claimed=%d heartbeats=%d main_23505=%d mirror_23505=%d elapsed=%s (%.1f ms) claim_rate=%.1f items/s sweep_rate=%.1f rows/s",
		fx.totalSeededRows, claimers, sweepers, swept.Load(), len(claimed), hbCount.Load(),
		main23505, mirror23505, elapsed, float64(elapsed.Microseconds())/1000.0,
		float64(len(claimed))/elapsed.Seconds(), float64(swept.Load())/elapsed.Seconds())

	if elapsed > budget {
		t.Fatalf("at-scale contention exceeded wall-clock budget %s: elapsed=%s", budget, elapsed)
	}
	if main23505 != 0 || mirror23505 != 0 {
		t.Fatalf("23505 live-lease conflicts main=%d mirror=%d, want 0/0", main23505, mirror23505)
	}
	if int(swept.Load()) != fx.wantSwept {
		t.Fatalf("swept=%d, want %d", swept.Load(), fx.wantSwept)
	}
	if len(claimed) != fx.wantClaimed {
		t.Fatalf("claimed=%d distinct items, want %d", len(claimed), fx.wantClaimed)
	}
	for id, n := range claimed {
		if n != 1 {
			t.Fatalf("item %q claimed %d times, want 1", id, n)
		}
	}
	if hbCount.Load() < int64(len(fx.liveIntents)) {
		t.Fatalf("heartbeats=%d, want >= %d", hbCount.Load(), len(fx.liveIntents))
	}
	for _, intent := range fx.liveIntents {
		if claimed[intent.IntentID] != 0 || staleGateRowStatus(t, ctx, db, intent.IntentID) != "running" {
			t.Fatalf("live lease %q was stolen or mutated", intent.IntentID)
		}
		if n := countLeaseMirrorRows11916(t, ctx, db, intent.IntentID); n != 1 {
			t.Fatalf("live lease %q mirror count = %d, want 1", intent.IntentID, n)
		}
	}
	var orphanLeases, dupKeys int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_item_leases AS l
LEFT JOIN fact_work_items AS w ON w.work_item_id = l.work_item_id
WHERE w.work_item_id IS NULL OR w.status NOT IN ('claimed', 'running')`).Scan(&orphanLeases); err != nil {
		t.Fatalf("count orphan leases: %v", err)
	}
	if orphanLeases != 0 {
		t.Fatalf("found %d orphaned fact_work_item_leases rows", orphanLeases)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM (
    SELECT conflict_domain, COALESCE(conflict_key, scope_id)
    FROM fact_work_items
    WHERE stage = 'reducer' AND status IN ('claimed', 'running')
    GROUP BY conflict_domain, COALESCE(conflict_key, scope_id)
    HAVING count(*) > 1
) dup`).Scan(&dupKeys); err != nil {
		t.Fatalf("count duplicate leases: %v", err)
	}
	if dupKeys != 0 {
		t.Fatalf("found %d conflict keys holding duplicate claimed/running rows", dupKeys)
	}
}
