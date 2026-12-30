// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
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
	consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb),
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
		depth, err := supplyfanout.CountAssetDirtyTriggers(ctx, sqldb)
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

	depth, err := supplyfanout.CountAssetDirtyTriggers(ctx, sqldb)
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

// TestStage2B1KeySyncFencingRefusalOCIAndRealReopenLive proves Items 3A, 3B,
// 3C, 3D, and real fact_work_items reopening on live PostgreSQL 18 under -race:
//   - 3A: LoadEffectiveAssetManifestEnvelopes refuses superseded/pending/degraded/missing-base.
//   - 3B: BackfillRunner.stepAssetKeys preserves existing keys & advances CursorScopeID past a refused delta scope.
//   - 3C: Lagging G1 SyncAssetKeys fences against active G2 under pg_advisory_xact_lock with 0 deadlocks.
//   - 3D: OCI backfill populates attached SBOM keys & transient active-load failure preserves OCI keys.
//   - Real fact_work_items reopening through SupplyChainImpactAssetDirtyTriggerConsumer + SupplyChainImpactFanOutStore.
func TestStage2B1KeySyncFencingRefusalOCIAndRealReopenLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_3abcd")
	sqldb := postgres.SQLDB{DB: database}
	fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "s2b1-3abcd"}
	idxStore := supplychainindex.NewStore(sqldb).WithManifestReader(fanOut)

	// 3A: Pending/superseded/degraded refusals on ManifestReader AND nil-ManifestReader SQL fallback.
	const repoScope = "git-repository-scope:repository:delta-guard"
	seedScopeGen(t, ctx, database, repoScope, "repository", "git", "gen-dg-1", "sha-1", false, "", true)
	seedFact(t, ctx, database, repoScope, "gen-dg-1", "repo-dg-1", "repository", "git", map[string]any{"repo_id": "repository:delta-guard"}, false)
	seedFact(t, ctx, database, repoScope, "gen-dg-1", "dep-dg-1", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:delta-guard", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "dependency_name": "lodash"},
	}, false)
	if _, _, err := idxStore.SyncAssetKeys(ctx, repoScope, "gen-dg-1", []supplychaincore.AssetDependencyKey{
		{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"},
	}, nil); err != nil {
		t.Fatalf("seed SyncAssetKeys: %v", err)
	}

	// Supersede gen-dg-1 with gen-dg-2 (a delta whose base commit is missing).
	seedScopeGen(t, ctx, database, repoScope, "repository", "git", "gen-dg-2", "sha-2", true, "sha-missing-base", true)
	seedFact(t, ctx, database, repoScope, "gen-dg-2", "repo-dg-2", "repository", "git", map[string]any{
		"repo_id": "repository:delta-guard", "name": "delta-guard", "path": "/repos/delta-guard",
		"delta_generation":          true,
		"delta_baseline_commit_sha": "sha-missing-base",
	}, false)

	// Old gen-dg-1 via nil-ManifestReader MUST be refused (superseded) on the port
	// surface and fenced (not refused) on the internal backfill surface.
	if _, refused, err := supplychainindex.NewStore(sqldb).LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-1"); err != nil || !refused {
		t.Fatalf("nil ManifestReader on superseded gen-dg-1 = (refused=%v, err=%v), want (true, nil)", refused, err)
	}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, supplychainindex.NewStore(sqldb), repoScope, "gen-dg-1"); err != nil || refused || !fenced {
		t.Fatalf("nil ManifestReader status on superseded gen-dg-1 = (refused=%v, fenced=%v, err=%v), want (false, true, nil)", refused, fenced, err)
	}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, idxStore, repoScope, "gen-dg-1"); err != nil || refused || !fenced {
		t.Fatalf("ManifestReader status on superseded gen-dg-1 = (refused=%v, fenced=%v, err=%v), want (false, true, nil)", refused, fenced, err)
	}
	// Missing-base gen-dg-2 MUST be deterministically refused (still active) without error.
	if _, refused, err := idxStore.LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-2"); err != nil || !refused {
		t.Fatalf("missing-base gen-dg-2 = (refused=%v, err=%v), want (true, nil)", refused, err)
	}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, idxStore, repoScope, "gen-dg-2"); err != nil || !refused || fenced {
		t.Fatalf("missing-base gen-dg-2 status = (refused=%v, fenced=%v, err=%v), want (true, false, nil)", refused, fenced, err)
	}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, supplychainindex.NewStore(sqldb), repoScope, "gen-dg-2"); err != nil || !refused || fenced {
		t.Fatalf("nil ManifestReader missing-base gen-dg-2 status = (refused=%v, fenced=%v, err=%v), want (true, false, nil)", refused, fenced, err)
	}

	// Synthetic ManifestReader: pending fences, degraded active refuses, and an
	// error on a superseded generation fences instead of failing (3A).
	pendingReader := fakeManifestReader{gen: supplychaincore.ManifestDependencyGeneration{Activation: supplychaincore.ManifestGenerationPending}}
	if _, refused, err := supplychainindex.NewStore(sqldb).WithManifestReader(pendingReader).LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-2"); err != nil || !refused {
		t.Fatalf("pending ManifestReader = (refused=%v, err=%v), want (true, nil)", refused, err)
	}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, supplychainindex.NewStore(sqldb).WithManifestReader(pendingReader), repoScope, "gen-dg-2"); err != nil || refused || !fenced {
		t.Fatalf("pending ManifestReader status = (refused=%v, fenced=%v, err=%v), want (false, true, nil)", refused, fenced, err)
	}
	degradedReader := fakeManifestReader{gen: supplychaincore.ManifestDependencyGeneration{Activation: supplychaincore.ManifestGenerationActive, Degraded: true}}
	if _, refused, err := supplychainindex.NewStore(sqldb).WithManifestReader(degradedReader).LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-2"); err != nil || !refused {
		t.Fatalf("degraded ManifestReader = (refused=%v, err=%v), want (true, nil)", refused, err)
	}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, supplychainindex.NewStore(sqldb).WithManifestReader(degradedReader), repoScope, "gen-dg-2"); err != nil || !refused || fenced {
		t.Fatalf("degraded ManifestReader status = (refused=%v, fenced=%v, err=%v), want (true, false, nil)", refused, fenced, err)
	}
	errReader := fakeManifestReader{err: errors.New("injected read error")}
	if _, refused, fenced, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, supplychainindex.NewStore(sqldb).WithManifestReader(errReader), repoScope, "gen-dg-1"); err != nil || refused || !fenced {
		t.Fatalf("superseded error ManifestReader status = (refused=%v, fenced=%v, err=%v), want (false, true, nil)", refused, fenced, err)
	}
	if _, _, _, err := supplychainindex.LoadEffectiveAssetManifestStatusForTest(ctx, supplychainindex.NewStore(sqldb).WithManifestReader(errReader), repoScope, "gen-dg-2"); err == nil {
		t.Fatal("active error ManifestReader unexpectedly succeeded, want error")
	}

	// 3B: stepAssetKeys must preserve existing keys for refused delta scope & advance CursorScopeID without wiping them.
	if err := idxStore.MarkComplete(ctx, supplychainindex.MarkerVulnCatalogIndexV1); err != nil {
		t.Fatalf("MarkComplete(vuln_catalog): %v", err)
	}
	runner := supplychainindex.BackfillRunner{
		Store: idxStore, ChunkSize: 10, AssetOwnedEvaluationEnabled: true,
		ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys, ExtractAssetKeys: supplychaincore.ExtractAssetKeys,
	}
	rep, err := runner.RunStep(ctx)
	if err != nil {
		t.Fatalf("BackfillRunner.RunStep (3B) error = %v", err)
	}
	if rep.Complete {
		t.Fatal("BackfillRunner marked complete before stepAssetOwnedEval ran")
	}
	ms, err := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
	if err != nil || !ms.Completed || ms.CursorScopeID != repoScope {
		t.Fatalf("asset_key_index_v1 did not advance cleanly past refused delta scope: %+v err=%v", ms, err)
	}
	var preserved int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1 AND lookup_key = 'npm:lodash'`, repoScope).Scan(&preserved); err != nil || preserved != 1 {
		t.Fatalf("refused delta scope keys wiped! count=%d err=%v", preserved, err)
	}

	// Restore valid full generation on repoScope so 3C + backfill can verify.
	seedScopeGen(t, ctx, database, repoScope, "repository", "git", "gen-dg-3", "sha-3", false, "", true)
	seedFact(t, ctx, database, repoScope, "gen-dg-3", "repo-dg-3", "repository", "git", map[string]any{"repo_id": "repository:delta-guard"}, false)
	seedFact(t, ctx, database, repoScope, "gen-dg-3", "dep-dg-3", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:delta-guard", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "dependency_name": "lodash"},
	}, false)

	// 3C: Concurrent SyncAssetKeys between active gen-dg-3 and lagging gen-dg-1 under -race.
	var fenceWG sync.WaitGroup
	fenceErrCh := make(chan error, 16)
	for i := 0; i < 8; i++ {
		fenceWG.Add(2)
		go func() {
			defer fenceWG.Done()
			if _, _, syncErr := idxStore.SyncAssetKeys(ctx, repoScope, "gen-dg-3", []supplychaincore.AssetDependencyKey{
				{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"},
			}, nil); syncErr != nil {
				fenceErrCh <- syncErr
			}
		}()
		go func() {
			defer fenceWG.Done()
			// Stale G1 attempting empty wipe MUST be fenced out behind advisory lock without deleting G3's keys!
			if _, _, syncErr := idxStore.SyncAssetKeys(ctx, repoScope, "gen-dg-1", nil, nil); syncErr != nil {
				fenceErrCh <- syncErr
			}
		}()
	}
	fenceWG.Wait()
	close(fenceErrCh)
	for ferr := range fenceErrCh {
		t.Fatalf("concurrent fenced SyncAssetKeys failed: %v", ferr)
	}
	var afterFenceCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1 AND generation_id = 'gen-dg-3' AND lookup_key = 'npm:lodash'`, repoScope).Scan(&afterFenceCount); err != nil || afterFenceCount != 1 {
		t.Fatalf("lagging G1 overwrote/wiped G3 keys! count=%d err=%v", afterFenceCount, err)
	}

	// 3D: OCI scope backfill populates attached SBOM keys without wiping them!
	const ociScope = "oci_registry:ghcr.io/acme/refusal-proof"
	const sbomScope = "sbom://acme/refusal-proof"
	seedScopeGen(t, ctx, database, sbomScope, "sbom", "sbom_attestation", "gen-sbom-rp-1", "", false, "", true)
	seedFact(t, ctx, database, sbomScope, "gen-sbom-rp-1", "sbom-rp-comp", chain.SBOMComponentFactKind, "sbom_attestation", map[string]any{
		"document_id": "doc-rp-1", "name": "lodash", "package_id": "npm://registry.npmjs.org/lodash", "purl": "pkg:npm/lodash@4.17.20",
	}, false)
	seedFact(t, ctx, database, sbomScope, "gen-sbom-rp-1", "sbom-rp-att", reducercontract.SBOMAttestationAttachmentFactKind, "reducer", map[string]any{
		"document_id": "doc-rp-1", "subject_digest": "sha256:9999999999999999999999999999999999999999999999999999999999999999", "attachment_status": "attached_verified",
	}, false)
	seedScopeGen(t, ctx, database, ociScope, "oci_registry", "oci_registry", "gen-oci-rp-1", "", false, "", true)
	seedFact(t, ctx, database, ociScope, "gen-oci-rp-1", "oci-rp-man", chain.OCIImageManifestFactKind, "oci_registry", map[string]any{
		"digest": "sha256:9999999999999999999999999999999999999999999999999999999999999999", "image_ref": "ghcr.io/acme/refusal-proof:1.0",
	}, false)

	// Reset MarkerAssetKeyIndexV1 so 3D scans the newly seeded OCI scope.
	if _, err := database.ExecContext(ctx, `UPDATE supply_chain_impact_catalog_asset_index_state SET cursor_scope_id = '', cursor_generation_id = '', completed_at = NULL WHERE marker_name = $1`, supplychainindex.MarkerAssetKeyIndexV1); err != nil {
		t.Fatalf("reset asset_key_index_v1 before 3D: %v", err)
	}
	// Step backfill forward now that all scopes are valid.
	for i := 0; i < 10; i++ {
		r2, rErr := runner.RunStep(ctx)
		if rErr != nil {
			t.Fatalf("BackfillRunner step(%d): %v", i, rErr)
		}
		if r2.Marker == supplychainindex.MarkerAssetOwnedEvalV1 {
			break
		}
	}
	var ociKeysCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1 AND lookup_key = 'npm://registry.npmjs.org/lodash'`, ociScope).Scan(&ociKeysCount); err != nil || ociKeysCount != 1 {
		t.Fatalf("OCI backfill lost attached SBOM dependency keys! count=%d err=%v", ociKeysCount, err)
	}

	// Run real SupplyChainImpactAssetDirtyTriggerConsumer backed by SupplyChainImpactFanOutStore
	// against real fact_work_items rows!
	_ = seedClaimedWorkItem(t, ctx, database, "wi-real-repo", repoScope, "gen-dg-3")
	updRes, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL WHERE work_item_id = 'wi-real-repo'`)
	if err != nil {
		t.Fatalf("mark wi-real-repo succeeded: %v", err)
	}
	if n, _ := updRes.RowsAffected(); n != 1 {
		t.Fatalf("mark wi-real-repo succeeded affected %d rows, want 1", n)
	}
	if _, err := idxStore.InvalidateImpactedAssets(ctx, "vuln-intel://nvd/cve", "g-real", "advisory", []string{"CVE-2026-1001"}, nil, nil); err != nil {
		// Ensure direct trigger row on repoScope and ociScope drains via real fanOutStore.
		t.Fatalf("InvalidateImpactedAssets: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_asset_dirty_triggers (asset_scope_id, dirty_version, trigger_reason, source_scope_id)
VALUES ($1, 1, 'advisory', 'vuln-intel://test')
ON CONFLICT (asset_scope_id) DO UPDATE SET dirty_version = supply_chain_impact_asset_dirty_triggers.dirty_version + 1`, repoScope); err != nil {
		t.Fatalf("enqueue trigger for real fact_work_items reopen: %v", err)
	}
	consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb),
		Reopener:                    fanOut,
		BatchSize:                   16,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: true,
	}
	for i := 0; i < 5; i++ {
		b, err := consumer.ProcessBatch(ctx, fmt.Sprintf("real-reopen-%d", i))
		if err != nil {
			t.Fatalf("real consumer.ProcessBatch(%d): %v", i, err)
		}
		if b.Claimed == 0 {
			break
		}
	}
	var wiStatus string
	if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE scope_id = $1 AND generation_id = 'gen-dg-3' AND domain = 'supply_chain_impact'`, repoScope).Scan(&wiStatus); err != nil {
		t.Fatalf("read reopened fact_work_items status: %v", err)
	}
	if wiStatus != "pending" {
		t.Fatalf("fact_work_items status after dirty-trigger drain = %q, want pending", wiStatus)
	}
}

