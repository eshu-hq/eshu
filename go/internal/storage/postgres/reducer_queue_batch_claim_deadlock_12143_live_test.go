// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestClaimBatchConcurrentCrossLaneSharedKeysHasNoDeadlockLive proves issue
// #12143 against live PostgreSQL 18: concurrent multi-row ClaimBatch workers
// on distinct lanes whose rows share (conflict_domain, ckey) keys in opposite
// priority order must never trigger SQLSTATE 40P01 (deadlock_detected) on
// fact_work_items_reducer_live_lease_uniq or fact_work_item_leases.
//
// Invariant checks per burst and across full drain:
//   - 0 SQLSTATE 40P01 errors returned AND 0 server-side deadlocks in
//     pg_stat_database (proving Layer 1 eliminates the deadlock rather than
//     Layer 2 retries masking it).
//   - 0 duplicate claims (no work_item_id claimed twice, no two simultaneous
//     live leases on the same (conflict_domain, ckey)).
//   - 0 lost claims (100% of seeded items drain and acknowledge after the burst).
func TestClaimBatchConcurrentCrossLaneSharedKeysHasNoDeadlockLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12143 ClaimBatch deadlock proof")
	}

	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

	const (
		rounds          = 20
		sharedKeys      = 12
		disjointPerLane = 4
		batchLimit      = 16
	)

	laneADomains := []reducercontract.Domain{
		reducer.DomainDeploymentMapping,
		reducer.DomainWorkloadIdentity,
	}
	laneBDomains := []reducercontract.Domain{
		reducer.DomainPlatformInfraMaterialization,
		reducer.DomainCloudAssetResolution,
	}

	// Open four dedicated Postgres connections (two per lane) so ClaimBatch
	// statements truly interleave inside PostgreSQL instead of serializing on
	// one pooled connection.
	claimers := make([]ReducerQueue, 4)
	baseNow := time.Now().UTC().Truncate(time.Second)
	var claimClock atomic.Int64
	claimClock.Store(baseNow.Add(time.Minute).UnixNano())
	clockFn := func() time.Time { return time.Unix(0, claimClock.Load()).UTC() }

	for i := range claimers {
		cdb := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		domains := laneADomains
		laneLabel := "correlation"
		if i >= 2 {
			domains = laneBDomains
			laneLabel = "cloud-infra"
		}
		claimers[i] = ReducerQueue{
			database:      SQLDB{DB: cdb},
			LeaseOwner:    fmt.Sprintf("lane-%s-w%d", laneLabel, i),
			LeaseDuration: 5 * time.Minute,
			Now:           clockFn,
			ClaimDomains:  domains,
		}
	}

	beforeDeadlocks := serverDeadlockCount(t, db)
	var (
		totalBurstClaims int64
		totalDrained     int64
		deadlockErrCount int64
		otherErrCount    int64
	)

	for round := 0; round < rounds; round++ {
		roundBase := baseNow.Add(-time.Duration(rounds-round) * time.Minute)
		claimClock.Store(time.Now().UTC().Add(time.Second).UnixNano())

		seededIDs := make(map[string]string, sharedKeys*2+disjointPerLane*2) // work_item_id -> conflict tuple
		for k := 0; k < sharedKeys; k++ {
			scopeID := fmt.Sprintf("scope-12143-r%02d-k%02d", round, k)
			genID := fmt.Sprintf("gen-12143-r%02d-k%02d", round, k)
			seedGateScope(t, ctx, db, scopeID, genID, roundBase)

			// Lane A (deployment_mapping) sorts ASCENDING by k.
			cdA, ckA := reducerConflictDomainKey(runtime.ReducerIntent{
				ScopeID: scopeID,
				Domain:  reducer.DomainDeploymentMapping,
			})
			idA := fmt.Sprintf("item-12143-r%02d-a-%02d", round, k)
			insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
				workItemID:     idA,
				scopeID:        scopeID,
				generationID:   genID,
				domain:         string(reducer.DomainDeploymentMapping),
				conflictDomain: cdA,
				conflictKey:    ckA,
				sourceSystem:   "git",
				updatedAt:      roundBase.Add(time.Duration(k) * 10 * time.Millisecond),
			})
			seededIDs[idA] = cdA + "|" + ckA

			// Lane B (platform_infra_materialization) shares the EXACT same
			// (conflict_domain, conflict_key) but sorts DESCENDING by k.
			cdB, ckB := reducerConflictDomainKey(runtime.ReducerIntent{
				ScopeID: scopeID,
				Domain:  reducer.DomainPlatformInfraMaterialization,
			})
			if cdA != cdB || ckA != ckB {
				t.Fatalf("expected shared conflict key for %s/%s, got (%s,%s) vs (%s,%s)",
					reducer.DomainDeploymentMapping, reducer.DomainPlatformInfraMaterialization, cdA, ckA, cdB, ckB)
			}
			idB := fmt.Sprintf("item-12143-r%02d-b-%02d", round, k)
			insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
				workItemID:     idB,
				scopeID:        scopeID,
				generationID:   genID,
				domain:         string(reducer.DomainPlatformInfraMaterialization),
				conflictDomain: cdB,
				conflictKey:    ckB,
				sourceSystem:   "aws",
				updatedAt:      roundBase.Add(time.Duration(sharedKeys-1-k) * 10 * time.Millisecond),
			})
			seededIDs[idB] = cdB + "|" + ckB
		}

		// Add disjoint-key rows on each lane so concurrent non-conflicting work
		// also claims in the same bursts.
		for d := 0; d < disjointPerLane; d++ {
			scopeID := fmt.Sprintf("scope-12143-r%02d-d%02d", round, d)
			genID := fmt.Sprintf("gen-12143-r%02d-d%02d", round, d)
			seedGateScope(t, ctx, db, scopeID, genID, roundBase)

			cdA, ckA := reducerConflictDomainKey(runtime.ReducerIntent{
				ScopeID: scopeID,
				Domain:  reducer.DomainWorkloadIdentity,
			})
			idA := fmt.Sprintf("item-12143-r%02d-da-%02d", round, d)
			insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
				workItemID:     idA,
				scopeID:        scopeID,
				generationID:   genID,
				domain:         string(reducer.DomainWorkloadIdentity),
				conflictDomain: cdA,
				conflictKey:    ckA,
				sourceSystem:   "git",
				updatedAt:      roundBase.Add(time.Duration(sharedKeys+d) * 10 * time.Millisecond),
			})
			seededIDs[idA] = cdA + "|" + ckA

			cdB, ckB := reducerConflictDomainKey(runtime.ReducerIntent{
				ScopeID: scopeID,
				Domain:  reducer.DomainCloudAssetResolution,
			})
			idB := fmt.Sprintf("item-12143-r%02d-db-%02d", round, d)
			insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
				workItemID:     idB,
				scopeID:        scopeID,
				generationID:   genID,
				domain:         string(reducer.DomainCloudAssetResolution),
				conflictDomain: cdB,
				conflictKey:    ckB,
				sourceSystem:   "aws",
				updatedAt:      roundBase.Add(time.Duration(sharedKeys+d) * 10 * time.Millisecond),
			})
			seededIDs[idB] = cdB + "|" + ckB
		}

		type burstResult struct {
			owner   string
			claimer int
			intents []reducercontract.Intent
			err     error
		}
		results := make([]burstResult, len(claimers))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range claimers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				intents, err := claimers[idx].ClaimBatch(ctx, batchLimit)
				results[idx] = burstResult{
					owner:   claimers[idx].LeaseOwner,
					claimer: idx,
					intents: intents,
					err:     err,
				}
			}(i)
		}
		close(start)
		wg.Wait()

		seenItem := make(map[string]string)
		seenKey := make(map[string]string)
		drainedInRound := make(map[string]struct{}, len(seededIDs))
		for _, res := range results {
			if res.err != nil {
				var pgErr *pgconn.PgError
				if errors.As(res.err, &pgErr) && pgErr.Code == "40P01" {
					atomic.AddInt64(&deadlockErrCount, 1)
				} else {
					atomic.AddInt64(&otherErrCount, 1)
				}
				t.Fatalf("round %d claimer %s ClaimBatch() error = %v", round, res.owner, res.err)
			}
			for _, intent := range res.intents {
				atomic.AddInt64(&totalBurstClaims, 1)
				if prev, dup := seenItem[intent.IntentID]; dup {
					t.Fatalf("round %d duplicate work_item_id %q claimed by %s and %s", round, intent.IntentID, prev, res.owner)
				}
				seenItem[intent.IntentID] = res.owner

				key := seededIDs[intent.IntentID]
				if prev, dup := seenKey[key]; dup {
					t.Fatalf("round %d overlapping live leases on conflict key %q: %s and %s", round, key, prev, res.owner)
				}
				seenKey[key] = res.owner + ":" + intent.IntentID
			}
			if len(res.intents) > 0 {
				if err := claimers[res.claimer].AckBatch(ctx, res.intents, make([]reducercontract.Result, len(res.intents))); err != nil {
					t.Fatalf("round %d claimer %s AckBatch() error = %v", round, res.owner, err)
				}
				for _, intent := range res.intents {
					drainedInRound[intent.IntentID] = struct{}{}
				}
			}
		}

		// Drain any remaining items in this round to prove 0 lost claims.
		for pass := 0; len(drainedInRound) < len(seededIDs) && pass < 20; pass++ {
			progress := false
			for _, idx := range []int{0, 2} {
				intents, err := claimers[idx].ClaimBatch(ctx, batchLimit)
				if err != nil {
					t.Fatalf("round %d drain pass %d claimer %d ClaimBatch() error = %v", round, pass, idx, err)
				}
				if len(intents) == 0 {
					continue
				}
				progress = true
				if err := claimers[idx].AckBatch(ctx, intents, make([]reducercontract.Result, len(intents))); err != nil {
					t.Fatalf("round %d drain pass %d claimer %d AckBatch() error = %v", round, pass, idx, err)
				}
				for _, intent := range intents {
					drainedInRound[intent.IntentID] = struct{}{}
				}
			}
			if !progress {
				break
			}
		}
		if len(drainedInRound) != len(seededIDs) {
			t.Fatalf("round %d drained %d/%d seeded items (lost claims)", round, len(drainedInRound), len(seededIDs))
		}
		atomic.AddInt64(&totalDrained, int64(len(drainedInRound)))
	}

	// Verify pg_stat_database.deadlocks == 0 after letting stats flush.
	time.Sleep(1500 * time.Millisecond)
	serverDeadlocks := serverDeadlockCount(t, db) - beforeDeadlocks
	t.Logf("rounds=%d burst_claims=%d total_drained=%d server_deadlocks=%d deadlock_errors=%d other_errors=%d",
		rounds, totalBurstClaims, totalDrained, serverDeadlocks, deadlockErrCount, otherErrCount)
	if serverDeadlocks != 0 {
		t.Fatalf("PostgreSQL recorded %d deadlocks in pg_stat_database during concurrent ClaimBatch bursts (want 0)", serverDeadlocks)
	}
	if totalBurstClaims == 0 {
		t.Fatal("concurrent ClaimBatch bursts claimed 0 items; proof is vacuous")
	}

	// Confirm zero stray live leases remain in fact_work_items and zero mirror
	// rows were written to fact_work_item_leases (#12918 PR 2).
	var remainingMainLeases, remainingMirrorLeases int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE stage = 'reducer' AND status IN ('claimed', 'running')`).Scan(&remainingMainLeases); err != nil {
		t.Fatalf("count remaining main leases: %v", err)
	}
	if remainingMainLeases != 0 {
		t.Fatalf("remaining reducer main leases after full drain = %d, want 0", remainingMainLeases)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_item_leases WHERE stage = 'reducer'`).Scan(&remainingMirrorLeases); err != nil {
		t.Fatalf("count remaining mirror leases: %v", err)
	}
	if remainingMirrorLeases != 0 {
		t.Fatalf("remaining reducer mirror leases after full drain = %d, want 0", remainingMirrorLeases)
	}
}

