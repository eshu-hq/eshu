// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason claim:batch source-fairness proof (the projector claim orders by source fair rank so a quiet source is served while a noisy source is in flight, and a reducer ClaimBatch within one domain never lets an older noisy-source backlog starve a newer quiet source; hermetic query-shape guards pin the source-fairness ORDER BY fragments without a database), untagged and gated by the ESHU_REDUCER_FAIRNESS_PROOF_DSN env Skip; Postgres only; about 10s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestProjectorQueueClaimOrdersBySourceFairness(t *testing.T) {
	t.Parallel()

	query := ClaimProjectorWorkQuery
	for _, want := range []string{
		"live_projector_leases AS MATERIALIZED (",
		"projector_source_inflight AS MATERIALIZED (",
		"projector_pool_work AS MATERIALIZED (",
		"projector_marked_hold_floor AS MATERIALIZED (",
		"projector_full_hold_floor AS MATERIALIZED (",
		"oldest_ready_projector_work AS MATERIALIZED (",
		"LEFT JOIN projector_source_inflight AS source_inflight",
		"COALESCE(source_inflight.inflight_count, 0) AS projector_source_inflight_count",
		"FROM live_projector_leases AS live",
		"FROM live_projector_leases AS inflight",
		"projector_source_inflight_count",
		"projector_source_fair_rank",
		"candidate_scope.source_system",
		"ORDER BY",
		"projector_source_inflight_count ASC",
		"projector_source_fair_rank ASC",
		"updated_at ASC",
		"work_item_id ASC",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("projector claim query missing source-fairness fragment %q:\n%s", want, query)
		}
	}

	// #11941 Pivot #1/#1b: candidate_pool must join the hoisted materialized
	// projector_source_inflight tally and oldest_ready_projector_work instead of
	// running correlated per-row subplans over fact_work_items.
	poolStart := strings.Index(query, "candidate_pool AS MATERIALIZED (")
	poolEnd := strings.Index(query, "candidate AS (")
	if poolStart < 0 || poolEnd <= poolStart {
		t.Fatalf("failed to locate candidate_pool CTE in ClaimProjectorWorkQuery")
	}
	poolSQL := query[poolStart:poolEnd]
	if strings.Contains(poolSQL, "SELECT count(*)") {
		t.Fatalf("candidate_pool still contains a correlated SELECT count(*) subplan:\n%s", poolSQL)
	}
	if strings.Contains(poolSQL, "inflight_source") {
		t.Fatalf("candidate_pool still references correlated inflight_source:\n%s", poolSQL)
	}
	if strings.Contains(poolSQL, "SELECT same.work_item_id") {
		t.Fatalf("candidate_pool still contains a correlated oldest-ready subplan:\n%s", poolSQL)
	}
}