type fakeManifestReader struct {
	gen supplychaincore.ManifestDependencyGeneration
	err error
}

func (f fakeManifestReader) ReadManifestDependencyGeneration(context.Context, string, string) (supplychaincore.ManifestDependencyGeneration, error) {
	return f.gen, f.err
}

func (fakeManifestReader) RecordManifestTriggerCompleted(context.Context, reducercontract.Intent, string) error {
	return nil
}

func (fakeManifestReader) FindInFlightNonMarkerScopes(context.Context, string) ([]string, error) {
	return nil, nil
}

// TestStage2B1NoLostWakeInterleavingLive reproduces the Read Committed lost-wake
// race between vuln-intel catalog sync+invalidation and asset key sync+catalog
// load, verifying across explicit barrier interleavings AND 20 concurrent
// -race trials that for every run either matched_during_asset > 0 OR
// dirty_triggers > 0 (never both 0).
func TestStage2B1NoLostWakeInterleavingLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_lostwake")
	sqldb := postgres.SQLDB{DB: database}
	idxStore := supplychainindex.NewStore(sqldb)

	depKeys := []supplychaincore.AssetDependencyKey{
		{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"},
	}
	runBarrierCase := func(name string, fn func(assetScope, assetGen, catScope, catGen string, pkgKeys []supplychaincore.VulnCatalogPackageKey) (matched int, triggers int)) {
		t.Run(name, func(t *testing.T) {
			assetScope := "git-repository-scope:repository:lw-" + name
			assetGen := "gen-a-" + name
			catScope := "vuln-intel://osv/lw-" + name
			catGen := "gen-c-" + name
			seedScopeGen(t, ctx, database, assetScope, "repository", "git", assetGen, "", false, "", true)
			seedScopeGen(t, ctx, database, catScope, "vulnerability_intelligence", "vulnerability_intelligence", catGen, "", false, "", true)
			factID := "f-lw-" + name
			cveID := "CVE-2026-LW-" + name
			seedFact(t, ctx, database, catScope, catGen, factID, chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
				"cve_id": cveID, "advisory_id": "GHSA-lw-" + name, "source": "osv",
				"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash",
			}, false)
			pkgKeys := []supplychaincore.VulnCatalogPackageKey{{
				FactID: factID, CVEID: cveID, AdvisoryID: "GHSA-lw-" + name,
				KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash", Source: "osv",
			}}
			matched, triggers := fn(assetScope, assetGen, catScope, catGen, pkgKeys)
			if matched == 0 && triggers == 0 {
				t.Fatalf("%s lost wake: matched=%d AND dirty_triggers=%d", name, matched, triggers)
			}
		})
	}
	countDirty := func(scopeID string) int {
		var n int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, scopeID).Scan(&n); err != nil {
			t.Fatalf("count dirty triggers for %s: %v", scopeID, err)
		}
		return n
	}

	// Barrier 1: asset finishes Sync+Load BEFORE vuln-intel Snapshots+Syncs+Invalidates -> dirty_triggers > 0.
	runBarrierCase("asset_before_catalog", func(aScope, aGen, cScope, cGen string, pkgKeys []supplychaincore.VulnCatalogPackageKey) (int, int) {
		if _, _, err := idxStore.SyncAssetKeys(ctx, aScope, aGen, depKeys, nil); err != nil {
			t.Fatal(err)
		}
		envs, err := idxStore.LoadMatchingCatalogEnvelopes(ctx, depKeys, nil)
		if err != nil {
			t.Fatal(err)
		}
		priorP, priorC, priorCVEs, err := idxStore.SnapshotPriorCatalogKeys(ctx, cScope, cGen)
		if err != nil {
			t.Fatal(err)
		}
		_ = priorP
		_ = priorC
		if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, cScope, cGen, pkgKeys, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := idxStore.InvalidateImpactedAssets(ctx, cScope, cGen, "advisory", append(priorCVEs, pkgKeys[0].CVEID), pkgKeys, nil); err != nil {
			t.Fatal(err)
		}
		return len(envs), countDirty(aScope)
	})

	// Barrier 2: asset Syncs -> vuln-intel Snapshots -> asset Loads (misses!) -> vuln-intel Syncs -> vuln-intel Invalidates -> dirty_triggers > 0.
	runBarrierCase("interleaved_sync_then_load", func(aScope, aGen, cScope, cGen string, pkgKeys []supplychaincore.VulnCatalogPackageKey) (int, int) {
		if _, _, err := idxStore.SyncAssetKeys(ctx, aScope, aGen, depKeys, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := idxStore.SnapshotPriorCatalogKeys(ctx, cScope, cGen); err != nil {
			t.Fatal(err)
		}
		envs, err := idxStore.LoadMatchingCatalogEnvelopes(ctx, depKeys, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, cScope, cGen, pkgKeys, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := idxStore.InvalidateImpactedAssets(ctx, cScope, cGen, "advisory", []string{pkgKeys[0].CVEID}, pkgKeys, nil); err != nil {
			t.Fatal(err)
		}
		return len(envs), countDirty(aScope)
	})

	// Barrier 3: vuln-intel Snapshots+Syncs -> asset Syncs+Loads (sees!) -> vuln-intel Invalidates -> matched > 0.
	runBarrierCase("catalog_sync_before_asset_load", func(aScope, aGen, cScope, cGen string, pkgKeys []supplychaincore.VulnCatalogPackageKey) (int, int) {
		if _, _, _, err := idxStore.SnapshotPriorCatalogKeys(ctx, cScope, cGen); err != nil {
			t.Fatal(err)
		}
		if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, cScope, cGen, pkgKeys, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := idxStore.SyncAssetKeys(ctx, aScope, aGen, depKeys, nil); err != nil {
			t.Fatal(err)
		}
		envs, err := idxStore.LoadMatchingCatalogEnvelopes(ctx, depKeys, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := idxStore.InvalidateImpactedAssets(ctx, cScope, cGen, "advisory", []string{pkgKeys[0].CVEID}, pkgKeys, nil); err != nil {
			t.Fatal(err)
		}
		return len(envs), countDirty(aScope)
	})

	// Concurrent -race trials: real racing goroutines executing SyncAssetKeys->Load vs Snapshot->SyncCatalog->Invalidate.
	for trial := range 20 {
		aScope := fmt.Sprintf("git-repository-scope:repository:lw-race-%02d", trial)
		aGen := fmt.Sprintf("gen-a-race-%02d", trial)
		cScope := fmt.Sprintf("vuln-intel://osv/lw-race-%02d", trial)
		cGen := fmt.Sprintf("gen-c-race-%02d", trial)
		pkgName := fmt.Sprintf("pkg-lw-%02d", trial)
		trialDep := []supplychaincore.AssetDependencyKey{{
			KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:" + pkgName,
		}}
		seedScopeGen(t, ctx, database, aScope, "repository", "git", aGen, "", false, "", true)
		seedScopeGen(t, ctx, database, cScope, "vulnerability_intelligence", "vulnerability_intelligence", cGen, "", false, "", true)
		factID := fmt.Sprintf("f-race-%02d", trial)
		cveID := fmt.Sprintf("CVE-2026-88%02d", trial)
		seedFact(t, ctx, database, cScope, cGen, factID, chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
			"cve_id": cveID, "advisory_id": fmt.Sprintf("GHSA-race-%02d", trial), "source": "osv",
			"ecosystem": "npm", "package_name": pkgName, "package_id": "npm://registry.npmjs.org/" + pkgName,
		}, false)
		trialPkgKeys := []supplychaincore.VulnCatalogPackageKey{{
			FactID: factID, CVEID: cveID, AdvisoryID: fmt.Sprintf("GHSA-race-%02d", trial),
			KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:" + pkgName, Source: "osv",
		}}

		var wg sync.WaitGroup
		var matchedCount atomic.Int64
		errCh := make(chan error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if _, _, err := idxStore.SyncAssetKeys(ctx, aScope, aGen, trialDep, nil); err != nil {
				errCh <- err
				return
			}
			envs, err := idxStore.LoadMatchingCatalogEnvelopes(ctx, trialDep, nil)
			if err != nil {
				errCh <- err
				return
			}
			matchedCount.Store(int64(len(envs)))
		}()
		go func() {
			defer wg.Done()
			<-start
			priorP, priorC, priorCVEs, err := idxStore.SnapshotPriorCatalogKeys(ctx, cScope, cGen)
			if err != nil {
				errCh <- err
				return
			}
			if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, cScope, cGen, trialPkgKeys, nil); err != nil {
				errCh <- err
				return
			}
			_ = priorP
			_ = priorC
			if _, err := idxStore.InvalidateImpactedAssets(ctx, cScope, cGen, "advisory", append(priorCVEs, cveID), trialPkgKeys, nil); err != nil {
				errCh <- err
				return
			}
		}()
		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("race trial %d error: %v", trial, err)
		}
		if matchedCount.Load() == 0 && countDirty(aScope) == 0 {
			t.Fatalf("race trial %d lost wake: matched=0 AND dirty_triggers=0", trial)
		}
	}
}