// TestClaimBatchLockedFencedExplainLive captures EXPLAIN (ANALYZE, BUFFERS) on
// the shipped claimReducerWorkBatchQuery against live PostgreSQL 18 to prove
// locked_fenced introduces zero scan regressions, never references
// fact_work_item_leases (#12918 PR 2), and runs pg_try_advisory_xact_lock
// strictly over the bounded locked set (<= $5 rows) rather than the full
// candidate backlog.
func TestClaimBatchLockedFencedExplainLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12143 ClaimBatch EXPLAIN proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Now().UTC().Add(-time.Hour)
	claimAt := time.Now().UTC()
	seedGateScope(t, ctx, db, "scope-12143-explain", "gen-12143-explain", now)

	// Seed 5,000 historical succeeded rows plus 200 pending rows so the planner
	// sees a realistic table shape and proves locked_fenced stays batch-bounded.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
)
SELECT format('exp12143-hist-%05s', i), 'scope-12143-explain', 'gen-12143-explain',
       'reducer', 'deployment_mapping', 'platform_graph', format('exp12143-hk-%05s', i),
       'succeeded', 1,
       jsonb_build_object('entity_key', format('hek-%05s', i), 'source_system', 'git'),
       $1::timestamptz - (i * interval '1 second'),
       $1::timestamptz - (i * interval '1 second')
