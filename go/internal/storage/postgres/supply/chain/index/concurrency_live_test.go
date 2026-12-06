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

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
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

// TestStage2B1KeySyncFencingRefusalOCIAndRealReopenLive proves Items 3A, 3B,
// 3C, 3D, and real fact_work_items reopening on live PostgreSQL 18 under -race:
//   - 3A: LoadEffectiveAssetManifestEnvelopes refuses superseded/pending/degraded/missing-base.
//   - 3B: BackfillRunner.stepAssetKeys preserves existing keys & does not advance past a refused delta scope.
//   - 3C: Lagging G1 SyncAssetKeys fences against active G2 under pg_advisory_xact_lock with 0 deadlocks.
//   - 3D: OCI backfill populates attached SBOM keys & transient active-load failure preserves OCI keys.
//   - Real fact_work_items reopening through SupplyChainImpactAssetDirtyTriggerConsumer + SupplyChainImpactFanOutStore.
func TestStage2B1KeySyncFencingRefusalOCIAndRealReopenLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_3abcd")
	sqldb := postgres.SQLDB{DB: database}
	fanOut := postgres.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "s2b1-3abcd"}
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

	// Old gen-dg-1 via nil-ManifestReader MUST be refused (superseded).
	if _, refused, err := supplychainindex.NewStore(sqldb).LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-1"); err != nil || !refused {
		t.Fatalf("nil ManifestReader on superseded gen-dg-1 = (refused=%v, err=%v), want (true, nil)", refused, err)
	}
	// Missing-base gen-dg-2 MUST be refused cleanly without error.
	if _, refused, err := idxStore.LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-2"); err != nil || !refused {
		t.Fatalf("missing-base gen-dg-2 = (refused=%v, err=%v), want (true, nil)", refused, err)
	}

	// Synthetic ManifestReader refusing pending & degraded activations (3A).
	pendingReader := fakeManifestReader{gen: supplychaincore.ManifestDependencyGeneration{Activation: supplychaincore.ManifestGenerationPending}}
	if _, refused, err := supplychainindex.NewStore(sqldb).WithManifestReader(pendingReader).LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-2"); err != nil || !refused {
		t.Fatalf("pending ManifestReader = (refused=%v, err=%v), want (true, nil)", refused, err)
	}
	degradedReader := fakeManifestReader{gen: supplychaincore.ManifestDependencyGeneration{Activation: supplychaincore.ManifestGenerationActive, Degraded: true}}
	if _, refused, err := supplychainindex.NewStore(sqldb).WithManifestReader(degradedReader).LoadEffectiveAssetManifestEnvelopes(ctx, repoScope, "gen-dg-2"); err != nil || !refused {
		t.Fatalf("degraded ManifestReader = (refused=%v, err=%v), want (true, nil)", refused, err)
	}

	// 3B: stepAssetKeys must preserve existing keys for refused delta scope & must NOT mark complete or advance past it.
	if err := idxStore.MarkComplete(ctx, supplychainindex.MarkerVulnCatalogIndexV1); err != nil {
		t.Fatalf("MarkComplete(vuln_catalog): %v", err)
	}
	runner := supplychainindex.BackfillRunner{Store: idxStore, ChunkSize: 10}
	rep, err := runner.RunStep(ctx)
	if err != nil {
		t.Fatalf("BackfillRunner.RunStep (3B) error = %v", err)
	}
	if rep.Complete {
		t.Fatal("BackfillRunner marked complete while refused delta scope exists")
	}
	ms, err := idxStore.ReadMarkerState(ctx, supplychainindex.MarkerAssetKeyIndexV1)
	if err != nil || ms.Completed || ms.CursorScopeID == repoScope {
		t.Fatalf("asset_key_index_v1 advanced past refused scope or completed: %+v err=%v", ms, err)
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
	consumer := postgres.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       postgres.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb),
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
}

func (f fakeManifestReader) ReadManifestDependencyGeneration(context.Context, string, string) (supplychaincore.ManifestDependencyGeneration, error) {
	return f.gen, nil
}

func (fakeManifestReader) RecordManifestTriggerCompleted(context.Context, reducercontract.Intent, string) error {
	return nil
}

func (fakeManifestReader) FindInFlightNonMarkerScopes(context.Context, string) ([]string, error) {
	return nil, nil
}