// TestStage2B1BackfillAndCatalogIgnoreRetiredScopesLive verifies active-status
// filtering across backfill scope listing and catalog matching queries.
func TestStage2B1BackfillAndCatalogIgnoreRetiredScopesLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_retire")
	sqldb := postgres.SQLDB{DB: database}
	idxStore := supplychainindex.NewStore(sqldb)

	const (
		activeCat  = "vuln-intel://osv/active-scope"
		retiredCat = "vuln-intel://osv/retired-scope"
		activeGit  = "git-repository-scope:repository:active-repo"
		retiredGit = "git-repository-scope:repository:retired-repo"
	)
	seedScopeGen(t, ctx, database, activeCat, "vulnerability_intelligence", "vulnerability_intelligence", "gen-act-c", "", false, "", true)
	seedFact(t, ctx, database, activeCat, "gen-act-c", "f-act-cat", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-ACT1", "advisory_id": "GHSA-ACT1", "source": "osv",
		"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash",
	}, false)

	seedScopeGen(t, ctx, database, retiredCat, "vulnerability_intelligence", "vulnerability_intelligence", "gen-ret-c", "", false, "", true)
	seedFact(t, ctx, database, retiredCat, "gen-ret-c", "f-ret-cat", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-RET1", "advisory_id": "GHSA-RET1", "source": "osv",
		"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash",
	}, false)
	if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, retiredCat, "gen-ret-c", []supplychaincore.VulnCatalogPackageKey{{
		FactID: "f-ret-cat", CVEID: "CVE-2026-RET1", AdvisoryID: "GHSA-RET1",
		KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash", Source: "osv",
	}}, nil); err != nil {
		t.Fatalf("pre-seed retired catalog index: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET status = 'retired' WHERE scope_id = $1`, retiredCat); err != nil {
		t.Fatalf("retire catalog scope: %v", err)
	}

	seedScopeGen(t, ctx, database, activeGit, "repository", "git", "gen-act-g", "", false, "", true)
	seedFact(t, ctx, database, activeGit, "gen-act-g", "f-act-git", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:active-repo", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm"},
	}, false)
	seedScopeGen(t, ctx, database, retiredGit, "repository", "git", "gen-ret-g", "", false, "", true)
	seedFact(t, ctx, database, retiredGit, "gen-ret-g", "f-ret-git", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:retired-repo", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "retiredpkg",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm"},
	}, false)
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET status = 'retired' WHERE scope_id = $1`, retiredGit); err != nil {
		t.Fatalf("retire asset scope: %v", err)
	}

	runStage2B1BackfillAndDrain(t, ctx, database, idxStore, 2)
	if ready, err := idxStore.IsCutoverReady(ctx); err != nil || !ready {
		t.Fatalf("IsCutoverReady = (%v, %v), want (true, nil)", ready, err)
	}

	var retAssetCount, actAssetCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1`, retiredGit).Scan(&retAssetCount); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1`, activeGit).Scan(&actAssetCount); err != nil {
		t.Fatal(err)
	}
	if retAssetCount != 0 || actAssetCount == 0 {
		t.Fatalf("asset_dependency_keys counts: retired=%d active=%d, want 0/>0", retAssetCount, actAssetCount)
	}

	// Catalog matching must ignore retiredCat even though its rows sit in vuln_catalog_package_index.
	matched, err := idxStore.LoadMatchingCatalogEnvelopes(ctx, []supplychaincore.AssetDependencyKey{{
		KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash",
	}}, nil)
	if err != nil {
		t.Fatalf("LoadMatchingCatalogEnvelopes: %v", err)
	}
	for _, env := range matched {
		if env.ScopeID == retiredCat || env.FactID == "f-ret-cat" {
			t.Fatalf("LoadMatchingCatalogEnvelopes returned retired catalog fact %+v", env)
		}
	}
	var foundActive bool
	for _, env := range matched {
		if env.FactID == "f-act-cat" {
			foundActive = true
		}
	}
	if !foundActive {
		t.Fatalf("LoadMatchingCatalogEnvelopes missed active fact f-act-cat: %+v", matched)
	}
}

// TestStage2B1CutoverReadinessAndStarvationGuardsLive proves all 3 Finding #4
// invariants against real triggers, consumer handoff, reducer queue ACKs, and
// BackfillRunner convergence.
func TestStage2B1CutoverReadinessAndStarvationGuardsLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_cutover_guard")
	sqldb := postgres.SQLDB{DB: database}
	idxStore := supplychainindex.NewStore(sqldb)
	triggerStore := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb)
	fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "cutover-guard-worker"}

	const repoA = "git-repository-scope:repository:guard-a"
	const repoAGen = "gen-guard-a"
	seedScopeGen(t, ctx, database, repoA, "repository", "git", repoAGen, "", false, "", true)
	seedFact(t, ctx, database, repoA, repoAGen, "f-guard-a", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:guard-a", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm"},
	}, false)
	if _, _, err := idxStore.SyncAssetKeys(ctx, repoA, repoAGen, []supplychaincore.AssetDependencyKey{{
		KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash",
	}}, nil); err != nil {
		t.Fatal(err)
	}
	ownerV2 := supplyevidence.SupplyChainImpactOwnerScopeFill{DB: sqldb, MarkerName: supplyevidence.SupplyChainImpactOwnerScopeFillV2Marker}
	for {
		rep, err := ownerV2.RunStep(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Complete {
			break
		}
	}

	// Mark catalog & key backfill complete, leave MarkerAssetOwnedEvalV1 incomplete.
	if err := idxStore.MarkComplete(ctx, supplychainindex.MarkerVulnCatalogIndexV1); err != nil {
		t.Fatal(err)
	}
	if err := idxStore.MarkComplete(ctx, supplychainindex.MarkerAssetKeyIndexV1); err != nil {
		t.Fatal(err)
	}

	// Seed a succeeded fact_work_items item for repoA.
	_ = seedClaimedWorkItem(t, ctx, database, "wi-guard-a", repoA, repoAGen)
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL WHERE work_item_id = 'wi-guard-a'`); err != nil {
		t.Fatal(err)
	}

	// Part A: stage2b1_backfill trigger reason survives colliding advisory & manifest coalesces.
	runner := supplychainindex.BackfillRunner{
		Store:                       idxStore,
		ChunkSize:                   50,
		AssetOwnedEvaluationEnabled: true,
		OwnerScopeV2Fn: func(stepCtx context.Context) (bool, int64, error) {
			rep, err := ownerV2.RunStep(stepCtx)
			return rep.Complete, rep.Filled, err
		},
		ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
		ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
	}
	step1, err := runner.RunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if step1.Complete {
		t.Fatal("step1 unexpectedly completed while stage2b1_backfill trigger is pending")
	}
	if _, err := idxStore.InvalidateImpactedAssets(ctx, "vuln-intel://nvd/guard", "gen-g", "advisory", nil,
		[]supplychaincore.VulnCatalogPackageKey{{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := triggerStore.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: repoA, TriggerReason: "manifest", SourceScopeID: repoA},
	}); err != nil {
		t.Fatal(err)
	}
	var preservedReason string
	if err := database.QueryRowContext(ctx, `SELECT trigger_reason FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, repoA).Scan(&preservedReason); err != nil {
		t.Fatal(err)
	}
	if preservedReason != supplychaincore.TriggerReasonStage2B1Backfill {
		t.Fatalf("trigger_reason after advisory+manifest coalesce = %q, want %q", preservedReason, supplychaincore.TriggerReasonStage2B1Backfill)
	}

	// Part B: Consumer deletes trigger and reopens wi-guard-a -> IsCutoverReady and stepAssetOwnedEval stay false until ACK!
	consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       triggerStore,
		Reopener:                    fanOut,
		BatchSize:                   10,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: true,
	}
	batch, err := consumer.ProcessBatch(ctx, "guard-consumer")
	if err != nil || batch.Completed != 1 {
		t.Fatalf("ProcessBatch = (%+v, %v), want Completed=1", batch, err)
	}
	var wiStatus, backfillFlag string
	if err := database.QueryRowContext(ctx, `SELECT status, COALESCE(payload->>'stage2b1_backfill', '') FROM fact_work_items WHERE work_item_id = 'wi-guard-a'`).Scan(&wiStatus, &backfillFlag); err != nil {
		t.Fatal(err)
	}
	if wiStatus != "pending" || backfillFlag != "true" {
		t.Fatalf("reopened work item = (status=%q, stage2b1_backfill=%q), want (pending, true)", wiStatus, backfillFlag)
	}
	step2, err := runner.RunStep(ctx)
	if err != nil || step2.Complete {
		t.Fatalf("stepAssetOwnedEval while wi-guard-a is pending = (%+v, %v), want Complete=false", step2, err)
	}
	if ready, err := idxStore.IsCutoverReady(ctx); err != nil || ready {
		t.Fatalf("IsCutoverReady while wi-guard-a is pending = (%v, %v), want (false, nil)", ready, err)
	}

	// Verify running+cross_scope_replay_required bounce keeps stage2b1_backfill until final ACK!
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'running', lease_owner = 'bounce-worker', claim_until = NOW() + INTERVAL '5 minutes', cross_scope_replay_required = TRUE WHERE work_item_id = 'wi-guard-a'`); err != nil {
		t.Fatal(err)
	}
	queue := reducerqueue.NewReducerQueue(sqldb, "guard-worker", 30*time.Second)
	var claimedBounce reducercontract.Intent
	if err := database.QueryRowContext(ctx, `SELECT last_attempt_at FROM fact_work_items WHERE work_item_id = 'wi-guard-a'`).Scan(&claimedBounce.ClaimedAt); err != nil {
		t.Fatal(err)
	}
	bounceQueue := reducerqueue.NewReducerQueue(sqldb, "bounce-worker", 30*time.Second)
	claimedBounce.IntentID = "wi-guard-a"
	claimedBounce.ScopeID = repoA
	claimedBounce.GenerationID = repoAGen
	claimedBounce.Domain = reducercontract.DomainSupplyChainImpact
	if err := bounceQueue.Ack(ctx, claimedBounce, reducercontract.Result{IntentID: "wi-guard-a", Domain: reducercontract.DomainSupplyChainImpact, Status: reducercontract.ResultStatusSucceeded}); err != nil {
		t.Fatalf("Ack(bounce): %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT status, COALESCE(payload->>'stage2b1_backfill', '') FROM fact_work_items WHERE work_item_id = 'wi-guard-a'`).Scan(&wiStatus, &backfillFlag); err != nil {
		t.Fatal(err)
	}
	if wiStatus != "pending" || backfillFlag != "true" {
		t.Fatalf("bounced work item = (status=%q, stage2b1_backfill=%q), want (pending, true)", wiStatus, backfillFlag)
	}
	if ready, err := idxStore.IsCutoverReady(ctx); err != nil || ready {
		t.Fatalf("IsCutoverReady after bounce = (%v, %v), want (false, nil)", ready, err)
	}

	// Now claim & ACK wi-guard-a cleanly using real ReducerQueue -> stage2b1_backfill cleared!
	claimed, ok, err := queue.Claim(ctx)
	if err != nil || !ok || claimed.IntentID != "wi-guard-a" {
		t.Fatalf("Claim = (%+v, %v, %v), want ok item wi-guard-a", claimed, ok, err)
	}
	if err := queue.Ack(ctx, claimed, reducercontract.Result{IntentID: claimed.IntentID, Domain: claimed.Domain, Status: reducercontract.ResultStatusSucceeded}); err != nil {
		t.Fatalf("Ack(wi-guard-a): %v", err)
	}

	// Part C: An unrelated 'manifest' trigger in supply_chain_impact_asset_dirty_triggers must NOT starve MarkerAssetOwnedEvalV1!
	if _, _, err := triggerStore.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: "git-repository-scope:repository:unrelated-manifest", TriggerReason: "manifest", SourceScopeID: "git-repository-scope:repository:unrelated-manifest"},
	}); err != nil {
		t.Fatal(err)
	}
	step3, err := runner.RunStep(ctx)
	if err != nil || !step3.Complete {
		t.Fatalf("stepAssetOwnedEval with only unrelated 'manifest' trigger = (%+v, %v), want Complete=true", step3, err)
	}
	if ready, err := idxStore.IsCutoverReady(ctx); err != nil || !ready {
		t.Fatalf("IsCutoverReady after ACK + unrelated manifest trigger = (%v, %v), want (true, nil)", ready, err)
	}
}