func TestProjectorQueueClaimDoesNotFillWorkersFromOneNoisySource(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the projector source fairness proof")
	}

	ctx := context.Background()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)

	now := time.Date(2026, time.June, 28, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		scopeID := fmt.Sprintf("git-scope-%02d", i)
		generationID := fmt.Sprintf("git-gen-%02d", i)
		seedProjectorSourceFairnessScope(t, ctx, db, scopeID, generationID, "git", now)
		insertProjectorSourceFairnessWork(t, ctx, db, scopeID, generationID, now.Add(time.Duration(i)*time.Second))
	}

	seedProjectorSourceFairnessScope(t, ctx, db, "aws-scope-00", "aws-gen-00", "aws", now)
	insertProjectorSourceFairnessWork(t, ctx, db, "aws-scope-00", "aws-gen-00", now.Add(time.Hour))

	queue := ProjectorQueue{
		database:      pgshared.SQLDB{DB: db},
		LeaseOwner:    "projector-source-fairness",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now.Add(2 * time.Hour) },
	}

	first, ok, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("first Claim() error = %v", err)
	}
	if !ok {
		t.Fatal("first Claim() ok = false, want true")
	}
	if got, want := first.Scope.SourceSystem, "git"; got != want {
		t.Fatalf("first claim source = %q, want oldest noisy source %q", got, want)
	}

	second, ok, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("second Claim() error = %v", err)
	}
	if !ok {
		t.Fatal("second Claim() ok = false, want true")
	}
	if got, want := second.Scope.SourceSystem, "aws"; got != want {
		t.Fatalf("second claim source = %q, want quiet source %q while noisy source is already in flight", got, want)
	}

	t.Run("hoisted_inflight_count_equivalence", func(t *testing.T) {
		proofDB, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		at := time.Date(2026, time.June, 28, 12, 0, 0, 0, time.UTC)
		seedHoistedProjectorInflightFixture(t, ctx, proofDB, at)

		_, poolSQL, ok := extractCandidatePoolQuery(ClaimProjectorWorkQuery)
		if !ok {
			t.Fatal("failed to extract candidate_pool query from ClaimProjectorWorkQuery")
		}
		gotRows := runCandidatePoolInRollback(t, ctx, proofDB, poolSQL, at, "")
		wantCounts := map[string]int64{
			ProjectorWorkItemID("tf-pending-0", "tf-pending-g0"):   0,
			ProjectorWorkItemID("tf-expired-0", "tf-expired-g0"):   0,
			ProjectorWorkItemID("aws-pending-0", "aws-pending-g0"): 1,
			ProjectorWorkItemID("git-pending-0", "git-pending-g0"): 3,
		}
		if len(gotRows) != len(wantCounts) {
			t.Fatalf("candidate_pool rows = %d (%+v), want %d", len(gotRows), gotRows, len(wantCounts))
		}
		for _, row := range gotRows {
			want, exists := wantCounts[row.workItemID]
			if !exists {
				t.Fatalf("unexpected candidate_pool row %+v", row)
			}
			if row.sourceInflightCount != want {
				t.Fatalf("work_item %s projector_source_inflight_count = %d, want %d",
					row.workItemID, row.sourceInflightCount, want)
			}
			if row.workItemID == ProjectorWorkItemID("tf-expired-0", "tf-expired-g0") && row.reclaimRank != 0 {
				t.Fatalf("expired lease row reclaim_rank = %d, want 0", row.reclaimRank)
			}
		}

		// Differential check against direct correlated COUNT(*) per source_system.
		for _, row := range gotRows {
			var refCount int64
			if err := proofDB.QueryRowContext(ctx, `
SELECT count(*)
FROM fact_work_items AS inflight_source
JOIN ingestion_scopes AS inflight_scope
  ON inflight_scope.scope_id = inflight_source.scope_id
JOIN ingestion_scopes AS target_scope
  ON target_scope.scope_id = $2
WHERE inflight_source.stage = 'projector'
  AND inflight_scope.source_system = target_scope.source_system
  AND inflight_source.work_item_id <> $3
  AND inflight_source.status IN ('claimed', 'running')
  AND inflight_source.claim_until > $1`,
				at, row.scopeID, row.workItemID).Scan(&refCount); err != nil {
				t.Fatalf("correlated reference count for %s: %v", row.workItemID, err)
			}
			if row.sourceInflightCount != refCount {
				t.Fatalf("work_item %s hoisted inflight_count=%d != correlated reference=%d",
					row.workItemID, row.sourceInflightCount, refCount)
			}
		}
	})

	t.Run("explain_uses_hoisted_ctes_no_correlated_subplan", func(t *testing.T) {
		proofDB, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		at := time.Date(2026, time.June, 28, 12, 0, 0, 0, time.UTC)
		seedHoistedProjectorInflightFixture(t, ctx, proofDB, at)

		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan, _ := explainPreparedClaimPlan(t, ctx, proofDB, mode, "fairness_plan_"+mode, ClaimProjectorWorkQuery, at, "")
			var sawLiveCTE, sawSourceCTE, sawPoolWorkCTE, sawMarkedFloorCTE, sawFullFloorCTE, sawOldestCTE bool
			var sawSourceCTEScan, sawLiveCTEScan, sawOldestCTEScan bool
			var poolSubPlans int
			walkSourceFilterPlan(plan, func(n sourceFilterPlanNode) {
				switch n.SubplanName {
				case "CTE live_projector_leases":
					sawLiveCTE = true
				case "CTE projector_source_inflight":
					sawSourceCTE = true
				case "CTE projector_pool_work":
					sawPoolWorkCTE = true
				case "CTE projector_marked_hold_floor":
					sawMarkedFloorCTE = true
				case "CTE projector_full_hold_floor":
					sawFullFloorCTE = true
				case "CTE oldest_ready_projector_work":
					sawOldestCTE = true
					walkSourceFilterPlan(n, func(sub sourceFilterPlanNode) {
						if strings.HasPrefix(sub.SubplanName, "SubPlan ") {
							poolSubPlans++
						}
					})
				case "CTE candidate_pool":
					walkSourceFilterPlan(n, func(sub sourceFilterPlanNode) {
						if sub.NodeType == "CTE Scan" && sub.Alias == "source_inflight" {
							sawSourceCTEScan = true
						}
						if sub.NodeType == "CTE Scan" && sub.Alias == "inflight" {
							sawLiveCTEScan = true
						}
						if sub.NodeType == "CTE Scan" && sub.Alias == "work" {
							sawOldestCTEScan = true
						}
						if strings.HasPrefix(sub.SubplanName, "SubPlan ") {
							poolSubPlans++
						}
					})
				}
			})
			if !sawLiveCTE || !sawSourceCTE || !sawPoolWorkCTE || !sawMarkedFloorCTE || !sawFullFloorCTE || !sawOldestCTE ||
				!sawSourceCTEScan || !sawLiveCTEScan || !sawOldestCTEScan {
				t.Fatalf("%s missing hoisted CTE plan nodes: live=%v source=%v poolWork=%v markedFloor=%v fullFloor=%v oldest=%v scans=(source=%v live=%v oldest=%v)",
					mode, sawLiveCTE, sawSourceCTE, sawPoolWorkCTE, sawMarkedFloorCTE, sawFullFloorCTE, sawOldestCTE,
					sawSourceCTEScan, sawLiveCTEScan, sawOldestCTEScan)
			}
			if poolSubPlans != 0 {
				t.Fatalf("%s oldest_ready_projector_work/candidate_pool executed %d correlated SubPlan(s), want 0", mode, poolSubPlans)
			}
		}
	})

	t.Run("concurrent_multi_worker_fairness_zero_deadlocks", func(t *testing.T) {
		proofDB, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		proofDB.SetMaxOpenConns(12)
		at := time.Date(2026, time.June, 28, 13, 0, 0, 0, time.UTC)

		// Pre-seed live leases: git=2, aws=1, terraform=0 so fairness order is
		// strictly deterministic: terraform (0) first, then aws/terraform (1), etc.
		for i := 0; i < 2; i++ {
			sid := fmt.Sprintf("race-git-live-%d", i)
			gid := fmt.Sprintf("race-git-live-g-%d", i)
			seedProjectorSourceFairnessScope(t, ctx, proofDB, sid, gid, "git", at)
			insertProjectorFairnessWorkWithLease(t, ctx, proofDB, sid, gid, "running", at.Add(-time.Hour), ptrTime(at.Add(time.Hour)))
		}
		seedProjectorSourceFairnessScope(t, ctx, proofDB, "race-aws-live-0", "race-aws-live-g-0", "aws", at)
		insertProjectorFairnessWorkWithLease(t, ctx, proofDB, "race-aws-live-0", "race-aws-live-g-0", "claimed", at.Add(-time.Hour), ptrTime(at.Add(time.Hour)))

		// Seed 3 sources x 6 pending scopes = 18 claimable scopes (oldest git,
		// middle aws, newest terraform so timestamp order opposes fairness order).
		const perSource = 6
		sources := []struct {
			name   string
			offset time.Duration
		}{
			{"git", -3 * time.Hour},
			{"aws", -2 * time.Hour},
			{"terraform", -1 * time.Hour},
		}
		for _, src := range sources {
			for i := 0; i < perSource; i++ {
				sid := fmt.Sprintf("race-%s-%02d", src.name, i)
				gid := fmt.Sprintf("race-%s-g-%02d", src.name, i)
				seedProjectorSourceFairnessScope(t, ctx, proofDB, sid, gid, src.name, at)
				insertProjectorSourceFairnessWork(t, ctx, proofDB, sid, gid, at.Add(src.offset+time.Duration(i)*time.Second))
			}
		}

		// Step 1: verify exact deterministic fairness order on the first 2 claims
		// (terraform at 0 inflight wins over older git@2 and aws@1; then aws@1
		// beats terraform@1 by older updated_at and both beat git@2).
		seqQueue := ProjectorQueue{
			database:      pgshared.SQLDB{DB: proofDB},
			LeaseOwner:    "fairness-seq",
			LeaseDuration: time.Hour,
			Now:           func() time.Time { return at },
		}
		firstClaim, ok, err := seqQueue.Claim(ctx)
		if err != nil || !ok || firstClaim.Scope.SourceSystem != "terraform" {
			t.Fatalf("first fairness claim = (%q, ok=%v, err=%v), want terraform", firstClaim.Scope.SourceSystem, ok, err)
		}
		secondClaim, ok, err := seqQueue.Claim(ctx)
		if err != nil || !ok || secondClaim.Scope.SourceSystem != "aws" {
			t.Fatalf("second fairness claim = (%q, ok=%v, err=%v), want aws", secondClaim.Scope.SourceSystem, ok, err)
		}

		// Step 2: 6 concurrent workers claim the remaining 16 scopes under -race.
		var deadlocksBefore int64
		if err := proofDB.QueryRowContext(ctx,
			"SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&deadlocksBefore); err != nil {
			t.Fatalf("read deadlocks before: %v", err)
		}
		var (
			mu      sync.Mutex
			claimed = map[string]int{firstClaim.WorkItemID: 1, secondClaim.WorkItemID: 1}
			errs    []error
			wg      sync.WaitGroup
		)
		start := make(chan struct{})
		for w := 0; w < 6; w++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				<-start
				q := ProjectorQueue{
					database:      pgshared.SQLDB{DB: proofDB},
					LeaseOwner:    fmt.Sprintf("fairness-worker-%d", workerID),
					LeaseDuration: time.Hour,
					Now:           func() time.Time { return at },
				}
				for {
					work, got, err := q.Claim(ctx)
					if err != nil {
						mu.Lock()
						errs = append(errs, err)
						mu.Unlock()
						return
					}
					if !got {
						return
					}
					mu.Lock()
					claimed[work.WorkItemID]++
					mu.Unlock()
				}
			}(w)
		}
		close(start)
		wg.Wait()

		var deadlocksAfter int64
		if err := proofDB.QueryRowContext(ctx,
			"SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&deadlocksAfter); err != nil {
			t.Fatalf("read deadlocks after: %v", err)
		}
		if len(errs) != 0 {
			t.Fatalf("concurrent Claim() errors: %v", errs)
		}
		if deadlocksAfter != deadlocksBefore {
			t.Fatalf("concurrent Claim() caused %d deadlock(s), want 0", deadlocksAfter-deadlocksBefore)
		}
		wantTotal := len(sources) * perSource
		if len(claimed) != wantTotal {
			t.Fatalf("claimed %d unique work items, want %d", len(claimed), wantTotal)
		}
		for id, count := range claimed {
			if count != 1 {
				t.Fatalf("work item %s claimed %d times, want 1", id, count)
			}
		}
	})
}

