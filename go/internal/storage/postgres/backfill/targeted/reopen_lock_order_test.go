// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// lockOrderTx answers the three listings of one targeted reopen in the order
// Postgres returns them: ORDER BY work.updated_at ASC, work.work_item_id ASC
// (backfill.ScopeReplayFloorBound). Each listing is seeded so its updated_at
// order is the reverse of its work item id order, which is the shape a real
// fleet produces whenever a lower id succeeded later.
func lockOrderTx() *reopenProofTx {
	return &reopenProofTx{responses: []*reopenProofRows{
		{data: [][]string{
			{"wi-dm-c", "scope-c", "gen-c"},
			{"wi-dm-b", "scope-b", "gen-b"},
			{"wi-dm-a", "scope-a", "gen-a"},
		}},
		{data: [][]string{
			{"wi-ci-b", "scope-b", "gen-b"},
			{"wi-ci-a", "scope-a", "gen-a"},
		}},
		{data: [][]string{{"wi-corr-b"}, {"wi-corr-a"}}},
	}}
}

// TestTargetedReopenLocksRelationshipItemsInWorkItemIDOrder pins the
// fact_work_items lock order of the targeted reopen transaction against the
// whole pass's (#11728 family 1b). The whole pass reopens each relationship
// domain's admitted items sorted by work item id
// (planMaintenanceReopenWave in the root ingestion_reopen_owed_wave.go), one
// single-row UPDATE per id, so its row locks are taken in id order. The
// targeted pass shares those rows, so it must update them in the same order:
// listing order (updated_at) against id order on two shared rows is a
// two-row lock cycle, 40P01. Each reopen call here is one UPDATE statement on
// the reopen transaction, so the event order is the statement order.
//
// The correlation domains are the opposite case: the whole pass reopens them
// in listing order (reopenCorrelationDomain in the root
// ingestion_reopen_correlation.go), and the targeted listing carries the same
// ORDER BY, so the targeted pass keeps listing order there. Sorting them by id
// would cross the whole pass's correlation updates instead.
func TestTargetedReopenLocksRelationshipItemsInWorkItemIDOrder(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-a"},
		{ScopeID: "scope-b", GenerationID: "gen-b"},
		{ScopeID: "scope-c", GenerationID: "gen-c"},
	}
	tx := lockOrderTx()
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ClearReopenOwed = nil
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"reopen wi-dm-a", "reopen wi-dm-b", "reopen wi-dm-c",
		"reopen wi-ci-a", "reopen wi-ci-b",
		"reopen wi-corr-b", "reopen wi-corr-a",
	}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("reopen statement order = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened["deployment_mapping"] != 3 || reopened["code_import_repo_edge"] != 2 || reopened["correlation-a"] != 2 {
		t.Fatalf("reopened counts = %v, want deployment_mapping=3 code_import_repo_edge=2 correlation-a=2", reopened)
	}
}
