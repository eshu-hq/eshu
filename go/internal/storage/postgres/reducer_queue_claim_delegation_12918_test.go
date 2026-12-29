// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestReducerQueueClaimDelegatesToClaimBatch pins #12918 PR1: the
// single-item Claim path runs the batch claim statement with limit 1, so
// there is no second claim SQL to drift from the batch gates.
func TestReducerQueueClaimDelegatesToClaimBatch(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: nil}}}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "test-owner",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	_, claimed, err := queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if claimed {
		t.Fatal("Claim() claimed = true, want false from empty rows")
	}
	if len(db.queries) == 0 {
		t.Fatal("Claim() ran no query")
	}
	got := db.queries[len(db.queries)-1]
	if got.query != claimReducerWorkBatchQuery {
		t.Fatalf("Claim() query is not claimReducerWorkBatchQuery:\n%s", got.query)
	}
	if len(got.args) == 0 {
		t.Fatal("Claim() batch query carried no args")
	}
	if limit, ok := got.args[len(got.args)-1].(int); !ok || limit != 1 {
		t.Fatalf("Claim() batch limit arg = %v, want 1", got.args[len(got.args)-1])
	}
}

// TestClaimBatchQueryHasNoDeadNornicDBClaimSQL pins #12918 PR1: the batch
// claim and its funnel carry no NornicDB drain or semantic-cap CTEs and no
// unused readiness-requirements values list.
func TestClaimBatchQueryHasNoDeadNornicDBClaimSQL(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"batch":  claimReducerWorkBatchQuery,
		"funnel": reducerClaimBatchFunnelQuery,
	} {
		for _, dead := range []string{
			"projector_live_scopes",
			"semantic_scalars",
			"semantic_ranked",
			"reducer_claim_readiness_requirements",
		} {
			if strings.Contains(query, dead) {
				t.Fatalf("%s query still contains dead fragment %q:\n%s", name, dead, query)
			}
		}
		if !strings.Contains(query, "reducer_claim_readiness_domains") {
			t.Fatalf("%s query lost the live readiness domains CTE:\n%s", name, query)
		}
		if !strings.Contains(query, "domain_readiness_gates") {
			t.Fatalf("%s query lost the materialized readiness probe:\n%s", name, query)
		}
	}
}

// TestClaimBatchReservedSearchDocGuardRequiresLimitAboveOne pins the #12918
// limit=1 priority-inversion guard: when Claim delegates to ClaimBatch(ctx, 1),
// locked_search_doc_reserved must not preempt priority-0 work ahead of
// locked_rest.
func TestClaimBatchReservedSearchDocGuardRequiresLimitAboveOne(t *testing.T) {
	t.Parallel()

	arm := reducerClaimBatchReservedArmCTE()
	if !strings.Contains(arm, "AND $5 > 1") {
		t.Fatalf("locked_search_doc_reserved missing limit > 1 guard:\n%s", arm)
	}
}

// TestReducerQueueHasNoDeadNornicDBFields pins that retired no-op NornicDB
// claim-gating struct fields stay removed from ReducerQueue.
func TestReducerQueueHasNoDeadNornicDBFields(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeFor[ReducerQueue]()
	for _, retired := range []string{
		"RequireProjectorDrainBeforeClaim",
		"ExpectedSourceLocalProjectors",
		"SemanticEntityClaimLimit",
	} {
		if _, ok := typ.FieldByName(retired); ok {
			t.Fatalf("ReducerQueue still has retired field %s", retired)
		}
	}
}
