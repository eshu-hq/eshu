// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

var liveT0 = time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)

func liveItem(gen string, token int64, observed time.Time, id, key, status string) readmodel.WorkItem {
	updated := observed.Add(-time.Minute)
	return readmodel.WorkItem{
		Fence:       fenced.Fence{GenerationID: gen, Token: token, ObservedAt: observed},
		Key:         readmodel.Key{Provider: "jira", ProviderWorkItemID: id},
		WorkItemKey: key,
		FactID:      "fact-" + id,
		ProjectKey:  "PROJ",
		IssueType:   "Bug",
		Status:      status,
		Summary:     "summary " + key,
		Labels:      []string{"backend"},
		UpdatedAt:   &updated,
	}
}

// TestLiveWorkItemsReplayNewerGenerationAndSupersede proves migration 501's
// work_items_current against live PostgreSQL: an upsert lands, an identical
// replay converges, a newer generation replaces the row without pruning the
// issues it did not carry (the Jira collector is incremental), and a late
// retry of the older generation is superseded and changes nothing.
func TestLiveWorkItemsReplayNewerGenerationAndSupersede(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	const scope = "jira:site-1"
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", liveT0)
	gen1 := readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Items: []readmodel.WorkItem{
		liveItem("gen-1", 1, liveT0, "10001", "PROJ-1", "To Do"),
		liveItem("gen-1", 1, liveT0, "10002", "PROJ-2", "To Do"),
	}}
	res, err := store.Upsert(ctx, gen1)
	if err != nil {
		t.Fatalf("gen-1 Upsert: %v", err)
	}
	if res.Upserted != 2 || res.Superseded {
		t.Fatalf("gen-1 result = %+v, want 2 upserted", res)
	}
	first := tableSnapshot(ctx, t, db, scope)
	if _, err := store.Upsert(ctx, gen1); err != nil {
		t.Fatalf("gen-1 replay: %v", err)
	}
	if replay := tableSnapshot(ctx, t, db, scope); !slices.Equal(first, replay) {
		t.Fatalf("identical replay changed rows:\nfirst  %v\nreplay %v", first, replay)
	}

	t1 := liveT0.Add(time.Hour)
	seedScope(ctx, t, db, scope, "gen-2", "gen-2", t1)
	res, err = store.Upsert(ctx, readmodel.Write{ScopeID: scope, GenerationID: "gen-2", Items: []readmodel.WorkItem{
		liveItem("gen-2", 1, t1, "10001", "PROJ-1", "Done"),
	}})
	if err != nil {
		t.Fatalf("gen-2 Upsert: %v", err)
	}
	if res.Upserted != 1 {
		t.Fatalf("gen-2 result = %+v, want 1 upserted", res)
	}
	rows := tableSnapshot(ctx, t, db, scope)
	if len(rows) != 2 {
		t.Fatalf("rows after gen-2 = %d, want 2 (an incremental generation never prunes)", len(rows))
	}
	statuses := map[any]any{}
	for _, line := range rows {
		statuses[rowField(t, line, "work_item_key")] = rowField(t, line, "status")
	}
	if statuses["PROJ-1"] != "Done" || statuses["PROJ-2"] != "To Do" {
		t.Fatalf("statuses = %v, want PROJ-1 Done and PROJ-2 To Do", statuses)
	}

	res, err = store.Upsert(ctx, gen1)
	if err != nil {
		t.Fatalf("late gen-1 retry: %v", err)
	}
	if !res.Superseded {
		t.Fatalf("late gen-1 retry result = %+v, want Superseded", res)
	}
	if after := tableSnapshot(ctx, t, db, scope); !slices.Equal(rows, after) {
		t.Fatalf("superseded retry changed rows:\nbefore %v\nafter  %v", rows, after)
	}
}

// TestLiveWorkItemsTombstoneAndStaleToken proves a tombstone deletes its
// issue under the fence and a lower fencing token in the same generation never
// regresses a row.
func TestLiveWorkItemsTombstoneAndStaleToken(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	const scope = "jira:site-2"
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", liveT0)
	if _, err := store.Upsert(ctx, readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Items: []readmodel.WorkItem{
		liveItem("gen-1", 5, liveT0, "10001", "PROJ-1", "In Progress"),
		liveItem("gen-1", 5, liveT0, "10002", "PROJ-2", "In Progress"),
	}}); err != nil {
		t.Fatalf("seed Upsert: %v", err)
	}
	res, err := store.Upsert(ctx, readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Items: []readmodel.WorkItem{
		liveItem("gen-1", 3, liveT0, "10001", "PROJ-1", "Stale"),
	}})
	if err != nil {
		t.Fatalf("stale Upsert: %v", err)
	}
	if res.StaleSkipped != 1 || res.Upserted != 0 {
		t.Fatalf("stale result = %+v, want 1 stale skipped", res)
	}
	tomb := readmodel.Deletion{
		Fence: fenced.Fence{GenerationID: "gen-1", Token: 6, ObservedAt: liveT0},
		Key:   readmodel.Key{Provider: "jira", ProviderWorkItemID: "10002"},
	}
	res, err = store.Upsert(ctx, readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Deletions: []readmodel.Deletion{tomb}})
	if err != nil {
		t.Fatalf("tombstone Upsert: %v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("tombstone result = %+v, want 1 deleted", res)
	}
	rows := tableSnapshot(ctx, t, db, scope)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1: %v", len(rows), rows)
	}
	if got := rowField(t, rows[0], "status"); got != "In Progress" {
		t.Fatalf("status = %v, want In Progress (stale token must not regress the row)", got)
	}
}

// TestLiveWorkItemsConcurrentSameScopeWriters races two writers of one scope
// generation with different fencing tokens. The scope advisory lock
// serializes them with no deadlock, and the higher token wins in either
// commit order.
func TestLiveWorkItemsConcurrentSameScopeWriters(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	const scope = "jira:site-3"
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", liveT0)
	for round := range 10 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, token := range []int64{int64(2*round + 1), int64(2*round + 2)} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = store.Upsert(ctx, readmodel.Write{
					ScopeID: scope, GenerationID: "gen-1",
					Items: []readmodel.WorkItem{liveItem("gen-1", token, liveT0, "10001", "PROJ-1", "To Do")},
				})
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d concurrent Upsert: %v", round, err)
			}
		}
		rows := tableSnapshot(ctx, t, db, scope)
		if len(rows) != 1 {
			t.Fatalf("round %d rows = %d, want 1", round, len(rows))
		}
		if got := rowField(t, rows[0], "fencing_token"); got != float64(2*round+2) {
			t.Fatalf("round %d fencing_token = %v, want %d", round, got, 2*round+2)
		}
	}
}
