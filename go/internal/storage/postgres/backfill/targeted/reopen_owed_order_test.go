// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// owedOrderStore is a reopen-only Store over tx that records, in order, every
// in-flight replay flag, reopen, and owed clear (domain and partitions) the
// reopen sends.
func owedOrderStore(tx *reopenProofTx, events *[]string, clearErr error) Store {
	return Store{
		Backfill:           backfill.Store{Beginner: &reopenProofBeginner{tx: tx}},
		Queries:            ProductionQueries,
		CorrelationDomains: []string{"correlation-a"},
		GateReopen: func(_ context.Context, _ string, items []WorkItem, skip map[backfill.ScopeGenerationPartition]struct{}) ([]string, int) {
			var ids []string
			n := 0
			for _, item := range items {
				if _, ok := skip[item.Partition]; ok {
					n++
					continue
				}
				ids = append(ids, item.WorkItemID)
			}
			return ids, n
		},
		ReopenSucceeded: func(_ context.Context, _ db.Transaction, id string) (bool, error) {
			*events = append(*events, "reopen "+id)
			return true, nil
		},
		ClearReopenOwed: func(_ context.Context, got db.Transaction, domain string, partitions []backfill.ScopeGenerationPartition) error {
			if got != tx {
				return errors.New("owed clear received a different transaction")
			}
			*events = append(*events, fmt.Sprintf("clear %s %v", domain, partitions))
			return clearErr
		},
		FlagInFlightReplay: func(_ context.Context, got db.Transaction, domain string, partitions []backfill.ScopeGenerationPartition) (int64, error) {
			if got != tx {
				return 0, errors.New("in-flight replay flag received a different transaction")
			}
			*events = append(*events, fmt.Sprintf("flag %s %v", domain, partitions))
			return 0, nil
		},
	}
}

func owedOrderTx() *reopenProofTx {
	return &reopenProofTx{responses: []*reopenProofRows{
		{data: [][]string{{"wi-dm-a", "scope-a", "gen-a"}, {"wi-dm-b", "scope-b", "gen-b"}}},
		{data: [][]string{{"wi-ci-b", "scope-b", "gen-b"}}},
		{data: [][]string{{"wi-corr"}}},
	}}
}

// TestTargetedReopenClearsOwedAfterEachDomainsItems pins the #11728 family 1b
// reopen order: per relationship domain, the in-flight replay flag (#12724)
// and the fact_work_items reopens first, and then one owed delete, both over
// the affected partitions the memo gate did not gate out, sorted; never an
// owed statement or flag for a correlation domain.
func TestTargetedReopenClearsOwedAfterEachDomainsItems(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{{ScopeID: "scope-b", GenerationID: "gen-b"}, {ScopeID: "scope-a", GenerationID: "gen-a"}}
	skipped := map[backfill.ScopeGenerationPartition]struct{}{{ScopeID: "scope-a", GenerationID: "gen-a"}: {}}
	tx := owedOrderTx()
	var events []string
	if _, err := owedOrderStore(tx, &events, nil).ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, skipped); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"flag deployment_mapping [{scope-b gen-b}]", "reopen wi-dm-b", "clear deployment_mapping [{scope-b gen-b}]",
		"flag code_import_repo_edge [{scope-b gen-b}]", "reopen wi-ci-b", "clear code_import_repo_edge [{scope-b gen-b}]",
		"reopen wi-corr",
	}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("events = %v (committed=%t), want %v", events, tx.committed, want)
	}

	// A nil skip-set (memo gate failed) reopens and clears every affected
	// partition, in primary-key order.
	tx = owedOrderTx()
	events = nil
	if _, err := owedOrderStore(tx, &events, nil).ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, nil); err != nil {
		t.Fatal(err)
	}
	if got := events[0]; got != "flag deployment_mapping [{scope-a gen-a} {scope-b gen-b}]" {
		t.Fatalf("nil skip-set flag = %q, want every affected partition sorted (events=%v)", got, events)
	}
	if got := events[3]; got != "clear deployment_mapping [{scope-a gen-a} {scope-b gen-b}]" {
		t.Fatalf("nil skip-set clear = %q, want every affected partition sorted (events=%v)", got, events)
	}
}

// TestTargetedReopenOwedClearFailureRollsBack pins that a failed owed delete
// fails the reopen transaction: nothing commits, so the replay and its debt
// stay together.
func TestTargetedReopenOwedClearFailureRollsBack(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{{ScopeID: "scope-b", GenerationID: "gen-b"}}
	tx := owedOrderTx()
	var events []string
	_, err := owedOrderStore(tx, &events, errors.New("boom")).ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, nil)
	if err == nil || tx.committed || !tx.rolledBack {
		t.Fatalf("err=%v committed=%t rolledBack=%t, want the clear error and a rollback", err, tx.committed, tx.rolledBack)
	}
}