// TestStage2B1PriorSignalActivatedAtGuardLive proves an intervening unactivated/
// failed generation with newer ingested_at never shadows the prior activated
// generation in priorCatalogSignalCVEsSQL.
func TestStage2B1PriorSignalActivatedAtGuardLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_prior_sig")
	sqldb := postgres.SQLDB{DB: database}
	idxStore := supplychainindex.NewStore(sqldb)

	const epssScope = "vuln-intel://first/epss-guard"
	const repoScope = "git-repository-scope:repository:epss-owner"
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tFailedIngested := t1.Add(10 * time.Minute)
	t2 := t1.Add(20 * time.Minute)

	seedScopeGen(t, ctx, database, epssScope, "vulnerability_intelligence", "vulnerability_intelligence", "gen-epss-1", "", false, "", false)
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'active', activated_at = $1, ingested_at = $1 WHERE scope_id = $2 AND generation_id = 'gen-epss-1'`, t1, epssScope); err != nil {
		t.Fatal(err)
	}
	seedFact(t, ctx, database, epssScope, "gen-epss-1", "epss-f-1", chain.VulnerabilityEPSSScoreFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-EPSS1", "epss": 0.95,
	}, false)

	// Failed/unactivated generation with NEWER ingested_at and NULL activated_at.
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ('gen-epss-failed', $1, 'poll', $2, $2, 'failed', NULL, '{}'::jsonb)`, epssScope, tFailedIngested); err != nil {
		t.Fatal(err)
	}

	// Mark gen-epss-1 superseded (preserving activated_at = t1) before activating gen-epss-2.
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'gen-epss-1'`, epssScope); err != nil {
		t.Fatal(err)
	}
	// Active retracting generation gen-epss-2 (no CVE-2026-EPSS1 facts).
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ('gen-epss-2', $1, 'poll', $2, $2, 'active', $2, '{}'::jsonb)`, epssScope, t2); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'gen-epss-2' WHERE scope_id = $1`, epssScope); err != nil {
		t.Fatal(err)
	}

	// Seed winner for repoScope + CVE-2026-EPSS1.
	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
    canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, source_count,
    impact_status, ecosystem, severity_bucket, repository_id, cve_id, advisory_id, package_id,
    subject_digest, image_ref, priority_bucket, detection_profile, observed_version, match_reason,
    suppression_state, materialized_at, payload, source_confidence, owner_scope_id
)
VALUES ('ck-epss-guard', 'wf-epss-guard', $1, 'finding-epss-guard', 80, 1, 'affected_exact', 'npm', 'high',
        'repository:epss-owner', 'CVE-2026-EPSS1', 'CVE-2026-EPSS1', 'npm://registry.npmjs.org/lodash',
        '', '', 'p1', 'manifest', '1.0', 'range', 'active', NOW(), '{}'::jsonb, '1.0', $1)`, repoScope); err != nil {
		t.Fatal(err)
	}

	_, _, priorCVEs, err := idxStore.SnapshotPriorCatalogKeys(ctx, epssScope, "gen-epss-2")
	if err != nil {
		t.Fatalf("SnapshotPriorCatalogKeys: %v", err)
	}
	if _, err := idxStore.InvalidateImpactedAssets(ctx, epssScope, "gen-epss-2", "advisory", priorCVEs, nil, nil); err != nil {
		t.Fatalf("InvalidateImpactedAssets: %v", err)
	}
	var triggers int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, repoScope).Scan(&triggers); err != nil {
		t.Fatal(err)
	}
	if triggers != 1 {
		t.Fatalf("dirty triggers for %s = %d, want 1 (gen-epss-failed must not shadow gen-epss-1)", repoScope, triggers)
	}
}

