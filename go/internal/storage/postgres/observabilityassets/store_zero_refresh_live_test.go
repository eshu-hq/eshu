// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

// zeroRefreshObsAssets builds count observed assets at token/observedAt.
func zeroRefreshObsAssets(count int, token int64, observedAt time.Time) []observabilityassets.Asset {
	assets := make([]observabilityassets.Asset, 0, count)
	for i := range count {
		assets = append(assets, observabilityassets.Asset{
			AssetID: fmt.Sprintf("dashboard:graf-1:dash-%03d", i), AssetKind: "dashboard",
			Provider: "grafana", SourceClass: "observed", SourceInstanceID: "graf-1",
			ProviderObjectUID: fmt.Sprintf("dash-%03d", i), Title: "Dash", Name: "Dash",
			FencingToken: token, ObservedAt: observedAt,
		})
	}
	return assets
}

// emptyCompleteObsWrite is the exact write the assets projector builds for a
// #12436 zero-refresh generation: no assets, complete, no fencing token, and
// no watermark, so the store derives both from the generation.
func emptyCompleteObsWrite(scopeID, generationID string) observabilityassets.GenerationWrite {
	return observabilityassets.GenerationWrite{ScopeID: scopeID, GenerationID: generationID, Complete: true}
}

func countObsRows(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM observability_assets_current WHERE scope_id = $1`, scopeID).Scan(&count); err != nil {
		t.Fatalf("count observability_assets_current: %v", err)
	}
	return count
}

// seedObsGenerationOne writes a complete gen-1 with rows and returns its time.
func seedObsGenerationOne(ctx context.Context, t *testing.T, db *sql.DB, store *observabilityassets.Store, scopeID string) time.Time {
	t.Helper()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	seedObservabilityScope(ctx, t, db, scopeID, scopeID+":gen-1", scopeID+":gen-1", t1)
	res, err := store.ReplaceScopeGeneration(ctx, observabilityassets.GenerationWrite{
		ScopeID: scopeID, GenerationID: scopeID + ":gen-1", Complete: true,
		FencingToken: 10, HasFencingToken: true, PruneWatermark: t1,
		Assets: zeroRefreshObsAssets(3, 10, t1),
	})
	if err != nil || res.Upserted != 3 {
		t.Fatalf("seed gen-1 = %+v, %v; want upserted=3", res, err)
	}
	return t1
}

// TestObservabilityAssetsStoreLiveZeroRefreshPrunes covers L1 (both fence
// sources), L3 (replay prunes nothing more), and L5 (ProbeScope flips and
// reports the replaced generation superseded)
// for #12436: an empty complete write on the active successor generation
// removes every row the prior generation left.
func TestObservabilityAssetsStoreLiveZeroRefreshPrunes(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})

	cases := []struct {
		name       string
		scopeID    string
		fence      bool
		wantSource string
	}{
		{name: "commit fence", scopeID: "obs:zero:fence", fence: true, wantSource: observabilityassets.PruneFenceSourceCommitFence},
		{name: "watermark only", scopeID: "obs:zero:watermark", fence: false, wantSource: observabilityassets.PruneFenceSourceWatermarkOnly},
	}
	for _, tc := range cases {
		t1 := seedObsGenerationOne(ctx, t, db, store, tc.scopeID)
		gen1 := tc.scopeID + ":gen-1"
		if probe, err := store.ProbeScope(ctx, tc.scopeID, gen1); err != nil || !probe.HasRows || probe.Superseded || probe.ActiveGenerationID != gen1 {
			t.Fatalf("%s: ProbeScope before prune = %+v, %v; want rows, active gen-1, not superseded", tc.name, probe, err)
		}
		t2 := t1.Add(5 * time.Minute)
		gen2 := tc.scopeID + ":gen-2"
		seedObservabilityScope(ctx, t, db, tc.scopeID, gen2, gen2, t2)
		if tc.fence {
			mustExecObsSQL(ctx, t, db, "commit fence", `
INSERT INTO generation_commit_fences (generation_id, work_item_id, scope_id, claim_id, fencing_token, commit_id, committed_at)
VALUES ($1, 'wi-gen-2', $2, 'claim-1', 20, 'commit-1', $3)`, gen2, tc.scopeID, t2)
		}
		res, err := store.ReplaceScopeGeneration(ctx, emptyCompleteObsWrite(tc.scopeID, gen2))
		if err != nil {
			t.Fatalf("%s: empty complete write error = %v", tc.name, err)
		}
		if res.Pruned != 3 || res.PruneStatus != observabilityassets.PruneStatusApplied || res.PruneFenceSource != tc.wantSource {
			t.Fatalf("%s: result = %+v, want pruned=3 applied %s", tc.name, res, tc.wantSource)
		}
		if got := countObsRows(ctx, t, db, tc.scopeID); got != 0 {
			t.Fatalf("%s: rows after prune = %d, want 0", tc.name, got)
		}
		if probe, err := store.ProbeScope(ctx, tc.scopeID, gen2); err != nil || probe.HasRows || probe.Superseded {
			t.Fatalf("%s: ProbeScope after prune = %+v, %v; want no rows, not superseded", tc.name, probe, err)
		}
		if probe, err := store.ProbeScope(ctx, tc.scopeID, gen1); err != nil || !probe.Superseded || probe.ActiveGenerationID != gen2 {
			t.Fatalf("%s: ProbeScope(gen-1) after gen-2 activated = %+v, %v; want superseded by gen-2", tc.name, probe, err)
		}
		replay, err := store.ReplaceScopeGeneration(ctx, emptyCompleteObsWrite(tc.scopeID, gen2))
		if err != nil || replay.Pruned != 0 || replay.PruneStatus != observabilityassets.PruneStatusApplied {
			t.Fatalf("%s: replay = %+v, %v; want pruned=0 applied", tc.name, replay, err)
		}
	}
}

// TestObservabilityAssetsStoreLiveZeroRefreshSupersededAndPartial covers L2
// (an empty write for a generation that is not active is superseded and
// keeps rows) and L6 (a Complete=false empty write, the delta shape, never
// prunes).
func TestObservabilityAssetsStoreLiveZeroRefreshSupersededAndPartial(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})

	superseded := "obs:zero:superseded"
	t1 := seedObsGenerationOne(ctx, t, db, store, superseded)
	seedObservabilityScope(ctx, t, db, superseded, superseded+":gen-3", superseded+":gen-3", t1.Add(10*time.Minute))
	res, err := store.ReplaceScopeGeneration(ctx, emptyCompleteObsWrite(superseded, superseded+":gen-2"))
	if err != nil || !res.Superseded || res.PruneStatus != observabilityassets.PruneStatusSuperseded {
		t.Fatalf("superseded write = %+v, %v; want Superseded", res, err)
	}
	if got := countObsRows(ctx, t, db, superseded); got != 3 {
		t.Fatalf("rows after superseded write = %d, want 3", got)
	}

	partial := "obs:zero:partial"
	t1 = seedObsGenerationOne(ctx, t, db, store, partial)
	seedObservabilityScope(ctx, t, db, partial, partial+":gen-2", partial+":gen-2", t1.Add(5*time.Minute))
	write := emptyCompleteObsWrite(partial, partial+":gen-2")
	write.Complete = false
	res, err = store.ReplaceScopeGeneration(ctx, write)
	if err != nil || res.Pruned != 0 || res.PruneStatus != observabilityassets.PruneStatusNotComplete {
		t.Fatalf("partial write = %+v, %v; want not_complete, pruned=0", res, err)
	}
	if got := countObsRows(ctx, t, db, partial); got != 3 {
		t.Fatalf("rows after partial write = %d, want 3", got)
	}
}

// TestObservabilityAssetsStoreLiveZeroRefreshConcurrent is L4: concurrent
// zero-refresh writes and a late superseded gen-1 replay on one scope
// serialize on the advisory lock, never deadlock, and converge on zero rows.
func TestObservabilityAssetsStoreLiveZeroRefreshConcurrent(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})
	db.SetMaxOpenConns(8)

	scopeID := "obs:zero:concurrent"
	t1 := seedObsGenerationOne(ctx, t, db, store, scopeID)
	gen2 := scopeID + ":gen-2"
	seedObservabilityScope(ctx, t, db, scopeID, gen2, gen2, t1.Add(5*time.Minute))
	staleReplay := observabilityassets.GenerationWrite{
		ScopeID: scopeID, GenerationID: scopeID + ":gen-1", Complete: true,
		FencingToken: 10, HasFencingToken: true, PruneWatermark: t1,
		Assets: zeroRefreshObsAssets(3, 10, t1),
	}

	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			write := emptyCompleteObsWrite(scopeID, gen2)
			if i%3 == 2 {
				write = staleReplay
			}
			if _, err := store.ReplaceScopeGeneration(runCtx, write); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent write error = %v", err)
	}
	if got := countObsRows(ctx, t, db, scopeID); got != 0 {
		t.Fatalf("rows after concurrent zero-refresh = %d, want 0", got)
	}
}

// TestObservabilityAssetsProbeScopePlanLive is L5's plan proof over a
// production-shaped table (200 scopes x 50 rows, each scope a 0.5% share):
// the zero-refresh probe for a populated scope and for an empty scope is an
// index-prefix probe on a scope_id-leading index (the primary key or
// observability_assets_current_scope_kind_browse_idx), never a sequential
// scan. A scope owning a large share of the table may legitimately plan an
// early-exit sequential scan for EXISTS; that case is bounded by table size
// and is not asserted here.
func TestObservabilityAssetsProbeScopePlanLive(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for s := range 200 {
		scopeID := fmt.Sprintf("obs:zero-plan:%03d", s)
		genID := fmt.Sprintf("gen-zero-plan-%03d", s)
		seedObservabilityScope(ctx, t, db, scopeID, genID, genID, now)
		if _, err := store.ReplaceScopeGeneration(ctx, observabilityassets.GenerationWrite{
			ScopeID: scopeID, GenerationID: genID, Complete: true,
			FencingToken: 10, HasFencingToken: true, Assets: zeroRefreshObsAssets(50, 10, now),
		}); err != nil {
			t.Fatalf("seed %s: %v", scopeID, err)
		}
	}
	seedObservabilityScope(ctx, t, db, "obs:zero-plan:empty", "gen-zero-plan-empty", "gen-zero-plan-empty", now)
	mustExecObsSQL(ctx, t, db, "analyze", `ANALYZE observability_assets_current`)
	mustExecObsSQL(ctx, t, db, "analyze scopes", `ANALYZE ingestion_scopes`)

	query := observabilityassets.ScopeProbeSQLForTest
	for _, scopeID := range []string{"obs:zero-plan:150", "obs:zero-plan:empty"} {
		plan := explainObsJSON(ctx, t, db, "scope_probe:"+scopeID, query, scopeID)
		assertObsUsesIndex(t, "scope_probe:"+scopeID, plan,
			"observability_assets_current_pkey", "observability_assets_current_scope_kind_browse_idx")
		assertObsNoSeqScan(t, "scope_probe:"+scopeID, plan)
		// The ingestion_scopes arm is a primary-key equality lookup. On this
		// 201-row fixture the planner may pick a few-page Seq Scan, so its
		// node is logged, not asserted.
		walkObsPlan(plan, func(node map[string]any) {
			if node["Relation Name"] == "ingestion_scopes" {
				t.Logf("scope_probe:%s ingestion_scopes node=%v index=%v", scopeID, node["Node Type"], node["Index Name"])
			}
		})
		walkObsPlan(plan, func(node map[string]any) {
			if name, _ := node["Index Name"].(string); name != "" {
				t.Logf("scope_probe:%s node=%v index=%s shared_hit_blocks=%v", scopeID, node["Node Type"], name, node["Shared Hit Blocks"])
			}
		})
	}
	if probe, err := store.ProbeScope(ctx, "obs:zero-plan:150", "gen-zero-plan-150"); err != nil || !probe.HasRows || probe.Superseded {
		t.Fatalf("ProbeScope(populated) = %+v, %v; want rows, not superseded", probe, err)
	}
	if probe, err := store.ProbeScope(ctx, "obs:zero-plan:empty", "gen-zero-plan-empty"); err != nil || probe.HasRows || probe.Superseded {
		t.Fatalf("ProbeScope(empty) = %+v, %v; want no rows, not superseded", probe, err)
	}
}
