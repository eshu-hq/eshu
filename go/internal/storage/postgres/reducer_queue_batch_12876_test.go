// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
)

func TestClaimBatchPrioritizesDeploymentMappingAheadOfConsumers(t *testing.T) {
	t.Parallel()

	query := claimReducerWorkBatchQuery
	wantPriority := "CASE WHEN reps.domain = 'deployment_mapping' THEN -1 WHEN reps.domain = 'eshu_search_document' THEN 1 ELSE 0 END AS reducer_domain_priority"
	if !strings.Contains(query, wantPriority) {
		t.Fatalf("batch claim query missing deployment_mapping priority boost %q:\n%s", wantPriority, query)
	}
	if !strings.Contains(query, "WHERE candidate.reducer_domain_priority = 1") {
		t.Fatalf("reserved search-doc arm must still select priority 1:\n%s", query)
	}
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

	query := claimReducerWorkBatchQuery
	sourceInflightBody := cteBody(query, "reducer_source_inflight AS MATERIALIZED (", "reducer_domain_inflight AS MATERIALIZED (")
	if !strings.Contains(sourceInflightBody, "($2::text[] IS NULL OR cardinality($2::text[]) = 0 OR domain = ANY($2::text[]))") {
		t.Fatalf("reducer_source_inflight must scope inflight counts to the claiming lane's $2 domain filter (#12876):\n%s", sourceInflightBody)
	}
	fenceBody := cteBody(query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
	if strings.Contains(fenceBody, "$2") {
		t.Fatalf("live_fence_keys must remain global across lanes (never filter by $2, #10935):\n%s", fenceBody)
	}
}

func TestClaimBatchDomainFairRankExcludesLiveFencedPeers(t *testing.T) {
	t.Parallel()

	query := claimReducerWorkBatchQuery
	repsRankedBody := cteBody(query, "reps_ranked AS MATERIALIZED (", "reps AS MATERIALIZED (")
	for _, want := range []string{
		"FROM live_fence_keys",
		"live_fence_keys.conflict_domain = base.conflict_domain",
		"live_fence_keys.ckey = base.ckey",
		"live_fence_keys.work_item_id <> base.work_item_id",
		"AS not_live_fenced",
	} {
		if !strings.Contains(repsRankedBody, want) {
			t.Fatalf("reps_ranked CTE missing live-fence peer exclusion %q (#12876):\n%s", want, repsRankedBody)
		}
	}
	repsBody := cteBody(query, "reps AS MATERIALIZED (", "source_heads AS MATERIALIZED (")
	wantPeerExpr := "CASE WHEN fair_same_rn = 1 AND projector_ok AND semantic_ok AND not_live_fenced THEN 1 ELSE 0 END"
	if got := strings.Count(repsBody, wantPeerExpr); got != 3 {
		t.Fatalf("reps CTE peer_flag/reducer_domain_fair_rank not_live_fenced expression count = %d, want 3:\n%s", got, repsBody)
	}
}
