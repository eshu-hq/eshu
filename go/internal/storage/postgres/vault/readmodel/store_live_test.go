// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

var liveT0 = time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)

func liveEntry(gen string, token int64, observed time.Time, kind readmodel.EntityKind, key, policy string) readmodel.Entry {
	return readmodel.Entry{
		Fence:          fenced.Fence{GenerationID: gen, Token: token, ObservedAt: observed},
		Key:            readmodel.Key{EntityKind: kind, EntityKey: key},
		FactID:         "fact-" + key,
		VaultClusterID: "cluster-1",
		Namespace:      "root",
		PolicyName:     policy,
		Capabilities:   []string{"read"},
	}
}

func liveSnapshot(gen string, token int64, observed time.Time) *fenced.Fence {
	return &fenced.Fence{GenerationID: gen, Token: token, ObservedAt: observed}
}

// TestLiveVaultInventoryReplayPruneAndSupersede proves migration 501's
// vault_inventory_current against live PostgreSQL: a complete snapshot
// upserts, an identical replay converges, the next complete generation prunes
// the objects it no longer lists, and a late retry of the older generation is
// superseded and changes nothing.
func TestLiveVaultInventoryReplayPruneAndSupersede(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	const scope = "vault:cluster-1"
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", liveT0)
	gen1 := readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Snapshot: liveSnapshot("gen-1", 1, liveT0), Entries: []readmodel.Entry{
		liveEntry("gen-1", 1, liveT0, readmodel.KindACLPolicy, "policy:admin", "admin"),
		liveEntry("gen-1", 1, liveT0, readmodel.KindACLPolicy, "policy:reader", "reader"),
		liveEntry("gen-1", 1, liveT0, readmodel.KindIdentityGroup, "group:ops", ""),
	}}
	res, err := store.Replace(ctx, gen1)
	if err != nil {
		t.Fatalf("gen-1 Replace: %v", err)
	}
	if res.Upserted != 3 || res.Pruned != 0 || res.Superseded {
		t.Fatalf("gen-1 result = %+v, want 3 upserted, 0 pruned", res)
	}
	first := tableSnapshot(ctx, t, db, scope)
	if _, err := store.Replace(ctx, gen1); err != nil {
		t.Fatalf("gen-1 replay: %v", err)
	}
	if replay := tableSnapshot(ctx, t, db, scope); !slices.Equal(first, replay) {
		t.Fatalf("identical replay changed rows:\nfirst  %v\nreplay %v", first, replay)
	}

	t1 := liveT0.Add(time.Hour)
	seedScope(ctx, t, db, scope, "gen-2", "gen-2", t1)
	gen2 := readmodel.Write{ScopeID: scope, GenerationID: "gen-2", Snapshot: liveSnapshot("gen-2", 1, t1), Entries: []readmodel.Entry{
		liveEntry("gen-2", 1, t1, readmodel.KindACLPolicy, "policy:admin", "admin"),
		liveEntry("gen-2", 1, t1, readmodel.KindIdentityGroup, "group:ops", ""),
	}}
	res, err = store.Replace(ctx, gen2)
	if err != nil {
		t.Fatalf("gen-2 Replace: %v", err)
	}
	if res.Upserted != 2 || res.Pruned != 1 {
		t.Fatalf("gen-2 result = %+v, want 2 upserted, 1 pruned", res)
	}
	rows := tableSnapshot(ctx, t, db, scope)
	if len(rows) != 2 {
		t.Fatalf("rows after gen-2 = %d, want 2", len(rows))
	}
	res, err = store.Replace(ctx, gen1)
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

// TestLiveVaultInventoryPartialTombstoneAndStaleToken proves a partial
// generation never prunes, a tombstone deletes its object under the fence,
// and a lower fencing token in the same generation never regresses a row.
func TestLiveVaultInventoryPartialTombstoneAndStaleToken(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	const scope = "vault:cluster-2"
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", liveT0)
	a := liveEntry("gen-1", 5, liveT0, readmodel.KindACLPolicy, "policy:admin", "admin")
	b := liveEntry("gen-1", 5, liveT0, readmodel.KindACLPolicy, "policy:reader", "reader")
	if _, err := store.Replace(ctx, readmodel.Write{
		ScopeID: scope, GenerationID: "gen-1",
		Snapshot: liveSnapshot("gen-1", 5, liveT0), Entries: []readmodel.Entry{a, b},
	}); err != nil {
		t.Fatalf("seed Replace: %v", err)
	}
	stale := liveEntry("gen-1", 3, liveT0, readmodel.KindACLPolicy, "policy:admin", "stale-name")
	res, err := store.Replace(ctx, readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Entries: []readmodel.Entry{stale}})
	if err != nil {
		t.Fatalf("stale Replace: %v", err)
	}
	if res.StaleSkipped != 1 || res.Upserted != 0 || res.Pruned != 0 {
		t.Fatalf("stale result = %+v, want 1 stale skipped, nothing pruned", res)
	}
	tomb := readmodel.Deletion{Fence: fenced.Fence{GenerationID: "gen-1", Token: 6, ObservedAt: liveT0}, Key: b.Key}
	res, err = store.Replace(ctx, readmodel.Write{ScopeID: scope, GenerationID: "gen-1", Deletions: []readmodel.Deletion{tomb}})
	if err != nil {
		t.Fatalf("tombstone Replace: %v", err)
	}
	if res.Deleted != 1 || res.Pruned != 0 {
		t.Fatalf("tombstone result = %+v, want 1 deleted, 0 pruned", res)
	}
	rows := tableSnapshot(ctx, t, db, scope)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 (partial writes never prune): %v", len(rows), rows)
	}
	if got := rowField(t, rows[0], "policy_name"); got != "admin" {
		t.Fatalf("policy_name = %v, want admin (stale token must not regress the row)", got)
	}
}

// TestLiveVaultInventoryConcurrentSameScopeWriters races two writers of one
// scope generation with different fencing tokens. The scope advisory lock
// serializes them with no deadlock, and the higher token wins in either
// commit order.
func TestLiveVaultInventoryConcurrentSameScopeWriters(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	const scope = "vault:cluster-3"
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", liveT0)
	for round := range 10 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, token := range []int64{int64(2*round + 1), int64(2*round + 2)} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				write := readmodel.Write{
					ScopeID: scope, GenerationID: "gen-1", Snapshot: liveSnapshot("gen-1", token, liveT0),
					Entries: []readmodel.Entry{liveEntry("gen-1", token, liveT0, readmodel.KindACLPolicy, "policy:admin", "admin")},
				}
				_, errs[i] = store.Replace(ctx, write)
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d concurrent Replace: %v", round, err)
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
