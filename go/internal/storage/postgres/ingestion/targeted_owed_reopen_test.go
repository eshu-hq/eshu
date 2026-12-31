// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

// #11728 family 1b, root half: the partition-scoped (targeted) pass owes its
// replays through the whole pass's owed seam, and the whole pass's bounded
// wave is what replays them. A targeted owed row for a partition the
// targeted pass already published a memo for is exactly the case the memo
// gate would otherwise skip for good. These tests run the real targeted and
// whole passes in sequence over one stateful twoPassDB.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// newTargetedTwoPassDB is a twoPassDB that also answers the statements only
// the targeted pass sends: its bounded repository reads, the catalog guard,
// the anchor-scoped inbound load, its partition-scoped reopen listings, and
// the backward-evidence phase read (every phase reads as committed, so the
// closure promotes nothing).
func newTargetedTwoPassDB() *twoPassDB {
	database := newTwoPassDB()
	q := targetedProductionQueries()
	database.preQuery = func(query string, args []any) (db.Rows, bool) {
		switch {
		case strings.HasPrefix(query, "SELECT repo_id, scope_id, generation_id\nFROM (\n"):
			scopes, _ := args[0].(array.StringArray)
			wanted := map[string]bool{}
			for _, scopeID := range scopes {
				wanted[scopeID] = true
			}
			var rows [][]any
			for i := 0; i < twoPassPartitions; i++ {
				if wanted[twoPassScope(i)] {
					rows = append(rows, []any{twoPassRepo(i), twoPassScope(i), twoPassGen(i)})
				}
			}
			return &queueFakeRows{rows: rows}, true
		case strings.Contains(query, "AND repo_id = ANY($1)"):
			ids, _ := args[0].(array.StringArray)
			wanted := map[string]bool{}
			for _, id := range ids {
				wanted[id] = true
			}
			var rows [][]any
			for i := 0; i < twoPassPartitions; i++ {
				if wanted[twoPassRepo(i)] {
					rows = append(rows, []any{twoPassRepo(i), twoPassScope(i), twoPassGen(i)})
				}
			}
			return &queueFakeRows{rows: rows}, true
		case query == targeted.CatalogBaselineQuery:
			return &queueFakeRows{rows: [][]any{{true, false}}}, true
		case query == backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery:
			return &queueFakeRows{}, true
		case query == backfill.ListKeyedCatalogAnchorCandidateKeysQuery:
			rows := make([][]any, 0, twoPassPartitions)
			for i := 0; i < twoPassPartitions; i++ {
				rows = append(rows, []any{twoPassScope(i), twoPassGen(i), fmt.Sprintf("fact-%02d", i)})
			}
			return &queueFakeRows{rows: rows}, true
		case query == backfill.HydratePartitionRelationshipFactRecordsQuery:
			ids, _ := args[0].(array.StringArray)
			wanted := make(map[string]bool, len(ids))
			for _, id := range ids {
				wanted[id] = true
			}
			rows := make([][]any, 0, len(ids))
			for i := 0; i < twoPassPartitions; i++ {
				if wanted[fmt.Sprintf("fact-%02d", i)] {
					rows = append(rows, twoPassFactRow(i))
				}
			}
			return &queueFakeRows{rows: rows}, true
		case query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
			query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery:
			rows := make([][]any, 0, twoPassPartitions)
			for i := 0; i < twoPassPartitions; i++ {
				rows = append(rows, twoPassFactRow(i))
			}
			return &queueFakeRows{rows: rows}, true
		case query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
			query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery,
			query == q.Correlation, query == q.DeployableUnit, query == q.WorkloadMaterialization,
			query == q.ServiceCatalogCorrelation, query == q.AWSCloudRuntimeDrift, query == q.ContainerImageIdentity,
			query == q.KubernetesCorrelationMaterialization, query == q.KubernetesTopologyMaterialization:
			return &queueFakeRows{}, true
		case query == q.DeploymentMapping:
			return twoPassPartitionListing("wi-dm-%02d", args), true
		case query == q.CodeImportRepoEdge:
			return twoPassPartitionListing("wi-ci-%02d", args), true
		case query == lookupGraphProjectionPhaseStateSQL:
			return &queueFakeRows{rows: [][]any{{true}}}, true
		}
		return nil, false
	}
	return database
}