func TestReducerQueueBatchClaimOrdersBySourceFairnessWithinDomain(t *testing.T) {
	t.Parallel()

	query := reducerqueue.ClaimReducerWorkBatchQuery
	for _, want := range []string{
		"reducer_source_fair_rank",
		"reducer_source_system",
		"source_inflight_count",
		"payload->>'source_system'",
		"ORDER BY reclaim_rank ASC, gate_boost ASC, reducer_domain_priority ASC, reducer_source_inflight_count ASC, reducer_source_fair_rank ASC, reducer_domain_fair_rank ASC, reducer_domain_inflight_count ASC, updated_at ASC, work_item_id ASC",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch reducer claim query missing source-fairness fragment %q:\n%s", want, query)
		}
	}
}

func TestReducerQueueBatchDoesNotStarveNewerSourceWithinDomain(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the reducer source fairness proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)

	const (
		domain       = reducer.DomainSupplyChainImpact
		noisyCount   = 16
		quietCount   = 4
		batchSize    = 8
		scopeID      = "scope-source-fair"
		generationID = "gen-fair"
	)

	now := time.Date(2026, time.June, 28, 11, 0, 0, 0, time.UTC)
	seedReducerFairnessScope(t, ctx, db, scopeID, now)

	for i := 0; i < noisyCount; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("git-noisy-%03d", i),
			scopeID:        scopeID,
			generationID:   generationID,
			domain:         string(domain),
			conflictDomain: reducerqueue.ReducerConflictDomainScope,
			conflictKey:    fmt.Sprintf("git-noisy-key-%03d", i),
			sourceSystem:   "git",
			updatedAt:      now.Add(time.Duration(i) * time.Second),
		})
	}
	quietBase := now.Add(time.Hour)
	for i := 0; i < quietCount; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     fmt.Sprintf("aws-quiet-%03d", i),
			scopeID:        scopeID,
			generationID:   generationID,
			domain:         string(domain),
			conflictDomain: reducerqueue.ReducerConflictDomainScope,
			conflictKey:    fmt.Sprintf("aws-quiet-key-%03d", i),
			sourceSystem:   "aws",
			updatedAt:      quietBase.Add(time.Duration(i) * time.Second),
		})
	}

	queue := reducerqueue.NewReducerQueue(pgshared.SQLDB{DB: db}, "reducer-source-fairness", time.Minute)
	queue.Now = func() time.Time { return quietBase.Add(2 * time.Hour) }
	queue.ClaimDomains = []reducercontract.Domain{domain}

	intents, err := queue.ClaimBatch(ctx, batchSize)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}

	var quietClaimed int
	for _, intent := range intents {
		if intent.SourceSystem == "aws" {
			quietClaimed++
		}
	}
	if quietClaimed == 0 {
		t.Fatalf("ClaimBatch() claimed %d items, none for quiet source; older noisy source monopolized domain %q", len(intents), domain)
	}
}

func seedProjectorSourceFairnessScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	sourceSystem string,
	now time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'repository', $2, $1, NULL, $2, $1, $3, $3, 'pending', NULL, '{}'::jsonb)`,
		scopeID, sourceSystem, now); err != nil {
		t.Fatalf("insert projector fairness scope %q: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', $1, $3, $3, 'pending', NULL, NULL, '{}'::jsonb)`,
		generationID, scopeID, now); err != nil {
		t.Fatalf("insert projector fairness generation %q: %v", generationID, err)
	}
}

func insertProjectorSourceFairnessWork(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	updatedAt time.Time,
) {
	t.Helper()
	insertProjectorFairnessWorkWithLease(t, ctx, db, scopeID, generationID, "pending", updatedAt, nil)
}