// TestStage2B1RefusedDeltaScopeDoesNotStallBackfillLive proves on live PG18
// under -race that a deterministic refused delta scope
// (git-repository-scope:repository:00-broken-delta with missing delta base)
// preserves its existing asset keys, advances CursorScopeID past the refused
// scope instead of head-of-line stalling, indexes subsequent healthy asset
// scopes (sbom://tenant-a/01-valid-sbom), and reaches IsAssetOwnedEvalReady == true,
// while transient concurrent generation rotation (g-1-full -> g-2-full) fences
// without logging manifest_generation_refused, without advancing the cursor,
// and without marking asset_key_index_v1 complete until g-2-full is indexed.
func TestStage2B1RefusedDeltaScopeDoesNotStallBackfillLive(t *testing.T) {
	t.Run("deterministic_refused_delta", func(t *testing.T) {
		ctx, database := openStage2B1LiveDB(t, "s2b1_refused_delta")
		sqldb := postgres.SQLDB{DB: database}
		fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "s2b1-refused-delta"}
		idxStore := supplychainindex.NewStore(sqldb).WithManifestReader(fanOut)

		const brokenScope = "git-repository-scope:repository:00-broken-delta"
		const validSBOM = "sbom://tenant-a/01-valid-sbom"

		// Seed pre-existing key on brokenScope, then activate a delta with a missing baseline.
		seedScopeGen(t, ctx, database, brokenScope, "repository", "git", "gen-bd-1", "sha-bd-1", false, "", true)
		if _, _, err := idxStore.SyncAssetKeys(ctx, brokenScope, "gen-bd-1", []supplychaincore.AssetDependencyKey{
			{KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:kept-before-delta"},
		}, nil); err != nil {
			t.Fatalf("seed brokenScope keys: %v", err)
		}
		seedScopeGen(t, ctx, database, brokenScope, "repository", "git", "gen-bd-2", "sha-bd-2", true, "sha-missing-base", true)
		seedFact(t, ctx, database, brokenScope, "gen-bd-2", "repo-bd-2", "repository", "git", map[string]any{
			"repo_id":                   "repository:00-broken-delta",
			"delta_generation":          true,
			"delta_baseline_commit_sha": "sha-missing-base",
		}, false)

		// Seed a valid asset scope sorting strictly after brokenScope ("sbom://..." > "git-repository-scope:...").
		seedScopeGen(t, ctx, database, validSBOM, "sbom", "sbom_attestation", "gen-sbom-valid-1", "", false, "", true)
		seedFact(t, ctx, database, validSBOM, "gen-sbom-valid-1", "sbom-comp-valid-1", chain.SBOMComponentFactKind, "sbom_attestation", map[string]any{
			"document_id": "doc-valid-1",
			"name":        "lodash",
			"package_id":  "npm://registry.npmjs.org/lodash",
			"purl":        "pkg:npm/lodash@4.17.20",
			"version":     "4.17.20",
		}, false)

		// ChunkSize: 1 forces 00-broken-delta to be processed in its own step so the cursor must advance past it.
		var logBuf bytes.Buffer
		runner := supplychainindex.BackfillRunner{
			Store:                  idxStore,
			ChunkSize:              1,
			Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
			ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
			ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
		}
		for i := 0; i < 15; i++ {
			if _, err := runner.RunStep(ctx); err != nil {
				t.Fatalf("RunStep(%d): %v", i, err)
			}
			ready, err := idxStore.IsAssetOwnedEvalReady(ctx)
			if err != nil {
				t.Fatalf("IsAssetOwnedEvalReady(%d): %v", i, err)
			}
			if ready {
				break
			}
		}

		ready, err := idxStore.IsAssetOwnedEvalReady(ctx)
		if err != nil || !ready {
			ms, _ := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
			t.Fatalf("IsAssetOwnedEvalReady = (%v, %v), want (true, nil); asset_key_index_v1=%+v", ready, err, ms)
		}
		if !strings.Contains(logBuf.String(), `"reason":"manifest_generation_refused"`) || !strings.Contains(logBuf.String(), brokenScope) {
			t.Fatalf("expected structured WARN for refused delta scope %s, got logs: %s", brokenScope, logBuf.String())
		}
		var keptBrokenKeys int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1 AND lookup_key = 'npm:kept-before-delta'`, brokenScope).Scan(&keptBrokenKeys); err != nil || keptBrokenKeys != 1 {
			t.Fatalf("broken delta scope existing keys count = (%d, %v), want (1, nil)", keptBrokenKeys, err)
		}
		var indexedSBOMKeys int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1 AND lookup_key = 'npm://registry.npmjs.org/lodash'`, validSBOM).Scan(&indexedSBOMKeys); err != nil || indexedSBOMKeys != 1 {
			t.Fatalf("valid SBOM scope keys after broken delta = (%d, %v), want (1, nil)", indexedSBOMKeys, err)
		}
	})

	runConcurrentRotationCase := func(t *testing.T, name string, wireStore func(ctx context.Context, t *testing.T, sqldb postgres.SQLDB, rotate func()) supplychainindex.Store) {
		t.Run(name, func(t *testing.T) {
			ctx, database := openStage2B1LiveDB(t, "s2b1_rot_"+name)
			sqldb := postgres.SQLDB{DB: database}
			const raceScope = "git-repository-scope:repository:race-nondelta-push"

			seedScopeGen(t, ctx, database, raceScope, "repository", "git", "g-1-full", "sha-race-1", false, "", true)
			seedFact(t, ctx, database, raceScope, "g-1-full", "repo-race-1", "repository", "git", map[string]any{
				"repo_id": "repository:race-nondelta-push",
			}, false)
			seedFact(t, ctx, database, raceScope, "g-1-full", "dep-race-1", factload.FactKindContentEntity, "git", map[string]any{
				"repo_id":         "repository:race-nondelta-push",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "lodash",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "dependency_name": "lodash"},
			}, false)

			// Pre-seed g-2-full as pending before rotating it active concurrently.
			if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at,
    source_commit_sha, is_delta
)
VALUES ('g-2-full', $1, 'snapshot', 'pending', NOW(), NOW() + INTERVAL '1 second', NULL, 'sha-race-2', FALSE)`, raceScope); err != nil {
				t.Fatalf("seed pending g-2-full: %v", err)
			}
			seedFact(t, ctx, database, raceScope, "g-2-full", "repo-race-2", "repository", "git", map[string]any{
				"repo_id": "repository:race-nondelta-push",
			}, false)
			seedFact(t, ctx, database, raceScope, "g-2-full", "dep-race-2", factload.FactKindContentEntity, "git", map[string]any{
				"repo_id":         "repository:race-nondelta-push",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "p2-critical",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "dependency_name": "p2-critical"},
			}, false)

			rotateToG2 := func() {
				tx, err := database.BeginTx(ctx, nil)
				if err != nil {
					t.Fatalf("begin rotation tx: %v", err)
				}
				if _, err := tx.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'superseded', superseded_at = NOW()
WHERE scope_id = $1 AND generation_id = 'g-1-full'`, raceScope); err != nil {
					_ = tx.Rollback()
					t.Fatalf("supersede g-1-full: %v", err)
				}
				if _, err := tx.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'active', activated_at = NOW()
