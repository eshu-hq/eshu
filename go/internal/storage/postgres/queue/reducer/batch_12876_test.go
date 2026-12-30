// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
)

func TestClaimBatchDeploymentMappingSharesPriorityZeroWithoutStarvingOtherDomains(t *testing.T) {
	t.Parallel()

	query := ClaimReducerWorkBatchQuery
	wantPriority := "CASE WHEN reps.domain = 'eshu_search_document' THEN 1 ELSE 0 END AS reducer_domain_priority"
	if !strings.Contains(query, wantPriority) {
		t.Fatalf("batch claim query missing fair domain priority %q:\n%s", wantPriority, query)
	}
	if strings.Contains(query, "THEN -1") {
		t.Fatalf("batch claim query must not hard-boost any domain to priority -1 (starves other domains):\n%s", query)
	}
	if !strings.Contains(query, "WHERE candidate.reducer_domain_priority = 1") {
		t.Fatalf("reserved search-doc arm must still select priority 1:\n%s", query)
	}
}

func TestClaimBatchDeploymentMappingFairRankZeroWithoutStarvingOtherDomains(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run #12876 fairness proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	claimAt := now.Add(time.Hour)
	seedReducerFairnessScope(t, ctx, db, "scope-12876-fair", now)

	// Older live-fenced deployment_mapping row must NOT inflate fair rank of
	// the unfenced deployment_mapping row.
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "fair-12876-wm-holder", scopeID: "scope-12876-fair", generationID: "gen-fair",
		domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: "k-fenced", sourceSystem: "git", updatedAt: now.Add(1 * time.Minute),
	})
	markReducerFairnessWorkClaimed(t, ctx, db, "holder-12876", claimAt.Add(time.Hour), "fair-12876-wm-holder")
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "fair-12876-dm-fenced", scopeID: "scope-12876-fair", generationID: "gen-fair",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: "k-fenced", sourceSystem: "git", updatedAt: now.Add(2 * time.Minute),
	})

	// Older sibling domain row + multiple newer deployment_mapping rows:
	// deployment_mapping gets fair rank 0 immediately without starving cire-0.
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "fair-12876-cire-0", scopeID: "scope-12876-fair", generationID: "gen-fair",
		domain: string(reducer.DomainCodeImportRepoEdge), conflictDomain: reducerConflictDomainCodeGraph,
		conflictKey: "k-cire-0", sourceSystem: "git", updatedAt: now.Add(3 * time.Minute),
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "fair-12876-dm-free-0", scopeID: "scope-12876-fair", generationID: "gen-fair",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: "k-dm-0", sourceSystem: "git", updatedAt: now.Add(4 * time.Minute),
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "fair-12876-dm-free-1", scopeID: "scope-12876-fair", generationID: "gen-fair",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: "k-dm-1", sourceSystem: "git", updatedAt: now.Add(5 * time.Minute),
	})

	derived, ok := deriveReadOnlyCandidateSelect(ClaimReducerWorkBatchQuery)
	if !ok {
		t.Fatal("could not derive read-only candidate SELECT")
	}
	rows := queryCandidateRows(t, ctx, db, fullCandidateProjection(t, derived), []any{
		claimAt,
		[]string{string(reducer.DomainDeploymentMapping), string(reducer.DomainCodeImportRepoEdge)},
		"n/a", claimAt.Add(time.Hour), 100,
	})
	for _, row := range rows {
		if row.id == "fair-12876-dm-free-0" && row.domFair != 0 {
			t.Fatalf("fair-12876-dm-free-0 reducer_domain_fair_rank = %d, want 0 (live-fenced dm row must not inflate rank)", row.domFair)
		}
	}

	queue := ReducerQueue{
		database:      pgshared.SQLDB{DB: db},
		LeaseOwner:    "fair-12876-claimer",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return claimAt },
		ClaimDomains:  []reducercontract.Domain{reducer.DomainDeploymentMapping, reducer.DomainCodeImportRepoEdge},
	}
	intents, err := queue.ClaimBatch(ctx, 2)
	if err != nil {
		t.Fatalf("ClaimBatch(2) error = %v", err)
	}
	// Batch of 2 takes BOTH domains (cire-0 and dm-free-0) instead of
	// letting dm-free-0 + dm-free-1 starve cire-0.
	assertClaimedIDs(t, intents, "fair-12876-cire-0", "fair-12876-dm-free-0")
}

func TestCrossRepoBackwardEvidenceStaleFailureClassIsCounting(t *testing.T) {
	t.Parallel()

	if IsNonCountingReducerRetryFailureClass(crossrepo.CrossRepoBackwardEvidenceStaleFailureClass) {
		t.Fatalf("%q must be a counting failure class (not enrolled in nonCountingReducerRetryFailureClasses)", crossrepo.CrossRepoBackwardEvidenceStaleFailureClass)
	}
	if !IsNonCountingReducerRetryFailureClass(crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass) {
		t.Fatalf("%q must remain enrolled as a non-counting failure class", crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass)
	}
}

func TestClaimBatchScopesSourceInflightToClaimingLane(t *testing.T) {
	t.Parallel()

	query := ClaimReducerWorkBatchQuery
	sourceInflightBody := cteBody(query, "reducer_source_inflight AS MATERIALIZED (", "reducer_domain_inflight AS MATERIALIZED (")
	if !strings.Contains(sourceInflightBody, "($2::text[] IS NULL OR domain = ANY($2::text[]))") {
		t.Fatalf("reducer_source_inflight must scope inflight counts to the claiming lane's $2 domain filter (#12876):\n%s", sourceInflightBody)
	}
	fenceBody := cteBody(query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
	if strings.Contains(fenceBody, "$2") {
		t.Fatalf("live_fence_keys must remain global across lanes (never filter by $2, #10935):\n%s", fenceBody)
	}
}

func TestClaimBatchDomainFairRankExcludesLiveFencedPeers(t *testing.T) {
	t.Parallel()

	query := ClaimReducerWorkBatchQuery
	repsRankedBody := cteBody(query, "reps_ranked AS MATERIALIZED (", "reps AS MATERIALIZED (")
	if strings.Contains(repsRankedBody, "NOT EXISTS") {
		t.Fatalf("reps_ranked must use a LEFT JOIN hash join instead of a correlated NOT EXISTS SubPlan (#12876):\n%s", repsRankedBody)
	}
	for _, want := range []string{
		"LEFT JOIN (",
		"FROM live_fence_keys",
		`GROUP BY conflict_domain COLLATE "C", ckey COLLATE "C"`,
		"ON lfk.conflict_domain = base.conflict_domain",
		"AND lfk.ckey = base.ckey",
		"AS not_live_fenced",
	} {
		if !strings.Contains(repsRankedBody, want) {
			t.Fatalf("reps_ranked CTE missing hash-left-join live-fence peer exclusion %q (#12876):\n%s", want, repsRankedBody)
		}
	}
	repsBody := cteBody(query, "reps AS MATERIALIZED (", "source_heads AS MATERIALIZED (")
	wantPeerExpr := "CASE WHEN fair_same_rn = 1 AND not_live_fenced THEN 1 ELSE 0 END"
	if got := strings.Count(repsBody, wantPeerExpr); got != 3 {
		t.Fatalf("reps CTE peer_flag/reducer_domain_fair_rank not_live_fenced expression count = %d, want 3:\n%s", got, repsBody)
	}
}
