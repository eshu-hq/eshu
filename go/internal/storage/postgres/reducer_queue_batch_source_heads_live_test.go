// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11891 source_heads admitted-representative filter proofs on disposable PostgreSQL: shadowed same_rn>1, live_fence_keys, and projector-blocked oldest rows never strip reducer_source_fair_rank=0 from surviving (domain, source_system) representatives, funnel representative counts match candidate admission, and four concurrent single-connection claimers race across shared platform_graph keys without duplicate claims, lease theft, or deployment_mapping starvation; gated by ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestClaimBatchSourceHeadsSkipsShadowedAndFencedRepresentativesLive proves
// #11891 against real PostgreSQL: source_heads must rank only admitted
// representatives (same_rn=1, projector_ok, semantic_ok, not live-fenced) so a
// shadowed or fenced oldest row for a (domain, reducer_source_system) pair
// never steals reducer_source_fair_rank = 0 from the surviving admitted row.
func TestClaimBatchSourceHeadsSkipsShadowedAndFencedRepresentativesLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11891 source_heads live proof")
	}

	derivedNew, ok := deriveReadOnlyCandidateSelect(claimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT from claimReducerWorkBatchQuery")
	}
	candidateQuery := fullCandidateProjection(t, derivedNew)

	t.Run("same_rn_shadowed_oldest_row", func(t *testing.T) {
		ctx := context.Background()
		db := openReducerFairnessDB(t, ctx, dsn)
		now := time.Date(2026, time.November, 20, 12, 0, 0, 0, time.UTC)
		claimAt := now.Add(time.Hour)
		seedReducerFairnessScope(t, ctx, db, "scope-11891-same", now)

		// Older workload_materialization row owns ('platform_graph', 'shared-k1'),
		// shadowing deployment_mapping's oldest row (same_rn = 2).
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-same-wm", scopeID: "scope-11891-same", generationID: "gen-fair",
			domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "shared-k1", sourceSystem: "git", updatedAt: now.Add(1 * time.Minute),
		})
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-same-dm-shadowed", scopeID: "scope-11891-same", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "shared-k1", sourceSystem: "git", updatedAt: now.Add(2 * time.Minute),
		})
		// Surviving unshadowed deployment_mapping row, older than competing cire row.
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-same-dm-k2", scopeID: "scope-11891-same", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "dm-k2", sourceSystem: "git", updatedAt: now.Add(3 * time.Minute),
		})
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-same-cire-1", scopeID: "scope-11891-same", generationID: "gen-fair",
			domain: string(reducer.DomainCodeImportRepoEdge), conflictDomain: reducerConflictDomainCodeGraph,
			conflictKey: "cire-k1", sourceSystem: "git", updatedAt: now.Add(4 * time.Minute),
		})

		domains := []string{
			string(reducer.DomainWorkloadMaterialization),
			string(reducer.DomainDeploymentMapping),
			string(reducer.DomainCodeImportRepoEdge),
		}
		rows := queryCandidateRows(t, ctx, db, candidateQuery, []any{
			claimAt, domains, "n/a", claimAt.Add(time.Hour), false, 0, 0, 100,
		})
		assertCandidateSrcFairRank(t, rows, "sh-same-dm-k2", 0)
		assertCandidateBefore(t, rows, "sh-same-dm-k2", "sh-same-cire-1")

		funnel := queryBatchFunnelCounts(t, ctx, db, claimAt, domains, false)
		if funnel.representatives != int64(len(rows)) {
			t.Fatalf("funnel representatives = %d, want candidate count %d", funnel.representatives, len(rows))
		}
		if funnel.notRepresentative != 1 {
			t.Fatalf("funnel not_representative = %d, want 1 (sh-same-dm-shadowed)", funnel.notRepresentative)
		}

		queue := ReducerQueue{
			database:      SQLDB{DB: db},
			LeaseOwner:    "sh-same-claimer",
			LeaseDuration: time.Minute,
			Now:           func() time.Time { return claimAt },
			ClaimDomains: []reducercontract.Domain{
				reducer.DomainWorkloadMaterialization,
				reducer.DomainDeploymentMapping,
				reducer.DomainCodeImportRepoEdge,
			},
		}
		intents, err := queue.ClaimBatch(ctx, 2)
		if err != nil {
			t.Fatalf("ClaimBatch(2) error = %v", err)
		}
		// #12876: deployment_mapping prioritizes (-1) ahead of downstream
		// workload_materialization (0).
		assertClaimedIDs(t, intents, "sh-same-dm-k2", "sh-same-wm")
	})

	t.Run("live_fence_keys_fenced_oldest_row", func(t *testing.T) {
		ctx := context.Background()
		db := openReducerFairnessDB(t, ctx, dsn)
		now := time.Date(2026, time.November, 20, 13, 0, 0, 0, time.UTC)
		claimAt := now.Add(time.Hour)
		seedReducerFairnessScope(t, ctx, db, "scope-11891-live", now)

		// Active live lease on ('platform_graph', 'live-k1') fences dm-fenced.
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-live-wm-holder", scopeID: "scope-11891-live", generationID: "gen-fair",
			domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "live-k1", sourceSystem: "git", updatedAt: now.Add(1 * time.Minute),
		})
		markReducerFairnessWorkClaimed(t, ctx, db, "live-holder", claimAt.Add(time.Hour), "sh-live-wm-holder")

		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-live-dm-fenced", scopeID: "scope-11891-live", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "live-k1", sourceSystem: "git", updatedAt: now.Add(2 * time.Minute),
		})
		// Older competing code_import_repo_edge backlog on same source_system='git'.
		for i := 0; i < 3; i++ {
			insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
				workItemID: fmt.Sprintf("sh-live-cire-%d", i), scopeID: "scope-11891-live", generationID: "gen-fair",
				domain: string(reducer.DomainCodeImportRepoEdge), conflictDomain: reducerConflictDomainCodeGraph,
				conflictKey: fmt.Sprintf("cire-k%d", i), sourceSystem: "git",
				updatedAt: now.Add(2*time.Minute + time.Duration(10*(i+1))*time.Second),
			})
		}
		// Un-fenced deployment_mapping row must receive reducer_source_fair_rank = 0
		// and beat non-head cire-1 despite cire-1 having an older updated_at.
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-live-dm-k2", scopeID: "scope-11891-live", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "dm-k2", sourceSystem: "git", updatedAt: now.Add(3 * time.Minute),
		})

		domains := []string{
			string(reducer.DomainWorkloadMaterialization),
			string(reducer.DomainDeploymentMapping),
			string(reducer.DomainCodeImportRepoEdge),
		}
		rows := queryCandidateRows(t, ctx, db, candidateQuery, []any{
			claimAt, domains, "n/a", claimAt.Add(time.Hour), false, 0, 0, 100,
		})
		assertCandidateSrcFairRank(t, rows, "sh-live-dm-k2", 0)
		assertCandidateBefore(t, rows, "sh-live-dm-k2", "sh-live-cire-1")

		funnel := queryBatchFunnelCounts(t, ctx, db, claimAt, domains, false)
		if funnel.representatives != int64(len(rows)) {
			t.Fatalf("funnel representatives = %d, want candidate count %d", funnel.representatives, len(rows))
		}
		if fence := funnel.preFence - funnel.representatives; fence != 1 {
			t.Fatalf("funnel live_lease_fence = %d, want 1 (sh-live-dm-fenced)", fence)
		}

		queue := ReducerQueue{
			database:      SQLDB{DB: db},
			LeaseOwner:    "sh-live-claimer",
			LeaseDuration: time.Minute,
			Now:           func() time.Time { return claimAt },
			ClaimDomains: []reducercontract.Domain{
				reducer.DomainWorkloadMaterialization,
				reducer.DomainDeploymentMapping,
				reducer.DomainCodeImportRepoEdge,
			},
		}
		intents, err := queue.ClaimBatch(ctx, 2)
		if err != nil {
			t.Fatalf("ClaimBatch(2) error = %v", err)
		}
		// #12876: deployment_mapping prioritizes (-1) ahead of
		// code_import_repo_edge (0).
		assertClaimedIDs(t, intents, "sh-live-dm-k2", "sh-live-cire-0")
	})

	t.Run("projector_drain_blocked_oldest_row", func(t *testing.T) {
		ctx := context.Background()
		db := openReducerFairnessDB(t, ctx, dsn)
		now := time.Date(2026, time.November, 20, 14, 0, 0, 0, time.UTC)
		claimAt := now.Add(time.Hour)
		seedGateScope(t, ctx, db, "scope-11891-proj-live", "gen-11891-proj-live", now)
		seedGateScope(t, ctx, db, "scope-11891-proj-clear", "gen-11891-proj-clear", now)

		// Live projector row blocks scope-11891-proj-live when $5 = true.
		mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
		    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
		    conflict_key, status, attempt_count, payload, created_at, updated_at
		) VALUES ('sh-proj-live-work', 'scope-11891-proj-live', 'gen-11891-proj-live', 'projector',
		    'code_call_materialization', 'scope', 'scope-11891-proj-live', 'pending', 0,
		    jsonb_build_object('entity_key', 'sh-proj-live-work'), $1, $1)`, now)

		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-proj-dm-blocked", scopeID: "scope-11891-proj-live", generationID: "gen-11891-proj-live",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "dm-blocked", sourceSystem: "git", updatedAt: now.Add(1 * time.Minute),
		})
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-proj-dm-clear", scopeID: "scope-11891-proj-clear", generationID: "gen-11891-proj-clear",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: "dm-clear", sourceSystem: "git", updatedAt: now.Add(2 * time.Minute),
		})
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: "sh-proj-cire-1", scopeID: "scope-11891-proj-clear", generationID: "gen-11891-proj-clear",
			domain: string(reducer.DomainCodeImportRepoEdge), conflictDomain: reducerConflictDomainCodeGraph,
			conflictKey: "cire-clear", sourceSystem: "git", updatedAt: now.Add(3 * time.Minute),
		})

		domains := []string{
			string(reducer.DomainDeploymentMapping),
			string(reducer.DomainCodeImportRepoEdge),
		}
		rows := queryCandidateRows(t, ctx, db, candidateQuery, []any{
			claimAt, domains, "n/a", claimAt.Add(time.Hour), true, 0, 0, 100,
		})
		assertCandidateSrcFairRank(t, rows, "sh-proj-dm-clear", 0)
		assertCandidateBefore(t, rows, "sh-proj-dm-clear", "sh-proj-cire-1")

		funnel := queryBatchFunnelCounts(t, ctx, db, claimAt, domains, true)
		if funnel.representatives != int64(len(rows)) {
			t.Fatalf("funnel representatives = %d, want candidate count %d", funnel.representatives, len(rows))
		}
		if funnel.projectorDrain != 1 {
			t.Fatalf("funnel projector_drain = %d, want 1 (sh-proj-dm-blocked)", funnel.projectorDrain)
		}

		queue := ReducerQueue{
			database:                         SQLDB{DB: db},
			LeaseOwner:                       "sh-proj-claimer",
			LeaseDuration:                    time.Minute,
			Now:                              func() time.Time { return claimAt },
			RequireProjectorDrainBeforeClaim: true,
			ClaimDomains: []reducercontract.Domain{
				reducer.DomainDeploymentMapping,
				reducer.DomainCodeImportRepoEdge,
			},
		}
		intents, err := queue.ClaimBatch(ctx, 1)
		if err != nil {
			t.Fatalf("ClaimBatch(1) error = %v", err)
		}
		assertClaimedIDs(t, intents, "sh-proj-dm-clear")
	})
}

// TestClaimBatchSourceHeadsConcurrentContentionLive proves #11891 under real
// multi-connection concurrency: four independent single-connection claimers
// race across live-fenced and same_rn-shadowed platform_graph conflict keys
// plus distinct deployment_mapping and code_import_repo_edge keys. Every worker
// must succeed without duplicate claims, lease theft, or fenced-key violations,
// and deployment_mapping must take head slots alongside code_import_repo_edge
// instead of waiting for the older code_import_repo_edge backlog to drain.
func TestClaimBatchSourceHeadsConcurrentContentionLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11891 concurrency proof")
	}

	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

	const (
		liveFencedCount = 6
		sharedPendCount = 2
		cireCount       = 16
		dmFreeCount     = 4
		claimers        = 4
		perClaim        = 2
	)

	now := time.Date(2026, time.November, 20, 15, 0, 0, 0, time.UTC)
	claimAt := now.Add(time.Hour)
	seedReducerFairnessScope(t, ctx, db, "scope-11891-conc", now)

	forbidden := make(map[string]bool)
	for i := 0; i < liveFencedCount; i++ {
		key := fmt.Sprintf("conc-live-%02d", i)
		holderID := fmt.Sprintf("conc-wm-live-%02d", i)
		fencedID := fmt.Sprintf("conc-dm-live-%02d", i)
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: holderID, scopeID: "scope-11891-conc", generationID: "gen-fair",
			domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: key, sourceSystem: "git", updatedAt: now.Add(time.Duration(i) * time.Second),
		})
		markReducerFairnessWorkClaimed(t, ctx, db, "conc-live-holder", claimAt.Add(time.Hour), holderID)
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: fencedID, scopeID: "scope-11891-conc", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: key, sourceSystem: "git", updatedAt: now.Add(time.Duration(1+i) * time.Second),
		})
		forbidden[holderID] = true
		forbidden[fencedID] = true
	}

	for i := 0; i < sharedPendCount; i++ {
		key := fmt.Sprintf("conc-shared-%02d", i)
		wmID := fmt.Sprintf("conc-wm-pend-%02d", i)
		dmID := fmt.Sprintf("conc-dm-shadow-%02d", i)
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: wmID, scopeID: "scope-11891-conc", generationID: "gen-fair",
			domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: key, sourceSystem: "git", updatedAt: now.Add(time.Duration(10+i) * time.Second),
		})
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: dmID, scopeID: "scope-11891-conc", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: key, sourceSystem: "git", updatedAt: now.Add(time.Duration(12+i) * time.Second),
		})
		forbidden[dmID] = true
	}

	for i := 0; i < cireCount; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("conc-cire-%02d", i), scopeID: "scope-11891-conc", generationID: "gen-fair",
			domain: string(reducer.DomainCodeImportRepoEdge), conflictDomain: reducerConflictDomainCodeGraph,
			conflictKey: fmt.Sprintf("conc-cire-key-%02d", i), sourceSystem: "git",
			updatedAt: now.Add(10*time.Minute + time.Duration(i)*time.Second),
		})
	}
	for i := 0; i < dmFreeCount; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("conc-dm-free-%02d", i), scopeID: "scope-11891-conc", generationID: "gen-fair",
			domain: string(reducer.DomainDeploymentMapping), conflictDomain: reducerConflictDomainPlatformGraph,
			conflictKey: fmt.Sprintf("conc-dm-free-key-%02d", i), sourceSystem: "git",
			updatedAt: now.Add(20*time.Minute + time.Duration(i)*time.Second),
		})
	}

	type claimResult struct {
		owner   string
		intents []reducercontract.Intent
		err     error
	}
	results := make([]claimResult, claimers)
	start := make(chan struct{})
	var ready, wg sync.WaitGroup
	ready.Add(claimers)
	for c := 0; c < claimers; c++ {
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			cdb := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			if err := cdb.PingContext(ctx); err != nil {
				ready.Done()
				results[c] = claimResult{err: fmt.Errorf("ping claimer %d: %w", c, err)}
				return
			}
			owner := fmt.Sprintf("conc-11891-claimer-%d", c)
			q := ReducerQueue{
				database:      SQLDB{DB: cdb},
				LeaseOwner:    owner,
				LeaseDuration: time.Minute,
				Now:           func() time.Time { return claimAt },
				ClaimDomains: []reducercontract.Domain{
					reducer.DomainWorkloadMaterialization,
					reducer.DomainDeploymentMapping,
					reducer.DomainCodeImportRepoEdge,
				},
			}
			ready.Done()
			<-start
			intents, err := q.ClaimBatch(ctx, perClaim)
			results[c] = claimResult{owner: owner, intents: intents, err: err}
		}(c)
	}
	ready.Wait()
	close(start)
	wg.Wait()

	seen := make(map[string]string)
	dmClaimed, cireClaimed := 0, 0
	for c, r := range results {
		if r.err != nil {
			t.Fatalf("claimer %d ClaimBatch() error = %v", c, r.err)
		}
		for _, intent := range r.intents {
			if forbidden[intent.IntentID] {
				t.Fatalf("claimer %d claimed shadowed or live-fenced row %q", c, intent.IntentID)
			}
			if prev, dup := seen[intent.IntentID]; dup {
				t.Fatalf("work item %q claimed twice (%q and %q): lease theft / duplicate claim", intent.IntentID, prev, r.owner)
			}
			seen[intent.IntentID] = r.owner
			switch intent.Domain {
			case reducer.DomainDeploymentMapping:
				dmClaimed++
			case reducer.DomainCodeImportRepoEdge:
				cireClaimed++
			}
		}
	}
	if len(seen) != claimers*perClaim {
		t.Fatalf("concurrent claimers took %d distinct rows, want %d", len(seen), claimers*perClaim)
	}
	if dmClaimed == 0 {
		t.Fatalf("concurrent claimers claimed %d deployment_mapping rows (cire=%d, total=%d): deployment_mapping starved behind code_import_repo_edge (#11891)",
			dmClaimed, cireClaimed, len(seen))
	}
	if cireClaimed >= cireCount {
		t.Fatalf("expected unclaimed code_import_repo_edge backlog remaining, claimed %d/%d", cireClaimed, cireCount)
	}

	// Verify persisted lease ownership and conflict-key exclusivity in Postgres
	// so silent lease theft or post-claim overwrite cannot pass undetected.
	conflictOwners := make(map[string]string)
	for id, wantOwner := range seen {
		var status, gotOwner, cdom, ckey string
		if err := db.QueryRowContext(ctx, `
SELECT status, COALESCE(lease_owner, ''), conflict_domain, COALESCE(conflict_key, scope_id)
FROM fact_work_items
WHERE work_item_id = $1`, id).Scan(&status, &gotOwner, &cdom, &ckey); err != nil {
			t.Fatalf("read persisted row %q: %v", id, err)
		}
		if status != "claimed" || gotOwner != wantOwner {
			t.Fatalf("row %q persisted as (status=%q, lease_owner=%q), want (claimed, %q)", id, status, gotOwner, wantOwner)
		}
		k := cdom + "\x00" + ckey
		if prev, dup := conflictOwners[k]; dup {
			t.Fatalf("conflict key %q held concurrently by %q and %q", k, prev, id)
		}
		conflictOwners[k] = id
	}
}

func assertCandidateSrcFairRank(t *testing.T, rows []candidateRow, workItemID string, want int64) {
	t.Helper()
	for _, row := range rows {
		if row.id == workItemID {
			if row.srcFair != want {
				t.Fatalf("candidate %q reducer_source_fair_rank = %d, want %d (rows=%v)", workItemID, row.srcFair, want, rows)
			}
			return
		}
	}
	t.Fatalf("candidate %q missing from admitted rows %v", workItemID, candidateRowIDs(rows))
}

func assertCandidateBefore(t *testing.T, rows []candidateRow, earlierID, laterID string) {
	t.Helper()
	earlierIdx, laterIdx := -1, -1
	for i, row := range rows {
		if row.id == earlierID {
			earlierIdx = i
		}
		if row.id == laterID {
			laterIdx = i
		}
	}
	if earlierIdx < 0 || laterIdx < 0 {
		t.Fatalf("expected both %q and %q in candidates %v", earlierID, laterID, candidateRowIDs(rows))
	}
	if earlierIdx >= laterIdx {
		t.Fatalf("candidate order placed %q at %d after %q at %d (order=%v)", earlierID, earlierIdx, laterID, laterIdx, candidateRowIDs(rows))
	}
}

func assertClaimedIDs(t *testing.T, intents []reducercontract.Intent, wantIDs ...string) {
	t.Helper()
	gotIDs := make([]string, len(intents))
	for i, intent := range intents {
		gotIDs[i] = intent.IntentID
	}
	if len(gotIDs) != len(wantIDs) {
		t.Fatalf("ClaimBatch() returned %v, want %v", gotIDs, wantIDs)
	}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] {
			t.Fatalf("ClaimBatch() returned %v, want %v", gotIDs, wantIDs)
		}
	}
}

func queryBatchFunnelCounts(
	t *testing.T, ctx context.Context, db *sql.DB, now time.Time, domains []string, requireProjectorDrain bool,
) batchClaimFunnelCounts {
	t.Helper()
	var c batchClaimFunnelCounts
	if err := db.QueryRowContext(ctx, reducerClaimBatchFunnelQuery,
		now, domains, "n/a", now.Add(time.Hour), requireProjectorDrain, 0, 0).Scan(
		&c.candidates,
		&c.notReady,
		&c.notRepresentative,
		&c.projectorDrain,
		&c.semanticCap,
		&c.preFence,
		&c.representatives,
	); err != nil {
		t.Fatalf("query funnel counts: %v", err)
	}
	return c
}