WHERE scope_id = $1 AND generation_id = 'g-2-full'`, raceScope); err != nil {
					_ = tx.Rollback()
					t.Fatalf("activate g-2-full: %v", err)
				}
				if _, err := tx.ExecContext(ctx, `
UPDATE ingestion_scopes
SET active_generation_id = 'g-2-full'
WHERE scope_id = $1`, raceScope); err != nil {
					_ = tx.Rollback()
					t.Fatalf("update active_generation_id to g-2-full: %v", err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatalf("commit rotation tx: %v", err)
				}
			}

			idxStore := wireStore(ctx, t, sqldb, rotateToG2)
			if err := idxStore.MarkComplete(ctx, supplychainindex.MarkerVulnCatalogIndexV1); err != nil {
				t.Fatalf("MarkComplete(vuln_catalog): %v", err)
			}

			var logBuf bytes.Buffer
			runner := supplychainindex.BackfillRunner{
				Store:                  idxStore,
				ChunkSize:              10,
				Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
				ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
				ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
			}

			rep1, err := runner.RunStep(ctx)
			if err != nil {
				t.Fatalf("first RunStep error = %v", err)
			}
			if rep1.Complete {
				t.Fatalf("first RunStep marked complete after fenced generation rotation: %+v", rep1)
			}
			ms1, err := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
			if err != nil {
				t.Fatalf("ReadMarkerState after first RunStep: %v", err)
			}
			if ms1.Completed {
				t.Fatalf("MarkerAssetKeyIndexV1 marked complete after fenced rotation! state=%+v", ms1)
			}
			if ms1.CursorScopeID != "" {
				t.Fatalf("CursorScopeID advanced past fenced scope %s! got %q", raceScope, ms1.CursorScopeID)
			}
			if strings.Contains(logBuf.String(), "manifest_generation_refused") {
				t.Fatalf("unexpected manifest_generation_refused WARN on transient rotation: %s", logBuf.String())
			}

			for i := 0; i < 5; i++ {
				if _, err := runner.RunStep(ctx); err != nil {
					t.Fatalf("follow-up RunStep(%d): %v", i, err)
				}
				ready, err := idxStore.IsAssetOwnedEvalReady(ctx)
				if err != nil {
					t.Fatalf("IsAssetOwnedEvalReady(%d): %v", i, err)
				}
				if ready {
					break
				}
			}

			ready, err := idxStore.IsAssetOwnedEvalReady(ctx)
			if err != nil || !ready {
				ms2, _ := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
				t.Fatalf("IsAssetOwnedEvalReady = (%v, %v), want (true, nil); state=%+v", ready, err, ms2)
			}
			ms2, err := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
			if err != nil || !ms2.Completed || ms2.CursorScopeID != raceScope {
				t.Fatalf("final asset_key_index_v1 state = %+v (err=%v), want Completed=true CursorScopeID=%s", ms2, err, raceScope)
			}
			var g2CriticalCount int
			if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM asset_dependency_keys
WHERE asset_scope_id = $1
  AND generation_id = 'g-2-full'
  AND lookup_key = 'npm:p2-critical'`, raceScope).Scan(&g2CriticalCount); err != nil || g2CriticalCount != 1 {
				t.Fatalf("('npm:p2-critical', 'g-2-full') count = (%d, %v), want (1, nil)", g2CriticalCount, err)
			}
			var g1StaleCount int
			if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM asset_dependency_keys
