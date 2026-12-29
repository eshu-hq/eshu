// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

// Cross-generation fencing live proof (#13556 Finding F1) for
// observability_assets_current. Invoked only from the already-enrolled
// TestObservabilityAssetsStoreLiveRoundTripReplayAndFencing so scheduled CI
// runs it. Active generation stays unset, so the SQL generation-aware fence
// (upsert, deleteTombstonesSQL, prune) is what every assertion exercises.

func gfObsAsset(id string, token int64, observed time.Time, title string) observabilityassets.Asset {
	return observabilityassets.Asset{
		AssetID: id, AssetKind: "dashboard", Provider: "grafana",
		Title: title, Name: title, FencingToken: token, ObservedAt: observed,
	}
}

func gfObsWrite(scope, gen string, token int64, watermark time.Time, complete bool, assets ...observabilityassets.Asset) observabilityassets.GenerationWrite {
	return observabilityassets.GenerationWrite{
		ScopeID: scope, GenerationID: gen, Complete: complete,
		FencingToken: token, HasFencingToken: true, PruneWatermark: watermark,
		Assets: assets,
	}
}

func gfObsRead(ctx context.Context, t *testing.T, db *sql.DB, scope, id string) (gen string, token int64, title string, ok bool) {
	t.Helper()
	err := db.QueryRowContext(ctx,
		`SELECT generation_id, fencing_token, title FROM observability_assets_current WHERE scope_id = $1 AND asset_id = $2`,
		scope, id).Scan(&gen, &token, &title)
	if err == sql.ErrNoRows {
		return "", 0, "", false
	}
	if err != nil {
		t.Fatalf("read observability asset %s: %v", id, err)
	}
	return gen, token, title, true
}

func gfObsMustReplace(ctx context.Context, t *testing.T, store *observabilityassets.Store, write observabilityassets.GenerationWrite) observabilityassets.WriteResult {
	t.Helper()
	res, err := store.ReplaceScopeGeneration(ctx, write)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration(%s): %v", write.GenerationID, err)
	}
	return res
}

func runObservabilityGenerationFenceLive(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})
	const scope = "obs:grafana:gf-1"
	t1 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	seedObservabilityScope(ctx, t, db, scope, "gf-gen-1", "", t1)
	seedObservabilityScope(ctx, t, db, scope, "gf-gen-2", "", t2)

	res := gfObsMustReplace(ctx, t, store, gfObsWrite(scope, "gf-gen-1", 2, t1, false,
		gfObsAsset("keep", 2, t1, "keep-gen1"), gfObsAsset("drop", 2, t1, "drop-gen1"),
		gfObsAsset("tomb-old", 2, t1, "tomb-old")))
	if res.Upserted != 3 {
		t.Fatalf("gf gen-1 seed = %+v, want 3 upserted", res)
	}
	gfObsMustReplace(ctx, t, store, gfObsWrite(scope, "gf-gen-2", 1, t2, false,
		gfObsAsset("tomb-new", 1, t2, "tomb-new")))

	// gen-2/token1/t2 overwrites keep and prunes both absent gen-1 rows
	// (tomb-new survives: it belongs to gf-gen-2 at t2, not outranked).
	res = gfObsMustReplace(ctx, t, store, gfObsWrite(scope, "gf-gen-2", 1, t2, true,
		gfObsAsset("keep", 1, t2, "keep-gen2"), gfObsAsset("tomb-new", 1, t2, "tomb-new")))
	if res.Superseded || res.Upserted != 2 || res.Pruned != 2 || res.PruneStatus != observabilityassets.PruneStatusApplied {
		t.Fatalf("gf gen-2 complete = %+v, want upserted=2 pruned=2 applied", res)
	}
	if gen, tok, title, ok := gfObsRead(ctx, t, db, scope, "keep"); !ok || gen != "gf-gen-2" || tok != 1 || title != "keep-gen2" {
		t.Fatalf("gf keep after gen-2 = gen=%q tok=%d title=%q ok=%v", gen, tok, title, ok)
	}
	if _, _, _, ok := gfObsRead(ctx, t, db, scope, "drop"); ok {
		t.Fatalf("gf drop row survived gen-2 prune")
	}

	// Late gen-1/token3/t1 retry cannot overwrite or prune gen-2 rows.
	res = gfObsMustReplace(ctx, t, store, gfObsWrite(scope, "gf-gen-1", 3, t1, true,
		gfObsAsset("keep", 3, t1, "keep-stale")))
	if res.Superseded || res.Upserted != 0 || res.StaleSkipped != 1 || res.Pruned != 0 {
		t.Fatalf("gf late gen-1 retry = %+v, want stale=1 pruned=0 not superseded", res)
	}
	if gen, tok, title, ok := gfObsRead(ctx, t, db, scope, "keep"); !ok || gen != "gf-gen-2" || tok != 1 || title != "keep-gen2" {
		t.Fatalf("gf keep after late retry = gen=%q tok=%d title=%q ok=%v", gen, tok, title, ok)
	}
	if _, _, _, ok := gfObsRead(ctx, t, db, scope, "tomb-new"); !ok {
		t.Fatalf("gf late retry pruned tomb-new")
	}

	// Tombstones live: re-seed a gen-1 victim, delete it with gen-2/token1/t2,
	// then prove a stale gen-1/token3/t1 tombstone spares tomb-new.
	gfObsMustReplace(ctx, t, store, gfObsWrite(scope, "gf-gen-1", 2, t1, false,
		gfObsAsset("tomb-old", 2, t1, "tomb-old")))
	del := gfObsWrite(scope, "gf-gen-2", 1, t2, false)
	del.Deletions = []observabilityassets.Deletion{{AssetID: "tomb-old", FencingToken: 1, ObservedAt: t2}}
	if res := gfObsMustReplace(ctx, t, store, del); res.Deleted != 1 {
		t.Fatalf("gf gen-2 tombstone = %+v, want 1 deleted", res)
	}
	del = gfObsWrite(scope, "gf-gen-1", 3, t1, false)
	del.Deletions = []observabilityassets.Deletion{{AssetID: "tomb-new", FencingToken: 3, ObservedAt: t1}}
	if res := gfObsMustReplace(ctx, t, store, del); res.Superseded || res.Deleted != 0 {
		t.Fatalf("gf stale gen-1 tombstone = %+v, want 0 deleted not superseded", res)
	}
	if _, _, _, ok := gfObsRead(ctx, t, db, scope, "tomb-old"); ok {
		t.Fatalf("gf tomb-old survived gen-2 tombstone")
	}
	if _, _, _, ok := gfObsRead(ctx, t, db, scope, "tomb-new"); !ok {
		t.Fatalf("gf tomb-new deleted by stale tombstone")
	}

	// Same-generation skew: gen-2/token2 at t2-1s beats gen-2/token1 at t2.
	res = gfObsMustReplace(ctx, t, store, gfObsWrite(scope, "gf-gen-2", 2, t2, false,
		gfObsAsset("keep", 2, t2.Add(-time.Second), "keep-skew")))
	if res.Upserted != 1 {
		t.Fatalf("gf same-gen skew = %+v, want 1 upserted", res)
	}
	if gen, tok, title, ok := gfObsRead(ctx, t, db, scope, "keep"); !ok || gen != "gf-gen-2" || tok != 2 || title != "keep-skew" {
		t.Fatalf("gf keep after skew = gen=%q tok=%d title=%q ok=%v", gen, tok, title, ok)
	}
}
