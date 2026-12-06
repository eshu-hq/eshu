// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11943 Stage 2B-1 disposable PostgreSQL 18 concurrency and replay proof under -race: concurrent catalog sync, asset key replacement, set-based invalidation, and multi-worker SKIP LOCKED + CAS dirty-trigger drain with zero deadlocks and zero lost wakes
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
)

type countingReopener struct {
	mu      sync.Mutex
	counts  map[string]int
	reopens atomic.Int64
}

func (r *countingReopener) HasOnlyManifestDependencyMarker(context.Context, string) (bool, error) {
	return false, nil
}

func (r *countingReopener) ReopenHolderDetailed(_ context.Context, holderScopeID string, _ supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	r.mu.Lock()
	if r.counts == nil {
		r.counts = map[string]int{}
	}
	r.counts[holderScopeID]++
	r.mu.Unlock()
	r.reopens.Add(1)
	return supplychaincore.FanOutReopen{Outcome: supplychaincore.FanOutReopened}, nil
}

// TestStage2B1ConcurrencyReplayZeroDeadlocksLive exercises concurrent catalog
// index syncs, set-based dirty invalidations, concurrent asset key replacements,
// and multi-worker SKIP LOCKED + CAS dirty-trigger consumers against live PG18
// under -race, proving zero deadlocks, zero errors, and zero lost invalidations.
func TestStage2B1ConcurrencyReplayZeroDeadlocksLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_conc")
	sqldb := postgres.SQLDB{DB: database}
	idxStore := supplychainindex.NewStore(sqldb)

	const numAssets = 20
	const numCatalogs = 4

	assetScopes := make([]string, numAssets)
	for i := range numAssets {
		sc := fmt.Sprintf("git-repository-scope:repository:conc-%02d", i)
		assetScopes[i] = sc
		seedScopeGen(t, ctx, database, sc, "repository", "git", fmt.Sprintf("gen-conc-a-%02d", i), "sha-1", false, "", true)
		if _, _, err := idxStore.SyncAssetKeys(ctx, sc, fmt.Sprintf("gen-conc-a-%02d", i), []supplychaincore.AssetDependencyKey{
			{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"},
			{KeyKind: supplychaincore.CatalogAssetKeyKindPackageID, Ecosystem: "", LookupKey: fmt.Sprintf("npm://registry.npmjs.org/pkg-%02d", i%5)},
		}, []supplychaincore.AssetCPEKey{
			{CPEProductKey: "a:acme:widget", CPE: "cpe:2.3:a:acme:widget:1.0.0:*:*:*:*:*:*:*", Version: "1.0.0"},
		}); err != nil {
			t.Fatalf("seed SyncAssetKeys(%s): %v", sc, err)
		}
	}
	for i := range numCatalogs {
		sc := fmt.Sprintf("vuln-intel://osv/conc-%d", i)
		seedScopeGen(t, ctx, database, sc, "vulnerability_intelligence", "vulnerability_intelligence", fmt.Sprintf("gen-conc-c-%d", i), "", false, "", true)
	}

	reopener := &countingReopener{}
	consumer := postgres.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       postgres.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb),
		Reopener:                    reopener,
		Workers:                     4,
		BatchSize:                   8,
		LeaseDuration:               10 * time.Second,
		PollInterval:                15 * time.Millisecond,
		BackoffDuration:             50 * time.Millisecond,
		AssetOwnedEvaluationEnabled: true,
	}

	consumerCtx, cancelConsumer := context.WithCancel(ctx)
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		_ = consumer.Run(consumerCtx)
	}()

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	// 4 concurrent catalog writers syncing + invalidating overlapping packages & CPEs.
	for c := range numCatalogs {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			scopeID := fmt.Sprintf("vuln-intel://osv/conc-%d", id)
			genID := fmt.Sprintf("gen-conc-c-%d", id)
			pkgKeys := []supplychaincore.VulnCatalogPackageKey{
				{FactID: fmt.Sprintf("f-%d-0", id), CVEID: fmt.Sprintf("CVE-2026-99%02d", id), AdvisoryID: fmt.Sprintf("GHSA-%d", id), KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash", Source: "ghsa"},
				{FactID: fmt.Sprintf("f-%d-1", id), CVEID: fmt.Sprintf("CVE-2026-99%02d", id), AdvisoryID: fmt.Sprintf("GHSA-%d", id), KeyKind: supplychaincore.CatalogAssetKeyKindPackageID, LookupKey: fmt.Sprintf("npm://registry.npmjs.org/pkg-%02d", id%5), Source: "ghsa"},
			}
			cpeKeys := []supplychaincore.VulnCatalogCPEKey{
				{FactID: fmt.Sprintf("fc-%d", id), CVEID: fmt.Sprintf("CVE-2026-99%02d", id), CPEProductKey: "a:acme:widget", Criteria: "cpe:2.3:a:acme:widget:*:*:*:*:*:*:*:*"},
			}
			for iter := range 12 {
				if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, scopeID, genID, pkgKeys, cpeKeys); err != nil {
					errCh <- fmt.Errorf("catalog %d iter %d sync: %w", id, iter, err)
					return
				}
				if _, err := idxStore.InvalidateImpactedAssets(ctx, scopeID, genID, "advisory", []string{fmt.Sprintf("CVE-2026-99%02d", id)}, pkgKeys, cpeKeys); err != nil {
					errCh <- fmt.Errorf("catalog %d iter %d invalidate: %w", id, iter, err)
					return
				}
			}
		}(c)
	}

	// 4 concurrent asset key sync writers updating overlapping asset scopes.
	for w := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iter := range 15 {
				sc := assetScopes[(worker*5+iter)%numAssets]
				genID := fmt.Sprintf("gen-conc-a-%02d", (worker*5+iter)%numAssets)
				depKeys := []supplychaincore.AssetDependencyKey{
					{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"},
					{KeyKind: supplychaincore.CatalogAssetKeyKindPackageID, LookupKey: fmt.Sprintf("npm://registry.npmjs.org/pkg-%02d", (worker+iter)%5)},
				}
				cpeKeys := []supplychaincore.AssetCPEKey{
					{CPEProductKey: "a:acme:widget", CPE: "cpe:2.3:a:acme:widget:1.0.0:*:*:*:*:*:*:*", Version: "1.0.0"},
				}
				if _, _, err := idxStore.SyncAssetKeys(ctx, sc, genID, depKeys, cpeKeys); err != nil {
					errCh <- fmt.Errorf("asset worker %d iter %d sync: %w", worker, iter, err)
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Stage 2B-1 failure (deadlock/race): %v", err)
	}

	// Enqueue one final sentinel invalidation across all assets after writers settle
	// and wait for the multi-worker consumer to drain depth to 0 (proving zero lost wakes!).
	if _, err := idxStore.InvalidateImpactedAssets(ctx, "vuln-intel://osv/conc-0", "gen-conc-c-0", "final_sentinel", nil,
		[]supplychaincore.VulnCatalogPackageKey{{FactID: "f-final", KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"}}, nil); err != nil {
		t.Fatalf("final sentinel invalidate: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		depth, err := postgres.CountAssetDirtyTriggers(ctx, sqldb)
		if err != nil {
			t.Fatalf("CountAssetDirtyTriggers: %v", err)
		}
		if depth == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancelConsumer()
	<-consumerDone

	depth, err := postgres.CountAssetDirtyTriggers(ctx, sqldb)
	if err != nil {
		t.Fatalf("final CountAssetDirtyTriggers: %v", err)
	}
	if depth != 0 {
		t.Fatalf("dirty triggers did not drain cleanly: remaining depth = %d", depth)
	}
	reopener.mu.Lock()
	reopenedAssets := len(reopener.counts)
	reopener.mu.Unlock()
	if reopenedAssets != numAssets {
		t.Fatalf("reopened distinct assets = %d, want %d (lost invalidation!)", reopenedAssets, numAssets)
	}
	t.Logf("PG18 -race concurrency proof: 0 deadlocks, 0 errors, %d/%d assets reopened (%d total CAS-drained wakes)",
		reopenedAssets, numAssets, reopener.reopens.Load())
}