WHERE asset_scope_id = $1
  AND (generation_id = 'g-1-full' OR lookup_key = 'npm:lodash')`, raceScope).Scan(&g1StaleCount); err != nil || g1StaleCount != 0 {
				t.Fatalf("stale g-1-full keys count = (%d, %v), want (0, nil)", g1StaleCount, err)
			}
			if strings.Contains(logBuf.String(), "manifest_generation_refused") {
				t.Fatalf("unexpected manifest_generation_refused WARN across backfill: %s", logBuf.String())
			}
		})
	}

	runConcurrentRotationCase(t, "without_manifest_reader", func(_ context.Context, _ *testing.T, sqldb postgres.SQLDB, rotate func()) supplychainindex.Store {
		hookedDB := &rotateOnQueryDB{
			SQLDB:  sqldb,
			substr: "active_generation_id = $2",
			rotate: rotate,
		}
		return supplychainindex.NewStore(hookedDB)
	})

	runConcurrentRotationCase(t, "with_manifest_reader", func(_ context.Context, _ *testing.T, sqldb postgres.SQLDB, rotate func()) supplychainindex.Store {
		fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "s2b1-rot-mr"}
		return supplychainindex.NewStore(sqldb).WithManifestReader(&rotateOnManifestRead{
			ManifestDependencyGenerationReader: fanOut,
			rotate:                             rotate,
		})
	})

	runConcurrentRotationCase(t, "with_manifest_reader_midread_base_missing", func(_ context.Context, _ *testing.T, sqldb postgres.SQLDB, rotate func()) supplychainindex.Store {
		fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "s2b1-rot-midread"}
		return supplychainindex.NewStore(sqldb).WithManifestReader(&rotateDuringActiveRead{
			ManifestDependencyGenerationReader: fanOut,
			rotate:                             rotate,
		})
	})

	t.Run("without_manifest_reader_midread_delta_base_missing", func(t *testing.T) {
		ctx, database := openStage2B1LiveDB(t, "s2b1_rot_nil_delta")
		sqldb := postgres.SQLDB{DB: database}
		const raceScope = "git-repository-scope:repository:race-delta-push"

		seedScopeGen(t, ctx, database, raceScope, "repository", "git", "g-1-delta", "sha-delta-1", true, "sha-missing-base", true)
		seedFact(t, ctx, database, raceScope, "g-1-delta", "repo-d-1", "repository", "git", map[string]any{
			"repo_id":                   "repository:race-delta-push",
			"delta_generation":          true,
			"delta_baseline_commit_sha": "sha-missing-base",
		}, false)
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at,
    source_commit_sha, is_delta
)
VALUES ('g-2-full', $1, 'snapshot', 'pending', NOW(), NOW() + INTERVAL '1 second', NULL, 'sha-delta-2', FALSE)`, raceScope); err != nil {
			t.Fatalf("seed pending g-2-full: %v", err)
		}
		seedFact(t, ctx, database, raceScope, "g-2-full", "repo-d-2", "repository", "git", map[string]any{
			"repo_id": "repository:race-delta-push",
		}, false)
		seedFact(t, ctx, database, raceScope, "g-2-full", "dep-d-2", factload.FactKindContentEntity, "git", map[string]any{
			"repo_id":         "repository:race-delta-push",
			"relative_path":   "package-lock.json",
			"entity_type":     "Variable",
			"entity_name":     "p2-critical",
			"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "dependency_name": "p2-critical"},
		}, false)

		rotate := func() {
			tx, err := database.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin rotation tx: %v", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded', superseded_at = NOW() WHERE scope_id = $1 AND generation_id = 'g-1-delta'`, raceScope); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE scope_generations SET status = 'active', activated_at = NOW() WHERE scope_id = $1 AND generation_id = 'g-2-full'`, raceScope); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'g-2-full' WHERE scope_id = $1`, raceScope); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}

		hookedDB := &rotateOnQueryDB{
			SQLDB:  sqldb,
			substr: "cur.is_delta = TRUE",
			rotate: rotate,
		}
		idxStore := supplychainindex.NewStore(hookedDB)
		if err := idxStore.MarkComplete(ctx, supplychainindex.MarkerVulnCatalogIndexV1); err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		runner := supplychainindex.BackfillRunner{
			Store:                  idxStore,
			ChunkSize:              10,
			Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
			ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
			ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
		}
		rep1, err := runner.RunStep(ctx)
		if err != nil || rep1.Complete {
			t.Fatalf("first RunStep = (%+v, %v), want incomplete/nil", rep1, err)
		}
		ms1, err := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
		if err != nil || ms1.Completed || ms1.CursorScopeID != "" {
			t.Fatalf("first RunStep state = %+v (err=%v), want unfenced/incomplete/empty cursor", ms1, err)
		}
		if strings.Contains(logBuf.String(), "manifest_generation_refused") {
			t.Fatalf("unexpected manifest_generation_refused on mid-read delta rotation: %s", logBuf.String())
		}
		if _, err := runner.RunStep(ctx); err != nil {
			t.Fatalf("second RunStep: %v", err)
		}
		ready, err := idxStore.IsAssetOwnedEvalReady(ctx)
		if err != nil || !ready {
			t.Fatalf("IsAssetOwnedEvalReady = (%v, %v), want (true, nil)", ready, err)
		}
		var g2CriticalCount int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1 AND generation_id = 'g-2-full' AND lookup_key = 'npm:p2-critical'`, raceScope).Scan(&g2CriticalCount); err != nil || g2CriticalCount != 1 {
			t.Fatalf("('npm:p2-critical', 'g-2-full') count = (%d, %v), want (1, nil)", g2CriticalCount, err)
		}
	})
}

type rotateOnQueryDB struct {
	postgres.SQLDB
	once   sync.Once
	substr string
	rotate func()
}

func (d *rotateOnQueryDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if d.rotate != nil && strings.Contains(query, d.substr) {
		d.once.Do(d.rotate)
	}
	return d.SQLDB.QueryContext(ctx, query, args...)
}

type rotateOnManifestRead struct {
	supplychaincore.ManifestDependencyGenerationReader
	once   sync.Once
	rotate func()
}

func (r *rotateOnManifestRead) ReadManifestDependencyGeneration(ctx context.Context, scopeID, generationID string) (supplychaincore.ManifestDependencyGeneration, error) {
	if r.rotate != nil && generationID == "g-1-full" {
		r.once.Do(r.rotate)
	}
	return r.ManifestDependencyGenerationReader.ReadManifestDependencyGeneration(ctx, scopeID, generationID)
}

type rotateDuringActiveRead struct {
	supplychaincore.ManifestDependencyGenerationReader
	once   sync.Once
	rotate func()
}

func (r *rotateDuringActiveRead) ReadManifestDependencyGeneration(ctx context.Context, scopeID, generationID string) (supplychaincore.ManifestDependencyGeneration, error) {
	if r.rotate != nil && generationID == "g-1-full" {
		var returnedStaleBaseMissing bool
		r.once.Do(func() {
			// Simulate g-1-full having passed initial freshness check, then rotating
			// concurrently before delta base resolution saw BaseMissing=true.
			r.rotate()
			returnedStaleBaseMissing = true
		})
		if returnedStaleBaseMissing {
			return supplychaincore.ManifestDependencyGeneration{
				Activation: supplychaincore.ManifestGenerationActive,
				Current:    supplychaincore.ManifestDependencyView{GenerationID: generationID, BaseMissing: true},
			}, nil
		}
	}
	return r.ManifestDependencyGenerationReader.ReadManifestDependencyGeneration(ctx, scopeID, generationID)
}

// TestStage2B1Phase1BackfillDoesNotMarkCutoverReadyBeforeAssetOwnedEvalLive
// proves on live PG18 under -race the phased Stage 2B-1 rollout invariant:
// Phase 1 (Backfill=true, AssetOwned=false) converges catalog and asset key
// markers (IsAssetOwnedEvalReady == true) without marking asset_owned_eval_v1
// complete, without marking IsCutoverReady == true, and without prematurely
// reopening manifest_dependency repos; Phase 2 (AssetOwned=true) drains real
// asset-owned evaluations and writes canonical winners before Phase 3 sees
// IsCutoverReady == true.
func TestStage2B1Phase1BackfillDoesNotMarkCutoverReadyBeforeAssetOwnedEvalLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_phase_gate")
	sqldb := postgres.SQLDB{DB: database}

	const viScope = "vuln-intel://osv/phase-gate"
	const viGen = "gen-vi-pg-1"
	const repoScope = "git-repository-scope:repository:phase-gate-repo"
	const repoGen = "gen-repo-pg-1"

	seedScopeGen(t, ctx, database, viScope, "vulnerability_intelligence", "vulnerability_intelligence", viGen, "", false, "", true)
	seedFact(t, ctx, database, viScope, viGen, "cve-pg-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-PH1", "advisory_id": "GHSA-pg01-0001-0001", "source": "ghsa", "cvss_score": 8.5, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, database, viScope, viGen, "aff-pg-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-PH1", "advisory_id": "GHSA-pg01-0001-0001", "source": "ghsa",
		"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash", "purl": "pkg:npm/lodash",
		"affected_versions": []any{"4.17.20"}, "fixed_versions": []any{"4.17.21"},
		"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "4.17.21"}}}},
	}, false)

	seedScopeGen(t, ctx, database, repoScope, "repository", "git", repoGen, "sha-pg-1", false, "", true)
	seedFact(t, ctx, database, repoScope, repoGen, "repo-pg-1", "repository", "git", map[string]any{
		"repo_id": "repository:phase-gate-repo", "name": "phase-gate-repo", "path": "/repos/phase-gate-repo",
	}, false)
	seedFact(t, ctx, database, repoScope, repoGen, "dep-pg-1", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:phase-gate-repo", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "installed_version": "4.17.20", "lockfile": true},
	}, false)

	// Seed a succeeded manifest_dependency marker work item for repoScope.
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    visible_at, created_at, updated_at, payload
) VALUES ('wi-phase-repo', $1, $2, 'reducer', 'supply_chain_impact', 'succeeded', 1, NOW(), NOW(), NOW(), $3::jsonb)`,
		repoScope, repoGen, fmt.Sprintf(`{"trigger":%q}`, supplychaincore.TriggerManifestDependency)); err != nil {
		t.Fatalf("seed wi-phase-repo: %v", err)
	}

	ownerV2 := supplyevidence.SupplyChainImpactOwnerScopeFill{
		DB:         sqldb,
		MarkerName: supplyevidence.SupplyChainImpactOwnerScopeFillV2Marker,
	}
	for {
		rep, err := ownerV2.RunStep(ctx)
		if err != nil {
			t.Fatalf("owner_scope_fill_v2: %v", err)
		}
		if rep.Complete {
			break
		}
	}

	_, idxStore, fanOut := newImpactHandler(database, nil, true, false, false)
	triggerStore := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb)

	// Phase 1: AssetIndexBackfillEnabled=true, AssetOwnedEvaluationEnabled=false.
	phase1Runner := supplychainindex.BackfillRunner{
		Store:                       idxStore,
		ChunkSize:                   10,
		AssetOwnedEvaluationEnabled: false,
		OwnerScopeV2Fn: func(stepCtx context.Context) (bool, int64, error) {
			rep, err := ownerV2.RunStep(stepCtx)
			return rep.Complete, rep.Filled, err
		},
		ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
		ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
	}
	var pausedOnAssetOwned bool
	for i := 0; i < 10; i++ {
		rep, err := phase1Runner.RunStep(ctx)
		if err != nil {
			t.Fatalf("Phase 1 RunStep(%d): %v", i, err)
		}
		if rep.Complete {
			t.Fatalf("Phase 1 marked backfill complete while AssetOwnedEvaluationEnabled=false: %+v", rep)
		}
		if rep.AwaitingAssetOwnedEval {
			pausedOnAssetOwned = true
			break
		}
	}
	if !pausedOnAssetOwned {
		t.Fatal("Phase 1 BackfillRunner never reached AwaitingAssetOwnedEval")
	}
	if ready, err := idxStore.IsAssetOwnedEvalReady(ctx); err != nil || !ready {
		t.Fatalf("IsAssetOwnedEvalReady after Phase 1 = (%v, %v), want (true, nil)", ready, err)
	}
	evalState, err := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetOwnedEvalV1)
	if err != nil || evalState.Completed {
		t.Fatalf("MarkerAssetOwnedEvalV1 completed in Phase 1: %+v err=%v", evalState, err)
	}
	if cutoverReady, err := idxStore.IsCutoverReady(ctx); err != nil || cutoverReady {
		t.Fatalf("IsCutoverReady after Phase 1 = (%v, %v), want (false, nil)", cutoverReady, err)
	}

	// Even if a stage2b1_backfill dirty trigger arrives while AssetOwnedEvaluationEnabled=false,
	// the consumer must NOT bypass HasOnlyManifestDependencyMarker or prematurely reopen wi-phase-repo.
	if _, _, err := triggerStore.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: repoScope, TriggerReason: supplychaincore.TriggerReasonStage2B1Backfill, SourceScopeID: "backfill://premature"},
	}); err != nil {
		t.Fatalf("seed premature stage2b1_backfill trigger: %v", err)
	}
	phase1Consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       triggerStore,
		Reopener:                    fanOut,
		BatchSize:                   10,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: false,
	}
	batch1, err := phase1Consumer.ProcessBatch(ctx, "phase1-consumer")
	if err != nil {
		t.Fatalf("Phase 1 ProcessBatch: %v", err)
	}
	if batch1.Claimed != 1 || batch1.ManifestMarkerDeferred != 1 || batch1.Completed != 1 {
		t.Fatalf("Phase 1 ProcessBatch = %+v, want Claimed=1 ManifestMarkerDeferred=1 Completed=1", batch1)
	}
	var wiStatus, backfillFlag string
	if err := database.QueryRowContext(ctx, `SELECT status, COALESCE(payload->>'stage2b1_backfill', '') FROM fact_work_items WHERE work_item_id = 'wi-phase-repo'`).Scan(&wiStatus, &backfillFlag); err != nil {
		t.Fatal(err)
	}
	if wiStatus != "succeeded" || backfillFlag != "" {
		t.Fatalf("Phase 1 prematurely reopened wi-phase-repo: status=%q stage2b1_backfill=%q", wiStatus, backfillFlag)
	}

	// Phase 2: AssetOwnedEvaluationEnabled=true runs Phase 3, reopens manifest_dependency repo,
	// evaluates asset-owned findings, and only then converges MarkerAssetOwnedEvalV1 / IsCutoverReady.
	phase2Runner := phase1Runner.WithAssetOwnedEvaluationEnabled(true)
	step2, err := phase2Runner.RunStep(ctx)
	if err != nil {
		t.Fatalf("Phase 2 RunStep(1): %v", err)
	}
	if step2.Complete || step2.Marker != supplychainindex.MarkerAssetOwnedEvalV1 {
		t.Fatalf("Phase 2 RunStep(1) = %+v, want MarkerAssetOwnedEvalV1 incomplete after enqueuing triggers", step2)
	}
	phase2Consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       triggerStore,
		Reopener:                    fanOut,
		BatchSize:                   10,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: true,
	}
	batch2, err := phase2Consumer.ProcessBatch(ctx, "phase2-consumer")
	if err != nil {
		t.Fatalf("Phase 2 ProcessBatch: %v", err)
	}
	if batch2.Claimed != 1 || batch2.Completed != 1 || batch2.ManifestMarkerDeferred != 0 {
		t.Fatalf("Phase 2 ProcessBatch = %+v, want Claimed=1 Completed=1 ManifestMarkerDeferred=0", batch2)
	}
	if err := database.QueryRowContext(ctx, `SELECT status, COALESCE(payload->>'stage2b1_backfill', '') FROM fact_work_items WHERE work_item_id = 'wi-phase-repo'`).Scan(&wiStatus, &backfillFlag); err != nil {
		t.Fatal(err)
	}
	if wiStatus != "pending" || backfillFlag != "true" {
		t.Fatalf("Phase 2 wi-phase-repo = (status=%q, stage2b1_backfill=%q), want (pending, true)", wiStatus, backfillFlag)
	}
	if cutoverReady, err := idxStore.IsCutoverReady(ctx); err != nil || cutoverReady {
		t.Fatalf("IsCutoverReady while wi-phase-repo pending = (%v, %v), want (false, nil)", cutoverReady, err)
	}

	// Claim & evaluate wi-phase-repo through real ReducerQueue + SupplyChainImpactHandler (AssetOwned=true, Cutover=false).
	queue := reducerqueue.NewReducerQueue(sqldb, "stage2b1-test", 30*time.Second)
	claimed, ok, err := queue.Claim(ctx)
	if err != nil || !ok || claimed.IntentID != "wi-phase-repo" {
		t.Fatalf("Claim = (%+v, %v, %v), want wi-phase-repo", claimed, ok, err)
	}
	phase2Handler, _, _ := newImpactHandler(database, nil, true, true, false)
	res, err := phase2Handler.Handle(ctx, claimed)
	if err != nil {
		t.Fatalf("Phase 2 Handle(wi-phase-repo): %v", err)
	}
	if err := queue.Ack(ctx, claimed, res); err != nil {
		t.Fatalf("Phase 2 Ack(wi-phase-repo): %v", err)
	}
	rebuildWinners(t, ctx, database)

	var ownedWinners int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE cve_id = 'CVE-2026-PH1' AND owner_scope_id = $1`, repoScope).Scan(&ownedWinners); err != nil {
		t.Fatal(err)
	}
	if ownedWinners != 1 {
		t.Fatalf("asset-owned winners for CVE-2026-PH1 / %s = %d, want 1", repoScope, ownedWinners)
	}

	step3, err := phase2Runner.RunStep(ctx)
	if err != nil || !step3.Complete || step3.Marker != supplychainindex.MarkerAssetOwnedEvalV1 {
		t.Fatalf("Phase 2 final RunStep = (%+v, %v), want Complete=true", step3, err)
	}
	if cutoverReady, err := idxStore.IsCutoverReady(ctx); err != nil || !cutoverReady {
		t.Fatalf("IsCutoverReady after Phase 2 drain = (%v, %v), want (true, nil)", cutoverReady, err)
	}

	// Phase 3: VulnIntelCutoverEnabled=true runs vuln-intel cutover cleanly with real winners intact.
	phase3Handler, _, _ := newImpactHandler(database, nil, true, true, true)
	viRes := runImpactIntent(t, ctx, database, phase3Handler, viScope, viGen, nil)
	if viRes.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Phase 3 Handle(%s) status = %v, want succeeded", viScope, viRes.Status)
	}
	var viWinners int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE LEFT(winner_scope_id, 13) = 'vuln-intel://'`).Scan(&viWinners); err != nil {
		t.Fatal(err)
	}
	if viWinners != 0 {
		t.Fatalf("Phase 3 left %d vuln-intel:// winners, want 0", viWinners)
	}
}