FROM generate_series(0, 4999) AS i`, now.Add(-time.Hour))

	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
)
SELECT format('exp12143-pend-%04s', i), 'scope-12143-explain', 'gen-12143-explain',
       'reducer', 'deployment_mapping', 'platform_graph', format('exp12143-pk-%04s', i),
       'pending', 0,
       jsonb_build_object('entity_key', format('pek-%04s', i), 'source_system', 'git'),
       $1::timestamptz + (i * interval '1 millisecond'),
       $1::timestamptz + (i * interval '1 millisecond')
FROM generate_series(0, 199) AS i`, now)

	// Populate fact_work_item_leases with 1,000 unrelated rows so the planner
	// exercises the index probe on fact_work_item_leases_live_lease_uniq rather
	// than an empty-table Seq Scan.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_item_leases (
    work_item_id, stage, scope_id, conflict_domain, conflict_key,
    lease_owner, claim_until, last_attempt_at
)
SELECT work_item_id, 'reducer', scope_id, conflict_domain, work_item_id,
       'exp12143-bulk-owner', $1, $1
FROM fact_work_items
WHERE work_item_id LIKE 'exp12143-hist-%'
LIMIT 1000`, now.Add(-time.Hour))

	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_item_leases`)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(
		ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+claimReducerWorkBatchQuery,
		claimAt,
		[]string{string(reducer.DomainDeploymentMapping), string(reducer.DomainWorkloadIdentity)},
		"explain-12143",
		claimAt.Add(time.Minute),
		8,
	)
	if err != nil {
		t.Fatalf("EXPLAIN ClaimBatch: %v", err)
	}
	var planLines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatalf("scan explain line: %v", err)
		}
		planLines = append(planLines, line)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("iterate explain lines: %v", err)
	}
	_ = rows.Close()

	fullPlan := strings.Join(planLines, "\n")
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) claimReducerWorkBatchQuery:\n%s", fullPlan)

	if strings.Contains(fullPlan, "fact_work_item_leases") {
		t.Fatal("batch claim plan still references fact_work_item_leases (#12918 PR 2)")
	}
	if !strings.Contains(fullPlan, "CTE locked_fenced") {
		t.Fatal("batch claim plan missing materialized CTE locked_fenced")
	}
	if !strings.Contains(fullPlan, "pg_try_advisory_xact_lock") {
		t.Fatal("batch claim plan missing pg_try_advisory_xact_lock filter")
	}
	fencedSection := strings.Join(planCTESection(t, planLines, "locked_fenced"), "\n")
	if !strings.Contains(fencedSection, "actual time=") || !strings.Contains(fencedSection, "rows=8") {
		t.Fatalf("expected locked_fenced to stay batch-bounded at rows=8:\n%s", fencedSection)
	}
}