// twoPassPartitionListing is twoPassListing restricted to the (scope_id,
// generation_id) pairs in args[0] and args[1].
func twoPassPartitionListing(idFormat string, args []any) *queueFakeRows {
	scopes, _ := args[0].(array.StringArray)
	generations, _ := args[1].(array.StringArray)
	var rows [][]any
	for k := range scopes {
		for i := 0; i < twoPassPartitions; i++ {
			if twoPassScope(i) == scopes[k] && twoPassGen(i) == generations[k] {
				rows = append(rows, []any{fmt.Sprintf(idFormat, i), scopes[k], generations[k]})
			}
		}
	}
	return &queueFakeRows{rows: rows}
}

// runTargetedTwoPass runs a targeted pass over owed partition 0 as pass n.
func runTargetedTwoPass(t *testing.T, store IngestionStore, database *twoPassDB, n int, wantErr bool, logs *logging.Buffer) {
	t.Helper()
	database.setPass(n)
	owed := []OwedPartition{{ScopeID: twoPassScope(0), GenerationID: twoPassGen(0)}}
	_, err := store.RunDeferredRelationshipMaintenanceForPartitions(context.Background(), nil, nil, owed)
	if wantErr && err == nil {
		t.Fatalf("targeted pass %d error = nil, want the injected failure\nlogs:\n%s", n, logs.String())
	}
	if !wantErr && err != nil {
		t.Fatalf("targeted pass %d error = %v\nunknown=%v\nlogs:\n%s", n, err, database.unknown, logs.String())
	}
}

// TestWholeWaveReplaysTargetedOwedMemoHitPartition: a targeted pass publishes
// partition 0's memo and then fails its reopen. Every later whole pass sees
// partition 0 as a memo hit with no new evidence. Only the targeted pass's
// owed rows make the whole wave replay it, and the owed set then drains.
func TestWholeWaveReplaysTargetedOwedMemoHitPartition(t *testing.T) {
	logs := captureTwoPassLogs(t)
	database := newTargetedTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }

	database.failReopenExecPass = 1
	runTargetedTwoPass(t, store, database, 1, true, logs)
	if _, ok := database.memo[twoPassPartitionKey(0)]; !ok {
		t.Fatalf("targeted pass 1 published no memo for partition 0; the window never opened\nlogs:\n%s", logs.String())
	}
	if len(database.reopened[1]) != 0 {
		t.Fatalf("failed targeted pass 1 committed %d reopens, want 0", len(database.reopened[1]))
	}
	assertReplayedWithin(t, store, database, 2, 5, []int{0}, nil, logs)
}

// TestWholePassAfterTargetedSuccessReplaysNoOwed is the replay-cost guard: a
// successful targeted pass clears the owed rows it wrote, so the next whole
// pass replays no targeted debt (owed_replayed=0 in both domains).
func TestWholePassAfterTargetedSuccessReplaysNoOwed(t *testing.T) {
	logs := captureTwoPassLogs(t)
	database := newTargetedTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }

	runTargetedTwoPass(t, store, database, 1, false, logs)
	if got := len(database.owed); got != 0 {
		t.Fatalf("owed rows after a successful targeted pass = %d, want 0", got)
	}
	database.drain()
	offset := logs.Len()
	runTwoPass(t, store, database, 2, false, logs)
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if got := owedReplayedSince(logs, offset)[domain]; got != "0" {
			t.Fatalf("whole pass after a clean targeted pass: %s owed_replayed = %q, want 0\nlogs:\n%s", domain, got, logs.String()[offset:])
		}
	}
}

// TestTargetedStoreWiresTheOwedSeam pins the #11728 family 1b wiring: the
// targeted store records owed rows through the whole pass's seam and clears
// them in its reopen transaction, while the shared backfillStore() it copies
// stays without the seam for bootstrap-index.
func TestTargetedStoreWiresTheOwedSeam(t *testing.T) {
	store := NewIngestionStore(newTwoPassDB())
	child := store.TargetedStore()
	if child.Backfill.RecordReopenOwed == nil || child.ClearReopenOwed == nil {
		t.Fatalf("targetedStore() RecordReopenOwed set=%t ClearReopenOwed set=%t, want both",
			child.Backfill.RecordReopenOwed != nil, child.ClearReopenOwed != nil)
	}
	if store.BackfillStore().RecordReopenOwed != nil {
		t.Fatal("targetedStore() leaked RecordReopenOwed into the shared backfillStore()")
	}
}
